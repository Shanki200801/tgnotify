import assert from "node:assert/strict";
import { test } from "node:test";
import { createRouter } from "../../dist/router.js";

const base = { transport: "telegram", chat: "42", from: "me", raw: {} };
const cmd = (name, args = "") => ({ ...base, kind: "command", name, args });
const act = (action) => ({ ...base, kind: "action", action, ref: { transport: "telegram", chat: "42", ids: [1] }, ackId: "q" });
const txt = (text) => ({ ...base, kind: "text", text });

test("command dispatch passes incoming and ctx", async () => {
  const seen = [];
  const r = createRouter().command("digest", (inc, ctx) => seen.push([inc.args, ctx.n]));
  assert.equal(await r.handle(cmd("digest", "now"), { n: 1 }), true);
  assert.deepEqual(seen, [["now", 1]]);
});

test("action longest prefix wins", async () => {
  const seen = [];
  const r = createRouter()
    .action("rem:", () => seen.push("short"))
    .action("rem:take:", () => seen.push("long"));
  await r.handle(act("rem:take:b12"), {});
  await r.handle(act("rem:snooze"), {});
  assert.deepEqual(seen, ["long", "short"]);
});

test("text handler", async () => {
  let got;
  const r = createRouter().text((inc) => { got = inc.text; });
  assert.equal(await r.handle(txt("buy milk"), {}), true);
  assert.equal(got, "buy milk");
});

test("unknown command and unmatched action go to fallback", async () => {
  const seen = [];
  const r = createRouter().command("lc", () => seen.push("lc")).fallback((inc) => seen.push(inc.kind));
  assert.equal(await r.handle(cmd("nope"), {}), true);
  assert.equal(await r.handle(act("x:y"), {}), true);
  assert.deepEqual(seen, ["command", "action"]);
});

test("no handler and no fallback returns false", async () => {
  const r = createRouter();
  assert.equal(await r.handle(cmd("nope"), {}), false);
  assert.equal(await r.handle(txt("hi"), {}), false);
});

test("duplicate command throws", () => {
  const r = createRouter().command("lc", () => {});
  assert.throws(() => r.command("lc", () => {}), /lc/);
});
