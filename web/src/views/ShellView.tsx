// Shell view: xterm.js (lazy chunk) over the binary frame layout (B.4).

import { createEffect, createSignal, on, onCleanup, Show, type JSX } from "solid-js";
import { errorText, getObjectJson, objectPath } from "../api";
import { requestStepUp } from "../auth/stepup";
import { Banner, Frame } from "../components/Frame";
import { Picker, type PickItem } from "../components/Picker";
import { containerRefs, type PodLike } from "../containers";
import { displayKey, keyName, SHELL_EXIT, type Binding } from "../keys";
import { formatRoute, type Route } from "../router";
import type { Term } from "../term/xterm";
import { activeTheme } from "../theme";
import type { StreamFrame } from "../ws/protocol";
import type { StreamHandle } from "../ws/client";
import { useEnv, wireNs } from "./env";

/** Same as k9s: bash when the image has it, sh otherwise. */
export const SHELL_COMMAND = ["/bin/sh", "-c", "command -v bash >/dev/null 2>&1 && exec bash || exec sh"];

type Phase = "disabled" | "resolving" | "pick" | "loading" | "running" | "stepup" | "ended";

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
  onCleanup(() => {
    alive = false;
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
    if (/"\/bin\/sh".*(no such file or directory|executable file not found)/.test(f.message)) {
      return ended("no shell in this container: /bin/sh was not found");
    }
    ended(`session ended: ${f.code ? f.code + " " : ""}${f.message}`);
  }

  function open() {
    if (!term) return;
    term.fit();
    setPhase("running");
    term.term.options.disableStdin = false;
    handle = env.ws.openStream(
      { op: "exec", ns: ns(), pod: pod(), container: container(), command: SHELL_COMMAND, cols: term.term.cols, rows: term.term.rows },
      { onFrame, onData: (b) => term?.term.write(b), onReconnect: () => null },
    );
    term.term.focus();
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
    let raf = 0;
    const ro = new ResizeObserver(() => {
      cancelAnimationFrame(raf);
      raf = requestAnimationFrame(() => term?.fit());
    });
    ro.observe(host);
    onCleanup(() => {
      ro.disconnect();
      cancelAnimationFrame(raf);
    });
    open();
  }

  createEffect(
    on(
      () => formatRoute(props.route),
      () => {
        if (!env.me.features.exec) {
          // A deep link with the shell off: back, with the reason in the status line.
          setPhase("disabled");
          env.flash("shell is disabled on this server (features.exec is false)", "err");
          env.back();
          return;
        }
        setContainer(props.route.container ?? "");
        if (props.route.container) {
          void begin();
          return;
        }
        setPhase("resolving");
        getObjectJson<PodLike>(objectPath({ group: "", version: "v1", resource: "pods" }, ns(), pod()))
          .then(({ object }) => {
            if (!alive) return;
            const refs = containerRefs(object).filter((r) => !r.init);
            if (refs.length <= 1) {
              setContainer(refs[0]?.name ?? "");
              void begin();
              return;
            }
            setItems(refs.map((r) => ({ value: r.name, label: r.name })));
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
          onPick={(c) => env.router.navigate({ ...props.route, container: c }, { replace: true })}
          onCancel={() => env.back()}
        />
      </Show>
      <div ref={host} class="term-host" classList={{ ended: phase() === "ended" }} aria-label={`Shell in ${scope()}`} />
      <div tabindex="-1" class="sr-only" ref={(e) => (frameEl = e)} aria-label="shell status">
        {endText()}
      </div>
    </Frame>
  );
}
