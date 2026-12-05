"""tgnotify.bot: webhook-bot messaging SDK (Telegram transport + router).

Python port of ts/core.ts, ts/telegram.ts and ts/router.ts; behaviour is
bound by docs/messaging-contract.md. Stdlib only, synchronous (urllib).
"""
from __future__ import annotations

import hmac
import json
import re
import time
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass, field
from typing import Any, Callable, Dict, List, Mapping, Optional, Tuple

from . import escape_html, split_text

ACTION_PREFIX = "a:"
DEFAULT_API_BASE = "https://api.telegram.org"
MAX_CALLBACK_BYTES = 64
_SECRET_RE = re.compile(r"^[A-Za-z0-9_-]{1,256}\Z")
_CMD_RE = re.compile(r"^/([A-Za-z0-9_]+)(?:@\S+)?(?:\s+([\s\S]*))?$")
_SECRET_HEADER = "x-telegram-bot-api-secret-token"


class TransportError(Exception):
    """The single error type for every messaging failure."""


@dataclass
class Button:
    label: str
    url: Optional[str] = None
    action: Optional[str] = None


@dataclass
class Section:
    heading: Optional[str] = None
    lines: List[str] = field(default_factory=list)


@dataclass
class OutMessage:
    title: Optional[str] = None
    sections: Optional[List[Section]] = None
    text: Optional[str] = None
    buttons: Optional[List[List[Button]]] = None
    silent: bool = False
    html: bool = False


@dataclass
class MessageRef:
    transport: str
    chat: str
    ids: List[int]


@dataclass
class Incoming:
    kind: str  # "text" | "command" | "action"
    transport: str
    chat: str
    from_: str  # `from` is a Python keyword
    raw: Any
    text: Optional[str] = None
    name: Optional[str] = None
    args: Optional[str] = None
    action: Optional[str] = None
    ref: Optional[MessageRef] = None
    ack_id: Optional[str] = None


# ---- rendering ------------------------------------------------------------------

def _render_button(b: Button) -> Dict[str, str]:
    if b.url is not None:
        return {"text": b.label, "url": b.url}
    action = b.action or ""
    data = ACTION_PREFIX + action
    if len(data.encode("utf-8")) > MAX_CALLBACK_BYTES:
        raise TransportError(
            'action "%s…" exceeds Telegram\'s %d-byte callback_data' % (action[:20], MAX_CALLBACK_BYTES))
    return {"text": b.label, "callback_data": data}


def render_telegram(msg: OutMessage) -> Tuple[List[str], Optional[Dict[str, Any]]]:
    esc = (lambda s: s) if msg.html else escape_html
    blocks: List[str] = []
    if msg.title:
        blocks.append("<b>%s</b>" % esc(msg.title))
    for s in msg.sections or []:
        head = ["<b>%s</b>" % esc(s.heading)] if s.heading else []
        blocks.append("\n".join(head + [esc(x) for x in s.lines]))
    if msg.text:
        blocks.append(esc(msg.text))
    rows = [[_render_button(b) for b in row] for row in (msg.buttons or [])]
    rows = [r for r in rows if r]
    chunks = split_text("\n\n".join(x for x in blocks if x))
    return chunks, ({"inline_keyboard": rows} if rows else None)


# ---- transport ------------------------------------------------------------------

def _who(f: Any) -> str:
    if not isinstance(f, dict):
        return ""
    v = f.get("username") or f.get("first_name") or f.get("id")
    return "" if v is None else str(v)


