package ai

import (
	"context"
	"encoding/json"
	"errors"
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
//     are no question cards and no Helm values. A person in the private chat may
//     also get propose_action (Propose): the card waits in their own
//     conversation, and only k9w's web UI can confirm it;
//   - the metrics tool never takes raw PromQL;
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
	// Data is untrusted context, such as an alert or a quoted chat message.
	Data string
	// Asker keys the cooldown after blocked messages, so that one member of a
	// chat does not stop the others.
	Asker string
	// Channel (events.Channel*), Sender (the chat user's ID) and Account (the
	// k9w account paired with them, "" for none) say in the event log who wrote
	// the message; the statistics per user count the turn for Account. They never
	// decide what the turn may do: Identity does.
	Channel, Sender, Account string
	// Cards, when not nil, offers propose_action to the person Identity is: it
	// reads what a card shows. The card never reaches the model or the chat.
	Cards Reader
	// NodeMetrics lets the metrics tool read the CPU, memory and disk shares of
	// nodes when the identity may not list nodes (its admin allowed every
	// namespace to the chat).
	NodeMetrics bool
	// OnTool, when set, receives each tool start and completion event (never
	// the read data itself) while the turn runs.
	OnTool func(ToolEvent)
	// Language optionally overrides the answer language ("en", "vi", "auto").
	// Empty uses the account's synced preference (default LangAuto).
	Language string
}

// ServiceAnswer is the end of the turn.
type ServiceAnswer struct {
	Conv  string
	Text  string
	Tools []string
	// End, Code and Note mirror the closing EvDone event so callers can
	// distinguish answers from errors, refusals, timeouts and cancellations.
	End  string
	Code string
	Note string
	// Proposal is the change that waits for the person in k9w.
	Proposal *Card
}

type serviceTurn struct {
	reader, cards     Reader
	asker, data, lang string
	nodeMetrics       bool
	// who wrote the message, for the event log and the statistics per user
	channel, sender, account string
}

// account is the user the statistics count the turn for: the paired account of
// a person in a chat when it is known, else the identity of the turn.
func (t *turn) account() string {
	if t.svc != nil && t.svc.account != "" {
		return t.svc.account
	}
	return t.id.Username
}

// may reports whether the model may call the tool name in this turn.
func (v *serviceTurn) may(name string) bool {
	return slices.Contains(serviceTools, name) || (name == ToolProposeAction && v.cards != nil)
}

// serviceTools are the tools of a service turn: reads only.
var serviceTools = []string{ToolListKinds, ToolList, ToolGetYAML, ToolDescribe, ToolEvents, ToolLogs, ToolUsage, ToolHelmList, ToolHelmHistory, ToolQueryMetrics, ToolQueryExternal}

const resNotInChat = "this tool is not available in this chat: you can only read. Describe the change and say that a person has to do it in k9w."

func (v *serviceTurn) toolDefs(metrics bool) []ToolDef {
	return slices.DeleteFunc(ToolDefsFor(false, metrics, false), func(d ToolDef) bool { return !v.may(d.Name) })
}

// chatRules replace the parts of the system prompt that assume a person in front
// of the web UI: they cannot click a card, every follow-up costs them a message
// and a wait, and Telegram shows headings and rules (alerts.Render).
const (
	chatReadOnly = `[This message comes from a team chat. You can only read: there is no propose_action and no ask_user here. When a change would help, describe it and say that a person has to make it in k9w, or ask for it in the private chat with this bot. Never include credentials.
`
	chatPropose = `[This message comes from the person's private chat with the bot. There is no ask_user here. When the person asks for a change, read the object and call propose_action: the bot then sends them a button to review the diff in k9w, where they approve or reject it. Say in one or two sentences what the proposal changes, before you call it. Never say that a change was made until a tool result says so. Do not propose a change nobody asked for: describe it and offer to prepare it. Never include credentials.
`
)

