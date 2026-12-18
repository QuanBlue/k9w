// The terminal tabs of the page: every shell, pod debug and node debug is a session that lives here,
// not in a view. A session holds its xterm (in a host element that moves between the panes of the
// terminal area and a hidden parking spot), its stream and its scrollback, so leaving the terminal
// area (Esc, :pods, a cluster switch) leaves the terminals running. A socket is bound to one cluster,
// so the manager keeps one socket per cluster that has a terminal, apart from the app's own (which is
// replaced on a cluster switch), and closes it when its last terminal ends.

import { batch, createSignal, type Accessor } from "solid-js";
import { errorText } from "../api";
import { requestStepUp } from "../auth/stepup";
import { BASE } from "../base";
import { altKeyName, BINDINGS, keyName, SHELL_EXIT } from "../keys";
import { wsURL, WsClient, type StreamHandle, type StreamHandlers, type StreamOpen } from "../ws/client";
import { debugCleanupText, debugErrorText, shellErrorText } from "../ws/errors";
import type { DebugCleanup, StreamFrame } from "../ws/protocol";
import type { DebugLaunch } from "../writes";
import { loadTabs, saveTabs, storeKey, type TermTarget } from "./persist";
import { buildShellCommand } from "./shellCommand";
import type { TermFrame } from "../ws/protocol";
import type { Term } from "./xterm";

export type { TermTarget };

/**
 * closed: restored after a reload, nothing runs (Enter or a click opens it again);
 * loading: the terminal code is being fetched; starting: the stream is asked for (a debug pod
 * starts); live: the shell runs; stepup: waiting for a two-factor verification; ended: over, the
 * scrollback stays readable until the tab is closed.
 */
export type TermState = "closed" | "loading" | "starting" | "live" | "stepup" | "ended";

export const DEFAULT_MAX_SESSIONS = 8;
export const DEFAULT_FILE_MAX_BYTES = 20 * 1024 * 1024;

/** Error reasons of a refused terminal that must not leave a tab behind. */
const LIMIT_REASONS: ReadonlySet<string> = new Set(["too_many_terminals", "too_many_shells"]);

type FlashLevel = "info" | "ok" | "warn" | "err";

export interface TermClient {
  openStream(open: StreamOpen, h: StreamHandlers): StreamHandle;
  start(): void;
  stop(): void;
  sessionReplaced(): void;
}

export interface TermDeps {
  client(cluster: string): TermClient;
  loadXterm(): Promise<Pick<typeof import("./xterm"), "createTerm">>;
  /** A host element for a new terminal (null without a DOM). */
  makeHost(): HTMLElement | null;
  /** Puts a host that no pane shows into the hidden parking spot, so it keeps its size and layout. */
  park(host: HTMLElement): void;
  stepUp(): Promise<boolean>;
  storage(): Pick<Storage, "getItem" | "setItem" | "removeItem"> | null;
  base: string;
}

export interface TermConfig {
  username: string;
  maxSessions: number;
  fileMaxBytes: number;
  flash(text: string, level?: FlashLevel): void;
  /** The node debug namespace of a cluster, for the texts of its errors. */
  nodeNamespace(cluster: string): string | undefined;
}

/** What a debug session attached to (the debugReady frame). */
export interface ReadyTarget {
  ns: string;
  pod: string;
  container: string;
}

export const isDebugMode = (t: TermTarget): boolean => t.mode !== "shell";

/** The name of a tab: the node, or the pod and container. */
export function tabLabel(t: TermTarget): string {
  if (t.mode === "node") return `node/${t.node}`;
  if (t.mode === "shell") return t.container ? `${t.pod}/${t.container}` : (t.pod ?? "");
  return `debug ${t.pod}${t.target ? `/${t.target}` : ""}`;
}

