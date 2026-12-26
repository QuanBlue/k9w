// The assistant's conversation: status line, transcript, context chip, input. One component
// for both shells (the panel next to a view, and the full-screen view); the conversation
// itself lives in the store, so nothing here owns state worth losing.

import { copyText } from "./clipboard";
import { NO_PROVIDER, hasProvider } from "./visibility";
import { createEffect, createMemo, createSignal, For, Index, on, onCleanup, onMount, Show, type Accessor, type JSX } from "solid-js";
import { isTypingTarget } from "../keys";
import { prefillText, takePrefill } from "./prefill";
import { Banner, Frame } from "../components/Frame";
import { Hint, Hints, MenuBox } from "../components/MenuBox";
import { ConfirmDialog } from "../components/Dialogs";
import { menuAt } from "../components/ContextMenu";
import { Splitter } from "../components/Splitter";
import { ApiError } from "../api";
import { ago } from "../clusters";
import { Logo } from "../components/Logo";
import type { Registry } from "../resources";
import type { Route } from "../router";
import { shownTracker } from "./guard";
import { aiKey, optionKey, type KeyState } from "./input";
import { formatMs, formatSecs, toolFacts } from "./tool";
import { spinnerFrame, statusDetail, summaryHover, textHover, toolBrief, toolHover, verbFor } from "./turn";
import { cardRoute, toolLink } from "./links";
import { keyNote, questionLogNote, UNAVAILABLE, usable } from "./models";
import { exportName, toMarkdown } from "./exportmd";
import { rotate, starters } from "./suggest";
import { cleanGoal, COMMANDS, matchModel, parseNs, parseSlash, suggest, type Cmd, type Suggestion } from "./slash";
import { deleteConversation, listConversations, renameConversation } from "./api";
import { checkTitle, clampAfterDelete, withoutConv, withTitle } from "./convEdit";
import { KEEP_NOTE, newestFirst } from "./recent";
import { Markdown } from "./Markdown";
import { ProposalCard } from "./Proposal";
import { addQuote, formatQuotes, pickSelection } from "./cite";
import { FileChips, FileIcon, SentFiles } from "./FileChip";
import { filesToSend, MAX_FILES, readFile, type HeldFile } from "./files";
import { droppedFiles, type PickedFile } from "../term/uploads";
import { CiteButton, CiteChips, CitedText } from "./CiteChip";
import { ctxLabel, ctxTitle, ctxWarn, usageLabel, usageTitle } from "./context";
import { accept, activeToken, findMentions, fuzzy, kindEntries, MAX_MENTIONS, nsEntries, objectEntries, pieces, stageOf, type Entry } from "./mention";
import type { TableFrame } from "../ws/protocol";
import { confirmBlock } from "./propose";
import { visible } from "./safe";
import { pendingProposal, pendingQuestion, shownItems } from "./state";
import { groupSteps, stepCount, type StepsBlock } from "./steps";
import type { Store } from "./store";
import type { Card, ClientFile, ConversationSummary, Item, ToolEvent, ViewContext } from "./wire";
import SizeIcon from "../components/SizeIcon";

export type Mode = "panel" | "full";

/** One is shown on the welcome screen. */
const TIPS = [
  "select text + q \u2192 quote it",
  "x drops the context chip",
  "@ mentions a resource",
  "drop a log or config file to ask about it",
  "ctrl-l starts a new conversation",
  "/compact frees context",
  "shift-tab next model \u00b7 ctrl-o all",
  "/goal pins what you are after",
  "/ns limits it to a namespace",
  "y confirms a proposal, n rejects",
];

export interface ConversationProps {
  store: Store;
  mode: Mode;
  /** What the person is looking at, for the context chip. */
  context: Accessor<ViewContext | null>;
  reg: Accessor<Registry | null>;
  /** Jump to an object's view. */
  open: (r: Route) => void;
  onClose: () => void;
  onToggleSize: () => void;
  /** Give the keyboard back to the view, leaving the panel open. */
  onFocusView: (dir: 1 | -1) => void;
  /** The keyboard focus moved into or out of the assistant. */
  onFocusChange: (inside: boolean) => void;
  /** Open "My API keys" (:aikeys); offered in the model list when a provider takes personal keys. */
  onKeys?: () => void;
  /** Open Admin → AI when no provider is configured (super-admins). */
  onAdminAI?: () => void;
  /** Namespace names, for /ns completion. */
  namespaces?: Accessor<string[]>;
  /** The namespace of the page ("" = all), where an @ mention looks first. */
  ns?: Accessor<string>;
  /** Lists the objects of a kind (a table subscription; returns the unsubscribe), for @ mentions. */
  listObjects?: (gvr: string, ns: string, on: (f: TableFrame) => void) => () => void;
}

/** A line the assistant UI itself writes under the transcript (a command's answer or error); never sent anywhere. */
interface Local {
  kind: "info" | "err" | "help";
  text: string;
}

/** When each proposal card was first on screen: its confirm keys wait (guard.ts). Survives panel/full toggles. */
const shownCards = shownTracker();

/** The sentence behind the read-only badge. */
const READ_ONLY_NOTE = "server is read-only: proposals are advice only";

const reducedMotion = () => typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;

const MAX_INPUT = 8000;
const INPUT_MAX_PX = 160;

function chipLabel(c: ViewContext): string {
  const res = c.gvr.split("/").pop() ?? "";
  const what = [c.namespace, res, c.name].filter(Boolean).join("/");
  return `${what || "cluster"} · ${c.view}`;
}

