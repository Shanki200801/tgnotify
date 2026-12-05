import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import { test } from "node:test";

const dist = (f) => new URL(`../../dist/${f}.js`, import.meta.url);
const exists = (f) => existsSync(dist(f));

// Web-only modules must stay importable from Cloudflare Workers.
for (const f of ["text", "core", "telegram", "router"]) {
  test(`dist/${f}.js is Workers-safe`, { skip: f !== "text" && !exists(f) }, () => {
    const src = readFileSync(dist(f), "utf8");
    assert.doesNotMatch(src, /from ["']node:/);
    assert.doesNotMatch(src, /\bprocess\./);
    assert.doesNotMatch(src, /from ["']\.\/index\.js["']/);
  });
}

test("text helpers", async () => {
  const t = await import("../../dist/text.js");
  assert.equal(t.splitText("aaaa&amp;bb", 6)[0], "aaaa");
  assert.equal(t.escapeHtml("<a&b>"), "&lt;a&amp;b&gt;");
  assert.equal(t.MAX_TEXT, 4000);
});
