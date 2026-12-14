// Shell view: xterm.js (lazy chunk) over the binary frame layout (B.4).

import { createEffect, createSignal, Index, on, onCleanup, Show, type JSX } from "solid-js";
import { errorText, getObjectJson, objectPath } from "../api";
import { requestStepUp } from "../auth/stepup";
import { ConfirmDialog } from "../components/Dialogs";
import { Banner, Frame } from "../components/Frame";
import { debugCleanupText, debugErrorText, shellErrorText } from "../ws/errors";
import { Picker, type PickItem } from "../components/Picker";
import { containerRefs, type PodLike } from "../containers";
import { displayKey, keyName, SHELL_EXIT, type Binding } from "../keys";
import { formatRoute, type Route } from "../router";
import type { Term } from "../term/xterm";
import { activeTheme } from "../theme";
import { spinnerAt, SPINNER_MS } from "../viewLoad";
import type { DebugCleanup, StreamFrame } from "../ws/protocol";
import type { StreamHandle } from "../ws/client";
import { armShell, disabledReason, takeDebug, takeShell, type DebugLaunch } from "../writes";
import { useEnv, wireNs } from "./env";

import { buildShellCommand } from "../term/shellCommand";

type Phase = "disabled" | "resolving" | "pick" | "confirm" | "loading" | "starting" | "running" | "stepup" | "ended";

