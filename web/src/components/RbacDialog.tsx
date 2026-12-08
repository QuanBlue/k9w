// The RBAC manifest k9w needs on a cluster, as a terminal-style block with copy and download:
// of a stored cluster (its allowed groups), or the generic one when adding a cluster.

import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { errorText, getClusterRbacYaml } from "../api";
import { Modal } from "./Dialogs";
import { Hints } from "./MenuBox";
import { SHARED_AUDIT_NOTE } from "../clusters";
import { ROW_H } from "../table/model";
import { tokenizeYaml, type Token } from "../text/highlight";

export interface CommentPart {
  text: string;
  cls: "" | "y-com-role" | "y-com-rights";
}

const COMMENT_HL = /(\((?:the next role up lacks |missing ))([^)]+)(\))|(:\s+|up to )(k9w cluster admin|cluster-admin|admin|editor|viewer|none)\b/g;

/** Highlights role words and missing-rights lists inside RBAC manifest comments. */
export function splitCommentHighlights(text: string): CommentPart[] {
  const out: CommentPart[] = [];
  let last = 0;
  for (const m of text.matchAll(COMMENT_HL)) {
    const at = m.index!;
    if (at > last) out.push({ text: text.slice(last, at), cls: "" });
    if (m[2] !== undefined) {
      out.push({ text: m[1]!, cls: "" });
      out.push({ text: m[2], cls: "y-com-rights" });
      out.push({ text: m[3]!, cls: "" });
    } else {
      out.push({ text: m[4]!, cls: "" });
      out.push({ text: m[5]!, cls: "y-com-role" });
    }
    last = at + m[0].length;
  }
  if (last < text.length) out.push({ text: text.slice(last), cls: "" });
  return out;
}

