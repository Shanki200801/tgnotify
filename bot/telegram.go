package bot

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/shanki200801/tgnotify"
)

// ActionPrefix is prepended to action buttons' callback_data. It is distinct
// from the poller's `tg:<nonce>:<idx>`.
const ActionPrefix = "a:"

// DefaultAPIBase is the Telegram Bot API base URL.
const DefaultAPIBase = "https://api.telegram.org"

const (
	maxCallbackBytes = 64
	maxText          = 4000
	maxRetries       = 3
	maxBody          = 1 << 20
)

var (
	secretRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)
	cmdRE    = regexp.MustCompile(`^/([A-Za-z0-9_]+)(?:@\S+)?(?:\s+([\s\S]*))?$`)
)

// InlineButton is one Telegram inline keyboard button.
type InlineButton struct {
	Text         string `json:"text"`
	URL          string `json:"url,omitempty"`
	CallbackData string `json:"callback_data,omitempty"`
}

// ReplyMarkup is Telegram's inline keyboard markup.
type ReplyMarkup struct {
	InlineKeyboard [][]InlineButton `json:"inline_keyboard"`
}

// Rendered is a message rendered for Telegram. ReplyMarkup is nil when there
// are no buttons.
type Rendered struct {
	Chunks      []string
	ReplyMarkup *ReplyMarkup
}

func renderButton(b Button) (InlineButton, error) {
	if (b.URL == "") == (b.Action == "") {
		return InlineButton{}, &TransportError{fmt.Sprintf("button %q needs exactly one of URL or Action", b.Label)}
	}
	if b.URL != "" {
		return InlineButton{Text: b.Label, URL: b.URL}, nil
	}
	data := ActionPrefix + b.Action
	if len(data) > maxCallbackBytes {
		r := []rune(b.Action)
		if len(r) > 20 {
			r = r[:20]
		}
		return InlineButton{}, &TransportError{fmt.Sprintf(
			"action %q… exceeds Telegram's %d-byte callback_data", string(r), maxCallbackBytes)}
	}
	return InlineButton{Text: b.Label, CallbackData: data}, nil
}

// Render lays out msg as Telegram HTML chunks plus inline keyboard markup.
func Render(msg OutMessage) (*Rendered, error) {
	esc := tgnotify.EscapeHTML
	if msg.HTML {
		esc = func(s string) string { return s }
	}
	var blocks []string
	add := func(s string) {
		if s != "" {
			blocks = append(blocks, s)
		}
	}
	if msg.Title != "" {
		add("<b>" + esc(msg.Title) + "</b>")
	}
	for _, s := range msg.Sections {
		var lines []string
		if s.Heading != "" {
			lines = append(lines, "<b>"+esc(s.Heading)+"</b>")
		}
		for _, l := range s.Lines {
			lines = append(lines, esc(l))
		}
		add(strings.Join(lines, "\n"))
	}
	if msg.Text != "" {
		add(esc(msg.Text))
	}
	var rows [][]InlineButton
	for _, row := range msg.Buttons {
		var out []InlineButton
		for _, b := range row {
			ib, err := renderButton(b)
			if err != nil {
				return nil, err
			}
			out = append(out, ib)
		}
		if len(out) > 0 {
			rows = append(rows, out)
		}
	}
	r := &Rendered{Chunks: tgnotify.Split(strings.Join(blocks, "\n\n"), maxText)}
	if len(rows) > 0 {
		r.ReplyMarkup = &ReplyMarkup{InlineKeyboard: rows}
	}
	return r, nil
}

// TelegramOptions configures a Telegram transport.
type TelegramOptions struct {
	Token         string
	WebhookSecret string // sent as secret_token; every webhook request must carry it
	ChatID        string // lock to one chat; empty accepts any chat (linking phase)
	APIBase       string
	HTTPClient    *http.Client // optional
}

// Command is a bot command for SetCommands.
type Command struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// Telegram is the Telegram Bot API webhook transport.
type Telegram struct {
	token, secret, chatID, apiBase string
	client                         *http.Client
}

var _ Transport = (*Telegram)(nil)

// NewTelegram builds the transport. It fails closed on a blank token or an
// invalid webhook secret.
func NewTelegram(o TelegramOptions) (*Telegram, error) {
	tok := strings.TrimSpace(o.Token)
	if tok == "" {
		return nil, &TransportError{"Telegram: token is required"}
	}
	if !secretRE.MatchString(o.WebhookSecret) {
		return nil, &TransportError{"Telegram: webhook secret must be 1-256 chars of A-Z a-z 0-9 _ -"}
	}
	base := o.APIBase
	if base == "" {
		base = DefaultAPIBase
	}
	c := o.HTTPClient
	if c == nil {
		c = &http.Client{Timeout: 60 * time.Second}
	}
	return &Telegram{
		token: tok, secret: o.WebhookSecret, chatID: strings.TrimSpace(o.ChatID),
		apiBase: strings.TrimRight(base, "/"), client: c,
	}, nil
}

