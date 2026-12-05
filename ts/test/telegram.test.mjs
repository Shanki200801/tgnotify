import assert from "node:assert/strict";
import { createServer } from "node:http";
import { after, before, beforeEach, test } from "node:test";
import { TransportError } from "../../dist/core.js";
import { ACTION_PREFIX, TelegramTransport, renderTelegram } from "../../dist/telegram.js";

// ---- rendering --------------------------------------------------------------

test("render layout", () => {
  const r = renderTelegram({ title: "Sun <6>", sections: [{ heading: "Work", lines: ["a & b"] }], text: "end" });
  assert.deepEqual(r.chunks, ["<b>Sun &lt;6&gt;</b>\n\n<b>Work</b>\na &amp; b\n\nend"]);
  assert.equal(r.reply_markup, undefined);
});

test("render buttons", () => {
  const r = renderTelegram({
    text: "x",
    buttons: [[{ label: "Open", url: "https://x" }, { label: "Taken", action: "rem:take:b12" }]],
  });
  assert.equal(ACTION_PREFIX, "a:");
  assert.deepEqual(r.reply_markup, {
    inline_keyboard: [[{ text: "Open", url: "https://x" }, { text: "Taken", callback_data: "a:rem:take:b12" }]],
  });
});

test("long render splits without breaking entities", () => {
  const chunk = "x & y ".repeat(333) + "zz"; // 2000 chars raw, longer once escaped
  const r = renderTelegram({ sections: [1, 2, 3].map((i) => ({ heading: `S${i}`, lines: [chunk] })) });
  assert.ok(r.chunks.length > 1);
  for (const c of r.chunks) {
    assert.ok(Array.from(c).length <= 4000, `chunk of ${c.length}`);
    assert.doesNotMatch(c, /&[a-z]*$/);
  }
});

test("action too long for callback_data throws", () => {
  const action = "m".repeat(70);
  assert.throws(
    () => renderTelegram({ text: "x", buttons: [[{ label: "L", action }]] }),
    (e) => e instanceof TransportError && e.message.includes(action.slice(0, 20)),
  );
});

test("html passthrough", () => {
  assert.equal(renderTelegram({ text: "<i>x</i>", html: true }).chunks[0], "<i>x</i>");
  assert.equal(renderTelegram({ text: "<i>x</i>" }).chunks[0], "&lt;i&gt;x&lt;/i&gt;");
});

// ---- transport (against a local stub, never real Telegram) -------------------

const stub = { calls: [], bodies: [], script: [], nextId: 100 };
let server, base;

