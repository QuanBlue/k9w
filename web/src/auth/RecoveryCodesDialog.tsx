// Shared one-time recovery-code dialog used when enrolling a first passkey (PasskeysPanel)
// and when generating fresh recovery codes (Profile > Security). Codes are held only in
// component memory, never written to storage/URL/logs, and closing before ticking "saved"
// asks for confirmation so codes are never lost silently.

import { createSignal, For, onMount, Show, type JSX } from "solid-js";
import { ConfirmDialog, Modal } from "../components/Dialogs";

export interface RecoveryCodesDialogProps {
  codes: readonly string[];
  hint?: string;
  onClose: () => void;
}

export function RecoveryCodesDialog(props: RecoveryCodesDialogProps): JSX.Element {
  let copyBtn!: HTMLButtonElement;
  let listEl: HTMLUListElement | undefined;
  const [saved, setSaved] = createSignal(false);
  const [copied, setCopied] = createSignal(false);
  const [copyNote, setCopyNote] = createSignal("");
  const [confirmLeave, setConfirmLeave] = createSignal(false);

  onMount(() => copyBtn.focus());

  function copyCodes() {
    const text = props.codes.join("\n");
    if (navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(text).then(
        () => {
          setCopied(true);
          setCopyNote("");
        },
        () => {
          selectList();
        },
      );
      return;
    }
    selectList();
  }

  function selectList() {
    setCopied(false);
    try {
      if (listEl && typeof document.createRange === "function" && typeof getSelection === "function") {
        const r = document.createRange();
        r.selectNodeContents(listEl);
        const s = getSelection();
        s?.removeAllRanges();
        s?.addRange(r);
        setCopyNote("Selected: press Ctrl-c to copy.");
      }
    } catch {
      // clipboard and selection unavailable
    }
  }

  function requestClose() {
    if (saved()) {
      props.onClose();
      return;
    }
    setConfirmLeave(true);
  }

  return (
    <>
      <Modal title="Save your recovery codes" onCancel={requestClose}>
        <div class="auth-form acct-form">
          <p class="acct-hint">
            {props.hint ?? "Each code signs you in once if you lose your second factor. They are shown only now."}
          </p>
          <ul ref={listEl} class="codes" aria-label="Recovery codes">
            <For each={props.codes}>{(c) => <li>{c}</li>}</For>
          </ul>
          <Show when={copyNote()}>
            <div class="auth-notice" role="status">
              {copyNote()}
            </div>
          </Show>
          <label class="check">
            <input type="checkbox" checked={saved()} onChange={(e) => setSaved(e.currentTarget.checked)} />
            <span>I have saved these recovery codes</span>
          </label>
          <div class="row">
            <button ref={copyBtn} type="button" class="btn" onClick={copyCodes}>
              {copied() ? "<Copied>" : "<Copy codes>"}
            </button>
            <button type="button" class="btn btn-save" disabled={!saved()} onClick={() => props.onClose()}>
              &lt;Done&gt;
            </button>
          </div>
        </div>
      </Modal>
      <Show when={confirmLeave()}>
        <ConfirmDialog
          title="Close without saving?"
          message={<p>These recovery codes are shown only now and will not be shown again. Close anyway?</p>}
          confirmLabel="Close anyway"
          danger
          onCancel={() => {
            setConfirmLeave(false);
            queueMicrotask(() => copyBtn?.focus?.({ preventScroll: true }));
          }}
          onConfirm={() => {
            setConfirmLeave(false);
            props.onClose();
          }}
        />
      </Show>
    </>
  );
}