export function ShellView(props: { route: Route }): JSX.Element {
  const env = useEnv();
  const isDebug = () => props.route.view === "debug";
  let host!: HTMLDivElement;
  let frameEl: HTMLElement | undefined;
  const [phase, setPhase] = createSignal<Phase>("resolving");
  const [endText, setEndText] = createSignal("");
  const [endLevel, setEndLevel] = createSignal<"info" | "warn" | "err">("err");
  const [cleanupText, setCleanupText] = createSignal("");
  const [disabledText, setDisabledText] = createSignal("Shell is disabled on this server (features.exec is false). No request was sent. Esc to go back.");
  const [debugSpec, setDebugSpec] = createSignal<DebugLaunch | null>(null);
  const [statusLines, setStatusLines] = createSignal<string[]>([]);
  const [readyTarget, setReadyTarget] = createSignal<{ ns: string; pod: string; container: string } | null>(null);
  const [items, setItems] = createSignal<PickItem[]>([]);
  const [container, setContainer] = createSignal(props.route.container ?? "");
  const ns = () => wireNs(props.route.ns);
  const pod = () => props.route.name!;
  let term: Term | undefined;
  let handle: StreamHandle | undefined;
  let alive = true;
  // Set up after the terminal loads (past an await, where onCleanup would not register).
  let ro: ResizeObserver | undefined;
  let raf = 0;
  onCleanup(() => {
    alive = false;
    ro?.disconnect();
    ro = undefined;
    cancelAnimationFrame(raf);
    handle?.close();
    handle = undefined;
    term?.dispose();
    term = undefined;
  });

  function leave() {
    if (isDebug() && debugSpec()?.mode === "ephemeral") {
      env.flash("debug session closed: the ephemeral container stays in the pod until the pod is replaced", "info");
    }
    env.back();
  }

  function ended(text: string, code?: number) {
    handle = undefined;
    setEndText(text);
    setEndLevel(code === 0 ? "info" : "err");
    setCleanupText("");
    setPhase("ended");
    if (term) {
      term.term.options.disableStdin = true;
      term.term.blur();
    }
    queueMicrotask(() => frameEl?.focus({ preventScroll: true }));
    // Whatever ended the session (no shell, idle timeout, lost connection), go back to
    // the previous view and say why in the status line, like k9s; no ended screen.
    env.flash(text, code === 0 ? "info" : "err");
    env.back();
  }

  /** Debug sessions stay on an end screen so the user sees what happened to the pod or ephemeral container. */
  function endDebug(text: string, level: "info" | "warn" | "err", cleanup?: DebugCleanup) {
    handle = undefined;
    setEndText(text);
    setEndLevel(level);
    setCleanupText(debugCleanupText(cleanup));
    setPhase("ended");
    if (term) {
      term.term.options.disableStdin = true;
      term.term.blur();
    }
    queueMicrotask(() => frameEl?.focus({ preventScroll: true }));
  }

  function onFrame(f: StreamFrame) {
    if (!alive) return;
    if (f.t === "debugStatus") {
      setStatusLines((lines) => [...lines, f.text]);
      return;
    }
    if (f.t === "debugReady") {
      setReadyTarget({ ns: f.ns, pod: f.pod, container: f.container });
      setPhase("running");
      if (term) {
        term.term.options.disableStdin = false;
        term.fit();
        term.term.focus();
      }
      return;
    }
    // The shell exited (exit, Ctrl-d), whatever its status: go straight back,
    // like k9s. A non-zero status is usually the last command's (e.g. 130
    // after Ctrl-c), not a failure of the session. Debug sessions stay on the
    // end screen so cleanup status (deleted/kept/failed/ephemeral) is visible.
    if (f.t === "exit") {
      if (isDebug()) {
        return endDebug(`Debug session ended (exit ${f.code}).`, f.cleanup === "failed" ? "warn" : "info", f.cleanup);
      }
      handle = undefined;
      return env.back();
    }
    if (f.t !== "err") return;
    if (f.reason === "stepup_required") {
      handle = undefined;
      setPhase("stepup");
      void requestStepUp().then((ok) => {
        if (!alive) return;
        if (ok) open();
        else if (isDebug()) endDebug(debugErrorText(f.code, f.message, f.reason, env.me.features.debug?.nodeNamespace), "err", f.cleanup);
        else ended("shell needs a recent two-factor verification (step-up cancelled)");
      });
      return;
    }
    if (isDebug()) {
      return endDebug(debugErrorText(f.code, f.message, f.reason, env.me.features.debug?.nodeNamespace), "err", f.cleanup);
    }
    if (f.reason === "feature_disabled") return ended("shell is disabled on this server (features.exec is false)");
    if (f.reason === "disconnected") return ended("session ended: connection to the server was lost");
    if (f.reason === "idle_timeout") return ended("session closed by the server: no input for too long (idle timeout)");
    if (f.reason === "access_removed") return ended(`shell closed: ${f.message}`);
    // The server says in full why it ended or refused the shell.
    if (f.reason === "max_lifetime" || f.reason === "access_unverified" || f.reason === "too_many_shells") return ended(f.message);
    if (/"\/bin\/sh".*(no such file or directory|executable file not found)/.test(f.message)) {
      return ended("no shell in this container: /bin/sh was not found");
    }
    ended(shellErrorText(f.code, f.message));
  }

  function open() {
    const t = term!;
    t.fit();
    const dbg = debugSpec();
    const writeOut = (b: Uint8Array) => (term?.write ? term.write(b) : term?.term.write(b));
    if (isDebug() && dbg) {
      setStatusLines([]);
      setReadyTarget(null);
      setCleanupText("");
      setPhase("starting");
      t.term.options.disableStdin = true;
      queueMicrotask(() => frameEl?.focus({ preventScroll: true }));
      handle = env.ws.openStream(
        { ...dbg, cols: t.term.cols, rows: t.term.rows },
        { onFrame, onData: writeOut, onReconnect: () => null },
      );
      return;
    }
    setPhase("running");
    t.term.options.disableStdin = false;
    handle = env.ws.openStream(
      { op: "exec", ns: ns(), pod: pod(), container: container(), command: buildShellCommand(pod()), cols: t.term.cols, rows: t.term.rows },
      { onFrame, onData: writeOut, onReconnect: () => null },
    );
    t.term.focus();
  }

  function suggestTargetKey(): string {
    const user = env.me.username ?? "";
    const cluster = env.me.clusterId ?? "";
    const dbg = debugSpec();
    if (isDebug() && dbg) {
      if (dbg.mode === "node") return `${user}:${cluster}:debug:node:${dbg.node ?? pod()}`;
      return `${user}:${cluster}:debug:${dbg.mode}:${ns()}/${pod()}:${dbg.target ?? ""}`;
    }
    return `${user}:${cluster}:exec:${ns()}/${pod()}:${container()}`;
  }

  async function begin() {
    setPhase("loading");
    let mod: typeof import("../term/xterm");
    try {
      mod = await import("../term/xterm");
    } catch (e) {
      const msg = `cannot load the terminal: ${errorText(e)}`;
      return isDebug() ? endDebug(msg, "err") : ended(msg);
    }
    if (!alive) return;
    const context = isDebug() && debugSpec()?.mode === "node" ? "node" : "container";
    term = mod.createTerm(host, {
      context,
      targetKey: suggestTargetKey(),
      sendData: (d) => handle?.sendData(d),
    });
    const t = term.term;
    // The exit chord never reaches the container (keydown, keypress and keyup).
    t.attachCustomKeyEventHandler((e) => {
      if (keyName(e) === SHELL_EXIT) {
        e.preventDefault();
        if (e.type === "keydown") leave();
        return false;
      }
      return term?.handleKey?.(e) ?? true;
    });
    t.onData((d) => handle?.sendData(d));
    t.onBinary((d) => handle?.sendData(Uint8Array.from(d, (c) => c.charCodeAt(0) & 0xff)));
    t.onResize(({ cols, rows }) => handle?.resize(cols, rows));
    ro = new ResizeObserver(() => {
      cancelAnimationFrame(raf);
      raf = requestAnimationFrame(() => term?.fit());
    });
    ro.observe(host);
    open();
  }

  createEffect(
    on(
      () => formatRoute(props.route),
      (path) => {
        if (isDebug()) {
          const spec = takeDebug(path);
          if (!spec) {
            setPhase("disabled");
            setDisabledText("Start a debug session from a pod or node with Shift-d. No request was sent. Esc to go back.");
            env.flash("start a debug session from a pod or node with Shift-d", "warn");
            env.back();
            return;
          }
          const off = disabledReason(
            spec.mode === "node" ? "nodeDebug" : "debug",
            { group: "", resource: spec.mode === "node" ? "nodes" : "pods" },
            env.me.features,
          );
          if (off) {
            setPhase("disabled");
            setDisabledText(`${off}. No request was sent. Esc to go back.`);
            env.flash(off, "err");
            env.back();
            return;
          }
          setDebugSpec(spec);
          setStatusLines([]);
          setReadyTarget(null);
          setCleanupText("");
          void begin();
          return;
        }
        setDebugSpec(null);
        // A deep link, reload or history step was not armed and asks first.
        const asked = takeShell(path);
        const start = () => (asked ? void begin() : setPhase("confirm"));
        if (!env.me.features.exec) {
          // A deep link with the shell off: back, with the reason in the status line.
          setPhase("disabled");
          setDisabledText("Shell is disabled on this server (features.exec is false). No request was sent. Esc to go back.");
          env.flash("shell is disabled on this server (features.exec is false)", "err");
          env.back();
          return;
        }
        setContainer(props.route.container ?? "");
        if (props.route.container) {
          start();
          return;
        }
        setPhase("resolving");
        getObjectJson<PodLike>(objectPath({ group: "", version: "v1", resource: "pods" }, ns(), pod()))
          .then(({ object }) => {
            if (!alive) return;
            const refs = containerRefs(object).filter((r) => !r.init);
            if (refs.length <= 1) {
              setContainer(refs[0]?.name ?? "");
              start();
              return;
            }
            setItems(refs.map((r) => ({ value: r.name, label: r.name, note: r.ephemeral ? "(ephemeral)" : undefined })));
            setPhase("pick");
          })
          .catch((e) => alive && ended(errorText(e)));
      },
    ),
  );

  // Keys the view itself answers while no shell runs: Esc or Ctrl+C cancels a debug
  // session that is still starting (the server then deletes what it created), and
  // Esc or Enter leaves the end screen. Listened on the document so they work wherever
  // the focus came back to after switching apps (the terminal, the page body), but not
  // inside another control such as the command prompt or a menu.
  function onViewKey(e: KeyboardEvent) {
    if (e.defaultPrevented || e.isComposing) return;
    const p = phase();
    if (p !== "starting" && p !== "ended") return;
    const t = e.target as Node | null;
    const own = !t || t === document.body || t === document.documentElement || t === frameEl || host.contains(t);
    if (!own) return;
    const ctrlC = e.ctrlKey && !e.shiftKey && !e.altKey && !e.metaKey && e.key.toLowerCase() === "c";
    const plain = !e.ctrlKey && !e.altKey && !e.metaKey && !e.shiftKey;
    const hit = p === "starting" ? (plain && e.key === "Escape") || ctrlC : plain && (e.key === "Escape" || e.key === "Enter");
    if (!hit) return;
    e.preventDefault();
    e.stopPropagation();
    if (p === "starting") env.flash("debug session cancelled", "info");
    env.back();
  }
  document.addEventListener("keydown", onViewKey, true);
  onCleanup(() => document.removeEventListener("keydown", onViewKey, true));

  // Live theme switch while the terminal is open.
  createEffect(on(activeTheme, () => term?.retheme(), { defer: true }));

  function act(b: Binding) {
    if (b.action === "leave") return leave();
    if (b.action !== "escape") return;
    // Focus is outside the terminal (a mouse click): Esc brings it back rather than leaving.
    if (phase() === "running" && term) return term.term.focus();
    env.back();
  }
  createEffect(() => {
    const p = phase();
    env.setView({
      ctxs: p === "ended" || p === "disabled" ? ["global", "ended"] : ["global", "shell"],
      helpTitle: isDebug() ? "Debug" : "Shell",
      act,
    });
    if (p === "disabled") queueMicrotask(() => frameEl?.focus({ preventScroll: true }));
  });

  const scope = () => `${ns() ? ns() + "/" : ""}${pod()}${container() ? ":" + container() : ""}`;
  const frameTitle = () => {
    const count = phase() === "running" ? "live" : phase();
    const hint =
      phase() === "ended" || phase() === "disabled" ? undefined : phase() === "starting" ? "<esc>/<ctrl-c> cancel" : `<${displayKey(SHELL_EXIT)}> close`;
    if (!isDebug()) return { name: "Shell", scope: scope(), count, hint };
    const r = readyTarget();
    if (r) return { name: `debug ${r.pod}/${r.container}`, scope: r.ns || undefined, count, hint };
    const spec = debugSpec();
    const targetName = spec?.mode === "node" ? `node/${spec.node ?? pod()}` : pod();
    return { name: `debug ${targetName}`, scope: spec?.mode === "node" ? undefined : ns() || undefined, count, hint };
  };
  const showBanner = () =>
    isDebug()
      ? readyTarget() !== null && (phase() === "running" || phase() === "ended")
      : phase() === "running" || phase() === "ended";

  return (
    <Frame title={frameTitle()}>
      <Show when={phase() === "disabled"}>
        <Banner level="err">{disabledText()}</Banner>
      </Show>
      <Show when={phase() === "loading" || phase() === "resolving"}>
        <Banner level="info">{isDebug() ? "Starting debug session…" : "Starting shell…"}</Banner>
      </Show>
      <Show when={isDebug() && phase() === "starting"}>
        <DebugStartStatus lines={statusLines()} />
      </Show>
      <Show when={phase() === "stepup"}>
        <Banner level="warn">{isDebug() ? "The debug session needs a recent two-factor verification." : "The shell needs a recent two-factor verification."}</Banner>
      </Show>
      <Show when={phase() === "ended" && !isDebug()}>
        <Banner level="err">
          {endText()}
          {" · press Esc or Enter to go back"}
        </Banner>
      </Show>
      {/* A debug session's end card: what happened first, then what is left behind, then the way back. */}
      <Show when={phase() === "ended" && isDebug()}>
        <div class="shell-end" data-shell-end="" data-level={endLevel()} role={endLevel() === "err" ? "alert" : "status"}>
          <span class="shell-end-ico" aria-hidden="true">
            {endLevel() === "info" ? "✔︎" : endLevel() === "warn" ? "⚠︎" : "✖︎"}
          </span>
          <div class="shell-end-body">
            <div class="shell-end-title">{endText().split("\n")[0]}</div>
            <Show when={endText().includes("\n")}>
              <div class="shell-end-detail">{endText().slice(endText().indexOf("\n") + 1)}</div>
            </Show>
            <Show when={cleanupText()}>
              <div class="shell-end-text">{cleanupText()}</div>
            </Show>
          </div>
          <div class="shell-end-acts">
            <button
              type="button"
              class="btn shell-end-back"
              tabindex="-1"
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => env.back()}
            >
              &lt;Back&gt;
            </button>
            <span class="shell-end-keys">
              <kbd>Esc</kbd> or <kbd>Enter</kbd> to go back
            </span>
          </div>
        </div>
      </Show>
      <Show when={!isDebug() && phase() === "pick"}>
        <Picker
          title={`Containers(${pod()})`}
          items={items()}
          onPick={(c) => {
            const r: Route = { ...props.route, container: c };
            armShell(formatRoute(r));
            env.router.navigate(r, { replace: true });
          }}
          onCancel={() => env.back()}
        />
      </Show>
      <Show when={!isDebug() && phase() === "confirm"}>
        <ConfirmDialog
          title="Shell"
          danger
          confirmLabel="Open shell"
          message={
            <>
              <p>
                Open a shell in namespace <span class="confirm-name">{ns()}</span>, pod <span class="confirm-name">{pod()}</span>, container{" "}
                <span class="confirm-name">{container() || "(default)"}</span>?
              </p>
              <p class="confirm-warn">This view was opened by a link, a reload or the browser history. Continue only if you meant to.</p>
            </>
          }
          onConfirm={() => void begin()}
          onCancel={() => env.back()}
        />
      </Show>
      {/* As k9s: one bar over the terminal naming the pod and the container. */}
      <Show when={showBanner()}>
        <div class="shell-banner" data-shell-banner>
          <Show
            when={isDebug() && readyTarget()}
            fallback={<>{"<<K9w-Shell>>"} Pod: {ns()}/{pod()} | Container: {container() || "(default)"}</>}
          >
            {(r) => (
              <>
                {"<<K9w-Debug>>"} Pod: {r().ns ? `${r().ns}/` : ""}{r().pod} | Container: {r().container}
              </>
            )}
          </Show>
        </div>
        {/* The debug image has its own tools only; the node's live under /host. */}
        <Show when={isDebug() && readyTarget() && debugSpec()?.mode === "node"}>
          <div class="shell-tip" data-shell-tip="node">
            {/* One step a line, so each can be read at a glance. */}
            <span class="shell-tip-line">This shell runs in the debug image, not on the node: the node's filesystem is at /host.</span>{" "}
            <span class="shell-tip-line">
              Run <code>chroot /host</code> to use the node's own tools (systemctl, journalctl, crictl).
            </span>{" "}
            <span class="shell-tip-line">
              On a control-plane node, kubectl needs the admin kubeconfig: <code>kubectl --kubeconfig /etc/kubernetes/admin.conf get nodes</code>.
            </span>{" "}
            <span class="shell-tip-line">
              <code>exit</code> leaves the chroot.
            </span>
          </div>
        </Show>
      </Show>
      <div
        ref={host}
        class="term-host"
        classList={{ ended: phase() === "ended" }}
        aria-label={isDebug() ? frameTitle().name : `Shell in ${scope()}`}
      />
      <div tabindex="-1" class="sr-only" ref={(e) => (frameEl = e)} aria-label={isDebug() ? "debug status" : "shell status"}>
        {endText()} {cleanupText()}
      </div>
    </Frame>
  );
}

