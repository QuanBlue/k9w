// Admin > Clusters, `m`: the short label and colour that tell a cluster apart in the header.

import { createSignal, For, onMount, Show, type JSX } from "solid-js";
import type { AdminCluster } from "../api";
import { LOOK_COLORS, labelProblem, type Look } from "../clusters";
import { isDirty } from "../dirty";
import { Modal, useDiscardGuard } from "./Dialogs";

export function LookDialog(props: {
  cluster: AdminCluster;
  /** Saves; resolves with an error text, or null when it is stored (the caller closes the dialog). */
  onSave: (look: Look) => Promise<string | null>;
  onCancel: () => void;
}): JSX.Element {
  const initial: Look = { label: props.cluster.label ?? "", color: props.cluster.color ?? "" };
  const [label, setLabel] = createSignal(initial.label);
  const [color, setColor] = createSignal(initial.color);
  const [err, setErr] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const guard = useDiscardGuard(() => isDirty(initial, { label: label(), color: color() }), () => props.onCancel());
  let first!: HTMLInputElement;
  onMount(() => first.focus());

  async function save() {
    if (busy()) return;
    const look = { label: label().trim(), color: color() };
    const problem = labelProblem(look.label);
    if (problem) return setErr(problem);
    setBusy(true);
    const msg = await props.onSave(look);
    setBusy(false);
    if (msg) setErr(msg);
  }

  return (
    <>
      <Modal title={`Header label of ${props.cluster.id}`} onCancel={guard.request}>
        <form
          class="auth-form cl-form"
          onSubmit={(e) => {
            e.preventDefault();
            void save();
          }}
        >
          <div class="cl-grid">
            <label for="lk-label">Label</label>
            <div class="cl-ctl">
              <input
                ref={first}
                id="lk-label"
                autocomplete="off"
                spellcheck={false}
                maxlength="16"
                placeholder="PROD"
                value={label()}
                onInput={(e) => {
                  setLabel(e.currentTarget.value);
                  setErr("");
                }}
              />
              <div class="cl-hint">shown next to the cluster name; letters, digits, space, '.', '_' and '-', at most 16</div>
            </div>
            <label for="lk-color">Colour</label>
            <div class="cl-ctl">
              <select id="lk-color" onChange={(e) => setColor(e.currentTarget.value)}>
                <For each={LOOK_COLORS}>
                  {(c) => (
                    <option value={c} selected={c === color()}>
                      {c || "(none)"}
                    </option>
                  )}
                </For>
              </select>
              <div class="cl-hint">the colour of the label in the header, :ctx and :about</div>
            </div>
          </div>
          <Show when={err()}>
            <div class="cl-err" role="alert">
              {err()}
            </div>
          </Show>
          <div class="row">
            <button type="submit" class="btn" disabled={busy()}>
              &lt;OK&gt;
            </button>
            <button type="button" class="btn btn-dim" onClick={() => guard.request()}>
              &lt;Cancel&gt;
            </button>
          </div>
        </form>
      </Modal>
      {guard.dialog()}
    </>
  );
}
