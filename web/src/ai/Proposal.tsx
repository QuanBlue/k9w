// A proposal card. The title and every fact in the first block were made by the server from
// the cluster's real state; Reason, Risk and Undo are the model's words and are labelled so.

import { createMemo, For, Show, type JSX } from "solid-js";
import { diffStat, unifiedDiff } from "./diff";
import { ACTION_TITLES, confirmBlock, countdown, msLeft, targetOf } from "./propose";
import { visible } from "./safe";
import type { Card, ItemOutcome } from "./wire";

const OUTCOME_TEXT: Record<ItemOutcome, string> = {
  done: "done",
  failed: "failed",
  rejected: "rejected",
  expired: "expired",
};

export interface ProposalProps {
  card: Card;
  outcome?: ItemOutcome;
  detail?: string;
  /** Waiting for a decision. */
  pending: boolean;
  now: number;
  /** The write request is running. */
  busy: boolean;
  /** The card has been on screen long enough to be confirmed (guard.ts). */
  armed: boolean;
  /** The name typed so far (delete, rollback). */
  typed: string;
  onTyped: (v: string) => void;
  onConfirm: () => void;
  /** An apply conflicted with another field manager: the server's message. The card then asks for a force. */
  conflict?: string;
  onForce?: () => void;
  onReject: () => void;
  /** Click on the object's name. */
  onOpen?: () => void;
  /** Why a key press did nothing, shown under the buttons. */
  hint?: string;
}

function Fact(props: { k: string; children: JSX.Element }): JSX.Element {
  return (
    <div class="ai-fact">
      <span class="ai-fk">{props.k}</span>
      <span class="ai-fv">{props.children}</span>
    </div>
  );
}

