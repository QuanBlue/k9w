// Dialog to accept a security finding for a bounded number of days (1..180) with a reason.

import { createSignal, onMount, Show, type JSX } from "solid-js";
import { Modal } from "../components/Dialogs";
import { Hints } from "../components/MenuBox";
import { acceptProblem, formatObjectRef, MAX_ACCEPT_DAYS, safeText, type Finding } from "../security";

export interface SecurityAcceptDialogProps {
  finding: Finding;
  busy?: boolean;
  error?: string | null;
  onSubmit: (reason: string, days: number) => void;
  onCancel: () => void;
}

export function SecurityAcceptDialog(props: SecurityAcceptDialogProps): JSX.Element {
  const [reason, setReason] = createSignal("");
  const [days, setDays] = createSignal("30");
  const [touched, setTouched] = createSignal(false);
  let reasonEl!: HTMLTextAreaElement;
  onMount(() => reasonEl?.focus());

  const problem = () => acceptProblem(reason(), days());

  function submit(e: Event) {
    e.preventDefault();
    setTouched(true);
    if (problem() || props.busy) return;
    props.onSubmit(reason().trim(), Number(days().trim()));
  }

  return (
    <Modal
      title="Accept risk"
      class="sec-accept-dlg"
      onCancel={props.onCancel}
      foot={<Hints items={[["enter", "submit"], ["esc", "cancel"]]} />}
    >
      <form class="sec-accept-form" onSubmit={submit} data-sec-accept-form="">
        <p class="sec-text">
          <strong>{safeText(props.finding.title)}</strong>
          <br />
          <span class="sec-meta">{formatObjectRef(props.finding.object)}</span>
        </p>
        <p class="sec-disclaimer">
          Accepted findings leave the active counts and stay listed under Accepted until the end date or until you end the acceptance.
        </p>
        <div class="sec-field">
          <label for="sec-accept-reason">Reason</label>
          <textarea
            ref={reasonEl}
            id="sec-accept-reason"
            rows="3"
            maxlength="500"
            placeholder="Why this risk is accepted (e.g. blocked by external gateway rule)"
            value={reason()}
            onInput={(e) => {
              setReason(e.currentTarget.value);
              setTouched(true);
            }}
          />
        </div>
        <div class="sec-field">
          <label for="sec-accept-days">Days (1 to {MAX_ACCEPT_DAYS})</label>
          <input
            id="sec-accept-days"
            type="number"
            min="1"
            max={MAX_ACCEPT_DAYS}
            inputmode="numeric"
            value={days()}
            onInput={(e) => {
              setDays(e.currentTarget.value);
              setTouched(true);
            }}
          />
        </div>
        <Show when={touched() && problem()}>
          <p class="auth-err" role="alert">
            {problem()}
          </p>
        </Show>
        <Show when={props.error}>
          <p class="auth-err" role="alert">
            {props.error}
          </p>
        </Show>
        <div class="dialog-actions">
          <button type="submit" class="btn btn-save" disabled={!!problem() || !!props.busy}>
            {props.busy ? "<Saving…>" : "<Accept risk>"}
          </button>
          <button type="button" class="btn btn-dim" disabled={!!props.busy} onClick={() => props.onCancel()}>
            &lt;Cancel&gt;
          </button>
        </div>
      </form>
    </Modal>
  );
}