// Name returns "telegram".
func (t *Telegram) Name() string { return "telegram" }

func (t *Telegram) redact(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, t.token, "<token>"), url.QueryEscape(t.token), "<token>")
}

func (t *Telegram) fail(format string, a ...interface{}) error {
	return &TransportError{t.redact(fmt.Sprintf(format, a...))}
}

// Call invokes a Bot API method and returns its result, retrying 429s up to
// 3 times after retry_after seconds.
func (t *Telegram) Call(ctx context.Context, method string, params map[string]interface{}) (json.RawMessage, error) {
	if params == nil {
		params = map[string]interface{}{}
	}
	body, err := json.Marshal(params)
	if err != nil {
		return nil, t.fail("%s: %v", method, err)
	}
	endpoint := t.apiBase + "/bot" + t.token + "/" + method
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, t.fail("%s: %v", method, err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := t.client.Do(req)
		if err != nil {
			return nil, t.fail("%s: %v", method, err)
		}
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if rerr != nil {
			return nil, t.fail("%s: %v", method, rerr)
		}
		var res struct {
			OK          bool            `json:"ok"`
			Result      json.RawMessage `json:"result"`
			ErrorCode   int             `json:"error_code"`
			Description string          `json:"description"`
			Parameters  struct {
				RetryAfter float64 `json:"retry_after"`
			} `json:"parameters"`
		}
		if json.Unmarshal(raw, &res) != nil {
			res.OK, res.ErrorCode, res.Description = false, resp.StatusCode, "non-JSON response"
		}
		if res.OK {
			return res.Result, nil
		}
		if res.ErrorCode == 429 && attempt < maxRetries {
			wait := time.Duration(res.Parameters.RetryAfter * float64(time.Second))
			if wait < 0 {
				wait = 0
			}
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return nil, t.fail("%s: %v", method, ctx.Err())
			}
			continue
		}
		return nil, t.fail("%s failed (%d): %s", method, res.ErrorCode, res.Description)
	}
}

// Send renders and sends msg to chat (or the configured ChatID), one
// sendMessage per chunk, with buttons on the last chunk only.
func (t *Telegram) Send(ctx context.Context, msg OutMessage, chat string) (*MessageRef, error) {
	to := chat
	if to == "" {
		to = t.chatID
	}
	if to == "" {
		return nil, &TransportError{"send: no chat (pass one or set ChatID)"}
	}
	r, err := Render(msg)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(r.Chunks))
	for i, chunk := range r.Chunks {
		p := map[string]interface{}{
			"chat_id": to, "text": chunk, "parse_mode": "HTML",
			"link_preview_options": map[string]interface{}{"is_disabled": true},
		}
		if msg.Silent {
			p["disable_notification"] = true
		}
		if i == len(r.Chunks)-1 && r.ReplyMarkup != nil {
			p["reply_markup"] = r.ReplyMarkup
		}
		raw, err := t.Call(ctx, "sendMessage", p)
		if err != nil {
			return nil, err
		}
		var sent struct {
			MessageID int64 `json:"message_id"`
		}
		if err := json.Unmarshal(raw, &sent); err != nil {
			return nil, t.fail("sendMessage: bad result: %v", err)
		}
		ids = append(ids, sent.MessageID)
	}
	return &MessageRef{Transport: t.Name(), Chat: to, IDs: ids}, nil
}

// Edit replaces the last message of ref. The render must be a single chunk;
// "message is not modified" is swallowed.
func (t *Telegram) Edit(ctx context.Context, ref MessageRef, msg OutMessage) error {
	r, err := Render(msg)
	if err != nil {
		return err
	}
	if len(r.Chunks) > 1 {
		return &TransportError{"edit: message too long for a single Telegram message"}
	}
	if len(ref.IDs) == 0 {
		return &TransportError{"edit: ref has no message ids"}
	}
	var markup interface{} = &ReplyMarkup{InlineKeyboard: [][]InlineButton{}}
	if r.ReplyMarkup != nil {
		markup = r.ReplyMarkup
	}
	_, err = t.Call(ctx, "editMessageText", map[string]interface{}{
		"chat_id": ref.Chat, "message_id": ref.IDs[len(ref.IDs)-1], "text": r.Chunks[0], "parse_mode": "HTML",
		"link_preview_options": map[string]interface{}{"is_disabled": true},
		"reply_markup":         markup,
	})
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "message is not modified") {
		return nil
	}
	return err
}

