// Top info panel: identity, view, connection, key hints.

import { createSignal, For, onCleanup, Show, type JSX } from "solid-js";
import type { Me } from "../api";
import { BINDINGS, displayKey } from "../keys";
import type { ConnState } from "../ws/client";

export interface HeaderProps {
  cluster: string;
  me: Me | null;
  ns: string;
  resource: string;
  conn: ConnState;
  retryAt: number | null;
}

const LOGO = [
  "__      _____  ___ ",
  "\\ \\ /\\ / / _ \\/ __|",
  " \\ V  V /\\_, /\\__ \\",
  "  \\_/\\_/  /_/ |___/",
];

export function Header(props: HeaderProps): JSX.Element {
  const [now, setNow] = createSignal(Date.now());
  const tick = setInterval(() => setNow(Date.now()), 1000);
  onCleanup(() => clearInterval(tick));

  const connText = () => {
    if (props.conn === "open") return "live";
    if (props.conn === "connecting") return "connecting";
    const s = props.retryAt ? Math.max(0, Math.ceil((props.retryAt - now()) / 1000)) : 0;
    return `offline, retry in ${s}s`;
  };

  return (
    <header class="header">
      <dl class="info">
        <dt>Cluster:</dt>
        <dd>{props.cluster}</dd>
        <dt>User:</dt>
        <dd>{props.me?.username ?? "…"}</dd>
        <dt>Groups:</dt>
        <dd>{props.me && props.me.groups.length > 0 ? props.me.groups.join(",") : "-"}</dd>
        <dt>Namespace:</dt>
        <dd class="hl">{props.ns}</dd>
        <dt>Resource:</dt>
        <dd class="hl">{props.resource}</dd>
        <dt>Conn:</dt>
        <dd class={`conn conn-${props.conn}`} role="status" aria-live="polite">
          <span aria-hidden="true">{props.conn === "open" ? "● " : props.conn === "connecting" ? "◌ " : "✕ "}</span>
          {connText()}
        </dd>
        <Show when={props.me?.features.readOnly}>
          <dt>Mode:</dt>
          <dd>read-only</dd>
        </Show>
      </dl>
      <ul class="hints" aria-label="Key hints">
        <For each={BINDINGS}>
          {(b) => (
            <li>
              <span class="hint-key">&lt;{displayKey(b.keys[0]!)}&gt;</span> {b.help}
            </li>
          )}
        </For>
      </ul>
      <pre class="logo" aria-hidden="true">
        {LOGO.join("\n")}
      </pre>
    </header>
  );
}