/** The debug launch of a debug tab (the stream message without its id and size). */
export function debugLaunchOf(t: TermTarget): DebugLaunch {
  const m: DebugLaunch = { op: "debug", mode: t.mode === "shell" ? "ephemeral" : t.mode, image: t.image ?? "", profile: t.profile ?? "general" };
  if (t.mode === "node") m.node = t.node;
  else {
    m.ns = t.ns;
    m.pod = t.pod;
  }
  if (t.target) m.target = t.target;
  if (t.command) m.command = t.command;
  if (t.copy) m.copy = t.copy;
  return m;
}

/** The tab target of a debug launch on `cluster`. */
export function targetOfDebug(cluster: string, d: DebugLaunch): TermTarget {
  const t: TermTarget = { cluster, mode: d.mode, image: d.image, profile: d.profile };
  if (d.mode === "node") t.node = d.node;
  else {
    t.ns = d.ns;
    t.pod = d.pod;
  }
  if (d.target) t.target = d.target;
  if (d.command) t.command = d.command;
  if (d.copy) t.copy = d.copy;
  return t;
}

export class TermSession {
  readonly state: Accessor<TermState>;
  readonly setState: (s: TermState) => void;
  readonly statusLines: Accessor<string[]>;
  readonly setStatusLines: (f: string[] | ((l: string[]) => string[])) => void;
  readonly ready: Accessor<ReadyTarget | null>;
  readonly setReady: (r: ReadyTarget | null) => void;
  readonly endText: Accessor<string>;
  readonly setEndText: (s: string) => void;
  readonly cleanupText: Accessor<string>;
  readonly setCleanupText: (s: string) => void;
  /** The session token of the server's term frame: the file transfers name the terminal with it. */
  readonly fileToken: Accessor<string | null>;
  readonly setFileToken: (s: string | null) => void;
  host: HTMLElement | null = null;
  term: Term | undefined;
  handle: StreamHandle | undefined;
  /** Bumped by every new stream: frames of an older one are ignored. */
  gen = 0;
  disposed = false;
  /** The current stream went live once (a shell refused before that leaves no tab). */
  wentLive = false;

  constructor(
    readonly id: number,
    readonly target: TermTarget,
    initial: TermState,
  ) {
    const st = createSignal<TermState>(initial);
    this.state = st[0];
    this.setState = (s) => {
      if (s === "live") this.wentLive = true;
      st[1](s);
    };
    const sl = createSignal<string[]>([]);
    this.statusLines = sl[0];
    this.setStatusLines = (f) => sl[1](f as string[]);
    const rd = createSignal<ReadyTarget | null>(null);
    this.ready = rd[0];
    this.setReady = (r) => rd[1](r);
    const et = createSignal("");
    this.endText = et[0];
    this.setEndText = (s) => et[1](s);
    const ct = createSignal("");
    this.cleanupText = ct[0];
    this.setCleanupText = (s) => ct[1](s);
    const ft = createSignal<string | null>(null);
    this.fileToken = ft[0];
    this.setFileToken = (s) => ft[1](s);
  }

  get label(): string {
    return tabLabel(this.target);
  }
  get debug(): boolean {
    return isDebugMode(this.target);
  }
  /** Holds a session of the server (or is about to). */
  get running(): boolean {
    const s = this.state();
    return s === "loading" || s === "starting" || s === "live" || s === "stepup";
  }
  fit(): void {
    this.term?.fit();
  }
  focus(): void {
    if (this.state() === "live") this.term?.term.focus();
  }
}

export type Panes = readonly [number | null, number | null];

