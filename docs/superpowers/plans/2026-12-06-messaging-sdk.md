# Messaging SDK Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Extend tgnotify with Workers-safe, transport-agnostic messaging:
- `tgnotify/core` (types)
- `tgnotify/telegram` (webhook transport)
- `tgnotify/router` (dispatch)

daybot is built on these.

**Architecture:**
- Pure text helpers move out of `ts/index.ts` into `ts/text.ts`, so Web-only modules can share them without pulling in `node:` imports.
- `core.ts` defines the neutral `OutMessage` / `Incoming` / `Transport` contract.
- `telegram.ts` implements that contract over the Bot API using webhooks.
- `router.ts` maps an `Incoming` to handlers.
- The existing Node, Go and Python code is unchanged in behaviour.

**Tech Stack:**
- TypeScript (strict, ES2022, NodeNext)
- `node --test` with a local stub HTTP server
- Web-standard `fetch` / `Request` / `crypto.subtle`

**Spec:** `daybot/docs/superpowers/specs/2026-12-06-daybot-design.md` §5.1 (https://github.com/Shanki200801/daybot)

## Global Constraints

- Zero runtime dependencies. Don't add anything to `dependencies`.
- New files (`text.ts`, `core.ts`, `telegram.ts`, `router.ts`) use Web-standard APIs only:
  - no `node:*` imports
  - no `process`
  - no imports of `./index.ts`
- The bot token is redacted from every error, both raw and `encodeURIComponent` forms. Never put request URLs in errors.
- HTML parse mode. Text is escaped unless `html: true`. Split at 4000 chars on newlines, never inside an entity. Buttons go on the last chunk. Link previews off.
- 429 → wait `retry_after` seconds and retry, up to 3 times.
- Tests never hit real Telegram. They point `apiBase` at a local stub.
- Fake secrets only in tests (`"SECRET"`, `"123:ABC"`).
- New subpaths are TypeScript-only and sit outside the Go/Python contract. The README must say so.
- Branch `feat/messaging-sdk`, then a PR. Before any git commit or push, run `git-personal &&` in the same shell call. The remote is HTTPS.
- Commit messages have no `Co-Authored-By` / `Claude-Session` trailers (owner decision, 2026-12-06). Task 5 removes the contrary line from `CLAUDE.md`.

## Review Focus

1. **Spoofed webhook requests:**
   - a missing or wrong `X-Telegram-Bot-Api-Secret-Token` → `parse` returns `null`
   - a message or tap from another chat when `chatId` is set → `null`

   Tests are in Task 3.
2. **Updates the bot doesn't understand.** `edited_message`, `my_chat_member`, a photo with no text, or a sticker → `null`, never a throw. Test in Task 3.
3. **Action ids that don't fit in Telegram's 64-byte `callback_data`.** `renderTelegram` throws `TransportError` naming the action. No silent truncation. Test in Task 2.
4. **Long digests with HTML entities near the 4000 boundary.** Never split inside `&amp;`, and buttons only on the last chunk. Test in Task 2.
5. **Commands addressed as `/digest@my_bot` in groups, or `/START` in caps.** The name is normalised to `digest` / `start`. Test in Task 3.

---

### Task 1: Extract Web-safe text helpers

**Files:**
- Create: `ts/text.ts`
- Modify: `ts/index.ts` (remove the bodies of `escapeHtml` and `splitText`, import them from `./text.js` and re-export them)
- Modify: `tsconfig.json`: `"include": ["ts/*.ts"]`
- Test: `ts/test/websafe.test.mjs`

**Interfaces:**
- Produces:
  - `escapeHtml(s: string): string`
  - `splitText(s: string, limit?: number): string[]` (default 4000)
  - `MAX_TEXT = 4000`

  All from `ts/text.ts`, and still re-exported from `index.ts` with identical behaviour.

- [ ] **Step 1: Write the failing test.** `ts/test/websafe.test.mjs`:

  ```js
  import assert from "node:assert/strict";
  import { readFileSync } from "node:fs";
  import { test } from "node:test";

  for (const f of ["text", "core", "telegram", "router"]) {
    test(`dist/${f}.js is Workers-safe`, { skip: !exists(f) }, () => {
      const src = readFileSync(new URL(`../../dist/${f}.js`, import.meta.url), "utf8");
      assert.doesNotMatch(src, /from ["']node:/);
      assert.doesNotMatch(src, /\bprocess\./);
      assert.doesNotMatch(src, /from ["']\.\/index\.js["']/);
    });
  }
  test("text helpers", async () => {
    const t = await import("../../dist/text.js");
    assert.equal(t.splitText("aaaa&amp;bb", 6)[0], "aaaa");
    assert.equal(t.escapeHtml("<a&b>"), "&lt;a&amp;b&gt;");
  });
  ```

  `exists(f)` checks `dist/<f>.js` exists, so later tasks' files start being checked as they land.
- [ ] **Step 2: Run the test and check it fails.** Run `npm test`. Expected: FAIL, `Cannot find module .../dist/text.js`.
- [ ] **Step 3: Implement it.** Move the code verbatim into `ts/text.ts`. `index.ts` does `export { escapeHtml, splitText } from "./text.js"` and imports them for internal use.
- [ ] **Step 4: Run the tests and check they pass.** Run `npm test`. Expected: all pass, including the existing `tgnotify.test.mjs` and `login.test.mjs`.
- [ ] **Step 5: Commit.** `git-personal && git checkout -b feat/messaging-sdk && git add -A && git commit -m "refactor: move text helpers to web-safe text.ts"`

---

### Task 2: Core types + Telegram rendering

**Files:**
- Create: `ts/core.ts`, `ts/telegram.ts` (rendering only in this task)
- Test: `ts/test/telegram.test.mjs`

**Interfaces:**
- Produces, in `core.ts`:

  ```ts
  export type OutButton = { label: string; url: string } | { label: string; action: string };
  export interface Section { heading?: string; lines: string[] }
  export interface OutMessage {
    title?: string; sections?: Section[]; text?: string;   // text = free body after sections
    buttons?: OutButton[][]; silent?: boolean; html?: boolean;
  }
  export interface MessageRef { transport: string; chat: string; ids: number[] }
  interface Base { transport: string; chat: string; from: string; raw: unknown }
  export type Incoming =
    | (Base & { kind: "text"; text: string })
    | (Base & { kind: "command"; name: string; args: string })
    | (Base & { kind: "action"; action: string; ref: MessageRef; ackId: string });
  export interface TransportCapabilities { freeText: boolean; maxButtonsPerRow: number }
  export interface Transport {
    readonly name: string; readonly capabilities: TransportCapabilities;
    send(msg: OutMessage, chat?: string): Promise<MessageRef>;
    edit(ref: MessageRef, msg: OutMessage): Promise<void>;
    parse(req: Request): Promise<Incoming | null>;
    ack(inc: Incoming, toast?: string): Promise<void>;
  }
  export class TransportError extends Error { name = "TransportError" }
  ```

- Produces, in `telegram.ts`:
  - `ACTION_PREFIX = "a:"`
  - `renderTelegram(msg: OutMessage): { chunks: string[]; reply_markup?: { inline_keyboard: unknown[][] } }`

- [ ] **Step 1: Write the failing tests.** In `telegram.test.mjs`:
  - `render layout`:

    ```js
    renderTelegram({ title: "Sun <6>", sections: [{ heading: "Work", lines: ["a & b"] }], text: "end" }).chunks[0]
    ```

    equals `"<b>Sun &lt;6&gt;</b>\n\n<b>Work</b>\na &amp; b\n\nend"`.
  - `render buttons`: `[[{label:"Open",url:"https://x"},{label:"Taken",action:"rem:take:b12"}]]` gives

    ```js
    inline_keyboard [[{text:"Open",url:"https://x"},{text:"Taken",callback_data:"a:rem:take:b12"}]]
    ```

  - `long render`: 3 sections of 2000 chars each, with `&` scattered through:
    - `chunks.length > 1`
    - no chunk exceeds 4000 chars
    - no chunk ends in a partial entity (`/&[a-z]*$/` doesn't match)
  - `action too long`: an action of 70 chars → throws `TransportError`, and the message includes the first 20 chars of the action.
  - `html passthrough`: with `html: true`, `"<i>x</i>"` stays unescaped.
- [ ] **Step 2: Run the tests and check they fail.** Run `npm test`. Expected: FAIL, missing `dist/telegram.js`.
- [ ] **Step 3: Implement `core.ts` and `renderTelegram`.**
  - Layout: blocks joined with a blank line (`\n\n`). A section is its bold heading followed by its lines joined with `\n`.
  - Split with `splitText`.
  - `callback_data` is `ACTION_PREFIX + action`. Check its byte length with `new TextEncoder().encode(x).length <= 64`.
- [ ] **Step 4: Run the tests and check they pass.** `npm test` → PASS, and the `websafe` checks now cover core/telegram.
- [ ] **Step 5: Commit.** `feat: add core message types and telegram rendering`

---

### Task 3: TelegramTransport (send/edit/parse/ack + webhook admin)

**Files:**
- Modify: `ts/telegram.ts`
- Test: `ts/test/telegram.test.mjs`, reusing the stub-server pattern from `tgnotify.test.mjs`. The stub also records request headers and can return a scripted `{ok:false,error_code:429,parameters:{retry_after:0}}` once.

**Interfaces:**
- Consumes: `core.ts` types, `renderTelegram`.
- Produces:

  ```ts
  export interface TelegramOptions {
    token: string; webhookSecret: string; chatId?: string;  // chatId unset = accept any chat (linking phase)
    apiBase?: string;                                        // default "https://api.telegram.org"
  }
  export class TelegramTransport implements Transport {
    constructor(o: TelegramOptions);
    readonly name: "telegram"; capabilities: { freeText: true, maxButtonsPerRow: 8 };
    call<T = unknown>(method: string, params?: Record<string, unknown>): Promise<T>;
    setWebhook(url: string): Promise<void>;          // sends secret_token, allowed_updates ["message","callback_query"], drop_pending_updates true
    deleteWebhook(): Promise<void>;
    setCommands(cmds: { command: string; description: string }[]): Promise<void>;
  }
  ```

  - `send(msg, chat?)`: sends to `chat ?? chatId`, and throws `TransportError` if neither is set. Sends each chunk with `parse_mode:"HTML"`, `link_preview_options:{is_disabled:true}` and `disable_notification: msg.silent`. `reply_markup` goes on the last chunk only. Returns `{transport:"telegram", chat, ids}`.
  - `edit(ref, msg)`: `editMessageText` on `ref.ids.at(-1)`. Throws `TransportError("edit: message too long")` if the render is more than one chunk. A Telegram "message is not modified" error is swallowed.
  - `parse(req)`:
    1. Returns `null` unless the header `X-Telegram-Bot-Api-Secret-Token` equals `webhookSecret`, compared in constant time.
    2. Then maps the update:
       - `message.text` starting with `/` → `command`. The name is lowercased with any `@suffix` stripped, and `args` is the trimmed rest.
       - other `message.text` → `text`.
       - `callback_query` whose data starts with `a:` → `action` (prefix stripped). `ref` is built from `callback_query.message`, and `ackId = callback_query.id`.
       - anything else → `null`.
    3. Returns `null` if `chatId` is set and the chat differs.
    4. `from` = username, else first name, else id.
  - `ack(inc, toast?)`: `answerCallbackQuery` for actions. A no-op for other kinds.
  - `call`: POST JSON to `${apiBase}/bot${token}/${method}`.
    - 429 → sleep `retry_after`×1000 ms and retry, up to 3 times.
    - Errors are `TransportError` with the token redacted, in both raw and `encodeURIComponent(token)` forms.

- [ ] **Step 1: Write the failing tests.**
  - `send splits and puts buttons last`
  - `send silent sets disable_notification`
  - `edit uses last id`
  - `edit too long throws`
  - `parse rejects missing/wrong secret` → `null`
  - `parse foreign chat when locked` → `null`
  - `parse accepts any chat when unlocked`
  - `parse command normalises "/Digest@my_bot now"` → `{kind:"command", name:"digest", args:"now"}`
  - `parse text`
  - `parse action strips prefix` → action `"rem:take:b12"`, `ref.ids [77]`
  - `parse ignores edited_message, my_chat_member, photo` → `null` each, no throw
  - `ack calls answerCallbackQuery`
  - `setWebhook sends secret_token and allowed_updates`
  - `429 retried then succeeds`
  - `errors redact token`: an unreachable `apiBase` and a token containing `:` → the error doesn't include the token or its encoded form
- [ ] **Step 2: Run the tests and check they fail.** `npm test` → the new tests FAIL.
- [ ] **Step 3: Implement `TelegramTransport` as specified above.** Compare secrets in constant time with an XOR loop over the char codes, like `safeEq` in `login.ts`. Copy it, don't import it.
- [ ] **Step 4: Run the tests and check they pass.** `npm test` → PASS.
- [ ] **Step 5: Commit.** `feat: add webhook TelegramTransport`

---

### Task 4: Router

**Files:**
- Create: `ts/router.ts`
- Test: `ts/test/router.test.mjs`

**Interfaces:**
- Consumes: `Incoming` from `core.ts`.
- Produces:

  ```ts
  export type Handler<C> = (inc: Incoming, ctx: C) => Promise<void> | void;
  export interface Router<C> {
    command(name: string, h: Handler<C>): Router<C>;
    action(prefix: string, h: Handler<C>): Router<C>;   // longest matching prefix wins
    text(h: Handler<C>): Router<C>;
    fallback(h: Handler<C>): Router<C>;                 // unknown command / unmatched action
    handle(inc: Incoming, ctx: C): Promise<boolean>;    // false = nothing handled (no fallback set)
  }
  export function createRouter<C = unknown>(): Router<C>;
  ```

  Registering the same command twice throws.

- [ ] **Step 1: Write the failing tests.**
  - `command dispatch`
  - `action longest prefix wins`: prefixes `"rem:"` and `"rem:take:"`, action `"rem:take:b12"` → the `"rem:take:"` handler
  - `text handler`
  - `unknown command → fallback`
  - `no fallback → handle returns false`
  - `duplicate command throws`
- [ ] **Step 2: Run the tests and check they fail.** `npm test` → FAIL.
- [ ] **Step 3: Implement `createRouter`.**
- [ ] **Step 4: Run the tests and check they pass.** `npm test` → PASS, and the `websafe` check now covers router.
- [ ] **Step 5: Commit.** `feat: add transport-agnostic router`

---

### Task 5: Package exports, docs, version 0.2.0, PR

**Files:**
- Modify: `package.json`
  - `exports` adds `./core`, `./telegram` and `./router`, each with `types` + `default` pointing at `dist/<name>.(d.ts|js)`
  - `version` becomes `"0.2.0"`
- Modify: `python/pyproject.toml`: `version = "0.2.0"`
- Modify: `README.md`: add a "Webhook bots (TypeScript, Workers-safe)" section covering:
  - a 15-line example: a Worker `fetch` that does `parse` → `router.handle`, and `send` with a section and an action button
  - a note that these subpaths are TS-only and sit outside the shared contract
  - Contract table: add a row for the `a:<action>` callback scheme, separate from `tg:<nonce>:<idx>`
- Modify: `CLAUDE.md`
  - "Shape" table: add rows for `text.ts`, `core.ts`, `telegram.ts`, `router.ts`, and state the Web-only rule
  - "Releases": `v0.2.0` covers login + messaging
- Test: `ts/test/exports.test.mjs`

**Interfaces:**
- Produces the import paths daybot uses:
  - `tgnotify/core`
  - `tgnotify/telegram`
  - `tgnotify/router`

  Installed with `npm install github:Shanki200801/tgnotify#v0.2.0`.

- [ ] **Step 1: Write the failing test.** `exports.test.mjs` uses `createRequire`-free `import("tgnotify/telegram")` via self-reference (`"name": "tgnotify"` + `exports` lets the package import itself). It asserts:
  - `TelegramTransport` is a function
  - `createRouter` is a function
  - `TransportError` is a function
- [ ] **Step 2: Run the test and check it fails.** `npm test` → FAIL, `Package subpath './telegram' is not defined`.
- [ ] **Step 3: Update `package.json`, the versions, `README.md` and `CLAUDE.md`** as listed above.
- [ ] **Step 4: Run the full suite.** Run `npm test && just test`. If `go` or `uv` are missing locally, `npm test` alone is enough. Expected: PASS.
- [ ] **Step 5: Commit, push and open the PR.**

  ```bash
  git-personal && git add -A && git commit -m "feat: export messaging subpaths, v0.2.0" && git push -u origin feat/messaging-sdk && gh pr create --title "Messaging SDK: core, telegram webhook transport, router (v0.2.0)" --body "..."
  ```

  The PR body summarises the three subpaths and the Web-only rule.

  **Tagging `v0.2.0` happens after the owner merges.** Don't tag from the branch.
