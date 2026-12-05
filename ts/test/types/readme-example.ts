// Compile-only check: the README's webhook example must type-check under strict TS.
import { TelegramTransport } from "../../telegram.js";
import { createRouter } from "../../router.js";

export async function handle(req: Request, env: { BOT_TOKEN: string; HOOK_SECRET: string; CHAT_ID: string }) {
  const tg = new TelegramTransport({ token: env.BOT_TOKEN, webhookSecret: env.HOOK_SECRET, chatId: env.CHAT_ID });
  const router = createRouter()
    .command("ping", () => tg.send({ text: "pong" }))
    .action("b12:", async (inc) => { await tg.ack(inc, "Logged"); })
    .text((inc) => tg.send({ title: "Saved", sections: [{ heading: "Ideas", lines: [inc.kind === "text" ? inc.text : ""] }] }));
  const inc = await tg.parse(req);
  if (inc) await router.handle(inc, {});
  return new Response("ok");
}
