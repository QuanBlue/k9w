// Self-contained per-cluster Telegram alerts settings panel (rows plus Save/Discard
// semantics, ready to mount as an "Alerts" tab inside the Cluster edit modal OR
// wrapped in ClusterAlertsDialog for Admin > Alerts (`Enter`) and Admin > Clusters (`n`)).
//
// Follows the mandatory Settings-page pattern (SettingsView):
//   - uppercase section headings (.set-group-title);
//   - setting rows (.set-row) with name, badge, description, dim meta/default line,
//     control on the right, and ↺/↶/× row icons when changed;
//   - j/k cursor (▶);
//   - "? keys" at the top right;
//   - a single footer (<SaveBar>) with status plus ONLY <s> Save and <d> Discard;
//   - no top button bar and no long key-hint string; non-setting actions
//     (link code, unlink, send test message, refresh) are small row-level icons
//     on the TELEGRAM GROUP row, with their keys listed in "? keys".

import { createEffect, createMemo, createSignal, For, Match, onCleanup, onMount, Show, Switch, type JSX } from "solid-js";
import { ApiError, errorText, getNamespaces } from "../../api";
import { formatLocaleDateTime, formatLocaleTime } from "../../timezone";
import { withStepUp } from "../../auth/stepup";
import { ConfirmDialog } from "../../components/Dialogs";
import { Banner } from "../../components/Frame";
import { SaveBar } from "../../components/SaveBar";
import { Select, usePopup } from "../../components/Select";
import { ShortcutsModal } from "../../components/ShortcutsModal";
import { isTypingTarget } from "../../keys";
import {
  DEFAULT_MAX_PER_HOUR,
  DEFAULT_REPEAT_HOURS,
  defaultRule,
  deleteClusterAlertToken,
  getClusterAlerts,
  KIND_INFO,
  KINDS,
  newClusterLinkCode,
  parseList,
  putClusterAlertSettings,
  putClusterAlertToken,
  sendClusterAlertTest,
  setClusterAlertsEnabled,
  testClusterAlertToken,
  unlinkClusterGroup,
  type AlertSettings,
  type AlertSettingsPatch,
  type AlertsView,
  type Delivery,
  type Kind,
  type Role,
  type Rule,
} from "./api";
import "./alerts.css";

const REFRESH_MS = 10_000;
const SUPER_ADMIN_ONLY = "Only members of k9w:super-admin can change this.";

type RowId =
  | "enabled"
  | "token"
  | "group"
  | `rule:${Kind}`
  | "repeatHours"
  | "maxPerHour"
  | "chat"
  | "role"
  | "namespaces"
  | "model";

const ROWS: readonly RowId[] = [
  "enabled",
  "token",
  "group",
  ...KINDS.map((k): RowId => `rule:${k}`),
  "repeatHours",
  "maxPerHour",
  "chat",
  "role",
  "namespaces",
  "model",
];

const DIALOG_KEYS: readonly (readonly [string, string])[] = [
  ["j / k / ↑ / ↓", "Move row cursor"],
  ["g / G", "First / last row"],
  ["Enter / Space", "Toggle or edit focused row"],
  ["s", "Save all changes"],
  ["d", "Discard all changes"],
  ["U", "Undo focused row's change"],
  ["R", "Reset focused row to default"],
  ["x", "Toggle clear bot token (applied on Save; super-admin)"],
  ["l", "Generate Telegram group link code (super-admin)"],
  ["u", "Unlink Telegram group (super-admin)"],
  ["t", "Send test message to linked group"],
  ["r", "Refresh status and delivery log"],
  ["?", "Show or hide these keys"],
  ["Esc", "Close dialog (asks if unsaved)"],
];

const when = (s?: string) => (s ? formatLocaleDateTime(s) : "never");
const kindTitle = (k: Delivery["kind"]) => (k === "test" ? "Test message" : KIND_INFO[k].title);
const noMouseFocus = (e: MouseEvent) => e.preventDefault();
function ruleNsSummary(r: { include?: string[]; exclude?: string[] }): string {
  const inc = r.include ?? [];
  const exc = r.exclude ?? [];
  if (inc.length === 0 && exc.length === 0) return "all namespaces";
  return [inc.length ? `only: ${inc.join(", ")}` : "", exc.length ? `except: ${exc.join(", ")}` : ""].filter(Boolean).join(" · ");
}

function RowEditIcons(props: {
  resetDisabled: boolean;
  resetTitle: string;
  resetLabel: string;
  onReset: () => void;
  undoDisabled: boolean;
  undoLabel: string;
  onUndo: () => void;
}): JSX.Element {
  return (
    <span class="set-act">
      <button type="button" class="tool set-ico" tabindex="-1" disabled={props.resetDisabled} title={props.resetTitle} aria-label={props.resetLabel} onMouseDown={noMouseFocus} onClick={props.onReset}>
        ↺
      </button>
      <button type="button" class="tool set-ico" tabindex="-1" disabled={props.undoDisabled} title="Undo change (U)" aria-label={props.undoLabel} onMouseDown={noMouseFocus} onClick={props.onUndo}>
        ↶
      </button>
    </span>
  );
}

/** Multi-select namespace dropdown anchored via Select's .k-select / .k-pop primitives. */
function NsMultiSelect(props: {
  id: string;
  label: string;
  placeholder: string;
  selected: readonly string[];
  options: readonly string[];
  disabled?: boolean;
  onFocus?: () => void;
  onChange: (next: string[]) => void;
}): JSX.Element {
  const [open, setOpen] = createSignal(false);
  const [filter, setFilter] = createSignal("");
  const [active, setActive] = createSignal(0);
  let wrap: HTMLDivElement | undefined;
  let btn: HTMLButtonElement | undefined;
  let pop: HTMLDivElement | undefined;
  let filterEl: HTMLInputElement | undefined;

  const allOptions = createMemo(() => {
    const seen = new Set<string>();
    const out: string[] = [];
    for (const o of props.options) {
      if (!seen.has(o)) {
        seen.add(o);
        out.push(o);
      }
    }
    for (const o of props.selected) {
      if (!seen.has(o)) {
        seen.add(o);
        out.push(o);
      }
    }
    return out.sort();
  });

  const shown = createMemo(() => {
    const q = filter().trim().toLowerCase();
    const list = allOptions();
    return q ? list.filter((o) => o.toLowerCase().includes(q)) : list;
  });

  usePopup(() => btn, () => pop, () => open(), () => shown().length, () => setOpen(false));

  const toggle = (name: string) => {
    const cur = props.selected;
    props.onChange(cur.includes(name) ? cur.filter((x) => x !== name) : [...cur, name]);
  };

  const openMenu = () => {
    if (props.disabled) return;
    setFilter("");
    setActive(0);
    setOpen(true);
    queueMicrotask(() => filterEl?.focus?.());
  };

  const commitTypedOrActive = () => {
    const raw = filter().trim();
    const list = shown();
    if (raw === "") {
      const pick = list[active()];
      if (pick) toggle(pick);
      return;
    }
    const items = parseList(raw);
    if (items.length === 1 && list.includes(items[0]!)) {
      toggle(items[0]!);
      setFilter("");
      setActive(0);
      return;
    }
    if (items.length > 0) {
      const merged = [...props.selected];
      for (const n of items) if (!merged.includes(n)) merged.push(n);
      props.onChange(merged);
      setFilter("");
      setActive(0);
      return;
    }
    const pick = list[active()];
    if (pick) toggle(pick);
  };

  return (
    <div
      ref={wrap}
      class="set-multi al-ns-multi"
      onFocusOut={(e) => {
        const to = e.relatedTarget as Node | null;
        if (open() && !(to && (wrap?.contains?.(to) || pop?.contains?.(to)))) setOpen(false);
      }}
    >
      <button
        ref={btn}
        id={props.id}
        type="button"
        class="k-select set-multi-btn al-ns-btn"
        disabled={props.disabled}
        aria-haspopup="listbox"
        aria-expanded={open()}
        aria-label={props.label}
        onMouseDown={noMouseFocus}
        onFocus={() => props.onFocus?.()}
        onClick={() => {
          props.onFocus?.();
          if (open()) setOpen(false);
          else openMenu();
        }}
        onKeyDown={(e) => {
          if (!open()) {
            if (e.key === "Enter" || e.key === " " || e.key === "ArrowDown") {
              e.preventDefault();
              e.stopPropagation();
              openMenu();
            }
            return;
          }
          if (e.key === "Escape") {
            e.preventDefault();
            e.stopPropagation();
            setOpen(false);
          }
        }}
      >
        <For each={props.selected} fallback={<span class="set-chip set-chip-none">{props.placeholder}</span>}>
          {(n) => (
            <span class="set-chip">
              {n}{" "}
              <span
                role="button"
                tabindex="-1"
                class="set-chip-x"
                aria-label={`Remove ${n}`}
                onMouseDown={noMouseFocus}
                onClick={(e) => {
                  e.stopPropagation();
                  toggle(n);
                }}
              >
                ×
              </span>
            </span>
          )}
        </For>
        <span class="k-sel-caret set-multi-caret" aria-hidden="true">
          {open() ? "▴" : "▾"}
        </span>
      </button>
      <Show when={open()}>
        <div ref={pop} class="k-pop al-ns-pop" data-popup="" tabindex="-1">
          <input
            ref={filterEl}
            class="k-pop-filter"
            placeholder="filter or type + Enter"
            aria-label={`Filter ${props.label}`}
            value={filter()}
            onInput={(e) => {
              setFilter(e.currentTarget.value);
              setActive(0);
            }}
            onKeyDown={(e) => {
              const len = shown().length;
              switch (e.key) {
                case "ArrowDown":
                  if (!len) return;
                  e.preventDefault();
                  e.stopPropagation();
                  setActive((a) => Math.min(a + 1, len - 1));
                  return;
                case "ArrowUp":
                  if (!len) return;
                  e.preventDefault();
                  e.stopPropagation();
                  setActive((a) => Math.max(a - 1, 0));
                  return;
                case "Enter":
                  e.preventDefault();
                  e.stopPropagation();
                  commitTypedOrActive();
                  return;
                case "Escape":
                  e.preventDefault();
                  e.stopPropagation();
                  setOpen(false);
                  btn?.focus?.();
                  return;
              }
            }}
          />
          <ul class="k-pop-list" role="listbox" aria-multiselectable="true" aria-label={props.label}>
            <For each={shown()}>
              {(n, idx) => {
                const picked = () => props.selected.includes(n);
                return (
                  <li
                    role="option"
                    aria-selected={picked()}
                    class="k-opt"
                    classList={{ "k-opt-hi": active() === idx() }}
                    onMouseMove={() => setActive(idx())}
                    onMouseDown={noMouseFocus}
                    onClick={() => toggle(n)}
                  >
                    <span class="k-opt-mark" aria-hidden="true">
                      {picked() ? "✓" : " "}
                    </span>
                    <span class="k-opt-text">{n}</span>
                  </li>
                );
              }}
            </For>
            <Show when={shown().length === 0}>
              <li class="k-opt-none">{filter().trim() ? "press Enter to add" : "no namespaces loaded"}</li>
            </Show>
          </ul>
          <div class="k-pop-foot">click toggles · enter adds custom · esc closes</div>
        </div>
      </Show>
    </div>
  );
}

