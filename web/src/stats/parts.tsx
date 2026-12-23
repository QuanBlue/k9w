// What the tabs of Admin > Statistics share: the tile, the panel, the names and colours of the
// counted kinds, and the context the section gives its tabs.

import { Show, type JSX } from "solid-js";
import type { Binding, KeyCtx } from "../keys";
import type { StatsAddr } from "../statsAddr";
import type { FilterTarget } from "../views/env";
import type { Range, StatsView } from "./api";

export const OLD_CHART = "Update the k9w chart to 0.19 or later to keep statistics per user.";

/** The colours of the outcomes of a turn, in the order of the bar. */
export const OUTCOMES: { key: string; label: string; color: string }[] = [
  { key: "done", label: "done", color: "var(--on)" },
  { key: "stopped", label: "stopped", color: "var(--dim)" },
  { key: "limit", label: "cut off at the limit", color: "var(--pending)" },
  { key: "blocked", label: "blocked by the guard", color: "var(--kill)" },
  { key: "policy", label: "refused by policy", color: "var(--filter)" },
  { key: "failed", label: "failed", color: "var(--error)" },
];

export const PROPOSALS: { key: string; label: string; color: string }[] = [
  { key: "done", label: "confirmed", color: "var(--on)" },
  { key: "rejected", label: "rejected", color: "var(--dim)" },
  { key: "expired", label: "expired", color: "var(--pending)" },
  { key: "failed", label: "failed", color: "var(--error)" },
];

export const REFUSED: Record<string, string> = { forbidden: "forbidden", protected: "protected namespace", rate_limited: "rate limited", feature_disabled: "feature off" };

/** The kinds of security events, in the order of the groups of the chart. */
export const SEC_GROUPS: { key: string; label: string; color: string; kinds: Record<string, string> }[] = [
  { key: "guess", label: "credential guessing", color: "var(--error)", kinds: { failed_login: "failed login", failed_2fa: "failed 2FA", lockout: "lockout or limit" } },
  { key: "reach", label: "overreach", color: "var(--pending)", kinds: { protected: "protected namespace", forbidden: "forbidden", feature_denied: "feature off" } },
  { key: "odd", label: "abnormal requests", color: "var(--filter)", kinds: { csrf: "bad CSRF token", bad_origin: "foreign origin", bad_session: "dead session", ws_refused: "WebSocket refused", bad_body: "malformed body" } },
  { key: "harm", label: "sabotage and AI", color: "var(--kill)", kinds: { mass_destructive: "mass destructive", ai_misuse: "AI misuse" } },
];

export const secLabel = (kind: string) => SEC_GROUPS.map((g) => g.kinds[kind]).find(Boolean) ?? kind;

/** The record type behind a counted refusal or security kind, for the filter of the Refused tab. */
export function typeOfKind(kind: string): string {
  if (kind === "feature_disabled") return "feature_denied";
  if (kind === "ai_misuse") return "ai_blocked";
  return SEC_GROUPS.find((g) => g.key === "odd")!.kinds[kind] ? "abnormal" : kind;
}

/** "user_overreach" -> "overreach". */
export const flagLabel = (f: string) => f.replace(/^user_/, "").replace(/_/g, " ");

export function Tile(props: { label: string; value: string; sub?: string; tone?: "ok" | "warn" | "err"; note?: string; id?: string }): JSX.Element {
  return (
    <div class="st-tile" classList={{ [`st-${props.tone}`]: !!props.tone }} id={props.id}>
      <div class="st-tile-label">{props.label}</div>
      <div class="st-tile-value">{props.value}</div>
      <Show when={props.sub}>
        <div class="st-tile-sub">{props.sub}</div>
      </Show>
      <Show when={props.note}>
        <div class="st-tile-note">{props.note}</div>
      </Show>
    </div>
  );
}

export function Panel(props: { title: string; sub?: string; wide?: boolean; children: JSX.Element }): JSX.Element {
  return (
    <section class="st-panel" classList={{ "st-wide": props.wide }} aria-label={props.title}>
      <h3 class="st-panel-title">
        {props.title}
        <Show when={props.sub}>
          <span class="st-panel-sub"> {props.sub}</span>
        </Show>
      </h3>
      {props.children}
    </section>
  );
}

/**
 * Where the Overview was when a row left it: back (Esc or the browser) comes to the same range,
 * numbers, scroll position and row instead of the top of a page that loads again.
 */
export interface StatsReturn {
  range: Range;
  zone: string;
  view: StatsView | null;
  scroll: number;
  /** The row clicked: "<list label>\u0000<name>". */
  picked: string;
  at: number;
}

/** The keys of one tab, on top of those of the section. */
export interface TabKeys {
  ctxs: readonly KeyCtx[];
  /** True when the key was handled. */
  act(b: Binding, e: KeyboardEvent): boolean;
  filter?: FilterTarget;
}

/** What the section gives its tabs. */
export interface StatsShell {
  range(): Range;
  /** Rises when the user asks to read again. */
  tick(): number;
  /** The timezone of the days. */
  zone(): string;
  root(): HTMLElement | undefined;
  setBusy(busy: boolean): void;
  /** Registers the keys of the tab shown, until it is disposed. */
  use(keys: TabKeys): void;
  /** Goes to a tab or a user page: "tab" stays on this level, "open" goes down one, "filter" changes the address in place. */
  go(addr: StatsAddr | undefined, how: "tab" | "open" | "filter"): void;
  /** The place of the Overview, kept while one of its rows is followed. */
  keep(place: StatsReturn): void;
  take(): StatsReturn | null;
}
