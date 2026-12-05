/**
 * tgnotify/router: dispatch transport-agnostic Incoming events to handlers.
 * Web-standard only: no `node:` imports, no `process`, never import ./index.ts.
 */
import type { Incoming } from "./core.js";

/** Return values are ignored; handlers may return whatever their last call returns. */
export type Handler<C> = (inc: Incoming, ctx: C) => unknown;

export interface Router<C> {
  command(name: string, h: Handler<C>): Router<C>;
  /** Longest matching prefix wins. */
  action(prefix: string, h: Handler<C>): Router<C>;
  text(h: Handler<C>): Router<C>;
  /** Unknown command, unmatched action, or text with no text handler. */
  fallback(h: Handler<C>): Router<C>;
  /** false = nothing handled (no matching handler and no fallback). */
  handle(inc: Incoming, ctx: C): Promise<boolean>;
}

export function createRouter<C = unknown>(): Router<C> {
  const commands = new Map<string, Handler<C>>();
  const actions: { prefix: string; h: Handler<C> }[] = [];
  let onText: Handler<C> | undefined;
  let onFallback: Handler<C> | undefined;

  const pick = (inc: Incoming): Handler<C> | undefined => {
    if (inc.kind === "command") return commands.get(inc.name);
    if (inc.kind === "text") return onText;
    let best: { prefix: string; h: Handler<C> } | undefined;
    for (const a of actions) {
      if (inc.action.startsWith(a.prefix) && (!best || a.prefix.length > best.prefix.length)) best = a;
    }
    return best?.h;
  };

  const r: Router<C> = {
    command(name, h) {
      const key = name.toLowerCase();
      if (commands.has(key)) throw new Error(`command "${key}" already registered`);
      commands.set(key, h);
      return r;
    },
    action(prefix, h) { actions.push({ prefix, h }); return r; },
    text(h) { onText = h; return r; },
    fallback(h) { onFallback = h; return r; },
    async handle(inc, ctx) {
      const h = pick(inc) ?? onFallback;
      if (!h) return false;
      await h(inc, ctx);
      return true;
    },
  };
  return r;
}
