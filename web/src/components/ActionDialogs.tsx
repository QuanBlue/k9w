// The set image and drain dialogs (docs/api.md D.3). Their own chunk, fetched on the first
// i on a workload or shift-r on a node.

import { createSignal, For, Match, onCleanup, onMount, Show, Switch, type JSX } from "solid-js";
import { errorText, getObjectJson } from "../api";
import { withStepUp } from "../auth/stepup";
import { writeErrorText } from "../writes";
import {
  changedImages,
  containersOf,
  DRAIN_DEFAULTS,
  drainFormError,
  imageError,
  planDrain,
  runDrain,
  setImages,
  type Container,
  type DrainForm,
  type DrainPlan,
  type DrainResult,
} from "../workload";
import { LeaveDialog, Modal } from "./Dialogs";
import { Check } from "./Check";
import { Hints } from "./MenuBox";
import { visible } from "../text/visible";
import "./actions.css";

type Flash = (text: string, level?: "warn" | "err") => void;

export interface ActionDialogProps {
  kind: "image" | "drain";
  /** The resource of the list, the object path of the row and how to name it. */
  res: { group: string; resource: string };
  path: string;
  name: string;
  title: string;
  flash: Flash;
  onClose: () => void;
}

export default function ActionDialogs(props: ActionDialogProps): JSX.Element {
  return props.kind === "image" ? <SetImageDialog {...props} /> : <DrainDialog {...props} />;
}

// ---- set image ----

function SetImageDialog(props: ActionDialogProps): JSX.Element {
  // A signal, not a resource: a pending resource would suspend the whole dialog away.
  const [obj, setObj] = createSignal<{ list?: Container[]; error?: string }>();
  getObjectJson(props.path).then(
    ({ object }) => setObj({ list: containersOf(props.res, object) }),
    (e: unknown) => setObj({ error: errorText(e) }),
  );
  const [edits, setEdits] = createSignal<Record<number, string>>({});
  const [asking, setAsking] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  let form: HTMLFormElement | undefined;
  const list = (): Container[] => obj()?.list ?? [];
  const images = () => list().map((c, i) => edits()[i] ?? c.image);
  const changed = () => changedImages(list(), images().map((s) => s.trim()));
  const invalid = () => changed().map((c) => imageError(c.image) && `${c.name}: ${imageError(c.image)}`).find(Boolean) ?? null;
  const valid = () => changed().length > 0 && !invalid();
  const dirty = () => list().some((c, i) => images()[i] !== c.image);
  const request = () => (dirty() ? setAsking(true) : props.onClose());
  const focusForm = () => queueMicrotask(() => queueMicrotask(() => form?.querySelector("input")?.focus()));

  async function apply() {
    if (!valid() || busy()) return;
    const what = changed();
    setBusy(true);
    // The dialog closes first: a step-up opens over the view.
    const { path, title, flash } = props;
    props.onClose();
    try {
      await withStepUp(() => setImages(path, what));
      flash(`set the image of ${what.map((c) => c.name).join(", ")} on ${title}`);
    } catch (e) {
      flash(writeErrorText("set image", e), "err");
    }
  }

  return (
    <>
      <Modal title={`Set image ${props.title}`} class="act-wide" onCancel={request} foot={<Hints items={[["tab", "next"], ["enter", "ok"], ["esc", "cancel"]]} />}>
        <form
          ref={form}
          class="auth-form image-form"
          onSubmit={(e) => {
            e.preventDefault();
            void apply();
          }}
        >
          <Show when={obj()} fallback={<p role="status">Reading the containers…</p>}>
            <Show when={obj()?.error}>{(m) => <p class="confirm-warn">Cannot read {props.title}: {m()}</p>}</Show>
            <For each={list()}>
              {(c, i) => (
                <div class="image-row">
                  <label for={`image-${i()}`}>
                    {c.name}
                    {c.init ? " (init)" : ""}:
                  </label>
                  <input
                    ref={(el) => i() === 0 && queueMicrotask(() => el.focus())}
                    id={`image-${i()}`}
                    autocomplete="off"
                    spellcheck={false}
                    autocapitalize="off"
                    value={edits()[i()] ?? c.image}
                    onInput={(e) => {
                      const v = e.currentTarget.value;
                      setEdits((m) => ({ ...m, [i()]: v }));
                    }}
                  />
                </div>
              )}
            </For>
          </Show>
          <Show when={invalid()}>{(m) => <p class="confirm-warn" role="alert">{m()}</p>}</Show>
          <div class="row">
            <button type="submit" class="btn btn-save" disabled={!valid() || busy()}>
              &lt;OK&gt;
            </button>
            <button type="button" class="btn btn-dim" onClick={request}>
              &lt;Cancel&gt;
            </button>
          </div>
        </form>
      </Modal>
      <Show when={asking()}>
        <LeaveDialog
          title="Unsaved changes"
          message="The new images have not been applied."
          onSave={() => {
            setAsking(false);
            if (valid()) void apply();
            else focusForm();
          }}
          onDiscard={() => props.onClose()}
          onCancel={() => {
            setAsking(false);
            focusForm();
          }}
        />
      </Show>
    </>
  );
}

