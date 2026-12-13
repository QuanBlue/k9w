// Add or edit a cluster (Admin > Clusters): id and name (who may use it is the access table, set from the row) and the
// credentials in one of three forms: a pasted kubeconfig (its context chosen from a list read
// out of the paste), a token, or a client certificate. On an edit the credential fields are
// empty and mean "keep what is stored". Test runs the connection test without saving; Save
// answers with per-field errors, or with the failed test when the cluster is unreachable.

import { createEffect, createMemo, createSignal, For, on, onMount, Show, type JSX } from "solid-js";
import { errorText, type AdminCluster, type ClusterTest } from "../api";
import { ceilingText, emptyForm, formOf, formProblems, LOOK_COLORS, SHARED_IDENTITY, splitFieldError, type AuthMode, type ClusterForm, type FormField } from "../clusters";
import { CONNECTION_ADMIN_ONLY } from "../access";
import { parseKubeconfig } from "../kubeconfig";
import { isDirty } from "../dirty";
import { Modal, useDiscardGuard } from "./Dialogs";
import { InfoTip, suppressFocusTip } from "./InfoTip";
import { Select } from "./Select";

/** What a save that did not happen leaves for the dialog to show. */
export interface SaveFailure {
  field?: FormField | null;
  text: string;
  /** The connection test of a 502 cluster_unreachable. */
  test?: ClusterTest;
}

const MODES: { id: AuthMode; label: string; note: string }[] = [
  { id: "kubeconfig", label: "kubeconfig", note: "paste a kubeconfig; its chosen context is used" },
  { id: "token", label: "token", note: "API server URL, CA and a bearer token" },
  { id: "clientCert", label: "client certificate", note: "API server URL, CA, certificate and key" },
];

const KEEP = "unchanged, leave empty to keep";

