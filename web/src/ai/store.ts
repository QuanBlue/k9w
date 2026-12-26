// The conversation outside any view: one per browser tab, shared by the panel and the
// full-screen view, so toggling between them (or closing and opening again) loses nothing.
// It wraps the pure reducer in a signal, owns the turn stream, and talks to the server.

import { say } from "./say";
import { createRoot, createSignal, type Accessor } from "solid-js";
import { ApiError, errorText } from "../api";
import { currentCluster, DEFAULT_CLUSTER } from "../cluster";
import type { StreamFrame } from "../ws/protocol";
import type { StreamHandle, WsClient } from "../ws/client";
import { prefChanged } from "../prefsBus";
import { getAiInfo, getConversation } from "./api";
import { pickUsable } from "./models";
import { cut, execute } from "./propose";
import { CONFLICT, emptyConv, GONE, pendingProposal, pendingQuestion, reduce, type Act, type ConvState } from "./state";
import { textBytes } from "./files";
import type { AiInfo, ClientFile, ClientTurn, Mention, ModelInfo, ViewContext } from "./wire";

const MODEL_KEY = "k9w.ai.model";
const CONV_KEY = "k9w.ai.conv";
const TIMED = new Set<Act["type"]>(["asked", "answered", "decided", "event", "failed", "stopped"]);

function store(kind: "local" | "session"): Storage | null {
  try {
    return kind === "local" ? localStorage : sessionStorage;
  } catch {
    return null;
  }
}

export interface Store {
  state: Accessor<ConvState>;
  /** undefined: not loaded yet; null: this account may not use the assistant. */
  info: Accessor<AiInfo | null | undefined>;
  loadError: Accessor<string>;
  model: Accessor<ModelInfo | undefined>;
  /** A proposal's write request is in flight. */
  executing: Accessor<boolean>;
  /** Why a proposal failed, by card id (the server's items carry no detail). */
  details: Accessor<Record<string, string>>;
  /** Field conflicts of apply cards, by card id: the server's message. The card then waits for a force. */
  conflicts: Accessor<Record<string, string>>;
  load(): Promise<void>;
  /** Reads the models again (their keys changed): a model that became unusable is replaced. */
  refresh(): Promise<void>;
  setModel(ref: string): void;
  ask(text: string, context?: ViewContext, mentions?: Mention[], files?: ClientFile[]): void;
  /** Asks for an explanation of a security finding in a new conversation; false while a turn runs. Only the id is sent. */
  /** `ref` says which finding it is, under the question. */
  askFinding(id: string, ref?: string): boolean;
  answer(text: string, choice?: number, files?: ClientFile[]): void;
  /** force: the second confirmation of an apply that conflicted with another field manager. */
  confirm(force?: boolean): Promise<void>;
  reject(reason?: string): void;
  stop(): void;
  /** /compact: the server summarises the older turns now. */
  compact(): void;
  /** A fresh conversation. The old one stays on the server (see /history). */
  newConversation(): void;
  /** Reopens a conversation of the server. */
  open(id: string): Promise<void>;
  /** /ns and /goal: kept with the conversation, sent with the next question. "" clears. */
  scope(s: { ns?: string; goal?: string }): void;
  dispose(): void;
}

/** What the transcript keeps of the files: never the text. */
const sentInfo = (files?: ClientFile[]) => (files?.length ? { files: files.map((f) => ({ name: f.name, bytes: textBytes(f.text) })) } : {});

