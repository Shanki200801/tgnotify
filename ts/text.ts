/**
 * Pure text helpers shared by the Node client and the Web-only modules.
 * Web-standard only: no `node:` imports, no `process`, never import ./index.ts.
 */
export const MAX_TEXT = 4000;

export const escapeHtml = (s: string) =>
  s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");

export function splitText(s: string, limit = MAX_TEXT): string[] {
  const out: string[] = [];
  let r = Array.from(s);
  while (r.length > limit) {
    let cut = limit;
    for (let i = limit; i > limit / 2; i--) if (r[i - 1] === "\n") { cut = i; break; }
    for (let i = cut - 1; i >= 0 && i > cut - 6; i--) {
      if (r[i] === ";") break;
      if (r[i] === "&") { cut = i; break; }
    }
    out.push(r.slice(0, cut).join(""));
    r = r.slice(cut);
  }
  if (r.length || !out.length) out.push(r.join(""));
  return out;
}
