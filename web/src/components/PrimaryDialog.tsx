// Edit the primary cluster (Admin > Clusters): the kubeconfig path and context k9w runs with.
// They are the settings keys `kubeconfig` and `context`; Save hands them to the settings store,
// which shows its usual summary, restarts k9w and asks for the confirmation (or rolls back).
// In a cluster there is no kubeconfig: the dialog only says which identity k9w uses.

import { createSignal, onMount, Show, type JSX } from "solid-js";
import type { SettingInfo } from "../api";
import { CONNECTION_ADMIN_ONLY } from "../access";
import { MANAGED_SETTINGS_TEXT } from "../adminSettings";
import { Modal } from "./Dialogs";
import { InfoTip, suppressFocusTip } from "./InfoTip";

export interface PrimaryValues {
  kubeconfig: string;
  context: string;
}

export function PrimaryDialog(props: {
  kubeconfig: SettingInfo | undefined;
  context: SettingInfo | undefined;
  /** In a cluster the Helm chart owns the settings. */
  managed: boolean;
  /** The caller is not in k9w:super-admin: the connection is read-only. */
  restricted?: boolean;
  onSave: (v: PrimaryValues) => void;
  onCancel: () => void;
}): JSX.Element {
  const [kc, setKc] = createSignal(props.kubeconfig?.value ?? "");
  const [ctx, setCtx] = createSignal(props.context?.value ?? "");
  const [problem, setProblem] = createSignal("");
  let first: HTMLInputElement | undefined;
  let close: HTMLButtonElement | undefined;
  let cancel: HTMLButtonElement | undefined;
  // A disabled field takes no focus: the dialog's keys need it inside.
  onMount(() => suppressFocusTip(() => (props.restricted ? (cancel ?? close) : (first ?? close))?.focus()));

  const from = (s?: SettingInfo) => (s ? `from ${s.source === "default" ? "the default" : s.source === "env" ? "the environment" : s.source === "flag" ? "a flag" : "this page"}` : "");

  return (
    <Modal title="Edit cluster default (primary)" onCancel={props.onCancel}>
      <Show
        when={!props.managed}
        fallback={
          <div class="auth-form cl-form" id="primary-info">
            <p>
              {props.kubeconfig?.value ? (
                <>
                  Connection: kubeconfig <b>{props.kubeconfig.value}</b>
                  {props.context?.value ? (
                    <>
                      , context <b>{props.context.value}</b>
                    </>
                  ) : null}
                  .
                </>
              ) : (
                <>
                  The primary cluster is the one k9w runs in: it uses its <b>in-cluster service account</b>. There is no kubeconfig to edit.
                </>
              )}
            </p>
            <div class="cl-hint">{MANAGED_SETTINGS_TEXT}</div>
            <div class="row">
              <button ref={close} type="button" class="btn btn-dim" onClick={() => props.onCancel()}>
                &lt;Close&gt;
              </button>
            </div>
          </div>
        }
      >
        <form
          class="auth-form cl-form"
          onSubmit={(e) => {
            e.preventDefault();
            if (props.restricted) return;
            const v = { kubeconfig: kc().trim(), context: ctx().trim() };
            if (!v.kubeconfig) return setProblem("the kubeconfig path is required");
            props.onSave(v);
          }}
        >
          <div class="cl-grid">
            <span class="cl-label info-tip-label">
              <label for="pc-kubeconfig">Kubeconfig</label>
              <InfoTip
                id="pc-kubeconfig-help"
                for="pc-kubeconfig"
                label="Info for Kubeconfig"
                text={`path on the machine k9w runs on (${from(props.kubeconfig)}); the identity in it impersonates your users`}
              />
            </span>
            <div class="cl-ctl">
              <input
                ref={first}
                id="pc-kubeconfig"
                disabled={props.restricted}
                autocomplete="off"
                autocapitalize="off"
                spellcheck={false}
                placeholder="~/.kube/config"
                aria-describedby="pc-kubeconfig-help"
                aria-invalid={!!problem()}
                value={kc()}
                onInput={(e) => {
                  setKc(e.currentTarget.value);
                  setProblem("");
                }}
              />
              <Show when={problem()}>
                <div class="cl-err" role="alert">
                  {problem()}
                </div>
              </Show>
            </div>

            <span class="cl-label info-tip-label">
              <label for="pc-context">Context</label>
              <InfoTip
                id="pc-context-help"
                for="pc-context"
                label="Info for Context"
                text={`empty: the kubeconfig's current context (${from(props.context)})`}
              />
            </span>
            <div class="cl-ctl">
              <input
                id="pc-context"
                disabled={props.restricted}
                autocomplete="off"
                autocapitalize="off"
                spellcheck={false}
                placeholder="(current context)"
                aria-describedby="pc-context-help"
                value={ctx()}
                onInput={(e) => setCtx(e.currentTarget.value)}
              />
            </div>
          </div>
          <div class="cl-hint">
            Saving restarts k9w. You then have 60 s to confirm the new connection; if you do not, or k9w cannot reach the cluster, it goes back to the previous one.
          </div>
          <Show when={props.restricted}>
            <div class="cl-hint" role="note" aria-label="Connection for k9w:super-admin only">
              {CONNECTION_ADMIN_ONLY}
            </div>
          </Show>
          <div class="row">
            <button type="submit" class="btn btn-save" disabled={props.restricted} title={props.restricted ? CONNECTION_ADMIN_ONLY : undefined}>
              &lt;Save&gt;
            </button>
            <button ref={cancel} type="button" class="btn btn-dim" onClick={() => props.onCancel()}>
              &lt;Cancel&gt;
            </button>
          </div>
        </form>
      </Show>
    </Modal>
  );
}
