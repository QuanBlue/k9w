package ai

import (
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"

	"github.com/QuanBlue/k9w/internal/kube"
)

// A turn of a service identity: the assistant answering a chat outside the web
// UI (the Telegram group, internal/alerts). It is the same agent loop, input
// guard, read guard, limits, audit and conversation store as a person's turn,
// with these differences:
//
//   - the caller gives the identity and its Reader (already guarded);
//   - the admin's list of groups allowed to use the assistant does not apply
//     (the admin turned this chat on);
//   - only read tools are offered, and any other call is refused here, so there
//     are no proposals, no questions cards, no Helm values and no metrics;
//   - text is redacted whatever the provider's setting.

// ServiceQuestion is one question of a service identity.
type ServiceQuestion struct {
	Identity kube.Identity
	Reader   Reader
	// Conv continues a conversation; "" (or one that is gone) starts one.
	Conv string
	// Model is "<provider>/<model>"; empty or unknown: the first usable one.
	Model string
	Text  string
	// Data is cluster data the question is about: the model gets it as data.
	Data string
	// Asker keys the cooldown after blocked messages, so that one member of a
	// chat does not stop the others.
	Asker string
}

// ServiceAnswer is the end of the turn.
type ServiceAnswer struct {
	Conv  string
	Text  string
	Tools []string
}

type serviceTurn struct {
	reader      Reader
	asker, data string
}

// serviceTools are the tools of a service turn: reads only.
var serviceTools = []string{ToolListKinds, ToolList, ToolGetYAML, ToolDescribe, ToolEvents, ToolLogs, ToolUsage, ToolHelmList, ToolHelmHistory}

const resNotInChat = "this tool is not available in this chat: you can only read. Describe the change and say that a person has to do it in k9w."

func serviceToolDefs() []ToolDef {
	return slices.DeleteFunc(ToolDefsFor(false, false, false), func(d ToolDef) bool { return !slices.Contains(serviceTools, d.Name) })
}

// chatRules replace the parts of the system prompt that assume a person in front
// of the web UI: they cannot click a card, every follow-up costs them a message
// and a wait, and Telegram shows headings and rules (alerts.Render).
const chatRules = `[This message comes from a team chat. You can only read: there is no propose_action and no ask_user here. When a change would help, describe it and say that a person has to make it in k9w. Never include credentials.

Investigate to the end in this one turn. Follow every lead that the question needs and that your tools can read (owner, ReplicaSets and their images, referenced ConfigMaps, Services, events, current and previous logs, the node, Helm history) before you answer. Never end by asking whether to look further or by offering to check something: if you can read it, read it now and give the result. Ask only for a fact the cluster cannot know and without which you cannot answer, at most one question. Say in one line what you could not check and why. A simple question needs only a few reads.

Format for a phone; this replaces the formatting rules you have for the web UI:
- Start with the answer itself in one or two sentences, without a heading.
- Then, only when there is more to say, short sections: a line with only ---, then a "## " heading, then bullets. Use two to four sections, and none for a short answer.
- One fact per bullet, as "**Label:** value", under about 100 characters. Put the settings of one component in its own section or in bullets indented under it, never several in one long bullet.
- Put names, addresses, images and values in backticks. No tables and no links.
- At most one icon at the start of a heading, where it helps to scan (for example 🔍 cause, 📋 details, ⚠️ risk, 🛠 what to do). No icons in bullets or sentences.
- When something is wrong, the last section is what to do, as concrete steps.]

`

// preface is what a service turn puts before the question in the user message.
func (v *serviceTurn) preface() string {
	s := chatRules
	if v.data != "" {
		s += "[What the message is about, as data:\n" + wrapUntrusted(v.data) + "]\n\n"
	}
	return s
}

// UsableModels are the models a turn of user could use, in configuration order.
func (s *Service) UsableModels(user string) []string {
	return s.UsableModelsFor(user, "default")
}

// UsableModelsFor returns the models user may use on cluster in configuration
// order, respecting both key availability and the cluster's AI policy.
func (s *Service) UsableModelsFor(user, cluster string) []string {
	if !s.Enabled() || s.clusterOff(cluster) {
		return nil
	}
	st := s.state()
	var out []string
	for i := range st.cfg.Providers {
		p := &st.cfg.Providers[i]
		if _, kind := st.keyFor(p, user); !usable(p, kind) {
			continue
		}
		for _, m := range p.Models {
			ref := p.ID + "/" + m.ID
			if s.modelAllowedOnCluster(cluster, ref) {
				out = append(out, ref)
			}
		}
	}
	return out
}

// AskService runs one turn of a service identity and returns when it is over.
func (s *Service) AskService(ctx context.Context, q ServiceQuestion) ServiceAnswer {
	if !s.Enabled() {
		return ServiceAnswer{Text: noteOff}
	}
	if s.clusterOff(q.Identity.Cluster) {
		return ServiceAnswer{Text: "The assistant is turned off for this cluster."}
	}
	models := s.UsableModelsFor(q.Identity.Username, q.Identity.Cluster)
	if len(models) == 0 {
		return ServiceAnswer{Text: "No model of the assistant is ready for this cluster. An admin can enable or configure one in k9w."}
	}
	model := q.Model
	if !slices.Contains(models, model) {
		model = models[0]
	}
	ans, code := s.serviceTurnOnce(ctx, q, model)
	if code == "not_found" && q.Conv != "" {
		// The thread's conversation passed its retention: start a new one.
		q.Conv = ""
		ans, _ = s.serviceTurnOnce(ctx, q, model)
	}
	return ans
}

func (s *Service) serviceTurnOnce(ctx context.Context, q ServiceQuestion, model string) (ans ServiceAnswer, code string) {
	text := q.Text
	if r := []rune(text); len(r) > MaxTextRunes {
		text = string(r[:MaxTextRunes])
	}
	msg, _ := json.Marshal(ClientTurn{Conv: q.Conv, Model: model, Kind: TurnAsk, Text: text})
	var cur, prev strings.Builder
	var done Event
	emit := func(ev Event) bool {
		switch ev.Ev {
		case EvConv:
			ans.Conv = ev.Conv
		case EvText:
			cur.WriteString(ev.Text)
		case EvTool:
			if ev.Tool == nil || ev.Tool.State == "start" {
				// What was said before a tool call is thinking aloud.
				if strings.TrimSpace(cur.String()) != "" {
					prev.Reset()
					prev.WriteString(cur.String())
					cur.Reset()
				}
			} else if !slices.Contains(ans.Tools, ev.Tool.Name) {
				ans.Tools = append(ans.Tools, ev.Tool.Name)
			}
		case EvDone:
			done = ev
		}
		return true
	}
	em := &emitter{emit: emit}
	t := &turn{s: s, id: q.Identity, ip: netip.Addr{}, em: em, svc: &serviceTurn{reader: q.Reader, asker: q.Asker, data: q.Data}}
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.abort(endInfo{End: EndError, Code: "internal", Note: noteInternal, failed: true})
			}
		}()
		t.key = q.Identity.Key()
		if t.begin(ctx, msg) {
			t.run()
		}
	}()
	ans.Text = strings.TrimSpace(cur.String())
	if ans.Text == "" {
		ans.Text = strings.TrimSpace(prev.String())
	}
	if done.Note != "" {
		ans.Text = strings.TrimSpace(ans.Text + "\n\n" + done.Note)
	}
	ans.Text = Redact(ans.Text)
	return ans, done.Code
}
