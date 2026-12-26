// Detail panel of one security finding: risk, evidence, exposure chain (Via),
// inside/public path, image CVE table (KEV, EPSS, safe NVD links), fix with copyable sample,
// verify steps, "Rotate these" Secrets/ConfigMaps, and actions.

import { For, Show, type JSX } from "solid-js";
import { Modal } from "../components/Dialogs";
import { Hints } from "../components/MenuBox";
import type { Registry } from "../resources";
import {
  categoryLabel,
  cveUrl,
  exposureDetail,
  formatEpss,
  formatObjectRef,
  formatTimestamp,
  routeForObjectRef,
  safeText,
  severityBadge,
  severityClass,
  type Advice,
  type Finding,
  type ObjectRef,
} from "../security";

export interface SecurityDetailProps {
  finding: Finding;
  advice?: Advice;
  reg: Registry;
  canScan: boolean;
  canEdit: boolean;
  aiOn: boolean;
  isResolved: boolean;
  aiBusy?: boolean;
  aiAnswer?: string | null;
  aiError?: string | null;
  onOpenObject: (ref: ObjectRef) => void;
  onEditObject: (ref: ObjectRef) => void;
  onAccept: (f: Finding) => void;
  onEndAcceptance: (f: Finding) => void;
  onAskAssistant: (f: Finding) => void;
  onCopySample: (sample: string) => void;
  onClose: () => void;
}

function ObjectLink(props: { refObj: ObjectRef; reg: Registry; onOpen: (r: ObjectRef) => void }): JSX.Element {
  const openable = () => routeForObjectRef(props.refObj, props.reg, "describe") !== null;
  const label = () => formatObjectRef(props.refObj);
  return (
    <Show when={openable()} fallback={<span class="sec-via-step">{label()}</span>}>
      <button type="button" class="sec-obj-link" onClick={() => props.onOpen(props.refObj)}>
        {label()}
      </button>
    </Show>
  );
}

