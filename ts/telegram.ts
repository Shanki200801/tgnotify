/**
 * tgnotify/telegram: Telegram Bot API transport for webhook bots (Workers-safe).
 * Web-standard only: no `node:` imports, no `process`, never import ./index.ts.
 */
import {
  Incoming, MessageRef, OutButton, OutMessage, Transport, TransportCapabilities, TransportError,
} from "./core.js";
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

// ---- transport ----------------------------------------------------------------

export const DEFAULT_API_BASE = "https://api.telegram.org";

export interface TelegramOptions {
  token: string;
  /** Sent to setWebhook as secret_token; every webhook request must carry it. */
  webhookSecret: string;
  /** Lock to one chat. Unset = accept any chat (linking phase). */
  chatId?: string;
  apiBase?: string;
}

/** Constant-time string compare (same approach as login.ts safeEq; not imported to keep modules independent). */
function safeEq(a: string, b: string): boolean {
  let diff = a.length ^ b.length;
  for (let i = 0; i < Math.max(a.length, b.length); i++) {
    diff |= (a.charCodeAt(i) || 0) ^ (b.charCodeAt(i) || 0);
  }
  return diff === 0;
}

/** Telegram's allowed charset for setWebhook secret_token. */
const SECRET_RE = /^[A-Za-z0-9_-]{1,256}$/;

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
const who = (f: any) => String(f?.username || f?.first_name || f?.id || "");

export class TelegramTransport implements Transport {
  readonly name = "telegram";
  readonly capabilities: TransportCapabilities = { freeText: true, maxButtonsPerRow: 8 };
  private readonly token: string;
  private readonly secret: string;
  private readonly chatId?: string;
  private readonly apiBase: string;

  constructor(o: TelegramOptions) {
    // Fail closed: a missing Worker secret must never become the literal "undefined".
    if (typeof o.token !== "string" || !o.token.trim()) throw new TransportError("TelegramTransport: token is required");
    if (typeof o.webhookSecret !== "string" || !SECRET_RE.test(o.webhookSecret)) {
      throw new TransportError("TelegramTransport: webhookSecret must be 1-256 chars of A-Z a-z 0-9 _ -");
    }
    this.token = o.token.trim();
    this.secret = o.webhookSecret;
    this.chatId = o.chatId ? String(o.chatId).trim() : undefined;
    this.apiBase = (o.apiBase || DEFAULT_API_BASE).replace(/\/+$/, "");
  }

  private redact(m: string): string {
    if (!this.token) return m;
    return m.split(this.token).join("<token>").split(encodeURIComponent(this.token)).join("<token>");
  }

  async call<T = unknown>(method: string, params: Record<string, unknown> = {}): Promise<T> {
    const url = `${this.apiBase}/bot${this.token}/${method}`;
    for (let attempt = 0; ; attempt++) {
      let res: any;
      try {
        const r = await fetch(url, {
          method: "POST", body: JSON.stringify(params), headers: { "Content-Type": "application/json" },
        });
        res = await r.json().catch(() => ({ ok: false, error_code: r.status, description: "non-JSON response" }));
      } catch (e) {
        const cause = (e as any)?.cause?.message ?? "";
        throw new TransportError(this.redact(`${method}: ${(e as Error).message} ${cause}`.trim()));
      }
      if (res.ok) return res.result as T;
      if (res.error_code === 429 && attempt < 3) {
        await sleep(Math.max(0, Number(res.parameters?.retry_after) || 0) * 1000);
        continue;
      }
      throw new TransportError(this.redact(`${method} failed (${res.error_code}): ${res.description}`));
    }
  }

  async send(msg: OutMessage, chat?: string): Promise<MessageRef> {
    const to = chat ?? this.chatId;
    if (!to) throw new TransportError("send: no chat (pass one or set chatId)");
    const { chunks, reply_markup } = renderTelegram(msg);
    const ids: number[] = [];
    for (let i = 0; i < chunks.length; i++) {
      const last = i === chunks.length - 1;
      const r = await this.call<{ message_id: number }>("sendMessage", {
        chat_id: to, text: chunks[i], parse_mode: "HTML",
        link_preview_options: { is_disabled: true },
        ...(msg.silent ? { disable_notification: true } : {}),
        ...(last && reply_markup ? { reply_markup } : {}),
      });
      ids.push(r.message_id);
    }
    return { transport: this.name, chat: String(to), ids };
  }

  async edit(ref: MessageRef, msg: OutMessage): Promise<void> {
    const { chunks, reply_markup } = renderTelegram(msg);
    if (chunks.length > 1) throw new TransportError("edit: message too long for a single Telegram message");
    try {
      await this.call("editMessageText", {
        chat_id: ref.chat, message_id: ref.ids[ref.ids.length - 1], text: chunks[0], parse_mode: "HTML",
        link_preview_options: { is_disabled: true },
        reply_markup: reply_markup ?? { inline_keyboard: [] },
      });
    } catch (e) {
      if (!/message is not modified/i.test((e as Error).message)) throw e;
    }
  }

  async parse(req: Request): Promise<Incoming | null> {
    if (!safeEq(req.headers.get("X-Telegram-Bot-Api-Secret-Token") ?? "", this.secret)) return null;
    let u: any;
    try { u = await req.json(); } catch { return null; }
    const allowed = (chat: unknown) => !this.chatId || String(chat) === this.chatId;

    if (u?.message && typeof u.message.text === "string") {
      const m = u.message;
      if (!allowed(m.chat?.id)) return null;
      const base = { transport: this.name, chat: String(m.chat.id), from: who(m.from), raw: u };
      const t: string = m.text;
      const cmd = /^\/([A-Za-z0-9_]+)(?:@\S+)?(?:\s+([\s\S]*))?$/.exec(t.trim());
      if (cmd) return { ...base, kind: "command", name: cmd[1].toLowerCase(), args: (cmd[2] ?? "").trim() };
      return { ...base, kind: "text", text: t };
    }
    const q = u?.callback_query;
    if (q && typeof q.data === "string" && q.data.startsWith(ACTION_PREFIX) && q.message) {
      if (!allowed(q.message.chat?.id)) return null;
      const chat = String(q.message.chat.id);
      return {
        transport: this.name, chat, from: who(q.from), raw: u, kind: "action",
        action: q.data.slice(ACTION_PREFIX.length),
        ref: { transport: this.name, chat, ids: [q.message.message_id] },
        ackId: String(q.id),
      };
    }
    return null;
  }

  async ack(inc: Incoming, toast?: string): Promise<void> {
    if (inc.kind !== "action") return;
    await this.call("answerCallbackQuery", { callback_query_id: inc.ackId, ...(toast ? { text: toast } : {}) });
  }

  async setWebhook(url: string): Promise<void> {
    await this.call("setWebhook", {
      url, secret_token: this.secret, allowed_updates: ["message", "callback_query"], drop_pending_updates: true,
    });
  }

  async deleteWebhook(): Promise<void> {
    await this.call("deleteWebhook", { drop_pending_updates: true });
  }

  async setCommands(cmds: { command: string; description: string }[]): Promise<void> {
    await this.call("setMyCommands", { commands: cmds });
  }
}