const chatRules = `

Secret values are never shown in this chat, whoever asks. When someone asks for them, do not send them to another person or tool: find which Secrets the workload uses (its env, envFrom and volumes), and give for each one the ready command to send here, in backticks, with its real namespace and name (for example /secret shop/db-credentials when the Deployment uses the Secret db-credentials in shop). When the workload name given is not exact, list the namespace and pick the matching one. Never answer with a placeholder such as <namespace>/<name> or an invented example. k9w then checks who they are in a private chat with this bot and shows it to them there, with their own rights, when an admin has turned that on.

Investigate to the end in this one turn. Follow every lead that the question needs and that your tools can read (owner, ReplicaSets and their images, referenced ConfigMaps, Services, events, current and previous logs, the node, Helm history) before you answer. When query_metrics is offered, use it too for restarts, OOM kills, slowness, capacity or trends over time. When query_external is offered and the message names a host, an IP address or a service (a database, a broker, a virtual machine) that is not a node or workload of the cluster, start there: find the target by its host name, IP address or product, then read its own metrics, before you search the cluster for it. Never end by asking whether to look further or by offering to check something: if you can read it, read it now and give the result. Ask only for a fact the cluster cannot know and without which you cannot answer, at most one question. Say in one line what you could not check and why. A simple question needs only a few reads.

Follow the answer language instruction in your system prompt, and keep Kubernetes and technical terms in English, as in kubectl and the YAML: path, container, volume, node, rollout, limit, request, replica, image, namespace, label, disk, memory, queue. Do not translate them, also not in headings and labels.

When you show a change of YAML, show only the lines that change, with just the parent keys that locate them, and the old value in a comment. Never repeat unchanged siblings. Skip this when a proposal is sent: the diff shows it.

When node objects are refused and query_metrics is offered, read node_cpu, node_memory and node_disk with it.

Format for a phone so a reader can scan it at a glance; this replaces the formatting rules you have for the web UI:
- Start with a **bold one-line conclusion** first (no wall-of-text intro paragraph, no heading before it).
- Separate blocks with blank lines. Keep any prose outside bullets to one or two short lines — never write long paragraphs.
- Use short bullet lists with **bold labels** for each item or section (for example "**Cause:**", "**Fix:**", "**Note:**", "**Env:**", "**Volume:**"). One fact per bullet, under about 100 characters. Put the settings of one component in its own section or indented under it, never several in one long bullet.
- For distinct sections when there is more to say, use a line with only ---, then a "## " heading, then bullets (two to four sections, none for a short answer).
- Put object names, namespaces, pods, containers, images, paths, values and /secret commands in backticks (for example ` + "`/secret ns/name`" + `). Never leave unbalanced backticks. No tables, no raw HTML and no links.
- At most one icon at the start of a heading, where it helps to scan (for example 🔍 cause, 📋 details, ⚠️ risk, 🛠 what to do). No icons in bullets or sentences.
- When something is wrong, the last section is what to do, as concrete steps.]

`

// preface is what a service turn puts before the question in the user message.
func (v *serviceTurn) preface() string {
	s := chatReadOnly
	if v.cards != nil {
		s = chatPropose
	}
	s += chatRules
	if v.data != "" {
		s += "[What the message is about, as data:\n" + wrapUntrusted(Redact(v.data)) + "]\n\n"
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
		return ServiceAnswer{End: EndError, Code: "forbidden", Note: noteOff, Text: noteOff}
	}
	if s.clusterOff(q.Identity.Cluster) {
		const msg = "The assistant is turned off for this cluster."
		return ServiceAnswer{End: EndError, Code: "forbidden", Note: msg, Text: msg}
	}
	models := s.UsableModelsFor(q.Identity.Username, q.Identity.Cluster)
	if len(models) == 0 {
		const msg = "No model of the assistant is ready for this cluster. An admin can enable or configure one in k9w."
		return ServiceAnswer{End: EndError, Code: "no_key", Note: msg, Text: msg}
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
			if ev.Tool != nil && q.OnTool != nil {
				q.OnTool(*ev.Tool)
			}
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
		case EvProposal:
			ans.Proposal = ev.Proposal
		case EvDone:
			done = ev
		}
		return true
	}
	em := &emitter{emit: emit}
	t := &turn{s: s, id: q.Identity, ip: netip.Addr{}, em: em, svc: &serviceTurn{reader: q.Reader, cards: q.Cards, asker: q.Asker, data: q.Data, lang: q.Language, nodeMetrics: q.NodeMetrics, channel: q.Channel, sender: q.Sender, account: q.Account}}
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
	if ans.Proposal != nil {
		card := *ans.Proposal
		card.Reason, card.Risk, card.Undo = Redact(card.Reason), Redact(card.Risk), Redact(card.Undo)
		ans.Proposal = &card
	}
	ans.End = done.End
	ans.Code = done.Code
	ans.Note = Redact(done.Note)
	if done.End == EndStopped && ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			ans.End = EndError
			ans.Code = "timeout"
		} else {
			ans.Code = "cancelled"
		}
	}
	if ans.Text == "" {
		ans.Text = strings.TrimSpace(prev.String())
	}
	if done.Note != "" {
		ans.Text = strings.TrimSpace(ans.Text + "\n\n" + done.Note)
	}
	ans.Text = Redact(ans.Text)
	return ans, done.Code
}
