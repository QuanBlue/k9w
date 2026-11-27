// k9s header: cluster info block, namespace hotkeys, key hints, logo.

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

export interface HeaderProps {
  me: Me | null;
  host: string;
  nsHints: Hint[];
  hints: Hint[];
  onLogout?: () => void;
}

const LOGO = [
  "__      __ ___       ",
  "\\ \\    / // _ \\ ___ ",
  " \\ \\/\\/ / \\_, /(_-< ",
  "  \\_/\\_/   /_/ /__/ ",
];

const ROWS = 6;

export function hintsFrom(bs: readonly Binding[], labels: Partial<Record<string, string>> = {}): Hint[] {
  return bs.filter((b) => b.hint).map((b) => ({ key: displayKey(b.keys[0]!), label: labels[b.action] ?? b.help }));
}

function columns(hs: Hint[]): Hint[][] {
  const out: Hint[][] = [];
  for (let i = 0; i < hs.length; i += ROWS) out.push(hs.slice(i, i + ROWS));
  return out;
}

export function Header(props: HeaderProps): JSX.Element {
  const me = () => props.me;
  return (
    <header class="header">
      <dl class="info" aria-label="Cluster info">
        {/* The server reports its kubeconfig context ("in-cluster" inside a pod);
            the w9s address tells apart tabs of several w9s instances. */}
        <dt>Context:</dt>
        <dd>{me()?.cluster || "n/a"}</dd>
        <dt>W9s URL:</dt>
        <dd>{props.host}</dd>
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
        <Show when={me()?.features}>
          {(f) => (
            <>
              <dt>Mode:</dt>
              <dd>
                {f().readOnly ? "read-only" : "read-write"}
                {f().exec ? " + shell" : ""}
              </dd>
            </>
          )}
        </Show>
      </dl>
      <div class="menu" aria-label="Key hints">
        <For each={columns(props.nsHints)}>
          {(col) => (
            <ul class="menu-col">
              <For each={col}>
                {(h) => (
                  <li classList={{ "menu-active": !!h.active }}>
                    <span class="mk mk-num">&lt;{h.key}&gt;</span>
                    <span class="ml">{h.label}</span>
                  </li>
                )}
              </For>
            </ul>
          )}
        </For>
        <For each={columns(props.hints)}>
          {(col) => (
            <ul class="menu-col">
              <For each={col}>
                {(h) => (
                  <li>
                    <span class="mk">&lt;{h.key}&gt;</span>
                    <span class="ml">{h.label}</span>
                  </li>
                )}
              </For>
            </ul>
          )}
        </For>
      </div>
      <pre class="logo" aria-hidden="true">
        {LOGO.join("\n")}
      </pre>
    </header>
  );
}