export function ClusterDialog(props: {
  /** The cluster being edited; absent: add one. */
  cluster?: AdminCluster;
  /** The caller is not in k9w:super-admin: on an edit only the name can change. */
  restricted?: boolean;
  /** Runs the connection test with the form's credentials. Throws the API error. */
  onTest: (f: ClusterForm) => Promise<ClusterTest>;
  /** Saves; null when it is done (the caller closes the dialog). */
  onSave: (f: ClusterForm, force: boolean) => Promise<SaveFailure | null>;
  onCancel: () => void;
  /** Opens the RBAC manifest to apply on the cluster. */
  onRbac?: () => void;
}): JSX.Element {
  const edit = !!props.cluster;
  const [f, setF] = createSignal<ClusterForm>(props.cluster ? formOf(props.cluster) : emptyForm());
  const [errs, setErrs] = createSignal<Partial<Record<FormField, string>>>({});
  // Typing in a field takes back its error: it was about the old text.
  const set = <K extends keyof ClusterForm>(k: K, v: ClusterForm[K]) => {
    setF((x) => ({ ...x, [k]: v }));
    if (errs()[k as FormField]) setErrs((e) => ({ ...e, [k]: undefined }));
  };
  const [general, setGeneral] = createSignal("");
  const [test, setTest] = createSignal<ClusterTest | null>(null);
  const [unreachable, setUnreachable] = createSignal(false);
  const [busy, setBusy] = createSignal<"" | "test" | "save">("");
  const [editCreds, setEditCreds] = createSignal<Record<string, boolean>>({});
  const credStored = (k: "kubeconfig" | "token" | "clientCert" | "clientKey") =>
    edit &&
    (k === "kubeconfig"
      ? !!props.cluster?.fromKubeconfig
      : k === "token"
        ? !props.cluster?.fromKubeconfig && props.cluster?.authKind === "token"
        : !props.cluster?.fromKubeconfig && props.cluster?.authKind === "clientCert");
  let first!: HTMLInputElement;
  onMount(() => suppressFocusTip(() => first.focus()));
  // Esc, the backdrop and Cancel ask first when the form differs from what it opened with.
  const initial = f();
  const guard = useDiscardGuard(() => isDirty(initial, f()), () => props.onCancel());

  /** The contexts of the pasted kubeconfig; null when it cannot be read (the user types the name). */
  const info = createMemo(() => parseKubeconfig(f().kubeconfig));
  const contexts = () => info()?.contexts ?? [];
  // A new paste picks its current context unless the chosen one is still in it.
  createEffect(
    on(info, (i) => {
      if (!i || i.contexts.length === 0) return;
      if (!i.contexts.includes(f().context)) set("context", i.current && i.contexts.includes(i.current) ? i.current : i.contexts[0]!);
    }),
  );

  function clearOutcome() {
    setErrs({});
    setGeneral("");
    setTest(null);
    setUnreachable(false);
  }

  /** The problems the form has before it is sent. `connection` leaves out the ones a test does not need. */
  function problems(connection: boolean): boolean {
    const p = formProblems(f(), edit, props.cluster);
    if (connection) {
      delete p.id;
      delete p.displayName;
      delete p.label;
    }
    setErrs(p);
    return Object.keys(p).length > 0;
  }

  async function runTest() {
    if (busy()) return;
    clearOutcome();
    if (problems(true)) return;
    setBusy("test");
    try {
      setTest(await props.onTest(f()));
    } catch (e) {
      showError(e);
    }
    setBusy("");
  }

  function showError(e: unknown) {
    const msg = errorText(e).replace(/^\d+ /, "");
    const s = splitFieldError(msg);
    if (s.field) setErrs({ [s.field]: s.text });
    else setGeneral(msg);
  }

  async function save() {
    if (busy()) return;
    clearOutcome();
    if (problems(false)) return;
    setBusy("save");
    const fail = await props.onSave(f(), false);
    setBusy("");
    if (!fail) return;
    if (fail.test) {
      setTest(fail.test);
      setUnreachable(true);
    }
    if (fail.field) setErrs({ [fail.field]: fail.text });
    else setGeneral(fail.text);
  }

  const Err = (p: { field: FormField }): JSX.Element => (
    <Show when={errs()[p.field]}>
      <div class="cl-err" id={`cl-err-${p.field}`} role="alert">
        {errs()[p.field]}
      </div>
    </Show>
  );
  const bad = (field: FormField) => !!errs()[field];

  return (
    <>
    <Modal title={edit ? `Edit cluster ${props.cluster!.id}` : "Add cluster"} onCancel={guard.request} danger={f().insecure}>
      <form
        class="auth-form cl-form"
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        <div class="cl-grid">
          <span class="cl-label info-tip-label">
            <label for="cl-id">ID</label>
            <InfoTip
              id="cl-id-help"
              for="cl-id"
              label="Info for ID"
              text={edit ? "the id cannot be changed" : "a-z, 0-9 and '-', at most 40; it is the /c/<id>/ of the address"}
            />
          </span>
          <div class="cl-ctl">
            <input
              ref={first}
              id="cl-id"
              autocomplete="off"
              autocapitalize="off"
              spellcheck={false}
              maxlength="40"
              disabled={edit}
              aria-describedby="cl-id-help"
              aria-invalid={bad("id")}
              placeholder="prod"
              value={f().id}
              onInput={(e) => set("id", e.currentTarget.value.trim().toLowerCase())}
            />
            <Err field="id" />
          </div>

          <label for="cl-name">Name</label>
          <div class="cl-ctl">
            <input
              id="cl-name"
              autocomplete="off"
              spellcheck={false}
              maxlength="64"
              aria-invalid={bad("displayName")}
              placeholder={f().id || "Production"}
              value={f().displayName}
              onInput={(e) => set("displayName", e.currentTarget.value)}
            />
            <Err field="displayName" />
          </div>

          <span class="cl-label info-tip-label">
            <label for="cl-look-label">Label</label>
            <InfoTip
              id="cl-look-label-help"
              for="cl-look-label"
              label="Info for Label"
              text="optional; shown by the cluster name in the header and in :ctx"
            />
          </span>
          <div class="cl-ctl">
            <input
              id="cl-look-label"
              autocomplete="off"
              spellcheck={false}
              maxlength="16"
              aria-describedby="cl-look-label-help"
              aria-invalid={bad("label")}
              placeholder="PROD"
              value={f().label}
              onInput={(e) => set("label", e.currentTarget.value)}
            />
            <Err field="label" />
          </div>

          <label for="cl-look-color">Colour</label>
          <div class="cl-ctl">
            <Select id="cl-look-color" aria-invalid={bad("color")} value={f().color} options={LOOK_COLORS.map((c) => ({ value: c, label: c || "(none)" }))} onChange={(v) => set("color", v)} />
            <Err field="color" />
          </div>

          <span class="cl-label info-tip-label">
            Access
            <InfoTip
              label="Info for Access"
              text={edit ? "who may use this cluster is set with the access action (x) of its row" : "a new cluster is open to administrators only: set who may use it with the access action (x) after adding it"}
            />
          </span>
          <div class="cl-ctl">
            <span class="cl-hint">{edit ? "configured with the access action (x)" : "administrators only until configured (x)"}</span>
          </div>

          {/* Everything the cluster is connected with: off as one for a k9w cluster admin. */}
          <fieldset class="cl-conn" disabled={props.restricted} title={props.restricted ? CONNECTION_ADMIN_ONLY : undefined}>
          <span class="cl-label info-tip-label" id="cl-auth-label">
            Credentials
            <InfoTip
              label="Info for Credentials"
              text={
                edit
                  ? `${MODES.find((m) => m.id === f().mode)!.note}. Credentials are never shown: leave a field empty to keep the stored one, unless you change the server, the CA or the TLS check: then enter the credential again.`
                  : MODES.find((m) => m.id === f().mode)!.note
              }
            />
          </span>
          <div class="cl-ctl">
            <div class="cl-modes" role="radiogroup" aria-labelledby="cl-auth-label">
              <For each={MODES}>
                {(m) => (
                  <label class="check" title={m.note}>
                    <input
                      type="radio"
                      name="cl-mode"
                      checked={f().mode === m.id}
                      onChange={() => {
                        set("mode", m.id);
                        setEditCreds({});
                        clearOutcome();
                      }}
                    />
                    <span class="acct-group">{m.label}</span>
                  </label>
                )}
              </For>
            </div>
            <Err field="auth" />
          </div>

          <Show when={f().mode === "kubeconfig"}>
            <label for="cl-kc">Kubeconfig</label>
            <div class="cl-ctl">
              <Show
                when={!credStored("kubeconfig") || editCreds().kubeconfig || f().kubeconfig !== "" || bad("kubeconfig")}
                fallback={
                  <div class="sec-masked-row">
                    <span class="sec-masked" aria-label="kubeconfig is stored">
                      ••••••••••••
                    </span>
                    <button
                      type="button"
                      class="btn sec-masked-edit"
                      aria-label="edit kubeconfig"
                      onClick={() => setEditCreds((p) => ({ ...p, kubeconfig: true }))}
                    >
                      &lt;Edit&gt;
                    </button>
                  </div>
                }
              >
                <div class={credStored("kubeconfig") ? "sec-masked-editor" : undefined}>
                  <textarea
                    id="cl-kc"
                    class="cl-area cl-area-kc"
                    rows="7"
                    spellcheck={false}
                    autocomplete="off"
                    aria-invalid={bad("kubeconfig")}
                    placeholder={edit ? KEEP : "apiVersion: v1\nkind: Config\nclusters: ..."}
                    value={f().kubeconfig}
                    onInput={(e) => set("kubeconfig", e.currentTarget.value)}
                  />
                  <Show when={credStored("kubeconfig")}>
                    <button
                      type="button"
                      class="btn btn-dim sec-masked-cancel"
                      aria-label="cancel editing kubeconfig"
                      onClick={() => {
                        set("kubeconfig", "");
                        setEditCreds((p) => ({ ...p, kubeconfig: false }));
                      }}
                    >
                      &lt;Cancel&gt;
                    </button>
                  </Show>
                </div>
              </Show>
              <Err field="kubeconfig" />
            </div>
            <label for="cl-ctx">Context</label>
            <div class="cl-ctl">
              <Show
                when={contexts().length > 0}
                fallback={
                  <input
                    id="cl-ctx"
                    autocomplete="off"
                    autocapitalize="off"
                    spellcheck={false}
                    aria-invalid={bad("context")}
                    placeholder="empty: the file's current-context"
                    value={f().context}
                    onInput={(e) => set("context", e.currentTarget.value.trim())}
                  />
                }
              >
                <Select
                  id="cl-ctx"
                  aria-invalid={bad("context")}
                  value={f().context}
                  options={contexts().map((c) => ({ value: c, label: c === info()?.current ? `${c} (current)` : c }))}
                  onChange={(v) => set("context", v)}
                />
              </Show>
              <Show when={!bad("context")}>
                <div class="cl-hint">
                  {contexts().length > 0
                    ? `${contexts().length} context${contexts().length === 1 ? "" : "s"} in the paste; its cluster and user are used`
                    : f().kubeconfig.trim() !== "" && info() === null
                      ? "the paste could not be read here; type the context name (the server checks it)"
                      : "filled from the paste; or type a name"}
                </div>
              </Show>
              <Err field="context" />
            </div>
          </Show>

          <Show when={f().mode !== "kubeconfig"}>
            <label for="cl-server">Server</label>
            <div class="cl-ctl">
              <input
                id="cl-server"
                autocomplete="off"
                autocapitalize="off"
                spellcheck={false}
                aria-invalid={bad("server")}
                placeholder="https://k8s.example.com:6443"
                value={f().server}
                onInput={(e) => set("server", e.currentTarget.value.trim())}
              />
              <Err field="server" />
            </div>
            <label for="cl-ca">CA</label>
            <div class="cl-ctl">
              <textarea
                id="cl-ca"
                class="cl-area"
                rows="3"
                spellcheck={false}
                autocomplete="off"
                aria-invalid={bad("caData")}
                placeholder={edit ? KEEP : "-----BEGIN CERTIFICATE-----  (PEM; empty: the system roots)"}
                value={f().caData}
                onInput={(e) => set("caData", e.currentTarget.value)}
              />
              <Err field="caData" />
            </div>
          </Show>

          <Show when={f().mode === "token"}>
            <label for="cl-token">Token</label>
            <div class="cl-ctl">
              <Show
                when={!credStored("token") || editCreds().token || f().token !== "" || bad("token")}
                fallback={
                  <div class="sec-masked-row">
                    <span class="sec-masked" aria-label="token is stored">
                      ••••••••••••
                    </span>
                    <button
                      type="button"
                      class="btn sec-masked-edit"
                      aria-label="edit token"
                      onClick={() => setEditCreds((p) => ({ ...p, token: true }))}
                    >
                      &lt;Edit&gt;
                    </button>
                  </div>
                }
              >
                <div class={credStored("token") ? "sec-masked-editor" : undefined}>
                  <input
                    id="cl-token"
                    type="password"
                    autocomplete="new-password"
                    autocapitalize="off"
                    spellcheck={false}
                    aria-invalid={bad("token")}
                    placeholder={edit ? KEEP : "a bearer token that may impersonate users and groups"}
                    value={f().token}
                    onInput={(e) => set("token", e.currentTarget.value)}
                  />
                  <Show when={credStored("token")}>
                    <button
                      type="button"
                      class="btn btn-dim sec-masked-cancel"
                      aria-label="cancel editing token"
                      onClick={() => {
                        set("token", "");
                        setEditCreds((p) => ({ ...p, token: false }));
                      }}
                    >
                      &lt;Cancel&gt;
                    </button>
                  </Show>
                </div>
              </Show>
              <Err field="token" />
            </div>
          </Show>

          <Show when={f().mode === "clientCert"}>
            <label for="cl-cert">Certificate</label>
            <div class="cl-ctl">
              <Show
                when={!credStored("clientCert") || editCreds().clientCert || f().clientCert !== "" || bad("clientCert")}
                fallback={
                  <div class="sec-masked-row">
                    <span class="sec-masked" aria-label="certificate is stored">
                      ••••••••••••
                    </span>
                    <button
                      type="button"
                      class="btn sec-masked-edit"
                      aria-label="edit certificate"
                      onClick={() => setEditCreds((p) => ({ ...p, clientCert: true }))}
                    >
                      &lt;Edit&gt;
                    </button>
                  </div>
                }
              >
                <div class={credStored("clientCert") ? "sec-masked-editor" : undefined}>
                  <textarea
                    id="cl-cert"
                    class="cl-area"
                    rows="3"
                    spellcheck={false}
                    autocomplete="off"
                    aria-invalid={bad("clientCert")}
                    placeholder={edit ? KEEP : "-----BEGIN CERTIFICATE-----"}
                    value={f().clientCert}
                    onInput={(e) => set("clientCert", e.currentTarget.value)}
                  />
                  <Show when={credStored("clientCert")}>
                    <button
                      type="button"
                      class="btn btn-dim sec-masked-cancel"
                      aria-label="cancel editing certificate"
                      onClick={() => {
                        set("clientCert", "");
                        setEditCreds((p) => ({ ...p, clientCert: false }));
                      }}
                    >
                      &lt;Cancel&gt;
                    </button>
                  </Show>
                </div>
              </Show>
              <Err field="clientCert" />
            </div>
            <label for="cl-key">Key</label>
            <div class="cl-ctl">
              <Show
                when={!credStored("clientKey") || editCreds().clientKey || f().clientKey !== "" || bad("clientKey")}
                fallback={
                  <div class="sec-masked-row">
                    <span class="sec-masked" aria-label="key is stored">
                      ••••••••••••
                    </span>
                    <button
                      type="button"
                      class="btn sec-masked-edit"
                      aria-label="edit key"
                      onClick={() => setEditCreds((p) => ({ ...p, clientKey: true }))}
                    >
                      &lt;Edit&gt;
                    </button>
                  </div>
                }
              >
                <div class={credStored("clientKey") ? "sec-masked-editor" : undefined}>
                  <textarea
                    id="cl-key"
                    class="cl-area"
                    rows="3"
                    spellcheck={false}
                    autocomplete="off"
                    aria-invalid={bad("clientKey")}
                    placeholder={edit ? KEEP : "-----BEGIN PRIVATE KEY-----"}
                    value={f().clientKey}
                    onInput={(e) => set("clientKey", e.currentTarget.value)}
                  />
                  <Show when={credStored("clientKey")}>
                    <button
                      type="button"
                      class="btn btn-dim sec-masked-cancel"
                      aria-label="cancel editing key"
                      onClick={() => {
                        set("clientKey", "");
                        setEditCreds((p) => ({ ...p, clientKey: false }));
                      }}
                    >
                      &lt;Cancel&gt;
                    </button>
                  </Show>
                </div>
              </Show>
              <Err field="clientKey" />
            </div>
          </Show>

          <span class="cl-label">TLS</span>
          <div class="cl-ctl">
            <span class="info-tip-check">
              <label class="check">
                <input
                  id="cl-insecure"
                  type="checkbox"
                  aria-describedby="cl-insecure-help"
                  checked={f().insecure}
                  onChange={(e) => set("insecure", e.currentTarget.checked)}
                />
                <span class="acct-group">insecure</span>
              </label>
              <InfoTip
                id="cl-insecure-help"
                for="cl-insecure"
                label="Info for insecure TLS"
                text="accept an http:// server, or skip TLS verification"
              />
            </span>
            <Show when={f().insecure}>
              <div class="cl-warn" role="alert">
                Warning: traffic and the credentials above can be read or changed on the way. Use it for a throwaway test cluster only.
              </div>
            </Show>
            <Err field="insecure" />
          </div>
          </fieldset>
        </div>

        <Show when={props.restricted}>
          <div class="cl-hint" role="note" aria-label="Connection for k9w:super-admin only">
            {CONNECTION_ADMIN_ONLY}
          </div>
        </Show>

        <Show when={test()}>
          {(t) => (
            <div class="cl-test" classList={{ "cl-test-bad": !t().ok }} role="status" aria-label="Connection test">
              <div>
                <span class={t().ok ? "cl-ok" : "cl-bad"}>{t().ok ? "ok" : "failed"}</span>
                <Show when={t().ok}>
                  <span class="cl-test-k"> version </span>
                  <span>{t().version ?? "-"}</span>
                  <span class="cl-test-k"> · canImpersonate </span>
                  <span class={t().canImpersonate ? "cl-ok" : t().mode === "shared" ? "cl-warnc" : "cl-bad"}>{t().canImpersonate ? "yes" : "NO"}</span>
                  <Show when={t().mode}>
                    <span class="cl-test-k"> · mode </span>
                    <span class={t().mode === "shared" ? "cl-warnc" : "cl-ok"}>{t().mode === "shared" ? SHARED_IDENTITY : "impersonation"}</span>
                  </Show>
                </Show>
                <Show when={t().ok && t().mode === "shared"}>
                  <div class="cl-test-ceil" aria-label="What the kubeconfig can back">
                    <span class="cl-test-k">roles k9w can give: </span>
                    {ceilingText(t().ceiling)}
                    <Show when={t().ceiling?.identity}>
                      <span class="cl-test-k"> · kubeconfig identity </span>
                      {t().ceiling?.identity}
                    </Show>
                  </div>
                </Show>
                <Show when={!t().ok}>
                  <span> {t().error ?? "no answer"}</span>
                </Show>
              </div>
              <For each={t().warnings ?? []}>{(w) => <div class="cl-test-warn">! {w}</div>}</For>
            </div>
          )}
        </Show>
        <Show when={general()}>
          <div class="cl-err" role="alert">
            {general()}
          </div>
        </Show>
        <Show when={unreachable()}>
          <div class="cl-hint">The cluster did not answer with these credentials. Fix them and test or save again.</div>
        </Show>

        <div class="row">
          <button type="submit" class="btn btn-save" disabled={!!busy()}>
            &lt;{busy() === "save" ? "Saving…" : edit ? "Save" : "Add"}&gt;
          </button>
          <button type="button" class="btn" disabled={!!busy()} onClick={() => void runTest()}>
            &lt;{busy() === "test" ? "Testing…" : "Test"}&gt;
          </button>
          <Show when={props.onRbac}>
            <button type="button" class="btn" title="The ClusterRole to apply on the cluster first" onClick={() => props.onRbac!()}>
              &lt;RBAC YAML&gt;
            </button>
          </Show>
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
