// The RBAC manifest k9w needs on a cluster, as a terminal-style block with copy and download:
// of a stored cluster (its allowed groups), or the generic one when adding a cluster.

import { createSignal, onMount, Show, type JSX } from "solid-js";
import { errorText, getClusterRbacYaml } from "../api";
import { Modal } from "./Dialogs";
import { SHARED_AUDIT_NOTE } from "../clusters";

export function RbacDialog(props: {
  /** The stored cluster the manifest is for; absent: the generic manifest. */
  cluster?: string;
  /** The manifest changed since it was last applied: say so, and offer to record that it was applied. */
  stale?: boolean;
  /** The cluster runs with a shared identity: the manifest explains instead of binding (nothing to record as applied). */
  shared?: boolean;
  /** Records that the manifest was applied (the caller asks for the step-up); resolves true when it is stored. */
  onApplied?: () => Promise<boolean>;
  onCancel: () => void;
  onFlash?: (text: string, kind?: "info" | "warn" | "err") => void;
}): JSX.Element {
  const [text, setText] = createSignal("");
  const [err, setErr] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  let close!: HTMLButtonElement;
  onMount(() => {
    close.focus();
    getClusterRbacYaml(props.cluster).then(setText, (e) => setErr(`cannot read the manifest: ${errorText(e)}`));
  });
  const file = () => (props.cluster ? `k9w-rbac-${props.cluster}.yaml` : "k9w-rbac.yaml");
  const copy = () => {
    navigator.clipboard.writeText(text()).then(
      () => props.onFlash?.("copied the RBAC manifest"),
      () => props.onFlash?.("could not copy: select the text and copy it by hand", "warn"),
    );
  };
  const download = () => {
    const url = URL.createObjectURL(new Blob([text()], { type: "text/yaml" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = file();
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };
  const applied = async () => {
    setBusy(true);
    const ok = await props.onApplied!();
    setBusy(false);
    if (ok) props.onCancel();
  };
  return (
    <Modal title={props.cluster ? `RBAC YAML for ${props.cluster}` : "RBAC YAML"} onCancel={props.onCancel}>
      <div class="rbac">
        <Show
          when={props.shared}
          fallback={
            <p class="cl-hint">
              Apply this to the cluster (<code>kubectl apply -f {file()}</code>) as an admin of it, then use the ServiceAccount token or certificate subject it names. k9w impersonates its users and groups; the cluster's RBAC decides what each may do.
            </p>
          }
        >
          <p class="cl-warn" role="note">
            Shared identity: the kubeconfig of this cluster may not impersonate, so {SHARED_AUDIT_NOTE} Bindings of k9w groups would be pointless here; the manifest says what the kubeconfig would need for more roles.
          </p>
        </Show>
        <Show when={props.stale}>
          <div class="cl-warn" role="alert">
            The RBAC manifest is out of date: the access table changed after the manifest was last applied, so the cluster does not enforce it yet. Copy or download this manifest and run{" "}
            <code>kubectl apply -f {file()}</code> as an admin of the cluster (applying adds and changes bindings but never removes one: delete the bindings of removed entries yourself, they carry the label <code>app.kubernetes.io/managed-by=k9w-access</code>). Then choose Applied.
          </div>
        </Show>
        <Show when={err()}>
          <div class="cl-err" role="alert">
            {err()}
          </div>
        </Show>
        <pre class="rbac-yaml" classList={{ "rbac-short": !!props.stale }} tabindex="0" aria-label="RBAC manifest">
          {text() || (err() ? "" : "loading…")}
        </pre>
        <div class="row">
          <button type="button" class="btn" disabled={!text()} onClick={copy}>
            &lt;Copy&gt;
          </button>
          <button type="button" class="btn" disabled={!text()} onClick={download}>
            &lt;Download&gt;
          </button>
          <Show when={props.stale && props.onApplied}>
            <button type="button" class="btn" disabled={!text() || busy()} title="Record that this manifest is applied on the cluster" onClick={() => void applied()}>
              &lt;Applied&gt;
            </button>
          </Show>
          <button ref={close} type="button" class="btn btn-dim" onClick={() => props.onCancel()}>
            &lt;Close&gt;
          </button>
        </div>
      </div>
    </Modal>
  );
}