class TelegramTransport:
    name = "telegram"

    def __init__(self, token: Any, webhook_secret: Any, chat_id: Optional[Any] = None,
                 api_base: Optional[str] = None) -> None:
        # Fail closed: a missing secret must never become the literal "None".
        if not isinstance(token, str) or not token.strip():
            raise TransportError("TelegramTransport: token is required")
        if not isinstance(webhook_secret, str) or not _SECRET_RE.match(webhook_secret):
            raise TransportError(
                "TelegramTransport: webhook_secret must be 1-256 chars of A-Z a-z 0-9 _ -")
        self.token = token.strip()
        self.secret = webhook_secret
        self.chat_id = str(chat_id).strip() if chat_id else None
        self.api_base = (api_base or DEFAULT_API_BASE).rstrip("/")

    def _redact(self, m: str) -> str:
        return m.replace(self.token, "<token>").replace(
            urllib.parse.quote(self.token, safe=""), "<token>")

    def _post(self, url: str, params: Dict[str, Any]) -> Dict[str, Any]:
        req = urllib.request.Request(
            url, data=json.dumps(params).encode("utf-8"),
            headers={"Content-Type": "application/json"}, method="POST")
        try:
            with urllib.request.urlopen(req, timeout=30) as r:
                raw = r.read()
                status = r.status
        except urllib.error.HTTPError as e:  # Telegram sends JSON bodies on 4xx
            raw, status = e.read(), e.code
        try:
            res = json.loads(raw)
            if not isinstance(res, dict):
                raise ValueError("not an object")
            return res
        except ValueError:
            return {"ok": False, "error_code": status, "description": "non-JSON response"}

    def call(self, method: str, params: Optional[Dict[str, Any]] = None) -> Any:
        url = "%s/bot%s/%s" % (self.api_base, self.token, method)
        attempt = 0
        while True:
            try:
                res = self._post(url, params or {})
            except Exception as e:  # network, bad URL, timeout...
                raise TransportError(self._redact("%s: %s" % (method, e))) from None
            if res.get("ok"):
                return res.get("result")
            if res.get("error_code") == 429 and attempt < 3:
                attempt += 1
                try:
                    wait = float((res.get("parameters") or {}).get("retry_after") or 0)
                except (TypeError, ValueError):
                    wait = 0.0
                time.sleep(max(0.0, wait))
                continue
            raise TransportError(self._redact(
                "%s failed (%s): %s" % (method, res.get("error_code"), res.get("description"))))

    def send(self, msg: OutMessage, chat: Optional[str] = None) -> MessageRef:
        to = chat if chat is not None else self.chat_id
        if not to:
            raise TransportError("send: no chat (pass one or set chat_id)")
        chunks, markup = render_telegram(msg)
        ids: List[int] = []
        for i, c in enumerate(chunks):
            body: Dict[str, Any] = {
                "chat_id": to, "text": c, "parse_mode": "HTML",
                "link_preview_options": {"is_disabled": True}}
            if msg.silent:
                body["disable_notification"] = True
            if i == len(chunks) - 1 and markup:
                body["reply_markup"] = markup
            ids.append(self.call("sendMessage", body)["message_id"])
        return MessageRef(self.name, str(to), ids)

    def edit(self, ref: MessageRef, msg: OutMessage) -> None:
        chunks, markup = render_telegram(msg)
        if len(chunks) > 1:
            raise TransportError("edit: message too long for a single Telegram message")
        try:
            self.call("editMessageText", {
                "chat_id": ref.chat, "message_id": ref.ids[-1], "text": chunks[0],
                "parse_mode": "HTML", "link_preview_options": {"is_disabled": True},
                "reply_markup": markup or {"inline_keyboard": []}})
        except TransportError as e:
            if "message is not modified" not in str(e).lower():
                raise

    def _allowed(self, chat: Any) -> bool:
        return not self.chat_id or str(chat) == self.chat_id

    def parse(self, headers: Mapping[str, str], body: bytes) -> Optional[Incoming]:
        got = ""
        for k, v in headers.items():
            if str(k).lower() == _SECRET_HEADER:
                got = str(v)
                break
        if not hmac.compare_digest(got.encode("utf-8"), self.secret.encode("utf-8")):
            return None
        try:
            u = json.loads(body)
        except (ValueError, TypeError):
            return None
        if not isinstance(u, dict):
            return None

        m = u.get("message")
        if isinstance(m, dict) and isinstance(m.get("text"), str):
            chat_obj = m.get("chat")
            if not isinstance(chat_obj, dict) or chat_obj.get("id") is None:
                return None
            if not self._allowed(chat_obj["id"]):
                return None
            common = dict(transport=self.name, chat=str(chat_obj["id"]),
                          from_=_who(m.get("from")), raw=u)
            t = m["text"]
            cmd = _CMD_RE.match(t.strip())
            if cmd:
                return Incoming(kind="command", name=cmd.group(1).lower(),
                                args=(cmd.group(2) or "").strip(), **common)
            return Incoming(kind="text", text=t, **common)

        q = u.get("callback_query")
        if isinstance(q, dict) and isinstance(q.get("data"), str) \
                and q["data"].startswith(ACTION_PREFIX) and q.get("message"):
            qm = q["message"]
            chat_obj = qm.get("chat") if isinstance(qm, dict) else None
            if not isinstance(chat_obj, dict) or chat_obj.get("id") is None:
                return None
            if not self._allowed(chat_obj["id"]):
                return None
            chat = str(chat_obj["id"])
            return Incoming(
                kind="action", transport=self.name, chat=chat, from_=_who(q.get("from")), raw=u,
                action=q["data"][len(ACTION_PREFIX):],
                ref=MessageRef(self.name, chat, [qm.get("message_id")]),
                ack_id=str(q.get("id")))
        return None

    def ack(self, incoming: Incoming, toast: Optional[str] = None) -> None:
        if incoming.kind != "action":
            return
        params: Dict[str, Any] = {"callback_query_id": incoming.ack_id}
        if toast:
            params["text"] = toast
        self.call("answerCallbackQuery", params)

    def set_webhook(self, url: str) -> None:
        self.call("setWebhook", {
            "url": url, "secret_token": self.secret,
            "allowed_updates": ["message", "callback_query"], "drop_pending_updates": True})

    def delete_webhook(self) -> None:
        self.call("deleteWebhook", {"drop_pending_updates": True})

    def set_commands(self, cmds: List[Dict[str, str]]) -> None:
        self.call("setMyCommands", {"commands": cmds})


# ---- router ---------------------------------------------------------------------

Handler = Callable[[Incoming, Any], Any]


class Router:
    def __init__(self) -> None:
        self._commands: Dict[str, Handler] = {}
        self._actions: List[Tuple[str, Handler]] = []
        self._text: Optional[Handler] = None
        self._fallback: Optional[Handler] = None

    def command(self, name: str, handler: Handler) -> "Router":
        key = name.lower()
        if key in self._commands:
            raise ValueError('command "%s" already registered' % key)
        self._commands[key] = handler
        return self

    def action(self, prefix: str, handler: Handler) -> "Router":
        self._actions.append((prefix, handler))
        return self

    def text(self, handler: Handler) -> "Router":
        self._text = handler
        return self

    def fallback(self, handler: Handler) -> "Router":
        self._fallback = handler
        return self

    def _pick(self, inc: Incoming) -> Optional[Handler]:
        if inc.kind == "command":
            return self._commands.get(inc.name or "")
        if inc.kind == "text":
            return self._text
        best: Optional[Tuple[str, Handler]] = None
        for prefix, h in self._actions:
            if (inc.action or "").startswith(prefix) and (best is None or len(prefix) > len(best[0])):
                best = (prefix, h)
        return best[1] if best else None

    def handle(self, incoming: Incoming, ctx: Any = None) -> bool:
        h = self._pick(incoming) or self._fallback
        if h is None:
            return False
        h(incoming, ctx)
        return True
