// The terminal area (:term, /ns/_/k9w-terminals): every shell and debug session as a tab, like
// Teleport's. The sessions live in term/sessions.ts, so leaving this view keeps them running; the
// header counts them and leads back here. Alt chords work even while a terminal has the keyboard:
// Alt-1…9 and Alt-←/→ switch tabs, Alt-w closes one (asks while it runs), Alt-\ splits the area in
// two panes and Alt-Tab moves between them, Alt-t opens the "+" picker.

import { createEffect, createSignal, For, on, onCleanup, Show, untrack, type JSX } from "solid-js";
import { errorText, featuresFor, getMe, getObjectJson, listClusters, objectPath, type ClusterInfo, type DebugFeatures, type Features } from "../api";
import { DEFAULT_CLUSTER } from "../cluster";
import { lookClass } from "../clusters";
import { ConfirmDialog } from "../components/Dialogs";
import { Frame } from "../components/Frame";
import { lazyDialog } from "../components/Lazy";
import { Picker, type PickItem } from "../components/Picker";
import { Splitter } from "../components/Splitter";
import { containerRefs, type PodLike } from "../containers";
import { altKeyName, BINDINGS, displayKey, SHELL_EXIT, type Action, type Binding, type KeyCtx } from "../keys";
import type { PickCandidate, PickMode } from "../term/pick";
import { targetOfDebug, terminals, type TermSession, type TermState } from "../term/sessions";
import { visible } from "../text/visible";
import { activeTheme } from "../theme";
import { spinnerAt, SPINNER_MS } from "../viewLoad";
import { disabledReason } from "../writes";
import type { DebugTarget } from "./DebugDialog";
import { useEnv } from "./env";
import { TermPane } from "./TermPane";
import { DownloadDialog, UploadDialog } from "./TermFileDialogs";
import { uploadsFor } from "../term/uploads";
import { TermPicker, type PickSource } from "./TermPicker";
import "./terminals.css";

const DebugDialog = lazyDialog(
  () => import("./DebugDialog"),
  "the debug dialog",
  (p) => p.onClose(),
);

type Dlg =
  | { kind: "close"; id: number }
  | { kind: "pick" }
  | { kind: "containers"; cluster: string; ns: string; pod: string; items: PickItem[] }
  | { kind: "debug"; cluster: string; target: DebugTarget; features: DebugFeatures }
  | { kind: "upload"; id: number }
  | { kind: "download"; id: number };

const keyOf = (a: Action) => BINDINGS.find((b) => b.action === a && b.ctx === "term")!.keys[0]!;
/** "alt-t": how the help names a key, so the texts here never disagree with it. */
const keyText = (a: Action) => displayKey(keyOf(a));