// ---- drain ----

type Stage = "options" | "planning" | "plan" | "running" | "done";

const podName = (p: { namespace: string; name: string }) => `${p.namespace}/${p.name}`;

function DrainDialog(props: ActionDialogProps): JSX.Element {
  const [stage, setStage] = createSignal<Stage>("options");
  const [f, setF] = createSignal<DrainForm>(DRAIN_DEFAULTS);
  const [plan, setPlan] = createSignal<DrainPlan | null>(null);
  const [results, setResults] = createSignal<Record<string, DrainResult>>({});
  const [summary, setSummary] = createSignal<{ ok: boolean; text: string } | null>(null);
  const [err, setErr] = createSignal<string | null>(null);
  let abort: AbortController | undefined;
  let alive = true;
  onCleanup(() => {
    alive = false;
    if (stage() !== "running") return;
    // Closing the dialog stops the drain.
    abort?.abort();
    props.flash(`drain of ${props.name} stopped: the node stays cordoned`, "warn");
  });
  const pods = (action: string) => plan()?.pods.filter((p) => p.action === action) ?? [];
  const set = <K extends keyof DrainForm>(k: K, v: DrainForm[K]) => setF((x) => ({ ...x, [k]: v }));

  async function preview() {
    if (drainFormError(f())) return;
    setErr(null);
    setStage("planning");
    try {
      const p = await withStepUp(() => planDrain(props.path, f()));
      if (!alive) return;
      setPlan(p);
      setStage("plan");
    } catch (e) {
      if (!alive) return;
      setErr(writeErrorText("drain", e));
      setStage("options");
    }
  }

  async function run() {
    abort = new AbortController();
    setResults({});
    setStage("running");
    try {
      const done = await withStepUp(() =>
        runDrain(props.path, f(), abort!.signal, (l) => {
          if (l.pod) setResults((m) => ({ ...m, [podName(l.pod!)]: l.pod! }));
        }),
      );
      if (!alive) return;
      setResults(Object.fromEntries((done.results ?? []).map((r) => [podName(r), r])));
      setSummary({ ok: !!done.ok, text: visible(done.message ?? "") });
    } catch (e) {
      if (!alive) return;
      setSummary({ ok: false, text: writeErrorText("drain", e) });
    }
    setStage("done");
  }

  const check = (k: "ignoreDaemonSets" | "deleteEmptyDirData" | "force", label: string) => (
    <Check class="act-check" checked={f()[k]} onChange={(v) => set(k, v)}>
      {label}
    </Check>
  );
  const field = (k: "grace" | "timeout", label: string, placeholder = "") => (
    <div class="image-row">
      <label for={`drain-${k}`}>{label}:</label>
      <input
        ref={(el) => k === "grace" && queueMicrotask(() => el.focus())}
        id={`drain-${k}`}
        class="scale-input"
        inputmode="numeric"
        autocomplete="off"
        placeholder={placeholder}
        value={f()[k]}
        onInput={(e) => set(k, e.currentTarget.value.trim())}
      />
    </div>
  );
  /** Focus lands on the safe button of a stage that replaced the form. */
  const focus = (el: HTMLButtonElement) => onMount(() => el.focus());
  const rows = () => pods("evict").map((p) => results()[podName(p)] ?? { namespace: p.namespace, name: p.name, status: "pending" as const });

  return (
    <Modal
      title={`Drain node ${props.name}`}
      class="act-wide"
      danger
      onCancel={props.onClose}
      foot={<Hints items={[["tab", "next"], ["esc", stage() === "running" ? "stop the drain" : stage() === "done" ? "close" : "cancel"]]} />}
    >
      <Switch>
        <Match when={stage() === "options" || stage() === "planning"}>
          <form
            class="auth-form image-form"
            onSubmit={(e) => {
              e.preventDefault();
              if (stage() === "options") void preview();
            }}
          >
            {field("grace", "Grace period (s)", "pod's own")}
            {field("timeout", "Timeout (s)")}
            {check("ignoreDaemonSets", "Ignore DaemonSets")}
            {check("deleteEmptyDirData", "Delete emptyDir data")}
            {check("force", "Force (pods without a controller)")}
            <Show when={drainFormError(f()) ?? err()}>{(m) => <p class="confirm-warn" role="alert">{m()}</p>}</Show>
            <div class="row">
              <button type="submit" class="btn btn-save" disabled={!!drainFormError(f()) || stage() === "planning"}>
                &lt;OK&gt;
              </button>
              <button type="button" class="btn btn-dim" onClick={() => props.onClose()}>
                &lt;Cancel&gt;
              </button>
            </div>
          </form>
        </Match>
        <Match when={stage() === "plan"}>
          {/* The summary stays in view; only the lists of pods scroll. */}
          <div class="confirm-msg">
            <p>
              <Show when={!pods("refuse").length} fallback={<span class="confirm-warn">Nothing will change: {pods("refuse").length} pod(s) stop this drain.</span>}>
                {plan()!.unschedulable ? "The node is cordoned already." : "The node will be cordoned."} {pods("evict").length} pod(s) will be evicted.
              </Show>
            </p>
          </div>
          <div class="drain-pods" tabindex="0" role="group" aria-label="Pods on the node">
            <PodList title="Stops the drain" pods={pods("refuse")} warn />
            <PodList title="Evict" pods={pods("evict")} />
            <PodList title="Left in place" pods={pods("skip")} />
          </div>
          <div class="row">
            <button type="button" class="btn btn-danger" disabled={pods("refuse").length > 0} onClick={() => void run()}>
              &lt;Drain&gt;
            </button>
            <button type="button" class="btn" onClick={() => setStage("options")}>
              &lt;Back&gt;
            </button>
            <button ref={focus} type="button" class="btn btn-dim" onClick={() => props.onClose()}>
              &lt;Cancel&gt;
            </button>
          </div>
        </Match>
        <Match when={stage() === "running" || stage() === "done"}>
          <div class="confirm-msg">
            <Show when={summary()} fallback={<p role="status">Draining… {rows().filter((r) => r.status === "evicted").length} of {rows().length} pods evicted</p>}>
              {(s) => <p classList={{ "confirm-warn": !s().ok }} role="status">{s().text}</p>}
            </Show>
          </div>
          <div class="drain-pods" tabindex="0" role="log" aria-label="Pods being evicted">
            <ul>
              <For each={rows().map(podName)}>
                {(key) => {
                  const r = () => rows().find((x) => podName(x) === key)!;
                  return (
                    <li class={`drain-${r().status}`}>
                      <span>{key}</span> <b>{r().status}</b>
                      <Show when={r().message}> {visible(r().message!)}</Show>
                    </li>
                  );
                }}
              </For>
            </ul>
          </div>
          <div class="row">
            <button ref={focus} type="button" class="btn btn-dim" onClick={() => props.onClose()}>
              &lt;{stage() === "done" ? "Close" : "Stop"}&gt;
            </button>
          </div>
        </Match>
      </Switch>
    </Modal>
  );
}

function PodList(props: { title: string; pods: DrainPlan["pods"]; warn?: boolean }): JSX.Element {
  return (
    <Show when={props.pods.length}>
      <h3 classList={{ "confirm-warn": props.warn }}>
        {props.title} ({props.pods.length})
      </h3>
      <ul>
        <For each={props.pods}>
          {(p) => (
            <li>
              <span>{podName(p)}</span> <span class="act-dim">{visible(p.reason ?? p.owner ?? "")}</span>
            </li>
          )}
        </For>
      </ul>
    </Show>
  );
}