// idString renders a JSON id (number or string) as a string.
func idString(v interface{}) (string, bool) {
	switch x := v.(type) {
	case json.Number:
		return x.String(), true
	case string:
		return x, x != ""
	}
	return "", false
}

func who(from interface{}) string {
	f, _ := from.(map[string]interface{})
	if s, _ := f["username"].(string); s != "" {
		return s
	}
	if s, _ := f["first_name"].(string); s != "" {
		return s
	}
	s, _ := idString(f["id"])
	return s
}

func asMap(v interface{}) map[string]interface{} {
	m, _ := v.(map[string]interface{})
	return m
}

// Parse authenticates and decodes a webhook request. It returns nil (and a
// nil error) for anything not authentic, not understood, or not allowed.
func (t *Telegram) Parse(r *http.Request) (*Incoming, error) {
	got := r.Header.Get("X-Telegram-Bot-Api-Secret-Token")
	if subtle.ConstantTimeCompare([]byte(got), []byte(t.secret)) != 1 {
		return nil, nil
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBody))
	dec.UseNumber()
	var v interface{}
	if dec.Decode(&v) != nil {
		return nil, nil
	}
	u := asMap(v)
	if u == nil {
		return nil, nil
	}
	allowed := func(chat string) bool { return t.chatID == "" || chat == t.chatID }

	if m := asMap(u["message"]); m != nil {
		if text, ok := m["text"].(string); ok {
			chat, ok := idString(asMap(m["chat"])["id"])
			if !ok || !allowed(chat) {
				return nil, nil
			}
			inc := &Incoming{Transport: t.Name(), Chat: chat, From: who(m["from"]), Raw: u}
			if c := cmdRE.FindStringSubmatch(strings.TrimSpace(text)); c != nil {
				inc.Kind, inc.Name, inc.Args = KindCommand, strings.ToLower(c[1]), strings.TrimSpace(c[2])
			} else {
				inc.Kind, inc.Text = KindText, text
			}
			return inc, nil
		}
	}
	if q := asMap(u["callback_query"]); q != nil {
		data, _ := q["data"].(string)
		m := asMap(q["message"])
		if strings.HasPrefix(data, ActionPrefix) && m != nil {
			chat, ok := idString(asMap(m["chat"])["id"])
			mid, ok2 := m["message_id"].(json.Number)
			id, err := mid.Int64()
			ack, ok3 := idString(q["id"])
			if !ok || !ok2 || err != nil || !ok3 || !allowed(chat) {
				return nil, nil
			}
			return &Incoming{
				Transport: t.Name(), Chat: chat, From: who(q["from"]), Raw: u, Kind: KindAction,
				Action: strings.TrimPrefix(data, ActionPrefix),
				Ref:    MessageRef{Transport: t.Name(), Chat: chat, IDs: []int64{id}},
				AckID:  ack,
			}, nil
		}
	}
	return nil, nil
}

// Ack answers a callback query (stops the client spinner). No-op for
// non-action events.
func (t *Telegram) Ack(ctx context.Context, inc *Incoming, toast string) error {
	if inc == nil || inc.Kind != KindAction {
		return nil
	}
	p := map[string]interface{}{"callback_query_id": inc.AckID}
	if toast != "" {
		p["text"] = toast
	}
	_, err := t.Call(ctx, "answerCallbackQuery", p)
	return err
}

// SetWebhook registers url with the configured secret.
func (t *Telegram) SetWebhook(ctx context.Context, url string) error {
	_, err := t.Call(ctx, "setWebhook", map[string]interface{}{
		"url": url, "secret_token": t.secret,
		"allowed_updates": []string{"message", "callback_query"}, "drop_pending_updates": true,
	})
	return err
}

// DeleteWebhook removes the webhook, dropping pending updates.
func (t *Telegram) DeleteWebhook(ctx context.Context) error {
	_, err := t.Call(ctx, "deleteWebhook", map[string]interface{}{"drop_pending_updates": true})
	return err
}

// SetCommands publishes the bot's command menu.
func (t *Telegram) SetCommands(ctx context.Context, cmds []Command) error {
	_, err := t.Call(ctx, "setMyCommands", map[string]interface{}{"commands": cmds})
	return err
}