/** Progress panel while a debug session starts: completed steps get ✓, the active step gets the braille spinner + elapsed seconds. */
function DebugStartStatus(props: { lines: readonly string[] }): JSX.Element {
  const t0 = Date.now();
  const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
  const [frame, setFrame] = createSignal(reduced ? "…" : spinnerAt(0));
  const [elapsed, setElapsed] = createSignal(0);
  if (!reduced) {
    const spinId = setInterval(() => setFrame(spinnerAt(Date.now() - t0)), SPINNER_MS);
    onCleanup(() => clearInterval(spinId));
  }
  const secId = setInterval(() => setElapsed(Math.floor((Date.now() - t0) / 1000)), 1000);
  onCleanup(() => clearInterval(secId));
  const displayLines = () => (props.lines.length > 0 ? props.lines : ["Starting debug session…"]);
  return (
    <div class="debug-status" role="status" data-debug-status="">
      <Index each={displayLines()}>
        {(line, idx) => {
          const isLast = () => idx === displayLines().length - 1;
          return (
            <div class="debug-status-line" classList={{ "debug-status-line-done": !isLast(), "debug-status-line-active": isLast() }}>
              <Show
                when={isLast()}
                fallback={
                  <span class="debug-status-done" aria-hidden="true">
                    ✓
                  </span>
                }
              >
                <span class="debug-status-spin" data-debug-spin="" aria-hidden="true">
                  {reduced ? "…" : frame()}
                </span>
              </Show>
              <span class="debug-status-text">{line()}</span>
              <Show when={isLast()}>
                <span class="debug-status-elapsed" data-debug-elapsed="">
                  {elapsed()}s
                </span>
              </Show>
            </div>
          );
        }}
      </Index>
      <div class="debug-status-hint" data-debug-hint="">
        This can take a minute the first time the image is pulled to the node (later sessions reuse it). Press Esc or Ctrl+C to cancel.
      </div>
    </div>
  );
}
