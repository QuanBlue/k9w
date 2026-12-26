// Wire types of the assistant (internal/ai/wire.go and types.go). Types only: this file
// has no runtime code, so the main bundle can import it for free.

export interface ViewContext {
  namespace: string;
  gvr: string;
  name: string;
  /** "table", "describe", "yaml", "logs", ... */
  view: string;
}

/** A resource the person pointed at with @ (docs/api.md F.1): a hint for the model, it grants nothing. */
export interface Mention {
  gvr: string;
  /** "" for a cluster-scoped resource. */
  namespace: string;
  name: string;
}

/** "compact": summarise the older turns now (/compact). */
export type TurnKind = "ask" | "answer" | "result" | "compact";
export type Outcome = "done" | "failed" | "rejected";

/** A text file that goes with a question or a typed answer (files.ts). */
export interface ClientFile {
  name: string;
  text: string;
}

/** A file that went with a message: the content is not kept for the page. */
export interface FileInfo {
  name: string;
  bytes: number;
  /** Values the server hid in it. */
  hidden?: number;
}

/** The payload of the WebSocket op "ai". */
export interface ClientTurn {
  conv: string;
  /** The revision the transcript on screen is at (Snapshot.rev, or the rev of the last done); a stale one is refused with code "conflict". */
  rev?: string;
  model: string;
  kind: TurnKind;
  text: string;
  context?: ViewContext;
  /** The resources @-mentioned in `text` (ask only; at most 5). */
  mentions?: Mention[];
  /** Attached text files (ask, or a typed answer; at most 3, 32 KiB together). */
  files?: ClientFile[];
  /** A security finding to explain (ask only, with an empty text): the server loads it. */
  findingId?: string;
  question?: string;
  choice?: number;
  proposal?: string;
  outcome?: Outcome;
  detail?: string;
  /** The namespace the conversation is scoped to and its pinned goal (ask only; empty clears). */
  ns?: string;
  goal?: string;
}

/** How full the context window is: the server's estimate of the next request, and the model's window, in tokens. */
export interface CtxInfo {
  used: number;
  max: number;
}

export interface Usage {
  in: number;
  out: number;
}

export interface Question {
  id: string;
  text: string;
  options: string[];
}

export type ActionKind = "scale" | "restart" | "delete" | "apply" | "helm_rollback" | "connect";

export interface Card {
  id: string;
  kind: ActionKind;
  gvr: string;
  namespace: string;
  name: string;
  reason: string;
  risk: string;
  undo: string;
  executable: boolean;
  blocked?: string;
  typeName: boolean;
  replicasFrom?: number;
  replicasTo?: number;
  before?: string;
  after?: string;
  resourceVersion?: string;
  revisionFrom?: number;
  revisionTo?: number;
  container?: string;
  host?: string;
  port?: number;
  tls?: boolean;
  impact?: string;
  /** Server-made cautions (a system namespace, a large scale-up); such a card asks for the name. */
  warnings?: string[];
  /** RFC 3339. */
  expires: string;
}

export interface ToolEvent {
  call: string;
  name: string;
  target: string;
  state: "start" | "ok" | "error";
  note?: string;
  /** How long the read took, in milliseconds (the final event). */
  ms?: number;
}

export type End = "answer" | "question" | "proposal" | "limit" | "refusal" | "stopped" | "error";

/** A frame of a turn, as the server sends it (minus the stream id and t). */
export interface AiEvent {
  ev: "conv" | "text" | "tool" | "question" | "proposal" | "sys" | "done";
  conv?: string;
  text?: string;
  tool?: ToolEvent;
  question?: Question;
  proposal?: Card;
  end?: End;
  usage?: Usage;
  note?: string;
  code?: string;
  /** With done: the context window in use. */
  ctx?: CtxInfo;
  /** With done: the conversation's new revision, to send with the next turn. */
  rev?: string;
}

/** "notice" is a polite refusal of the input guard (done.code "blocked"); "note" is any other ending; "sys" is a dim line about the conversation itself ("context compacted"); "summary" closes a turn ("Worked for 12s · done 19:09", client side only). */
export type ItemKind = "user" | "text" | "tool" | "question" | "answer" | "proposal" | "note" | "notice" | "sys" | "summary";
export type ItemOutcome = Outcome | "expired";

export interface Item {
  kind: ItemKind;
  text?: string;
  tool?: ToolEvent;
  question?: Question;
  proposal?: Card;
  outcome?: ItemOutcome;
  /** The files a user or answer item carried. */
  files?: FileInfo[];
  /** Client-side timing (never from the server): when it began and when it last changed, in ms since the epoch. */
  at?: number;
  end?: number;
  /** A "summary" line: how the turn ended, and the tokens it used when the server said. */
  tone?: "ok" | "stop" | "fail";
  usage?: Usage;
}

export type Waiting = "" | "question" | "proposal";

export interface Snapshot {
  id: string;
  /** The revision (ClientTurn.rev). */
  rev?: string;
  model: string;
  items: Item[];
  waiting: Waiting;
  running: boolean;
  usage: Usage;
  ns?: string;
  goal?: string;
  ctx?: CtxInfo;
}

/** Which key a model call will use: the person's own, the shared one, or none. */
export type KeyUse = "own" | "shared" | "none";

export interface ModelInfo {
  ref: string;
  label: string;
  provider: string;
  redact: boolean;
  /** Absent on older servers: treated as "shared". */
  key?: KeyUse;
  /** The provider needs a key and none is available: the model cannot be used yet. */
  unavailable?: boolean;
}

export interface AiInfo {
  models: ModelInfo[];
  readOnly: boolean;
  toolCallsPerTurn: number;
  /** At least one provider lets people add their own API key (:aikeys). */
  userKeys: boolean;
  /** Which questions admins can read: "off", "refused" or "all"; absent on older servers, which keep none. */
  questionLog?: string;
}

export interface ConversationSummary {
  id: string;
  title: string;
  model: string;
  updated: string;
}