function create(ws: WsClient, cluster: string): Store {
  const convKey = cluster && cluster !== DEFAULT_CLUSTER ? `${CONV_KEY}.${cluster}` : CONV_KEY;
  const [state, setState] = createSignal<ConvState>(emptyConv());
  const [info, setInfo] = createSignal<AiInfo | null | undefined>(undefined);
  const [loadError, setLoadError] = createSignal("");
  const [executing, setExecuting] = createSignal(false);
  const [details, setDetails] = createSignal<Record<string, string>>({});
  const [conflicts, setConflicts] = createSignal<Record<string, string>>({});
  let handle: StreamHandle | undefined;
  let alive = true;
  // Set once the person acts in the panel (asks, starts or opens a conversation, sets a goal or a
  // scope): the conversation a reload takes back arrives later and must not replace theirs.
  let acted = false;

  // The reducer times a turn only when given a clock: the store is where the clock is.
  const dispatch = (a: Act) => setState((s) => reduce(s, "at" in a || !TIMED.has(a.type) ? a : ({ ...a, at: Date.now() } as Act)));
  const model = () => info()?.models.find((m) => m.ref === state().model);

  function remember(conv: string) {
    try {
      if (conv) store("session")?.setItem(convKey, conv);
      else store("session")?.removeItem(convKey);
    } catch {
      // storage full or blocked: the conversation just does not survive a reload
    }
  }

  /** A turn that was running when the socket dropped is gone on the server: read the conversation again. */
  async function resync() {
    const id = state().conv;
    if (!id) return;
    try {
      const snap = await getConversation(id);
      if (alive && state().conv === id && !handle) dispatch({ type: "restore", snap: { ...snap, running: false } });
    } catch (e) {
      if (alive && e instanceof ApiError && (e.status === 404 || e.status === 403)) {
        if (e.status === 403) setInfo(null);
        dispatch({ type: "reset" });
        remember("");
      }
    }
  }

  /** Another tab or window continued the conversation: show its latest state. */
  async function reload() {
    const id = state().conv;
    if (!id) return;
    try {
      const snap = await getConversation(id);
      if (alive && state().conv === id && !handle) dispatch({ type: "reloaded", snap: { ...snap, running: false } });
    } catch (e) {
      if (alive && e instanceof ApiError && (e.status === 404 || e.status === 403)) {
        if (e.status === 403) setInfo(null);
        dispatch({ type: "reset" });
        remember("");
      }
    }
  }

  function onFrame(f: StreamFrame) {
    if (!alive) return;
    if (f.t === "ai") {
      dispatch({ type: "event", ev: f });
      if (f.ev === "conv" && f.conv) remember(f.conv);
      if (f.ev === "done") {
        handle = undefined;
        if (f.code === GONE) remember(""); // a reload must not ask for it again
        if (f.code === CONFLICT) void reload();
      }
    } else if (f.t === "err") {
      handle = undefined;
      dispatch({ type: "failed", note: f.reason === "disconnected" ? "connection lost: the answer was cut off" : f.message || `error ${f.code}` });
      if (f.reason === "disconnected") void resync();
    }
  }

  // The finding last asked about: its question is only words on screen, the id is what the server
  // reads. Asking the same words again (a retry after a lost connection) sends the id again.
  let lastFinding: { id: string; text: string; ref?: string } | undefined;

  function turn(t: Omit<ClientTurn, "conv" | "model">) {
    const s = state();
    handle = ws.openStream({ op: "ai", ai: { ...t, conv: s.conv, ...(s.conv && s.rev ? { rev: s.rev } : {}), model: s.model } }, { onFrame });
  }

  function pickModel(models: ModelInfo[]): string {
    return pickUsable(models, store("local")?.getItem(MODEL_KEY));
  }

  async function doLoad() {
    setLoadError("");
    try {
      const i = await getAiInfo();
      if (!alive) return;
      setInfo(i);
      if (!i) return;
      if (!state().model || !i.models.some((m) => m.ref === state().model)) dispatch({ type: "model", model: pickModel(i.models) });
      // A reload keeps the conversation on the server: take it back.
      const id = store("session")?.getItem(convKey);
      if (id && !state().conv && !acted) {
        try {
          const snap = await getConversation(id);
          if (alive && !state().conv && !acted) dispatch({ type: "restore", snap: { ...snap, running: false, model: i.models.some((m) => m.ref === snap.model) ? snap.model : state().model } });
        } catch (e) {
          // Only one that is gone is forgotten: after a passing error the next reload finds it.
          if (e instanceof ApiError && (e.status === 404 || e.status === 403)) remember("");
        }
      }
    } catch (e) {
      if (alive) setLoadError(errorText(e));
      loading = undefined; // the next open tries again
    }
  }

  let loading: Promise<void> | undefined;
  let loadedOnce = false;

  const self: Store = {
    state,
    info,
    loadError,
    model,
    executing,
    details,
    conflicts,
    load() {
      // One request however many views ask; opening the panel again re-reads the model list,
      // which an admin or a key change may have altered since.
      if (loading && loadedOnce) void self.refresh();
      return (loading ??= doLoad().then(() => void (loadedOnce = true)));
    },
    async refresh() {
      try {
        const i = await getAiInfo();
        if (!alive) return;
        setInfo(i);
        if (!i) {
          handle?.close();
          handle = undefined;
          dispatch({ type: "model", model: "" });
          return;
        }
        const cur = i.models.find((m) => m.ref === state().model);
        if (!cur || cur.unavailable) dispatch({ type: "model", model: pickUsable(i.models, store("local")?.getItem(MODEL_KEY)) });
      } catch {
        // the list stays as it was
      }
    },
    setModel(ref) {
      dispatch({ type: "model", model: ref });
      try {
        store("local")?.setItem(MODEL_KEY, ref);
        prefChanged();
      } catch {
        // not remembered
      }
    },
    ask(text, context, mentions, files) {
      if (state().running || !text.trim()) return;
      if (lastFinding && text.trim() === lastFinding.text && !files?.length) return void self.askFinding(lastFinding.id, lastFinding.ref);
      acted = true;
      dispatch({ type: "asked", text, ...sentInfo(files) });
      const { ns, goal } = state();
      turn({ kind: "ask", text, context, ...(mentions?.length ? { mentions } : {}), ...(files?.length ? { files } : {}), ...(ns ? { ns } : {}), ...(goal ? { goal } : {}) });
    },
    askFinding(id, ref) {
      if (state().running) return false;
      self.newConversation();
      const question = say("Explain this security finding.", "Giải thích security finding này.");
      lastFinding = { id, ref, text: ref ? `${question}\n${ref}` : question };
      dispatch({ type: "asked", text: lastFinding.text });
      turn({ kind: "ask", text: "", findingId: id });
      return true;
    },
    answer(text, choice, files) {
      const q = pendingQuestion(state());
      if (!q || state().running) return;
      const shown = choice !== undefined ? (q.options[choice] ?? String(choice + 1)) : text;
      dispatch({ type: "answered", text: shown, ...sentInfo(files) });
      turn(choice !== undefined ? { kind: "answer", text: "", question: q.id, choice } : { kind: "answer", text, question: q.id, ...(files?.length ? { files } : {}) });
    },
    async confirm(force = false) {
      const card = pendingProposal(state());
      if (!card || executing() || state().running) return;
      if (force && !conflicts()[card.id]) return; // nothing to force
      setExecuting(true);
      const r = await execute(card, force);
      if (!alive) return;
      setExecuting(false);
      if (r.cancelled) return;
      if (r.conflict !== undefined) {
        // Not decided: the person sees what the other manager owns and may force it.
        setConflicts((c) => ({ ...c, [card.id]: r.conflict! }));
        return;
      }
      if (r.detail) setDetails((d) => ({ ...d, [card.id]: r.detail }));
      dispatch({ type: "decided", outcome: r.outcome, detail: r.detail });
      turn({ kind: "result", text: "", proposal: card.id, outcome: r.outcome, detail: r.detail });
    },
    reject(reason = "") {
      const card = pendingProposal(state());
      if (!card || executing() || state().running) return;
      const detail = cut(reason.trim());
      if (detail) setDetails((d) => ({ ...d, [card.id]: detail }));
      dispatch({ type: "decided", outcome: "rejected", detail });
      turn({ kind: "result", text: "", proposal: card.id, outcome: "rejected", detail });
    },
    compact() {
      const s = state();
      if (!s.conv || s.running || s.waiting) return;
      dispatch({ type: "compacting" });
      turn({ kind: "compact", text: "" });
    },
    stop() {
      if (!state().running) return;
      handle?.close();
      handle = undefined;
      dispatch({ type: "stopped" });
    },
    newConversation() {
      acted = true;
      handle?.close();
      handle = undefined;
      remember("");
      setDetails({});
      setConflicts({});
      dispatch({ type: "reset" });
    },
    async open(id) {
      acted = true;
      handle?.close();
      handle = undefined;
      const snap = await getConversation(id);
      if (!alive) return;
      const ms = info()?.models ?? [];
      setDetails({});
      setConflicts({});
      dispatch({ type: "restore", snap: { ...snap, running: false, model: ms.some((m) => m.ref === snap.model) ? snap.model : state().model } });
      remember(snap.id);
    },
    scope(s) {
      acted = true;
      dispatch({ type: "scope", ...s });
    },
    dispose() {
      alive = false;
      handle?.close();
      handle = undefined;
      remember("");
    },
  };
  return self;
}

let current: { store: Store; ws: WsClient; cluster: string; dispose: () => void } | undefined;

/** The shared conversation store of this tab for the active cluster (made on first use). */
export function aiStore(ws: WsClient): Store {
  const cluster = currentCluster();
  if (current && current.ws === ws && current.cluster === cluster) return current.store;
  current?.dispose();
  createRoot((dispose) => {
    const s = create(ws, cluster);
    current = { store: s, ws, cluster, dispose: () => (s.dispose(), dispose()) };
  });
  return current!.store;
}

/** Reads the model list again, if the assistant was opened in this tab (its keys changed). */
export function refreshAiInfo(): Promise<void> {
  return current?.store.refresh() ?? Promise.resolve();
}

/** Forgets the conversation (sign-out or cluster switch): another account or cluster must not see it. */
export function disposeAiStore(cluster?: string) {
  if (cluster !== undefined && current && current.cluster !== cluster) return;
  current?.dispose();
  current = undefined;
}
