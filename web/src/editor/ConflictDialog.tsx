// Lazy chunk: the editor's "changed meanwhile" dialog. Nothing here writes:
// the person reloads (drops the edits), compares, or keeps editing.

import { createSignal, For, onMount, Show, type JSX } from "solid-js";
import { Modal } from "../components/Dialogs";
import { Hints } from "../components/MenuBox";
import { visible } from "../text/visible";
import { lineDiff, withoutNoise } from "./conflict";

export default function ConflictDialog(props: {
  title: string;
  message: string;
  theirs: string;
  mine: string;
  onReload: () => void;
  onClose: () => void;
}): JSX.Element {
  const [diff, setDiff] = createSignal(false);
  let keep!: HTMLButtonElement;
  onMount(() => keep.focus());
  return (
    <Modal title={props.title} onCancel={props.onClose} danger class={diff() ? "dialog-diff" : ""} foot={<Hints items={[["tab", "next"], ["esc", "keep editing"]]} />}>
      <div class="auth-form">
        <div class="confirm-msg">
          <p>{props.message}.</p>
          <p>Reload shows the object as it is now and drops your edits. While you keep editing, saving stays refused.</p>
        </div>
        <Show when={diff()}>
          <p class="dim">
            <span class="diff-del">- theirs (the object now)</span> <span class="diff-add">+ yours (the editor)</span>
          </p>
          <pre class="conflict diff" tabindex="0" aria-label="differences between theirs and yours">
            <For each={lineDiff(withoutNoise(visible(props.theirs)), withoutNoise(visible(props.mine)))}>
              {(l) => <div classList={{ "diff-del": l.op === "-", "diff-add": l.op === "+", dim: l.op === "…" }}>{l.op === "…" ? "…" : `${l.op} ${l.text}`}</div>}
            </For>
          </pre>
        </Show>
        <div class="row">
          <button type="button" class="btn btn-danger" onClick={() => props.onReload()}>
            {"<Reload>"}
          </button>
          <button type="button" class="btn" aria-pressed={diff()} onClick={() => setDiff(!diff())}>
            {diff() ? "<Hide diff>" : "<Diff>"}
          </button>
          <button ref={keep} type="button" class="btn btn-dim" onClick={() => props.onClose()}>
            {"<Keep editing>"}
          </button>
        </div>
      </div>
    </Modal>
  );
}
