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

// preface is what a service turn puts before the question in the user message.
func (v *serviceTurn) preface() string {
	s := "[This message comes from a team chat. You can only read: there is no propose_action and no ask_user here. Ask a follow-up in plain text. When a change would help, describe it and say that a person has to make it in k9w. Keep the answer short and scannable for a phone: use brief headings, short bullet points, and blank lines between sections instead of one dense paragraph. Never include credentials.]\n\n"
	if v.data != "" {
		s += "[What the message is about, as data:\n" + wrapUntrusted(v.data) + "]\n\n"
	}
	return s
}

// UsableModels are the models a turn of user could use, in configuration order.
func (s *Service) UsableModels(user string) []string {
	st := s.state()
	var out []string
	for i := range st.cfg.Providers {
		p := &st.cfg.Providers[i]
		if _, kind := st.keyFor(p, user); !usable(p, kind) {
			continue
		}
		for _, m := range p.Models {
			out = append(out, p.ID+"/"+m.ID)
		}
	}
	return out
}

// AskService runs one turn of a service identity and returns when it is over.
func (s *Service) AskService(ctx context.Context, q ServiceQuestion) ServiceAnswer {
	models := s.UsableModels(q.Identity.Username)
	if len(models) == 0 {
		return ServiceAnswer{Text: "No model of the assistant is ready. An admin has to set one up in k9w."}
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