const sameList = (a?: readonly string[], b?: readonly string[]) => {
  const x = a ?? [];
  const y = b ?? [];
  return x.length === y.length && x.every((v, i) => v === y[i]);
};

const sameRule = (a: Rule, b: Rule, k: Kind) =>
  a.enabled === b.enabled &&
  (KIND_INFO[k].unit === undefined || (a.threshold ?? 0) === (b.threshold ?? 0)) &&
  (!KIND_INFO[k].scoped || (sameList(a.include, b.include) && sameList(a.exclude, b.exclude)));

type TokenTestState =
  | { state: "running" }
  | { state: "ok"; text: string }
  | { state: "err"; error: string };

function tokenTestText(s: TokenTestState, replacing: boolean): string {
  if (s.state === "running") return "testing bot token…";
  if (s.state === "ok") return replacing ? `${s.text} — click Save token to replace` : s.text;
  return replacing ? `${s.error} (current token unchanged)` : s.error;
}

export interface ClusterAlertsPanelHandle {
  isDirty: () => boolean;
  save: () => Promise<string | null>;
  discard: () => void;
  focus: () => void;
}

export interface ClusterAlertsPanelProps {
  cluster: { id: string; displayName?: string; primary?: boolean };
  /** True when mounted as a tab inside ClusterEditModal (uses the modal's shared Save/Discard bar). */
  embedded?: boolean;
  onChanged?: () => void;
  onFlash?: (msg: string, level?: "info" | "warn" | "err") => void;
  onDirtyChange?: (dirty: boolean) => void;
  onDisplayName?: (name: string) => void;
  onOpenSetting?: (key: string) => void;
  ref?: (api: ClusterAlertsPanelHandle) => void;
}

