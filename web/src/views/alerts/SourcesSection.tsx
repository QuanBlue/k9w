// SOURCES section of the Alerts panel (Admin > Clusters > Edit > Alerts): the status of the alert
// receiver, copyable configuration for Prometheus, vmalert and amtool, and the API tokens.
// Super-admin only: the receiver and its tokens are theirs (docs/api.md).

import { createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { errorText } from "../../api";
import { withStepUp } from "../../auth/stepup";
import { ConfirmDialog, Modal } from "../../components/Dialogs";
import { InfoTip } from "../../components/InfoTip";
import { Select } from "../../components/Select";
import { BASE } from "../../base";
import {
  createAmToken,
  getReceiverStatus,
  revokeAmToken,
  rotateAmToken,
  routeMissing,
  TOKEN_KINDS,
  type AmToken,
  type ReceiverStatus,
  type TokenKind,
  type TokenMade,
} from "./amApi";
import { CopyBox } from "./amParts";
import { droppedText, SNIPPETS, snippetTarget, snippetText, type SnippetId } from "./amSnippets";
import { SUPER_ADMIN_ONLY, when } from "./shared";
import type { AlertsPanelStore } from "./store";

const REFRESH_MS = 10_000;

const KIND_HELP: Record<TokenKind, string> = {
  ingest: "Lets Prometheus, vmalert or another sender push alerts to k9w.",
  read: "Lets amtool, Grafana or Karma read alerts and silences (API v2, GET only).",
  silence: "Reads, and also creates and expires silences. Acts as a cluster admin.",
};

/** What the page is served from: the external URL of k9w when it is set, else this address. */
export function externalAddress(publicURL: string | undefined): string {
  const p = (publicURL ?? "").trim();
  if (p) return p;
  return typeof window === "undefined" ? "" : `${window.location.origin}${BASE}/`;
}

export function SourcesSection(props: { cluster: string; store: AlertsPanelStore }): JSX.Element {
  const [status, setStatus] = createSignal<ReceiverStatus | null>(null);
  const [problem, setProblem] = createSignal("");
  const [missing, setMissing] = createSignal(false);
  const [snippet, setSnippet] = createSignal<SnippetId>("prometheus");
  const [kind, setKind] = createSignal<TokenKind>("ingest");
  const [name, setName] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [made, setMade] = createSignal<{ made: TokenMade; rotated: boolean } | null>(null);
  const [revoking, setRevoking] = createSignal<AmToken | null>(null);
  const [rotating, setRotating] = createSignal<AmToken | null>(null);
  let alive = true;

  const isSuper = () => props.store.canManageBot();
  const tokens = () => status()?.tokens ?? [];
  const target = createMemo(() => snippetTarget(externalAddress(props.store.view()?.publicURL), props.cluster));

  async function load(background: boolean) {
    if (!isSuper()) return;
    try {
      const s = await getReceiverStatus(props.cluster, { background });
      if (!alive) return;
      setStatus({ ...s, tokens: s.tokens ?? [], droppedPerMinute: s.droppedPerMinute ?? {}, droppedTotal: s.droppedTotal ?? {} });
      setProblem("");
      setMissing(false);
    } catch (e) {
      if (!alive) return;
      if (routeMissing(e)) setMissing(true);
      else setProblem(errorText(e));
    }
  }

  onMount(() => {
    void load(false);
    const t = setInterval(() => void load(true), REFRESH_MS);
    onCleanup(() => {
      alive = false;
      clearInterval(t);
    });
  });

  const nameOk = () => name().trim().length >= 1 && name().trim().length <= 64;
  const full = () => tokens().length >= 10;

  async function create() {
    if (busy() || !nameOk()) return;
    setBusy(true);
    try {
      const out = await withStepUp(() => createAmToken(props.cluster, kind(), name().trim()));
      setMade({ made: out, rotated: false });
      setName("");
      await load(false);
      props.store.flash(`created the ${out.token.kind} token ${out.token.name}`, "ok");
    } catch (e) {
      props.store.flash(errorText(e), "err");
    } finally {
      setBusy(false);
    }
  }

  async function rotate(t: AmToken) {
    setRotating(null);
    if (busy()) return;
    setBusy(true);
    try {
      const out = await withStepUp(() => rotateAmToken(props.cluster, t.id));
      setMade({ made: out, rotated: true });
      await load(false);
      props.store.flash(`rotated the token ${t.name}: the old secret stopped working`, "ok");
    } catch (e) {
      props.store.flash(errorText(e), "err");
    } finally {
      setBusy(false);
    }
  }

  async function revoke(t: AmToken) {
    setRevoking(null);
    if (busy()) return;
    setBusy(true);
    try {
      await withStepUp(() => revokeAmToken(props.cluster, t.id));
      await load(false);
      props.store.flash(`revoked the token ${t.name}`, "ok");
    } catch (e) {
      props.store.flash(errorText(e), "err");
    } finally {
      setBusy(false);
    }
  }

  return (
    <section class="set-group" aria-label="Sources">
      <h3 class="set-group-title">SOURCES</h3>
      <Show when={isSuper()} fallback={<p class="set-note">{SUPER_ADMIN_ONLY}</p>}>
        <Show when={!missing()} fallback={<p class="set-note" role="note">The alert receiver is not available on this server.</p>}>
          <Show when={problem()}>
            <p class="set-problem" role="alert">{problem()}</p>
          </Show>
          <Show when={status()} fallback={<p class="set-note">Loading the receiver status…</p>}>
            {(s) => (
              <div class="am-kv" data-testid="am-receiver-status">
                <span class="am-k">Receiver</span>
                <span class="am-v">
                  <span class={`set-src ${s().enabled ? "al-badge-on" : "al-badge-off"}`}>{s().enabled ? "enabled" : "off"}</span>
                  <Show when={s().port}>{` port ${s().port}`}</Show>
                  <InfoTip
                    id="am-help-receiver"
                    label="Info for the receiver"
                    text="Prometheus and vmalert push alerts to k9w here, as they would to Alertmanager. It is on when the chart sets alerts.receiver.enabled, or through the main server with ingress.alertsReceiver."
                  />
                </span>
                <span class="am-k">Received</span>
                <span class="am-v">{s().receivedPerMinute} per minute</span>
                <span class="am-k">Dropped</span>
                <span class="am-v">
                  {droppedText(s().droppedPerMinute)} per minute
                  <InfoTip id="am-help-dropped" label="Info for dropped alerts" text="Alerts that k9w did not keep, by reason: invalid, too many alerts, body too large, rate limited, cap, size, stale, bad JSON." />
                </span>
                <span class="am-k">External alerts</span>
                <span class="am-v">
                  {s().active} active of {s().maxActive}, {s().resolved} resolved kept
                </span>
                <span class="am-k">Last received</span>
                <span class="am-v">{when(s().lastReceivedAt)}</span>
                <Show when={s().lastError}>
                  <span class="am-k">Last error</span>
                  <span class="am-v al-bad" role="alert">
                    {s().lastError}
                    <Show when={s().lastErrorAt}> ({when(s().lastErrorAt)})</Show>
                  </span>
                </Show>
              </div>
            )}
          </Show>

          <h4 class="am-sub">Send alerts to k9w</h4>
          <Show when={target()} fallback={<p class="set-note">Set the external address of k9w (Helm externalURL) to get ready-made configuration here.</p>}>
            {(t) => (
              <>
                <div class="am-snippet-pick">
                  <Select class="set-input" aria-label="Configuration for" value={snippet()} options={SNIPPETS.map((x) => ({ value: x.id, label: x.label }))} onChange={(v) => setSnippet(v as SnippetId)} />
                  <InfoTip
                    id="am-help-snippet"
                    label="Info for the configuration"
                    text={
                      <>
                        The sender reads the token from a file, so it never sits in the configuration. The address is <code>{t().url}</code>; it needs ingress.alertsReceiver, or use the receiver port of the service instead.
                      </>
                    }
                  />
                </div>
                <CopyBox
                  text={snippetText(snippet(), t())}
                  label={`${SNIPPETS.find((x) => x.id === snippet())?.label} configuration`}
                  yaml={snippet() === "prometheus" || snippet() === "kps" || snippet() === "vmalertcrd"}
                  onCopied={(m) => props.store.flash(m, "ok")}
                />
              </>
            )}
          </Show>
          {/* Room for the "Pull from the metrics source" switch (P7). */}

          <h4 class="am-sub">
            Tokens ({tokens().length} of 10)
            <InfoTip id="am-help-tokens" label="Info for tokens" text={<>{KIND_HELP.ingest} {KIND_HELP.read} {KIND_HELP.silence} A secret is shown once, when the token is made or rotated.</>} />
          </h4>
          <Show when={tokens().length > 0} fallback={<p class="set-note">No tokens yet.</p>}>
            <table class="al-table al-log" aria-label="Tokens">
              <thead>
                <tr>
                  <th scope="col">Kind</th>
                  <th scope="col">Name</th>
                  <th scope="col">Prefix</th>
                  <th scope="col">Created</th>
                  <th scope="col">Last used</th>
                  <th scope="col">Action</th>
                </tr>
              </thead>
              <tbody>
                <For each={tokens()}>
                  {(t) => (
                    <tr data-token={t.id}>
                      <td>{t.kind}</td>
                      <td>{t.name}</td>
                      <td>
                        <code>{t.prefix}…</code>
                      </td>
                      <td>
                        {t.createdBy}, {when(t.createdAt)}
                      </td>
                      <td>{when(t.lastUsed)}</td>
                      <td class="am-actions">
                        <button type="button" class="btn" disabled={busy()} onClick={() => setRotating(t)}>
                          &lt;Rotate&gt;
                        </button>
                        <button type="button" class="btn" disabled={busy()} onClick={() => setRevoking(t)}>
                          &lt;Revoke&gt;
                        </button>
                      </td>
                    </tr>
                  )}
                </For>
              </tbody>
            </table>
          </Show>
          <div class="al-mute-controls">
            <Select class="set-input" aria-label="Token kind" value={kind()} disabled={busy() || full()} options={TOKEN_KINDS.map((k) => ({ value: k, label: k }))} onChange={(v) => setKind(v as TokenKind)} />
            <input
              class="set-input"
              type="text"
              maxLength={64}
              aria-label="Token name"
              placeholder="name, e.g. prometheus-prod"
              value={name()}
              disabled={busy() || full()}
              onInput={(e) => setName(e.currentTarget.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  e.stopPropagation();
                  void create();
                } else if (e.key === "Escape") (e.currentTarget as HTMLElement).blur();
              }}
            />
            <button type="button" class="btn" disabled={busy() || full() || !nameOk()} onClick={() => void create()}>
              &lt;Create&gt;
            </button>
            <Show when={full()}>
              <span class="set-note">A cluster has at most 10 tokens: revoke one first.</span>
            </Show>
          </div>
        </Show>
      </Show>

      <Show when={made()} keyed>
        {(m) => (
          <Modal title={m.rotated ? "Token rotated" : "Token created"} onCancel={() => setMade(null)}>
            <p>
              The {m.made.token.kind} token <b>{m.made.token.name}</b> of <b>{props.cluster}</b>:
            </p>
            <CopyBox text={m.made.secret} label="Token secret" secret onCopied={(msg) => props.store.flash(msg, "ok")} />
            <p class="set-note set-note-warn" role="note">
              ⚠ Copy it now. k9w keeps only a hash: this secret is never shown again{m.rotated ? ", and the old secret has stopped working" : ""}.
            </p>
            <div class="dialog-actions">
              <button type="button" class="btn" autofocus onClick={() => setMade(null)}>
                &lt;Done&gt;
              </button>
            </div>
          </Modal>
        )}
      </Show>
      <Show when={rotating()} keyed>
        {(t) => (
          <ConfirmDialog
            title="Rotate token"
            confirmLabel="Rotate"
            message={
              <p>
                Replace the secret of <b>{t.name}</b> ({t.kind}) by a new one? The old secret stops working at once.
              </p>
            }
            onCancel={() => setRotating(null)}
            onConfirm={() => void rotate(t)}
          />
        )}
      </Show>
      <Show when={revoking()} keyed>
        {(t) => (
          <ConfirmDialog
            title="Revoke token"
            confirmLabel="Revoke"
            danger
            message={
              <p>
                Revoke <b>{t.name}</b> ({t.kind})? Whatever uses it is refused from now on.
              </p>
            }
            onCancel={() => setRevoking(null)}
            onConfirm={() => void revoke(t)}
          />
        )}
      </Show>
    </section>
  );
}
