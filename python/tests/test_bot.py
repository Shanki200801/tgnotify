import json
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer

import pytest

from tgnotify.bot import (
    Button, Incoming, MessageRef, OutMessage, Router, Section, TelegramTransport,
    TransportError, render_telegram,
)

SECRET = "hook-secret"
HDR = "X-Telegram-Bot-Api-Secret-Token"

# ---- rendering ----------------------------------------------------------------


def test_render_layout():
    chunks, markup = render_telegram(OutMessage(
        title="Sun <6>", sections=[Section(heading="Work", lines=["a & b"])], text="end"))
    assert chunks == ["<b>Sun &lt;6&gt;</b>\n\n<b>Work</b>\na &amp; b\n\nend"]
    assert markup is None


def test_render_buttons():
    _, markup = render_telegram(OutMessage(text="x", buttons=[[
        Button("Open", url="https://x"), Button("Taken", action="rem:take:b12")]]))
    assert markup == {"inline_keyboard": [[
        {"text": "Open", "url": "https://x"},
        {"text": "Taken", "callback_data": "a:rem:take:b12"}]]}


def test_render_drops_empty_rows():
    _, markup = render_telegram(OutMessage(text="x", buttons=[[]]))
    assert markup is None


def test_long_render_splits_without_breaking_entities():
    chunk = "x & y " * 333 + "zz"
    chunks, _ = render_telegram(OutMessage(
        sections=[Section(heading="S%d" % i, lines=[chunk]) for i in (1, 2, 3)]))
    assert len(chunks) > 1
    for c in chunks:
        assert len(c) <= 4000
        import re
        assert not re.search(r"&[a-z]*$", c)


def test_action_too_long_for_callback_data_raises():
    action = "m" * 70
    with pytest.raises(TransportError) as e:
        render_telegram(OutMessage(text="x", buttons=[[Button("L", action=action)]]))
    assert action[:20] in str(e.value)


def test_action_byte_limit_is_utf8_bytes():
    # 31 two-byte chars + "a:" = 64 bytes ok; 32 -> 66 bytes too long
    render_telegram(OutMessage(text="x", buttons=[[Button("L", action="é" * 31)]]))
    with pytest.raises(TransportError):
        render_telegram(OutMessage(text="x", buttons=[[Button("L", action="é" * 32)]]))


def test_html_passthrough():
    assert render_telegram(OutMessage(text="<i>x</i>", html=True))[0][0] == "<i>x</i>"
    assert render_telegram(OutMessage(text="<i>x</i>"))[0][0] == "&lt;i&gt;x&lt;/i&gt;"


# ---- transport (local stub, never real Telegram) -------------------------------


class Stub:
    def __init__(self):
        self.reset()

    def reset(self):
        self.calls, self.bodies, self.script, self.next_id = [], [], [], 100


@pytest.fixture
def env():
    stub = Stub()

    class H(BaseHTTPRequestHandler):
        def log_message(self, *a):
            pass

        def do_POST(self):
            method = self.path.rsplit("/", 1)[-1]
            raw = self.rfile.read(int(self.headers.get("Content-Length", 0)))
            stub.calls.append(method)
            stub.bodies.append(json.loads(raw or b"{}"))
            if stub.script:
                out = json.dumps(stub.script.pop(0)).encode()
            else:
                result = True
                if method == "sendMessage":
                    stub.next_id += 1
                    result = {"message_id": stub.next_id}
                out = json.dumps({"ok": True, "result": result}).encode()
            self.send_response(200)
            self.send_header("Content-Length", str(len(out)))
            self.end_headers()
            self.wfile.write(out)

    srv = HTTPServer(("127.0.0.1", 0), H)
    threading.Thread(target=srv.serve_forever, kwargs={"poll_interval": 0.02}, daemon=True).start()
    base = "http://127.0.0.1:%d" % srv.server_port
    yield stub, base
    srv.shutdown()
    srv.server_close()


def make(base, **o):
    kw = dict(token="123:ABC", webhook_secret=SECRET, chat_id="42", api_base=base)
    kw.update(o)
    return TelegramTransport(**kw)


def hook(update, secret=SECRET):
    headers = {} if secret is None else {HDR: secret}
    return headers, json.dumps(update).encode()


def msg(text, chat=42):
    return {"update_id": 1, "message": {"message_id": 5, "chat": {"id": chat},
                                        "from": {"id": 9, "username": "me"}, "text": text}}


def tap(data, chat=42):
    return {"update_id": 2, "callback_query": {
        "id": "cbq1", "data": data, "from": {"id": 9, "first_name": "Me"},
        "message": {"message_id": 77, "chat": {"id": chat}}}}


def test_send_splits_and_puts_buttons_last(env):
    stub, base = env
    ref = make(base).send(OutMessage(text="z" * 9000, buttons=[[Button("Open", url="https://x")]]))
    assert ref == MessageRef(transport="telegram", chat="42", ids=[101, 102, 103])
    assert "reply_markup" not in stub.bodies[0]
    assert stub.bodies[2]["reply_markup"]
    assert stub.bodies[0]["parse_mode"] == "HTML"
    assert stub.bodies[0]["link_preview_options"] == {"is_disabled": True}
    assert "disable_notification" not in stub.bodies[0]


