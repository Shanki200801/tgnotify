/**
 * tgnotify/core: transport-agnostic message types for chat bots.
 * Modules build an OutMessage; a Transport (Telegram today, Discord later)
 * renders it, and turns platform webhooks into Incoming events.
 * Web-standard only: no `node:` imports, no `process`, never import ./index.ts.
 */

export type OutButton = { label: string; url: string } | { label: string; action: string };

export interface Section { heading?: string; lines: string[] }

export interface OutMessage {
  title?: string;
  sections?: Section[];
  /** Free body after the sections. */
  text?: string;
  /** Rows of buttons. */
  buttons?: OutButton[][];
  silent?: boolean;
  /** Title, headings, lines and text are already platform markup; don't escape. */
  html?: boolean;
}

export interface MessageRef { transport: string; chat: string; ids: number[] }

interface Base { transport: string; chat: string; from: string; raw: unknown }

export type Incoming =
  | (Base & { kind: "text"; text: string })
  | (Base & { kind: "command"; name: string; args: string })
  | (Base & { kind: "action"; action: string; ref: MessageRef; ackId: string });

export interface TransportCapabilities { freeText: boolean; maxButtonsPerRow: number }

export interface Transport {
  readonly name: string;
  readonly capabilities: TransportCapabilities;
  send(msg: OutMessage, chat?: string): Promise<MessageRef>;
  edit(ref: MessageRef, msg: OutMessage): Promise<void>;
  /** Verifies the request is authentic; null for anything not understood or not allowed. */
  parse(req: Request): Promise<Incoming | null>;
  /** Acknowledge a button tap (stops the client spinner). No-op for other kinds. */
  ack(inc: Incoming, toast?: string): Promise<void>;
}

export class TransportError extends Error { name = "TransportError"; }