export interface TerminalManager {
  tabs: Accessor<readonly TermSession[]>;
  byId(id: number | null | undefined): TermSession | undefined;
  /** Sessions that hold (or are getting) a session of the server. */
  runningCount(): number;
  maxSessions(): number;
  fileMaxBytes(): number;
  atLimit(): boolean;
  configure(c: Partial<TermConfig>): void;
  /** Opens a new tab and starts it; null (and a flash) when the limit is reached. */
  open(t: TermTarget, o?: { activate?: boolean }): TermSession | null;
  /** Starts a closed tab again (a new session). */
  reopen(id: number): void;
  close(id: number): void;
  /** Ends every stream (sign-out); the stored list stays for the next sign-in. */
  closeAll(): void;
  active: Accessor<TermSession | undefined>;
  panes: Accessor<Panes>;
  split: Accessor<boolean>;
  focusPane: Accessor<0 | 1>;
  setFocusPane(i: 0 | 1): void;
  select(id: number): void;
  selectIndex(n: number): void;
  step(dir: 1 | -1): void;
  toggleSplit(): void;
  otherPane(): void;
  /** Shows the tab's terminal in a pane element; detach parks it again. */
  attach(id: number, el: HTMLElement): void;
  detach(id: number, el: HTMLElement): void;
  /** What Ctrl-Shift-X does inside a terminal (the terminal area sets it to "back"). */
  setLeave(fn: (() => void) | undefined): void;
  /** Re-reads the terminal colours of the theme. */
  retheme(): void;
  /** A step-up replaced the session cookie: new streams need new sockets. */
  sessionReplaced(): void;
}

/** True for the Alt chords of the terminal area: the terminal must leave them alone. */
const TERM_KEYS = new Set(BINDINGS.filter((b) => b.ctx === "term").flatMap((b) => b.keys));
export const isTermChord = (e: KeyboardEvent): boolean => {
  const n = altKeyName(e);
  return n !== null && TERM_KEYS.has(n);
};