def test_send_silent_sets_disable_notification(env):
    stub, base = env
    make(base).send(OutMessage(text="hi", silent=True))
    assert stub.bodies[0]["disable_notification"] is True


def test_send_without_any_chat_raises(env):
    _, base = env
    with pytest.raises(TransportError):
        make(base, chat_id=None).send(OutMessage(text="hi"))


def test_send_explicit_chat_overrides(env):
    stub, base = env
    ref = make(base).send(OutMessage(text="hi"), "7")
    assert stub.bodies[0]["chat_id"] == "7" and ref.chat == "7"


def test_edit_uses_last_id(env):
    stub, base = env
    make(base).edit(MessageRef("telegram", "42", [7, 8]), OutMessage(text="new"))
    assert stub.calls[0] == "editMessageText"
    assert stub.bodies[0]["message_id"] == 8
    assert stub.bodies[0]["chat_id"] == "42"
    assert stub.bodies[0]["reply_markup"] == {"inline_keyboard": []}


def test_edit_too_long_raises(env):
    _, base = env
    with pytest.raises(TransportError, match="too long"):
        make(base).edit(MessageRef("telegram", "42", [7]), OutMessage(text="z" * 9000))


def test_edit_swallows_not_modified(env):
    stub, base = env
    stub.script.append({"ok": False, "error_code": 400,
                        "description": "Bad Request: message is not modified"})
    make(base).edit(MessageRef("telegram", "42", [7]), OutMessage(text="same"))


def test_parse_rejects_missing_or_wrong_secret(env):
    _, base = env
    t = make(base)
    assert t.parse(*hook(msg("hi"), None)) is None
    assert t.parse(*hook(msg("hi"), "nope")) is None


def test_parse_header_lookup_case_insensitive(env):
    _, base = env
    body = json.dumps(msg("hi")).encode()
    inc = make(base).parse({HDR.lower(): SECRET}, body)
    assert inc is not None and inc.kind == "text"


def test_parse_drops_foreign_chat_when_locked(env):
    _, base = env
    t = make(base)
    assert t.parse(*hook(msg("hi", 666))) is None
    assert t.parse(*hook(tap("a:x", 666))) is None


def test_parse_accepts_any_chat_when_unlocked(env):
    _, base = env
    inc = make(base, chat_id=None).parse(*hook(msg("/start abc", 666)))
    assert inc.kind == "command" and inc.chat == "666"


def test_parse_command_normalises_name(env):
    _, base = env
    inc = make(base).parse(*hook(msg("/Digest@my_bot  now ")))
    assert inc.kind == "command"
    assert inc.name == "digest"
    assert inc.args == "now"
    assert inc.from_ == "me"
    assert inc.transport == "telegram"


def test_parse_text(env):
    _, base = env
    inc = make(base).parse(*hook(msg("buy milk")))
    assert inc.kind == "text" and inc.text == "buy milk" and inc.chat == "42"
    assert inc.raw["update_id"] == 1


def test_parse_action_strips_prefix(env):
    _, base = env
    inc = make(base).parse(*hook(tap("a:rem:take:b12")))
    assert inc.kind == "action"
    assert inc.action == "rem:take:b12"
    assert inc.ref == MessageRef("telegram", "42", [77])
    assert inc.ack_id == "cbq1"
    assert inc.from_ == "Me"


def test_parse_ignores_other_updates(env):
    _, base = env
    t = make(base)
    assert t.parse(*hook({"update_id": 3, "edited_message": msg("x")["message"]})) is None
    assert t.parse(*hook({"update_id": 4, "my_chat_member": {"chat": {"id": 42}}})) is None
    assert t.parse(*hook({"update_id": 5, "message": {
        "message_id": 1, "chat": {"id": 42}, "photo": [{}]}})) is None
    assert t.parse(*hook(tap("tg:abcd1234:0"))) is None
    assert t.parse({HDR: SECRET}, b"not json") is None
    assert t.parse({HDR: SECRET}, b"\xff\xfe") is None
    assert t.parse({HDR: SECRET}, b"[1, 2]") is None
    assert t.parse({HDR: SECRET}, b"null") is None


def test_ack_calls_answer_callback_query(env):
    stub, base = env
    t = make(base)
    t.ack(t.parse(*hook(tap("a:x"))), "Saved")
    assert stub.calls[0] == "answerCallbackQuery"
    assert stub.bodies[0] == {"callback_query_id": "cbq1", "text": "Saved"}
    t.ack(t.parse(*hook(tap("a:x"))))
    assert stub.bodies[1] == {"callback_query_id": "cbq1"}
    t.ack(t.parse(*hook(msg("hi"))))
    assert len(stub.calls) == 2


