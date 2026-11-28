// k9s header: cluster info, namespace hotkeys and key hints in columns of at most six
// rows, and the logo on the right. Columns that do not fit are dropped from the right.

import { For, Show, type JSX } from "solid-js";
import type { Me } from "../api";
import { displayKey, type Binding } from "../keys";

export interface Hint {
  key: string;
  label: string;
  /** Numeric namespace hotkeys are drawn in the k9s fuchsia. */
  num?: boolean;
  active?: boolean;
}

/** Cluster usage in percent; null: not known (no metrics-server, forbidden, not yet answered). */
export interface Usage {
  cpu: number | null;
  mem: number | null;
}

export interface HeaderProps {
  me: Me | null;
  usage?: Usage;
  nsHints: Hint[];
  hints: Hint[];
  onLogout?: () => void;
}

// A W9s wordmark in the blocky, slanted style of the k9s logo, six rows like it.
export const LOGO = [
  "__    __    __    ______",
  "\\ \\  /  \\  / /   /  __  \\    _____",
  " \\ \\/ /\\ \\/ /    \\___   |   /  ___/",
  "  \\  /  \\  /         /  /   \\___  \\",
  "   \\/    \\/         /  /   /______/",
  "                   /__/",
];

export const ROWS = 6;

/** The current view's key hints, sorted by action name as k9s does. Hidden actions (disabled on the server) are left out. */
export function hintsFrom(bs: readonly Binding[], labels: Partial<Record<string, string>> = {}, hidden: readonly string[] = []): Hint[] {
  return bs
    .filter((b) => b.hint && !hidden.includes(b.action))
    .map((b) => ({ key: displayKey(b.keys[0]!), label: labels[b.action] ?? b.help }))
    .sort((a, b) => a.label.localeCompare(b.label, "en"));
}

/** Top to bottom, then left to right. */
export function columns<T>(hs: readonly T[], rows = ROWS): T[][] {
  const out: T[][] = [];
  for (let i = 0; i < hs.length; i += rows) out.push(hs.slice(i, i + rows));
  return out;
}

function Col(props: { hints: Hint[]; num?: boolean; first?: boolean }): JSX.Element {
  return (
    <ul class="menu-col" classList={{ "menu-block": !!props.first }}>
      <For each={props.hints}>
        {(h) => (
          <li classList={{ "menu-active": !!h.active }}>
            <span class="mk" classList={{ "mk-num": !!props.num }}>
              &lt;{h.key}&gt;
            </span>
            <span class="ml">{h.label}</span>
          </li>
        )}
      </For>
    </ul>
  );
}

function Pct(props: { v: number | null }): JSX.Element {
  return (
    <dd classList={{ "na": props.v === null }}>{props.v === null ? "n/a" : `${props.v}%`}</dd>
  );
}

export function Header(props: HeaderProps): JSX.Element {
  const me = () => props.me;
  // k9s appends [RW] or [RO] to the context; w9s adds +shell when exec is on.
  const access = () => {
    const f = me()?.features;
    if (!f) return "";
    return ` [${f.readOnly ? "RO" : "RW"}${f.exec ? "+shell" : ""}]`;
  };
  return (
    <header class="header">
      <dl class="info" aria-label="Cluster info">
        {/* The server reports one name: its kubeconfig context ("in-cluster" inside a pod). */}
        <dt>Context:</dt>
        <dd>
          {me()?.cluster || "n/a"}
          {access()}
        </dd>
        <dt>Cluster:</dt>
        <dd>{me()?.cluster || "n/a"}</dd>
        <dt>User:</dt>
        <dd>
          {me()?.username ?? "…"}
          <Show when={me()?.mode === "local" && props.onLogout}>
            {" "}
            <button type="button" class="link logout" onClick={() => props.onLogout?.()} title="Sign out (:logout)">
              [logout]
            </button>
          </Show>
        </dd>
        <dt>W9s Rev:</dt>
        <dd>{me()?.version ?? "n/a"}</dd>
        <dt>K8s Rev:</dt>
        <dd>{me()?.k8sVersion ?? "n/a"}</dd>
        <dt>CPU:</dt>
        <Pct v={props.usage?.cpu ?? null} />
        <dt>MEM:</dt>
        <Pct v={props.usage?.mem ?? null} />
      </dl>
      <div class="menu" aria-label="Key hints">
        <For each={columns(props.nsHints)}>{(col, i) => <Col hints={col} num first={i() === 0} />}</For>
        <For each={columns(props.hints)}>{(col, i) => <Col hints={col} first={i() === 0} />}</For>
      </div>
      <span class="sr-only">w9s</span>
      <pre class="logo" aria-hidden="true">
        {LOGO.join("\n")}
      </pre>
    </header>
  );
}
