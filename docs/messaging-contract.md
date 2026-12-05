# Messaging contract: webhook bots

The TypeScript (`tgnotify/core`, `tgnotify/telegram`, `tgnotify/router`), Go (`github.com/shanki200801/tgnotify/bot`) and Python (`tgnotify.bot`) implementations must agree on everything below. **Change all or none.** The TypeScript code in `ts/core.ts`, `ts/telegram.ts` and `ts/router.ts`, with its tests in `ts/test/telegram.test.mjs` and `ts/test/router.test.mjs`, is the reference implementation.

These modules are for bots that **receive** updates through a Telegram webhook. They don't read or write the CLI config or state files. A bot uses either a webhook or `getUpdates` polling, never both, so a webhook bot needs its own token.

## Types

| Concept | Fields |
|---|---|
| Button | `label` plus exactly one of `url` (link) or `action` (string handed back on tap) |
| Section | `heading` (optional), `lines` (list of strings) |
| OutMessage | `title?`, `sections?`, `text?` (free body after the sections), `buttons?` (rows of Button), `silent?`, `html?` (already markup: don't escape) |
| MessageRef | `transport` (`"telegram"`), `chat` (string), `ids` (list of message ids, one per chunk) |
| Incoming | common fields: `transport`, `chat` (string), `from` (username, else first_name, else id, as a string), `raw` (the decoded update). Then one of three kinds: `text` with `text`; `command` with `name` and `args`; `action` with `action`, `ref` (MessageRef of the tapped message) and `ack_id` (`ackId` in TS) |
| TransportError | the single error type for every failure |

## Rendering (Telegram)

- Blocks, in order:
  1. `<b>title</b>`
  2. each section, rendered as `<b>heading</b>` (if there is one) followed by its lines, joined with `\n`
  3. `text`

  Blocks are joined with `\n\n`. Empty blocks are skipped.
- Every title, heading, line and text is HTML-escaped (`&`, `<`, `>`) unless `html` is true.
- The result is split with the existing split rule: 4000 chars, prefer the last newline in the second half, never inside an `&…;` entity.
- **Buttons:**
  - A url button becomes `{"text": label, "url": url}`.
  - An action button becomes `{"text": label, "callback_data": "a:" + action}`.
  - Empty rows are dropped. `reply_markup` is `{"inline_keyboard": rows}` and is only present when there are rows.
- If `"a:" + action` is more than **64 UTF-8 bytes**, raise TransportError. The message must contain the first 20 chars of the action. Never truncate.

## Transport (Telegram)

**Construction:** `token`, `webhook_secret`, optional `chat_id`, optional `api_base` (default `https://api.telegram.org`, trailing slashes stripped).
- **Fail closed.** Raise TransportError if the token is missing or blank, or if the secret isn't a string matching `^[A-Za-z0-9_-]{1,256}$`.
- The token is trimmed.

**API calls:**
- `POST {api_base}/bot{token}/{method}` with a JSON body.
- `ok: true` → return `result`.
- `error_code` 429 → sleep `retry_after` seconds (0 allowed) and retry, up to 3 retries.
- Any other failure → TransportError with the message `"{method} failed ({code}): {description}"`. A network failure → TransportError `"{method}: {error}"`.
- **The token is redacted** from every error message, both in raw form and in URL-encoded form (`encodeURIComponent` / `url.QueryEscape` / `urllib.parse.quote(token, safe="")`), and replaced with `<token>`.

**send(msg, chat?):**
- The target is `chat`, else `chat_id`. If neither is set, raise TransportError.
- Each chunk is sent with `sendMessage`:
  - `chat_id`, `text`, `parse_mode: "HTML"`, `link_preview_options: {"is_disabled": true}`
  - `disable_notification: true` only if `silent`
  - `reply_markup` on the **last** chunk only
- Returns `MessageRef{transport:"telegram", chat, ids}`.

**edit(ref, msg):**
- Raise TransportError containing `too long` if the render is more than one chunk.
- Otherwise call `editMessageText` with:
  - `chat_id: ref.chat`, `message_id: ref.ids[last]`, `text`, `parse_mode: "HTML"`, `link_preview_options`
  - `reply_markup` set to the rendered markup, or `{"inline_keyboard": []}` when there are no buttons
- An error whose text contains `message is not modified` (case-insensitive) is swallowed.

**parse(request) → Incoming | null:**
- Inputs:
  - TS takes a `Request`.
  - Go takes an `*http.Request`.
  - Python takes `(headers: Mapping[str, str], body: bytes)`, matching the header name case-insensitively.
- Steps, in order:
  1. If the header `X-Telegram-Bot-Api-Secret-Token` doesn't equal the secret, return null. Use a **constant-time** compare.
  2. If the body isn't JSON, return null.
  3. Handle the update:
     - **`message` with a string `text`:**
       - If `chat_id` is set and `message.chat.id` differs, return null.
       - If the trimmed text matches `^/([A-Za-z0-9_]+)(?:@\S+)?(?:\s+([\s\S]*))?$`, it's a `command`. `name` is group 1 lowercased, and `args` is group 2 trimmed (or `""`).
       - Otherwise it's `text`, with the original text unchanged.
     - **`callback_query` whose `data` starts with `a:` and has a `message`:**
       - If `chat_id` is set and the message's chat differs, return null.
       - It's an `action`, with `action` set to the data minus its `a:` prefix, `ref = {telegram, chat, [message.message_id]}` and `ack_id = callback_query.id` as a string.
     - **Anything else** (edited_message, my_chat_member, a photo with no text, `tg:` callbacks, …) returns null. **It never raises.**

**Other methods:**
- `ack(incoming, toast?)`: for actions only, call `answerCallbackQuery` with `{callback_query_id, text?}` (`text` only when a toast is given). A no-op otherwise.
- `set_webhook(url)`: call `setWebhook` with `{url, secret_token: secret, allowed_updates: ["message","callback_query"], drop_pending_updates: true}`.
- `delete_webhook()`: call `deleteWebhook` with `{drop_pending_updates: true}`.
- `set_commands(list of {command, description})`: call `setMyCommands` with `{commands}`.

## Router

**Registration:**
- `command(name, handler)`: the name is lowercased. Registering the same name twice raises an error that contains the name.
- `action(prefix, handler)`.
- `text(handler)`.
- `fallback(handler)`.

Registration calls chain (they return the router).

**`handle(incoming, ctx) → bool`:**
- Picks the handler:
  - command → by name
  - text → the text handler
  - action → the **longest** registered prefix that the action starts with
- If no handler matches, the fallback is used.
- Returns false when nothing (not even the fallback) handled it.
- Handler return values are ignored.

## Language notes (allowed differences)

- **Python:** the sender field is `from_` (`from` is a keyword) and the ack field is `ack_id`. Handlers are synchronous callables. A duplicate command raises `ValueError`.
- **Go:** errors are returned, not thrown. A duplicate `Command` registration panics, with a message containing the name. `Handle` returns `(true, err)` when a handler fails. A `Button` with both or neither of `URL`/`Action` is a `TransportError`. Network methods take a `context.Context`.
- **TS:** `ackId`. Handlers may return anything; the return value is ignored.
- **All:** a message with no `chat.id` is ignored (Go/Python return nil/None; TS cannot receive one, since Telegram always sends `chat`).
