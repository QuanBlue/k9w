// What a part of the app that is its own chunk shows when the chunk cannot be fetched. The
// usual cause is that k9w was updated while this page stayed open, so the old file is gone.
// Without this the failed part stays "open" with nothing on screen and swallows every key.

import { onMount, type Component, type JSX } from "solid-js";
import { Modal } from "./Dialogs";

/** For lazy(): the chunk, or `fallback` in its place when it cannot be fetched. */
export function orElse<P extends object>(load: () => Promise<{ default: Component<P> }>, fallback: Component<P>): () => Promise<{ default: Component<P> }> {
  return () => load().catch(() => ({ default: fallback }));
}

export const chunkText = (what: string): string =>
  `Cannot load ${what}. k9w was probably updated after this page was opened, or the server cannot be reached. Reload the page to get the current version.`;

export const reloadPage = (): void => location.reload();

export function ChunkFailedDialog(props: { what: string; onClose: () => void }): JSX.Element {
  let reload!: HTMLButtonElement;
  onMount(() => reload.focus());
  return (
    <Modal title="Reload the page" onCancel={props.onClose}>
      <div class="confirm-msg">
        <p>{chunkText(props.what)}</p>
      </div>
      <div class="row">
        <button ref={reload} type="button" class="btn" onClick={reloadPage}>
          &lt;Reload&gt;
        </button>
        <button type="button" class="btn btn-dim" onClick={() => props.onClose()}>
          &lt;Close&gt;
        </button>
      </div>
    </Modal>
  );
}
