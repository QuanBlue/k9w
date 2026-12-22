// k9s header: cluster info, namespace hotkeys and key hints in columns of at most six
// rows, and the logo on the right. Columns that do not fit are dropped from the right.

import { createEffect, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import type { ClusterInfo, Me } from "../api";
import { withBase } from "../base";
import { DEFAULT_CLUSTER } from "../cluster";
import { displayKey, type Binding } from "../keys";
import { roleLabel } from "../access";
import { lookClass, statusLabel } from "../clusters";
import { ClusterMark } from "./ClusterMark";
import { Logo } from "./Logo";
import { visible } from "../text/visible";
import { Meter, Pulse } from "./Pulse";
import { metricsMissing, NO_METRICS_REASON, usageAlert } from "./pulse";
import { DiagLineView } from "./Diag";
import { logoState, type DiagReport } from "../diag";
import { clockText, countdownText, phaseAt, sessionEnd } from "../auth/sessionEnd";

export interface Hint {
  key: string;
  label: string;
  /** Full description for hover tooltip when label is abbreviated. */
  title?: string;
  /** The binding's key as keyName() spells it ("d", "C-d", "Escape"); a click presses it. */
  press?: string;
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
  /** The selected cluster as GET /api/clusters lists it (status, version); undefined until it is read. */
  cluster?: ClusterInfo;
  /** Opens the cluster picker (the switch button by the cluster name). */
  onCluster?: () => void;
  /** Opens the cluster overview (a click on the cluster name). */
  onOverview?: () => void;
  usage?: Usage;
  /** Cluster usage samples, oldest first, for the pulse charts. */
  usageHistory?: readonly Usage[];
  /** The cluster diagnostic (diag.ts): its last report, whether the last read failed, and what a click does. */
  diag?: DiagReport | null;
  diagFailed?: boolean;
  onDiag?: () => void;
  nsHints: Hint[];
  hints: Hint[];
  onLogout?: () => void;
  /** Opens the personal profile page (:profile). */
  onProfile?: () => void;
  /** Presses a hint's key, for mouse users. */
  onPress?: (key: string) => void;
  /** True while some visible view has been waiting on the API server for > 3s. */
  apiSlow?: boolean;
  /** Terminal tabs (running or not); the header names them only when there are some. */
  terminals?: number;
  /** Shows the terminal area (:term). */
  onTerminals?: () => void;
}

export const ROWS = 6;

/** Order everyday Kubernetes actions first so narrower viewports keep core actions visible. */
const HINT_PRIORITY: Partial<Record<string, number>> = {
  logs: 10,
  shell: 11,
  describe: 12,
  yaml: 13,
  edit: 14,
  delete: 15,
  prevLogs: 16,
  allLogs: 17,
  scale: 18,
  restart: 19,
  portForward: 20,
  debug: 21,
  decode: 22,
  reveal: 23,
  values: 24,
  history: 25,
  rules: 26,
  xray: 27,
  kill: 28,
  setImage: 29,
  markRow: 30,
  help: 40,
  ai: 41,
};

/** The current view's key hints, prioritizing core actions then alphabetical. Hidden actions are left out. */
export function hintsFrom(bs: readonly Binding[], labels: Partial<Record<string, string>> = {}, hidden: readonly string[] = []): Hint[] {
  return bs
    .filter((b) => b.hint && !hidden.includes(b.action))
    .map((b) => ({
      key: displayKey(b.keys[0]!),
      label: labels[b.action] ?? b.hintLabel ?? b.help,
      title: labels[b.action] ?? b.help,
      press: b.keys[0]!,
      prio: HINT_PRIORITY[b.action] ?? 50,
    }))
    .sort((a, b) => a.prio - b.prio || a.label.localeCompare(b.label, "en"))
    .map(({ prio: _, ...h }) => h);
}

/** Top to bottom, then left to right. */
export function columns<T>(hs: readonly T[], rows = ROWS): T[][] {
  const out: T[][] = [];
  for (let i = 0; i < hs.length; i += rows) out.push(hs.slice(i, i + rows));
  return out;
}

function Col(props: { hints: Hint[]; num?: boolean; first?: boolean; onPress?: (key: string) => void }): JSX.Element {
  return (
    <ul class="menu-col" classList={{ "menu-block": !!props.first }}>
      <For each={props.hints}>
        {(h) => (
          <li classList={{ "menu-active": !!h.active }}>
            <button
              type="button"
              class="menu-btn"
              tabindex="-1"
              title={`${h.title ?? h.label} (${h.key})`}
              disabled={!h.press || !props.onPress}
              // Keep the focus on the view, so the keyboard goes on working after a click.
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => h.press && props.onPress?.(h.press)}
            >
              <span class="mk" classList={{ "mk-num": !!props.num }}>
                &lt;{h.key}&gt;
              </span>
              <span class="ml">{h.label}</span>
            </button>
          </li>
        )}
      </For>
    </ul>
  );
}

