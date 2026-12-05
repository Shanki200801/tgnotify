package bot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

const secret = "hook-secret"

// ---- rendering ----

func TestRenderLayout(t *testing.T) {
	r, err := Render(OutMessage{Title: "Sun <6>", Sections: []Section{{Heading: "Work", Lines: []string{"a & b"}}}, Text: "end"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"<b>Sun &lt;6&gt;</b>\n\n<b>Work</b>\na &amp; b\n\nend"}
	if !reflect.DeepEqual(r.Chunks, want) {
		t.Fatalf("got %q", r.Chunks)
	}
	if r.ReplyMarkup != nil {
		t.Fatal("unexpected reply_markup")
	}
}

func TestRenderButtons(t *testing.T) {
	r, err := Render(OutMessage{Text: "x", Buttons: [][]Button{
		{{Label: "Open", URL: "https://x"}, {Label: "Taken", Action: "rem:take:b12"}}, {},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if ActionPrefix != "a:" {
		t.Fatal("prefix")
	}
	b, _ := json.Marshal(r.ReplyMarkup)
	want := `{"inline_keyboard":[[{"text":"Open","url":"https://x"},{"text":"Taken","callback_data":"a:rem:take:b12"}]]}`
	if string(b) != want {
		t.Fatalf("got %s", b)
	}
}

func TestLongRenderSplitsWithoutBreakingEntities(t *testing.T) {
	chunk := strings.Repeat("x & y ", 333) + "zz"
	var secs []Section
	for _, h := range []string{"S1", "S2", "S3"} {
		secs = append(secs, Section{Heading: h, Lines: []string{chunk}})
	}
	r, err := Render(OutMessage{Sections: secs})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Chunks) < 2 {
		t.Fatal("expected split")
	}
	for _, c := range r.Chunks {
		if utf8.RuneCountInString(c) > 4000 {
			t.Fatalf("chunk too long: %d", len(c))
		}
		for i := len(c) - 1; i >= 0 && i > len(c)-6; i-- {
			if c[i] == ';' {
				break
			}
			if c[i] == '&' {
				t.Fatalf("chunk ends inside entity: %q", c[i:])
			}
		}
	}
}

func TestActionTooLongForCallbackData(t *testing.T) {
	action := strings.Repeat("m", 70)
	_, err := Render(OutMessage{Text: "x", Buttons: [][]Button{{{Label: "L", Action: action}}}})
	var te *TransportError
	if !errors.As(err, &te) || !strings.Contains(err.Error(), action[:20]) {
		t.Fatalf("got %v", err)
	}
	// byte check, not rune check: 31 two-byte runes + "a:" = 64 ok, 32 = 66 too long
	if _, err := Render(OutMessage{Text: "x", Buttons: [][]Button{{{Label: "L", Action: strings.Repeat("é", 31)}}}}); err != nil {
		t.Fatalf("64 bytes should pass: %v", err)
	}
	if _, err := Render(OutMessage{Text: "x", Buttons: [][]Button{{{Label: "L", Action: strings.Repeat("é", 32)}}}}); err == nil {
		t.Fatal("66 bytes should fail")
	}
}

func TestHTMLPassthrough(t *testing.T) {
	r, _ := Render(OutMessage{Text: "<i>x</i>", HTML: true})
	if r.Chunks[0] != "<i>x</i>" {
		t.Fatal(r.Chunks)
	}
	r, _ = Render(OutMessage{Text: "<i>x</i>"})
	if r.Chunks[0] != "&lt;i&gt;x&lt;/i&gt;" {
		t.Fatal(r.Chunks)
	}
}

// ---- transport (local stub, never real Telegram) ----

type stubSrv struct {
	mu     sync.Mutex
	calls  []string
	bodies []map[string]interface{}
	script []string
	nextID int
	srv    *httptest.Server
}

func newStub(t *testing.T) *stubSrv {
	s := &stubSrv{nextID: 100}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		parts := strings.Split(r.URL.Path, "/")
		method := parts[len(parts)-1]
		s.calls = append(s.calls, method)
		b, _ := io.ReadAll(r.Body)
		var body map[string]interface{}
		_ = json.Unmarshal(b, &body)
		s.bodies = append(s.bodies, body)
		if len(s.script) > 0 {
			out := s.script[0]
			s.script = s.script[1:]
			_, _ = io.WriteString(w, out)
			return
		}
		var result interface{} = true
		if method == "sendMessage" {
			s.nextID++
			result = map[string]int{"message_id": s.nextID}
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "result": result})
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *stubSrv) tt(t *testing.T, mod func(*TelegramOptions)) *Telegram {
	o := TelegramOptions{Token: "123:ABC", WebhookSecret: secret, ChatID: "42", APIBase: s.srv.URL}
	if mod != nil {
		mod(&o)
	}
	tg, err := NewTelegram(o)
	if err != nil {
		t.Fatal(err)
	}
	return tg
}

func hook(t *testing.T, update interface{}, sec *string) *http.Request {
	b, _ := json.Marshal(update)
	return hookRaw(string(b), sec)
}

func hookRaw(body string, sec *string) *http.Request {
	r := httptest.NewRequest("POST", "https://bot.example/tg/webhook", strings.NewReader(body))
	if sec != nil {
		r.Header.Set("X-Telegram-Bot-Api-Secret-Token", *sec)
	}
	return r
}

func sp(s string) *string { return &s }

type m = map[string]interface{}

func msg(text string, chat int) m {
	return m{"update_id": 1, "message": m{"message_id": 5, "chat": m{"id": chat}, "from": m{"id": 9, "username": "me"}, "text": text}}
}

func tap(data string, chat int) m {
	return m{"update_id": 2, "callback_query": m{"id": "cbq1", "data": data, "from": m{"id": 9, "first_name": "Me"},
		"message": m{"message_id": 77, "chat": m{"id": chat}}}}
}

var bg = context.Background()

func TestSendSplitsAndPutsButtonsLast(t *testing.T) {
	s := newStub(t)
	ref, err := s.tt(t, nil).Send(bg, OutMessage{Text: strings.Repeat("z", 9000), Buttons: [][]Button{{{Label: "Open", URL: "https://x"}}}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*ref, MessageRef{Transport: "telegram", Chat: "42", IDs: []int64{101, 102, 103}}) {
		t.Fatalf("ref %+v", ref)
	}
	if _, ok := s.bodies[0]["reply_markup"]; ok {
		t.Fatal("markup on first chunk")
	}
	if s.bodies[2]["reply_markup"] == nil {
		t.Fatal("no markup on last chunk")
	}
	if s.bodies[0]["parse_mode"] != "HTML" {
		t.Fatal("parse_mode")
	}
	if !reflect.DeepEqual(s.bodies[0]["link_preview_options"], m{"is_disabled": true}) {
		t.Fatal("link preview")
	}
}

func TestSendSilent(t *testing.T) {
	s := newStub(t)
	if _, err := s.tt(t, nil).Send(bg, OutMessage{Text: "hi", Silent: true}, ""); err != nil {
		t.Fatal(err)
	}
	if s.bodies[0]["disable_notification"] != true {
		t.Fatal("not silent")
	}
	if _, err := s.tt(t, nil).Send(bg, OutMessage{Text: "hi"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.bodies[1]["disable_notification"]; ok {
		t.Fatal("silent leaked")
	}
}

func TestSendWithoutChatErrors(t *testing.T) {
	s := newStub(t)
	_, err := s.tt(t, func(o *TelegramOptions) { o.ChatID = "" }).Send(bg, OutMessage{Text: "hi"}, "")
	var te *TransportError
	if !errors.As(err, &te) {
		t.Fatalf("got %v", err)
	}
	if len(s.calls) != 0 {
		t.Fatal("should not call API")
	}
}

func TestEditUsesLastID(t *testing.T) {
	s := newStub(t)
	err := s.tt(t, nil).Edit(bg, MessageRef{Transport: "telegram", Chat: "42", IDs: []int64{7, 8}}, OutMessage{Text: "new"})
	if err != nil {
		t.Fatal(err)
	}
	if s.calls[0] != "editMessageText" || s.bodies[0]["message_id"] != float64(8) || s.bodies[0]["chat_id"] != "42" {
		t.Fatalf("%v %v", s.calls, s.bodies)
	}
	if !reflect.DeepEqual(s.bodies[0]["reply_markup"], m{"inline_keyboard": []interface{}{}}) {
		t.Fatalf("markup %v", s.bodies[0]["reply_markup"])
	}
}

func TestEditTooLong(t *testing.T) {
	s := newStub(t)
	err := s.tt(t, nil).Edit(bg, MessageRef{Chat: "42", IDs: []int64{7}}, OutMessage{Text: strings.Repeat("z", 9000)})
	var te *TransportError
	if !errors.As(err, &te) || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("got %v", err)
	}
}

func TestEditSwallowsNotModified(t *testing.T) {
	s := newStub(t)
	s.script = append(s.script, `{"ok":false,"error_code":400,"description":"Bad Request: message is not modified"}`)
	if err := s.tt(t, nil).Edit(bg, MessageRef{Chat: "42", IDs: []int64{7}}, OutMessage{Text: "same"}); err != nil {
		t.Fatal(err)
	}
}

func TestParseRejectsMissingOrWrongSecret(t *testing.T) {
	tg := newStub(t).tt(t, nil)
	if inc, _ := tg.Parse(hook(t, msg("hi", 42), nil)); inc != nil {
		t.Fatal("missing secret accepted")
	}
	if inc, _ := tg.Parse(hook(t, msg("hi", 42), sp("nope"))); inc != nil {
		t.Fatal("wrong secret accepted")
	}
}

func TestParseDropsForeignChatWhenLocked(t *testing.T) {
	tg := newStub(t).tt(t, nil)
	if inc, _ := tg.Parse(hook(t, msg("hi", 666), sp(secret))); inc != nil {
		t.Fatal("foreign text")
	}
	if inc, _ := tg.Parse(hook(t, tap("a:x", 666), sp(secret))); inc != nil {
		t.Fatal("foreign tap")
	}
}

func TestParseAcceptsAnyChatWhenUnlocked(t *testing.T) {
	tg := newStub(t).tt(t, func(o *TelegramOptions) { o.ChatID = "" })
	inc, _ := tg.Parse(hook(t, msg("/start abc", 666), sp(secret)))
	if inc == nil || inc.Kind != KindCommand || inc.Chat != "666" {
		t.Fatalf("%+v", inc)
	}
}

func TestParseCommandNormalisesName(t *testing.T) {
	tg := newStub(t).tt(t, nil)
	inc, _ := tg.Parse(hook(t, msg("/Digest@my_bot  now ", 42), sp(secret)))
	if inc == nil || inc.Kind != KindCommand || inc.Name != "digest" || inc.Args != "now" || inc.From != "me" || inc.Transport != "telegram" {
		t.Fatalf("%+v", inc)
	}
	inc, _ = tg.Parse(hook(t, msg("/start", 42), sp(secret)))
	if inc == nil || inc.Name != "start" || inc.Args != "" {
		t.Fatalf("%+v", inc)
	}
}

func TestParseText(t *testing.T) {
	tg := newStub(t).tt(t, nil)
	inc, _ := tg.Parse(hook(t, msg("buy milk", 42), sp(secret)))
	if inc == nil || inc.Kind != KindText || inc.Text != "buy milk" || inc.Chat != "42" || inc.Raw == nil {
		t.Fatalf("%+v", inc)
	}
}

func TestParseActionStripsPrefix(t *testing.T) {
	tg := newStub(t).tt(t, nil)
	inc, _ := tg.Parse(hook(t, tap("a:rem:take:b12", 42), sp(secret)))
	if inc == nil || inc.Kind != KindAction || inc.Action != "rem:take:b12" || inc.AckID != "cbq1" || inc.From != "Me" {
		t.Fatalf("%+v", inc)
	}
	if !reflect.DeepEqual(inc.Ref, MessageRef{Transport: "telegram", Chat: "42", IDs: []int64{77}}) {
		t.Fatalf("ref %+v", inc.Ref)
	}
}

func TestParseIgnoresOtherUpdates(t *testing.T) {
	tg := newStub(t).tt(t, nil)
	cases := []interface{}{
		m{"update_id": 3, "edited_message": msg("x", 42)["message"]},
		m{"update_id": 4, "my_chat_member": m{"chat": m{"id": 42}}},
		m{"update_id": 5, "message": m{"message_id": 1, "chat": m{"id": 42}, "photo": []interface{}{m{}}}},
		tap("tg:abcd1234:0", 42),
		m{"message": "weird"},
		m{"message": m{"text": "no chat"}},
		m{"callback_query": m{"id": "q", "data": "a:x"}},
		[]interface{}{1, 2},
		"str",
		nil,
	}
	for i, c := range cases {
		if inc, err := tg.Parse(hook(t, c, sp(secret))); inc != nil || err != nil {
			t.Fatalf("case %d: %+v %v", i, inc, err)
		}
	}
	if inc, _ := tg.Parse(hookRaw("not json", sp(secret))); inc != nil {
		t.Fatal("non-json accepted")
	}
}

func TestAckCallsAnswerCallbackQuery(t *testing.T) {
	s := newStub(t)
	tg := s.tt(t, nil)
	inc, _ := tg.Parse(hook(t, tap("a:x", 42), sp(secret)))
	if err := tg.Ack(bg, inc, "Saved"); err != nil {
		t.Fatal(err)
	}
	if s.calls[0] != "answerCallbackQuery" || !reflect.DeepEqual(s.bodies[0], m{"callback_query_id": "cbq1", "text": "Saved"}) {
		t.Fatalf("%v %v", s.calls, s.bodies)
	}
	if err := tg.Ack(bg, inc, ""); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.bodies[1], m{"callback_query_id": "cbq1"}) {
		t.Fatalf("%v", s.bodies[1])
	}
	txt, _ := tg.Parse(hook(t, msg("hi", 42), sp(secret)))
	if err := tg.Ack(bg, txt, ""); err != nil {
		t.Fatal(err)
	}
	if len(s.calls) != 2 {
		t.Fatal("ack on non-action called API")
	}
}

func TestSetWebhookDeleteWebhookSetCommands(t *testing.T) {
	s := newStub(t)
	tg := s.tt(t, nil)
	if err := tg.SetWebhook(bg, "https://bot.example/tg/webhook"); err != nil {
		t.Fatal(err)
	}
	want := m{"url": "https://bot.example/tg/webhook", "secret_token": secret,
		"allowed_updates": []interface{}{"message", "callback_query"}, "drop_pending_updates": true}
	if s.calls[0] != "setWebhook" || !reflect.DeepEqual(s.bodies[0], want) {
		t.Fatalf("%v", s.bodies[0])
	}
	if err := tg.DeleteWebhook(bg); err != nil {
		t.Fatal(err)
	}
	if s.calls[1] != "deleteWebhook" || !reflect.DeepEqual(s.bodies[1], m{"drop_pending_updates": true}) {
		t.Fatalf("%v", s.bodies[1])
	}
	if err := tg.SetCommands(bg, []Command{{Command: "start", Description: "Begin"}}); err != nil {
		t.Fatal(err)
	}
	if s.calls[2] != "setMyCommands" || !reflect.DeepEqual(s.bodies[2], m{"commands": []interface{}{m{"command": "start", "description": "Begin"}}}) {
		t.Fatalf("%v", s.bodies[2])
	}
}

func TestRetry429ThenSucceeds(t *testing.T) {
	s := newStub(t)
	s.script = append(s.script, `{"ok":false,"error_code":429,"parameters":{"retry_after":0}}`)
	ref, err := s.tt(t, nil).Send(bg, OutMessage{Text: "hi"}, "")
	if err != nil || len(ref.IDs) != 1 {
		t.Fatalf("%v %v", ref, err)
	}
	if !reflect.DeepEqual(s.calls, []string{"sendMessage", "sendMessage"}) {
		t.Fatal(s.calls)
	}
}

func TestRetry429GivesUpAfterThree(t *testing.T) {
	s := newStub(t)
	for i := 0; i < 5; i++ {
		s.script = append(s.script, `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":0}}`)
	}
	_, err := s.tt(t, nil).Send(bg, OutMessage{Text: "hi"}, "")
	if err == nil || !strings.Contains(err.Error(), "sendMessage failed (429)") {
		t.Fatalf("%v", err)
	}
	if len(s.calls) != 4 {
		t.Fatalf("calls %d", len(s.calls))
	}
}

func TestErrorsRedactToken(t *testing.T) {
	tg, _ := NewTelegram(TelegramOptions{Token: "123:ABC", WebhookSecret: secret, ChatID: "1", APIBase: "http://127.0.0.1:1"})
	_, err := tg.Send(bg, OutMessage{Text: "hi"}, "")
	var te *TransportError
	if !errors.As(err, &te) || strings.Contains(err.Error(), "123:ABC") || strings.Contains(err.Error(), "123%3AABC") {
		t.Fatalf("leak or wrong type: %v", err)
	}
	s := newStub(t)
	s.script = append(s.script, `{"ok":false,"error_code":401,"description":"Unauthorized for bot123:ABC and 123%3AABC"}`)
	_, err = s.tt(t, nil).Send(bg, OutMessage{Text: "hi"}, "")
	if err == nil || strings.Contains(err.Error(), "123:ABC") || strings.Contains(err.Error(), "123%3AABC") || !strings.Contains(err.Error(), "401") {
		t.Fatalf("%v", err)
	}
}

func TestConstructorFailsClosed(t *testing.T) {
	ok := TelegramOptions{Token: "123:ABC", WebhookSecret: "hook-secret"}
	bads := []TelegramOptions{}
	for _, mod := range []func(*TelegramOptions){
		func(o *TelegramOptions) { o.WebhookSecret = "" },
		func(o *TelegramOptions) { o.WebhookSecret = "has space" },
		func(o *TelegramOptions) { o.WebhookSecret = strings.Repeat("x", 257) },
		func(o *TelegramOptions) { o.Token = "" },
		func(o *TelegramOptions) { o.Token = " " },
		func(o *TelegramOptions) { o.WebhookSecret = "ok\n" },
	} {
		o := ok
		mod(&o)
		bads = append(bads, o)
	}
	for i, o := range bads {
		_, err := NewTelegram(o)
		var te *TransportError
		if !errors.As(err, &te) {
			t.Fatalf("case %d: got %v", i, err)
		}
	}
	if _, err := NewTelegram(ok); err != nil {
		t.Fatal(err)
	}
}
