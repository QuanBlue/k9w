// Shell view: xterm.js (lazy chunk) over the binary frame layout (B.4).

import { createEffect, createSignal, on, onCleanup, Show, type JSX } from "solid-js";
import { errorText, getObjectJson, objectPath } from "../api";
import { requestStepUp } from "../auth/stepup";
import { ConfirmDialog } from "../components/Dialogs";
import { Banner, Frame } from "../components/Frame";
import { shellErrorText } from "../ws/errors";
import { Picker, type PickItem } from "../components/Picker";
import { containerRefs, type PodLike } from "../containers";
import { displayKey, keyName, SHELL_EXIT, type Binding } from "../keys";
import { formatRoute, type Route } from "../router";
import type { Term } from "../term/xterm";
import { activeTheme } from "../theme";
import type { StreamFrame } from "../ws/protocol";
import type { StreamHandle } from "../ws/client";
import { armShell, takeShell } from "../writes";
import { useEnv, wireNs } from "./env";

/** Same as k9s: bash when the image has it, sh otherwise. */
export const SHELL_COMMAND = ["/bin/sh", "-c", "command -v bash >/dev/null 2>&1 && exec bash || exec sh"];

type Phase = "disabled" | "resolving" | "pick" | "confirm" | "loading" | "running" | "stepup" | "ended";

export function ShellView(props: { route: Route }): JSX.Element {
  const env = useEnv();
  let host!: HTMLDivElement;
  let frameEl: HTMLElement | undefined;
  const [phase, setPhase] = createSignal<Phase>("resolving");
  const [endText, setEndText] = createSignal("");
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

  function ended(text: string, code?: number) {
    handle = undefined;
    setEndText(text);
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

  function onFrame(f: StreamFrame) {
    if (!alive) return;
    // The shell exited (exit, Ctrl-d), whatever its status: go straight back,
    // like k9s. A non-zero status is usually the last command's (e.g. 130
    // after Ctrl-c), not a failure of the session.
    if (f.t === "exit") {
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
        else ended("shell needs a recent two-factor verification (step-up cancelled)");
      });
      return;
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
    setPhase("running");
    t.term.options.disableStdin = false;
    handle = env.ws.openStream(
      { op: "exec", ns: ns(), pod: pod(), container: container(), command: SHELL_COMMAND, cols: t.term.cols, rows: t.term.rows },
      { onFrame, onData: (b) => term?.term.write(b), onReconnect: () => null },
    );
    t.term.focus();
  }

  async function begin() {
    setPhase("loading");
    let mod: typeof import("../term/xterm");
    try {
      mod = await import("../term/xterm");
    } catch (e) {
      return ended(`cannot load the terminal: ${errorText(e)}`);
    }
    if (!alive) return;
    term = mod.createTerm(host);
    const t = term.term;
    // The exit chord never reaches the container (keydown, keypress and keyup).
    t.attachCustomKeyEventHandler((e) => {
      if (keyName(e) !== SHELL_EXIT) return true;
      e.preventDefault();
      if (e.type === "keydown") env.back();
      return false;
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
        // A deep link, reload or history step was not armed and asks first.
        const asked = takeShell(path);
        const start = () => (asked ? void begin() : setPhase("confirm"));
        if (!env.me.features.exec) {
          // A deep link with the shell off: back, with the reason in the status line.
          setPhase("disabled");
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

  // Live theme switch while the terminal is open.
  createEffect(on(activeTheme, () => term?.retheme(), { defer: true }));

  function act(b: Binding) {
    if (b.action === "leave") return env.back();
    if (b.action !== "escape") return;
    // Focus is outside the terminal (a mouse click): Esc brings it back rather than leaving.
    if (phase() === "running" && term) return term.term.focus();
    env.back();
  }
  createEffect(() => {
    const p = phase();
    env.setView({
      ctxs: p === "ended" || p === "disabled" ? ["global", "ended"] : ["global", "shell"],
      helpTitle: "Shell",
      act,
    });
    if (p === "disabled") queueMicrotask(() => frameEl?.focus({ preventScroll: true }));
  });

  const scope = () => `${ns() ? ns() + "/" : ""}${pod()}${container() ? ":" + container() : ""}`;

  return (
    <Frame title={{ name: "Shell", scope: scope(), count: phase() === "running" ? "live" : phase(), hint: phase() === "ended" || phase() === "disabled" ? undefined : `<${displayKey(SHELL_EXIT)}> close` }}>
      <Show when={phase() === "disabled"}>
        <Banner level="err">Shell is disabled on this server (features.exec is false). No request was sent. Esc to go back.</Banner>
      </Show>
      <Show when={phase() === "loading" || phase() === "resolving"}>
        <Banner level="info">Starting shell…</Banner>
      </Show>
      <Show when={phase() === "stepup"}>
        <Banner level="warn">The shell needs a recent two-factor verification.</Banner>
      </Show>
      <Show when={phase() === "ended"}>
        <Banner level="err">{endText()} · press Esc or Enter to go back</Banner>
      </Show>
      <Show when={phase() === "pick"}>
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
      <Show when={phase() === "confirm"}>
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
      <Show when={phase() === "running" || phase() === "ended"}>
        <div class="shell-banner" data-shell-banner>
          {"<<K9w-Shell>>"} Pod: {ns()}/{pod()} | Container: {container() || "(default)"}
        </div>
      </Show>
      <div ref={host} class="term-host" classList={{ ended: phase() === "ended" }} aria-label={`Shell in ${scope()}`} />
      <div tabindex="-1" class="sr-only" ref={(e) => (frameEl = e)} aria-label="shell status">
        {endText()}
      </div>
    </Frame>
  );
}