function UsageRow(props: { name: string; history: readonly Usage[]; now: number | null; key: "cpu" | "mem" }): JSX.Element {
  // n/a: nothing known now (the newest sample has neither value) or ever; why is in the tooltip.
  const na = () => props.now === null && (metricsMissing(props.history) || !props.history.some((u) => u[props.key] !== null));
  return (
    <dd classList={{ na: na() }} data-usage={props.key} title={props.now === null && metricsMissing(props.history) ? NO_METRICS_REASON : undefined}>
      <Show when={!na()} fallback="n/a">
        <Meter name={props.name} samples={props.history.map((u) => u[props.key])} now={props.now} />
      </Show>
    </dd>
  );
}

/** The cluster has no metrics: one short dim line under the charts; its tooltip, or a click on (?), says why. */
function NoMetrics(): JSX.Element {
  const [open, setOpen] = createSignal(false);
  let el!: HTMLSpanElement;
  // Open, it closes on a click elsewhere or Esc.
  createEffect(() => {
    if (!open()) return;
    const away = (e: Event) => !el.contains(e.target as Node) && setOpen(false);
    const esc = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    document.addEventListener("pointerdown", away, true);
    document.addEventListener("keydown", esc, true);
    onCleanup(() => {
      document.removeEventListener("pointerdown", away, true);
      document.removeEventListener("keydown", esc, true);
    });
  });
  return (
    <span ref={el} class="pulse-nometrics" title={NO_METRICS_REASON}>
      no metrics: CPU/MEM n/a{" "}
      <button type="button" class="link pulse-why" tabindex="-1" aria-expanded={open()} aria-label="Why are CPU and memory n/a?" onMouseDown={(e) => e.preventDefault()} onClick={() => setOpen(!open())}>
        (?)
      </button>
      <Show when={open()}>
        <span class="pulse-why-text" role="note" onClick={() => setOpen(false)}>
          {NO_METRICS_REASON}
        </span>
      </Show>
    </span>
  );
}

/** The browser tab title: "<label> · k9w" when the selected cluster has a label (the label first, so it shows in a narrow tab), else "k9w". */
export function tabTitle(label: string | undefined): string {
  const l = visible(label ?? "").trim();
  return l ? `${l} · k9w` : "k9w";
}

/** The installed PWA app name: "k9w - <label>" when the cluster has a label, else "k9w". */
export function pwaTitle(label: string | undefined): string {
  const l = visible(label ?? "").trim();
  return l ? `k9w - ${l}` : "k9w";
}

function updatePwaMetadata(clusterId: string | undefined, label: string | undefined): void {
  if (typeof document === "undefined" || typeof document.querySelector !== "function") return;
  const cleanLabel = visible(label ?? "").trim();
  const title = pwaTitle(cleanLabel);
  const apple = document.querySelector<HTMLMetaElement>('meta[name="apple-mobile-web-app-title"]');
  if (apple) apple.content = title;
  const link = document.querySelector<HTMLLinkElement>('link[rel="manifest"]');
  if (link) {
    let href: string;
    if (clusterId && clusterId !== DEFAULT_CLUSTER) {
      const qs = new URLSearchParams({ cluster: clusterId });
      if (cleanLabel) qs.set("l", cleanLabel);
      href = withBase(`/api/manifest.webmanifest?${qs.toString()}`);
    } else {
      href = withBase(cleanLabel ? `/site.webmanifest?l=${encodeURIComponent(cleanLabel)}` : "/site.webmanifest");
    }
    if (link.getAttribute("href") !== href) link.setAttribute("href", href);
  }
}