export function createTerminalManager(deps: TermDeps): TerminalManager {
  let cfg: TermConfig = {
    username: "",
    maxSessions: DEFAULT_MAX_SESSIONS,
    fileMaxBytes: DEFAULT_FILE_MAX_BYTES,
    flash: () => {},
    nodeNamespace: () => undefined,
  };
  let loadedFor: string | null = null;
  let nextId = 1;
  let leave: (() => void) | undefined;
  /** A refusal wanted to leave the area before it was shown (its chunk still loading): until then. */
  let leaveDue = 0;
  const leaveArea = () => {
    if (leave) leave();
    else leaveDue = Date.now() + 3000;
  };
  const clients = new Map<string, TermClient>();
  const [tabs, setTabs] = createSignal<readonly TermSession[]>([]);
  const [panes, setPanes] = createSignal<Panes>([null, null]);
  const [split, setSplit] = createSignal(false);
  const [focusPane, setFocusPaneSig] = createSignal<0 | 1>(0);
  const [limits, setLimits] = createSignal({ max: DEFAULT_MAX_SESSIONS, file: DEFAULT_FILE_MAX_BYTES });

  const byId = (id: number | null | undefined) => (id == null ? undefined : tabs().find((s) => s.id === id));
  const active = () => byId(panes()[focusPane()]);
  const runningCount = () => tabs().filter((s) => s.running).length;
  const key = () => storeKey(cfg.username, deps.base);

  function persist() {
    if (!cfg.username) return;
    saveTabs(deps.storage(), key(), tabs().map((s) => s.target));
  }

  function flash(text: string, level: FlashLevel) {
    cfg.flash(text, level);
  }

  function clientFor(cluster: string): TermClient {
    let c = clients.get(cluster);
    if (!c) {
      c = deps.client(cluster);
      clients.set(cluster, c);
      c.start();
    }
    return c;
  }

  /** Closes the socket of a cluster once no terminal of it holds a stream. */
  function release(cluster: string) {
    if (tabs().some((s) => s.target.cluster === cluster && s.handle)) return;
    const c = clients.get(cluster);
    if (!c) return;
    clients.delete(cluster);
    c.stop();
  }

  // ---- panes ----

  function showIn(i: 0 | 1, id: number | null) {
    const p = [...panes()] as [number | null, number | null];
    p[i] = id;
    setPanes(p);
  }

  function select(id: number) {
    if (!byId(id)) return;
    const p = panes();
    const f = focusPane();
    const other = (1 - f) as 0 | 1;
    if (split() && p[other] === id) setFocusPaneSig(other);
    else showIn(f, id);
    queueMicrotask(() => active()?.focus());
  }

  /** After a tab went: the panes show a neighbour instead (not the one the other pane shows). */
  function refill(goneIdx: number) {
    const list = tabs();
    const p = [...panes()] as [number | null, number | null];
    for (const i of [0, 1] as const) {
      if (p[i] !== null && byId(p[i])) continue;
      if (i === 1 && !split()) {
        p[1] = null;
        continue;
      }
      const taken = p[1 - i];
      // Nearest first: the one now at the gone index, then the one before it, then any.
      const order = [list[goneIdx], list[goneIdx - 1], ...list].filter((s): s is TermSession => !!s);
      p[i] = order.find((s) => s.id !== taken)?.id ?? null;
    }
    setPanes(p);
  }

  // ---- streams ----

  function suggestKey(s: TermSession): string {
    const t = s.target;
    if (t.mode === "node") return `${cfg.username}:${t.cluster}:debug:node:${t.node}`;
    if (t.mode !== "shell") return `${cfg.username}:${t.cluster}:debug:${t.mode}:${t.ns}/${t.pod}:${t.target ?? ""}`;
    return `${cfg.username}:${t.cluster}:exec:${t.ns}/${t.pod}:${t.container ?? ""}`;
  }

  function makeTerm(s: TermSession, mod: Pick<typeof import("./xterm"), "createTerm">) {
    s.host ??= deps.makeHost();
    const term = mod.createTerm(s.host as HTMLElement, {
      context: s.target.mode === "node" ? "node" : "container",
      targetKey: suggestKey(s),
      sendData: (d) => s.handle?.sendData(d),
    });
    s.term = term;
    const t = term.term;
    // The exit chord and the tab keys never reach the program (keydown, keypress and keyup).
    t.attachCustomKeyEventHandler((e) => {
      if (keyName(e) === SHELL_EXIT) {
        e.preventDefault();
        if (e.type === "keydown") leave?.();
        return false;
      }
      if (isTermChord(e)) return false;
      return s.term?.handleKey?.(e) ?? true;
    });
    t.onData((d) => s.handle?.sendData(d));
    t.onBinary((d) => s.handle?.sendData(Uint8Array.from(d, (c) => c.charCodeAt(0) & 0xff)));
    t.onResize(({ cols, rows }) => s.handle?.resize(cols, rows));
  }

  async function start(s: TermSession) {
    s.setState("loading");
    s.wentLive = false;
    s.setEndText("");
    s.setCleanupText("");
    s.setStatusLines([]);
    s.setReady(null);
    s.setFileToken(null);
    if (!s.term) {
      let mod: Pick<typeof import("./xterm"), "createTerm">;
      try {
        mod = await deps.loadXterm();
      } catch (e) {
        if (!s.disposed) end(s, `cannot load the terminal: ${errorText(e)}`, "err");
        return;
      }
      if (s.disposed) return;
      makeTerm(s, mod);
    }
    openStream(s);
  }

  function openStream(s: TermSession) {
    const t = s.term!;
    t.fit();
    const gen = ++s.gen;
    const live = () => !s.disposed && s.gen === gen;
    const h: StreamHandlers = {
      onFrame: (f) => live() && onFrame(s, f),
      onData: (b) => {
        if (!live()) return;
        if (s.state() === "starting" && !s.debug) s.setState("live");
        t.write ? t.write(b) : t.term.write(b);
      },
      onReconnect: () => null,
      onTerm: (f: TermFrame) => {
        if (!live()) return;
        // Only the token: the server sends this frame before the exec runs, so a missing
        // shell still fails after it. A shell is live once it prints (its prompt).
        s.setFileToken(f.session);
      },
    };
    s.setState("starting");
    const client = clientFor(s.target.cluster);
    if (s.debug) {
      s.setStatusLines([]);
      s.setReady(null);
      t.term.options.disableStdin = true;
      s.handle = client.openStream({ ...debugLaunchOf(s.target), cols: t.term.cols, rows: t.term.rows }, h);
      return;
    }
    t.term.options.disableStdin = false;
    const { ns = "", pod = "", container = "" } = s.target;
    s.handle = client.openStream({ op: "exec", ns, pod, container, command: buildShellCommand(pod), cols: t.term.cols, rows: t.term.rows }, h);
    if (active() === s) t.term.focus();
  }

  function stopInput(s: TermSession) {
    if (!s.term) return;
    s.term.term.options.disableStdin = true;
    s.term.term.blur();
  }

  /** The tab ends: closes automatically and shows one toast notification with the reason. */
  function end(s: TermSession, text: string, level: FlashLevel, cleanup?: DebugCleanup) {
    // Whatever the old stream still sends is not this tab's any more.
    s.gen++;
    s.handle = undefined;
    const clean = debugCleanupText(cleanup);
    s.setEndText(text);
    s.setCleanupText(clean);
    s.setState("ended");
    stopInput(s);
    flash(`${s.label}: ${[text.replace(/\n/g, " "), clean].filter(Boolean).join(" ")}`, level);
    remove(s);
    if (runningCount() === 0) leaveArea();
  }

  /**
   * The server refused the terminal (its limit, or a shell that never started: no shell in the
   * image, RBAC, the feature off): no broken tab stays. When the area was showing that tab (it was
   * opened for it), the user goes back to where the shell was asked for.
   */
  function refuse(s: TermSession, text: string, level: FlashLevel = "warn") {
    const wasShown = active() === s;
    s.gen++;
    s.handle = undefined;
    flash(text, level);
    release(s.target.cluster);
    remove(s);
    if (wasShown || tabs().length === 0) leaveArea();
  }

  /** A shell that never went live is refused rather than ended. */
  const refusedShell = (s: TermSession) => !s.debug && !s.wentLive;

  function onFrame(s: TermSession, f: StreamFrame) {
    if (f.t === "debugStatus") {
      s.setStatusLines((l) => [...l, f.text]);
      return;
    }
    if (f.t === "debugReady") {
      s.setReady({ ns: f.ns, pod: f.pod, container: f.container });
      s.setState("live");
      if (s.term) {
        s.term.term.options.disableStdin = false;
        s.term.fit();
        if (active() === s) s.term.term.focus();
      }
      return;
    }
    if (f.t === "exit") {
      if (s.debug) return end(s, `Debug session ended (exit ${f.code}).`, f.cleanup === "failed" ? "warn" : "ok", f.cleanup);
      return end(s, `shell ended (exit ${f.code})`, "info");
    }
    if (f.t !== "err") return;
    if (f.reason && LIMIT_REASONS.has(f.reason)) return refuse(s, f.message || `too many terminals: at most ${cfg.maxSessions} may run at once`);
    if (f.reason === "stepup_required") {
      s.handle = undefined;
      s.setState("stepup");
      const gen = s.gen;
      void deps.stepUp().then((ok) => {
        if (s.disposed || s.gen !== gen) return;
        if (ok) openStream(s);
        else if (s.debug) end(s, debugErrorText(f.code, f.message, f.reason, cfg.nodeNamespace(s.target.cluster)), "err", f.cleanup);
        else if (refusedShell(s)) refuse(s, `${s.label}: shell needs a recent two-factor verification (step-up cancelled)`, "err");
        else end(s, "shell needs a recent two-factor verification (step-up cancelled)", "err");
      });
      return;
    }
    if (s.debug) return end(s, debugErrorText(f.code, f.message, f.reason, cfg.nodeNamespace(s.target.cluster)), "err", f.cleanup);
    if (refusedShell(s)) return refuse(s, `${s.label}: ${shellEndText(f.reason, f.code, f.message)}`, "err");
    end(s, shellEndText(f.reason, f.code, f.message), "err");
  }

  function remove(s: TermSession) {
    const idx = tabs().indexOf(s);
    if (idx < 0) return;
    s.disposed = true;
    s.handle?.close();
    s.handle = undefined;
    s.term?.dispose();
    s.term = undefined;
    s.host?.remove?.();
    s.host = null;
    batch(() => {
      setTabs(tabs().filter((x) => x !== s));
      refill(idx);
      if (split() && tabs().length < 2) {
        setSplit(false);
        const keep = panes()[focusPane()] ?? panes()[0] ?? panes()[1];
        setPanes([keep, null]);
        setFocusPaneSig(0);
      }
    });
    persist();
    release(s.target.cluster);
  }

  const m: TerminalManager = {
    tabs,
    byId,
    runningCount,
    maxSessions: () => limits().max,
    fileMaxBytes: () => limits().file,
    atLimit: () => runningCount() >= limits().max,
    configure(c) {
      const user = c.username ?? cfg.username;
      cfg = { ...cfg, ...c };
      setLimits({ max: cfg.maxSessions > 0 ? cfg.maxSessions : DEFAULT_MAX_SESSIONS, file: cfg.fileMaxBytes > 0 ? cfg.fileMaxBytes : DEFAULT_FILE_MAX_BYTES });
      if (!user || loadedFor === user) return;
      // Another account in this tab: its terminals are not this one's.
      if (loadedFor !== null) for (const s of [...tabs()]) remove(s);
      loadedFor = user;
      const restored = loadTabs(deps.storage(), key(), limits().max).map((t) => new TermSession(nextId++, t, "closed"));
      if (restored.length === 0) return;
      batch(() => {
        setTabs([...tabs(), ...restored]);
        if (panes()[0] === null) setPanes([tabs()[0]!.id, null]);
      });
    },
    open(t, o = {}) {
      if (runningCount() >= limits().max) {
        flash(`too many terminals: at most ${limits().max} may run at once; close one first (alt-w)`, "warn");
        return null;
      }
      const s = new TermSession(nextId++, t, "loading");
      setTabs([...tabs(), s]);
      persist();
      if (o.activate !== false || panes()[focusPane()] === null) select(s.id);
      void start(s);
      return s;
    },
    reopen(id) {
      const s = byId(id);
      if (!s || s.running) return;
      if (runningCount() >= limits().max) {
        flash(`too many terminals: at most ${limits().max} may run at once; close one first (alt-w)`, "warn");
        return;
      }
      s.term?.term.reset?.();
      void start(s);
    },
    close(id) {
      const s = byId(id);
      if (!s) return;
      if (s.state() === "live" && s.target.mode === "ephemeral") {
        flash("debug session closed: the ephemeral container stays in the pod until the pod is replaced", "info");
      }
      remove(s);
    },
    closeAll() {
      for (const s of [...tabs()]) {
        s.gen++;
        s.handle?.close();
        s.handle = undefined;
        s.term?.dispose();
        s.term = undefined;
        s.host?.remove?.();
        s.host = null;
        s.disposed = true;
      }
      setTabs([]);
      setPanes([null, null]);
      setSplit(false);
      setFocusPaneSig(0);
      for (const c of clients.values()) c.stop();
      clients.clear();
      loadedFor = null;
    },
    active,
    panes,
    split,
    focusPane,
    setFocusPane(i) {
      if (i === 1 && !split()) return;
      setFocusPaneSig(i);
      queueMicrotask(() => active()?.focus());
    },
    select,
    selectIndex(n) {
      const s = tabs()[n - 1];
      if (s) select(s.id);
    },
    step(dir) {
      const list = tabs();
      if (list.length === 0) return;
      const i = list.findIndex((s) => s.id === panes()[focusPane()]);
      select(list[(Math.max(i, 0) + dir + list.length) % list.length]!.id);
    },
    toggleSplit() {
      const p = panes();
      if (!split()) {
        const cur = p[focusPane()] ?? tabs()[0]?.id ?? null;
        const other = tabs().find((s) => s.id !== cur)?.id ?? null;
        batch(() => {
          setPanes([cur, other]);
          setFocusPaneSig(0);
          setSplit(true);
        });
      } else {
        batch(() => {
          setPanes([p[focusPane()] ?? p[0], null]);
          setFocusPaneSig(0);
          setSplit(false);
        });
      }
      queueMicrotask(() => {
        for (const s of tabs()) s.fit();
        active()?.focus();
      });
    },
    otherPane() {
      if (!split()) return;
      m.setFocusPane((1 - focusPane()) as 0 | 1);
    },
    attach(id, el) {
      const s = byId(id);
      if (!s) return;
      s.host ??= deps.makeHost();
      if (s.host && typeof el.appendChild === "function" && s.host.parentNode !== el) el.appendChild(s.host);
      s.fit();
    },
    detach(id, el) {
      const s = byId(id);
      if (s?.host && s.host.parentNode === el) deps.park(s.host);
    },
    setLeave(fn) {
      leave = fn;
      if (fn && leaveDue > Date.now()) queueMicrotask(() => leave === fn && fn());
      leaveDue = 0;
    },
    retheme() {
      for (const s of tabs()) s.term?.retheme();
    },
    sessionReplaced() {
      for (const c of clients.values()) c.sessionReplaced();
    },
  };
  return m;
}