/** Hanging-indent width in ch: after `# ` (and spaces) on comments, or 2ch past leading spaces on indented YAML. */
export function lineIndent(line: string): number {
  const com = /^(\s*#\s+)/.exec(line);
  if (com) return com[1]!.length;
  const ind = /^(\s+)\S/.exec(line);
  return ind ? ind[1]!.length + 2 : 0;
}

/** Token class for a YAML token, marking list dashes separately from colons. */
export function tokenClass(t: Token): string {
  return t.cls === "y-punct" && (t.text === "- " || t.text === "-") ? "y-punct y-dash" : t.cls;
}

/** Vertical keyboard scrolling for the manifest box (j/k, arrows, PgUp/PgDn, g/G, Home/End, Ctrl-f/b, Space). */
export function scrollRbacKey(
  box: { scrollTop: number; scrollHeight: number; clientHeight: number },
  e: Pick<KeyboardEvent, "key" | "ctrlKey" | "metaKey" | "altKey" | "target">,
): boolean {
  if (e.metaKey || e.altKey) return false;
  const page = Math.max(ROW_H, box.clientHeight - ROW_H);
  const onBtn = (e.target as { tagName?: string } | null)?.tagName?.toUpperCase() === "BUTTON";
  if (e.ctrlKey) {
    if (e.key === "f") box.scrollTop += page;
    else if (e.key === "b") box.scrollTop = Math.max(0, box.scrollTop - page);
    else return false;
    return true;
  }
  if (e.key === "j" || e.key === "ArrowDown") box.scrollTop += ROW_H;
  else if (e.key === "k" || e.key === "ArrowUp") box.scrollTop = Math.max(0, box.scrollTop - ROW_H);
  else if (e.key === "PageDown" || (e.key === " " && !onBtn)) box.scrollTop += page;
  else if (e.key === "PageUp") box.scrollTop = Math.max(0, box.scrollTop - page);
  else if (e.key === "g" || (e.key === "Home" && !onBtn)) box.scrollTop = 0;
  else if (e.key === "G" || (e.key === "End" && !onBtn)) box.scrollTop = box.scrollHeight;
  else return false;
  return true;
}

const RBAC_HINTS = [
  ["j/k", "scroll"],
  ["pgup/pgdn", "page"],
  ["g/G", "top/end"],
  ["tab", "buttons"],
  ["esc", "close"],
] as const;

export interface RbacBodyProps {
  /** The stored cluster the manifest is for; absent: the generic manifest. */
  cluster?: string;
  /** The manifest changed since it was last applied: say so, and offer to record that it was applied. */
  stale?: boolean;
  /** The cluster runs with a shared identity: the manifest explains instead of binding (nothing to record as applied). */
  shared?: boolean;
  /** Increment to refetch the manifest (e.g. after Access changed inside the Edit modal). */
  reloadKey?: number;
  /** Records that the manifest was applied (the caller asks for the step-up); resolves true when it is stored. */
  onApplied?: () => Promise<boolean>;
  /** Called after onApplied resolves true (RbacDialog closes; Edit modal updates or closes). */
  onAppliedDone?: () => void;
  /** Renders a Close button when present (used by standalone RbacDialog, omitted in the Edit modal tab). */
  onClose?: () => void;
  onFlash?: (text: string, kind?: "info" | "warn" | "err") => void;
  /** Focus the manifest box on mount (default true). */
  focusBox?: boolean;
  /** Expose the manifest scroll box element to a parent container (e.g. Edit modal keyboard forwarding). */
  yamlBoxRef?: (el: HTMLDivElement) => void;
}

/** Highlighted, wrapping, no-scrollbar RBAC manifest body with Copy, Download, and Applied actions. */
export function RbacBody(props: RbacBodyProps): JSX.Element {
  const [text, setText] = createSignal("");
  const [err, setErr] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  let yamlBox!: HTMLDivElement;
  onMount(() => {
    props.yamlBoxRef?.(yamlBox);
    if (props.focusBox !== false) yamlBox.focus({ preventScroll: true });
  });
  createEffect(() => {
    const c = props.cluster;
    void props.reloadKey;
    let alive = true;
    setErr("");
    getClusterRbacYaml(c).then(
      (t) => alive && setText(t),
      (e) => alive && setErr(`cannot read the manifest: ${errorText(e)}`),
    );
    onCleanup(() => {
      alive = false;
    });
  });
  const lines = createMemo(() => {
    const raw = text();
    return raw ? raw.replace(/\r?\n$/, "").split(/\r?\n/) : [];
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
    if (ok) props.onAppliedDone?.();
  };
  const onKeyDown = (e: KeyboardEvent) => {
    if (!scrollRbacKey(yamlBox, e)) return;
    e.preventDefault();
    e.stopPropagation();
  };
  return (
    <div class="rbac" onKeyDown={onKeyDown}>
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
      <div ref={yamlBox} class="rbac-yaml" tabindex="0" role="document" aria-label="RBAC manifest">
        <Show when={lines().length > 0} fallback={err() ? "" : "loading…"}>
          <For each={lines()}>
            {(line) => {
              const hi = lineIndent(line);
              const toks = tokenizeYaml(line);
              return (
                <div class="rbac-line" classList={{ "rbac-hi": hi > 0 }} style={hi > 0 ? { "--hi": `${hi}ch` } : undefined}>
                  <For each={toks}>
                    {(t) =>
                      t.cls === "y-com" ? (
                        <span class="y-com">
                          <For each={splitCommentHighlights(t.text)}>
                            {(p) => (p.cls ? <span class={p.cls}>{p.text}</span> : p.text)}
                          </For>
                        </span>
                      ) : t.cls ? (
                        <span class={tokenClass(t)}>{t.text}</span>
                      ) : (
                        t.text
                      )
                    }
                  </For>
                </div>
              );
            }}
          </For>
        </Show>
      </div>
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
        <Show when={props.onClose}>
          <button type="button" class="btn btn-dim" onClick={() => props.onClose!()}>
            &lt;Close&gt;
          </button>
        </Show>
      </div>
    </div>
  );
}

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
  return (
    <Modal title={props.cluster ? `RBAC YAML for ${props.cluster}` : "RBAC YAML"} class="dialog-rbac" onCancel={props.onCancel} foot={<Hints items={RBAC_HINTS} />}>
      <RbacBody
        cluster={props.cluster}
        stale={props.stale}
        shared={props.shared}
        onApplied={props.onApplied}
        onAppliedDone={props.onCancel}
        onClose={props.onCancel}
        onFlash={props.onFlash}
      />
    </Modal>
  );
}