export function Conversation(props: ConversationProps): JSX.Element {
  const st = props.store;
  const s = st.state;
  let root!: HTMLDivElement;
  let logEl!: HTMLDivElement;
  let input: HTMLTextAreaElement | undefined;
  let mirrorEl: HTMLDivElement | undefined;
  const [draft, setDraft] = createSignal("");
  const [stick, setStick] = createSignal(true);
  const [picking, setPicking] = createSignal(false);
  const [pickAt, setPickAt] = createSignal(0);
  const [typed, setTyped] = createSignal("");
  const [hint, setHint] = createSignal("");
  const [now, setNow] = createSignal(Date.now());
  /** Once a second while a turn runs: the status line and the hovers of what is still going. */
  const [tick, setTick] = createSignal(Date.now());
  const [dismissed, setDismissed] = createSignal("");
  /** Every turn shows its steps, and every tool line its details (t). */
  const [toolsOpen, setToolsOpen] = createSignal(false);
  // slash commands
  const [locals, setLocals] = createSignal<Local[]>([]);
  const [popDismissed, setPopDismissed] = createSignal(false);
  const [popAt, setPopAt] = createSignal(0);
  let slashEl: HTMLDivElement | undefined;
  const [histOpen, setHistOpen] = createSignal(false);
  const [hist, setHist] = createSignal<ConversationSummary[]>([]);
  const [histAt, setHistAt] = createSignal(0);
  const [histLoading, setHistLoading] = createSignal(false);
  const [histErr, setHistErr] = createSignal("");
  let histSeq = 0;
  /** The last conversations, shown on the welcome screen. */
  const [recent, setRecent] = createSignal<ConversationSummary[]>([]);
  const [inside, setInside] = createSignal(false);
  /** Quoted text held for the next question (cite.ts). */
  const [quotes, setQuotes] = createSignal<string[]>([]);
  /** Files held for the next question (files.ts), and a drag of files over the assistant. */
  const [files, setFiles] = createSignal<HeldFile[]>([]);
  const [dragging, setDragging] = createSignal(false);
  /** The pending card has been on screen long enough to be confirmed. */
  const [armed, setArmed] = createSignal(false);

  const info = () => st.info();
  const ready = () => !!info();
  const chip = createMemo(() => {
    const c = props.context();
    return c && JSON.stringify(c) !== dismissed() ? c : null;
  });
  const card = createMemo(() => pendingProposal(s()));
  const question = createMemo(() => pendingQuestion(s()));
  const shown = createMemo(() => {
    const { from, hidden } = shownItems(s().items);
    const items = s().items.slice(from);
    return { hidden, from, items, blocks: groupSteps(items, s().running && s().turn !== null) };
  });
  /** Steps the person opened or closed by hand. The key changes when the turn ends, so its steps fold then. */
  const [stepsSet, setStepsSet] = createSignal<Record<string, boolean>>({});
  const stepsKey = (b: StepsBlock) => `${s().conv}/${shown().from + b.items[0]!.index}/${b.live ? "live" : "done"}`;
  const stepsOpen = (b: StepsBlock) => stepsSet()[stepsKey(b)] ?? (b.live || toolsOpen());

  /** The newest item that is not a summary line: a closing question before the summary is still the last text. */
  const lastIndex = createMemo(() => {
    const items = shown().items;
    for (let i = items.length - 1; i >= 0; i--) if (items[i]!.kind !== "summary") return i;
    return -1;
  });

  // ---- focus ----
  function focusInput() {
    queueMicrotask(() => (input?.isConnected ? input.focus({ preventScroll: true }) : root?.focus({ preventScroll: true })));
  }
  /**
   * A click anywhere in the panel puts the caret in the input, unless it was on something that
   * acts (a button, a link, an option, a tool line, a field) or it selected text (to quote it).
   * A pending proposal keeps the focus outside the input, where y / n / f answer it.
   */
  function clickToInput(e: MouseEvent) {
    const t = e.target as HTMLElement | null;
    if (!t || t.closest("button, a, input, textarea, select, label, [role=option], [contenteditable], .ai-tool-row, .ai-models, .ai-slash, .ai-side, .splitter, [data-menu]")) return;
    const sel = window.getSelection();
    if (sel && !sel.isCollapsed && sel.toString().trim() !== "") return;
    if (picking() || histOpen() || s().waiting === "proposal") return;
    focusInput();
  }
  function setInsideNow(v: boolean) {
    if (inside() === v) return;
    setInside(v);
    props.onFocusChange(v);
  }
  onMount(() => {
    const fin = () => setInsideNow(true);
    const fout = (e: FocusEvent) => setInsideNow(!!e.relatedTarget && root.contains(e.relatedTarget as Node));
    root.addEventListener("focusin", fin);
    root.addEventListener("focusout", fout);
    document.addEventListener("keydown", onKey, true);
    onCleanup(() => {
      root.removeEventListener("focusin", fin);
      root.removeEventListener("focusout", fout);
      document.removeEventListener("keydown", onKey, true);
      props.onFocusChange(false);
    });
    void st.load();
    focusInput();
  });
  // The input exists once the server said what the assistant can do.
  createEffect(on(ready, (r) => r && focusInput()));
  // The cluster diagnostic's "Ask the assistant": its question waits in the input to be read and sent.
  createEffect(() => {
    if (!ready() || prefillText() === null || s().running) return;
    const t = takePrefill();
    if (t !== null) {
      setInput(t);
      focusInput();
    }
  });

  // ---- transcript scrolling ----
  function onScroll() {
    setStick(logEl.scrollTop + logEl.clientHeight >= logEl.scrollHeight - 8);
  }
  createEffect(() => {
    s();
    if (stick()) queueMicrotask(() => logEl && (logEl.scrollTop = logEl.scrollHeight));
  });

  createEffect(() => {
    if (!s().running) return;
    setTick(Date.now());
    const t = setInterval(() => setTick(Date.now()), 1000);
    onCleanup(() => clearInterval(t));
  });

  // ---- proposal clock and focus ----
  createEffect(() => {
    if (!card()) return;
    setNow(Date.now());
    const t = setInterval(() => setNow(Date.now()), 1000);
    onCleanup(() => clearInterval(t));
  });
  createEffect(
    on(
      () => card()?.id,
      (id) => {
        setTyped("");
        setHint("");
        if (id) {
          shownCards.see(id);
          const wait = shownCards.waitMs(id);
          setArmed(wait === 0);
          if (wait > 0) {
            const t = setTimeout(() => setArmed(true), wait + 20); // a timer may fire a hair early: allowed() would still say no
            onCleanup(() => clearTimeout(t));
          }
        }
        if (!id || !inside()) return;
        const c = card()!;
        // y and n need the input out of the way; a name to type needs its own field.
        queueMicrotask(() => {
          const name = root.querySelector<HTMLInputElement>(".ai-name");
          if (c.typeName && c.executable && name) name.focus({ preventScroll: true });
          else if (draft() === "") root.focus({ preventScroll: true });
        });
      },
    ),
  );

  // ---- actions ----
  function clearDraft() {
    setDraft("");
    if (input) {
      input.value = "";
      input.style.height = "auto";
    }
  }

  const lastUserPrompt = (): string => {
    const items = s().items;
    for (let i = items.length - 1; i >= 0; i--) {
      const it = items[i]!;
      if (it.kind === "user" && it.text?.trim()) return it.text;
    }
    return "";
  };
  function retryLastPrompt() {
    const text = lastUserPrompt();
    const reg = props.reg();
    const ms = reg ? findMentions(text, reg, defaultNs()) : [];
    setLocals([]);
    setStick(true);
    st.ask(text, chip() ?? undefined, ms);
  }
  function startNewConversation() {
    if (s().running) {
      setHint("stop the current response first (ctrl-c)");
      return;
    }
    st.newConversation();
    clearDraft();
    setFiles([]);
    setLocals([]);
    setStick(true);
    focusInput();
  }

  // A file is held for one conversation: leaving it, in whatever way, drops the file.
  createEffect(on(() => s().conv, (now, was) => was && now !== was && setFiles([]), { defer: true }));
  /** Reads dropped or pasted files and holds the ones that may be sent. */
  async function attach(picked: PickedFile[]) {
    const bad: string[] = [];
    for (const p of picked) {
      if (files().length >= MAX_FILES) {
        bad.push(`${MAX_FILES} files at most: click one to drop it`);
        break;
      }
      const r = await readFile(p.file, p.folder);
      if ("error" in r) bad.push(r.error);
      // Two drops can be read at the same time.
      else setFiles((fs) => (fs.length < MAX_FILES ? [...fs.filter((f) => f.name !== r.file.name), r.file] : fs));
    }
    setHint(bad.join("; "));
    focusInput();
  }
  function pickFiles() {
    const el = document.createElement("input");
    el.type = "file";
    el.multiple = true;
    el.onchange = () => void attach([...(el.files ?? [])].map((file) => ({ file })));
    el.click();
  }
  const hasFiles = (dt: DataTransfer | null) => !!dt && [...(dt.types ?? [])].includes("Files");

  function submit() {
    const text = draft().trim();
    const cur = s();
    setHint("");
    // A slash command is the assistant's own: it never goes to the model, whatever it waits for.
    const sl = parseSlash(text);
    if (sl.kind === "run") {
      clearDraft();
      return void runCommand(sl.cmd, sl.arg);
    }
    if (sl.kind === "unknown") return say("err", `unknown command /${sl.name}: /help lists them (//${sl.name} sends it as text)`);
    if (sl.kind === "escape") return sendText(sl.text, cur);
    return sendText(text, cur);
  }

  function sendText(text: string, cur: ReturnType<typeof s>) {
    setLocals([]);
    if (cur.running) return setHint("an answer is on its way: wait for it, or press ctrl-c to stop it");
    // The quotes go with whatever is sent: a question, an answer to the assistant's question,
    // or the reason for rejecting a proposal; once sent they leave the input.
    const sent = () => (setQuotes([]), setFiles([]), clearDraft(), setStick(true));
    if (files().length && cur.waiting === "proposal") return setHint("decide on the proposal first (y or n): the file goes with a question");
    if (files().length && !text) return setHint("type what you want to know about the file");
    const held = filesToSend(files());
    if (!held) return setHint("the file has lines too long to send a part of: attach a smaller piece");
    const fs = held.map(({ name, text }) => ({ name, text }));
    if (cur.waiting === "proposal") {
      if (!text) return setHint("press y to confirm or n to reject; typed text is sent as the reason for rejecting");
      st.reject(formatQuotes(quotes(), text));
      return sent();
    }
    if (!text) return;
    if (cur.waiting === "question") {
      st.answer(formatQuotes(quotes(), text), ...((fs.length ? [undefined, fs] : []) as [undefined?, ClientFile[]?]));
      return sent();
    }
    if (!cur.model) return setHint("no model is configured on this server");
    if (model() && !usable(model()!)) return setHint(UNAVAILABLE);
    const reg = props.reg();
    const ms = reg ? findMentions(text, reg, defaultNs()) : [];
    if (ms.length > MAX_MENTIONS) return setHint(`${MAX_MENTIONS} mentions at most per question: remove ${ms.length - MAX_MENTIONS}`);
    st.ask(formatQuotes(quotes(), text), chip() ?? undefined, ms, ...(fs.length ? [fs] : []));
    sent();
  }

  // ---- slash commands ----
  const slashCtx = () => ({
    models: (info()?.models ?? []).map((m) => ({ ref: m.ref, label: m.label })),
    namespaces: props.namespaces?.() ?? [],
    keys: offerKeys(),
  });
  const sugg = createMemo<Suggestion[]>(() => (popDismissed() || !ready() ? [] : suggest(draft(), slashCtx())));

  // ---- @ mentions: the kinds, then the objects of one kind, under an "@" in the input ----
  const [caret, setCaret] = createSignal(0);
  const [objs, setObjs] = createSignal<{ ns: string; name: string }[]>([]);
  const [objNote, setObjNote] = createSignal("");
  const defaultNs = () => s().ns || props.ns?.() || "";
  const mtok = createMemo(() => (draft().startsWith("/") ? null : activeToken(draft(), caret())));
  const mstage = createMemo(() => {
    const t = mtok();
    const r = props.reg();
    return t && r && ready() ? stageOf(t.query, r, defaultNs()) : null;
  });
  const mtarget = createMemo(
    () => {
      const st = mstage();
      return st && st.stage === "obj" ? { gvr: st.res.gvr, ns: st.res.namespaced ? st.ns : "" } : null;
    },
    undefined,
    { equals: (a, b) => a?.gvr === b?.gvr && a?.ns === b?.ns },
  );
  createEffect(() => {
    const t = mtarget();
    setObjs([]);
    setObjNote("");
    if (!t || !props.listObjects) return;
    setObjNote("loading\u2026");
    const m = new Map<string, { ns: string; name: string }>();
    const flush = () => setObjs([...m.values()].sort((a, b) => (a.ns + "/" + a.name < b.ns + "/" + b.name ? -1 : 1)));
    const unsub = props.listObjects(t.gvr, t.ns, (f) => {
      if (f.t === "rows") {
        for (const r of f.rows) if (m.size < 5000) m.set(r.uid, { ns: r.ns, name: r.name });
        if (!f.more) setObjNote("");
        flush();
      } else if (f.t === "diff") {
        for (const r of [...(f.add ?? []), ...(f.upd ?? [])]) if (m.size < 5000) m.set(r.uid, { ns: r.ns, name: r.name });
        for (const u of f.del ?? []) m.delete(u);
        flush();
      } else if (f.t === "err") {
        setObjNote(f.code === 403 ? "you may not list these" : `cannot list: ${f.message}`);
      }
    });
    onCleanup(unsub);
  });
  const mrows = createMemo<Entry[]>(() => {
    const st = mstage();
    const r = props.reg();
    if (!st || !r || popDismissed()) return [];
    // The objects of the namespace, then the other namespaces to go to ("@pod/kube-system/").
    return st.stage === "kind" ? kindEntries(r, st.q) : [...objectEntries(st, objs(), r), ...nsEntries(st, props.namespaces?.() ?? [], r)];
  });
  const mopen = () => !popDismissed() && mrows().length + (mstage()?.stage === "obj" ? 1 : 0) > 0;
  const menuKind = (): "slash" | "mention" | "" => (sugg().length > 0 ? "slash" : mopen() ? "mention" : "");
  const rows = (): { label: string; hint: string; desc: string }[] => (menuKind() === "slash" ? sugg() : mrows());
  const popup = () => menuKind() !== "";
  const menuTitle = () => {
    const st = mstage();
    if (menuKind() === "slash") return "Commands";
    return st?.stage === "obj" ? st.res.title + (st.res.namespaced ? (st.ns ? ` in ${st.ns}` : " in all namespaces") : "") : "Resources";
  };
  const emptyNote = () => objNote() || "no match";
  createEffect(on(draft, () => (setPopDismissed(false), setPopAt(0)), { defer: true }));
  // The list scrolls with the arrow keys: the chosen command stays in view.
  createEffect(
    on([popAt, rows], () => {
      if (!popup()) return;
      queueMicrotask(() => {
        if (!slashEl) return;
        if (Math.min(popAt(), rows().length - 1) <= 0) return void (slashEl.scrollTop = 0);
        slashEl.querySelector(".ai-slash-row.sel")?.scrollIntoView({ block: "nearest" });
      });
    }),
  );

  // The model list and the history scroll with the keys: the chosen row stays in view.
  createEffect(
    on([picking, pickAt, histOpen, histAt, hist], () => {
      if (!picking() && !histOpen()) return;
      queueMicrotask(() => root?.querySelector(".ai-models .picker-item.sel")?.scrollIntoView({ block: "nearest" }));
    }),
  );

  /** A line under the transcript, from the UI itself. */
  function say(kind: Local["kind"], text: string) {
    setLocals((l) => [...l, { kind, text }]);
    setStick(true);
  }

  function setInput(v: string) {
    setDraft(v);
    if (input) {
      input.value = v;
      autosize();
      input.setSelectionRange(v.length, v.length);
    }
    setCaret(v.length);
  }

  /** Accepting a row of the @ list: a kind goes on to its objects, an object closes the mention. */
  function pickMention(i: number) {
    const e = mrows()[i]!;
    const tok = mtok()!;
    const reg = props.reg()!;
    if (e.final) {
      const rest = draft().slice(0, tok.start) + draft().slice(tok.end);
      if (findMentions(rest, reg, defaultNs()).length >= MAX_MENTIONS) return setHint(`${MAX_MENTIONS} mentions at most per question`);
    }
    const r = accept(draft(), tok, e);
    setDraft(r.text);
    if (input) {
      input.value = r.text;
      autosize();
      input.setSelectionRange(r.caret, r.caret);
    }
    setCaret(r.caret);
    setHint("");
    focusInput();
  }
  function pickRow(i: number, run: boolean) {
    if (menuKind() === "slash") {
      const x = sugg()[i];
      if (x) pickEntry(x, run);
    } else pickMention(i);
  }

  /** The popup entry: Tab completes, Enter runs (or completes what still needs an argument). */
  function pickEntry(x: Suggestion, run: boolean) {
    if (!run || !x.run) {
      setInput(x.insert);
      focusInput();
      return;
    }
    clearDraft();
    const sl = parseSlash(x.insert);
    if (sl.kind === "run") void runCommand(sl.cmd, sl.arg);
    focusInput();
  }

  function lastAnswer(): string {
    const items = s().items;
    for (let i = items.length - 1; i >= 0; i--) if (items[i]!.kind === "text") return items[i]!.text ?? "";
    return "";
  }

  function download() {
    const now = new Date();
    const md = toMarkdown(s().items, { model: model()?.label, goal: s().goal, ns: s().ns, date: now });
    const url = URL.createObjectURL(new Blob([md], { type: "text/markdown;charset=utf-8" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = exportName(now);
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    say("info", `exported to ${a.download}`);
  }

  async function openHistory() {
    const seq = ++histSeq;
    setHistErr("");
    setHistAt(0);
    setHistLoading(true);
    setPicking(false);
    setHistOpen(true);
    try {
      const r = await listConversations();
      if (seq !== histSeq) return;
      const list = newestFirst(r.conversations ?? []);
      setHist(list);
      const cur = list.findIndex((c) => c.id === s().conv);
      setHistAt(Math.max(0, cur));
    } catch (e) {
      if (seq !== histSeq) return;
      setHist([]);
      setHistErr("cannot read the conversations: " + String(e instanceof Error ? e.message : e));
    } finally {
      if (seq === histSeq) setHistLoading(false);
    }
  }

  /** The latest few conversations for the welcome screen; quiet when they cannot be read. */
  async function loadRecent() {
    try {
      const r = await listConversations();
      const list = newestFirst((r.conversations ?? []).filter((c) => c.id !== s().conv));
      setRecent(list);
    } catch {
      setRecent([]);
    }
  }
  async function openRecent(c: ConversationSummary) {
    try {
      await st.open(c.id);
      setLocals([]);
      setStick(true);
    } catch (e) {
      openFailed(c, e);
    }
    focusInput();
  }
  /**
   * A conversation that cannot be opened. One that is gone (deleted in another tab, or past its
   * days) just leaves the lists, with a short note; any other error is said as it is.
   */
  function openFailed(c: ConversationSummary, e: unknown) {
    if (e instanceof ApiError && e.status === 404) {
      patchLists((l) => withoutConv(l, c.id));
      setHistAt((a) => clampAfterDelete(a, hist().length));
      setSideAt((a) => clampAfterDelete(a, sideRows().length, 1));
      flashNote("That conversation no longer exists: it was removed from the list.");
      return;
    }
    say("err", "cannot open that conversation: " + String(e instanceof Error ? e.message : e));
  }
  /** A note that goes away by itself after a few seconds (or with the next message). */
  function flashNote(text: string) {
    const l: Local = { kind: "info", text };
    setLocals((x) => [...x, l]);
    setStick(true);
    setTimeout(() => setLocals((x) => x.filter((y) => y !== l)), 4000);
  }
  /** Closes the slash command list shown by /help. */
  function closeHelp() {
    setLocals((x) => x.filter((y) => y.kind !== "help"));
  }
  /** A starter question goes into the input (never sent by itself), with the caret at its end. */
  function fillInput(text: string) {
    setDraft(text);
    if (input) {
      input.value = text;
      autosize();
      input.focus({ preventScroll: true });
      input.setSelectionRange(text.length, text.length);
    }
  }

  async function openFromHistory(i: number) {
    const c = hist()[i];
    if (!c) return;
    setHistOpen(false);
    try {
      if (c.id !== s().conv) await st.open(c.id);
      setLocals([]);
      setStick(true);
    } catch (e) {
      openFailed(c, e);
    }
    focusInput();
  }

  // ---- rename and delete of one conversation (the history and the side list share them) ----
  const [editId, setEditId] = createSignal<string | null>(null);
  const [editText, setEditText] = createSignal("");
  const [editErr, setEditErr] = createSignal("");
  const [askDel, setAskDel] = createSignal<ConversationSummary | null>(null);
  let editBusy = false;
  let editBack: (() => void) | undefined;

  function startRename(c: ConversationSummary | undefined, back: () => void) {
    if (!c) return;
    editBack = back;
    setEditErr("");
    setEditText(c.title);
    setEditId(c.id);
  }
  function endEdit() {
    setEditId(null);
    setEditErr("");
    editBack?.();
  }
  function patchLists(f: (l: ConversationSummary[]) => ConversationSummary[]) {
    setHist(f);
    setSide(f);
    setRecent(f);
  }
  async function commitRename() {
    const id = editId();
    if (!id || editBusy) return;
    const r = checkTitle(editText());
    if (!r.ok) return setEditErr(r.error);
    editBusy = true;
    try {
      const sum = await renameConversation(id, r.title);
      patchLists((l) => withTitle(l, id, sum.title ?? r.title));
      endEdit();
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) {
        patchLists((l) => withoutConv(l, id));
        if (id === s().conv) st.newConversation();
        say("err", "that conversation is gone");
        endEdit();
      } else {
        setEditErr("cannot rename it: " + String(e instanceof Error ? e.message : e));
      }
    } finally {
      editBusy = false;
    }
  }
  /** The title field of a row: Enter saves, Esc cancels, nothing reaches the panel's keys. */
  function renameField(): JSX.Element {
    return (
      <>
        <input
          class="ai-rename"
          aria-label="Conversation title"
          autocomplete="off"
          spellcheck={false}
          value={editText()}
          ref={(el) => queueMicrotask(() => (el.focus({ preventScroll: true }), el.select()))}
          onInput={(e) => (setEditText(e.currentTarget.value), setEditErr(""))}
          onClick={(e) => e.stopPropagation()}
          onKeyDown={(e) => {
            e.stopPropagation();
            if (e.isComposing) return;
            if (e.key === "Enter") (e.preventDefault(), void commitRename());
            else if (e.key === "Escape") (e.preventDefault(), endEdit());
          }}
        />
        <Show when={editErr()}>
          <span class="ai-rename-err">{editErr()}</span>
        </Show>
      </>
    );
  }
  /** The mouse buttons of a row. */
  function rowActions(c: ConversationSummary, back: () => void): JSX.Element {
    return (
      <span class="ai-row-act">
        <button type="button" class="link" tabindex="-1" title="Rename (r)" aria-label="Rename" onMouseDown={(e) => e.preventDefault()} onClick={(e) => (e.stopPropagation(), startRename(c, back))}>
          ✎
        </button>
        <button type="button" class="link" tabindex="-1" title="Delete (d)" aria-label="Delete" onMouseDown={(e) => e.preventDefault()} onClick={(e) => (e.stopPropagation(), setAskDel(c))}>
          ✕
        </button>
      </span>
    );
  }
  async function doDelete() {
    const c = askDel();
    setAskDel(null);
    if (!c) return;
    try {
      await deleteConversation(c.id);
    } catch (e) {
      if (!(e instanceof ApiError && e.status === 404)) {
        const msg = "cannot delete it: " + String(e instanceof Error ? e.message : e);
        setHistErr(msg);
        say("err", msg);
        return;
      }
    }
    if (c.id === s().conv) {
      st.newConversation();
      clearDraft();
      setLocals([]);
      setStick(true);
    }
    patchLists((l) => withoutConv(l, c.id));
    setHistAt((a) => clampAfterDelete(a, hist().length));
    setSideAt((a) => clampAfterDelete(a, sideRows().length, 1));
    if (!histOpen()) (full() ? focusSide() : focusInput());
  }
  const backHist = () => {};
  const backSide = () => queueMicrotask(() => sideEl?.focus({ preventScroll: true }));
  /** The right-click menu of a conversation: the same three things as the keys <enter>, <r> and <d>. */
  function convMenu(e: MouseEvent, c: ConversationSummary, open: () => void, back: () => void) {
    menuAt(e, visible(c.title || "(untitled)"), [
      { label: "Open", key: "enter", run: open },
      { label: "Rename", key: "r", run: () => startRename(c, back) },
      // The same confirmation as the key and the button.
      { label: "Delete", key: "d", danger: true, run: () => setAskDel(c) },
    ]);
  }

  // ---- full screen: the conversations on the left (a pane of the Tab cycle) ----
  const full = () => props.mode === "full";
  let sideEl: HTMLElement | undefined;
  let sideFilterEl: HTMLInputElement | undefined;
  const [side, setSide] = createSignal<ConversationSummary[]>([]);
  const [sideErr, setSideErr] = createSignal("");
  /** 0 is "new conversation", i + 1 the i-th row. */
  const [sideAt, setSideAt] = createSignal(0);
  /** The filter text; null while the filter field is closed. */
  const [sideQ, setSideQ] = createSignal<string | null>(null);
  const [sideFocus, setSideFocus] = createSignal(false);
  const sideRows = createMemo(() => {
    const q = sideQ() ?? "";
    if (!q) return side();
    return side()
      .map((c, at) => ({ c, at, f: fuzzy(q, c.title || "") }))
      .filter((x) => x.f >= 0)
      .sort((a, b) => a.f - b.f || a.at - b.at)
      .map((x) => x.c);
  });
  async function loadSide() {
    setSideErr("");
    try {
      const r = await listConversations();
      setSide(newestFirst(r.conversations ?? []));
    } catch (e) {
      setSideErr("cannot load conversations: " + String(e instanceof Error ? e.message : e));
    }
  }
  // The list follows the conversation: read again when one starts or a turn ends.
  createEffect(
    on([full, ready, () => s().conv, () => s().running], ([f, r, , running]) => {
      if (f && r && !running) void loadSide();
    }),
  );
  function focusSide() {
    const cur = sideRows().findIndex((c) => c.id === s().conv);
    setSideAt(cur >= 0 ? cur + 1 : 0);
    queueMicrotask(() => sideEl?.focus({ preventScroll: true }));
  }
  function newFromSide() {
    if (s().running) {
      setHint("stop the current response first (ctrl-c)");
      return;
    }
    st.newConversation();
    clearDraft();
    setLocals([]);
    setStick(true);
    focusInput();
  }
  async function openFromSide(at: number) {
    if (at === 0) return newFromSide();
    const c = sideRows()[at - 1];
    if (!c) return;
    if (c.id !== s().conv) await openRecent(c);
    else focusInput();
  }
  /** The keys of the list (or of its filter field): j/k, arrows, Enter, "/" to filter, Tab and Esc back to the input. */
  function sideKey(e: KeyboardEvent, t: HTMLElement, consume: () => void) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    const n = sideRows().length + 1;
    const move = (d: number) => setSideAt((i) => Math.max(0, Math.min(n - 1, i + d)));
    if (t === sideFilterEl) {
      if (e.key === "Enter") return (consume(), sideEl?.focus({ preventScroll: true }), setSideAt(sideRows().length > 0 ? 1 : 0));
      if (e.key === "Escape") return (consume(), setSideQ(null), setSideAt(0), sideEl?.focus({ preventScroll: true }));
      if (e.key === "ArrowDown") return (consume(), move(1));
      if (e.key === "ArrowUp") return (consume(), move(-1));
      return; // typing
    }
    if (e.key === "j" || e.key === "ArrowDown") return (consume(), move(1));
    if (e.key === "k" || e.key === "ArrowUp") return (consume(), move(-1));
    if (e.key === "g" || e.key === "Home") return (consume(), setSideAt(0));
    if (e.key === "G" || e.key === "End") return (consume(), setSideAt(n - 1));
    if (e.key === "Enter") return (consume(), void openFromSide(sideAt()));
    if (e.key === "r" || e.key === "d" || e.key === "Delete") {
      const c = sideRows()[sideAt() - 1];
      if (!c) return;
      consume();
      return e.key === "r" ? startRename(c, backSide) : setAskDel(c);
    }
    if (e.key === "/") {
      consume();
      setSideQ("");
      setSideAt(0);
      return queueMicrotask(() => sideFilterEl?.focus({ preventScroll: true }));
    }
    if (e.key === "Escape" && sideQ() !== null) return (consume(), setSideQ(null), setSideAt(0));
    if (e.key === "Escape" || e.key === "Tab") return (consume(), setSideQ(null), focusInput());
  }
  createEffect(() => {
    sideAt();
    if (sideFocus()) queueMicrotask(() => sideEl?.querySelector(".ai-side-row.sel")?.scrollIntoView({ block: "nearest" }));
  });

  async function runCommand(cmd: Cmd, arg: string) {
    setLocals([]);
    setHint("");
    switch (cmd.name) {
      case "help":
        return say("help", "");
      case "model": {
        if (!arg) {
          setPickAt(Math.max(0, (info()?.models ?? []).findIndex((m) => m.ref === s().model)));
          return setPicking(true);
        }
        const m = matchModel(info()?.models ?? [], arg);
        if (!m) return say("err", `no model matches "${arg}": /model lists them`);
        if (!usable(m)) return say("err", `${m.label}: ${UNAVAILABLE}`);
        st.setModel(m.ref);
        return say("info", `model: ${m.label}`);
      }
      case "new":
        st.newConversation();
        clearDraft();
        setStick(true);
        return;
      case "history":
        return void openHistory();
      case "stop":
        if (!s().running) return say("info", "nothing is running");
        return st.stop();
      case "full":
      case "panel":
        if ((cmd.name === "full") !== (props.mode === "full")) props.onToggleSize();
        return;
      case "keys":
        if (!offerKeys()) return say("err", "personal API keys are not offered on this server");
        return props.onKeys?.();
      case "context": {
        const a = arg.toLowerCase();
        if (a === "off") {
          if (chip()) setDismissed(JSON.stringify(chip()));
          return say("info", "context dropped");
        }
        if (a === "on") {
          setDismissed("");
          return say("info", props.context() ? `context: ${chipLabel(props.context()!)}` : "no context: nothing is selected");
        }
        if (a) return say("err", "usage: /context [on|off]");
        return say("info", chip() ? `context: ${chipLabel(chip()!)}` : props.context() ? "context is off: /context on restores it" : "no context: nothing is selected");
      }
      case "ns": {
        if (!arg) return say("info", s().ns ? `scoped to the namespace ${s().ns}` : "not scoped to a namespace: /ns <namespace>");
        const ns = parseNs(arg);
        if (ns === null) return say("err", `"${arg}" is not a namespace name`);
        st.scope({ ns });
        return say("info", ns ? `scoped to the namespace ${ns} (sent with your next question)` : "namespace scope removed");
      }
      case "goal": {
        if (!arg) return say("info", s().goal ? `goal: ${s().goal}` : "no goal: /goal <text> pins one");
        if (arg.toLowerCase() === "clear") {
          st.scope({ goal: "" });
          return say("info", "goal removed");
        }
        const g = cleanGoal(arg);
        st.scope({ goal: g });
        return say("info", "goal pinned (sent with every question)");
      }
      case "copy": {
        const t = lastAnswer();
        if (!t) return say("err", "there is no answer to copy yet");
        const ok = await copyText(t);
        return say(ok ? "info" : "err", ok ? "copied" : "could not copy: the browser refused");
      }
      case "compact":
        if (!s().conv) return say("err", "there is nothing to compact yet");
        if (s().running || s().waiting) return say("err", "wait for the answer, or answer the question first");
        setStick(true);
        return st.compact();
      case "file":
        return pickFiles();
      case "export":
        return download();
      case "quit":
        return props.onClose();
    }
  }

  /** A confirm or force that may not act yet (the card just appeared, or the key is repeating) does nothing. */
  function tooSoon(id: string, repeat: boolean): boolean {
    if (shownCards.allowed(id, repeat)) return false;
    if (!repeat) setHint("this proposal just appeared: read it, then press again");
    return true;
  }

  function confirm(repeat = false) {
    const c = card();
    if (!c || tooSoon(c.id, repeat)) return;
    const why = confirmBlock(c, typed(), Date.now());
    if (why) {
      setHint(why === "expired" ? "this proposal has expired" : why);
      if (c.typeName && c.executable) root.querySelector<HTMLInputElement>(".ai-name")?.focus({ preventScroll: true });
      return;
    }
    setHint("");
    setTyped("");
    void st.confirm();
  }

  /** The second, explicit confirmation of an apply that conflicted with another field manager. */
  function force(repeat = false) {
    const c = card();
    if (!c || tooSoon(c.id, repeat)) return;
    if (!st.conflicts()[c.id]) return setHint("nothing to force: f applies over a field conflict after y reported one");
    setHint("");
    void st.confirm(true);
  }

  function scroll(by: "down" | "up" | "top" | "bottom" | "pageDown" | "pageUp") {
    // No provider: the panel shows a banner and there is no transcript to scroll.
    if (!logEl) return;
    const page = Math.max(40, logEl.clientHeight - 36);
    const line = 36;
    const to = { down: logEl.scrollTop + line, up: logEl.scrollTop - line, pageDown: logEl.scrollTop + page, pageUp: logEl.scrollTop - page, top: 0, bottom: logEl.scrollHeight }[by];
    logEl.scrollTop = to;
  }

  /** The object of a card, the one clicked: a decided card keeps its link while another is pending. */
  function cardOpener(c: Card): (() => void) | undefined {
    const reg = props.reg();
    const r = reg ? cardRoute(c, reg) : null;
    return r ? () => props.open(r) : undefined;
  }

  // ---- keys: the assistant's own, in the capture phase so the page's shortcuts never see them ----
  function onKey(e: KeyboardEvent) {
    if (e.defaultPrevented || e.isComposing) return;
    if (!(props.mode === "full" || inside())) return;
    // A dialog, the help, the guide or the theme picker on top owns the keys.
    if (document.querySelector("[data-modal], [data-stepup], .overlay")) return;
    const consume = () => (e.preventDefault(), e.stopPropagation());
    // The title field of a conversation row has its own keys.
    if ((e.target as HTMLElement | null)?.classList?.contains("ai-rename")) return;

    // The conversation list (/history).
    if (histOpen()) {
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      const n = hist().length;
      let handled = true;
      if (e.key === "j" || e.key === "ArrowDown") setHistAt((i) => Math.min(n - 1, i + 1));
      else if (e.key === "k" || e.key === "ArrowUp") setHistAt((i) => Math.max(0, i - 1));
      else if (e.key === "Enter") void openFromHistory(histAt());
      else if (e.key === "d" || e.key === "Delete") setAskDel(hist()[histAt()] ?? null);
      else if (e.key === "r") startRename(hist()[histAt()], backHist);
      else if (/^[1-9]$/.test(e.key) && Number(e.key) <= n) void openFromHistory(Number(e.key) - 1);
      else if (e.key === "Escape") (setHistOpen(false), focusInput());
      else handled = false;
      if (handled) consume();
      return;
    }
    // The model list.
    if (picking()) {
      const ms = info()?.models ?? [];
      const n = ms.length;
      let handled = true;
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      if (e.key === "j" || e.key === "ArrowDown") setPickAt((i) => Math.min(n - 1, i + 1));
      else if (e.key === "k" || e.key === "ArrowUp") setPickAt((i) => Math.max(0, i - 1));
      else if (e.key === "Enter") choose(pickAt());
      else if (e.key === "Escape" || e.key === "m") setPicking(false);
      else if (e.key === "a" && offerKeys()) (setPicking(false), props.onKeys?.());
      else if (/^[1-9]$/.test(e.key) && Number(e.key) <= n) choose(Number(e.key) - 1);
      else handled = false;
      if (handled) consume();
      return;
    }
    const t = e.target as HTMLElement | null;
    // The conversation list of the full-screen view.
    if (props.mode === "full" && sideEl?.contains(t)) return sideKey(e, t as HTMLElement, consume);
    // The name field of a proposal: Enter confirms, Esc steps out, the rest types.
    if (t?.classList?.contains("ai-name")) {
      if (e.key === "Enter") (consume(), confirm(e.repeat));
      else if (e.key === "Escape") (consume(), root.focus({ preventScroll: true }));
      return;
    }
    // A tool line or the head of the steps has the focus: Enter and Space open it (its own handler).
    if ((t?.classList?.contains("ai-tool-row") || t?.classList?.contains("ai-steps-head")) && (e.key === "Enter" || e.key === " ")) return;
    const typing = t === input;
    // The command list under a "/": it takes the arrows, Tab, Enter and Esc while it is open.
    if (typing && popup() && !e.shiftKey && !e.altKey && !e.metaKey) {
      const n = rows().length;
      const key = e.ctrlKey ? (e.key === "p" ? "ArrowUp" : e.key === "n" ? "ArrowDown" : "") : e.key;
      if (key === "Escape") return (consume(), setPopDismissed(true));
      if (n > 0) {
        const at = Math.min(popAt(), n - 1);
        if (key === "ArrowDown") return (consume(), setPopAt((i) => (i + 1) % n));
        if (key === "ArrowUp") return (consume(), setPopAt((i) => (i - 1 + n) % n));
        if (key === "Tab") return (consume(), pickRow(at, false));
        if (key === "Enter") return (consume(), pickRow(at, true));
      }
    }
    if (!typing && isTypingTarget(t)) return; // the command bar, a dialog field...
    if (e.key === "Escape" && !e.ctrlKey && !e.altKey && !e.metaKey && locals().some((l) => l.kind === "help")) return (consume(), closeHelp());
    if (!ready()) {
      if (e.key === "Escape") (consume(), props.onClose());
      return;
    }
    const docSel = typeof window !== "undefined" ? window.getSelection?.() : null;
    const hasPageSelection = !!docSel && !docSel.isCollapsed && (typeof docSel.toString !== "function" || docSel.toString().length > 0);
    const ks: KeyState = {
      typing,
      empty: draft() === "",
      selection: (!!input && input.selectionStart !== input.selectionEnd) || hasPageSelection,
      running: s().running,
      waiting: s().waiting,
      options: question()?.options.length ?? 0,
    };
    // alt-1..6 on the welcome screen fills the input with that starter question.
    if (fresh() && e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey && /^Digit[1-6]$/.test(e.code)) {
      const q = starts()[Number(e.code.slice(5)) - 1];
      if (q) return (consume(), fillInput(q));
    }
    const cmd = aiKey(e, ks);
    if (!cmd) return;
    if (e.key === "Escape" && root.querySelector?.(".info-tip-open")) return; // the tip closes itself first
    consume();
    switch (cmd.cmd) {
      case "send":
        return submit();
      case "leave":
        input?.blur();
        return root.focus({ preventScroll: true });
      case "close":
        return props.onClose();
      case "stop":
        return st.stop();
      case "clear":
        setDraft("");
        if (input) input.value = "";
        return autosize();
      case "pick":
        return st.answer("", cmd.n - 1);
      case "yes":
        if (card() && st.conflicts()[card()!.id]) return setHint("a field conflict: press f to force apply, or n to reject");
        return confirm(e.repeat);
      case "force":
        return force(e.repeat);
      case "no":
        return st.reject();
      case "new":
        st.newConversation();
        clearDraft();
        setStick(true);
        return focusInput();
      case "model":
        setPickAt(Math.max(0, (info()?.models ?? []).findIndex((m) => m.ref === s().model)));
        return setPicking(true);
      case "size":
        return props.onToggleSize();
      case "tools":
        setStepsSet({});
        return setToolsOpen((v) => !v);
      case "chip":
        return void (chip() && setDismissed(JSON.stringify(chip())));
      case "cite":
        return void pickCite();
      case "input":
        return focusInput();
      case "view":
        // Tab: the next pane; Shift-Tab: the next usable model.
        if (props.mode === "full" && !e.shiftKey) return focusSide();
        return e.shiftKey ? cycleModel() : props.onFocusView(1);
      case "scroll":
        return scroll(cmd.by);
    }
  }

  /** A quote from the transcript goes above the input (at most three). */
  function cite(text: string) {
    const r = addQuote(quotes(), text);
    setQuotes(r.list);
    if (r.full) setHint("three quotes at most: click one to drop it");
    else setHint("");
    focusInput();
  }
  /** q: quote the text selected in the transcript. */
  function pickCite() {
    const t = pickSelection(logEl)?.text;
    if (t) {
      cite(t);
      getSelection()?.removeAllRanges();
    }
  }

  /** The person may add their own API key from the model list. */
  function offerKeys() {
    return !!props.onKeys && !!info()?.userKeys;
  }

  /** Shift-Tab: the next model that can be used, round the list. */
  function cycleModel() {
    const ms = info()?.models ?? [];
    if (ms.length < 2) return;
    const at = ms.findIndex((m) => m.ref === s().model);
    for (let k = 1; k <= ms.length; k++) {
      const m = ms[(at + k) % ms.length]!;
      if (usable(m)) {
        if (m.ref !== s().model) st.setModel(m.ref);
        return;
      }
    }
  }

  function choose(i: number) {
    const m = info()?.models[i];
    // A greyed-out model cannot be picked: the list stays open and says why.
    if (m && !usable(m)) return setHint(UNAVAILABLE);
    if (m) st.setModel(m.ref);
    setHint("");
    setPicking(false);
    focusInput();
  }

  function autosize() {
    if (!input) return;
    input.style.height = "auto";
    input.style.height = `${Math.min(INPUT_MAX_PX, input.scrollHeight)}px`;
  }

  // ---- pieces ----
  const model = () => st.model();

  /** The server is read-only: a small badge, the sentence is its tooltip. On the welcome screen it sits on the model line above the input. */
  /** Where the data goes and what is filtered; the tooltip of the model name and part of /help (there is no notice to accept). */
  function dataNote(m: { provider: string; redact: boolean }): string {
    return (
      `The assistant sends cluster data that you can read (YAML, events, logs, metrics) to ${m.provider} to answer your questions. ` +
      `Secret values are never read, and a filter masks common secret patterns${m.redact ? "" : " (it is off for this provider)"}; it is best effort: logs and objects can still hold sensitive data. ` +
      "It never changes anything by itself: every change is a proposal you confirm."
    );
  }

  function ReadOnlyBadge(): JSX.Element {
    return (
      <Show when={info()?.readOnly}>
        <span class="ai-ro" title={READ_ONLY_NOTE} aria-label={READ_ONLY_NOTE}>
          read-only
        </span>
      </Show>
    );
  }

  /** The status line of a running turn: "✻ Pondering… (12s · ↓ ~76 tokens · thinking)". The glyph cycles and the verb shimmers. */
  function LiveStatus(): JSX.Element {
    const [frame, setFrame] = createSignal(0);
    const still = reducedMotion();
    if (!still) {
      const t = setInterval(() => setFrame((f) => f + 1), 130);
      onCleanup(() => clearInterval(t));
    }
    const turn = () => s().turn;
    const detail = () => {
      const t = turn();
      return t ? statusDetail(t, s().items, s().waiting, tick()) : null;
    };
    return (
      <div class="ai-working ai-live" title={detail()?.text ?? "working"}>
        <span class="ai-spin" aria-hidden="true">
          {spinnerFrame(frame(), still)}
        </span>{" "}
        <span class="ai-working-text">{verbFor(turn()?.t0 ?? 0)}…</span>
        <Show when={detail()}>
          {(d) => (
            <span class="ai-live-detail" classList={{ "ai-stalled": d().stalled }}>
              {" (" + d().text + ")"}
            </span>
          )}
        </Show>
        <div class="ai-sub">
          <span aria-hidden="true">└</span> ctrl-c stops it{" "}
          <button type="button" class="btn btn-danger ai-stop-btn" tabindex="-1" title="Stop response (ctrl-c)" onMouseDown={(e) => e.preventDefault()} onClick={() => st.stop()}>
            &lt;Stop&gt;
          </button>
        </div>
      </div>
    );
  }

  function ToolLine(p: { t: ToolEvent; it: Item }): JSX.Element {
    const reg = props.reg();
    const link = createMemo(() => (reg ? toolLink(p.t.target, reg) : null));
    const verb = () => (p.t.name === "ask_user" || p.t.name === "propose_action" ? "" : p.t.state === "start" ? "reading " : p.t.state === "error" ? "could not read " : "read ");
    const [open, setOpen] = createSignal(toolsOpen());
    const [elapsed, setElapsed] = createSignal(0);
    createEffect(on(toolsOpen, (v) => setOpen(v), { defer: true }));
    // A read that runs shows a blinking dot (steady when the person prefers less motion)
    // and counts its time; when it ends, the time the server measured replaces the count.
    createEffect(() => {
      if (p.t.state !== "start") return;
      const t0 = performance.now();
      const t = setInterval(() => {
        setElapsed(performance.now() - t0);
      }, 100);
      onCleanup(() => clearInterval(t));
    });
    const took = () => (p.t.state === "start" ? (elapsed() >= 100 ? formatSecs(elapsed()) : "") : p.t.ms !== undefined ? formatMs(p.t.ms) : "");
    const hover = () => toolHover(p.it, tick());
    const toggle = () => setOpen((o) => !o);
    return (
      <div class={`ai-tool ai-tool-${p.t.state}`} classList={{ "ai-tool-open": open() }} title={hover()}>
        <div
          class="ai-tool-row"
          role="button"
          tabindex="0"
          aria-expanded={open()}
          title={`${hover()}
${open() ? "click to hide the details" : "click for the details (t: all)"}`}
          onMouseDown={(e) => e.preventDefault()}
          onClick={(e) => {
            if (!(e.target as HTMLElement).closest(".ai-link")) toggle();
          }}
          on:keydown={(e) => {
            if (e.target !== e.currentTarget || (e.key !== "Enter" && e.key !== " ")) return;
            e.preventDefault();
            e.stopPropagation();
            toggle();
          }}
        >
          <span class="ai-dot" aria-hidden="true">
            ●
          </span>{" "}
          <span class="ai-tool-text">
            {verb()}
            <Show when={link()} fallback={visible(p.t.target)}>
              {(l) => (
                <>
                  {visible(l().before)}
                  <button type="button" class="link ai-link" tabindex="-1" title="Open this object" onClick={() => props.open(l().route)}>
                    {visible(l().label)}
                  </button>
                  {visible(l().after)}
                </>
              )}
            </Show>
            <Show when={p.t.state === "start"}>…</Show>
          </span>
          <Show when={p.t.note}>
            <span class="ai-dim">{"  " + visible(p.t.note ?? "")}</span>
          </Show>
          <Show when={took()}>
            <span class="ai-took">{"  " + took()}</span>
          </Show>
        </div>
        <div class="ai-sub ai-tool-sub">
          <span aria-hidden="true">└</span> {visible(toolBrief(p.t))}
        </div>
        <Show when={open()}>
          <dl class="ai-tool-detail">
            <For each={toolFacts(p.t)}>
              {(f) => (
                <div class="ai-fact">
                  <dt class="ai-fk">{f.k}</dt>
                  <dd class="ai-fv" classList={{ "ai-fv-err": f.k === "error" || (f.k === "status" && f.v === "failed") }}>
                    {visible(f.v)}
                  </dd>
                </div>
              )}
            </For>
          </dl>
        </Show>
      </div>
    );
  }

  /** What the assistant said and read on the way to its answer: one block, open while it works, folded after. */
  function StepsView(p: { b: StepsBlock }): JSX.Element {
    const open = () => stepsOpen(p.b);
    return (
      <div class="ai-steps" classList={{ "ai-steps-open": open() }}>
        <button
          type="button"
          class="ai-steps-head"
          aria-expanded={open()}
          title={open() ? "Hide the steps (t: all)" : "Show the steps (t: all)"}
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => setStepsSet({ ...stepsSet(), [stepsKey(p.b)]: !open() })}
        >
          <span aria-hidden="true">{open() ? "▾" : "▸"}</span> {stepCount(p.b)}
        </button>
        <Show when={open()}>
          <div class="ai-steps-body">
            <Index each={p.b.items}>{(x) => <ItemView it={x().it} last={false} />}</Index>
          </div>
        </Show>
      </div>
    );
  }

  function ItemView(p: { it: Item; last: boolean }): JSX.Element {
    const it = () => p.it;
    /** The turn is over and this is its last text: a closing question is the assistant waiting for you. */
    const closing = () => p.last && !s().running && s().waiting === "";
    return (
      <>
        <Show when={it().kind === "user" || it().kind === "answer"}>
          <div class="ai-user" classList={{ "ai-answer": it().kind === "answer" }}>
            <span class="ai-prompt" aria-hidden="true">
              ❯
            </span>{" "}
            <CitedText text={it().text ?? ""} reg={props.reg()} />
            <SentFiles files={it().files} />
          </div>
        </Show>
        <Show when={it().kind === "text"}>
          <div class="ai-text" title={textHover(it(), p.last && s().running, tick())}>
            <span class="ai-bullet" aria-hidden="true">
              ●
            </span>
            <Markdown text={it().text ?? ""} callout={closing()} />
          </div>
        </Show>
        <Show when={it().kind === "tool" && it().tool}>{(t) => <ToolLine t={t()} it={it()} />}</Show>
        <Show when={it().kind === "summary"}>
          <div class="ai-sum" classList={{ "ai-sum-stop": it().tone === "stop", "ai-sum-fail": it().tone === "fail" }} title={summaryHover(it())}>
            <span aria-hidden="true">✻</span> {it().text}
          </div>
        </Show>
        <Show when={it().kind === "question" && it().question}>
          {(q) => {
            const active = () => question()?.id === q().id;
            return (
              <div class="ai-question" classList={{ "ai-question-active": active() }} role="group" aria-label="The assistant asks">
                <div class="ai-q">
                  <span class="ai-qmark" aria-hidden="true">
                    ?
                  </span>{" "}
                  {visible(q().text)}
                </div>
                <For each={q().options}>
                  {(o, i) => (
                    <button type="button" class="ai-opt" disabled={!active() || s().running} tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={() => st.answer("", i())}>
                      <span class="mk mk-num">&lt;{optionKey(i())}&gt;</span> {visible(o)}
                    </button>
                  )}
                </For>
                <Show when={active()}>
                  <div class="ai-dim ai-q-hint">
                    <Show when={q().options.length > 0} fallback="type your answer below and press enter">
                      press 1-{q().options.length}, or type your own answer and press enter
                    </Show>
                  </div>
                </Show>
              </div>
            );
          }}
        </Show>
        <Show when={it().kind === "proposal" && it().proposal}>
          {(c) => {
            const pending = () => !it().outcome && card()?.id === c().id;
            return (
              <ProposalCard
                card={c()}
                outcome={it().outcome}
                detail={st.details()[c().id]}
                pending={pending()}
                now={now()}
                busy={st.executing()}
                armed={armed()}
                typed={typed()}
                onTyped={setTyped}
                onConfirm={() => confirm()}
                conflict={st.conflicts()[c().id]}
                onForce={() => force()}
                onReject={() => st.reject()}
                onOpen={cardOpener(c())}
                hint={pending() ? hint() : undefined}
              />
            );
          }}
        </Show>
        <Show when={it().kind === "note"}>
          <div class="ai-note">
            ! {visible(it().text ?? "")}
            <Show when={p.last && !s().running && lastUserPrompt()}>
              <button type="button" class="btn ai-retry-turn" tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={() => retryLastPrompt()}>
                &lt;Retry&gt;
              </button>
            </Show>
          </div>
        </Show>
        <Show when={it().kind === "notice" || it().kind === "sys"}>
          <div class="ai-sysnote" role="status">
            <span class="ai-sysnote-mark" aria-hidden="true">
              ⊘
            </span>
            <span class="ai-sysnote-text">{visible(it().text ?? "")}</span>
          </div>
        </Show>
      </>
    );
  }

  const placeholder = () => {
    const c = s();
    if (c.running) return "working…  ctrl-c stops";
    if (c.waiting === "question") {
      const n = question()?.options.length ?? 0;
      return n > 0 ? `type your answer, or press 1-${Math.min(n, 4)}` : "type your answer";
    }
    if (c.waiting === "proposal") return card() && st.conflicts()[card()!.id] ? "f force apply · n reject · or type why you reject" : "y confirm · n reject · or type why you reject";
    return "ask about this cluster (enter sends, shift-enter new line)";
  };

  /** No message yet: the welcome screen (not while the model list is open). */
  // The model list and the history float over it: the welcome screen stays behind them.
  const fresh = () => s().items.length === 0 && !s().running && locals().length === 0;
  const tipFrom = Math.floor(Math.random() * TIPS.length);
  const tips = () => rotate(TIPS, tipFrom, props.mode === "full" ? 3 : 1);
  const starts = createMemo(() => starters(chip(), props.mode === "full" ? 6 : 3));
  createEffect(on(() => fresh() && ready(), (v) => v && void loadRecent()));

  // ctrl-e, not z: the input has the focus most of the time, and there z is just a letter.
  const frameHint = () => (props.mode === "panel" ? "<ctrl-e> Full screen" : "<ctrl-e> Panel");

  return (
    <Frame title={{ name: "Assistant", scope: model()?.label, hint: frameHint() }} class="ai-frame">
      <div ref={root} class="ai-root" classList={{ "ai-root-full": full() }}
        tabindex="-1"
        onClick={clickToInput}
        onDragOver={(e) => {
          if (!hasFiles(e.dataTransfer)) return;
          e.preventDefault(); // also while it is off: the browser would open the file instead
          setDragging(ready() && hasProvider(info()));
        }}
        onDragLeave={(e) => !root?.contains(e.relatedTarget as Node | null) && setDragging(false)}
        onDrop={(e) => {
          setDragging(false);
          if (!hasFiles(e.dataTransfer)) return;
          e.preventDefault();
          if (ready() && hasProvider(info())) void attach(droppedFiles(e.dataTransfer));
        }}
      >
        <Show when={full() && ready() && hasProvider(info())}>
          <nav
            ref={sideEl}
            class="ai-side"
            classList={{ "ai-side-focus": sideFocus() }}
            tabindex="-1"
            aria-label="Conversations"
            on:focusin={() => setSideFocus(true)}
            on:focusout={(e) => !sideEl?.contains(e.relatedTarget as Node | null) && setSideFocus(false)}
          >
            <div class="ai-side-h">
              Conversations ({side().length})
            </div>
            <Show when={sideQ() !== null}>
              <input
                ref={sideFilterEl}
                class="ai-side-filter"
                placeholder="filter"
                aria-label="Filter the conversations"
                autocomplete="off"
                spellcheck={false}
                value={sideQ() ?? ""}
                onInput={(e) => (setSideQ(e.currentTarget.value), setSideAt(sideRows().length > 0 ? 1 : 0))}
              />
            </Show>
            <div class="ai-side-list" role="listbox" aria-label="Conversations">
              <div
                role="option"
                class="ai-side-row ai-side-new"
                classList={{ sel: sideFocus() && sideAt() === 0, cur: s().conv === "", "ai-side-disabled": s().running }}
                aria-selected={s().conv === ""}
                aria-disabled={s().running || undefined}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => newFromSide()}
                onContextMenu={(e) => menuAt(e, "Conversations", [{ label: "New conversation", key: "enter", run: newFromSide }])}
              >
                <span class="ai-side-t">+ New conversation</span>
              </div>
              <For each={sideRows()}>
                {(c, i) => (
                  <div
                    role="option"
                    class="ai-side-row"
                    classList={{ sel: sideFocus() && sideAt() === i() + 1, cur: c.id === s().conv }}
                    aria-selected={c.id === s().conv}
                    title={c.title}
                    onMouseDown={(e) => e.preventDefault()}
                    onClick={() => void openFromSide(i() + 1)}
                    onContextMenu={(e) => convMenu(e, c, () => void openFromSide(i() + 1), backSide)}
                  >
                    <Show
                      when={editId() === c.id}
                      fallback={
                        <>
                          <span class="ai-side-t">{visible(c.title || "(untitled)")}</span>
                          <span class="ai-side-ago">{ago(c.updated)} ago</span>
                          {rowActions(c, backSide)}
                        </>
                      }
                    >
                      {renameField()}
                    </Show>
                  </div>
                )}
              </For>
              <Show when={sideErr()}>
                <div class="ai-note ai-side-empty" role="alert">
                  {sideErr()}{" "}
                  <button type="button" class="link ai-retry" onMouseDown={(e) => e.preventDefault()} onClick={() => void loadSide()}>
                    retry
                  </button>
                </div>
              </Show>
              <Show when={sideRows().length === 0 && sideQ()}>
                <div class="ai-dim ai-side-empty">no match</div>
              </Show>
            </div>
            <div class="ai-dim ai-keep">{KEEP_NOTE}</div>
            <div class="ai-side-foot ai-dim" title="j/k move · enter open · r rename · d delete · / filter · tab back to the input">
              <span class="ai-wk"><b>&lt;j/k&gt;</b> move</span>
              <span class="ai-wk"><b>&lt;enter&gt;</b> open</span>
              <span class="ai-wk"><b>&lt;r&gt;</b> rename</span>
              <span class="ai-wk"><b>&lt;d&gt;</b> del</span>
              <span class="ai-wk"><b>&lt;/&gt;</b> filter</span>
            </div>
          </nav>
          {/* Drag to widen or narrow the history; a double click restores the default. */}
          <Splitter storeKey="k9w.aiSideWidth" edge="start" cssVar="--ai-side-w" minSized={18} minOther={40} label="Conversations width" />
        </Show>
        <div class="ai-stage">
        <div class="ai-main">
        <Show when={info() !== null} fallback={<Banner level="warn">The assistant is not available for this account.</Banner>}>
          <Show
            when={!st.loadError()}
            fallback={
              <Banner level="err">
                Cannot reach the assistant: {st.loadError()}{" "}
                <button type="button" class="link ai-retry" onClick={() => void st.load()}>
                  retry
                </button>
              </Banner>
            }
          >
            <Show when={info()} fallback={<Banner level="info">Loading…</Banner>}>
              <Show
                when={hasProvider(info())}
                fallback={
                  <Banner level="warn">
                    {NO_PROVIDER}
                    <Show when={props.onAdminAI}>
                      {(go) => (
                        <>
                          {" "}
                          <button type="button" class="btn banner-jump" onClick={() => go()()}>
                            Open Admin → AI
                          </button>
                        </>
                      )}
                    </Show>
                  </Banner>
                }
              >
              <div class="ai-status" role="status">
                <span class="ai-status-meta">
                  <Show when={model()} fallback={<span>no model is configured on this server</span>}>
                    {(m) => (
                      <>
                        <button type="button" class="link ai-model" tabindex="-1" title={`Choose the model (m)

${dataNote(m())}`} onMouseDown={(e) => e.preventDefault()} onClick={() => setPicking(true)}>
                          {m().label}
                        </button>
                        {" · "}
                        <span>
                          secret filter: <b classList={{ "ai-on": m().redact, "ai-off": !m().redact }}>{m().redact ? "on" : "off"}</b>
                        </span>
                        <Show when={!fresh()}>
                          <ReadOnlyBadge />
                        </Show>
                        <Show when={s().ns}>
                          <button type="button" class="ai-ns" tabindex="-1" title="Remove namespace scope (/ns all)" onMouseDown={(e) => e.preventDefault()} onClick={() => st.scope({ ns: "" })}>
                            ns: {s().ns} <span aria-hidden="true">×</span>
                          </button>
                        </Show>
                      </>
                    )}
                  </Show>
                </span>
                <span class="ai-hdr-acts">
                  <button type="button" class="btn btn-dim ai-hdr-btn" tabindex="-1" disabled={(fresh() && !s().conv) || s().running} title={s().running ? "Stop the current response first (ctrl-c)" : "New conversation (/new)"} onMouseDown={(e) => e.preventDefault()} onClick={startNewConversation}>
                    + New
                  </button>
                  <Show when={!full()}>
                    <button type="button" class="btn btn-dim ai-hdr-btn" tabindex="-1" title="Conversation history (/history)" onMouseDown={(e) => e.preventDefault()} onClick={() => void openHistory()}>
                      History
                    </button>
                  </Show>
                  <button type="button" class="btn btn-dim ai-hdr-btn" tabindex="-1" aria-label={full() ? "Dock panel" : "Full screen"} title={full() ? "Dock panel (ctrl-e)" : "Full screen (ctrl-e)"} onMouseDown={(e) => e.preventDefault()} onClick={() => props.onToggleSize()}>
                    <SizeIcon shrink={full()} />
                  </button>
                  <button type="button" class="btn btn-dim ai-hdr-btn" tabindex="-1" aria-label="Close assistant" title="Close assistant (a, or ctrl-c when idle)" onMouseDown={(e) => e.preventDefault()} onClick={() => props.onClose()}>
                    ×
                  </button>
                </span>
              </div>
              <Show when={s().goal}>
                <button type="button" class="ai-goal" tabindex="-1" title="Remove the goal (/goal clear)" onMouseDown={(e) => e.preventDefault()} onClick={() => st.scope({ goal: "" })}>
                  <span class="ai-goal-icon" aria-hidden="true">◎</span>
                  <span class="ai-goal-text">goal: {visible(s().goal)}</span>
                  <span class="ai-goal-x" aria-hidden="true">×</span>
                </button>
              </Show>

              <Show when={questionLogNote(info()?.questionLog)}>
                {(note) => <div class="ai-qlog ai-dim">{note()}</div>}
              </Show>

              <Show when={histOpen()}>
                <MenuBox
                  title="Conversations"
                  count={hist().length}
                  class="ai-models ai-hist"
                  onClose={() => (setHistOpen(false), focusInput())}
                  foot={<Hints items={[["j/k", "move"], ["enter", "open"], ["r", "rename"], ["d", "delete"], ["esc", "back"]]} />}
                >
                <div class="ai-menu-list" role="listbox" aria-label="Conversations">
                  <Show when={histErr()}>
                    <div class="ai-note">{histErr()}</div>
                  </Show>
                  <Show when={histLoading() && hist().length === 0}>
                    <div class="ai-dim ai-hist-empty">Loading conversations…</div>
                  </Show>
                  <Show when={!histLoading() && hist().length === 0 && !histErr()}>
                    <div class="ai-dim ai-hist-empty">no conversations</div>
                  </Show>
                  <For each={hist()}>
                    {(c, i) => (
                      <div role="option" class="picker-item ai-model-item ai-hist-item mi-row" classList={{ sel: histAt() === i() }} aria-selected={histAt() === i()} onMouseDown={(e) => e.preventDefault()} onClick={() => void openFromHistory(i())} onContextMenu={(e) => convMenu(e, c, () => void openFromHistory(i()), backHist)}>
                        <span class="mk mk-num" aria-hidden={i() >= 9 ? "true" : undefined}>{i() < 9 ? `<${i() + 1}>` : ""}</span>
                        <Show
                          when={editId() === c.id}
                          fallback={
                            <>
                              <span class="mi-main">
                                {c.id === s().conv ? "* " : ""}
                                {visible(c.title || "(untitled)")}
                              </span>
                              <span class="picker-note mi-side">{ago(c.updated)} ago</span>
                              {rowActions(c, backHist)}
                            </>
                          }
                        >
                          {renameField()}
                        </Show>
                      </div>
                    )}
                  </For>
                </div>
                <div class="ai-dim ai-keep">{KEEP_NOTE}</div>
                </MenuBox>
              </Show>

              <Show when={askDel()} keyed>
                {(c) => (
                  <ConfirmDialog
                    title="Delete conversation"
                    confirmLabel="Delete"
                    danger
                    message={
                      <p>
                        Delete <b>{visible(c.title || "(untitled)")}</b>? It cannot be read or continued afterwards. This cannot be undone.
                      </p>
                    }
                    onConfirm={() => void doDelete()}
                    onCancel={() => (setAskDel(null), histOpen() ? undefined : full() ? focusSide() : focusInput())}
                  />
                )}
              </Show>

              <Show when={picking()}>
                <MenuBox
                  title="Models"
                  count={info()?.models.length ?? 0}
                  class="ai-models"
                  onClose={() => (setPicking(false), focusInput())}
                  foot={
                    <>
                      <Hint k="j/k">move</Hint>
                      <Hint k="enter">select</Hint>
                      <Show when={offerKeys()}>
                        <Hint k="a">my API keys (:aikeys)</Hint>
                      </Show>
                      <Hint k="esc">back</Hint>
                    </>
                  }
                >
                <div class="ai-menu-list" role="listbox" aria-label="Models">
                  <For each={info()?.models ?? []}>
                    {(m, i) => (
                      <div
                        role="option"
                        class="picker-item ai-model-item mi-row"
                        classList={{ sel: pickAt() === i(), "ai-model-off": !usable(m) }}
                        aria-selected={pickAt() === i()}
                        aria-disabled={!usable(m)}
                        title={usable(m) ? undefined : UNAVAILABLE}
                        onClick={() => choose(i())}
                      >
                        <span class="mk mk-num" aria-hidden={i() >= 9 ? "true" : undefined}>{i() < 9 ? `<${i() + 1}>` : ""}</span>
                        <span class="mi-main">
                          {s().model === m.ref ? "* " : ""}
                          {m.label}
                          <Show when={keyNote(m)}>
                            <span class="picker-note ai-model-key">{" · " + keyNote(m)}</span>
                          </Show>
                          <Show when={!usable(m)}>
                            <span class="ai-model-why">{" · " + UNAVAILABLE}</span>
                          </Show>
                        </span>
                        <span class="picker-note mi-side">{m.provider}</span>
                      </div>
                    )}
                  </For>
                </div>
                </MenuBox>
              </Show>

                {/* A new conversation starts on a welcome screen: the logo, then the input in
                    the middle with the model under it. The first message moves the input down. */}
                <div class="ai-body" classList={{ "ai-fresh": fresh(), "ai-popup": popup() }}>
                <Show when={fresh()}>
                  <div class="ai-welcome">
                    <Logo class="ai-logo" />
                    <div class="ai-dim ai-empty">
                      Ask what is wrong, why a pod restarts, what changed. The assistant reads the cluster with your own permissions and asks you only what the cluster cannot tell.
                    </div>
                  </div>
                </Show>
                <div ref={logEl} class="ai-log" role="log" aria-live="polite" aria-relevant="additions" onScroll={onScroll}>
                  <Show when={shown().hidden > 0}>
                    <div class="ai-dim">… {shown().hidden} earlier items are not shown</div>
                  </Show>
                  <Index each={shown().blocks}>
                    {(b) => (
                      <Show when={b().kind === "steps" ? (b() as StepsBlock) : null} fallback={<ItemView it={b().items[0]!.it} last={b().items[0]!.index === lastIndex()} />}>
                        {(st) => <StepsView b={st()} />}
                      </Show>
                    )}
                  </Index>
                  <For each={locals()}>
                    {(l) => (
                      <Show
                        when={l.kind !== "help"}
                        fallback={
                          <div class="ai-help" role="note" aria-label="Slash commands">
                            <div class="ai-help-head">
                              <span class="ai-dim">Slash commands</span>
                              <button type="button" class="link ai-help-close" tabindex="-1" title="Close (esc)" aria-label="Close the help" onMouseDown={(e) => e.preventDefault()} onClick={(e) => (e.stopPropagation(), closeHelp(), focusInput())}>
                                &lt;esc&gt; close ✕
                              </button>
                            </div>
                            <For each={COMMANDS}>
                              {(c) => (
                                <div class="ai-help-row">
                                  <span class="ai-slash-name">/{c.name}</span>
                                  <span class="ai-slash-hint">{c.args ?? ""}</span>
                                  <span class="ai-dim">
                                    {c.desc}
                                    {c.aliases ? ` (also /${c.aliases.join(", /")})` : ""}
                                  </span>
                                </div>
                              )}
                            </For>
                            <div class="ai-dim">//text sends a message that starts with a slash</div>
                            <div class="ai-dim">@ mentions a resource: @deployment/namespace/name goes with the question (at most {MAX_MENTIONS}); the assistant reads it with your own permissions</div>
                            <div class="ai-dim">drop a text file (log, config, YAML) to ask about it, or use /file: at most {MAX_FILES}, 32 KiB together; of a longer one the start and the end are sent. Files with keys, kubeconfigs or Secrets are refused, and values that look secret are hidden</div>
                            <Show when={model()}>
                              <div class="ai-dim ai-help-data">Data: {dataNote(model()!)}</div>
                            </Show>
                          </div>
                        }
                      >
                        <div class={l.kind === "err" ? "ai-note" : "ai-sysnote"} role="status">
                          {l.kind === "err" ? "! " : ""}
                          {visible(l.text)}
                        </div>
                      </Show>
                    )}
                  </For>
                  <Show when={s().running}>
                    <LiveStatus />
                  </Show>
                </div>

                <FileChips files={files} provider={model()?.provider ?? "the model provider"} onDrop={(i) => setFiles((f) => f.filter((_, j) => j !== i))} />
                <CiteChips quotes={quotes} onDrop={(i) => setQuotes((q) => q.filter((_, j) => j !== i))} />
                <Show when={chip()}>
                  {(c) => (
                    <button type="button" class="ai-chip" tabindex="-1" title="Sent with your next question. Click, or press x outside the input, to drop it" onMouseDown={(e) => e.preventDefault()} onClick={() => setDismissed(JSON.stringify(c()))}>
                      context: {chipLabel(c())} <span aria-hidden="true">×</span>
                    </button>
                  )}
                </Show>
                {/* On the welcome screen the mode and model sit above the input, the keys under it. */}
                <Show when={fresh() && model()}>
                  {(m) => (
                    <div class="ai-welcome-meta">
                      <span class="ai-welcome-name">Assistant</span> · <b>{m().label}</b> <span class="ai-dim">{m().provider}</span>
                      <ReadOnlyBadge />
                    </div>
                  )}
                </Show>
                <div class="ai-inputrow">
                {/* Over the input only: the conversation stays readable. A drop anywhere on the assistant counts. */}
                <Show when={dragging()}>
                  <div class="ai-dropnote" aria-hidden="true">
                    <FileIcon /> Drop text files to ask about them
                  </div>
                </Show>
                {/* The command list floats over what is above the input: nothing moves or hides. */}
                <Show when={popup()}>
                  <div class="ai-slash">
                  <div class="menu-title dialog-title" aria-hidden="true">
                    <span class="mt-name">{menuTitle()}</span>(<span class="mt-count">{rows().length}</span>)
                  </div>
                  <div ref={slashEl} class="ai-slash-list" classList={{ "ai-mention-list": menuKind() === "mention" }} role="listbox" aria-label={menuTitle()}>
                    <For each={rows()}>
                      {(x, i) => (
                        <div
                          role="option"
                          class="ai-slash-row"
                          classList={{ sel: Math.min(popAt(), rows().length - 1) === i() }}
                          aria-selected={Math.min(popAt(), rows().length - 1) === i()}
                          onMouseDown={(e) => e.preventDefault()}
                          onMouseMove={() => setPopAt(i())}
                          onClick={() => pickRow(i(), true)}
                        >
                          <span class="ai-slash-name" title={x.label}>{x.label}</span>
                          <span class="ai-slash-hint" title={x.hint}>{x.hint}</span>
                          <span class="ai-slash-desc">{x.desc}</span>
                        </div>
                      )}
                    </For>
                    <Show when={rows().length === 0}>
                      <div class="ai-slash-row ai-slash-empty">
                        <span class="ai-slash-desc">{emptyNote()}</span>
                      </div>
                    </Show>
                  </div>
                  <div class="menu-foot dialog-foot" aria-hidden="true">
                    <Show when={menuKind() === "slash"} fallback={<Hints items={[["up/down", "move"], ["tab/enter", "accept"], ["esc", "close"]]} />}>
                      <Hints items={[["up/down", "move"], ["tab", "complete"], ["enter", "run"], ["esc", "close"]]} />
                    </Show>
                  </div>
                  </div>
                </Show>
                  <span class="ai-prompt" aria-hidden="true">
                    ❯
                  </span>
                  <div class="ai-inwrap">
                  <div ref={mirrorEl} class="ai-mirror" aria-hidden="true">
                    <For each={pieces(draft(), props.reg())}>{(p) => (p.chip ? <span class="ai-mention">{p.text}</span> : p.text)}</For>
                    {"\u200b"}
                  </div>
                  <textarea
                    ref={input}
                    class="ai-input"
                    rows="1"
                    maxLength={MAX_INPUT}
                    spellcheck={false}
                    autocomplete="off"
                    autocapitalize="off"
                    aria-label="Message to the assistant"
                    placeholder={placeholder()}
                    value={draft()}
                    onPaste={(e) => {
                      if (!hasFiles(e.clipboardData) || e.clipboardData!.getData("text/plain")) return;
                      e.preventDefault();
                      void attach(droppedFiles(e.clipboardData));
                    }}
                    onInput={(e) => {
                      setDraft(e.currentTarget.value);
                      setCaret(e.currentTarget.selectionStart);
                      autosize();
                    }}
                    onScroll={(e) => mirrorEl && (mirrorEl.scrollTop = e.currentTarget.scrollTop)}
                    onKeyUp={(e) => setCaret(e.currentTarget.selectionStart)}
                    onClick={(e) => setCaret(e.currentTarget.selectionStart)}
                  />
                  </div>
                  <Show
                    when={s().running}
                    fallback={
                      <button
                        type="button"
                        class="btn btn-save ai-send-btn"
                        tabindex="-1"
                        disabled={!draft().trim()}
                        aria-label="Send message"
                        title="Send (Enter)"
                        onMouseDown={(e) => e.preventDefault()}
                        onClick={() => submit()}
                      >
                        &lt;Send&gt;
                      </button>
                    }
                  >
                    <button
                      type="button"
                      class="btn btn-danger ai-send-btn"
                      tabindex="-1"
                      aria-label="Stop response"
                      title="Stop (ctrl-c)"
                      onMouseDown={(e) => e.preventDefault()}
                      onClick={() => st.stop()}
                    >
                      &lt;Stop&gt;
                    </button>
                  </Show>
                </div>
                {/* The welcome screen goes on under the input: a message at its end would not be seen. */}
                <Show when={fresh() && hint()}>
                  <div class="ai-hint ai-hint-near" role="status">{hint()}</div>
                </Show>
                <Show when={fresh() && model()}>
                  <div class="ai-welcome-keys ai-dim">
                    <span class="ai-wk"><b>&lt;/&gt;</b> commands</span>{" "}
                    <span class="ai-wk"><b>&lt;shift-tab&gt;</b> model</span>
                    <Show when={props.mode !== "full"}>
                      {" "}<span class="ai-wk"><b>&lt;ctrl-o&gt;</b> models</span>{" "}
                      <span class="ai-wk"><b>&lt;ctrl-e&gt;</b> full screen</span>
                    </Show>{" "}
                    <span class="ai-wk"><b>&lt;tab&gt;</b> next pane</span>
                  </div>
                </Show>
                <Show when={fresh() && model()}>
                  <div class="ai-more" classList={{ "ai-more-full": props.mode === "full" }}>
                    <section class="ai-sec ai-sug" aria-label="Suggested questions">
                      <h3 class="ai-sec-h">Try asking</h3>
                      <div class="ai-cards">
                        <For each={starts()}>
                          {(q, i) => (
                            <button type="button" class="ai-sug-card" tabindex="-1" title={`Fill the input (alt-${i() + 1})`} onMouseDown={(e) => e.preventDefault()} onClick={() => fillInput(q)}>
                              <span class="ai-sug-n" aria-hidden="true">{i() + 1}</span>
                              <span class="ai-sug-t">{q}</span>
                            </button>
                          )}
                        </For>
                      </div>
                    </section>
                    <Show when={recent().length > 0}>
                      <section class="ai-sec ai-recent" aria-label="Recent conversations">
                        <h3 class="ai-sec-h">Recent conversations</h3>
                        <For each={recent().slice(0, props.mode === "full" ? 4 : 2)}>
                          {(c) => (
                            <button type="button" class="ai-rec" title="Open this conversation" onClick={() => void openRecent(c)}>
                              <span class="ai-rec-t">{visible(c.title || "(untitled)")}</span>
                              <span class="ai-dim ai-rec-ago">{ago(c.updated)} ago</span>
                            </button>
                          )}
                        </For>
                        {/* Full screen says it under the list at the side. */}
                        <Show when={props.mode !== "full"}>
                          <div class="ai-dim ai-keep">{KEEP_NOTE}</div>
                        </Show>
                      </section>
                    </Show>
                    <section class="ai-sec ai-tips" aria-label="Tips">
                      <Show when={props.mode === "full"}>
                        <h3 class="ai-sec-h">Good to know</h3>
                      </Show>
                      <For each={tips()}>
                        {(t) => (
                          <div class="ai-tip">
                            <span class="ai-tip-dot" aria-hidden="true">
                              ●
                            </span>{" "}
                            <span class="ai-dim">{t}</span>
                          </div>
                        )}
                      </For>
                    </section>
                  </div>
                </Show>
                <CiteButton root={() => logEl} onCite={cite} />
                <div class="ai-foot" aria-live="off">
                  <Show when={!fresh() && hint()}>
                    <span class="ai-hint">{hint()} </span>
                  </Show>
                  <Show when={ctxLabel(s().ctx)}>
                    <span class="ai-ctx" classList={{ "ai-ctx-warn": ctxWarn(s().ctx) }} title={ctxTitle(s().ctx)}>
                      {ctxLabel(s().ctx)}{" "}
                    </span>
                  </Show>
                  <Show when={s().usage.in + s().usage.out > 0}>
                    <span class="ai-dim ai-usage" title={usageTitle}>{usageLabel(s().usage)} </span>
                  </Show>
                </div>
                </div>
              </Show>
            </Show>
          </Show>
        </Show>
        </div>
        </div>
      </div>
    </Frame>
  );
}
