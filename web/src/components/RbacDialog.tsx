// The RBAC manifest k9w needs on a cluster, as a terminal-style block with copy and download:
// of a stored cluster (its allowed groups), or the generic one when adding a cluster.

import { createSignal, onMount, Show, type JSX } from "solid-js";
import { errorText, getClusterRbacYaml } from "../api";
import { Modal } from "./Dialogs";

export function RbacDialog(props: {
  /** The stored cluster the manifest is for; absent: the generic manifest. */
  cluster?: string;
  onCancel: () => void;
  onFlash?: (text: string, kind?: "info" | "warn" | "err") => void;
}): JSX.Element {
  const [text, setText] = createSignal("");
  const [err, setErr] = createSignal("");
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
  return (
    <Modal title={props.cluster ? `RBAC YAML for ${props.cluster}` : "RBAC YAML"} onCancel={props.onCancel}>
      <div class="rbac">
        <p class="cl-hint">
          Apply this to the cluster (<code>kubectl apply -f {file()}</code>) as an admin of it, then use the ServiceAccount token or certificate subject it names. k9w impersonates its users and groups; the cluster's RBAC decides what each may do.
        </p>
        <Show when={err()}>
          <div class="cl-err" role="alert">
            {err()}
          </div>
        </Show>
        <pre class="rbac-yaml" tabindex="0" aria-label="RBAC manifest">
          {text() || (err() ? "" : "loading…")}
        </pre>
        <div class="row">
          <button type="button" class="btn" disabled={!text()} onClick={copy}>
            &lt;Copy&gt;
          </button>
          <button type="button" class="btn" disabled={!text()} onClick={download}>
            &lt;Download&gt;
          </button>
          <button ref={close} type="button" class="btn btn-dim" onClick={() => props.onCancel()}>
            &lt;Close&gt;
          </button>
        </div>
      </div>
    </Modal>
  );
}
