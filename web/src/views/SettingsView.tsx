// Admin console, Security and Server: the serve flags an admin can change from the web,
// as a form with one row per setting. j/k pick a row, Enter or Space edits (a bool toggles,
// a duration has days/hours/minutes/seconds fields, groups open a checklist), r removes the
// web value, u undoes the row, s saves (after a summary), d discards. A row the deployment sets (Helm
// values; a flag or the environment outside a cluster) is disabled. Saving restarts k9w;
// network settings roll back unless confirmed in time (see settingsStore). Leaving with
// unsaved edits, by any route, asks first (the router's leave guard).

import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { SaveBar } from "../components/SaveBar";
import { Check } from "../components/Check";
import { ADMIN_GROUP, listUsers, type SettingInfo } from "../api";
import {
  cidrListProblem,
  debugImageListProblem,
  durationProblems,
  groupOptions,
  groupsOf,
  GROUP_TITLES,
  isSettingVisible,
  MANAGED_SETTINGS_TEXT,
  needsConfirm,
  normalize,
  PAIRED_KEYS,
  parseList,
  sameValue,
  settingDepth,
  showValue,
  toggleOption,
  takeSettingFocus,
  unsavedTitle,
  valueProblem,
  visibleAncestor,
  type SettingsSection as SectionId,
} from "../adminSettings";
import { formatLocaleDateTime, isValidTimezone, timezoneOptions } from "../timezone";
import { formatNextScan } from "../securitySchedule";
import { ConfirmDialog, LeaveDialog, moveBetweenButtons } from "../components/Dialogs";
import { Banner, Frame } from "../components/Frame";
import { InfoTip } from "../components/InfoTip";
import { Select } from "../components/Select";
import { settingSourceBadge, SourceBadge } from "../components/SourceBadge";
import type { Binding, KeyCtx } from "../keys";
import { DialogBox, Hints } from "../components/MenuBox";
import { useEnv } from "./env";
import { ChoiceField, DurationField, fitsFields, MultiSelect } from "./SettingFields";
import { DebugImagesField, DebugImagesReadOnly } from "./DebugImagesField";
import { SecurityScheduleField } from "./SecurityScheduleField";
import type { SettingsStore } from "./settingsStore";

const TITLES: Record<SectionId, string> = { security: "Security", server: "Server", backup: "Backup" };

const GROUPS_ADMIN_ONLY = "Only members of k9w:super-admin can change the group allowlist.";
const SCAN_SCHEDULE_HELP = "Off keeps manual scans available. Saving a Daily or Weekly edit schedules scans at the selected time in the selected timezone. Existing schedules with no timezone run in UTC and show the local time of their next occurrence. Custom cron uses five fields (minute, hour, day of month, month, day of week) in UTC by default. Add CRON_TZ= followed by an IANA timezone before the fields to use another timezone.";
const inputId = (key: string) => `set-in-${key}`;
const rowId = (key: string) => `set-row-${key}`;

/** The settings whose values come from a known set: the options, and the ones that cannot be turned off. */
function knownOptions(s: SettingInfo, fromUsers: readonly string[]): { options: string[]; required: string[] } | null {
  if (s.key !== "groups") return null;
  return { options: groupOptions(parseList(s.value), parseList(s.default), fromUsers, [ADMIN_GROUP]), required: [ADMIN_GROUP] };
}

/** Small icon button in a settings row's right-side action column (.set-act). */
export interface SettingRowAction {
  icon: string;
  label: string;
  title: string;
  act?: string;
  disabled?: boolean;
  onClick: () => void;
}

/** A read-only info row or custom control row that shares SettingsView's layout and j/k cursor. */
export interface CustomRow {
  /** Unique row suffix: the row DOM id is `set-row-${id}`. */
  id: string;
  /** Row label (.set-key). */
  name: string;
  /** Optional badges beside the label. */
  badge?: JSX.Element;
  /** Optional explanation shown in an inline ⓘ tooltip next to the label. */
  tip?: JSX.Element;
  /** Optional DOM id on the tooltip element (for aria-describedby wiring). */
  tipId?: string;
  /** Optional control id associated with the tooltip. */
  tipFor?: string;
  /** Optional wrapping description (.set-help) kept visible on the row (e.g. status/limits). */
  help?: JSX.Element;
  /** Optional dim metadata line (.set-meta). */
  meta?: JSX.Element;
  /** Optional status, warning, error or block content under meta. */
  note?: JSX.Element;
  /** Optional right-side value or custom control (.set-edit). Omitting it lets the text span columns 2-3. */
  control?: JSX.Element;
  /** Optional small row-level icon actions (.set-act). */
  actions?: readonly SettingRowAction[];
  /** Called on Enter or Space when this row has the j/k cursor. */
  onActivate?: () => void;
  /** Extra class on the row element. */
  class?: string;
  /** Extra data-* attributes on the row element. */
  data?: Readonly<Record<string, string | undefined>>;
}

/** A section of custom / read-only rows rendered with the uppercase orange .set-group-title heading. */
export interface CustomSection {
  id: string;
  title: string;
  before?: JSX.Element;
  rows?: readonly CustomRow[];
  after?: JSX.Element;
  data?: Readonly<Record<string, string | undefined>>;
}

export interface SettingsViewApi {
  focusRow(id: string): void;
  focusFirstSetting(): void;
  focusList(): void;
}

type NavItem = { kind: "custom"; id: string; row: CustomRow } | { kind: "setting"; id: string; s: SettingInfo };

/** The Helm values key of a setting the chart sets, for the badge's helm upgrade --set hint. */
const SETTING_HELM_KEYS: Readonly<Record<string, string>> = {
  "read-only": "features.readOnly",
  "feature-exec": "features.exec",
  "feature-secret-reveal": "features.secretReveal",
  "feature-port-forward": "features.portForward",
  "feature-debug": "features.debug",
  "feature-ai": "ai.enabled",
  "debug-images": "debug.images",
  "debug-sysadmin-profile": "debug.sysadminProfile",
  "debug-node-role": "debug.nodeRole",
  "debug-pod-ttl": "debug.podTTL",
  "session-idle-timeout": "auth.sessionIdleTimeout",
  "session-absolute-timeout": "auth.sessionAbsoluteTimeout",
  "exec-idle-timeout": "execIdleTimeout",
  "security-schedule": "security.schedule",
  "state-read-timeout": "state.readTimeout",
  "state-unreadable-after": "state.unreadableAfter",
  "log-level": "logLevel",
  "timezone": "timezone",
  groups: "auth.groups",
};