export function ProposalCard(props: ProposalProps): JSX.Element {
  const c = () => props.card;
  const diff = createMemo(() => (c().kind === "apply" ? unifiedDiff(c().before ?? "", c().after ?? "") : []));
  const stat = createMemo(() => diffStat(diff()));
  const left = () => msLeft(c(), props.now);
  const block = () => confirmBlock(c(), props.typed, props.now);
  const live = () => props.pending && !props.outcome;
  const expired = () => !props.outcome && left() <= 0;
  // The server found a risk of its own: the model's "risk" is then only its guess.
  const serverRisk = () => (c().warnings?.length ?? 0) > 0 || (c().impact ?? "").startsWith("high risk");
  return (
    <section class="ai-card" classList={{ "ai-card-done": !!props.outcome || expired(), "ai-card-blocked": !c().executable }} aria-label={`Proposal: ${ACTION_TITLES[c().kind]} ${targetOf(c())}`}>
      <div class="ai-card-title">
        <span class="ai-card-kind">{ACTION_TITLES[c().kind]}</span>{" "}
        <Show when={props.onOpen} fallback={<span class="ai-card-target">{targetOf(c())}</span>}>
          <button type="button" class="link ai-card-target" tabindex="-1" onClick={() => props.onOpen?.()} title="Open this object">
            {targetOf(c())}
          </button>
        </Show>
        <span class="ai-card-state">
          <Show when={props.outcome} fallback={<Show when={expired()}>expired</Show>}>
            {OUTCOME_TEXT[props.outcome!]}
          </Show>
          <Show when={live() && !expired()}>{countdown(left())}</Show>
        </span>
      </div>

      <div class="ai-facts" aria-label="Checked by the server">
        <Show when={c().kind === "scale"}>
          <Fact k="replicas">
            {c().replicasFrom ?? "?"} → {c().replicasTo ?? "?"}
          </Fact>
        </Show>
        <Show when={c().kind === "helm_rollback"}>
          <Fact k="revision">
            {c().revisionFrom ?? "?"} → {c().revisionTo ?? "?"}
          </Fact>
        </Show>
        <Show when={c().kind === "connect"}>
          <Show when={c().container}>
            <Fact k="container">{visible(c().container ?? "")}</Fact>
          </Show>
          <Show when={c().host && c().port}>
            <Fact k="target">
              {visible(c().host ?? "")}:{c().port}
              {c().tls ? " (TLS)" : ""}
            </Fact>
          </Show>
        </Show>
        <Show when={c().impact}>
          <Fact k="impact">{visible(c().impact ?? "")}</Fact>
        </Show>
        <For each={c().warnings ?? []}>
          {(w) => (
            <div class="ai-fact ai-warn" role="note">
              <span class="ai-fk">caution</span>
              <span class="ai-fv">{visible(w)}</span>
            </div>
          )}
        </For>
        <Show when={c().kind === "apply"}>
          <Fact k="changes">
            <span class="dl-add">+{stat().added}</span> <span class="dl-del">−{stat().removed}</span> lines (all shown below; scroll)
          </Fact>
        </Show>
      </div>

      <Show when={c().kind === "apply"}>
        <Show when={diff().length > 0} fallback={<div class="ai-dim">no difference between the object and the proposed YAML</div>}>
          <pre class="ai-diff" tabindex="0" aria-label="Diff">
            <For each={diff()}>
              {(l) => (
                <div classList={{ "dl-add": l.kind === "+", "dl-del": l.kind === "-", "dl-hunk": l.kind === "@" }}>
                  {l.kind === "@" ? "" : l.kind}
                  {l.kind === "@" ? l.text : " " + l.text}
                </div>
              )}
            </For>
          </pre>
        </Show>
      </Show>

      <div class="ai-words" aria-label="The assistant's words, not checked by k9w">
        <div class="ai-words-h">the assistant's own words, not checked by k9w</div>
        <Show when={c().reason}>
          <Fact k="reason">{visible(c().reason)}</Fact>
        </Show>
        <Show when={c().risk}>
          <Fact k={serverRisk() ? "its guess" : "risk"}>{visible(c().risk)}</Fact>
        </Show>
        <Show when={c().undo}>
          <Fact k="undo">{visible(c().undo)}</Fact>
        </Show>
      </div>

      <Show when={!c().executable}>
        <div class="ai-blocked" role="status">
          <b>blocked</b>: {visible(c().blocked || "this server cannot carry out this action")}. Do it by hand if you agree; there is nothing to confirm here.
        </div>
      </Show>

      <Show when={props.detail && props.outcome}>
        <div class="ai-detail" classList={{ "ai-detail-err": props.outcome === "failed" }}>
          {visible(props.detail ?? "")}
        </div>
      </Show>

      <Show when={props.conflict && live() && !expired()}>
        <div class="ai-conflict" role="alert">
          <p>Other field managers own fields this change touches:</p>
          <pre>{visible(props.conflict ?? "")}</pre>
          <p>Force apply takes ownership of these fields. The other managers (kubectl, a controller) may change them back on their next apply.</p>
        </div>
      </Show>

      <Show when={live() && c().executable && !expired()}>
        <Show when={c().typeName}>
          <label class="ai-typename">
            type <span class="confirm-name">{visible(c().name)}</span> to confirm
            <input
              class="ai-name"
              autocomplete="off"
              spellcheck={false}
              autocapitalize="off"
              value={props.typed}
              disabled={props.busy}
              onInput={(e) => props.onTyped(e.currentTarget.value)}
            />
          </label>
        </Show>
        <div class="ai-actions">
          <Show
            when={props.conflict}
            fallback={
              <button type="button" class="btn" classList={{ "btn-danger": c().kind === "delete", "btn-save": c().kind !== "delete" }} disabled={props.busy || block() !== null || !props.armed} onClick={() => props.onConfirm()} tabindex="-1">
                &lt;y&gt; {props.busy ? "working…" : "Confirm"}
              </button>
            }
          >
            <button type="button" class="btn btn-danger" disabled={props.busy || !props.armed} onClick={() => props.onForce?.()} tabindex="-1">
              &lt;f&gt; {props.busy ? "working…" : "Force apply"}
            </button>
          </Show>
          <button type="button" class="btn btn-dim" disabled={props.busy} onClick={() => props.onReject()} tabindex="-1">
            &lt;n&gt; Reject
          </button>
        </div>
        <Show when={props.hint}>
          <div class="ai-dim">{props.hint}</div>
        </Show>
      </Show>
      <Show when={live() && c().executable && expired()}>
        <div class="ai-actions">
          <button type="button" class="btn btn-dim" onClick={() => props.onReject()} tabindex="-1">
            &lt;n&gt; Dismiss
          </button>
        </div>
      </Show>
      <Show when={live() && !c().executable}>
        <div class="ai-actions">
          <button type="button" class="btn btn-dim" onClick={() => props.onReject()} tabindex="-1">
            &lt;n&gt; Dismiss
          </button>
        </div>
      </Show>
    </section>
  );
}
