// The /shell and /debug routes of a pod or node: they no longer hold a terminal. They choose the
// container (a picker when the pod has several), ask first when the address came from a link, a
// reload or the history, then open a new terminal tab (term/sessions.ts) and hand over to the
// terminal area, which keeps every terminal running whatever view is shown.

import { createEffect, createSignal, on, onCleanup, Show, type JSX } from "solid-js";
import { errorText, getObjectJson, objectPath } from "../api";
import { DEFAULT_CLUSTER } from "../cluster";
import { ConfirmDialog } from "../components/Dialogs";
import { Banner, Frame } from "../components/Frame";
import { Picker, type PickItem } from "../components/Picker";
import { containerRefs, type PodLike } from "../containers";
import { TERMINALS_RES } from "../names";
import { CLUSTER_NS, formatRoute, type Route } from "../router";
import { targetOfDebug, terminals, type TermTarget } from "../term/sessions";
import { disabledReason, takeDebug, takeShell } from "../writes";
import { useEnv, wireNs } from "./env";

type Phase = "disabled" | "resolving" | "pick" | "confirm" | "opening";

/** The route of the terminal area. */
export const TERMINALS_ROUTE: Route = { ns: CLUSTER_NS, resource: TERMINALS_RES };

export function ShellView(props: { route: Route }): JSX.Element {
  const env = useEnv();
  const isDebug = () => props.route.view === "debug";
  const [phase, setPhase] = createSignal<Phase>("resolving");
  const [disabledText, setDisabledText] = createSignal("Shell is disabled on this server (features.exec is false). No request was sent. Esc to go back.");
  const [items, setItems] = createSignal<PickItem[]>([]);
  const [container, setContainer] = createSignal(props.route.container ?? "");
  const ns = () => wireNs(props.route.ns);
  const pod = () => props.route.name!;
  const cluster = () => props.route.cluster ?? env.me.clusterId ?? DEFAULT_CLUSTER;
  let alive = true;
  onCleanup(() => (alive = false));

  /** Opens the tab and shows the terminal area in place of this route (Esc then goes where this one would). */
  function launch(t: TermTarget) {
    setPhase("opening");
    const s = terminals().open(t);
    if (!s) return env.back();
    // A deep link has a derived stack (its pods list), so Esc from the area lands there.
    env.router.navigate(TERMINALS_ROUTE, { replace: true });
  }

  function fail(text: string) {
    env.flash(text, "err");
    env.back();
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
          const off = disabledReason(spec.mode === "node" ? "nodeDebug" : "debug", { group: "", resource: spec.mode === "node" ? "nodes" : "pods" }, env.me.features);
          if (off) {
            setPhase("disabled");
            setDisabledText(`${off}. No request was sent. Esc to go back.`);
            env.flash(off, "err");
            env.back();
            return;
          }
          launch(targetOfDebug(cluster(), spec));
          return;
        }
        // A deep link, reload or history step was not armed and asks first.
        const asked = takeShell(path);
        const start = () => (asked ? launch({ cluster: cluster(), mode: "shell", ns: ns(), pod: pod(), container: container() }) : setPhase("confirm"));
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
          .catch((e) => alive && fail(errorText(e)));
      },
    ),
  );

  createEffect(() => {
    env.setView({
      ctxs: ["global", "ended"],
      helpTitle: isDebug() ? "Debug" : "Shell",
      act: (b) => b.action === "escape" && env.back(),
    });
  });

  const scope = () => `${ns() ? ns() + "/" : ""}${pod()}${container() ? ":" + container() : ""}`;
  return (
    <Frame title={{ name: isDebug() ? "Debug" : "Shell", scope: scope(), count: phase() }}>
      <Show when={phase() === "disabled"}>
        <Banner level="err">{disabledText()}</Banner>
      </Show>
      <Show when={phase() === "resolving" || phase() === "opening"}>
        <Banner level="info">{isDebug() ? "Starting debug session…" : "Starting shell…"}</Banner>
      </Show>
      <Show when={!isDebug() && phase() === "pick"}>
        <Picker
          title={`Containers(${pod()})`}
          items={items()}
          onPick={(c) => {
            setContainer(c);
            launch({ cluster: cluster(), mode: "shell", ns: ns(), pod: pod(), container: c });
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
          onConfirm={() => launch({ cluster: cluster(), mode: "shell", ns: ns(), pod: pod(), container: container() })}
          onCancel={() => env.back()}
        />
      </Show>
    </Frame>
  );
}