export function SettingsSection(props: {
  store: SettingsStore;
  section: SectionId;
  /** Override the frame and help title (defaults to the section title). */
  title?: string;
  /** Primary key context (defaults to "settings"). */
  keyCtx?: KeyCtx;
  /** Key shown in the "remove web value" tooltip (defaults to "r"). */
  resetKey?: string;
  /** Hide the store's settings rows and SaveBar buttons (e.g. for non-super-admin viewers). */
  hideSettings?: boolean;
  /** Extra banners shown above the settings wrap. */
  topBanners?: JSX.Element;
  /** Custom sections rendered before the store's settings groups, inside the scrolling list. */
  beforeSections?: readonly CustomSection[];
  /** Custom rows appended at the end of the store's settings group (navigable with j/k). */
  settingsAfterRows?: readonly CustomRow[];
  /** Custom sections rendered after the store's settings groups, inside the scrolling list. */
  afterSections?: readonly CustomSection[];
  /** Imperative cursor helpers (e.g. jump to the first storage setting row). */
  api?: (a: SettingsViewApi) => void;
  /** Esc goes here instead of back in the history (a form inside another section); unsaved edits ask first. */
  onBack?: () => void;
  /** More key contexts, and their actions: onAct returns true when it took the key. */
  extraCtxs?: readonly KeyCtx[];
  onAct?: (b: Binding, e?: KeyboardEvent) => boolean;
  /** Optional pre-save check (e.g. connection test); return false to abort save. */
  beforeSave?: () => Promise<boolean> | boolean;
  /** Shown at the end of the scrolling list. */
  below?: JSX.Element;
}): JSX.Element {
  const env = useEnv();
  const st = props.store;
  const inCluster = () => !!env.me.inCluster || !!st.state()?.live || !!st.state()?.helm;
  const pageTitle = () => props.title ?? TITLES[props.section];
  const resetKey = () => props.resetKey ?? "r";
  /** The group allowlist is for k9w:super-admin to change: a group in it can have a row with cluster-admin rights. */
  const adminOnly = (s: SettingInfo) => s.key === "groups" && !env.me.groups.includes(ADMIN_GROUP);
  const rowReadOnly = (s: SettingInfo) => st.readOnly() || !!s.readOnly;
  // A row the deployment sets (Helm values; a flag or the environment outside a cluster) is
  // disabled: the console cannot change it and the server refuses to. A web value stored before
  // this rule still applies and can be removed (r / ×).
  const rowHelmSet = (s: SettingInfo) => !props.hideSettings && !rowReadOnly(s) && !!s.deploymentSet;
  const helmSetHint = (s: SettingInfo) => {
    const key = SETTING_HELM_KEYS[s.key];
    if (inCluster()) return key ? `${s.key} is set by Helm (${key}): change it with helm upgrade --set ${key}=…` : `${s.key} is set by Helm: change it with helm upgrade --set`;
    return `${s.key} is set by ${s.source === "env" ? "the environment" : "a flag"}: change it there and restart k9w`;
  };
  let list!: HTMLDivElement;
  const [selIdx, setSelIdx] = createSignal(0);
  const [selId, setSelId] = createSignal<string | null>(null);
  const [wantSetting, setWantSetting] = createSignal(false);
  const [picking, setPicking] = createSignal<string | null>(null);
  const [editingSecrets, setEditingSecrets] = createSignal<Record<string, boolean>>({});
  const [userGroups, setUserGroups] = createSignal<string[]>([]);
  const [leave, setLeave] = createSignal<{ go: () => void } | null>(null);
  let lastState: ReturnType<SettingsStore["state"]> = null;
  createEffect(() => {
    const cur = st.state();
    if (cur !== lastState) {
      lastState = cur;
      setEditingSecrets({});
    }
  });
  createEffect(() => {
    const listItems = items();
    if (!st.state() || listItems.length === 0) return;
    const target = takeSettingFocus();
    if (!target) return;
    const focusKey = visibleAncestor(target, st.state()?.settings ?? [], st.edits());
    const idx = listItems.findIndex((x) => x.id === focusKey);
    if (idx >= 0) {
      setSel(idx);
      queueMicrotask(() => {
        list?.focus({ preventScroll: true });
        document.getElementById(rowId(focusKey))?.scrollIntoView({ block: "center" });
      });
    }
  });

  const groups = createMemo(() => (props.hideSettings ? [] : groupsOf(props.section, st.state()?.settings ?? [])));
  const allFlat = createMemo(() => groups().flatMap((g) => g.items));
  const isRowVisible = (key: string) => isSettingVisible(key, st.state()?.settings ?? [], st.edits());
  const flat = createMemo(() => allFlat().filter((s) => isRowVisible(s.key)));
  const items = createMemo<NavItem[]>(() => [
    ...(props.beforeSections ?? []).flatMap((sec) => (sec.rows ?? []).map((row): NavItem => ({ kind: "custom", id: row.id, row }))),
    ...flat().map((s): NavItem => ({ kind: "setting", id: s.key, s })),
    ...(props.settingsAfterRows ?? []).map((row): NavItem => ({ kind: "custom", id: row.id, row })),
    ...(props.afterSections ?? []).flatMap((sec) => (sec.rows ?? []).map((row): NavItem => ({ kind: "custom", id: row.id, row }))),
  ]);
  const sel = createMemo(() => {
    const listItems = items();
    if (listItems.length === 0) return 0;
    const id = selId();
    if (id !== null) {
      const found = listItems.findIndex((x) => x.id === id);
      if (found >= 0) return found;
    }
    return Math.min(selIdx(), listItems.length - 1);
  });
  function setSel(i: number) {
    const listItems = items();
    const clamped = listItems.length ? Math.min(Math.max(i, 0), listItems.length - 1) : 0;
    setWantSetting(false);
    setSelIdx(clamped);
    setSelId(listItems[clamped]?.id ?? null);
  }
  const indexOfId = (id: string) => items().findIndex((x) => x.id === id);
  const currentItem = (): NavItem | undefined => items()[sel()];
  const dirty = (s: SettingInfo) => st.changes().some((c) => c.key === s.key);
  const edited = (s: SettingInfo) => st.edits()[s.key];
  const valueOf = (s: SettingInfo) => {
    const e = edited(s);
    return e === undefined || e === null ? s.value : e;
  };
  const isOn = (s: SettingInfo) => normalize("bool", valueOf(s)) === "true";
  const count = () => st.changes().length;
  const durProblems = createMemo(() => durationProblems(st.state()?.settings ?? [], st.edits()));

  const focusList = () => queueMicrotask(() => list?.focus({ preventScroll: true }));
  onMount(() => {
    if (!document.querySelector("[data-modal]") && !document.activeElement?.closest?.(".admin-side")) focusList();
  });

  // The groups users have are choices for the allowlist; the allowlist itself is what the server lists.
  onMount(async () => {
    if (props.section !== "security") return;
    try {
      const r = await listUsers({ background: true });
      setUserGroups([...r.groups, ...r.users.flatMap((u) => u.groups)]);
    } catch {
      // the allowlist and the defaults are still offered
    }
  });

  // Leaving with unsaved edits, by any route (section, Esc, a command, the browser's back and
  // forward) asks first; closing or reloading the tab gets the browser's own prompt.
  onMount(() => {
    const off = env.router?.setGuard?.((_to, go) => {
      if (count() === 0) return true;
      setPicking(null);
      setLeave({ go });
      return false;
    });
    const unload = (e: BeforeUnloadEvent) => {
      if (count() === 0) return;
      e.preventDefault();
      e.returnValue = "";
    };
    if (typeof window !== "undefined") window.addEventListener?.("beforeunload", unload);
    onCleanup(() => {
      off?.();
      if (typeof window !== "undefined") window.removeEventListener?.("beforeunload", unload);
    });
  });

  function move(to: number, block: ScrollLogicalPosition = "nearest") {
    const listItems = items();
    const n = listItems.length;
    if (n === 0) return;
    const i = Math.min(Math.max(to, 0), n - 1);
    setSel(i);
    document.getElementById(rowId(listItems[i]!.id))?.scrollIntoView({ block });
  }

  props.api?.({
    focusRow(id: string) {
      const i = indexOfId(id);
      if (i >= 0) move(i);
      focusList();
    },
    focusFirstSetting() {
      const i = items().findIndex((x) => x.kind === "setting");
      if (i >= 0) move(i, "start");
      else setWantSetting(true);
      focusList();
    },
    focusList,
  });

  createEffect(() => {
    if (!wantSetting()) return;
    const i = items().findIndex((x) => x.kind === "setting");
    if (i >= 0) move(i, "start");
  });

  function toggle(s: SettingInfo) {
    st.edit(s, isOn(s) ? "false" : "true");
  }

  function editRow(s: SettingInfo) {
    if (rowReadOnly(s)) return env.flash(s.readOnlyReason || st.state()?.hint || MANAGED_SETTINGS_TEXT, "warn");
    if (rowHelmSet(s)) return env.flash(helmSetHint(s), "warn");
    if (s.kind === "bool") return toggle(s);
    if (edited(s) === null) st.unedit(s.key);
    if (s.kind === "secret" && s.set) setEditingSecrets((p) => ({ ...p, [s.key]: true }));
    if (s.options?.length || knownOptions(s, userGroups())) return setPicking(s.key);
    queueMicrotask(() => {
      const el = document.getElementById(inputId(s.key)) as HTMLInputElement | null;
      el?.focus();
      el?.select?.();
    });
  }

  /** The row and the one set and removed with it (the access key id and its secret). */
  const withPair = (s: SettingInfo): SettingInfo[] => {
    const other = PAIRED_KEYS[s.key];
    const o = other ? flat().find((x) => x.key === other) : undefined;
    return o ? [s, o] : [s];
  };

  function toggleReset(s: SettingInfo) {
    if (rowReadOnly(s)) return env.flash(s.readOnlyReason || st.state()?.hint || MANAGED_SETTINGS_TEXT, "warn");
    if (edited(s) === null) return withPair(s).forEach((x) => st.unedit(x.key));
    if (s.source !== "web") {
      const from =
        s.source === "default"
          ? "the default"
          : s.source === "helm"
            ? "Helm values"
            : s.source === "env"
              ? "the environment"
              : "a flag";
      return env.flash(
        inCluster()
          ? `${s.key} has no console override to remove: it comes from ${from}.`
          : `${s.key} has no web value to remove: it comes from ${from}. ↺ default sets the default instead`,
        "warn",
      );
    }
    for (const x of withPair(s)) {
      st.edit(x, null);
      if (x.kind === "secret") setEditingSecrets((p) => ({ ...p, [x.key]: false }));
    }
  }

  const atDefault = (s: SettingInfo) => edited(s) !== null && sameValue(s.kind, valueOf(s), s.default);

  function undo(s: SettingInfo) {
    if (!dirty(s)) return env.flash(`${s.key} has no edit to undo`, "warn");
    st.unedit(s.key);
    if (s.kind === "secret") setEditingSecrets((p) => ({ ...p, [s.key]: false }));
    if (picking() === s.key) setPicking(null);
  }

  function act(b: Binding, e?: KeyboardEvent) {
    if (props.onAct?.(b, e)) return;
    if (b.action === "settingEdit") {
      const btn = (e?.target as { closest?: (s: string) => { click?: () => void } | null } | undefined)?.closest?.("button");
      if (btn?.click) {
        btn.click();
        return;
      }
    }
    const cur = currentItem();
    const s = cur?.kind === "setting" ? cur.s : undefined;
    // Custom rows (e.g. export, import, restore from bucket, Secret history) activate even when settings are read-only.
    if (b.action === "settingEdit" && cur?.kind === "custom") {
      cur.row.onActivate?.();
      return;
    }
    // A cluster's settings are the chart's: moving and reading work, nothing edits.
    if ((props.hideSettings || st.readOnly()) && b.action.startsWith("setting")) return env.flash(st.state()?.hint || MANAGED_SETTINGS_TEXT, "warn");
    switch (b.action) {
      case "down":
        return move(sel() + 1);
      case "up":
        return move(sel() - 1);
      case "top":
        return move(0);
      case "bottom":
        return move(items().length - 1);
      case "pageDown":
        return move(sel() + 5);
      case "pageUp":
        return move(sel() - 5);
      case "settingEdit":
        return s && editRow(s);
      case "settingReset":
        return s && toggleReset(s);
      case "settingUndo":
        return s && undo(s);
      case "settingSave":
        return void requestSaveValidated();
      case "settingDiscard":
        if (count() === 0) return env.flash("no edits to discard", "warn");
        st.discard();
        setEditingSecrets({});
        return env.flash("edits discarded");
      case "escape":
        if (props.onBack) {
          if (count() === 0) return props.onBack();
          setPicking(null);
          return setLeave({ go: props.onBack });
        }
        // With unsaved edits the router's guard asks first.
        return env.back();
    }
  }

  createEffect(() =>
    env.setView({
      ctxs: ["global", "nav", props.keyCtx ?? "settings", ...(props.extraCtxs ?? [])],
      labels: {},
      helpTitle: pageTitle(),
      act,
    }),
  );

  /** What is wrong with the row's edited value, as a sentence; "" when nothing. The server decides on save. */
  const problemOf = (s: SettingInfo): string => {
    const e = edited(s);
    if (e === undefined || e === null) return "";
    if (s.kind === "duration") {
      const limit = durProblems()[s.key];
      if (limit) return `Must be ${limit}.`;
      const p = fitsFields(s.value) ? "" : valueProblem(s, e);
      return p ? `Expected ${p}.` : "";
    }
    if (s.options?.length) {
      const p = valueProblem(s, e);
      return p ? `Expected ${p}.` : "";
    }
    if (s.key === "trusted-proxies") {
      const p = cidrListProblem(e);
      return p ? `${p}.` : "";
    }
    if (s.key === "debug-images") {
      const p = debugImageListProblem(e);
      return p ? `${p}.` : "";
    }
    if (s.key === "timezone" && !isValidTimezone(e)) {
      return "Expected an IANA timezone (e.g. Asia/Ho_Chi_Minh, UTC) or empty for browser local.";
    }
    if (s.kind === "cron" && !e.trim()) {
      return "Enter a cron expression or choose Off.";
    }
    if (s.key === "external-url" && e.trim() !== "") {
      try {
        const u = new URL(e.trim());
        if ((u.protocol !== "http:" && u.protocol !== "https:") || !u.host) {
          return "Enter an http:// or https:// URL.";
        }
      } catch {
        return "Enter an http:// or https:// URL.";
      }
    }
    if (s.key === "listen") {
      const v = e.trim();
      const m = /^(?:\[[^\]]+\]|[^:]+)?:(\d{1,5})$/.exec(v);
      const port = m ? Number(m[1]) : 0;
      if (!v || !m || port < 1 || port > 65535) {
        return "Enter host:port or :port (1-65535).";
      }
    }
    return "";
  };

  const firstProblem = () => {
    for (const s of allFlat()) {
      if (!dirty(s)) continue;
      const p = problemOf(s);
      if (p) return { s, p };
    }
    return null;
  };
  const hasProblem = createMemo(() => firstProblem() !== null);

  async function requestSaveValidated(after?: () => void) {
    const bad = firstProblem();
    if (bad) {
      const target = visibleAncestor(bad.s.key, st.state()?.settings ?? [], st.edits());
      const idx = indexOfId(target);
      if (idx >= 0) setSel(idx);
      env.flash(`${bad.s.key}: ${bad.p}`, "err");
      return;
    }
    if (props.beforeSave && !(await props.beforeSave())) return;
    st.requestSave(after);
  }

  const renderCustomRow = (row: CustomRow) => {
    const i = () => indexOfId(row.id);
    const selectRow = () => {
      const idx = i();
      if (idx >= 0) setSel(idx);
    };
    return (
      <div
        id={rowId(row.id)}
        class={`set-row ${row.control === undefined ? "set-row-info" : ""} ${row.class ?? ""}`.trim()}
        role="group"
        aria-labelledby={`${rowId(row.id)}-name`}
        aria-selected={i() === sel() ? true : undefined}
        classList={{ "set-sel": i() === sel() }}
        {...row.data}
        onClick={(e) => {
          selectRow();
          if (!(e.target as HTMLElement).closest("input, button, a, [data-menu], [data-popup], .k-cmb")) focusList();
        }}
        onDblClick={() => {
          if (!row.onActivate) return;
          selectRow();
          row.onActivate();
        }}
      >
        <span class="set-mark" aria-hidden="true">
          {i() === sel() ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <span id={`${rowId(row.id)}-name`} class="set-key">
              {row.name}
            </span>
            <Show when={row.tip}>
              <InfoTip id={row.tipId} for={row.tipFor} label={`Info for ${row.name}`} text={row.tip!} />
            </Show>
            {row.badge}
          </div>
          <Show when={row.help || row.meta || row.note}>
            <div class="set-sub">
              <Show when={row.help}>
                <span class="set-help">{row.help}</span>
              </Show>
              <Show when={row.meta}>
                <span class="set-meta">{row.meta}</span>
              </Show>
              {row.note}
            </div>
          </Show>
        </div>
        <Show when={row.control !== undefined}>
          <span class="set-edit">{row.control}</span>
        </Show>
        <span class="set-act">
          <For each={row.actions ?? []}>
            {(a) => (
              <button
                type="button"
                class="tool set-ico"
                tabindex="-1"
                disabled={a.disabled}
                title={a.title}
                aria-label={a.label}
                data-act={a.act}
                onMouseDown={(e) => e.preventDefault()}
                onClick={(e) => {
                  e.stopPropagation();
                  selectRow();
                  a.onClick();
                }}
              >
                {a.icon}
              </button>
            )}
          </For>
        </span>
      </div>
    );
  };

  const renderCustomSection = (sec: CustomSection) => (
    <section class="set-group" aria-label={sec.title} {...sec.data}>
      <h3 class="set-group-title">{sec.title}</h3>
      {sec.before}
      <For each={sec.rows ?? []}>{renderCustomRow}</For>
      {sec.after}
    </section>
  );

  return (
    <Frame title={{ name: pageTitle(), count: count() > 0 ? `${count()} edited` : undefined }}>
      {props.topBanners}
      <Show when={!props.hideSettings && st.loadError()}>
        <Banner level="err">{st.loadError()}</Banner>
      </Show>
      <Show when={!props.hideSettings && !st.state() && !st.loadError()}>
        <Banner level="info">Loading the settings…</Banner>
      </Show>
      <Show when={!props.hideSettings && st.readOnly()}>
        <Banner level="info">{st.state()?.hint || MANAGED_SETTINGS_TEXT}</Banner>
      </Show>
      <Show when={!props.hideSettings && st.state()?.ignored?.length}>
        <Banner level="warn">
          This version of k9w does not know these saved settings, so they are not applied (they stay in the file): {st.state()!.ignored!.join(", ")}
        </Banner>
      </Show>
      <Show when={!props.hideSettings && st.state()?.setAside}>
        <Banner level="warn">
          An earlier settings file could not be used and was moved to {st.state()!.setAside}. Check the values here, then delete or rename that file.
        </Banner>
      </Show>
      <For each={props.hideSettings ? [] : (st.state()?.warnings ?? [])}>
        {(w) => <Banner level="warn">{w}</Banner>}
      </For>
      <div class="set-wrap">
      <Show when={!props.hideSettings && !st.readOnly() && st.state()?.live && st.state()?.hint}>
        <p class="set-note">
          <span aria-hidden="true">ⓘ </span>{st.state()!.hint}
        </p>
      </Show>
      <Show when={props.section === "server" && !st.readOnly() && !st.state()?.live}>
        <p class="set-note">
          <span aria-hidden="true">ⓘ </span>Network settings (listen, external-url, trusted-proxies) restart k9w and roll back unless confirmed within 60 s.
        </p>
      </Show>
      <div
        id="settings-list"
        ref={list}
        class="set-list"
        tabindex="0"
        role="group"
        aria-label={`${pageTitle()} settings`}
        aria-activedescendant={currentItem() ? rowId(currentItem()!.id) : undefined}
      >
        <For each={props.beforeSections ?? []}>{renderCustomSection}</For>
        <For each={groups()}>
          {(g, gi) => (
            <section class="set-group" aria-label={GROUP_TITLES[g.group]}>
              <h3 class="set-group-title">{GROUP_TITLES[g.group]}</h3>
              <For each={g.items}>
                {(s) => {
                  const i = () => indexOfId(s.key);
                  const reset = () => edited(s) === null;
                  const problem = () => problemOf(s);
                  const known = () => knownOptions(s, userGroups());
                  const helpId = `${rowId(s.key)}-help`;
                  const desc = () => {
                    const d = describe(s.help);
                    return s.kind === "cron" ? { ...d, text: SCAN_SCHEDULE_HELP } : d;
                  };
                  const describedBy = () => (desc().text ? helpId : undefined);
                  const depth = settingDepth(s.key);
                  const selectRow = () => setSel(i());
                  /** Disabled: staged removal, or a value the deployment sets. */
                  const off = () => reset() || rowHelmSet(s);
                  return (
                    <Show when={isRowVisible(s.key)}>
                    <div
                      id={rowId(s.key)}
                      class="set-row"
                      role="group"
                      aria-labelledby={`${rowId(s.key)}-name`}
                      aria-selected={i() === sel() ? true : undefined}
                      data-depth={depth > 0 ? String(depth) : undefined}
                      classList={{
                        "set-sel": i() === sel(),
                        "set-dirty": dirty(s),
                        "set-row-block": s.kind === "json-list",
                        "set-row-child": depth > 0,
                        "set-row-child-2": depth > 1,
                      }}
                      onClick={(e) => {
                        setSel(i());
                        if (!(e.target as HTMLElement).closest("input, button, [data-menu], [data-popup], .k-cmb")) focusList();
                      }}
                    >
                      <span class="set-mark" aria-hidden="true">
                        {i() === sel() ? "▶" : ""}
                      </span>
                      <div class="set-id">
                        <div class="set-head">
                          <label id={`${rowId(s.key)}-name`} class="set-key" for={s.kind === "bool" ? undefined : inputId(s.key)}>
                            {s.kind === "cron" ? "Scan schedule" : s.key}
                          </label>
                          <Show when={desc().text}>
                            <InfoTip id={helpId} for={inputId(s.key)} label={`Info for ${s.key}`} text={desc().text} data={{ "data-setting-help": s.key }} />
                          </Show>
                          {(() => {
                            const b = settingSourceBadge(s.source, { readOnly: rowReadOnly(s), inCluster: inCluster() });
                            return (
                              <SourceBadge
                                state={b.state}
                                inCluster={inCluster()}
                                localKind={b.localKind}
                                secretName={inCluster() ? "k9w-settings" : undefined}
                                helmKey={SETTING_HELM_KEYS[s.key]}
                                baselineValue={s.source === "web" ? showValue(s.kind, s.default) : undefined}
                                tip={s.readOnly && s.readOnlyReason ? s.readOnlyReason : undefined}
                              />
                            );
                          })()}
                          <Show when={s.confirm && !rowReadOnly(s) && !st.state()?.live}>
                            <span class="set-tag" title="Changing it restarts k9w and needs a confirmation within 60 s, or it rolls back">
                              restart
                            </span>
                          </Show>
                          <Show when={dirty(s)}>
                            <span class="set-edited" title="Edited, not saved yet">
                              ● edited
                            </span>
                          </Show>
                        </div>
                        <div class="set-sub">
                          <Show when={adminOnly(s)}>
                            <span class="set-help" role="note">
                              {GROUPS_ADMIN_ONLY}
                            </span>
                          </Show>
                          <Show when={s.note}>
                            <span class="set-help set-from" data-note>
                              {s.note}
                            </span>
                          </Show>
                          <Show when={s.kind === "cron"}>
                            <Show when={s.next} fallback={s.value === "off" ? <span class="set-help">Manual scans only</span> : undefined}>
                              {(next) => (
                                <span class="set-help">
                                  {dirty(s) ? "Next scan on the saved schedule" : "Next scan"} {formatNextScan(next())}
                                </span>
                              )}
                            </Show>
                          </Show>
                          <span class="set-meta">
                            <Show when={desc().env}>{(e) => <span>{e()} · </span>}</Show>
                            <span>
                              {inCluster() ? "Helm" : "default"} {showValue(s.kind, s.default)}
                            </span>
                            <Show when={reset()}>
                              <span class="set-was">
                                {inCluster() ? " · will revert to Helm on Save" : " · falls back to the flag, environment or default"}
                              </span>
                            </Show>
                            <Show when={dirty(s) && !reset()}>
                              <span class="set-was"> · was {s.kind === "secret" ? (s.set ? "set" : "not set") : showValue(s.kind, s.value)}</span>
                            </Show>
                            <Show when={s.readOnly && s.readOnlyReason}>
                              <span> · {s.readOnlyReason}</span>
                            </Show>
                          </span>
                          <Show when={inCluster() && s.key === "feature-debug" && normalize("bool", s.default) === "false" && isOn(s) && !reset()}>
                            <span class="set-help set-note-warn" role="note" data-helm-rbac-warn="feature-debug">
                              ⚠ Helm was installed with <code>features.debug=false</code>, so the pod ServiceAccount lacks <code>pods/ephemeralcontainers</code> RBAC. Run <code>helm upgrade --set features.debug=true</code> to grant it.
                            </span>
                          </Show>
                          <Show when={problem() && s.kind !== "json-list"}>
                            <span class="set-problem" role="alert">
                              {problem()}
                            </span>
                          </Show>
                        </div>
                      </div>
                      <Show
                        when={!rowReadOnly(s)}
                        fallback={
                          <span class="set-edit">
                            <Show
                              when={s.kind !== "json-list"}
                              fallback={<DebugImagesReadOnly value={s.value} />}
                            >
                              <span
                                class="set-value"
                                classList={{
                                  "set-val-on": s.kind === "bool" && showValue(s.kind, s.value) === "on",
                                  "set-val-off": s.kind === "bool" && showValue(s.kind, s.value) === "off",
                                }}
                              >
                                {s.kind === "secret" ? (s.set ? "set" : "not set") : showValue(s.kind, s.value)}
                              </span>
                            </Show>
                          </span>
                        }
                      >
                      <span class="set-edit">
                        <Show
                          when={s.kind !== "cron"}
                          fallback={
                            <SecurityScheduleField
                              id={inputId(s.key)}
                              value={valueOf(s)}
                              disabled={off()}
                              describedBy={describedBy()}
                              onChange={(v) => st.edit(s, v)}
                              onFocus={selectRow}
                              onDone={focusList}
                            />
                          }
                        >
                        <Show
                          when={s.kind !== "json-list"}
                          fallback={
                            <DebugImagesField
                              id={inputId(s.key)}
                              value={valueOf(s)}
                              disabled={off()}
                              describedBy={describedBy()}
                              onChange={(v) => st.edit(s, v)}
                              onFocus={selectRow}
                              onDone={focusList}
                            />
                          }
                        >
                        <Show
                          when={s.kind !== "bool"}
                          fallback={
                            <Check
                              id={inputId(s.key)}
                              class={`set-bool ${isOn(s) ? "set-bool-on" : "set-bool-off"}`}
                              checked={isOn(s)}
                              disabled={off() || adminOnly(s)}
                              tabIndex={-1}
                              enterToggles
                              aria-labelledby={`${rowId(s.key)}-name`}
                              aria-describedby={describedBy()}
                              onMouseDown={(e) => e.preventDefault()}
                              onChange={() => {
                                setSel(i());
                                toggle(s);
                                focusList();
                              }}
                            />
                          }
                        >
                          <Show
                            when={s.kind === "duration" && fitsFields(s.value)}
                            fallback={
                              <Show
                                when={s.options?.length ? s.options : undefined}
                                fallback={
                              <Show
                                when={known()}
                                fallback={
                                  <Show
                                    when={!(s.kind === "secret" && s.set && !editingSecrets()[s.key] && (edited(s) === undefined || edited(s) === null))}
                                    fallback={
                                      <span class="sec-masked-row">
                                        <span class="sec-masked" aria-label={`${s.key} is set`}>
                                          ••••••••••••
                                        </span>
                                        <button
                                          type="button"
                                          class="btn sec-masked-edit"
                                          tabindex="-1"
                                          disabled={off()}
                                          aria-label={`Edit ${s.key}`}
                                          onMouseDown={(e) => e.preventDefault()}
                                          onClick={() => {
                                            selectRow();
                                            setEditingSecrets((p) => ({ ...p, [s.key]: true }));
                                          }}
                                        >
                                          &lt;Edit&gt;
                                        </button>
                                      </span>
                                    }
                                  >
                                    <Show
                                      when={s.key === "timezone"}
                                      fallback={
                                        <span class={s.kind === "secret" && s.set ? "sec-masked-editor" : undefined}>
                                          <input
                                            id={inputId(s.key)}
                                            class="set-input"
                                            type={s.kind === "secret" ? "password" : "text"}
                                            value={valueOf(s)}
                                            disabled={off()}
                                            autocomplete={s.kind === "secret" ? "new-password" : "off"}
                                            autocapitalize="off"
                                            spellcheck={false}
                                            placeholder={s.kind === "list" ? "comma-separated" : s.kind === "secret" ? (s.set ? "stored · type to replace" : "not set") : ""}
                                            aria-describedby={describedBy()}
                                            aria-invalid={problem() !== ""}
                                            onFocus={selectRow}
                                            onInput={(e) => st.edit(s, e.currentTarget.value)}
                                            onKeyDown={(e) => {
                                              if (e.key === "Enter" || e.key === "Escape" || e.key === "Tab") {
                                                e.preventDefault();
                                                focusList();
                                              }
                                            }}
                                          />
                                          <Show when={s.kind === "secret" && s.set && editingSecrets()[s.key]}>
                                            <button
                                              type="button"
                                              class="btn btn-dim sec-masked-cancel"
                                              tabindex="-1"
                                              disabled={off()}
                                              aria-label={`Cancel editing ${s.key}`}
                                              onMouseDown={(e) => e.preventDefault()}
                                              onClick={() => {
                                                selectRow();
                                                st.unedit(s.key);
                                                setEditingSecrets((p) => ({ ...p, [s.key]: false }));
                                                focusList();
                                              }}
                                            >
                                              &lt;Cancel&gt;
                                            </button>
                                          </Show>
                                        </span>
                                      }
                                    >
                                      <Select
                                        id={inputId(s.key)}
                                        value={valueOf(s)}
                                        options={timezoneOptions(valueOf(s))}
                                        disabled={off()}
                                        aria-labelledby={`${rowId(s.key)}-name`}
                                        aria-describedby={describedBy()}
                                        aria-invalid={problem() !== ""}
                                        onFocus={selectRow}
                                        onChange={(v) => {
                                          selectRow();
                                          st.edit(s, v);
                                          focusList();
                                        }}
                                        onKeyDown={(e) => {
                                          if (e.key === "Escape" || e.key === "Tab") {
                                            e.preventDefault();
                                            focusList();
                                          }
                                        }}
                                      />
                                    </Show>
                                  </Show>
                                }
                              >
                                {(k) => (
                                  <MultiSelect
                                    id={inputId(s.key)}
                                    label={s.key}
                                    options={k().options}
                                    selected={toggleOption(k().options, parseList(valueOf(s)), "", k().required)}
                                    required={k().required}
                                    disabled={off() || adminOnly(s)}
                                    open={picking() === s.key}
                                    describedBy={describedBy()}
                                    onFocus={selectRow}
                                    onToggle={(o) => {
                                      selectRow();
                                      if (k().required.includes(o)) return;
                                      st.edit(s, toggleOption(k().options, parseList(valueOf(s)), o, k().required).join(","));
                                    }}
                                    onOpen={() => {
                                      selectRow();
                                      setPicking(s.key);
                                    }}
                                    onClose={() => {
                                      setPicking(null);
                                      focusList();
                                    }}
                                  />
                                )}
                              </Show>
                                }
                              >
                                {(opts) => (
                                  <ChoiceField
                                    id={inputId(s.key)}
                                    label={s.key}
                                    options={opts()}
                                    value={valueOf(s)}
                                    disabled={off()}
                                    open={picking() === s.key}
                                    describedBy={describedBy()}
                                    invalid={problem() !== ""}
                                    onFocus={selectRow}
                                    onPick={(o) => {
                                      selectRow();
                                      st.edit(s, o);
                                    }}
                                    onOpen={() => {
                                      selectRow();
                                      setPicking(s.key);
                                    }}
                                    onClose={() => {
                                      setPicking(null);
                                      focusList();
                                    }}
                                  />
                                )}
                              </Show>
                            }
                          >
                            <DurationField
                              id={inputId(s.key)}
                              value={valueOf(s)}
                              disabled={off()}
                              describedBy={describedBy()}
                              invalid={problem() !== ""}
                              onChange={(v) => st.edit(s, v)}
                              onFocus={selectRow}
                              onDone={focusList}
                            />
                          </Show>
                        </Show>
                        </Show>
                        </Show>
                      </span>
                        <span class="set-act">
                          <Show
                            when={inCluster()}
                            fallback={
                              <>
                                <button
                                  type="button"
                                  class="tool set-ico"
                                  tabindex="-1"
                                  disabled={off() || adminOnly(s) || s.kind === "secret" || atDefault(s) || (!dirty(s) && s.source !== "web" && sameValue(s.kind, s.value, s.default))}
                                  title={adminOnly(s) ? GROUPS_ADMIN_ONLY : `Reset to default: set the edit to ${showValue(s.kind, s.default)}`}
                                  aria-label={`Reset ${s.key} to default`}
                                  onMouseDown={(e) => e.preventDefault()}
                                  onClick={() => {
                                    selectRow();
                                    st.edit(s, s.default);
                                  }}
                                >
                                  ↺
                                </button>
                                <button
                                  type="button"
                                  class="tool set-ico"
                                  tabindex="-1"
                                  disabled={!dirty(s)}
                                  title="Undo: drop the edit of this row (u)"
                                  aria-label={`Undo the edit of ${s.key}`}
                                  onMouseDown={(e) => e.preventDefault()}
                                  onClick={() => {
                                    selectRow();
                                    undo(s);
                                  }}
                                >
                                  ↶
                                </button>
                                <button
                                  type="button"
                                  class="tool set-ico"
                                  tabindex="-1"
                                  disabled={adminOnly(s) || !(s.source === "web" && !reset())}
                                  title={`Remove the web value: back to the flag, environment or default (${resetKey()})`}
                                  aria-label={`Remove the web value of ${s.key}`}
                                  onMouseDown={(e) => e.preventDefault()}
                                  onClick={() => {
                                    selectRow();
                                    toggleReset(s);
                                  }}
                                >
                                  ×
                                </button>
                              </>
                            }
                          >
                            <button
                              type="button"
                              class="tool set-ico"
                              tabindex="-1"
                              disabled={adminOnly(s) || !(s.source === "web" && !reset())}
                              title={
                                adminOnly(s)
                                  ? GROUPS_ADMIN_ONLY
                                  : `Revert to Helm (${showValue(s.kind, s.default)}) — removes console override (${resetKey()})`
                              }
                              aria-label={`Revert ${s.key} to Helm`}
                              onMouseDown={(e) => e.preventDefault()}
                              onClick={() => {
                                selectRow();
                                toggleReset(s);
                              }}
                            >
                              ↺
                            </button>
                            <button
                              type="button"
                              class="tool set-ico"
                              tabindex="-1"
                              disabled={!dirty(s)}
                              title="Undo: drop the unsaved edit of this row (u)"
                              aria-label={`Undo the edit of ${s.key}`}
                              onMouseDown={(e) => e.preventDefault()}
                              onClick={() => {
                                selectRow();
                                undo(s);
                              }}
                            >
                              ↶
                            </button>
                          </Show>
                        </span>
                      </Show>
                    </div>
                    </Show>
                  );
                }}
              </For>
              <Show when={g.group === "debug" && st.state()?.debugSweeper}>
                {(sw) => {
                  const lastRunText = () => {
                    const lr = sw().lastRun;
                    if (!lr) return "not run yet";
                    const d = new Date(lr);
                    return Number.isNaN(d.getTime()) ? lr : formatLocaleDateTime(d);
                  };
                  return (
                    <div
                      id="set-row-debug-sweeper"
                      class="set-row set-row-info set-sweeper"
                      role="region"
                      aria-label="Debug pod sweeper status"
                      data-debug-sweeper=""
                    >
                      <span class="set-mark" aria-hidden="true" />
                      <div class="set-id">
                        <div class="set-head">
                          <span class="set-key">
                            Sweeper:{" "}
                            <span
                              class="set-value"
                              classList={{ "set-val-on": sw().enabled, "set-val-off": !sw().enabled }}
                            >
                              {sw().enabled ? "on" : "off"}
                            </span>
                          </span>
                          <SourceBadge
                            state="locked"
                            inCluster={inCluster()}
                            localKind="flag"
                            helmKey="debug.sweeper.enabled"
                          />
                        </div>
                        <div class="set-sub">
                          <span class="set-help">
                            Set by Helm <code>debug.sweeper.enabled</code> (needs RBAC the chart grants). Not editable on the web.
                          </span>
                          <Show when={sw().enabled}>
                            <span class="set-meta" data-debug-sweeper-stats="">
                              Last run: {lastRunText()} · Pods removed (last run): {sw().lastRemoved} · Total since start: {sw().totalRemoved}
                            </span>
                          </Show>
                          <Show when={sw().lastError}>
                            <span class="set-problem" role="alert" data-debug-sweeper-err="">
                              Last error: {sw().lastError}
                            </span>
                          </Show>
                        </div>
                      </div>
                      <span class="set-act" />
                    </div>
                  );
                }}
              </Show>
              <Show when={gi() === groups().length - 1}>
                <For each={props.settingsAfterRows ?? []}>{renderCustomRow}</For>
              </Show>
            </section>
          )}
        </For>
        <For each={props.afterSections ?? []}>{renderCustomSection}</For>
        {props.below}
      </div>
      <Show when={!props.hideSettings && st.error()}>
        <div class="auth-err set-error" role="alert">
          {st.error()}
        </div>
      </Show>
      <SaveBar
        status={count() === 0 ? "no changes" : `${count()} ${count() === 1 ? "change" : "changes"}`}
        changedItems={
          props.hideSettings
            ? undefined
            : st.changes().map((c) => ({
                id: c.key,
                label: c.key,
                onJump: () => {
                  const target = visibleAncestor(c.key, st.state()?.settings ?? [], st.edits());
                  const idx = indexOfId(target);
                  if (idx >= 0) {
                    setSel(idx);
                    list?.focus({ preventScroll: true });
                    document.getElementById(rowId(target))?.scrollIntoView?.({ block: "center" });
                  }
                },
              }))
        }
        meta={
          <Show when={!props.hideSettings && st.state()?.file}>
            <span class="set-file" title="Where the web values are stored">
              {st.state()!.file}
            </span>
          </Show>
        }
        hideButtons={props.hideSettings || st.readOnly()}
        canSave={count() > 0 && !st.busy() && !hasProblem()}
        canDiscard={count() > 0}
        onSave={() => void requestSaveValidated()}
        onDiscard={() => act({ action: "settingDiscard" } as Binding)}
      />
      </div>
      <Show when={leave()} keyed>
        {(l) => (
          <LeaveDialog
            title={unsavedTitle(pageTitle(), count())}
            message={`Leaving drops what you changed here: ${st.changes().map((c) => c.key).join(", ")}.`}
            onSave={() => {
              setLeave(null);
              void requestSaveValidated(l.go);
            }}
            onDiscard={() => {
              setLeave(null);
              st.discard();
              l.go();
            }}
            onCancel={() => setLeave(null)}
          />
        )}
      </Show>
    </Frame>
  );
}