/** Why a shell ended or was refused, in the words the shell view used. */
export function shellEndText(reason: string | undefined, code: number, message: string): string {
  if (reason === "feature_disabled") return "shell is disabled on this server (features.exec is false)";
  if (reason === "disconnected") return "session ended: connection to the server was lost";
  if (reason === "idle_timeout") return "session closed by the server: no input for too long (idle timeout)";
  if (reason === "access_removed") return `shell closed: ${message}`;
  // The server says in full why it ended or refused the shell.
  if (reason === "max_lifetime" || reason === "access_unverified") return message;
  if (/"\/bin\/sh".*(no such file or directory|executable file not found)/.test(message)) return "no shell in this container: /bin/sh was not found";
  return shellErrorText(code, message);
}

// ---- the page's manager ----

let parking: HTMLElement | null = null;

function park(host: HTMLElement) {
  if (typeof document === "undefined" || typeof document.createElement !== "function") return;
  if (!parking || !parking.isConnected) {
    parking = document.createElement("div");
    parking.className = "term-park";
    parking.setAttribute("aria-hidden", "true");
    document.body.appendChild(parking);
  }
  parking.appendChild(host);
}

function defaultDeps(): TermDeps {
  return {
    client: (cluster) => new WsClient(wsURL(window.location, BASE, cluster)),
    loadXterm: () => import("./xterm"),
    makeHost: () => {
      if (typeof document === "undefined" || typeof document.createElement !== "function") return null;
      const el = document.createElement("div");
      el.className = "term-host";
      park(el);
      return el;
    },
    park,
    stepUp: () => requestStepUp(),
    storage: () => {
      try {
        return typeof localStorage === "undefined" ? null : localStorage;
      } catch {
        return null;
      }
    },
    base: BASE,
  };
}

let page: TerminalManager | undefined;

/** The terminals of this page (one manager, outside every view and cluster). */
export function terminals(): TerminalManager {
  return (page ??= createTerminalManager(defaultDeps()));
}

/** Tests: a manager with other dependencies in place of the page's. */
export function setTerminalsForTest(m: TerminalManager | undefined): void {
  page = m;
}
