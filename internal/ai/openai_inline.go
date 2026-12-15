package ai

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"log/slog"
	"slices"
	"strings"
)

const (
	miniMaxNoise     = "]<]minimax[>["
	miniMaxOpen      = "<minimax:tool_call"
	miniMaxClose     = "</minimax:tool_call>"
	miniMaxBareOpen  = "<tool_call"
	miniMaxBareClose = "</tool_call>"
	miniMaxInvoke    = "<invoke"
	miniMaxInvokeEnd = "</invoke>"
)

var inlineCallMarkers = []string{miniMaxNoise, miniMaxOpen, miniMaxClose, miniMaxBareOpen, miniMaxBareClose, miniMaxInvoke, miniMaxInvokeEnd}

// inlineCallStream passes prose through until it sees a MiniMax delimiter. It
// keeps possible delimiter prefixes between chunks and holds the rest of the
// answer for parsing once the stream finishes.
type inlineCallStream struct {
	log      *slog.Logger
	prefix   string
	held     strings.Builder
	overflow bool
}

func firstInlineMarker(s string) (int, string) {
	at := len(s)
	var marker string
	for _, m := range inlineCallMarkers {
		if i := strings.Index(s, m); i >= 0 && i < at {
			at, marker = i, m
		}
	}
	return at, marker
}

func (b *inlineCallStream) add(s string) string {
	if b.overflow {
		return ""
	}
	if b.held.Len() != 0 {
		b.hold(s)
		return ""
	}
	s = b.prefix + s
	i, marker := firstInlineMarker(s)
	if marker != "" {
		b.prefix = ""
		b.hold(s[i:])
		return s[:i]
	}
	i = inlinePrefixStart(s)
	b.prefix = strings.Clone(s[i:])
	return s[:i]
}

// inlinePrefixStart finds the longest suffix that could begin a marker.
func inlinePrefixStart(s string) int {
	i := len(s)
	for _, m := range inlineCallMarkers {
		for n := min(len(s), len(m)-1); n > len(s)-i; n-- {
			if strings.HasSuffix(s, m[:n]) {
				i = len(s) - n
				break
			}
		}
	}
	return i
}

func (b *inlineCallStream) hold(s string) {
	if len(s) > maxSSEEvent-b.held.Len() {
		b.overflow = true
		b.held.Reset()
		return
	}
	b.held.WriteString(s)
}

func (b *inlineCallStream) finish(ctx context.Context, tools []ToolDef) (string, []ToolCall) {
	if b.overflow {
		b.log.DebugContext(ctx, "ai: discarded oversized inline tool markup")
		return "", nil
	}
	if b.held.Len() == 0 {
		// A single bracket can be ordinary prose. Longer prefixes at the end of
		// a response may be a delimiter cut off by the model's token limit.
		if len(b.prefix) > 1 {
			b.log.DebugContext(ctx, "ai: discarded partial inline tool delimiter")
			return "", nil
		}
		return b.prefix, nil
	}
	// Some servers serialize MiniMax's special tokens between every XML tag,
	// sometimes with just an invoke and a stray closing tool_call tag.
	rest := strings.ReplaceAll(b.held.String(), miniMaxNoise, "")
	if strings.HasPrefix(b.held.String(), miniMaxNoise) {
		rest = strings.TrimLeft(rest, " \t\r\n")
		if i, _ := firstInlineMarker(rest); i != 0 || rest == "" {
			b.log.DebugContext(ctx, "ai: discarded unrecognized inline tool markup")
			return "", nil
		}
	}
	var text strings.Builder
	var calls []ToolCall
	for rest != "" {
		i, marker := firstInlineMarker(rest)
		if marker == "" {
			if j := inlinePrefixStart(rest); len(rest)-j > 1 {
				i = j
				b.log.DebugContext(ctx, "ai: discarded partial inline tool delimiter")
			}
			text.WriteString(rest[:i])
			break
		}
		text.WriteString(rest[:i])
		rest = rest[i:]
		var end string
		switch marker {
		case miniMaxOpen:
			end = miniMaxClose
		case miniMaxBareOpen:
			end = miniMaxBareClose
		case miniMaxInvoke:
			end = miniMaxInvokeEnd
		default:
			// A closing delimiter without a matching opener is still markup.
			rest = rest[len(marker):]
			continue
		}
		j := strings.Index(rest[len(marker):], end)
		if j < 0 {
			b.log.DebugContext(ctx, "ai: discarded incomplete inline tool call")
			break
		}
		j += len(marker) + len(end)
		calls = append(calls, parseInlineCalls(ctx, b.log, rest[:j], tools)...)
		rest = rest[j:]
	}
	return text.String(), calls
}