/** The countdown to confirm a network change; shown above every section while one is pending. */
export function PendingBanner(props: { store: SettingsStore }): JSX.Element {
  const st = props.store;
  const pending = () => (st.restart() ? null : st.state()?.pending);
  return (
    <Show when={pending()} keyed>
      {(p) => (
        <div class="set-pending" classList={{ "set-pending-low": (st.secondsLeft() ?? 0) <= 10 }} role="group" aria-label="Pending settings">
          <span class="sr-only" role="alert">
            Confirm the new settings within {p.secondsLeft} seconds, or k9w rolls back.
          </span>
          <span>
            <b>Confirm the new settings</b> ({p.keys.join(", ")}): k9w rolls back in <b class="set-secs">{st.secondsLeft() ?? 0} s</b>.
          </span>
          <button type="button" class="btn" tabindex="-1" title="Keep the new settings (Shift-c)" onMouseDown={(e) => e.preventDefault()} onClick={() => void st.confirm()}>
            &lt;Confirm&gt;
          </button>
          <span class="set-pending-note">Do nothing to roll back.</span>
        </div>
      )}
    </Show>
  );
}

/** The summary before a save, and the overlay while k9w restarts. */
export function SettingsOverlays(props: { store: SettingsStore }): JSX.Element {
  const st = props.store;
  return (
    <>
      <Show when={st.summary()} keyed>
        {(cs) => {
          const live = () => !!st.state()?.live;
          return (
            <ConfirmDialog
              title="Save the settings"
              confirmLabel={live() ? "Save" : "Save and restart"}
              danger={!live() && needsConfirm(cs)}
              message={
                <>
                  <p>{live() ? "These settings change immediately across replicas without restarting pods:" : "These settings change, and k9w restarts for a moment:"}</p>
                <ul class="set-diff">
                  <For each={cs}>
                    {(c) => (
                      <li>
                        <b>{c.key}</b>: {showValue(c.kind, c.from)} →{" "}
                        {c.to === null
                          ? live()
                            ? "(remove console override: revert to Helm)"
                            : "(remove the web value: flag, environment or default)"
                          : showValue(c.kind, c.to)}
                      </li>
                    )}
                  </For>
                </ul>
                <Show when={needsConfirm(cs)}>
                  <p class="confirm-warn">
                    These change how k9w is reached or which cluster it uses. After the restart you have 60 s to confirm them; if you do not, k9w rolls back to the
                    previous values and restarts again.
                  </p>
                </Show>
                  <Show when={cs.some((c) => c.key === "external-url")}>
                    <p class="confirm-warn">Changing external-url means you sign in again at the new address, and confirm there.</p>
                    <p class="confirm-warn">
                      A new host name also stops every passkey from working: they belong to the old name. Make sure each account, yours first, has an authenticator app
                      or recovery codes.
                    </p>
                  </Show>
                </>
              }
              onConfirm={() => void st.applySummary()}
              onCancel={() => st.cancelSummary()}
            />
          );
        }}
      </Show>
      <Show when={st.restart()} keyed>
        {(r) => <RestartOverlay r={r} store={st} />}
      </Show>
    </>
  );
}