export function TerminalsView(props: { pickSource?: PickSource }): JSX.Element {
  const env = useEnv();
  const m = terminals();
  const [clusters, setClusters] = createSignal<ClusterInfo[] | null>(null);
  const [dlg, setDlg] = createSignal<Dlg | null>(null);
  let alive = true;
  onCleanup(() => (alive = false));
  void listClusters({ background: true })
    .then((r) => alive && setClusters(r.clusters))
    .catch(() => alive && setClusters([{ id: env.me.clusterId ?? DEFAULT_CLUSTER, displayName: env.me.cluster ?? "default", server: "", primary: true, status: "ok" } as ClusterInfo]));
  const look = (id: string) => clusters()?.find((c) => c.id === id);

  m.setLeave(() => env.back());
  onCleanup(() => m.setLeave(undefined));
  // Live theme switch while the terminals are shown (the parked ones follow on their next show).
  createEffect(on(activeTheme, () => m.retheme(), { defer: true }));
  // A tab shows in the single pane whenever there are tabs.
  createEffect(() => {
    if (!m.active() && !m.split() && m.tabs().length > 0) untrack(() => m.select(m.tabs()[0]!.id));
  });
  // A tab that does not run leaves the keyboard to the page (Enter, Esc), not to its dead terminal.
  createEffect(
    on(
      () => [m.active(), m.active()?.state()] as const,
      ([s, st]) => {
        if (s && st === "live") queueMicrotask(() => s.focus());
        else if (typeof document !== "undefined" && (document.activeElement as HTMLElement | null)?.closest?.(".xterm")) (document.activeElement as HTMLElement).blur();
      },
    ),
  );

  const limitText = () => `too many terminals: at most ${m.maxSessions()} may run at once; close one first (${keyText("termClose")})`;

  function requestClose(id: number) {
    const s = m.byId(id);
    if (!s) return;
    if (s.running) setDlg({ kind: "close", id });
    else m.close(id);
  }

  function openPicker() {
    if (m.atLimit()) return env.flash(limitText(), "warn");
    setDlg({ kind: "pick" });
  }

  async function featuresOf(cluster: string): Promise<Features> {
    if (cluster === (env.me.clusterId ?? DEFAULT_CLUSTER)) return env.me.features;
    return featuresFor(cluster) ?? (await getMe({ cluster, background: true })).features;
  }

  /** The "+" picker chose a pod or node: the container picker or the debug dialog comes next. */
  async function picked(c: PickCandidate, mode: PickMode) {
    setDlg(null);
    let f: Features;
    try {
      f = await featuresOf(c.cluster);
    } catch (e) {
      return env.flash(`cannot read what cluster ${c.cluster} allows: ${errorText(e)}`, "err");
    }
    if (!alive) return;
    if (mode === "debug-pod" || mode === "debug-node") {
      const isNode = mode === "debug-node" || c.kind === "node";
      const off = disabledReason(isNode ? "nodeDebug" : "debug", { group: "", resource: isNode ? "nodes" : "pods" }, f);
      if (off) return env.flash(off, "err");
      setDlg({ kind: "debug", cluster: c.cluster, target: isNode ? { kind: "node", name: c.name } : { kind: "pod", ns: c.ns, name: c.name }, features: f.debug! });
      return;
    }
    if (!f.exec) return env.flash("shell is disabled on this server (features.exec is false)", "err");
    if (c.container !== undefined) {
      return void m.open({ cluster: c.cluster, mode: "shell", ns: c.ns, pod: c.name, container: c.container });
    }
    try {
      const { object } = await getObjectJson<PodLike>(objectPath({ group: "", version: "v1", resource: "pods" }, c.ns, c.name), { cluster: c.cluster });
      if (!alive) return;
      const refs = containerRefs(object).filter((r) => !r.init);
      if (refs.length <= 1) return void m.open({ cluster: c.cluster, mode: "shell", ns: c.ns, pod: c.name, container: refs[0]?.name ?? "" });
      setDlg({ kind: "containers", cluster: c.cluster, ns: c.ns, pod: c.name, items: refs.map((r) => ({ value: r.name, label: r.name, note: r.ephemeral ? "(ephemeral)" : undefined })) });
    } catch (e) {
      env.flash(errorText(e), "err");
    }
  }

  function runTerm(a: Action, name: string) {
    switch (a) {
      case "termTab":
        return m.selectIndex(Number(name.slice(2)));
      case "termStep":
        return m.step(name === "A-ArrowLeft" ? -1 : 1);
      case "termClose": {
        const s = m.active();
        return s && requestClose(s.id);
      }
      case "termSplit":
        return m.toggleSplit();
      case "termPane":
        return m.otherPane();
      case "termNew":
        return openPicker();
    }
  }

  /** The Alt chords, read before the terminal sees them; and Esc / Ctrl-C cancel a debug session that starts. */
  function onKey(e: KeyboardEvent) {
    if (e.defaultPrevented || e.isComposing) return;
    if (document.querySelector("[data-modal], [data-menu], [data-stepup], [data-ctxmenu]")) return;
    const name = altKeyName(e);
    if (name) {
      const b = BINDINGS.find((x) => x.ctx === "term" && x.keys.includes(name));
      if (!b) return;
      e.preventDefault();
      e.stopPropagation();
      if (e.type === "keydown") runTerm(b.action, name);
      return;
    }
    const s = m.active();
    if (!s || !s.debug || s.state() !== "starting") return;
    const ctrlC = e.ctrlKey && !e.shiftKey && !e.altKey && !e.metaKey && e.key.toLowerCase() === "c";
    const esc = !e.ctrlKey && !e.altKey && !e.metaKey && !e.shiftKey && e.key === "Escape";
    if (!ctrlC && !esc) return;
    e.preventDefault();
    e.stopPropagation();
    m.close(s.id);
    env.flash("debug session cancelled", "info");
  }
  document.addEventListener("keydown", onKey, true);
  onCleanup(() => document.removeEventListener("keydown", onKey, true));

  const ctxs = (): KeyCtx[] => {
    const s = m.active();
    const st = s?.state();
    if (!s || st === "ended") return ["global", "term", "ended"];
    return ["global", "term", "shell"];
  };
  function act(b: Binding) {
    const s = m.active();
    if (b.action === "leave") return env.back();
    if (b.action.startsWith("term")) return runTerm(b.action, b.keys[0]!);
    if (b.action !== "escape") return;
    // Focus is outside a running terminal (a click on the tab bar): Esc gives it back rather than leaving.
    if (s && s.state() === "live" && !(document.activeElement as HTMLElement | null)?.closest?.(".xterm")) return s.focus();
    env.back();
  }
  createEffect(() => {
    env.setView({
      ctxs: ctxs(),
      helpTitle: "Terminals",
      act,
      // Alt-Tab has nothing to do in one pane; "+" nothing at the limit.
      hidden: [...(m.split() ? [] : (["termPane"] as Action[])), ...(m.atLimit() ? (["termNew"] as Action[]) : [])],
    });
  });

  // Whether the keyboard is in the terminal: the frame title says what Esc does.
  const [typing, setTyping] = createSignal(false);
  const readFocus = () => queueMicrotask(() => alive && setTyping(!!(document.activeElement as HTMLElement | null)?.closest?.(".xterm")));
  document.addEventListener("focusin", readFocus);
  document.addEventListener("focusout", readFocus);
  onCleanup(() => {
    document.removeEventListener("focusin", readFocus);
    document.removeEventListener("focusout", readFocus);
  });

  const title = () => {
    const s = m.active();
    const st = s?.state();
    const hint = !s
      ? undefined
      : st === "ended"
        ? "<esc>/<enter> back"
        : s.debug && st === "starting"
          ? "<esc>/<ctrl-c> cancel"
          : st === "live" && !typing()
            ? "<:> command  <esc> back to the terminal"
            : `<esc> leave input  <${displayKey(SHELL_EXIT)}> back`;
    return { name: "Terminals", count: String(m.tabs().length), scope: s ? visible(s.label) : undefined, hint };
  };

  const fileTarget = (s: TermSession | undefined) => {
    const token = s?.fileToken();
    return s && token && s.state() === "live" ? { token, cluster: s.target.cluster } : null;
  };
  const fileOff = () => {
    const s = m.active();
    if (!s) return "no terminal";
    if (s.state() !== "live") return "the terminal is not running";
    if (!s.fileToken()) return "file transfer is not ready for this terminal (the server did not name its session)";
    return "";
  };

  return (
    <Frame title={title()} class="term-frame">
      <TabBar
        clusters={clusters()}
        onClose={requestClose}
        onAdd={openPicker}
        onUpload={() => {
          if (dlg()?.kind === "upload") return setDlg(null);
          const s = m.active();
          if (s && fileTarget(s)) setDlg({ kind: "upload", id: s.id });
        }}
        onDownload={() => {
          if (dlg()?.kind === "download") return setDlg(null);
          const s = m.active();
          if (s && fileTarget(s)) setDlg({ kind: "download", id: s.id });
        }}
        uploadOpen={dlg()?.kind === "upload"}
        downloadOpen={dlg()?.kind === "download"}
        fileOff={fileOff()}
        look={look}
      />
      <Show
        when={m.tabs().length > 0}
        fallback={
          <div class="term-empty" data-term-empty="">
            No terminals. {keyText("termNew")} or + opens one: pick a pod or node on any of your clusters. In a list, {displayKey("s")} opens a shell in a pod and {displayKey("D")} debugs a pod or node.
          </div>
        }
      >
        <div class="term-panes" classList={{ "term-split": m.split() }}>
          {(() => {
            const renderPane = (i: 0 | 1) => (
              <div
                class="term-pane-wrap"
                classList={{
                  "term-pane-wrap-left": m.split() && i === 0,
                  "term-pane-wrap-right": m.split() && i === 1,
                  "term-pane-wrap-focus": m.split() && m.focusPane() === i,
                }}
                data-term-pane-slot={i}
                onMouseDown={() => m.focusPane() !== i && m.setFocusPane(i)}
              >
                <Show
                  when={m.byId(m.panes()[i])}
                  keyed
                  fallback={
                    <div class="term-empty">
                      Click a tab to show it here ({keyText("termTab")}…9 pick one, {keyText("termPane")} moves between the panes).
                    </div>
                  }
                >
                  {(s) => (
                    <TermPane
                      session={s}
                      focused={m.focusPane() === i}
                      split={m.split()}
                      onFocus={() => m.setFocusPane(i)}
                      onDropFiles={(files) => {
                        const t = fileTarget(s);
                        if (!t) return env.flash(`cannot upload to ${s.label}: ${fileOff() || "file transfer is not ready"}`, "warn");
                        m.select(s.id);
                        uploadsFor(t).add(files, m.fileMaxBytes());
                        const d = dlg();
                        if (d?.kind !== "upload" || d.id !== s.id) setDlg({ kind: "upload", id: s.id });
                      }}
                    />
                  )}
                </Show>
              </div>
            );
            return (
              <>
                {renderPane(0)}
                <Show when={m.split()}>
                  <Splitter edge="start" cssVar="--term-left-w" minSized={24} minOther={24} label="Terminal split width" />
                  {renderPane(1)}
                </Show>
              </>
            );
          })()}
        </div>
      </Show>
      <Show when={dlg()} keyed>
        {(d) => {
          const close = () => {
            setDlg(null);
            queueMicrotask(() => m.active()?.focus());
          };
          if (d.kind === "close") {
            const s = m.byId(d.id);
            if (!s) return null;
            return (
              <ConfirmDialog
                title="Close terminal"
                danger
                confirmLabel="Close"
                message={
                  <p>
                    <span class="confirm-name">{visible(s.label)}</span> on cluster <span class="confirm-name">{s.target.cluster}</span> is running.{" "}
                    {s.target.mode === "shell"
                      ? "Closing the tab ends the shell."
                      : s.target.mode === "ephemeral"
                        ? "Closing the tab ends the debug shell; the ephemeral container stays in the pod until the pod is replaced."
                        : "Closing the tab ends the debug session and deletes its debug pod."}
                  </p>
                }
                onConfirm={() => {
                  setDlg(null);
                  m.close(d.id);
                  queueMicrotask(() => m.active()?.focus());
                }}
                onCancel={close}
              />
            );
          }
          if (d.kind === "pick") return <TermPicker clusters={clusters()} source={props.pickSource} onPick={(c, mode) => void picked(c, mode)} onClose={close} />;
          if (d.kind === "containers")
            return (
              <Picker
                title={`Containers(${d.pod})`}
                items={d.items}
                onPick={(c) => {
                  setDlg(null);
                  m.open({ cluster: d.cluster, mode: "shell", ns: d.ns, pod: d.pod, container: c });
                }}
                onCancel={close}
              />
            );
          if (d.kind === "debug")
            return (
              <DebugDialog
                target={d.target}
                features={d.features}
                cluster={d.cluster}
                onStart={(spec) => {
                  setDlg(null);
                  m.open(targetOfDebug(d.cluster, spec));
                }}
                onClose={close}
              />
            );
          const s = m.byId(d.id);
          const t = fileTarget(s);
          if (!s || !t) return null;
          const flash = (text: string, level: "ok" | "err") => env.flash(`${s.label}: ${text}`, level);
          const done = (text: string, level: "ok" | "err") => {
            flash(text, level);
            close();
          };
          if (d.kind === "upload") return <UploadDialog label={s.label} target={t} maxBytes={m.fileMaxBytes()} isNode={s.target.mode === "node"} onClose={close} onDone={flash} />;
          return <DownloadDialog label={s.label} target={t} maxBytes={m.fileMaxBytes()} isNode={s.target.mode === "node"} onClose={close} onDone={done} />;
        }}
      </Show>
    </Frame>
  );
}