export function SecurityDetail(props: SecurityDetailProps): JSX.Element {
  const f = () => props.finding;
  const adv = () => props.advice;
  const canOpenMain = () => routeForObjectRef(f().object, props.reg, "describe") !== null;
  const canEditMain = () => props.canEdit && routeForObjectRef(f().object, props.reg, "edit") !== null;

  return (
    <Modal
      title={safeText(f().title)}
      class="sec-detail-dlg"
      onCancel={props.onClose}
      foot={<Hints items={[["esc", "close"]]} />}
    >
      <div class="sec-detail" data-sec-detail="">
        <dl class="sec-kv">
          <dt>Severity</dt>
          <dd>
            <span class={severityClass(f().severity)}>{severityBadge(f().severity)}</span>{" "}
            <span class="sec-meta">
              {f().confirmed ? "confirmed by probe or scanner" : "from configuration"}
              {props.isResolved ? " · resolved" : ""}
            </span>
          </dd>
          <dt>Category</dt>
          <dd>{categoryLabel(f().category)}</dd>
          <dt>Object</dt>
          <dd>
            <ObjectLink refObj={f().object} reg={props.reg} onOpen={props.onOpenObject} />
            <Show when={f().container}>
              <span class="sec-meta"> · container {safeText(f().container)}</span>
            </Show>
          </dd>
          <dt>Exposure</dt>
          <dd data-sec-exposure="">{exposureDetail(f().exposure)}</dd>
          <dt>Rule</dt>
          <dd>{safeText(f().rule)}</dd>
          <dt>First seen</dt>
          <dd>
            {formatTimestamp(f().firstSeen)}
            <Show when={f().lastSeen}>
              <span class="sec-meta"> · last seen {formatTimestamp(f().lastSeen)}</span>
            </Show>
          </dd>
        </dl>

        <Show when={f().accepted}>
          {(acc) => (
            <section class="sec-accepted-box" aria-label="Accepted risk">
              <h4>Accepted risk</h4>
              <dl class="sec-kv">
                <dt>Accepted by</dt>
                <dd>{safeText(acc().by)}</dd>
                <dt>At</dt>
                <dd>{formatTimestamp(acc().at)}</dd>
                <dt>Until</dt>
                <dd>{formatTimestamp(acc().until)}</dd>
                <dt>Reason</dt>
                <dd>{safeText(acc().reason)}</dd>
              </dl>
            </section>
          )}
        </Show>

        <Show when={adv()?.risk}>
          {(risk) => (
            <section class="sec-block" aria-label="Risk">
              <h4>Risk</h4>
              <p class="sec-text">{safeText(risk())}</p>
            </section>
          )}
        </Show>

        <Show when={(f().evidence?.length ?? 0) > 0}>
          <section class="sec-block" aria-label="Evidence">
            <h4>Evidence</h4>
            <ul class="sec-list">
              <For each={f().evidence}>{(line) => <li>{safeText(line)}</li>}</For>
            </ul>
          </section>
        </Show>

        <Show when={f().endpoint}>
          {(ep) => (
            <section class="sec-block" aria-label="Endpoint details">
              <h4>Endpoint</h4>
              <Show when={(ep().via?.length ?? 0) > 0}>
                <div>
                  <span class="sec-meta">Via (outside to service):</span>
                  <div class="sec-via" data-sec-via="">
                    <For each={ep().via}>
                      {(step, i) => (
                        <>
                          <Show when={i() > 0}>
                            <span class="sec-via-arrow" aria-hidden="true">
                              →
                            </span>
                          </Show>
                          <ObjectLink refObj={step} reg={props.reg} onOpen={props.onOpenObject} />
                        </>
                      )}
                    </For>
                  </div>
                </div>
              </Show>
              <dl class="sec-kv">
                <dt>Service</dt>
                <dd>
                  {safeText(ep().service)}:{ep().port}
                </dd>
                <dt>Inside path</dt>
                <dd data-sec-inside-path="">{safeText(ep().path)}</dd>
                <Show when={ep().publicPath}>
                  <dt>Public path</dt>
                  <dd data-sec-public-path="">{safeText(ep().publicPath)}</dd>
                </Show>
                <dt>HTTP status</dt>
                <dd>{ep().status}</dd>
                <dt>Fingerprint</dt>
                <dd>{safeText(ep().fingerprint)}</dd>
              </dl>
            </section>
          )}
        </Show>

        <Show when={f().image}>
          {(img) => (
            <section class="sec-block" aria-label="Image details">
              <h4>Image</h4>
              <dl class="sec-kv">
                <dt>Image</dt>
                <dd>{safeText(img().ref)}</dd>
                <Show when={img().digest}>
                  <dt>Digest</dt>
                  <dd>{safeText(img().digest)}</dd>
                </Show>
                <dt>Source</dt>
                <dd>
                  {safeText(img().source)} · scanned {formatTimestamp(img().scanned)} · {img().fixable} fixable
                </dd>
              </dl>
              <Show when={(img().cves?.length ?? 0) > 0}>
                <div class="sec-cve-wrap">
                  <table class="sec-cve-tbl" aria-label="Image CVEs">
                    <thead>
                      <tr>
                        <th scope="col">CVE</th>
                        <th scope="col">SEVERITY</th>
                        <th scope="col">KEV</th>
                        <th scope="col">EPSS</th>
                        <th scope="col">PACKAGE</th>
                        <th scope="col">INSTALLED</th>
                        <th scope="col">FIXED</th>
                      </tr>
                    </thead>
                    <tbody>
                      <For each={img().cves}>
                        {(cve) => {
                          const url = cveUrl(cve.id);
                          return (
                            <tr>
                              <td>
                                <Show when={url} fallback={<span>{safeText(cve.id)}</span>}>
                                  {(href) => (
                                    <a href={href()} target="_blank" rel="noopener noreferrer">
                                      {cve.id}
                                    </a>
                                  )}
                                </Show>
                              </td>
                              <td>
                                <span class={severityClass(cve.severity)}>{severityBadge(cve.severity)}</span>
                              </td>
                              <td>
                                <Show when={cve.kev} fallback="-">
                                  <span class="sec-kev">KEV</span>
                                </Show>
                              </td>
                              <td>{formatEpss(cve.epss)}</td>
                              <td>{safeText(cve.package)}</td>
                              <td>{cve.installed ? safeText(cve.installed) : "-"}</td>
                              <td>{cve.fixed ? safeText(cve.fixed) : "-"}</td>
                            </tr>
                          );
                        }}
                      </For>
                    </tbody>
                  </table>
                </div>
              </Show>
              <Show when={(img().usedBy?.length ?? 0) > 0}>
                <div style={{ "margin-top": "8px" }}>
                  <span class="sec-meta">Used by workloads:</span>
                  <div class="sec-chips" data-sec-usedby="">
                    <For each={img().usedBy}>
                      {(refObj) => <ObjectLink refObj={refObj} reg={props.reg} onOpen={props.onOpenObject} />}
                    </For>
                  </div>
                </div>
              </Show>
            </section>
          )}
        </Show>

        <Show when={adv()?.fix || adv()?.sample}>
          <section class="sec-block" aria-label="How to fix">
            <h4>How to fix</h4>
            <Show when={adv()?.fix}>
              {(fix) => <p class="sec-text">{safeText(fix())}</p>}
            </Show>
            <Show when={adv()?.sample}>
              {(sample) => (
                <div class="sec-sample-wrap">
                  <div class="sec-sample-head">
                    <span>Sample</span>
                    <button type="button" class="btn" onClick={() => props.onCopySample(sample())}>
                      &lt;Copy&gt;
                    </button>
                  </div>
                  <pre class="sec-sample">
                    <code>{safeText(sample())}</code>
                  </pre>
                </div>
              )}
            </Show>
          </section>
        </Show>

        <Show when={adv()?.verify}>
          {(verify) => (
            <section class="sec-block" aria-label="How to verify">
              <h4>How to verify</h4>
              <p class="sec-text">{safeText(verify())}</p>
            </section>
          )}
        </Show>

        <Show when={(f().rotate?.length ?? 0) > 0}>
          <section class="sec-block sec-rotate" aria-label="Rotate these" data-sec-rotate="">
            <h4>Rotate these</h4>
            <p class="sec-text">
              These Secrets and ConfigMaps are mounted or read by the workload and may have been exposed. Rotate their credentials after closing the endpoint.
            </p>
            <div class="sec-chips">
              <For each={f().rotate}>
                {(refObj) => <ObjectLink refObj={refObj} reg={props.reg} onOpen={props.onOpenObject} />}
              </For>
            </div>
          </section>
        </Show>

        <Show when={props.aiBusy || props.aiAnswer || props.aiError}>
          <section class="sec-block sec-ai-box" aria-label="Assistant explanation" role="status">
            <h4>Assistant</h4>
            <Show when={props.aiBusy}>
              <p class="sec-meta">Asking the assistant…</p>
            </Show>
            <Show when={props.aiError}>
              <p class="auth-err" role="alert">
                {props.aiError}
              </p>
            </Show>
            <Show when={props.aiAnswer}>
              {(ans) => <p class="sec-text">{safeText(ans())}</p>}
            </Show>
          </section>
        </Show>

        <div class="sec-detail-acts">
          <Show when={canOpenMain()}>
            <button type="button" class="btn" onClick={() => props.onOpenObject(f().object)}>
              &lt;Open object&gt;
            </button>
          </Show>
          <Show when={canEditMain()}>
            <button type="button" class="btn" onClick={() => props.onEditObject(f().object)}>
              &lt;Edit&gt;
            </button>
          </Show>
          <Show when={props.canScan && !props.isResolved && !f().accepted}>
            <button type="button" class="btn" onClick={() => props.onAccept(f())}>
              &lt;Accept risk&gt;
            </button>
          </Show>
          <Show when={props.canScan && !props.isResolved && !!f().accepted}>
            <button type="button" class="btn" onClick={() => props.onEndAcceptance(f())}>
              &lt;End acceptance&gt;
            </button>
          </Show>
          <Show when={props.aiOn}>
            <button type="button" class="btn" disabled={!!props.aiBusy} onClick={() => props.onAskAssistant(f())}>
              {props.aiBusy ? "<Asking…>" : "<Ask assistant>"}
            </button>
          </Show>
          <button type="button" class="btn btn-dim" autofocus onClick={props.onClose}>
            &lt;Close&gt;
          </button>
        </div>
      </div>
    </Modal>
  );
}