function RestartOverlay(props: { r: NonNullable<ReturnType<SettingsStore["restart"]>>; store: SettingsStore }): JSX.Element {
  let overlay!: HTMLDivElement;
  let btn: HTMLButtonElement | undefined;
  const dismissible = () => !!(props.r.moved || props.r.failed);
  onMount(() => btn?.focus());
  const safeUrl = () => (props.r.url && /^https?:\/\//i.test(props.r.url) ? props.r.url : undefined);
  return (
    <div
      ref={overlay}
      class="overlay menu-backdrop menu-page"
      data-modal=""
      role="alertdialog"
      aria-modal="true"
      aria-labelledby="restart-title"
      aria-describedby="restart-text"
      onMouseDown={(e) => {
        if (dismissible() && e.target === overlay) {
          e.preventDefault();
          props.store.dismissRestart();
        }
      }}
      onKeyDown={(e) => {
        if (!dismissible()) return;
        if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          props.store.dismissRestart();
          return;
        }
        moveBetweenButtons(overlay, e);
      }}
    >
      <DialogBox
        title={props.r.moved ? "k9w moves" : props.r.failed ? "k9w did not answer" : "k9w is restarting…"}
        titleId="restart-title"
        class="dialog-confirm"
        danger={props.r.failed}
        foot={dismissible() ? <Hints items={[["←/→", "move"], ["enter", "choose"], ["esc", "close"]]} /> : undefined}
      >
        <div class="confirm-msg" id="restart-text">
          <p>{props.r.text}</p>
          <Show when={props.r.moved}>
            <p>
              Open <Show when={safeUrl()} fallback={<b>{props.r.url}</b>}>
                {(u) => (
                  <a href={u()}>
                    {u()}
                  </a>
                )}
              </Show>
              , sign in there, and confirm the settings within 60 s; otherwise k9w rolls back.
            </p>
          </Show>
          <Show when={props.r.failed}>
            <p class="confirm-warn">
              No answer in 90 s. If the new settings keep k9w from starting, it rolls back by itself after the confirmation time. Try again, or open k9w at its address
              <Show when={safeUrl()}>
                {" ("}
                <a href={safeUrl()}>
                  {safeUrl()}
                </a>
                {")"}
              </Show>
              .
            </p>
          </Show>
          <Show when={!props.r.moved && !props.r.failed}>
            <p class="acct-hint" role="status">
              Waiting for k9w to answer. Your session stays.
            </p>
          </Show>
        </div>
        <Show when={props.r.moved || props.r.failed}>
          <div class="row">
            <Show when={props.r.failed}>
              <button ref={btn} type="button" class="btn" onClick={() => props.store.retryRestart()}>
                &lt;Try again&gt;
              </button>
            </Show>
            <button ref={(el) => !btn && (btn = el)} type="button" class="btn btn-dim" onClick={() => props.store.dismissRestart()}>
              &lt;Close&gt;
            </button>
          </div>
        </Show>
      </DialogBox>
    </div>
  );
}

/** The help sentence without its "(env K9W_X)" tail, and that env name on its own: the row shows them apart. */
function describe(help: string): { text: string; env: string | null } {
  const m = /\s*\((env [A-Z0-9_]+)\)/.exec(help);
  return { text: help.replace(/\s*\(env [A-Z0-9_]+\)/, "").replace(/[.\s]+$/, ""), env: m ? m[1]! : null };
}