export function ClusterAlertsPanel(props: ClusterAlertsPanelProps): JSX.Element {
  const [view, setView] = createSignal<AlertsView | null>(null);
  const [err, setErr] = createSignal("");
  const [draftEnabled, setDraftEnabled] = createSignal<boolean | null>(null);
  const [draftToken, setDraftToken] = createSignal("");
  const [clearToken, setClearToken] = createSignal(false);
  const [editingToken, setEditingToken] = createSignal(false);
  const [tokenSaving, setTokenSaving] = createSignal(false);
  const [tokenTest, setTokenTest] = createSignal<TokenTestState | null>(null);
  const [draftSettings, setDraftSettings] = createSignal<AlertSettings | null>(null);
  const [editingRuleNs, setEditingRuleNs] = createSignal<Record<string, boolean>>({});
  const [code, setCode] = createSignal<{ code: string; expires: string } | null>(null);
  const [unlinking, setUnlinking] = createSignal(false);
  const [showKeys, setShowKeys] = createSignal(false);
  const [saving, setSaving] = createSignal(false);
  const [sel, setSel] = createSignal(0);
  const [clusterNamespaces, setClusterNamespaces] = createSignal<string[]>([]);

  let listEl: HTMLDivElement | undefined;
  let alive = true;
  let tokenTestSeq = 0;
  let storedTokenTested = false;

  const flash = (msg: string, level: "info" | "warn" | "err" = "info") => props.onFlash?.(msg, level);
  const focusList = () => queueMicrotask(() => listEl?.focus({ preventScroll: true }));

  async function load(background = false, keepErr = false) {
    try {
      const v = await getClusterAlerts(props.cluster.id, { background });
      if (!alive) return;
      const prev = view();
      if (!v.tokenSet || prev?.tokenSource !== v.tokenSource) storedTokenTested = false;
      setView(v);
      if (!keepErr) setErr("");
      if (v.linked && (!prev || !prev.linked || prev.linkedAt !== v.linkedAt)) setCode(null);
    } catch (e) {
      if (!alive) return;
      setErr(errorText(e));
    }
  }

  createEffect(() => {
    const cid = props.cluster.id;
    getNamespaces({ cluster: cid, background: true }).then(
      (ns) => {
        if (alive && props.cluster.id === cid) setClusterNamespaces(ns);
      },
      () => {
        if (alive && props.cluster.id === cid) setClusterNamespaces([]);
      },
    );
  });

  onMount(() => {
    void load(false);
    if (!props.embedded || !document.activeElement?.closest('[role="tab"]')) focusList();
  });
  const timer = setInterval(() => void load(true), REFRESH_MS);
  onCleanup(() => {
    alive = false;
    clearInterval(timer);
  });

  const canManageBot = () => view()?.canManageBot === true;
  const canEditToken = () => canManageBot() && view()?.tokenStorable === true;
  const enabledVal = () => draftEnabled() ?? view()?.enabled ?? false;
  const settings = (): AlertSettings | null => draftSettings() ?? view()?.settings ?? null;

  const editSettings = (fn: (s: AlertSettings) => void) => {
    const next = structuredClone(settings()!);
    fn(next);
    setDraftSettings(next);
  };

  const editRule = (k: Kind, patch: Partial<Rule>) => editSettings((s) => void (s.rules[k] = { ...s.rules[k], ...patch }));

  const enabledDirty = () => {
    const v = view();
    return v !== null && draftEnabled() !== null && draftEnabled() !== v.enabled;
  };
  const tokenDirty = () => clearToken() || draftToken().trim() !== "";
  const ruleDirty = (k: Kind) => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && !sameRule(s.rules[k], v.settings.rules[k], k);
  };
  const repeatDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && s.repeatHours !== v.settings.repeatHours;
  };
  const maxDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && s.maxPerHour !== v.settings.maxPerHour;
  };
  const chatDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && s.chat !== v.settings.chat;
  };
  const roleDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && s.identity.role !== v.settings.identity.role;
  };
  const nsDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && !sameList(s.identity.namespaces, v.settings.identity.namespaces);
  };
  const modelDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && s.model !== v.settings.model;
  };
  const settingsDirty = () =>
    KINDS.some(ruleDirty) || repeatDirty() || maxDirty() || chatDirty() || roleDirty() || nsDirty() || modelDirty();

  const changeCount = createMemo(() => {
    let n = 0;
    if (enabledDirty()) n++;
    if (tokenDirty()) n++;
    for (const k of KINDS) if (ruleDirty(k)) n++;
    if (repeatDirty()) n++;
    if (maxDirty()) n++;
    if (chatDirty()) n++;
    if (roleDirty()) n++;
    if (nsDirty()) n++;
    if (modelDirty()) n++;
    return n;
  });

  createEffect(() => props.onDirtyChange?.(changeCount() > 0));
  createEffect(() => {
    const dn = view()?.displayName;
    if (dn) props.onDisplayName?.(dn);
  });

  function clearDrafts() {
    ++tokenTestSeq;
    setDraftEnabled(null);
    setDraftToken("");
    setClearToken(false);
    setEditingToken(false);
    setTokenTest(null);
    setDraftSettings(null);
    setEditingRuleNs({});
  }

  function discardAll() {
    if (changeCount() === 0) return flash("no changes to discard", "warn");
    clearDrafts();
    flash("changes discarded");
  }

  props.ref?.({
    isDirty: () => changeCount() > 0,
    save,
    discard: clearDrafts,
    focus: focusList,
  });

  function undoRow(id: RowId) {
    const v = view();
    if (!v) return;
    if (id === "enabled") return setDraftEnabled(null);
    if (id === "token") {
      ++tokenTestSeq;
      setDraftToken("");
      setClearToken(false);
      setEditingToken(false);
      setTokenTest(null);
      return;
    }
    if (id.startsWith("rule:")) {
      const k = id.slice(5) as Kind;
      return editSettings((s) => void (s.rules[k] = structuredClone(v.settings.rules[k])));
    }
    if (id === "repeatHours") return editSettings((s) => void (s.repeatHours = v.settings.repeatHours));
    if (id === "maxPerHour") return editSettings((s) => void (s.maxPerHour = v.settings.maxPerHour));
    if (id === "chat") return editSettings((s) => void (s.chat = v.settings.chat));
    if (id === "role") return editSettings((s) => void (s.identity.role = v.settings.identity.role));
    if (id === "namespaces") return editSettings((s) => void (s.identity.namespaces = [...v.settings.identity.namespaces]));
    if (id === "model") return editSettings((s) => void (s.model = v.settings.model));
  }

  function resetRowToDefault(id: RowId) {
    const v = view();
    if (!v) return;
    if (id === "enabled") return setDraftEnabled(v.deploymentEnabled);
    if (id.startsWith("rule:")) {
      const k = id.slice(5) as Kind;
      return editSettings((s) => void (s.rules[k] = defaultRule(k)));
    }
    if (id === "repeatHours") return editSettings((s) => void (s.repeatHours = DEFAULT_REPEAT_HOURS));
    if (id === "maxPerHour") return editSettings((s) => void (s.maxPerHour = DEFAULT_MAX_PER_HOUR));
    if (!canManageBot()) return;
    if (id === "chat") return editSettings((s) => void (s.chat = true));
    if (id === "role") return editSettings((s) => void (s.identity.role = "viewer"));
    if (id === "namespaces") return editSettings((s) => void (s.identity.namespaces = []));
    if (id === "model") return editSettings((s) => void (s.model = ""));
  }

  function toggleClearToken() {
    if (!canEditToken() || !view()?.tokenSet) return;
    setClearToken((c) => {
      const next = !c;
      if (next) {
        ++tokenTestSeq;
        setDraftToken("");
        setEditingToken(false);
        setTokenTest(null);
      }
      return next;
    });
  }

  function startEditToken() {
    if (!canEditToken()) return;
    ++tokenTestSeq;
    setClearToken(false);
    setDraftToken("");
    setTokenTest(null);
    setEditingToken(true);
    queueMicrotask(() => (document.getElementById("al-in-token") as HTMLInputElement | null)?.focus());
  }

  function cancelEditToken() {
    ++tokenTestSeq;
    setDraftToken("");
    setTokenTest(null);
    setEditingToken(false);
    focusList();
  }

  async function runTokenTest() {
    const tok = draftToken().trim();
    if (!canEditToken() || !tok || tokenSaving() || saving()) return;
    const seq = ++tokenTestSeq;
    setTokenTest({ state: "running" });
    try {
      const res = await testClusterAlertToken(props.cluster.id, tok);
      if (!alive || seq !== tokenTestSeq) return;
      if (res.ok) {
        const text = res.botName ? `ok · @${res.botName} (${res.ms} ms)` : `ok (${res.ms} ms)`;
        setTokenTest({ state: "ok", text });
      } else {
        setTokenTest({ state: "err", error: res.error || "token test failed" });
      }
    } catch (e) {
      if (!alive || seq !== tokenTestSeq) return;
      setTokenTest({ state: "err", error: errorText(e) });
    }
  }

  async function saveEditedToken() {
    const v = view();
    const tok = draftToken().trim();
    if (!v || !canEditToken() || tokenSaving() || saving() || !tok || tokenTest()?.state !== "ok") return;
    setTokenSaving(true);
    setErr("");
    try {
      await withStepUp(() => putClusterAlertToken(props.cluster.id, tok));
      ++tokenTestSeq;
      setDraftToken("");
      setTokenTest(null);
      setEditingToken(false);
      await load(false);
      props.onChanged?.();
      flash(`bot token saved for ${props.cluster.id}`);
      focusList();
    } catch (e) {
      const msg =
        props.embedded && e instanceof ApiError && e.code === "stepup_required"
          ? "cancelled: saving needs a two-factor verification"
          : errorText(e);
      setErr(msg);
      flash(msg, "err");
    } finally {
      setTokenSaving(false);
    }
  }

  function onTokenKeyDown(e: KeyboardEvent) {
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      focusList();
      return;
    }
    if (e.key === "Enter") {
      e.preventDefault();
      e.stopPropagation();
      if (view()?.tokenSet && editingToken()) {
        if (tokenTest()?.state === "ok") {
          void saveEditedToken();
        } else if (draftToken().trim() !== "") {
          void runTokenTest();
        } else {
          focusList();
        }
      } else {
        focusList();
      }
    }
  }

  async function save(): Promise<string | null> {
    const v = view();
    if (!v || saving() || tokenSaving()) return null;
    if (changeCount() === 0) {
      if (!props.embedded) flash("nothing to save", "warn");
      return null;
    }
    const tok = draftToken().trim();
    const hasDraftToken = canEditToken() && !clearToken() && tok !== "";
    const checkStoredToken =
      canManageBot() &&
      !clearToken() &&
      tok === "" &&
      v.tokenSet &&
      ((enabledDirty() && draftEnabled() === true) || (enabledVal() && settingsDirty() && !storedTokenTested));

    setSaving(true);
    setErr("");

    // Test bot token connection automatically before saving changes.
    if (hasDraftToken && tokenTest()?.state !== "ok") {
      const seq = ++tokenTestSeq;
      setTokenTest({ state: "running" });
      try {
        const res = await testClusterAlertToken(props.cluster.id, tok);
        if (!alive) return null;
        if (!res.ok) {
          const detail = res.error || "token test failed";
          const msg = `bot token test failed: ${detail}`;
          if (seq === tokenTestSeq) setTokenTest({ state: "err", error: detail });
          if (!props.embedded) {
            setErr(msg);
            flash(msg, "err");
          }
          setSaving(false);
          return msg;
        }
        if (seq === tokenTestSeq) {
          const text = res.botName ? `ok · @${res.botName} (${res.ms} ms)` : `ok (${res.ms} ms)`;
          setTokenTest({ state: "ok", text });
        }
      } catch (e) {
        const detail = errorText(e);
        const msg = `bot token test failed: ${detail}`;
        if (seq === tokenTestSeq) setTokenTest({ state: "err", error: detail });
        if (!props.embedded) {
          setErr(msg);
          flash(msg, "err");
        }
        setSaving(false);
        return msg;
      }
    } else if (checkStoredToken) {
      try {
        const res = await testClusterAlertToken(props.cluster.id, "");
        if (!alive) return null;
        if (!res.ok) {
          const msg = `bot token test failed: ${res.error || "token test failed"}`;
          if (!props.embedded) {
            setErr(msg);
            flash(msg, "err");
          }
          setSaving(false);
          return msg;
        }
        storedTokenTested = true;
      } catch (e) {
        const msg = `bot token test failed: ${errorText(e)}`;
        if (!props.embedded) {
          setErr(msg);
          flash(msg, "err");
        }
        setSaving(false);
        return msg;
      }
    }

    const tokenReady = tokenDirty() && canEditToken();
    let changedAnything = false;
    try {
      await withStepUp(async () => {
        if (tokenReady) {
          if (clearToken()) {
            await deleteClusterAlertToken(props.cluster.id);
            setClearToken(false);
          } else {
            await putClusterAlertToken(props.cluster.id, tok);
            ++tokenTestSeq;
            setDraftToken("");
            setTokenTest(null);
            setEditingToken(false);
          }
          changedAnything = true;
        }
        if (enabledDirty()) {
          await setClusterAlertsEnabled(props.cluster.id, draftEnabled()!);
          setDraftEnabled(null);
          changedAnything = true;
        }
        if (settingsDirty()) {
          const s = settings()!;
          const patch: AlertSettingsPatch = {
            rules: s.rules,
            repeatHours: s.repeatHours,
            maxPerHour: s.maxPerHour,
          };
          if (v.canManageBot) {
            patch.chat = s.chat;
            patch.identity = s.identity;
            patch.model = s.model;
          }
          await putClusterAlertSettings(props.cluster.id, patch);
          setDraftSettings(null);
          setEditingRuleNs({});
          changedAnything = true;
        }
      });
      await load(false);
      props.onChanged?.();
      if (!props.embedded) flash(`alert settings saved for ${props.cluster.id}`);
      return null;
    } catch (e) {
      const msg =
        props.embedded && e instanceof ApiError && e.code === "stepup_required"
          ? "cancelled: saving needs a two-factor verification"
          : errorText(e);
      if (!props.embedded) {
        setErr(msg);
        flash(msg, "err");
      }
      if (changedAnything) {
        await load(false, true);
        props.onChanged?.();
      }
      return msg;
    } finally {
      setSaving(false);
    }
  }

  async function doLinkCode() {
    const v = view();
    if (!v) return;
    if (!v.canManageBot) return flash(SUPER_ADMIN_ONLY, "warn");
    if (!v.enabled) return flash("turn alerts on and save first", "warn");
    try {
      const c = await withStepUp(() => newClusterLinkCode(props.cluster.id));
      setCode(c);
      await load(false);
      props.onChanged?.();
    } catch (e) {
      const msg = errorText(e);
      setErr(msg);
      flash(msg, "err");
    }
  }

  function askUnlink() {
    const v = view();
    if (!v) return;
    if (!v.canManageBot) return flash(SUPER_ADMIN_ONLY, "warn");
    if (!v.linked) return flash("no group is linked", "warn");
    setUnlinking(true);
  }

  async function doUnlink() {
    setUnlinking(false);
    try {
      await withStepUp(() => unlinkClusterGroup(props.cluster.id));
      setCode(null);
      await load(false);
      props.onChanged?.();
      flash(`unlinked Telegram group for ${props.cluster.id}`);
    } catch (e) {
      const msg = errorText(e);
      setErr(msg);
      flash(msg, "err");
    }
  }

  async function doTest() {
    const v = view();
    if (!v) return;
    if (!v.enabled) return flash("alerts are off for this cluster", "warn");
    if (!v.linked) return flash("no group is linked", "warn");
    try {
      await sendClusterAlertTest(props.cluster.id);
      await load(false);
      props.onChanged?.();
      flash(`test message sent for ${props.cluster.id}`);
    } catch (e) {
      const msg = errorText(e);
      setErr(msg);
      flash(msg, "err");
    }
  }

  function move(to: number) {
    const i = Math.min(Math.max(to, 0), ROWS.length - 1);
    setSel(i);
    document.getElementById(`al-row-${ROWS[i]}`)?.scrollIntoView({ block: "nearest" });
  }

  function activateRow(id: RowId) {
    if (id === "enabled") {
      setDraftEnabled(!enabledVal());
      return;
    }
    if (id === "token") {
      if (canEditToken() && !clearToken()) {
        if (view()?.tokenSet && !editingToken()) startEditToken();
        else (document.getElementById("al-in-token") as HTMLInputElement | null)?.focus();
      }
      return;
    }
    if (id === "group") {
      if (canManageBot() && view()?.enabled) void doLinkCode();
      else if (view()?.enabled && view()?.linked) void doTest();
      return;
    }
    if (id.startsWith("rule:")) {
      const k = id.slice(5) as Kind;
      const cur = settings()?.rules[k];
      if (cur) editRule(k, { enabled: !cur.enabled });
      return;
    }
    if (id === "chat") {
      if (canManageBot() && settings()) editSettings((s) => void (s.chat = !s.chat));
      return;
    }
    const inputMap: Partial<Record<RowId, string>> = {
      repeatHours: "al-in-repeat",
      maxPerHour: "al-in-max",
      role: "al-in-role",
      namespaces: "al-in-ns",
      model: "al-in-model",
    };
    const targetId = inputMap[id];
    if (targetId) {
      const el = document.getElementById(targetId) as HTMLElement | null;
      el?.focus();
    }
  }

  function onDialogKeyDown(e: KeyboardEvent) {
    if (unlinking()) return;
    if (showKeys()) {
      if (e.key === "Escape" || e.key === "?") {
        e.preventDefault();
        e.stopPropagation();
        setShowKeys(false);
        focusList();
      }
      return;
    }
    if (isTypingTarget(e.target)) {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        focusList();
      }
      return;
    }
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    const id = ROWS[sel()]!;
    switch (e.key) {
      case "j":
      case "ArrowDown":
        e.preventDefault();
        e.stopPropagation();
        return move(sel() + 1);
      case "k":
      case "ArrowUp":
        e.preventDefault();
        e.stopPropagation();
        return move(sel() - 1);
      case "g":
      case "Home":
        e.preventDefault();
        e.stopPropagation();
        return move(0);
      case "G":
      case "End":
        e.preventDefault();
        e.stopPropagation();
        return move(ROWS.length - 1);
      case "PageDown":
        e.preventDefault();
        e.stopPropagation();
        return move(sel() + 5);
      case "PageUp":
        e.preventDefault();
        e.stopPropagation();
        return move(sel() - 5);
      case "Enter":
      case " ":
        if ((e.target as HTMLElement)?.closest("button")) return;
        e.preventDefault();
        e.stopPropagation();
        return activateRow(id);
      case "s":
        if (props.embedded) return;
        e.preventDefault();
        e.stopPropagation();
        return void save();
      case "d":
        if (props.embedded) return;
        e.preventDefault();
        e.stopPropagation();
        return discardAll();
      case "l":
        e.preventDefault();
        e.stopPropagation();
        return void doLinkCode();
      case "u":
        e.preventDefault();
        e.stopPropagation();
        return askUnlink();
      case "t":
        e.preventDefault();
        e.stopPropagation();
        return void doTest();
      case "r":
        e.preventDefault();
        e.stopPropagation();
        return void load(false).then(() => flash("alerts refreshed"));
      case "x":
        e.preventDefault();
        e.stopPropagation();
        return toggleClearToken();
      case "U":
        e.preventDefault();
        e.stopPropagation();
        return undoRow(id);
      case "R":
        e.preventDefault();
        e.stopPropagation();
        return resetRowToDefault(id);
      case "?":
        e.preventDefault();
        e.stopPropagation();
        return setShowKeys(true);
    }
  }

  const idxOf = (id: RowId) => ROWS.indexOf(id);
  const rowClick = (id: RowId) => (e: MouseEvent) => {
    setSel(idxOf(id));
    if (!(e.target as HTMLElement).closest?.("input, button, [data-menu], [data-popup], .k-cmb")) focusList();
  };

  const inputBlurKeys = (e: KeyboardEvent) => {
    if (e.key === "Enter" || e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      focusList();
    }
  };

  return (
    <>
      <div class="set-wrap al-dlg-wrap" classList={{ "al-embedded": !!props.embedded }} onKeyDown={onDialogKeyDown}>
          <p class="set-keyhint">
            <button
              type="button"
              class="linklike"
              tabindex="-1"
              data-act="keys"
              onMouseDown={noMouseFocus}
              onClick={() => {
                const opening = !showKeys();
                setShowKeys(opening);
                if (!opening) focusList();
              }}
            >
              ? keys
            </button>
          </p>
          <Show when={err()}>
            <Banner level="err">{err()}</Banner>
          </Show>
          <div
            ref={listEl}
            class="set-list al-dlg-list"
            tabindex="0"
            role="group"
            aria-label={`Alert settings for ${props.cluster.id}`}
            aria-activedescendant={`al-row-${ROWS[sel()]}`}
          >
            <Switch>
              <Match when={!view() && !err()}>
                <Banner level="info">Loading alert settings…</Banner>
              </Match>
              <Match when={view()}>
                {(v) => {
                  const s = () => settings()!;
                  const enabledSourceLabel = () => (v().enabledSource === "web" ? "web" : v().enabledSource === "deployment" ? "deployment" : "default");
                  const enabledSourceCls = () => (v().enabledSource === "web" ? "set-src-web" : v().enabledSource === "deployment" ? "set-src-flag" : "");
                  return (
                    <>
                      {/* ---- SWITCH & BOT ---- */}
                      <section class="set-group" aria-label="Switch and bot">
                        <h3 class="set-group-title">{"SWITCH & BOT"}</h3>

                        {/* Alerts on/off switch */}
                        <div
                          id="al-row-enabled"
                          data-setting="enabled"
                          class="set-row"
                          classList={{ "set-sel": sel() === idxOf("enabled"), "set-dirty": enabledDirty() }}
                          onClick={rowClick("enabled")}
                        >
                          <span class="set-mark" aria-hidden="true">
                            {sel() === idxOf("enabled") ? "▶" : ""}
                          </span>
                          <div class="set-id">
                            <div class="set-head">
                              <span class="set-key">Alerts</span>
                              <span class={`set-src ${enabledSourceCls()}`} data-switch-source>
                                {enabledSourceLabel()}
                              </span>
                              <Show when={enabledDirty()}>
                                <span class="set-edited">● edited</span>
                              </Show>
                            </div>
                            <div class="set-sub">
                              <span class="set-help">Watch this cluster and deliver alerts to its Telegram group across every replica without a restart.</span>
                              <span class="set-meta">
                                {v().primary ? `deployment default ${v().deploymentEnabled ? "on" : "off"}` : "default off"}
                                <Show when={enabledDirty()}>
                                  <span class="set-was"> · was {v().enabled ? "on" : "off"}</span>
                                </Show>
                              </span>
                            </div>
                          </div>
                          <span class="set-edit">
                            <button
                              id="al-in-enabled"
                              type="button"
                              role="checkbox"
                              aria-checked={enabledVal()}
                              aria-label="Alerts enabled"
                              class={`set-bool ${enabledVal() ? "set-bool-on" : "set-bool-off"}`}
                              tabindex="-1"
                              onMouseDown={noMouseFocus}
                              onClick={() => {
                                setSel(idxOf("enabled"));
                                setDraftEnabled(!enabledVal());
                                focusList();
                              }}
                            >
                              {enabledVal() ? "[x] on" : "[ ] off"}
                            </button>
                          </span>
                          <RowEditIcons
                            resetDisabled={enabledVal() === v().deploymentEnabled}
                            resetTitle={`Reset to default (${v().deploymentEnabled ? "on" : "off"}) (R)`}
                            resetLabel="Reset alerts switch to default"
                            onReset={() => {
                              setSel(idxOf("enabled"));
                              resetRowToDefault("enabled");
                            }}
                            undoDisabled={!enabledDirty()}
                            undoLabel="Undo alerts switch change"
                            onUndo={() => {
                              setSel(idxOf("enabled"));
                              undoRow("enabled");
                            }}
                          />
                        </div>

                        {/* Bot token (write-only secret row, applied on Save with step-up) */}
                        <div
                          id="al-row-token"
                          data-setting="token"
                          class="set-row"
                          classList={{ "set-sel": sel() === idxOf("token"), "set-dirty": tokenDirty() }}
                          onClick={rowClick("token")}
                        >
                          <span class="set-mark" aria-hidden="true">
                            {sel() === idxOf("token") ? "▶" : ""}
                          </span>
                          <div class="set-id">
                            <div class="set-head">
                              <label class="set-key" for={canEditToken() && !clearToken() && (!v().tokenSet || editingToken()) ? "al-in-token" : undefined}>
                                Bot token
                              </label>
                              <span class={`set-src ${v().tokenSet ? (v().tokenSource === "file" ? "set-src-flag" : "set-src-web") : ""}`} data-token-badge>
                                {v().tokenSet ? (v().tokenSource === "file" ? "set · file" : "set") : "not set"}
                              </span>
                              <Show when={tokenDirty()}>
                                <span class="set-edited">● {clearToken() ? "clearing" : "edited"}</span>
                              </Show>
                            </div>
                            <div class="set-sub">
                              <span class="set-help">Telegram bot token from @BotFather. Sent once, stored sealed, and never shown again.</span>
                              <span class="set-meta">
                                <Show when={!v().canManageBot}>{SUPER_ADMIN_ONLY}</Show>
                                <Show when={v().canManageBot && !v().tokenStorable}>
                                  {v().tokenSource === "file"
                                    ? "Managed by the deployment (alerts.telegram.*)."
                                    : "This installation has no key to store a token; set it in alerts.telegram.*."}
                                </Show>
                                <Show when={v().canManageBot && v().tokenStorable}>
                                  {clearToken()
                                    ? "Will be cleared when you Save."
                                    : v().tokenSet && editingToken()
                                      ? tokenTest()?.state === "ok"
                                        ? "Verified — click Save token (or Save) to replace the stored token (needs 2FA step-up)."
                                        : "Test the new token before saving; cancelling keeps the current token."
                                      : v().tokenSet
                                        ? "Click Edit to replace (tested before saving) · × clears the stored token on Save."
                                        : draftToken().trim()
                                          ? "New token will be sealed when you Save (needs 2FA step-up)."
                                          : "Applied by Save with 2FA step-up."}
                                </Show>
                              </span>
                              <Show when={!v().tokenSet && v().tokenProblem}>
                                <span class="set-problem" role="alert" data-token-problem>
                                  {v().tokenProblem}
                                </span>
                              </Show>
                            </div>
                          </div>
                          <span class="set-edit">
                            <Show
                              when={canEditToken()}
                              fallback={
                                <span class="al-token-masked-wrap">
                                  <Show when={v().tokenSet}>
                                    <span class="al-token-masked" aria-hidden="true">••••••••••••</span>
                                  </Show>
                                  <span class="set-value" data-token-readonly>
                                    {v().tokenSet ? `set (${v().tokenSource === "file" ? "deployment Secret" : "stored"})` : "not set"}
                                  </span>
                                </span>
                              }
                            >
                              <Switch>
                                <Match when={clearToken()}>
                                  <span class="set-value al-token-clearing">will clear on save</span>
                                </Match>
                                <Match when={v().tokenSet && !editingToken()}>
                                  <span class="al-token-row">
                                    <span class="al-token-masked" aria-label="bot token is set">••••••••••••</span>
                                    <button
                                      type="button"
                                      class="btn al-token-edit"
                                      disabled={saving() || tokenSaving()}
                                      onMouseDown={noMouseFocus}
                                      onClick={() => {
                                        setSel(idxOf("token"));
                                        startEditToken();
                                      }}
                                    >
                                      &lt;Edit&gt;
                                    </button>
                                  </span>
                                </Match>
                                <Match when={true}>
                                  <span class="al-token-editor">
                                    <span class="al-token-line">
                                      <input
                                        id="al-in-token"
                                        type="password"
                                        class="set-input al-token-in"
                                        autocomplete="new-password"
                                        spellcheck={false}
                                        disabled={tokenSaving() || saving()}
                                        placeholder={v().tokenSet ? "paste new bot token" : "not set · 123456:ABC…"}
                                        value={draftToken()}
                                        onFocus={() => setSel(idxOf("token"))}
                                        onInput={(e) => {
                                          setClearToken(false);
                                          setDraftToken(e.currentTarget.value);
                                          ++tokenTestSeq;
                                          setTokenTest(null);
                                        }}
                                        onKeyDown={onTokenKeyDown}
                                      />
                                      <Show when={!v().tokenSet}>
                                        <button
                                          type="button"
                                          class="btn al-token-test"
                                          disabled={tokenSaving() || saving() || tokenTest()?.state === "running" || draftToken().trim() === ""}
                                          onMouseDown={noMouseFocus}
                                          onClick={() => {
                                            setSel(idxOf("token"));
                                            void runTokenTest();
                                          }}
                                        >
                                          {tokenTest()?.state === "running" ? "<Testing…>" : "<Test>"}
                                        </button>
                                      </Show>
                                    </span>
                                    <Show when={v().tokenSet && editingToken()}>
                                      <span class="al-token-btns">
                                        <button
                                          type="button"
                                          class="btn al-token-test"
                                          disabled={tokenSaving() || saving() || tokenTest()?.state === "running" || draftToken().trim() === ""}
                                          onMouseDown={noMouseFocus}
                                          onClick={() => {
                                            setSel(idxOf("token"));
                                            void runTokenTest();
                                          }}
                                        >
                                          {tokenTest()?.state === "running" ? "<Testing…>" : "<Test>"}
                                        </button>
                                        <button
                                          type="button"
                                          class="btn al-token-save"
                                          disabled={tokenSaving() || saving() || tokenTest()?.state !== "ok"}
                                          title={tokenTest()?.state === "ok" ? "Save the verified bot token (needs 2FA step-up)" : "Test the new bot token first"}
                                          onMouseDown={noMouseFocus}
                                          onClick={() => {
                                            setSel(idxOf("token"));
                                            void saveEditedToken();
                                          }}
                                        >
                                          {tokenSaving() ? "<Saving…>" : "<Save token>"}
                                        </button>
                                        <button
                                          type="button"
                                          class="btn al-token-cancel"
                                          disabled={tokenSaving() || saving()}
                                          onMouseDown={noMouseFocus}
                                          onClick={() => {
                                            setSel(idxOf("token"));
                                            cancelEditToken();
                                          }}
                                        >
                                          &lt;Cancel&gt;
                                        </button>
                                      </span>
                                    </Show>
                                    <Show when={tokenTest()}>
                                      {(tt) => (
                                        <span
                                          class="al-token-test-state"
                                          classList={{
                                            "al-token-ok": tt().state === "ok",
                                            "al-token-err": tt().state === "err",
                                          }}
                                          role={tt().state === "err" ? "alert" : "status"}
                                        >
                                          {tokenTestText(tt(), Boolean(v().tokenSet && editingToken()))}
                                        </span>
                                      )}
                                    </Show>
                                  </span>
                                </Match>
                              </Switch>
                            </Show>
                          </span>
                          <span class="set-act">
                            <button
                              type="button"
                              class="tool set-ico"
                              tabindex="-1"
                              disabled={!tokenDirty()}
                              title="Undo token change (U)"
                              aria-label="Undo bot token change"
                              onMouseDown={noMouseFocus}
                              onClick={() => {
                                setSel(idxOf("token"));
                                undoRow("token");
                              }}
                            >
                              ↶
                            </button>
                            <button
                              type="button"
                              class="tool set-ico"
                              tabindex="-1"
                              data-act="token-clear"
                              disabled={!canEditToken() || !v().tokenSet}
                              title={clearToken() ? "Keep the stored token (x)" : "Clear the stored token on Save (x)"}
                              aria-label="Clear bot token"
                              onMouseDown={noMouseFocus}
                              onClick={() => {
                                setSel(idxOf("token"));
                                toggleClearToken();
                              }}
                            >
                              ×
                            </button>
                          </span>
                        </div>
                      </section>

                      {/* ---- TELEGRAM GROUP ---- */}
                      <section class="set-group" aria-label="Telegram group">
                        <h3 class="set-group-title">TELEGRAM GROUP</h3>
                        <div
                          id="al-row-group"
                          data-setting="group"
                          class="set-row"
                          classList={{ "set-sel": sel() === idxOf("group") }}
                          onClick={rowClick("group")}
                        >
                          <span class="set-mark" aria-hidden="true">
                            {sel() === idxOf("group") ? "▶" : ""}
                          </span>
                          <div class="set-id">
                            <div class="set-head">
                              <span class="set-key">Linked group</span>
                              <span class={`set-src ${v().linked ? "set-src-web" : ""}`} data-group-badge>
                                {v().linked ? "linked" : "not linked"}
                              </span>
                              <Show when={v().status.botName}>
                                <span class="set-src">@{v().status.botName}</span>
                              </Show>
                            </div>
                            <div class="set-sub">
                              <span class="set-help" data-group>
                                {v().linked ? `${v().chatTitle || "(no title)"} · linked ${when(v().linkedAt)}` : "Generate a one-time link code and send /link <code> inside the Telegram group."}
                              </span>
                              <span class="set-meta">
                                Last poll: {when(v().status.lastPoll)}
                                {v().status.replica ? ` by ${v().status.replica}` : ""}
                                {v().publicURL ? ` · Links: ${v().publicURL}` : ""}
                                <Show when={!code() && v().codeExpires}> · Link code waiting until {when(v().codeExpires)}</Show>
                              </span>
                              <Show when={v().status.lastError}>
                                <span class="set-problem" role="alert" data-last-error>
                                  Last error: {v().status.lastError} ({when(v().status.lastErrorAt)})
                                </span>
                              </Show>
                            </div>
                          </div>
                          <span class="set-edit">
                            <span class="set-value">{v().linked ? v().chatTitle || "linked" : "not linked"}</span>
                          </span>
                          <span class="set-act al-group-act">
                            <button
                              type="button"
                              class="tool set-ico"
                              tabindex="-1"
                              data-act="link"
                              disabled={!v().canManageBot || !v().enabled}
                              title={!v().canManageBot ? SUPER_ADMIN_ONLY : !v().enabled ? "Turn alerts on and save first" : "Generate one-time link code (l)"}
                              aria-label="Generate link code"
                              onMouseDown={noMouseFocus}
                              onClick={() => {
                                setSel(idxOf("group"));
                                void doLinkCode();
                              }}
                            >
                              #
                            </button>
                            <button
                              type="button"
                              class="tool set-ico"
                              tabindex="-1"
                              data-act="test"
                              disabled={!v().enabled || !v().linked}
                              title={!v().linked ? "Link a group first" : !v().enabled ? "Alerts are off" : "Send test message (t)"}
                              aria-label="Send test message"
                              onMouseDown={noMouseFocus}
                              onClick={() => {
                                setSel(idxOf("group"));
                                void doTest();
                              }}
                            >
                              ▶
                            </button>
                            <button
                              type="button"
                              class="tool set-ico"
                              tabindex="-1"
                              data-act="refresh"
                              title="Refresh status and delivery log (r)"
                              aria-label="Refresh status"
                              onMouseDown={noMouseFocus}
                              onClick={() => {
                                setSel(idxOf("group"));
                                void load(false).then(() => flash("alerts refreshed"));
                              }}
                            >
                              ↻
                            </button>
                            <button
                              type="button"
                              class="tool set-ico"
                              tabindex="-1"
                              data-act="unlink"
                              disabled={!v().canManageBot || !v().linked}
                              title={!v().canManageBot ? SUPER_ADMIN_ONLY : "Unlink the Telegram group (u)"}
                              aria-label="Unlink Telegram group"
                              onMouseDown={noMouseFocus}
                              onClick={() => {
                                setSel(idxOf("group"));
                                askUnlink();
                              }}
                            >
                              ×
                            </button>
                          </span>
                        </div>
                        <Show when={code()}>
                          {(c) => (
                            <div class="al-code" role="status" data-link-code>
                              <p>
                                In the group, send <code>/link {c().code}</code>
                              </p>
                              <p class="set-meta">The code works once, until {formatLocaleTime(c().expires)}. It is not shown again.</p>
                            </div>
                          )}
                        </Show>
                      </section>

                      {/* ---- RULES ---- */}
                      <section class="set-group" aria-label="Rules">
                        <h3 class="set-group-title">RULES ({v().open} OPEN)</h3>
                        <For each={KINDS}>
                          {(k) => {
                            const info = KIND_INFO[k];
                            const rid: RowId = `rule:${k}`;
                            const rule = () => s().rules[k];
                            const def = defaultRule(k);
                            const dirty = () => ruleDirty(k);
                            const atDef = () => sameRule(rule(), def, k);
                            return (
                              <div
                                id={`al-row-${rid}`}
                                data-rule={k}
                                class="set-row"
                                classList={{ "set-sel": sel() === idxOf(rid), "set-dirty": dirty() }}
                                onClick={rowClick(rid)}
                              >
                                <span class="set-mark" aria-hidden="true">
                                  {sel() === idxOf(rid) ? "▶" : ""}
                                </span>
                                <div class="set-id">
                                  <div class="set-head">
                                    <span class="set-key">{info.title}</span>
                                    <span class={`set-src ${rule().enabled ? "al-badge-on" : "al-badge-off"}`}>{rule().enabled ? "on" : "off"}</span>
                                    <Show when={dirty()}>
                                      <span class="set-edited">● edited</span>
                                    </Show>
                                  </div>
                                  <div class="set-sub">
                                    <span class="set-help">{info.help}</span>
                                    <span class="set-meta">
                                      default {info.defaultEnabled ? "on" : "off"}
                                      {info.unit ? ` · ${info.defaultThreshold} ${info.unit}` : ""}
                                    </span>
                                    <Show when={v().status.ruleErrors?.[k]}>
                                      {(m) => (
                                        <span class="set-problem" role="alert">
                                          {m()}
                                        </span>
                                      )}
                                    </Show>
                                  </div>
                                </div>
                                <span class="set-edit al-rule-ctl">
                                  <span class="al-rule-top">
                                    <button
                                      id={`al-on-${k}`}
                                      type="button"
                                      role="checkbox"
                                      aria-checked={rule().enabled}
                                      aria-label={`${info.title} enabled`}
                                      class={`set-bool ${rule().enabled ? "set-bool-on" : "set-bool-off"}`}
                                      tabindex="-1"
                                      onMouseDown={noMouseFocus}
                                      onClick={() => {
                                        setSel(idxOf(rid));
                                        editRule(k, { enabled: !rule().enabled });
                                        focusList();
                                      }}
                                    >
                                      {rule().enabled ? "[x] on" : "[ ] off"}
                                    </button>
                                    <Show when={info.unit}>
                                      <label class="al-rule-th">
                                        <input
                                          id={`al-th-${k}`}
                                          type="number"
                                          min="1"
                                          class="set-input set-num al-num-in"
                                          aria-label={`${info.title} threshold in ${info.unit}`}
                                          value={rule().threshold ?? ""}
                                          onFocus={() => setSel(idxOf(rid))}
                                          onInput={(e) => editRule(k, { threshold: Number(e.currentTarget.value) || 0 })}
                                          onKeyDown={inputBlurKeys}
                                        />
                                        <span class="set-dur-unit">{info.unit}</span>
                                      </label>
                                    </Show>
                                  </span>
                                  <Show when={info.scoped}>
                                    <Show
                                      when={editingRuleNs()[k]}
                                      fallback={
                                        <span class="al-rule-ns-view">
                                          <span class="al-ns-summary">{ruleNsSummary(rule())}</span>
                                          <button
                                            type="button"
                                            class="btn al-ns-edit"
                                            tabindex="-1"
                                            aria-label={`Edit ${info.title} namespaces`}
                                            onMouseDown={noMouseFocus}
                                            onClick={() => {
                                              setSel(idxOf(rid));
                                              setEditingRuleNs((p) => ({ ...p, [k]: true }));
                                            }}
                                          >
                                            &lt;Edit&gt;
                                          </button>
                                        </span>
                                      }
                                    >
                                      <span class="al-rule-ns">
                                        <NsMultiSelect
                                          id={`al-inc-${k}`}
                                          label={`${info.title}: only these namespaces`}
                                          placeholder="only ns (all)"
                                          selected={rule().include ?? []}
                                          options={clusterNamespaces()}
                                          onFocus={() => setSel(idxOf(rid))}
                                          onChange={(next) => editRule(k, { include: next })}
                                        />
                                        <NsMultiSelect
                                          id={`al-exc-${k}`}
                                          label={`${info.title}: not these namespaces`}
                                          placeholder="not ns (none)"
                                          selected={rule().exclude ?? []}
                                          options={clusterNamespaces()}
                                          onFocus={() => setSel(idxOf(rid))}
                                          onChange={(next) => editRule(k, { exclude: next })}
                                        />
                                        <button
                                          type="button"
                                          class="btn al-ns-done"
                                          tabindex="-1"
                                          aria-label={`Done editing ${info.title} namespaces`}
                                          onMouseDown={noMouseFocus}
                                          onClick={() => {
                                            setSel(idxOf(rid));
                                            setEditingRuleNs((p) => ({ ...p, [k]: false }));
                                            focusList();
                                          }}
                                        >
                                          &lt;Done&gt;
                                        </button>
                                      </span>
                                    </Show>
                                  </Show>
                                </span>
                                <RowEditIcons
                                  resetDisabled={atDef()}
                                  resetTitle="Reset rule to default (R)"
                                  resetLabel={`Reset ${info.title} to default`}
                                  onReset={() => {
                                    setSel(idxOf(rid));
                                    resetRowToDefault(rid);
                                  }}
                                  undoDisabled={!dirty()}
                                  undoLabel={`Undo ${info.title} change`}
                                  onUndo={() => {
                                    setSel(idxOf(rid));
                                    undoRow(rid);
                                  }}
                                />
                              </div>
                            );
                          }}
                        </For>
                      </section>

                      {/* ---- LIMITS ---- */}
                      <section class="set-group" aria-label="Limits">
                        <h3 class="set-group-title">LIMITS</h3>

                        <div
                          id="al-row-repeatHours"
                          data-setting="repeatHours"
                          class="set-row"
                          classList={{ "set-sel": sel() === idxOf("repeatHours"), "set-dirty": repeatDirty() }}
                          onClick={rowClick("repeatHours")}
                        >
                          <span class="set-mark" aria-hidden="true">
                            {sel() === idxOf("repeatHours") ? "▶" : ""}
                          </span>
                          <div class="set-id">
                            <div class="set-head">
                              <label class="set-key" for="al-in-repeat">
                                Repeat interval
                              </label>
                              <Show when={repeatDirty()}>
                                <span class="set-edited">● edited</span>
                              </Show>
                            </div>
                            <div class="set-sub">
                              <span class="set-help">Repeat an open alert after this many hours (1–168).</span>
                              <span class="set-meta">
                                default {DEFAULT_REPEAT_HOURS} hours
                                <Show when={repeatDirty()}>
                                  <span class="set-was"> · was {v().settings.repeatHours}</span>
                                </Show>
                              </span>
                            </div>
                          </div>
                          <span class="set-edit al-inline-num">
                            <input
                              id="al-in-repeat"
                              type="number"
                              min="1"
                              max="168"
                              class="set-input set-num al-num-in"
                              value={s().repeatHours}
                              onFocus={() => setSel(idxOf("repeatHours"))}
                              onInput={(e) => editSettings((st) => void (st.repeatHours = Number(e.currentTarget.value) || 0))}
                              onKeyDown={inputBlurKeys}
                            />
                            <span class="set-dur-unit">hours</span>
                          </span>
                          <RowEditIcons
                            resetDisabled={s().repeatHours === DEFAULT_REPEAT_HOURS}
                            resetTitle={`Reset to default (${DEFAULT_REPEAT_HOURS}) (R)`}
                            resetLabel="Reset repeat interval to default"
                            onReset={() => {
                              setSel(idxOf("repeatHours"));
                              resetRowToDefault("repeatHours");
                            }}
                            undoDisabled={!repeatDirty()}
                            undoLabel="Undo repeat interval change"
                            onUndo={() => {
                              setSel(idxOf("repeatHours"));
                              undoRow("repeatHours");
                            }}
                          />
                        </div>

                        <div
                          id="al-row-maxPerHour"
                          data-setting="maxPerHour"
                          class="set-row"
                          classList={{ "set-sel": sel() === idxOf("maxPerHour"), "set-dirty": maxDirty() }}
                          onClick={rowClick("maxPerHour")}
                        >
                          <span class="set-mark" aria-hidden="true">
                            {sel() === idxOf("maxPerHour") ? "▶" : ""}
                          </span>
                          <div class="set-id">
                            <div class="set-head">
                              <label class="set-key" for="al-in-max">
                                Max messages per hour
                              </label>
                              <Show when={maxDirty()}>
                                <span class="set-edited">● edited</span>
                              </Show>
                            </div>
                            <div class="set-sub">
                              <span class="set-help">Maximum alert messages sent to the Telegram group per hour (1–600).</span>
                              <span class="set-meta">
                                default {DEFAULT_MAX_PER_HOUR} / hour
                                <Show when={maxDirty()}>
                                  <span class="set-was"> · was {v().settings.maxPerHour}</span>
                                </Show>
                              </span>
                            </div>
                          </div>
                          <span class="set-edit al-inline-num">
                            <input
                              id="al-in-max"
                              type="number"
                              min="1"
                              max="600"
                              class="set-input set-num al-num-in"
                              value={s().maxPerHour}
                              onFocus={() => setSel(idxOf("maxPerHour"))}
                              onInput={(e) => editSettings((st) => void (st.maxPerHour = Number(e.currentTarget.value) || 0))}
                              onKeyDown={inputBlurKeys}
                            />
                            <span class="set-dur-unit">/ hour</span>
                          </span>
                          <RowEditIcons
                            resetDisabled={s().maxPerHour === DEFAULT_MAX_PER_HOUR}
                            resetTitle={`Reset to default (${DEFAULT_MAX_PER_HOUR}) (R)`}
                            resetLabel="Reset max messages per hour to default"
                            onReset={() => {
                              setSel(idxOf("maxPerHour"));
                              resetRowToDefault("maxPerHour");
                            }}
                            undoDisabled={!maxDirty()}
                            undoLabel="Undo max messages per hour change"
                            onUndo={() => {
                              setSel(idxOf("maxPerHour"));
                              undoRow("maxPerHour");
                            }}
                          />
                        </div>
                      </section>

                      {/* ---- ASSISTANT IN THE GROUP ---- */}
                      <section class="set-group" aria-label="Assistant in the group">
                        <h3 class="set-group-title">ASSISTANT IN THE GROUP</h3>
                        <Show when={!v().ai}>
                          <p class="set-note">
                            ⓘ The AI assistant is off, so the group gets alerts only.
                            <Show when={props.onOpenSetting}>
                              {(openSetting) => (
                                <>
                                  {" "}
                                  <button type="button" class="btn banner-jump" onClick={() => openSetting()("feature-ai")}>
                                    Open Server → feature-ai
                                  </button>
                                </>
                              )}
                            </Show>
                          </p>
                        </Show>
                        <p class="set-note set-note-warn">⚠ Everyone in the group can ask and read answers; the assistant reads as the role below, never reads Secrets, and changes nothing.</p>

                        {/* Group questions */}
                        <div
                          id="al-row-chat"
                          data-setting="chat"
                          class="set-row"
                          classList={{ "set-sel": sel() === idxOf("chat"), "set-dirty": chatDirty() }}
                          onClick={rowClick("chat")}
                        >
                          <span class="set-mark" aria-hidden="true">
                            {sel() === idxOf("chat") ? "▶" : ""}
                          </span>
                          <div class="set-id">
                            <div class="set-head">
                              <span class="set-key">Group questions</span>
                              <span class={`set-src ${s().chat ? "al-badge-on" : "al-badge-off"}`}>{s().chat ? "on" : "off"}</span>
                              <Show when={chatDirty()}>
                                <span class="set-edited">● edited</span>
                              </Show>
                            </div>
                            <div class="set-sub">
                              <span class="set-help">
                                Members may ask ({v().limits.questionsPerHour} an hour for the group, {v().limits.questionsPerUserPerMinute} a minute each).
                              </span>
                              <span class="set-meta">
                                default on{!v().canManageBot ? ` · ${SUPER_ADMIN_ONLY}` : ""}
                              </span>
                            </div>
                          </div>
                          <span class="set-edit">
                            <Show when={v().canManageBot} fallback={<span class={`set-value ${s().chat ? "set-val-on" : "set-val-off"}`}>{s().chat ? "on" : "off"}</span>}>
                              <button
                                id="al-in-chat"
                                type="button"
                                role="checkbox"
                                aria-checked={s().chat}
                                aria-label="Group questions enabled"
                                class={`set-bool ${s().chat ? "set-bool-on" : "set-bool-off"}`}
                                tabindex="-1"
                                onMouseDown={noMouseFocus}
                                onClick={() => {
                                  setSel(idxOf("chat"));
                                  editSettings((st) => void (st.chat = !st.chat));
                                  focusList();
                                }}
                              >
                                {s().chat ? "[x] on" : "[ ] off"}
                              </button>
                            </Show>
                          </span>
                          <RowEditIcons
                            resetDisabled={!v().canManageBot || s().chat === true}
                            resetTitle="Reset to default (on) (R)"
                            resetLabel="Reset group questions to default"
                            onReset={() => {
                              setSel(idxOf("chat"));
                              resetRowToDefault("chat");
                            }}
                            undoDisabled={!chatDirty()}
                            undoLabel="Undo group questions change"
                            onUndo={() => {
                              setSel(idxOf("chat"));
                              undoRow("chat");
                            }}
                          />
                        </div>

                        {/* Reads as role */}
                        <div
                          id="al-row-role"
                          data-setting="role"
                          class="set-row"
                          classList={{ "set-sel": sel() === idxOf("role"), "set-dirty": roleDirty() }}
                          onClick={rowClick("role")}
                        >
                          <span class="set-mark" aria-hidden="true">
                            {sel() === idxOf("role") ? "▶" : ""}
                          </span>
                          <div class="set-id">
                            <div class="set-head">
                              <label class="set-key" for={v().canManageBot ? "al-in-role" : undefined}>
                                Reads as
                              </label>
                              <Show when={roleDirty()}>
                                <span class="set-edited">● edited</span>
                              </Show>
                            </div>
                            <div class="set-sub">
                              <span class="set-help">Kubernetes role impersonated when answering questions in this group.</span>
                              <span class="set-meta">
                                default viewer{!v().canManageBot ? ` · ${SUPER_ADMIN_ONLY}` : ""}
                              </span>
                            </div>
                          </div>
                          <span class="set-edit">
                            <Show when={v().canManageBot} fallback={<span class="set-value">{s().identity.role}</span>}>
                              <Select
                                id="al-in-role"
                                value={s().identity.role}
                                options={["viewer", "editor", "admin"]}
                                onChange={(val) => {
                                  setSel(idxOf("role"));
                                  editSettings((st) => void (st.identity.role = val as Role));
                                }}
                              />
                            </Show>
                          </span>
                          <RowEditIcons
                            resetDisabled={!v().canManageBot || s().identity.role === "viewer"}
                            resetTitle="Reset to default (viewer) (R)"
                            resetLabel="Reset reads-as role to default"
                            onReset={() => {
                              setSel(idxOf("role"));
                              resetRowToDefault("role");
                            }}
                            undoDisabled={!roleDirty()}
                            undoLabel="Undo reads-as role change"
                            onUndo={() => {
                              setSel(idxOf("role"));
                              undoRow("role");
                            }}
                          />
                        </div>

                        {/* Allowed namespaces */}
                        <div
                          id="al-row-namespaces"
                          data-setting="namespaces"
                          class="set-row"
                          classList={{ "set-sel": sel() === idxOf("namespaces"), "set-dirty": nsDirty() }}
                          onClick={rowClick("namespaces")}
                        >
                          <span class="set-mark" aria-hidden="true">
                            {sel() === idxOf("namespaces") ? "▶" : ""}
                          </span>
                          <div class="set-id">
                            <div class="set-head">
                              <label class="set-key" for={v().canManageBot ? "al-in-ns" : undefined}>
                                Allowed namespaces
                              </label>
                              <Show when={nsDirty()}>
                                <span class="set-edited">● edited</span>
                              </Show>
                            </div>
                            <div class="set-sub">
                              <span class="set-help">Restrict the group assistant to these namespaces (empty: all that the role allows).</span>
                              <span class="set-meta">
                                default all{!v().canManageBot ? ` · ${SUPER_ADMIN_ONLY}` : ""}
                              </span>
                            </div>
                          </div>
                          <span class="set-edit">
                            <Show
                              when={v().canManageBot}
                              fallback={<span class="set-value">{s().identity.namespaces.length ? s().identity.namespaces.join(", ") : "all"}</span>}
                            >
                              <NsMultiSelect
                                id="al-in-ns"
                                label="Allowed namespaces"
                                placeholder="all that the role allows"
                                selected={s().identity.namespaces}
                                options={clusterNamespaces()}
                                onFocus={() => setSel(idxOf("namespaces"))}
                                onChange={(next) => editSettings((st) => void (st.identity.namespaces = next))}
                              />
                            </Show>
                          </span>
                          <RowEditIcons
                            resetDisabled={!v().canManageBot || s().identity.namespaces.length === 0}
                            resetTitle="Reset to default (all) (R)"
                            resetLabel="Reset allowed namespaces to default"
                            onReset={() => {
                              setSel(idxOf("namespaces"));
                              resetRowToDefault("namespaces");
                            }}
                            undoDisabled={!nsDirty()}
                            undoLabel="Undo allowed namespaces change"
                            onUndo={() => {
                              setSel(idxOf("namespaces"));
                              undoRow("namespaces");
                            }}
                          />
                        </div>

                        {/* Model */}
                        <div
                          id="al-row-model"
                          data-setting="model"
                          class="set-row"
                          classList={{ "set-sel": sel() === idxOf("model"), "set-dirty": modelDirty() }}
                          onClick={rowClick("model")}
                        >
                          <span class="set-mark" aria-hidden="true">
                            {sel() === idxOf("model") ? "▶" : ""}
                          </span>
                          <div class="set-id">
                            <div class="set-head">
                              <label class="set-key" for={v().canManageBot ? "al-in-model" : undefined}>
                                Model
                              </label>
                              <Show when={modelDirty()}>
                                <span class="set-edited">● edited</span>
                              </Show>
                            </div>
                            <div class="set-sub">
                              <span class="set-help">AI model used for group questions.</span>
                              <span class="set-meta">
                                default first usable model{!v().canManageBot ? ` · ${SUPER_ADMIN_ONLY}` : ""}
                              </span>
                            </div>
                          </div>
                          <span class="set-edit">
                            <Show when={v().canManageBot} fallback={<span class="set-value">{s().model || "first usable model"}</span>}>
                              <Select
                                id="al-in-model"
                                value={s().model}
                                options={[{ value: "", label: "first usable model" }, ...v().models.map((m) => ({ value: m, label: m }))]}
                                onChange={(val) => {
                                  setSel(idxOf("model"));
                                  editSettings((st) => void (st.model = val));
                                }}
                              />
                            </Show>
                          </span>
                          <RowEditIcons
                            resetDisabled={!v().canManageBot || s().model === ""}
                            resetTitle="Reset to default (first usable model) (R)"
                            resetLabel="Reset model to default"
                            onReset={() => {
                              setSel(idxOf("model"));
                              resetRowToDefault("model");
                            }}
                            undoDisabled={!modelDirty()}
                            undoLabel="Undo model change"
                            onUndo={() => {
                              setSel(idxOf("model"));
                              undoRow("model");
                            }}
                          />
                        </div>
                      </section>

                      {/* ---- DELIVERY LOG ---- */}
                      <section class="set-group" aria-label="Delivery log">
                        <h3 class="set-group-title">DELIVERY LOG ({v().deliveries.length})</h3>
                        <Show when={v().deliveries.length} fallback={<p class="set-note">Nothing sent yet.</p>}>
                          <table class="al-table al-log">
                            <thead>
                              <tr>
                                <th scope="col">Time</th>
                                <th scope="col">Alert</th>
                                <th scope="col">What</th>
                                <th scope="col">Result</th>
                              </tr>
                            </thead>
                            <tbody>
                              <For each={v().deliveries}>
                                {(d) => (
                                  <tr data-delivery={d.result}>
                                    <td>{when(d.at)}</td>
                                    <td>
                                      {kindTitle(d.kind)}
                                      {d.state === "repeat" ? " (still open)" : d.state === "resolved" ? " (resolved)" : ""}
                                    </td>
                                    <td title={(d.items ?? []).join("\n")}>
                                      {d.items?.[0] ?? ""}
                                      {d.count > 1 ? ` and ${d.count - 1} more` : ""}
                                    </td>
                                    <td classList={{ "al-bad": d.result !== "sent" }}>
                                      {d.result}
                                      {d.error ? `: ${d.error}` : ""}
                                    </td>
                                  </tr>
                                )}
                              </For>
                            </tbody>
                          </table>
                        </Show>
                      </section>
                    </>
                  );
                }}
              </Match>
            </Switch>
          </div>
          <Show when={!props.embedded}>
            <SaveBar
              status={saving() ? "saving…" : changeCount() === 0 ? "no changes" : `${changeCount()} ${changeCount() === 1 ? "change" : "changes"}`}
              canSave={changeCount() > 0 && !saving() && !tokenSaving()}
              canDiscard={changeCount() > 0 && !saving() && !tokenSaving()}
              onSave={() => void save()}
              onDiscard={discardAll}
            />
          </Show>
      </div>
      <Show when={showKeys()}>
        <ShortcutsModal
          title="Alerts keyboard shortcuts"
          items={DIALOG_KEYS}
          onClose={() => {
            setShowKeys(false);
            focusList();
          }}
        />
      </Show>
      <Show when={unlinking()}>
        <ConfirmDialog
          title="Unlink the Telegram group"
          confirmLabel="Unlink"
          danger
          message={
            <p>
              k9w stops sending alerts for <b>{props.cluster.id}</b> to <b>{view()?.chatTitle || "the group"}</b> and deletes its group conversations.
            </p>
          }
          onCancel={() => setUnlinking(false)}
          onConfirm={() => void doUnlink()}
        />
      </Show>
    </>
  );
}

export default ClusterAlertsPanel;