const STATE_TEXT: Record<TermState, string> = {
  loading: "starting",
  starting: "starting",
  live: "live",
  stepup: "waiting for a two-factor verification",
  ended: "ended: its output stays readable until you close the tab",
};

function TabBar(props: {
  clusters: readonly ClusterInfo[] | null;
  look: (id: string) => ClusterInfo | undefined;
  onClose: (id: number) => void;
  onAdd: () => void;
  onUpload: () => void;
  onDownload: () => void;
  uploadOpen?: boolean;
  downloadOpen?: boolean;
  fileOff: string;
}): JSX.Element {
  const m = terminals();
  // One spinner for every tab that starts.
  const [now, setNow] = createSignal(Date.now());
  createEffect(() => {
    if (!m.tabs().some((s) => s.state() === "loading" || s.state() === "starting" || s.state() === "stepup")) return;
    const t = setInterval(() => setNow(Date.now()), SPINNER_MS);
    onCleanup(() => clearInterval(t));
  });
  const shownElsewhere = (id: number) => m.split() && m.panes()[1 - m.focusPane()] === id;
  return (
    <div class="term-tabs" role="tablist" aria-label="Terminals">
      <For each={m.tabs()}>
        {(s, i) => {
          const st = s.state;
          const c = () => props.look(s.target.cluster);
          return (
            <div
              role="tab"
              // One class string: a reactive class next to classList would wipe the classList ones.
              class={`term-tab term-tab-${st()}${m.active() === s ? " term-tab-active" : ""}${shownElsewhere(s.id) ? " term-tab-other" : ""}`}
              aria-selected={m.active() === s}
              data-term-tab={s.id}
              title={`${i() + 1}: ${s.label} on ${c()?.displayName ?? s.target.cluster}: ${STATE_TEXT[st()]}`}
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => m.select(s.id)}
            >
              <span class="term-tab-num">{i() + 1}</span>
              <span class={`cl-mark term-tab-cluster ${lookClass(c()?.color)}`}>{visible(c()?.label || s.target.cluster)}</span>
              <span class="term-tab-name">{visible(s.label)}</span>
              <span class="term-tab-state" aria-label={st()}>
                {st() === "live" ? "●" : st() === "ended" ? "ended" : spinnerAt(now())}
              </span>
              <button
                type="button"
                class="term-tab-x"
                tabindex="-1"
                aria-label={`Close ${s.label}`}
                title={`Close (${displayKey(keyOf("termClose"))})`}
                onMouseDown={(e) => e.preventDefault()}
                onClick={(e) => {
                  e.stopPropagation();
                  props.onClose(s.id);
                }}
              >
                ×
              </button>
            </div>
          );
        }}
      </For>
      <button
        type="button"
        class="term-tab-add"
        tabindex="-1"
        data-term-add=""
        disabled={m.atLimit()}
        title={m.atLimit() ? `At most ${m.maxSessions()} terminals may run at once: close one first` : `New terminal: a shell or a debug session (${displayKey(keyOf("termNew"))})`}
        onMouseDown={(e) => e.preventDefault()}
        onClick={() => props.onAdd()}
      >
        +
      </button>
      <span class="term-tab-tools">
        <button
          type="button"
          class="term-tool"
          classList={{ "term-tool-on": !!props.uploadOpen }}
          tabindex="-1"
          data-term-upload-btn=""
          disabled={!!props.fileOff}
          aria-label="Upload file"
          aria-expanded={!!props.uploadOpen}
          title={props.fileOff || "Upload files into the container (or drop them on the terminal)"}
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => props.onUpload()}
        >
          <svg class="term-ico" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M8 10.5V2.75" />
            <path d="M4.75 6L8 2.75L11.25 6" />
            <path d="M2.5 11.25V12.5A1 1 0 0 0 3.5 13.5H12.5A1 1 0 0 0 13.5 12.5V11.25" />
          </svg>
        </button>
        <button
          type="button"
          class="term-tool"
          classList={{ "term-tool-on": !!props.downloadOpen }}
          tabindex="-1"
          data-term-download-btn=""
          disabled={!!props.fileOff}
          aria-label="Download file"
          aria-expanded={!!props.downloadOpen}
          title={props.fileOff || "Download a file of the container"}
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => props.onDownload()}
        >
          <svg class="term-ico" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M8 2.75V10.5" />
            <path d="M4.75 7.25L8 10.5L11.25 7.25" />
            <path d="M2.5 11.25V12.5A1 1 0 0 0 3.5 13.5H12.5A1 1 0 0 0 13.5 12.5V11.25" />
          </svg>
        </button>
        <button
          type="button"
          class="term-tool"
          classList={{ "term-tool-on": m.split() }}
          tabindex="-1"
          data-term-split-btn=""
          aria-label="Split view"
          aria-pressed={m.split()}
          title={`Split view: two panes side by side (${displayKey(keyOf("termSplit"))})`}
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => m.toggleSplit()}
        >
          <svg class="term-ico" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <rect x="2" y="2.5" width="12" height="11" rx="1.5" />
            <path d="M8 2.5V13.5" />
          </svg>
        </button>
      </span>
    </div>
  );
}
