import assert from "node:assert/strict";
import { test } from "node:test";

// Self-reference through package.json "exports": what consumers like daybot import.
test("messaging subpaths are exported", async () => {
  const { TransportError } = await import("tgnotify/core");
  const { TelegramTransport, renderTelegram } = await import("tgnotify/telegram");
  const { createRouter } = await import("tgnotify/router");
  for (const f of [TransportError, TelegramTransport, renderTelegram, createRouter]) assert.equal(typeof f, "function");
});
