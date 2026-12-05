import assert from "node:assert/strict";
import { test } from "node:test";
import { TransportError } from "../../dist/core.js";
import { ACTION_PREFIX, renderTelegram } from "../../dist/telegram.js";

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
