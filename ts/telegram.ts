/**
 * tgnotify/telegram: Telegram Bot API transport for webhook bots (Workers-safe).
 * Web-standard only: no `node:` imports, no `process`, never import ./index.ts.
 */
import { OutButton, OutMessage, TransportError } from "./core.js";
import { escapeHtml, splitText } from "./text.js";

/** Prefix for action buttons' callback_data. Distinct from the poller's `tg:<nonce>:<idx>`. */
export const ACTION_PREFIX = "a:";
const MAX_CALLBACK_BYTES = 64;

type InlineButton = { text: string; url: string } | { text: string; callback_data: string };

function renderButton(b: OutButton): InlineButton {
  if ("url" in b) return { text: b.label, url: b.url };
  const data = ACTION_PREFIX + b.action;
  if (new TextEncoder().encode(data).length > MAX_CALLBACK_BYTES) {
    throw new TransportError(
      `action "${b.action.slice(0, 20)}…" exceeds Telegram's ${MAX_CALLBACK_BYTES}-byte callback_data`);
  }
  return { text: b.label, callback_data: data };
}

export function renderTelegram(msg: OutMessage): {
  chunks: string[];
  reply_markup?: { inline_keyboard: InlineButton[][] };
} {
  const esc = msg.html ? (s: string) => s : escapeHtml;
  const blocks: string[] = [];
  if (msg.title) blocks.push(`<b>${esc(msg.title)}</b>`);
  for (const s of msg.sections ?? []) {
    const head = s.heading ? [`<b>${esc(s.heading)}</b>`] : [];
    blocks.push([...head, ...s.lines.map(esc)].join("\n"));
  }
  if (msg.text) blocks.push(esc(msg.text));
  const rows = (msg.buttons ?? []).map((row) => row.map(renderButton)).filter((r) => r.length);
  return {
    chunks: splitText(blocks.join("\n\n")),
    ...(rows.length ? { reply_markup: { inline_keyboard: rows } } : {}),
  };
}