before(async () => {
  server = createServer((req, res) => {
    const chunks = [];
    req.on("data", (c) => chunks.push(c));
    req.on("end", () => {
      const method = req.url.split("/").pop();
      stub.calls.push(method);
      stub.bodies.push(JSON.parse(Buffer.concat(chunks).toString() || "{}"));
      const scripted = stub.script.shift();
      if (scripted) return res.end(JSON.stringify(scripted));
      const result = method === "sendMessage" ? { message_id: ++stub.nextId } : true;
      res.end(JSON.stringify({ ok: true, result }));
    });
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  base = `http://127.0.0.1:${server.address().port}`;
});
after(() => server.close());
beforeEach(() => Object.assign(stub, { calls: [], bodies: [], script: [], nextId: 100 }));

const SECRET = "hook-secret";
const tt = (o = {}) => new TelegramTransport({ token: "123:ABC", webhookSecret: SECRET, chatId: "42", apiBase: base, ...o });
const hook = (update, secret = SECRET) => new Request("https://bot.example/tg/webhook", {
  method: "POST",
  headers: secret === null ? {} : { "X-Telegram-Bot-Api-Secret-Token": secret },
  body: JSON.stringify(update),
});
const msg = (text, chat = 42) => ({ update_id: 1, message: { message_id: 5, chat: { id: chat }, from: { id: 9, username: "me" }, text } });
const tap = (data, chat = 42) => ({
  update_id: 2,
  callback_query: { id: "cbq1", data, from: { id: 9, first_name: "Me" }, message: { message_id: 77, chat: { id: chat } } },
});

test("send splits and puts buttons last", async () => {
  const ref = await tt().send({ text: "z".repeat(9000), buttons: [[{ label: "Open", url: "https://x" }]] });
  assert.deepEqual(ref, { transport: "telegram", chat: "42", ids: [101, 102, 103] });
  assert.equal(stub.bodies[0].reply_markup, undefined);
  assert.ok(stub.bodies[2].reply_markup);
  assert.equal(stub.bodies[0].parse_mode, "HTML");
  assert.deepEqual(stub.bodies[0].link_preview_options, { is_disabled: true });
});

test("send silent sets disable_notification", async () => {
  await tt().send({ text: "hi", silent: true });
  assert.equal(stub.bodies[0].disable_notification, true);
});

test("send without any chat throws", async () => {
  await assert.rejects(tt({ chatId: undefined }).send({ text: "hi" }), TransportError);
});

test("edit uses last id", async () => {
  await tt().edit({ transport: "telegram", chat: "42", ids: [7, 8] }, { text: "new" });
  assert.equal(stub.calls[0], "editMessageText");
  assert.equal(stub.bodies[0].message_id, 8);
  assert.equal(stub.bodies[0].chat_id, "42");
});

test("edit too long throws", async () => {
  await assert.rejects(tt().edit({ transport: "telegram", chat: "42", ids: [7] }, { text: "z".repeat(9000) }),
    (e) => e instanceof TransportError && /too long/.test(e.message));
});

test("edit swallows 'message is not modified'", async () => {
  stub.script.push({ ok: false, error_code: 400, description: "Bad Request: message is not modified" });
  await tt().edit({ transport: "telegram", chat: "42", ids: [7] }, { text: "same" });
});

test("parse rejects missing or wrong secret", async () => {
  assert.equal(await tt().parse(hook(msg("hi"), null)), null);
  assert.equal(await tt().parse(hook(msg("hi"), "nope")), null);
});

test("parse drops foreign chat when locked", async () => {
  assert.equal(await tt().parse(hook(msg("hi", 666))), null);
  assert.equal(await tt().parse(hook(tap("a:x", 666))), null);
});

test("parse accepts any chat when unlocked", async () => {
  const inc = await tt({ chatId: undefined }).parse(hook(msg("/start abc", 666)));
  assert.equal(inc.kind, "command");
  assert.equal(inc.chat, "666");
});

test("parse command normalises name", async () => {
  const inc = await tt().parse(hook(msg("/Digest@my_bot  now ")));
  assert.equal(inc.kind, "command");
  assert.equal(inc.name, "digest");
  assert.equal(inc.args, "now");
  assert.equal(inc.from, "me");
  assert.equal(inc.transport, "telegram");
});

test("parse text", async () => {
  const inc = await tt().parse(hook(msg("buy milk")));
  assert.equal(inc.kind, "text");
  assert.equal(inc.text, "buy milk");
  assert.equal(inc.chat, "42");
});

test("parse action strips prefix", async () => {
  const inc = await tt().parse(hook(tap("a:rem:take:b12")));
  assert.equal(inc.kind, "action");
  assert.equal(inc.action, "rem:take:b12");
  assert.deepEqual(inc.ref, { transport: "telegram", chat: "42", ids: [77] });
  assert.equal(inc.ackId, "cbq1");
  assert.equal(inc.from, "Me");
});

test("parse ignores other updates", async () => {
  const t = tt();
  assert.equal(await t.parse(hook({ update_id: 3, edited_message: msg("x").message })), null);
  assert.equal(await t.parse(hook({ update_id: 4, my_chat_member: { chat: { id: 42 } } })), null);
  assert.equal(await t.parse(hook({ update_id: 5, message: { message_id: 1, chat: { id: 42 }, photo: [{}] } })), null);
  assert.equal(await t.parse(hook(tap("tg:abcd1234:0"))), null);
  assert.equal(await t.parse(new Request("https://b/x", {
    method: "POST", headers: { "X-Telegram-Bot-Api-Secret-Token": SECRET }, body: "not json" })), null);
});

test("ack calls answerCallbackQuery", async () => {
  const t = tt();
  await t.ack(await t.parse(hook(tap("a:x"))), "Saved");
  assert.equal(stub.calls[0], "answerCallbackQuery");
  assert.deepEqual(stub.bodies[0], { callback_query_id: "cbq1", text: "Saved" });
  await t.ack(await t.parse(hook(msg("hi"))));
  assert.equal(stub.calls.length, 1);
});

test("setWebhook sends secret_token and allowed_updates", async () => {
  await tt().setWebhook("https://bot.example/tg/webhook");
  assert.equal(stub.calls[0], "setWebhook");
  assert.deepEqual(stub.bodies[0], {
    url: "https://bot.example/tg/webhook", secret_token: SECRET,
    allowed_updates: ["message", "callback_query"], drop_pending_updates: true,
  });
});

test("429 retried then succeeds", async () => {
  stub.script.push({ ok: false, error_code: 429, parameters: { retry_after: 0 } });
  const ref = await tt().send({ text: "hi" });
  assert.deepEqual(stub.calls, ["sendMessage", "sendMessage"]);
  assert.equal(ref.ids.length, 1);
});

test("errors redact token in raw and encoded form", async () => {
  const t = new TelegramTransport({ token: "123:ABC", webhookSecret: SECRET, chatId: "1", apiBase: "http://127.0.0.1:1" });
  await assert.rejects(t.send({ text: "hi" }), (e) =>
    e instanceof TransportError && !e.message.includes("123:ABC") && !e.message.includes("123%3AABC"));
  stub.script.push({ ok: false, error_code: 401, description: "Unauthorized for bot123:ABC" });
  await assert.rejects(tt().send({ text: "hi" }), (e) => !e.message.includes("123:ABC") && /401/.test(e.message));
});

test("constructor rejects missing or invalid secret and token", () => {
  const ok = { token: "123:ABC", webhookSecret: "hook-secret" };
  for (const bad of [
    { ...ok, webhookSecret: undefined }, { ...ok, webhookSecret: "" }, { ...ok, webhookSecret: "has space" },
    { ...ok, webhookSecret: "x".repeat(257) }, { ...ok, token: undefined }, { ...ok, token: " " },
  ]) {
    assert.throws(() => new TelegramTransport(bad), TransportError, JSON.stringify(bad));
  }
  assert.doesNotThrow(() => new TelegramTransport(ok));
});