def test_set_webhook_sends_secret_token_and_allowed_updates(env):
    stub, base = env
    make(base).set_webhook("https://bot.example/tg/webhook")
    assert stub.calls[0] == "setWebhook"
    assert stub.bodies[0] == {
        "url": "https://bot.example/tg/webhook", "secret_token": SECRET,
        "allowed_updates": ["message", "callback_query"], "drop_pending_updates": True}


def test_delete_webhook_and_set_commands(env):
    stub, base = env
    t = make(base)
    t.delete_webhook()
    t.set_commands([{"command": "a", "description": "b"}])
    assert stub.calls == ["deleteWebhook", "setMyCommands"]
    assert stub.bodies[0] == {"drop_pending_updates": True}
    assert stub.bodies[1] == {"commands": [{"command": "a", "description": "b"}]}


def test_429_retried_then_succeeds(env):
    stub, base = env
    stub.script.append({"ok": False, "error_code": 429, "parameters": {"retry_after": 0}})
    ref = make(base).send(OutMessage(text="hi"))
    assert stub.calls == ["sendMessage", "sendMessage"]
    assert len(ref.ids) == 1


def test_429_gives_up_after_three_retries(env):
    stub, base = env
    for _ in range(5):
        stub.script.append({"ok": False, "error_code": 429, "parameters": {"retry_after": 0}})
    with pytest.raises(TransportError, match="429"):
        make(base).send(OutMessage(text="hi"))
    assert len(stub.calls) == 4


def test_errors_redact_token_in_raw_and_encoded_form(env):
    stub, base = env
    t = TelegramTransport("123:ABC", SECRET, "1", "http://127.0.0.1:1")
    with pytest.raises(TransportError) as e:
        t.send(OutMessage(text="hi"))
    assert "123:ABC" not in str(e.value) and "123%3AABC" not in str(e.value)
    stub.script.append({"ok": False, "error_code": 401,
                        "description": "Unauthorized for bot123:ABC and 123%3AABC"})
    with pytest.raises(TransportError) as e:
        make(base).send(OutMessage(text="hi"))
    assert "123:ABC" not in str(e.value) and "123%3AABC" not in str(e.value)
    assert "401" in str(e.value) and "<token>" in str(e.value)


def test_constructor_rejects_missing_or_invalid_secret_and_token():
    ok = dict(token="123:ABC", webhook_secret="hook-secret")
    for bad in [
        dict(ok, webhook_secret=None), dict(ok, webhook_secret=""),
        dict(ok, webhook_secret="has space"), dict(ok, webhook_secret="x" * 257),
        dict(ok, token=None), dict(ok, token=" "),
    ]:
        with pytest.raises(TransportError):
            TelegramTransport(**bad)
    TelegramTransport(**ok)


def test_api_base_trailing_slash_and_token_trimmed(env):
    stub, base = env
    make(base + "//", token=" 123:ABC ").send(OutMessage(text="hi"))
    assert stub.calls == ["sendMessage"]


# ---- router -------------------------------------------------------------------

BASE = dict(transport="telegram", chat="42", from_="me", raw={})


def cmd(name, args=""):
    return Incoming(kind="command", name=name, args=args, **BASE)


def act(action):
    return Incoming(kind="action", action=action, ack_id="q",
                    ref=MessageRef("telegram", "42", [1]), **BASE)


def txt(text):
    return Incoming(kind="text", text=text, **BASE)


def test_command_dispatch_passes_incoming_and_ctx():
    seen = []
    r = Router().command("digest", lambda inc, ctx: seen.append((inc.args, ctx["n"])))
    assert r.handle(cmd("digest", "now"), {"n": 1}) is True
    assert seen == [("now", 1)]


def test_action_longest_prefix_wins():
    seen = []
    r = (Router().action("rem:", lambda i, c: seen.append("short"))
         .action("rem:take:", lambda i, c: seen.append("long")))
    r.handle(act("rem:take:b12"), {})
    r.handle(act("rem:snooze"), {})
    assert seen == ["long", "short"]


def test_text_handler():
    got = []
    r = Router().text(lambda inc, ctx: got.append(inc.text))
    assert r.handle(txt("buy milk"), {}) is True
    assert got == ["buy milk"]


def test_unknown_command_and_unmatched_action_go_to_fallback():
    seen = []
    r = Router().command("lc", lambda i, c: seen.append("lc")).fallback(lambda i, c: seen.append(i.kind))
    assert r.handle(cmd("nope"), {}) is True
    assert r.handle(act("x:y"), {}) is True
    assert seen == ["command", "action"]


def test_no_handler_and_no_fallback_returns_false():
    r = Router()
    assert r.handle(cmd("nope"), {}) is False
    assert r.handle(txt("hi"), {}) is False


def test_duplicate_command_raises():
    r = Router().command("lc", lambda i, c: None)
    with pytest.raises(Exception, match="lc"):
        r.command("LC", lambda i, c: None)