type inlineElement struct {
	XMLName  xml.Name
	Name     string          `xml:"name,attr"`
	Text     string          `xml:",chardata"`
	Children []inlineElement `xml:",any"`
}

func parseInlineCalls(ctx context.Context, log *slog.Logger, markup string, tools []ToolDef) []ToolCall {
	var root inlineElement
	if err := xml.Unmarshal([]byte(markup), &root); err != nil {
		log.DebugContext(ctx, "ai: discarded malformed inline tool markup")
		return nil
	}
	invokes := []inlineElement{root}
	if root.XMLName.Local == "tool_call" && strings.TrimSpace(root.Text) == "" {
		invokes = root.Children
	}
	if len(invokes) == 0 {
		log.DebugContext(ctx, "ai: discarded inline tool markup with no invocation")
		return nil
	}
	var calls []ToolCall
	for _, invoke := range invokes {
		if invoke.XMLName.Local != "invoke" || invoke.Name == "" || strings.TrimSpace(invoke.Text) != "" {
			log.DebugContext(ctx, "ai: discarded malformed inline tool invocation")
			continue
		}
		i := slices.IndexFunc(tools, func(t ToolDef) bool { return t.Name == invoke.Name })
		if i < 0 {
			log.DebugContext(ctx, "ai: discarded inline call to an unavailable tool")
			continue
		}
		if args := inlineArguments(invoke, tools[i].Schema); args != nil {
			calls = append(calls, ToolCall{Name: invoke.Name, Input: args})
		} else {
			log.DebugContext(ctx, "ai: discarded inline tool call with malformed arguments")
		}
	}
	return calls
}

func inlineArguments(invoke inlineElement, schema json.RawMessage) json.RawMessage {
	var shape struct {
		Properties map[string]struct{ Type string } `json:"properties"`
	}
	if len(schema) > 0 && json.Unmarshal(schema, &shape) != nil {
		return nil
	}
	args := make(map[string]any, len(invoke.Children))
	for _, field := range invoke.Children {
		key := field.XMLName.Local
		if key == "parameter" {
			key = field.Name
		}
		if _, exists := args[key]; key == "" || exists {
			return nil
		}
		val, ok := inlineValue(field, shape.Properties[key].Type)
		if !ok {
			return nil
		}
		args[key] = val
	}
	encoded, err := json.Marshal(args)
	if err != nil {
		return nil
	}
	return encoded
}

func inlineValue(field inlineElement, kind string) (any, bool) {
	trimmed := strings.TrimSpace(field.Text)
	if len(field.Children) > 0 || (kind == "array" && trimmed == "") {
		if (kind != "array" && kind != "") || trimmed != "" {
			return nil, false
		}
		items := make([]string, 0, len(field.Children))
		for _, item := range field.Children {
			if item.XMLName.Local != "item" || len(item.Children) != 0 {
				return nil, false
			}
			items = append(items, strings.TrimSpace(item.Text))
		}
		return items, true
	}
	if kind == "" || kind == "string" {
		return field.Text, true
	}
	var value any
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	if !json.Valid([]byte(trimmed)) || dec.Decode(&value) != nil {
		return nil, false
	}
	switch value.(type) {
	case []any:
		return value, kind == "array"
	case map[string]any:
		return value, kind == "object"
	case json.Number:
		return value, kind == "integer" || kind == "number"
	case bool:
		return value, kind == "boolean"
	default:
		return nil, false
	}
}
