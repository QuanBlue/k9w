// The confirm and progress dialog of a bulk action on marked rows. Its own chunk,
// fetched the first time rows are marked and acted on. The rows are written one by
// one through the single-object API; each row says how it went.

import { createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import type { Propagation } from "../api";
import { deleteObject, restartObject, scaleObject, objectAction } from "../api";
import { withStepUp } from "../auth/stepup";
import { confirmWord, namespaceCounts, riskyNamespaces, runBulk, summary, VERBS, type BulkAction, type BulkResult, type BulkRow } from "../bulk";
import { visible } from "../text/visible";
import { Modal } from "./Dialogs";
import { Hints } from "./MenuBox";
import { PropagationField } from "./Propagation";
import "./actions.css";

/** Rows listed in the confirm stage; the rest are counted. */
const LIST_MAX = 100;

export interface BulkDialogProps {
  action: BulkAction;
  rows: readonly BulkRow[];
  res: { group: string; resource: string };
  /** The plural shown in the title: "pods". */
  what: string;
  /** Rows marked that the filter does not show. */
  hidden: number;
  protectedNamespaces?: readonly string[];
  path(row: BulkRow): string;
  /** Rows whose write succeeded, to unmark them. */
  onDone(keys: string[]): void;
  flash: (text: string, level?: "warn" | "err") => void;
  onClose: () => void;
}

type Stage = "confirm" | "running" | "done";

const label = (r: BulkRow) => (r.ns ? `${r.ns}/${r.name}` : r.name);

export default function BulkDialog(props: BulkDialogProps): JSX.Element {
  // The rows are those marked when the dialog opened; the list moving on does not change them.
  const { action, rows, res } = props;
  const verb = VERBS[action];
  const word = confirmWord(action, rows, res, props.protectedNamespaces);
  const risky = riskyNamespaces(rows, res, props.protectedNamespaces);
  const spaces = namespaceCounts(rows, res);
  const [stage, setStage] = createSignal<Stage>("confirm");
  const [typed, setTyped] = createSignal("");
  const [replicas, setReplicas] = createSignal("");
  const [propagation, setPropagation] = createSignal<Propagation>("Background");
  const [results, setResults] = createSignal<Record<string, BulkResult>>({});
  let stop = false;
  let alive = true;
  onCleanup(() => {
    alive = false;
    // Closing the dialog stops the batch after the request on its way.
    if (stage() === "running") {
      stop = true;
      props.flash(`${verb.title.toLowerCase()} stopped; check the list for what was done`, "warn");
    }
  });

  const replicasOk = () => action !== "scale" || (/^\d{1,10}$/.test(replicas()) && Number(replicas()) <= 2 ** 31 - 1);
  const ready = () => replicasOk() && (word === undefined || typed() === word);
  const danger = action === "delete" || action === "kill";

  function request(row: BulkRow, n: number, policy: Propagation): Promise<unknown> {
    const path = props.path(row);
    switch (action) {
      case "delete":
        return deleteObject(path, false, undefined, policy);
      case "kill":
        return deleteObject(path, true);
      case "restart":
        return restartObject(path);
      case "scale":
        return scaleObject(path, n);
      case "cordon":
      case "uncordon":
        return objectAction(action, path);
    }
  }

  async function run() {
    if (!ready() || stage() !== "confirm") return;
    const n = Number(replicas());
    const policy = propagation();
    setStage("running");
    const done: Record<string, BulkResult> = {};
    await runBulk({
      action,
      rows,
      run: (row) => withStepUp(() => request(row, n, policy)),
      stopped: () => stop,
      onResult: (row, r) => {
        done[row.key] = r;
        if (alive) setResults({ ...done });
        if (r.status === "done") props.onDone([row.key]);
      },
    });
    const s = summary(action, Object.values(done));
    if (!alive) return;
    setStage("done");
    props.flash(s.text, s.ok ? undefined : "err");
  }

  const spacesText = () => spaces.map(([ns, n]) => `${ns === "" ? "cluster-scoped" : ns} (${n})`).join(", ");
  const total = () => summary(action, Object.values(results()));
  const finished = () => Object.values(results()).filter((r) => r.status !== "pending" && r.status !== "running").length;
  const focusOn = (el: HTMLElement) => onMount(() => el.focus());
  const heading = `${verb.title} ${rows.length} ${props.what}`;

  return (
    <Modal
      title={heading}
      class="act-wide"
      danger={danger}
      onCancel={props.onClose}
      foot={<Hints items={[["tab", "next"], ["esc", stage() === "running" ? "stop" : stage() === "done" ? "close" : "cancel"]]} />}
    >
      <Show
        when={stage() === "confirm"}
        fallback={
          <>
            <div class="confirm-msg">
              <Show when={stage() === "done"} fallback={<p role="status">Working… {finished()} of {rows.length}</p>}>
                <p role="status" classList={{ "confirm-warn": !total().ok }}>{total().text}</p>
              </Show>
            </div>
            <div class="drain-pods" tabindex="0" role="log" aria-label="Results">
              <ul>
                <For each={rows}>
                  {(row) => {
                    const r = (): BulkResult => results()[row.key] ?? { status: "pending" };
                    return (
                      <li class={`bulk-${r().status}`}>
                        <span>{label(row)}</span> <b>{r().status}</b>
                        <Show when={r().message}> {visible(r().message!)}</Show>
                      </li>
                    );
                  }}
                </For>
              </ul>
            </div>
            <div class="row">
              <button ref={focusOn} type="button" class="btn btn-dim" onClick={() => props.onClose()}>
                &lt;{stage() === "done" ? "Close" : "Stop"}&gt;
              </button>
            </div>
          </>
        }
      >
        <form
          class="auth-form image-form"
          onSubmit={(e) => {
            e.preventDefault();
            void run();
          }}
        >
          <div class="confirm-msg">
            <p>
              {heading} in {spaces.length === 1 && spaces[0]![0] === "" ? "the cluster" : `${spaces.length} namespace(s): ${spacesText()}`}?
            </p>
            <Show when={action === "kill"}>
              <p class="confirm-warn">This force-deletes the pods at once (grace period 0): their containers get no time to shut down.</p>
            </Show>
            <Show when={action === "restart"}>
              <p>Their pods are replaced one by one, as kubectl rollout restart does.</p>
            </Show>
            <Show when={action === "cordon"}>
              <p>No new pods are scheduled on these nodes; the pods they run stay.</p>
            </Show>
            <Show when={risky.length}>
              <p class="confirm-warn">System or protected namespaces: {risky.join(", ")}.</p>
            </Show>
            <Show when={props.hidden}>
              <p class="confirm-warn">{props.hidden} of the marked rows are not shown by the filter.</p>
            </Show>
          </div>
          <div class="drain-pods bulk-list" tabindex="0" role="group" aria-label="Objects">
            <ul>
              <For each={rows.slice(0, LIST_MAX)}>{(row) => <li>{label(row)}</li>}</For>
              <Show when={rows.length > LIST_MAX}>
                <li class="act-dim">and {rows.length - LIST_MAX} more</li>
              </Show>
            </ul>
          </div>
          <Show when={action === "delete"}>
            <PropagationField value={propagation()} onChange={setPropagation} />
          </Show>
          <Show when={action === "scale"}>
            <div class="scale-row">
              <label for="bulk-replicas">Replicas:</label>
              <input
                ref={focusOn}
                id="bulk-replicas"
                class="scale-input"
                inputmode="numeric"
                autocomplete="off"
                value={replicas()}
                onInput={(e) => setReplicas(e.currentTarget.value.trim())}
              />
            </div>
          </Show>
          <Show when={word !== undefined}>
            <label for="bulk-confirm">
              Type <span class="confirm-name">{word}</span> (the number of {props.what}) to confirm
            </label>
            <input
              ref={(el) => action !== "scale" && focusOn(el)}
              id="bulk-confirm"
              autocomplete="off"
              spellcheck={false}
              value={typed()}
              onInput={(e) => setTyped(e.currentTarget.value.trim())}
            />
          </Show>
          <div class="row">
            <button type="submit" class="btn" classList={{ "btn-danger": danger, "btn-save": !danger }} disabled={!ready()}>
              &lt;{verb.title}&gt;
            </button>
            <button ref={(el) => word === undefined && action !== "scale" && focusOn(el)} type="button" class="btn btn-dim" onClick={() => props.onClose()}>
              &lt;Cancel&gt;
            </button>
          </div>
        </form>
      </Show>
    </Modal>
  );
}