export function Header(props: HeaderProps): JSX.Element {
  const me = () => props.me;
  const alert = () => usageAlert(props.usage);
  // k9s appends [RW] or [RO] to the context; k9w adds +shell when exec is on. A viewer is [RO].
  const access = () => {
    const f = me()?.features;
    if (!f) return "";
    const viewer = me()?.access?.role === "viewer";
    return ` [${f.readOnly || viewer ? "RO" : "RW"}${f.exec && !viewer ? "+shell" : ""}]`;
  };
  // The listed name follows a rename; /api/me has the one of when the page loaded.
  const clusterName = () => visible(props.cluster?.displayName || me()?.cluster || "n/a");
  // The browser tab and installed PWA manifest follow the cluster's label.
  createEffect(() => {
    if (typeof document === "undefined") return;
    document.title = tabTitle(props.cluster?.label);
    updatePwaMetadata(props.cluster?.id, props.cluster?.label);
  });
  onCleanup(() => {
    if (typeof document !== "undefined") {
      document.title = "k9w";
      updatePwaMetadata(undefined, undefined);
    }
  });
  // A clock for the countdown, ticking only while there is a session end to count to.
  const [now, setNow] = createSignal(Date.now());
  createEffect(() => {
    if (sessionEnd() === undefined) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    onCleanup(() => clearInterval(t));
  });
  let menuEl: HTMLDivElement | undefined;
  const [hiddenHints, setHiddenHints] = createSignal(0);
  const measureMenu = () => {
    const el = menuEl;
    if (!el || typeof el.querySelectorAll !== "function" || el.clientHeight <= 0) {
      setHiddenHints(0);
      return;
    }
    let hidden = 0;
    for (const col of el.querySelectorAll<HTMLElement>(".menu-col")) {
      if (col.offsetTop >= el.clientHeight - 2 || col.offsetLeft >= el.clientWidth - 2) {
        hidden += col.querySelectorAll("li").length;
      }
    }
    setHiddenHints(hidden);
  };
  createEffect(() => {
    void props.nsHints;
    void props.hints;
    queueMicrotask(measureMenu);
  });
  onMount(() => {
    if (!menuEl || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measureMenu);
    ro.observe(menuEl);
    onCleanup(() => ro.disconnect());
  });
  return (
    <header class={`header ${lookClass(props.cluster?.color)}`}>
      <dl class="info" aria-label="Cluster info">
        {/* The name of the selected cluster: for the primary one, its kubeconfig context ("in-cluster" inside a pod). */}
        <dt>Context:</dt>
        <dd>
          {clusterName()}
          {access()}
          {/* The administrator's mark of this cluster: a "prod" does not look like the lab. */}
          <Show when={props.cluster?.label || lookClass(props.cluster?.color)}>
            <span class="mark-wide">
              {" "}
              <ClusterMark cluster={props.cluster} />
            </span>
          </Show>
        </dd>
        <dt>Cluster:</dt>
        <dd>
          <Show when={props.onOverview} fallback={clusterName()}>
            <button type="button" class="link hdr-cluster" tabindex="-1" title="Cluster overview (:overview)" onMouseDown={(e) => e.preventDefault()} onClick={() => props.onOverview?.()}>
              {clusterName()}
            </button>
          </Show>
          <Show when={props.onCluster}>
            {" "}
            <button type="button" class="link hdr-switch" tabindex="-1" aria-label="Switch cluster" title={`Switch cluster (:ctx), now ${me()?.clusterId ?? "default"}`} onMouseDown={(e) => e.preventDefault()} onClick={() => props.onCluster?.()}>
              ⇄ ▾
            </button>
          </Show>
          <Show when={props.cluster}>
            {(c) => (
              <span class={`cl-status cl-${c().status === "ok" ? "ok" : c().status === "unreachable" ? "bad" : "dim"}`} title={`${c().server}${c().version ? ` ${c().version}` : ""}`}>
                {" "}
                [{statusLabel(c().status)}]
              </span>
            )}
          </Show>
          <Show when={(props.terminals ?? 0) > 0 && props.onTerminals}>
            <button type="button" class="link hdr-terms" tabindex="-1" data-hdr-terms="" title="Terminal tabs: they keep running in the background (:term)" onMouseDown={(e) => e.preventDefault()} onClick={() => props.onTerminals?.()}>
              <svg aria-hidden="true" width="1.15em" height="1.15em" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <rect x="2" y="4" width="20" height="16" rx="3" />
                <path d="m6 9 3 3-3 3m6 0h5" />
              </svg>{" "}
              {props.terminals} {props.terminals === 1 ? "terminal" : "terminals"}
            </button>
          </Show>
        </dd>
        <dt>User:</dt>
        <dd>
          <Show when={me()?.username && props.onProfile} fallback={me()?.username ?? "…"}>
            <button type="button" class="link hdr-user" tabindex="-1" title="Profile (:profile)" onMouseDown={(e) => e.preventDefault()} onClick={() => props.onProfile?.()}>
              {me()!.username}
            </button>
          </Show>
          <Show when={roleLabel(me())}>
            {(r) => (
              <span class="hdr-role" title="Your role on this cluster: you are limited to these namespaces">
                {" "}
                ({r()})
              </span>
            )}
          </Show>
        </dd>
        <dt>K9w Rev:</dt>
        <dd>{me()?.version ?? "n/a"}</dd>
        <dt>K8s Rev:</dt>
        <dd>{me()?.k8sVersion ?? "n/a"}</dd>
        <dt>CPU:</dt>
        <UsageRow name="CPU" key="cpu" history={props.usageHistory ?? []} now={props.usage?.cpu ?? null} />
        <dt>MEM:</dt>
        <UsageRow name="MEM" key="mem" history={props.usageHistory ?? []} now={props.usage?.mem ?? null} />
      </dl>
      <div class="menu-wrap">
        <div ref={menuEl} class="menu" aria-label="Key hints">
          <For each={columns(props.nsHints)}>{(col, i) => <Col hints={col} num first={i() === 0} onPress={props.onPress} />}</For>
          <For each={columns(props.hints)}>{(col, i) => <Col hints={col} first={i() === 0} onPress={props.onPress} />}</For>
        </div>
        <Show when={hiddenHints() > 0}>
          <button
            type="button"
            class="menu-more"
            tabindex="-1"
            title="Show all keys (?)"
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => props.onPress?.("?")}
          >
            +{hiddenHints()} more (&lt;?&gt;)
          </button>
        </Show>
      </div>
      {/* The charts, and under them the one-line cluster diagnostic. */}
      <div class="pulse-col">
        <Pulse history={props.usageHistory ?? []} />
        <div class="pulse-foot">
          <Show when={metricsMissing(props.usageHistory ?? [])}>
            <NoMetrics />
          </Show>
          <Show when={props.onDiag}>
            <DiagLineView report={props.diag ?? null} failed={props.diagFailed ?? false} onOpen={() => props.onDiag?.()} />
          </Show>
        </div>
      </div>
      <span class="sr-only">k9w</span>
      {/* The logo, and under it how long the login has left, counting down, and logout. */}
      <div class="logo-col">
        {/* Like k9s, the logo turns red when the cluster is unreachable or the diagnostic finds
            something critical, and yellow or red with an alert under it when the cluster's CPU or
            memory passes 70% or 90%. */}
        <Logo class={logoState(props.cluster?.status, props.diag ?? null) || (alert() ? `logo-${alert()!.level === "hot" ? "crit" : "warn"}` : "")} />
        <Show when={alert() || props.apiSlow}>
          <div class="logo-alerts">
            <Show when={alert()}>
              {(a) => (
                <span class={`usage-alert ua-${a().level}`} role="status" title="Cluster CPU / memory usage (the CPU and MEM meters): warning from 70%, critical from 90%">
                  {a().text}
                </span>
              )}
            </Show>
            <Show when={props.apiSlow}>
              <span class="usage-alert ua-slow" role="status" data-api-slow="" title="A visible view has been waiting for the Kubernetes API server for more than 3 seconds">
                API server slow
              </span>
            </Show>
          </div>
        </Show>
        {/* A phone has no room for the mark beside the context: it sits under the logo there. */}
        <Show when={props.cluster?.label || lookClass(props.cluster?.color)}>
          <div class="mark-compact">
            <ClusterMark cluster={props.cluster} />
          </div>
        </Show>
        <Show when={props.onDiag}>
          <div class="diag-compact">
            <DiagLineView report={props.diag ?? null} failed={props.diagFailed ?? false} onOpen={() => props.onDiag?.()} />
          </div>
        </Show>
        {/* One line: the countdown, then logout on its right. A phone shows only the time and logout. */}
        <Show when={me()?.mode === "local"}>
          <div class="sess-row">
            <Show when={sessionEnd()}>
              {(end) => (
                <span
                  class="sess-end"
                  classList={{ "sess-warn": phaseAt(end(), now()) === "warn", "sess-over": phaseAt(end(), now()) === "over" }}
                  title={`The session ends at ${clockText(end())} unless you are active before then (a login lasts at most 12 hours); then you sign in again`}
                >
                  <span class="sess-words">session ends in </span>
                  {countdownText(end(), now())}
                </span>
              )}
            </Show>
            <Show when={props.onLogout}>
              <button type="button" class="link logout" tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={() => props.onLogout?.()} title="Sign out (:logout)">
                logout
              </button>
            </Show>
          </div>
        </Show>
      </div>
    </header>
  );
}
