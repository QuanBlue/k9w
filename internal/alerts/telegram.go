package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// A small client of the Telegram Bot API: long polling and a few calls, all
// outbound HTTPS. The bot token is part of every request path, so no error
// that leaves this file may carry a URL (see scrub).

// DefaultAPIBase is where the Bot API is.
const DefaultAPIBase = "https://api.telegram.org"

const maxAPIResponse = 4 << 20

// tokenRE is the form of a bot token. Anything else never goes into a path.
var tokenRE = regexp.MustCompile(`^[0-9]{3,20}:[A-Za-z0-9_-]{10,100}$`)

type client struct {
	base  string
	token string
	hc    *http.Client
}

// newClient checks the token. hc nil uses a client that follows no redirect
// (the token must not go to another address) and honours the proxy of the
// environment.
func newClient(base, token string, hc *http.Client) (*client, error) {
	token = strings.TrimSpace(token)
	if !tokenRE.MatchString(token) {
		return nil, errors.New("the bot token does not look like a Telegram bot token")
	}
	if base == "" {
		base = DefaultAPIBase
	}
	var c http.Client
	if hc != nil {
		c = *hc
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client{base: strings.TrimRight(base, "/"), token: token, hc: &c}, nil
}

// apiError is an answer of the Bot API with ok=false.
type apiError struct {
	Code       int
	Desc       string
	RetryAfter time.Duration
}

func (e *apiError) Error() string { return fmt.Sprintf("telegram: %d %s", e.Code, e.Desc) }

// scrub removes the token from a text and cuts it.
func (c *client) scrub(s string) string {
	s = strings.ReplaceAll(s, c.token, "***")
	if _, secret, ok := strings.Cut(c.token, ":"); ok {
		s = strings.ReplaceAll(s, secret, "***")
	}
	return clipRunes(s, 300)
}

// callTimeout bounds a call whose caller set no deadline of its own.
const callTimeout = 20 * time.Second

func (c *client) call(ctx context.Context, method string, params, out any) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, callTimeout)
		defer cancel()
	}
	body, err := json.Marshal(params)
	if err != nil {
		return errors.New("telegram: cannot encode the request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/bot"+c.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return errors.New("telegram: cannot build the request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "k9w")
	resp, err := c.hc.Do(req)
	if err != nil {
		// A *url.Error prints the URL, and the URL holds the token.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("telegram: %s failed: %s", method, c.scrub(err.Error()))
	}
	defer resp.Body.Close()
	var r struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		ErrorCode   int             `json:"error_code"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIResponse)).Decode(&r); err != nil {
		return fmt.Errorf("telegram: %s: unreadable answer (HTTP %d)", method, resp.StatusCode)
	}
	if !r.OK {
		code := r.ErrorCode
		if code == 0 {
			code = resp.StatusCode
		}
		return &apiError{Code: code, Desc: c.scrub(r.Description), RetryAfter: time.Duration(r.Parameters.RetryAfter) * time.Second}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(r.Result, out); err != nil {
		return fmt.Errorf("telegram: %s: unexpected answer", method)
	}
	return nil
}

type tgUser struct {
	ID                      int64  `json:"id"`
	IsBot                   bool   `json:"is_bot"`
	FirstName               string `json:"first_name"`
	LastName                string `json:"last_name"`
	Username                string `json:"username"`
	CanReadAllGroupMessages bool   `json:"can_read_all_group_messages,omitempty"`
}

type tgChatMember struct {
	Status string `json:"status"`
	User   tgUser `json:"user"`
}

func (u tgUser) display() string {
	if n := strings.TrimSpace(u.FirstName + " " + u.LastName); n != "" {
		return n
	}
	return u.Username
}

type tgChat struct {
	ID    int64  `json:"id"`
	Type  string `json:"type"`
	Title string `json:"title"`
}

type tgEntity struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

type tgTextQuote struct {
	Text     string     `json:"text"`
	Entities []tgEntity `json:"entities"`
}

type tgMessageOrigin struct {
	Type           string `json:"type"`
	SenderUser     tgUser `json:"sender_user"`
	SenderUserName string `json:"sender_user_name"`
	SenderChat     tgChat `json:"sender_chat"`
	Chat           tgChat `json:"chat"`
}

func (o tgMessageOrigin) sender() string {
	switch o.Type {
	case "user":
		return o.SenderUser.display()
	case "hidden_user":
		return o.SenderUserName
	case "chat":
		return o.SenderChat.Title
	case "channel":
		return o.Chat.Title
	}
	return ""
}

type tgExternalReply struct {
	Origin    tgMessageOrigin `json:"origin"`
	Chat      tgChat          `json:"chat"`
	MessageID int64           `json:"message_id"`
}

type tgMessage struct {
	MessageID       int64            `json:"message_id"`
	Date            int64            `json:"date"`
	From            *tgUser          `json:"from"`
	Chat            tgChat           `json:"chat"`
	Text            string           `json:"text"`
	Entities        []tgEntity       `json:"entities"`
	Caption         string           `json:"caption"`
	CaptionEntities []tgEntity       `json:"caption_entities"`
	ReplyTo         *tgMessage       `json:"reply_to_message"`
	Quote           *tgTextQuote     `json:"quote"`
	ExternalReply   *tgExternalReply `json:"external_reply"`
	MigrateToChatID int64            `json:"migrate_to_chat_id"`
	// MigrateFromChatID is set on the first message of a supergroup that
	// Telegram made of the basic group with that ID.
	MigrateFromChatID int64 `json:"migrate_from_chat_id"`
	edited            bool
}

func (m *tgMessage) hasQuote() bool {
	return m.Quote != nil && strings.TrimSpace(m.Quote.Text) != ""
}

type tgCallback struct {
	ID      string     `json:"id"`
	From    tgUser     `json:"from"`
	Message *tgMessage `json:"message"`
	Data    string     `json:"data"`
}

type tgUpdate struct {
	UpdateID      int64       `json:"update_id"`
	Message       *tgMessage  `json:"message"`
	EditedMessage *tgMessage  `json:"edited_message"`
	Callback      *tgCallback `json:"callback_query"`
}

type button struct {
	Text string `json:"text"`
	Data string `json:"callback_data,omitempty"`
	URL  string `json:"url,omitempty"`
}

func inlineKeyboard(buttons []button) [][]button {
	var actions, mutes []button
	for _, b := range buttons {
		if strings.HasPrefix(b.Data, "mute:") {
			mutes = append(mutes, b)
		} else {
			actions = append(actions, b)
		}
	}
	var rows [][]button
	if len(actions) > 0 {
		rows = append(rows, actions)
	}
	if len(mutes) > 0 {
		rows = append(rows, mutes)
	}
	return rows
}

type tgCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

var groupBotCommands = []tgCommand{
	{Command: "ask", Description: "Ask the AI assistant about the cluster"},
	{Command: "new", Description: "Start a fresh conversation (clear memory)"},
	{Command: "mute", Description: "Reply to an alert to mute it (1h, 1d, resolved)"},
	{Command: "help", Description: "Show commands and usage tips"},
	{Command: "link", Description: "Link this group with a k9w code"},
}

var privateBotCommands = []tgCommand{
	{Command: "ask", Description: "Ask the AI assistant about the cluster"},
	{Command: "new", Description: "Start a fresh conversation (clear memory)"},
	{Command: "secret", Description: "View a Secret privately via a one-time k9w link"},
	{Command: "pair", Description: "Pair your Telegram account with k9w"},
	{Command: "lock", Description: "End your 30-minute private-chat window"},
	{Command: "unpair", Description: "Remove your Telegram pairing"},
	{Command: "help", Description: "Show commands and usage tips"},
}

func (c *client) getMe(ctx context.Context) (tgUser, error) {
	var u tgUser
	err := c.call(ctx, "getMe", struct{}{}, &u)
	return u, err
}

func (c *client) getChat(ctx context.Context, chatID int64) (tgChat, error) {
	var ch tgChat
	err := c.call(ctx, "getChat", map[string]any{"chat_id": chatID}, &ch)
	return ch, err
}

func (c *client) getChatMember(ctx context.Context, chatID, userID int64) (tgChatMember, error) {
	var cm tgChatMember
	err := c.call(ctx, "getChatMember", map[string]any{"chat_id": chatID, "user_id": userID}, &cm)
	return cm, err
}

func (c *client) getChatAdministrators(ctx context.Context, chatID int64) ([]tgChatMember, error) {
	var out []tgChatMember
	err := c.call(ctx, "getChatAdministrators", map[string]any{"chat_id": chatID}, &out)
	return out, err
}

func (c *client) setMyCommands(ctx context.Context) error {
	if err := c.call(ctx, "setMyCommands", map[string]any{
		"commands": groupBotCommands,
		"scope":    map[string]any{"type": "all_group_chats"},
	}, nil); err != nil {
		return err
	}
	return c.call(ctx, "setMyCommands", map[string]any{
		"commands": privateBotCommands,
		"scope":    map[string]any{"type": "all_private_chats"},
	}, nil)
}

func (c *client) getUpdates(ctx context.Context, offset int64, wait time.Duration) ([]tgUpdate, error) {
	ctx, cancel := context.WithTimeout(ctx, wait+15*time.Second)
	defer cancel()
	var out []tgUpdate
	err := c.call(ctx, "getUpdates", map[string]any{
		"offset": offset, "timeout": int(wait / time.Second), "allowed_updates": []string{"message", "edited_message", "callback_query"},
	}, &out)
	return out, err
}

func isParseError(desc string) bool {
	low := strings.ToLower(desc)
	return strings.Contains(low, "parse entities") ||
		strings.Contains(low, "can't find end of") ||
		strings.Contains(low, "unsupported start tag") ||
		strings.Contains(low, "unclosed")
}

func isNotModifiedError(ae *apiError) bool {
	return ae != nil && ae.Code == http.StatusBadRequest && strings.Contains(strings.ToLower(ae.Desc), "message is not modified")
}

func isTooLongError(desc string) bool {
	return strings.Contains(strings.ToLower(desc), "too long")
}

func isReplyError(desc string) bool {
	low := strings.ToLower(desc)
	return strings.Contains(low, "replied") || strings.Contains(low, "reply message")
}

func nonURLButtons(buttons []button) []button {
	var keep []button
	for _, b := range buttons {
		if b.URL == "" {
			keep = append(keep, b)
		}
	}
	return keep
}

// send posts one message in HTML parse mode and returns its id. When Telegram
// cannot parse the markup, refuses a link button, rejects a reply target or
// reports the message is too long, it falls back and retries.
func (c *client) send(ctx context.Context, chat int64, html string, replyTo int64, buttons []button) (int64, error) {
	return c.sendAs(ctx, chat, html, replyTo, buttons, false)
}

// sendPlain posts one message as plain text (no parse_mode), clipped to
// Telegram's UTF-16 limit.
func (c *client) sendPlain(ctx context.Context, chat int64, text string, replyTo int64, buttons []button) (int64, error) {
	text = clipUnits(text, maxMessage)
	p := map[string]any{"chat_id": chat, "text": text, "disable_web_page_preview": true}
	if replyTo != 0 {
		p["reply_to_message_id"] = replyTo
		p["allow_sending_without_reply"] = true
	}
	if len(buttons) > 0 {
		p["reply_markup"] = map[string]any{"inline_keyboard": inlineKeyboard(buttons)}
	}
	return c.sendParams(ctx, p, "", buttons)
}

// sendForceReply posts html as a reply to replyTo and opens the reply field for the
// sender of replyTo only (selective), with placeholder in it.
func (c *client) sendForceReply(ctx context.Context, chat int64, html string, replyTo int64, placeholder string) (int64, error) {
	p := map[string]any{"chat_id": chat, "text": html, "parse_mode": "HTML", "disable_web_page_preview": true,
		"reply_markup": map[string]any{"force_reply": true, "selective": true, "input_field_placeholder": placeholder}}
	if replyTo != 0 {
		p["reply_to_message_id"] = replyTo
		p["allow_sending_without_reply"] = true
	}
	return c.sendParams(ctx, p, html, nil)
}

// sendAs is send; guarded keeps Telegram apps from forwarding or saving it.
func (c *client) sendAs(ctx context.Context, chat int64, html string, replyTo int64, buttons []button, guarded bool) (int64, error) {
	p := map[string]any{"chat_id": chat, "text": html, "parse_mode": "HTML", "disable_web_page_preview": true}
	if guarded {
		p["protect_content"] = true
	}
	if replyTo != 0 {
		p["reply_to_message_id"] = replyTo
		p["allow_sending_without_reply"] = true
	}
	if len(buttons) > 0 {
		p["reply_markup"] = map[string]any{"inline_keyboard": inlineKeyboard(buttons)}
	}
	return c.sendParams(ctx, p, html, buttons)
}

func (c *client) sendParams(ctx context.Context, p map[string]any, html string, buttons []button) (int64, error) {
	var m tgMessage
	var err error
	for try := 0; try < 5; try++ {
		err = c.call(ctx, "sendMessage", p, &m)
		var ae *apiError
		if err == nil || !errors.As(err, &ae) {
			break
		}
		switch {
		case ae.Code == http.StatusTooManyRequests && ae.RetryAfter <= 30*time.Second:
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(ae.RetryAfter):
			}
		case ae.Code == http.StatusBadRequest && isParseError(ae.Desc) && p["parse_mode"] != nil:
			delete(p, "parse_mode")
			p["text"] = clipUnits(plain(html), maxMessage)
		case ae.Code == http.StatusBadRequest && isTooLongError(ae.Desc):
			text := html
			if p["parse_mode"] != nil {
				delete(p, "parse_mode")
				text = plain(html)
			} else if s, ok := p["text"].(string); ok {
				text = s
			}
			p["text"] = clipUnits(text, maxMessage)
		case ae.Code == http.StatusBadRequest && strings.Contains(strings.ToLower(ae.Desc), "url") && p["reply_markup"] != nil:
			keep := nonURLButtons(buttons)
			delete(p, "reply_markup")
			if len(keep) > 0 {
				p["reply_markup"] = map[string]any{"inline_keyboard": inlineKeyboard(keep)}
			}
		case ae.Code == http.StatusBadRequest && isReplyError(ae.Desc) && p["reply_to_message_id"] != nil:
			delete(p, "reply_to_message_id")
			delete(p, "allow_sending_without_reply")
		default:
			return 0, err
		}
	}
	return m.MessageID, err
}

// editRaw makes a single editMessageText call without sleeping on 429, so the
// progress tracker can honour retry_after cleanly. "message is not modified" is
// treated as success.
func (c *client) editRaw(ctx context.Context, chat, msgID int64, text string, htmlMode bool) error {
	p := map[string]any{"chat_id": chat, "message_id": msgID, "text": text, "disable_web_page_preview": true}
	if htmlMode {
		p["parse_mode"] = "HTML"
	}
	err := c.call(ctx, "editMessageText", p, nil)
	var ae *apiError
	if errors.As(err, &ae) && isNotModifiedError(ae) {
		return nil
	}
	return err
}

// edit replaces the text (and optional inline keyboard) of an existing message
// in HTML parse mode, falling back to plain text or non-URL buttons if Telegram
// refuses the markup. "message is not modified" is treated as success.
func (c *client) edit(ctx context.Context, chat, msgID int64, html string, buttons []button) error {
	p := map[string]any{"chat_id": chat, "message_id": msgID, "text": html, "parse_mode": "HTML", "disable_web_page_preview": true}
	if len(buttons) > 0 {
		p["reply_markup"] = map[string]any{"inline_keyboard": [][]button{buttons}}
	}
	var err error
	for try := 0; try < 5; try++ {
		err = c.call(ctx, "editMessageText", p, nil)
		var ae *apiError
		if err == nil || !errors.As(err, &ae) {
			break
		}
		if isNotModifiedError(ae) {
			return nil
		}
		switch {
		case ae.Code == http.StatusTooManyRequests && ae.RetryAfter <= 30*time.Second:
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(ae.RetryAfter):
			}
		case ae.Code == http.StatusBadRequest && isParseError(ae.Desc) && p["parse_mode"] != nil:
			delete(p, "parse_mode")
			p["text"] = clipUnits(plain(html), maxMessage)
		case ae.Code == http.StatusBadRequest && isTooLongError(ae.Desc):
			delete(p, "parse_mode")
			p["text"] = clipUnits(plain(html), maxMessage)
		case ae.Code == http.StatusBadRequest && strings.Contains(strings.ToLower(ae.Desc), "url") && p["reply_markup"] != nil:
			keep := nonURLButtons(buttons)
			delete(p, "reply_markup")
			if len(keep) > 0 {
				p["reply_markup"] = map[string]any{"inline_keyboard": [][]button{keep}}
			}
		default:
			return err
		}
	}
	return err
}

func (c *client) answerCallback(ctx context.Context, id, text string) error {
	return c.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": id, "text": clipRunes(text, 180)}, nil)
}

func (c *client) typing(ctx context.Context, chat int64) {
	_ = c.call(ctx, "sendChatAction", map[string]any{"chat_id": chat, "action": "typing"}, nil)
}

// deleteMessage removes a sensitive message (OTP or /pair code) on a best-effort
// basis: tidying is not the security boundary. It reports whether Telegram
// removed it; in a group that needs an admin bot that may delete messages.
func (c *client) deleteMessage(ctx context.Context, chat, msgID int64) bool {
	if msgID == 0 {
		return false
	}
	return c.removeMessage(ctx, chat, msgID) == nil
}

func (c *client) removeMessage(ctx context.Context, chat, msgID int64) error {
	return c.call(ctx, "deleteMessage", map[string]any{"chat_id": chat, "message_id": msgID}, nil)
}
