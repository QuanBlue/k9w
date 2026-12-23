// Admin console, section AI: the assistant's providers, models, shared keys, who may use it,
// limits and usage. Everything but the keys is edited locally and saved in one go (the whole
// document, with a step-up); a key is sent at once and never shown again. j/k move over the
// rows (provider, model, groups, limits), Enter edits the row, and Esc comes back to the list.
// While the assistant is off (--feature-ai) the page is read-only.

import { createEffect, createMemo, createRoot, createSignal, For, Index, on, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ConfirmDialog, LeaveDialog } from "../../components/Dialogs";
import { Banner, Frame } from "../../components/Frame";
import { InfoTip, suppressFocusTip } from "../../components/InfoTip";
import { SaveBar, type SaveBarChangedItem } from "../../components/SaveBar";
import { Check } from "../../components/Check";
import { Select } from "../../components/Select";
import { settingSourceBadge, SourceBadge } from "../../components/SourceBadge";
import { isSuperAdmin } from "../../api";
import type { Binding } from "../../keys";
import { adminRoute } from "../../admin";
import { normalize, sameValue } from "../../adminSettings";
import { useEnv } from "../../views/env";
import { PendingBanner, SettingsOverlays } from "../../views/SettingsView";
import { createSettingsStore, type SettingsStore } from "../../views/settingsStore";
import {
  addListedModels,
  addModelProblem,
  addProvider,
  aiErrorText,
  appendModel,
  addRow,
  cursorRows,
  DEFAULT_COMPACT_AT,
  DEFAULT_CONTEXT_TOKENS,
  DEFAULT_KEEP_RESULTS,
  DEFAULT_TOOL_CALLS,
  COMPAT,
  cursorField,
  EFFORTS,
  editGuard,
  editQuestionLog,
  emptyModel,
  editLimits,
  editModel,
  editOwnKeyLimits,
  editProvider,
  editRow,
  fileSets,
  freeGroups,
  GUARD_TEXT,
  GUARDS,
  guardOf,
  QUESTION_LOG_LABEL,
  QUESTION_LOGS,
  questionLogOf,
  hasProblemUnder,
  keyStateText,
  limitText,
  ID_REQUIRED,
  problemAt,
  removeModel,
  removeProvider,
  removeRow,
  resetTarget,
  rowNameProblem,
  statusLine,
  toggleGroup,
  TYPES,
  typeLabel,
  usageLines,
  usageNote,
  type ConfigField,
  type Cursor,
  type FLimits,
  type FModel,
  type RowsKind,
} from "./form";
import type { AiKeep } from "./keep";
import { ModelCombo } from "./ModelCombo";
import { StoredConvs } from "./StoredConvs";
import { checkPlan, createModelList, endpointChanged, keyTestPlan, loadedModels, modelsStatus, planList, sameBase, type ModelList } from "./models";
import { takeKey, type KeyField } from "../keyinput";
import { createAiAdminStore, type AiAdminStore } from "./store";
import "./admin.css";

const EFFORT_OPTS = EFFORTS.map((ef) => ({ value: ef, label: ef === "" ? "none" : ef }));

type Leave = { go: () => void };
type Ask = { kind: "provider"; p: number } | { kind: "reset" } | { kind: "key"; id: string };
type KeyTestState = { state: "running" } | { state: "ok"; text: string } | { state: "err"; error: string };

const keyTestText = (s: KeyTestState, hasConfigured: boolean): string =>
  s.state === "running" ? "testing…" : s.state === "ok" ? s.text : `failed: ${s.error}${hasConfigured ? " (keeping current key)" : ""}`;

const OFF = "AI assistant is off: turn on the switch above (feature-ai) and save";

export default function AdminAI(props: { keep: AiKeep; settingsStore?: SettingsStore }): JSX.Element {
  const env = useEnv();
  const keep = props.keep;
  const st: AiAdminStore =
    keep.store ??
    createRoot((dispose) => {
      keep.dispose = dispose;
      return (keep.store = createAiAdminStore());
    });
  // The results of the key and secret calls go to the toast.
  st.flashTo((text, level) => env.flash(text, level));
  const ownSettings = !props.settingsStore;
  const sst: SettingsStore = props.settingsStore ?? createSettingsStore(env);
  let list: HTMLDivElement | undefined;
  const [sel, setSel] = createSignal(0);
  const [ask, setAsk] = createSignal<Ask | null>(null);
  const [resetKeys, setResetKeys] = createSignal(false);
  const [saved, setSaved] = createSignal(false);
  // An empty provider id says "required" only once a save was tried, not while the row is new.
  const [tried, setTried] = createSignal(false);
  const [groupPick, setGroupPick] = createSignal("");
  const [leave, setLeave] = createSignal<Leave | null>(null);
  const [typedKeyMap, setTypedKeyMap] = createSignal<Record<number, boolean>>({});
  const setProviderTyped = (idx: number, on: boolean) =>
    setTypedKeyMap((prev) => {
      if (!!prev[idx] === on) return prev;
      const next = { ...prev };
      if (on) next[idx] = true;
      else delete next[idx];
      return next;
    });
  /** The model listing of each provider row, for the keys L (load the list) and A (add all). */
  const lists = new Map<number, { list: ModelList; addAll: () => void }>();
  /** The "check & add" of each provider's add row, for opening it (m) and Enter in one of its fields. */
  const adders = new Map<number, { submit: () => void; open: () => void }>();
  /** Shared-key edit/test/save controls of each provider row, for keyboard actions and Save/Discard/Reset. */
  const keyControls = new Map<
    number,
    {
      open: () => void;
      cancel: () => void;
      onEnter: () => void;
      tested: () => boolean;
      testWith: (key: string) => Promise<boolean>;
      afterSave: () => void;
    }
  >();

  const v = () => st.view();
  const ro = () => st.readOnly();
  // A field the file configuration sets (Helm ai.config, --ai-config outside a cluster) is disabled:
  // the console cannot change it and the server refuses to. The other fields edit directly; Save
  // stores only the fields that differ from the file (_partial), so the rest keeps following it.
  const fset = (f: ConfigField) => fileSets(v(), f);
  /** A configuration field cannot be edited: read-only store, or the file sets it. */
  const fro = (f: ConfigField) => ro() || fset(f);
  /** Why a field the file sets cannot be edited here. */
  const fileSetHint = (f: ConfigField) =>
    inCluster() ? `${f} is set by Helm (ai.config.${f}): change it with helm upgrade` : `${f} is set by the file ${v()?.file || "of --ai-config"}: change it there`;
  /** The Helm (file) badge of a field the file sets; nothing for the others. */
  const FileBadge = (p: { field: ConfigField }): JSX.Element => (
    <Show when={fset(p.field)}>
      <SourceBadge state="helm" inCluster={inCluster()} localKind="file" helmKey={`ai.config.${p.field}`} data={{ "data-file-field": p.field }} />
    </Show>
  );
  const isSuper = () => !!env.me && isSuperAdmin(env.me);
  const inCluster = () => !!env.me.inCluster || !!sst.state()?.live;
  const featureSetting = createMemo(() => sst.state()?.settings.find((s) => s.key === "feature-ai"));
  const settingsUnavailable = () => {
    const err = sst.loadError();
    return !!err && /ignore-settings|without the supervisor/i.test(err);
  };
  const settingsManaged = () => sst.readOnly() || !!featureSetting()?.readOnly || settingsUnavailable();
  const canEditSwitch = () => isSuper() && !!featureSetting() && !sst.readOnly() && !featureSetting()!.readOnly && !sst.loadError();
  const savedEnabled = () => {
    const s = featureSetting();
    return s ? normalize("bool", s.value) === "true" : !!(v()?.enabled);
  };
  const defaultEnabled = () => {
    const s = featureSetting();
    return s ? normalize("bool", s.default) === "true" : false;
  };
  const featureEdit = () => {
    const s = featureSetting();
    return s ? sst.edits()[s.key] : undefined;
  };
  const switchReset = () => featureEdit() === null;
  const switchDirty = () => {
    const s = featureSetting();
    return s ? sst.changes().some((c) => c.key === s.key) : false;
  };
  const switchVal = () => {
    const s = featureSetting();
    if (!s) return !!(v()?.enabled);
    const e = sst.edits()[s.key];
    return normalize("bool", e === undefined || e === null ? s.value : e) === "true";
  };
  const switchBadge = () => {
    if (settingsManaged()) {
      const s = featureSetting();
      return settingSourceBadge(s?.source ?? (v()?.enabled ? "flag" : "default"), { readOnly: true, inCluster: inCluster() });
    }
    const s = featureSetting();
    return settingSourceBadge(s?.source ?? (v()?.enabled ? "flag" : "default"), { readOnly: false, inCluster: inCluster() });
  };
  // The feature-ai switch set by the deployment (Helm ai.enabled; a flag or the environment outside a
  // cluster) is disabled: the console cannot change it. A console value stored before can be removed.
  const switchHelmSet = () => !!featureSetting()?.deploymentSet;
  const switchHelmHint = () =>
    inCluster() ? "feature-ai is set by Helm (ai.enabled): change it with helm upgrade --set ai.enabled=…" : "feature-ai is set by a flag or the environment: change it there and restart k9w";
  const switchReadOnlyReason = (): string => {
    if (!isSuper()) return "Only members of k9w:super-admin can change this.";
    const s = featureSetting();
    if (s?.readOnly && s.readOnlyReason) return s.readOnlyReason;
    if (sst.readOnly()) return "Managed by the deployment (Helm chart values: ai.enabled); change with helm upgrade --set.";
    if (settingsUnavailable()) return "Managed by the deployment flags (--feature-ai); web settings are disabled (--ignore-settings).";
    if (sst.loadError()) return sst.loadError()!;
    return "Loading settings…";
  };
  const switchAtDefault = () => {
    const s = featureSetting();
    return !!s && !switchReset() && sameValue("bool", switchVal() ? "true" : "false", s.default);
  };
  const canResetSwitchToDefault = () => {
    const s = featureSetting();
    if (!s || !canEditSwitch() || switchReset() || switchAtDefault()) return false;
    return !(!switchDirty() && s.source !== "web" && sameValue("bool", s.value, s.default));
  };
  const canRemoveWebSwitch = () => {
    const s = featureSetting();
    return !!s && canEditSwitch() && s.source === "web" && !switchReset();
  };

  const rows = createMemo(() => cursorRows(st.form(), switchVal() && !!v()?.enabled));
  const current = (): Cursor => rows()[Math.min(sel(), rows().length - 1)]!;
  const isSel = (id: string) => current()?.id === id;
  const status = createMemo(() => (v() ? statusLine(v()!) : null));
  const groups = () => v()?.groups ?? [];
  const typedKeyEntries = createMemo(() =>
    Object.entries(typedKeyMap())
      .filter(([, on]) => on)
      .map(([k]) => {
        const idx = Number(k);
        const id = st.form().providers[idx]?.id.trim();
        return { idx, label: id ? `shared key (${id})` : `shared key (#${idx + 1})` };
      }),
  );
  const changeLabels = () => [
    ...(switchDirty() ? ["feature-ai"] : []),
    ...st.changes(),
    ...typedKeyEntries().map((x) => x.label),
  ];
  const nChanges = () => changeLabels().length;
  const hasDirty = () => switchDirty() || st.dirty() || typedKeyEntries().length > 0;

  function jumpToChange(label: string) {
    if (label === "feature-ai") {
      moveTo("aia-row-enabled");
      document.getElementById("aia-row-enabled")?.scrollIntoView?.({ block: "center" });
      return;
    }
    const provMatch = /^(?:add|change) provider (.+)$/.exec(label);
    if (provMatch) {
      const targetId = provMatch[1];
      const idx = st.form().providers.findIndex((p) => (p.id.trim() || "(new)") === targetId);
      if (idx >= 0) {
        moveTo(`aia-row-p${idx}`);
        document.getElementById(`aia-row-p${idx}`)?.scrollIntoView?.({ block: "center" });
        return;
      }
    }
    const keyEntry = typedKeyEntries().find((x) => x.label === label);
    if (keyEntry) {
      const el = document.getElementById(`aia-key-p${keyEntry.idx}`);
      el?.scrollIntoView?.({ block: "center" });
      el?.focus?.();
      return;
    }
    const sectionMap: [RegExp, string][] = [
      [/provider/, '[aria-label="Providers"]'],
      [/allowed groups/, '[aria-label="Access"]'],
      [/limits/, '[aria-label="Limits"]'],
      [/guardrails|question log/, '[aria-label="Guardrails"]'],
      [/Prometheus|metrics/, '[aria-label="Metrics"]'],
    ];
    for (const [re, selCss] of sectionMap) {
      if (re.test(label)) {
        list?.querySelector(selCss)?.scrollIntoView?.({ block: "center" });
        return;
      }
    }
  }

  const changedItems = createMemo((): SaveBarChangedItem[] =>
    changeLabels().map((label, idx) => ({
      id: `${idx}:${label}`,
      label,
      onJump: () => jumpToChange(label),
    })),
  );
  const probs = () => st.problems();
  const bad = (path: string) => {
    const m = problemAt(probs(), path);
    return m === ID_REQUIRED && !tried() ? "" : m;
  };

  onMount(() => {
    if (!st.view() || !st.dirty()) void st.reload();
    if (ownSettings && isSuper() && !sst.state() && !sst.loadError()) void sst.reload();
  });
  createEffect(on(st.form, () => setSaved(false)));
  createEffect(
    on(
      () => sst.state()?.restartedAt,
      (cur, prev) => {
        if (prev && cur && cur !== prev) void st.reload();
      },
      { defer: true },
    ),
  );

  // Leaving with unsaved edits, by any route (another section, Esc, a command, a breadcrumb,
  // the browser's back, signing out), asks first, like the Security and Server sections.
  onMount(() => {
    const off = env.router.setGuard((_to, go) => {
      if (!hasDirty()) return true;
      setAsk(null);
      setLeave({ go });
      return false;
    });
    const unload = (e: BeforeUnloadEvent) => {
      if (!hasDirty()) return;
      e.preventDefault();
      e.returnValue = "";
    };
    window.addEventListener("beforeunload", unload);
    onCleanup(() => {
      off();
      window.removeEventListener("beforeunload", unload);
    });
  });

  const focusList = () => queueMicrotask(() => list?.focus({ preventScroll: true }));
  /** editable() for a configuration field: also refuses one the file sets. */
  const fieldEditable = (f: ConfigField | undefined): boolean => {
    if (!editable()) return false;
    if (!f || !fset(f)) return true;
    env.flash(fileSetHint(f), "warn");
    return false;
  };
  const editable = (): boolean => {
    if (!switchVal()) {
      env.flash(OFF, "warn");
      return false;
    }
    if (!ro()) return true;
    env.flash(
      v()?.enabled === false
        ? "save the AI assistant switch first to enable editing (feature-ai)"
        : `read-only: ${v()?.storeProblem || "changes cannot be saved"}`,
      "warn",
    );
    return false;
  };

  function move(to: number) {
    const n = rows().length;
    const i = Math.min(Math.max(to, 0), n - 1);
    setSel(i);
    document.getElementById(rows()[i]!.id)?.scrollIntoView({ block: "nearest" });
  }
  const moveTo = (id: string) => {
    const i = rows().findIndex((r) => r.id === id);
    if (i >= 0) move(i);
  };
  function focusRow(c: Cursor) {
    queueMicrotask(() => {
      const el = document.getElementById(c.id)?.querySelector<HTMLElement>(".aia-first");
      el?.focus();
      if (el instanceof HTMLInputElement && el.type !== "checkbox") el.select();
    });
  }
  const provOf = (c: Cursor | undefined) => (c && (c.kind === "provider" || c.kind === "model") ? c.p : -1);

  /** Shared keys typed but not yet stored with "set": provider row and key. */
  function typedKeys(): { p: number; key: string }[] {
    return [...document.querySelectorAll<HTMLInputElement>(".aia-key-input")]
      .filter((el) => el.value.trim() !== "")
      .map((el) => ({ p: Number(el.dataset.p), key: el.value }));
  }

  function toggleSwitch() {
    if (!canEditSwitch()) {
      env.flash(switchReadOnlyReason(), "warn");
      return;
    }
    if (switchHelmSet()) {
      env.flash(switchHelmHint(), "warn");
      return;
    }
    const s = featureSetting()!;
    sst.edit(s, switchVal() ? "false" : "true");
  }
  function resetSwitchToDefault() {
    const s = featureSetting();
    if (!s || !canEditSwitch() || switchHelmSet()) return;
    sst.edit(s, s.default);
  }
  function undoSwitch() {
    const s = featureSetting();
    if (!s || !switchDirty()) return;
    sst.unedit(s.key);
  }
  function removeWebSwitch() {
    const s = featureSetting();
    if (!s || !canEditSwitch()) return;
    if (sst.edits()[s.key] === null) sst.unedit(s.key);
    else if (s.source === "web") sst.edit(s, null);
  }
  function discardAll() {
    if (switchDirty()) sst.unedit("feature-ai");
    if (st.dirty()) st.discard();
    for (const kc of keyControls.values()) kc.cancel();
    setTypedKeyMap({});
  }

  async function doSave(after?: () => void): Promise<boolean> {
    if (switchDirty()) {
      if (!canEditSwitch()) {
        env.flash(switchReadOnlyReason(), "warn");
        return false;
      }
      sst.requestSave(() => {
        if (!switchVal()) st.discard();
        void st.reload().then(() => after?.());
      });
      return false;
    }
    if (!editable()) return false;
    setTried(true);
    const pending = typedKeys();

    for (const { p, key } of pending) {
      const kc = keyControls.get(p);
      if (kc && !kc.tested()) {
        const ok = await kc.testWith(key);
        if (!ok) {
          env.flash("shared key test failed — fix the key before saving", "err");
          return false;
        }
      }
    }

    const wasDirty = st.dirty();
    if (!wasDirty && pending.length === 0) {
      env.flash("nothing to save: no edits", "warn");
      return false;
    }
    if (wasDirty) {
      if (!(await st.save())) return false;
      setSaved(true);
    }
    // A key typed in a provider's field is saved with the configuration, after it: a provider
    // saved just now then exists, and a changed address (which wipes stored keys) does not wipe it.
    // The rows may have been rendered again by the save, so the key goes into the current field.
    let savedKeys = 0;
    for (const { p, key } of pending) {
      const el = document.getElementById(`aia-key-p${p}`) as HTMLInputElement | null;
      if (!el) continue;
      el.value = key;
      if (await submitKey(p, el)) {
        savedKeys++;
        keyControls.get(p)?.afterSave();
      }
    }
    if (wasDirty && savedKeys === 0) {
      env.flash("AI configuration saved: it applies now, no restart", "ok");
    }
    after?.();
    return true;
  }

  /** Turning the assistant on is still unsaved: Add provider saves the switch first (k9w may restart), then adds the row. */
  const enablePending = () => switchDirty() && switchVal() && ro();
  function addProviderOrEnable() {
    if (enablePending()) void doSave(addProviderRow);
    else addProviderRow();
  }
  function addProviderRow() {
    if (!fieldEditable("providers")) return;
    const n = st.form().providers.length;
    st.edit(addProvider);
    if (st.form().providers.length === n) return env.flash("at most 16 providers", "warn");
    moveTo(`aia-row-p${n}`);
    focusRow(current());
  }

  /** The m key and the button: opens the add row of provider p and moves focus to its model id field. */
  function addModelRow(p: number) {
    adders.get(p)?.open();
  }

  /**
   * The check button of a model row. A model that is saved, on a provider whose address is as
   * saved, is checked as saved (with the shared key); any other is checked live with check-draft
   * against the provider as typed.
   */
  function runCheck(p: number, mi: number) {
    const prov = st.form().providers[p]!;
    const m = prov.models[mi]!;
    const id = prov.id.trim();
    const mid = m.id.trim();
    const savedProv = (v()?.config.providers ?? []).find((x) => x.id === id);
    const asSaved = !!savedProv && savedProv.type === prov.type && savedProv.allowInsecure === prov.allowInsecure && sameBase(prov.type, savedProv.baseURL, prov.baseURL) && savedProv.models.some((x) => x.id === mid);
    if (asSaved) return void st.check(id, mid);
    const keyEl = document.getElementById(`aia-key-p${p}`) as HTMLInputElement | null;
    const cp = checkPlan(prov, { typedKey: (keyEl?.value.trim() ?? "") !== "", saved: savedProv, keyState: v()?.keys[id] });
    if (!cp.req) return void env.flash(cp.problem, "warn");
    void st.check(id, mid, { req: cp.req, model: m, field: keyEl });
  }

  function act(b: Binding) {
    const c = current();
    switch (b.action) {
      case "down":
        return move(sel() + 1);
      case "up":
        return move(sel() - 1);
      case "top":
        return move(0);
      case "bottom":
        return move(rows().length - 1);
      case "pageDown":
        return move(sel() + 5);
      case "pageUp":
        return move(sel() - 5);
      case "aiaEdit":
        if (c?.kind === "enabled") return toggleSwitch();
        if (c?.kind === "metrics" ? !editable() : !fieldEditable(cursorField(c))) return;
        return focusRow(c);
      case "aiaAdd":
        return addProviderOrEnable();
      case "aiaModel": {
        if (!fieldEditable("providers")) return;
        const p = provOf(c);
        if (p < 0) return env.flash("move to a provider or one of its models first", "warn");
        return addModelRow(p);
      }
      case "aiaDelete":
        if (!c || !fieldEditable(cursorField(c))) return;
        if (c.kind === "provider") return setAsk({ kind: "provider", p: c.p });
        if (c.kind === "model") return (st.edit((f) => removeModel(f, c.p, c.m)), move(sel()));
        if (c.kind === "row") return (st.edit((f) => removeRow(f, c.rows, c.i)), move(sel()));
        return env.flash("this row cannot be deleted", "warn");
      case "aiaKey": {
        const p = provOf(c);
        if (p < 0) return env.flash("move to a provider first", "warn");
        if (!editable()) return;
        return void keyControls.get(p)?.open();
      }
      case "aiaKeyDelete": {
        const p = provOf(c);
        if (p < 0) return env.flash("move to a provider first", "warn");
        if (!editable()) return;
        const id = st.form().providers[p]!.id.trim();
        if (v()?.keys[id] !== "web") return env.flash(`${id || "this provider"} has no key stored on the web`, "warn");
        return setAsk({ kind: "key", id });
      }
      case "aiaCheck": {
        if (!switchVal()) return void editable();
        const p = provOf(c);
        if (p < 0) return env.flash("move to a model first", "warn");
        const mi = c?.kind === "model" ? c.m : 0;
        if (!st.form().providers[p]!.models[mi]) return env.flash("this provider has no model to check", "warn");
        return runCheck(p, mi);
      }
      case "aiaGroupRow":
        if (!fieldEditable("groupLimits")) return;
        return void document.getElementById("aia-add-group")?.focus();
      case "aiaUserRow":
        if (!fieldEditable("userLimits")) return;
        return void document.getElementById("aia-add-user")?.focus();
      case "aiaLoad": {
        const p = provOf(c);
        if (p < 0) return env.flash("move to a provider first", "warn");
        return loadModels(p);
      }
      case "aiaAddAll": {
        if (!fieldEditable("providers")) return;
        const p = provOf(c);
        if (p < 0) return env.flash("move to a provider first", "warn");
        return lists.get(p)?.addAll();
      }
      case "aiaSave":
        return void doSave();
      case "aiaDiscard":
        if (!hasDirty()) return env.flash("no edits to discard", "warn");
        discardAll();
        return env.flash("edits discarded");
      case "aiaReset":
        if (!editable()) return;
        if (!status()?.canReset) return env.flash(v()?.source === "file" ? "the configuration is the file already" : "no configuration was saved on the web: nothing to reset", "warn");
        return setResetKeys(false), setAsk({ kind: "reset" });
      case "escape":
        return env.back();
    }
  }

  createEffect(() => env.setView({ ctxs: ["global", "nav", "aiadmin"], labels: {}, helpTitle: "AI", act }));

  /** Keys typed in a control of the section stay there; Esc and Enter bring the focus back to the list. */
  function onFieldKey(e: KeyboardEvent) {
    const t = e.target as HTMLElement;
    if (t === list) {
      if (e.key === " " && !e.ctrlKey && !e.metaKey && !e.altKey && current()?.kind === "enabled") {
        e.preventDefault();
        e.stopPropagation();
        return toggleSwitch();
      }
      if ((e.key === "L" || e.key === "A") && !e.ctrlKey && !e.metaKey && !e.altKey) {
        const p = provOf(current());
        if (p < 0) return void env.flash("move to a provider first", "warn");
        e.preventDefault();
        e.stopPropagation();
        if (e.key === "L") loadModels(p);
        else if (fieldEditable("providers")) lists.get(p)?.addAll();
      }
      return;
    }
    e.stopPropagation();
    if (e.key === "Escape") {
      e.preventDefault();
      return focusList();
    }
    if (e.key !== "Enter" || !(t instanceof HTMLInputElement) || t.type === "checkbox") return;
    e.preventDefault();
    if (t.classList.contains("aia-key-input")) return void keyControls.get(Number(t.dataset.p))?.onEnter();
    const addRow = t.closest<HTMLElement>(".aia-addmrow");
    if (addRow) return void adders.get(Number(addRow.dataset.p))?.submit();
    if (t.id === "aia-add-user") return addUserRow(t);
    focusList();
  }

  function loadModels(p: number) {
    if (!editable()) return;
    lists.get(p)?.list.refresh();
  }

  async function submitKey(p: number, input: HTMLInputElement): Promise<boolean> {
    const id = st.form().providers[p]?.id.trim() ?? "";
    const ok = await st.setKey(id, input);
    if (ok) env.flash(`key of ${id} saved: it is never shown again`, "ok");
    return ok;
  }

  function addGroupRow() {
    const g = groupPick() || freeGroups(st.form(), groups())[0] || "";
    const why = rowNameProblem(st.form(), "groupLimits", g, groups());
    if (why) return env.flash(why, "warn");
    st.edit((f) => addRow(f, "groupLimits", g));
    setGroupPick("");
  }
  function addUserRow(input: HTMLInputElement) {
    const n = input.value.trim();
    const why = rowNameProblem(st.form(), "userLimits", n, groups());
    if (why) return env.flash(why, "warn");
    st.edit((f) => addRow(f, "userLimits", n));
    input.value = "";
  }

  async function confirmAsk() {
    const a = ask();
    setAsk(null);
    if (!a) return;
    if (a.kind === "provider") {
      st.edit((f) => removeProvider(f, a.p));
      move(sel());
    } else if (a.kind === "reset") {
      const clearKeys = resetKeys();
      setResetKeys(false);
      if (await st.reset(clearKeys)) {
        for (const kc of keyControls.values()) kc.cancel();
        setTypedKeyMap({});
        const base = v()?.file ? (inCluster() ? "Reverted to Helm values" : "Reverted to file configuration") : "Cleared console AI configuration";
        env.flash(clearKeys ? `${base} (console API keys deleted)` : base);
      }
    } else if (await st.deleteKey(a.id)) {
      for (const kc of keyControls.values()) kc.cancel();
      env.flash(`shared key of ${a.id} deleted`, "ok");
    }
    focusList();
  }

  // ---- small pieces ----

  const Prob = (p: { path: string }): JSX.Element => (
    <Show when={bad(p.path)}>
      <span class="set-problem aia-prob" role="alert">
        {" "}
        {bad(p.path)}
      </span>
    </Show>
  );

  /** A labelled field: the name above the control, its problem on its own line under it. */
  const Fld = (p: { label: string; path?: string; cls?: string; tip?: string; tipId?: string; forId?: string; children: JSX.Element }): JSX.Element => (
    <Show
      when={p.tip}
      fallback={
        <label class={`aia-fld ${p.cls ?? ""}`}>
          <span class="aia-fld-name">{p.label}</span>
          {p.children}
          <Show when={p.path}>
            <Prob path={p.path!} />
          </Show>
        </label>
      }
    >
      <div class={`aia-fld ${p.cls ?? ""}`}>
        <span class="info-tip-label">
          <label class="aia-fld-name" for={p.forId}>
            {p.label}
          </label>
          <InfoTip id={p.tipId} for={p.forId} label={`Info for ${p.label}`} text={p.tip!} />
        </span>
        {p.children}
        <Show when={p.path}>
          <Prob path={p.path!} />
        </Show>
      </div>
    </Show>
  );

  function LimitInputs(p: { l: FLimits; path: string; edit: (patch: Partial<FLimits>) => void; extra?: JSX.Element }): JSX.Element {
    /** The configuration field of one input: limits.x and ownKeyLimits.x one by one, a group or user row as its map. */
    const fieldOf = (key: keyof FLimits): ConfigField =>
      (p.path === "limits" || p.path === "ownKeyLimits" ? `${p.path}.${key}` : p.path.split(".")[0]) as ConfigField;
    const field = (key: keyof FLimits, label: string) => (
      <label class="aia-lim">
        <span class="aia-lim-name">
          {label}
          <Show when={p.path === "limits" || p.path === "ownKeyLimits"}>
            {" "}
            <FileBadge field={fieldOf(key)} />
          </Show>
        </span>
        <input
          class="set-input aia-num"
          classList={{ "aia-first": key === "requestsPerMinute" }}
          inputmode="numeric"
          autocomplete="off"
          spellcheck={false}
          placeholder="unlimited"
          disabled={fro(fieldOf(key))}
          value={p.l[key]}
          aria-invalid={bad(`${p.path}.${key}`) !== ""}
          onInput={(e) => p.edit({ [key]: e.currentTarget.value })}
        />
        <span class="aia-lim-text">{limitText(p.l[key])}</span>
        <Prob path={`${p.path}.${key}`} />
      </label>
    );
    return (
      <>
        {field("requestsPerMinute", "requests/min")}
        {field("tokensPerDay", "tokens/day")}
        {p.extra}
      </>
    );
  }

  function LimitRow(p: { kind: RowsKind; i: number }): JSX.Element {
    const r = () => st.form()[p.kind][p.i]!;
    const id = p.kind === "groupLimits" ? `aia-row-lg${p.i}` : `aia-row-lu${p.i}`;
    return (
      <div id={id} class="aia-row aia-lrow" classList={{ "aia-sel": isSel(id) }} data-name={r().name} onClick={() => moveTo(id)}>
        <span class="aia-mark" aria-hidden="true">
          {isSel(id) ? "▶" : ""}
        </span>
        <span class="aia-name">{r().name}</span>
        <Prob path={`${p.kind}.${p.i}.name`} />
        <LimitInputs l={r().limits} path={`${p.kind}.${p.i}`} edit={(patch) => st.edit((f) => editRow(f, p.kind, p.i, patch))} />
        <button
          type="button"
          class="tool set-ico set-ico-danger aia-ldel"
          tabindex="-1"
          disabled={fro(p.kind)}
          aria-label={`Remove ${r().name} limit`}
          title="Remove this row (ctrl-d)"
          onClick={() => st.edit((f) => removeRow(f, p.kind, p.i))}
        >
          ×
        </button>
      </div>
    );
  }

  function MetricsSection(): JSX.Element {
    return (
      <section class="set-group aia-section aia-metrics" aria-label="Metrics (per cluster)">
        <div class="set-group-head">
          <h3 class="set-group-title">Metrics (per cluster)</h3>
          <InfoTip
            label="Info for Metrics (per cluster)"
            text="Each cluster uses its own metrics source configured under Admin > Clusters. The assistant automatically queries only the active cluster's Prometheus-compatible server."
          />
        </div>
        <div id="aia-row-metrics" class="aia-row aia-metricsrow" classList={{ "aia-sel": isSel("aia-row-metrics") }} onClick={() => moveTo("aia-row-metrics")}>
          <span class="aia-mark" aria-hidden="true">
            {isSel("aia-row-metrics") ? "▶" : ""}
          </span>
          <button
            type="button"
            id="aia-open-clusters"
            class="btn aia-first"
            onClick={(e) => {
              e.stopPropagation();
              env.router.navigate(adminRoute("clusters"));
            }}
          >
            &lt;Open Clusters →&gt;
          </button>
        </div>
      </section>
    );
  }

  const confirmBody = (a: Ask): JSX.Element => {
    if (a.kind === "reset") {
      const cur = v()!;
      const provCount = cur.config.providers.length;
      const sharedKeys = Object.values(cur.keys).filter((k) => k === "web").length;
      const personalKeys = Object.values(cur.userKeys).reduce((sum, n) => sum + n, 0);
      const target = cur.file ? (inCluster() ? "Helm values (ai.config)" : resetTarget(cur)) : "an empty configuration";
      return (
        <>
          <p>
            The configuration overrides saved on this page ({provCount} {provCount === 1 ? "provider" : "providers"}) are dropped and k9w reverts to <b>{target}</b>. API keys entered in the console
            ({sharedKeys} shared {sharedKeys === 1 ? "key" : "keys"}, {personalKeys} personal {personalKeys === 1 ? "key" : "keys"}) are kept, bound to their provider endpoints.
          </p>
          <label class="aia-check" style={{ "margin-top": "8px", display: "inline-flex", "align-items": "center", gap: "6px" }}>
            <Check checked={resetKeys()} onChange={(checked) => setResetKeys(checked)} aria-label="Also delete API keys entered in the console" />
            <span>Also delete API keys entered in the console</span>
          </label>
          <p class="confirm-warn">This takes effect immediately (does not wait for Save).</p>
        </>
      );
    }
    if (a.kind === "key") {
      return (
        <p>
          Delete the shared key of <b>{a.id}</b>? Questions to this provider stop working for people without their own key, until a key is set again.
        </p>
      );
    }
    const id = st.form().providers[a.p]?.id.trim() ?? "";
    const n = v()?.userKeys[id] ?? 0;
    return (
      <>
        <p>
          Delete provider <b>{id || "(new)"}</b>? Saving deletes its shared key and <b>every personal key</b> people stored for it
          {n > 0 ? ` (${n} ${n === 1 ? "person has" : "people have"} one)` : ""}. This cannot be undone.
        </p>
        <p class="acct-hint">The provider is removed from the form now and is deleted for good when you save.</p>
      </>
    );
  };

  const keyOf = (id: string) => v()?.keys[id.trim()];

  return (
    <>
      <Show when={ownSettings}>
        <PendingBanner store={sst} />
      </Show>
      <Frame title={{ name: "AI", count: nChanges() > 0 ? `${nChanges()} edited` : undefined }} class="aia-frame">
        <Show when={st.loadError()}>
          <Banner level="err">{st.loadError()}</Banner>
        </Show>
        <Show when={!v() && !st.loadError()}>
          <Banner level="info">Loading the AI settings…</Banner>
        </Show>
        <Show when={v() && status()}>
          <div
            id="aiadmin-list"
            ref={(el) => {
              list = el;
              // The list is made when the settings arrive from the server, which may be long after the section
              // opened: it takes the focus only if nobody else has it (not the sidebar the admin is stepping
              // through, not a dialog, not another control that the admin has gone to).
              queueMicrotask(() => {
                const a = document.activeElement;
                if (document.querySelector("[data-modal]") || (a && a !== document.body && !a.closest(".admin-main"))) return;
                el.focus({ preventScroll: true });
              });
            }}
            class="aia set-list"
            classList={{ "aia-ro": ro() }}
            tabindex="0"
            role="group"
            aria-label="AI settings"
            aria-activedescendant={current()?.id}
            on:keydown={onFieldKey}
            // A click on a button must not take the focus: the keys of the section keep working.
            on:mousedown={(e) => {
              if ((e.target as HTMLElement).closest("button")) e.preventDefault();
            }}
          >
            <section class="set-group aia-switch-sec" aria-label="AI assistant">
              <h3 class="set-group-title">AI assistant</h3>
              <div
                id="aia-row-enabled"
                data-setting="feature-ai"
                class="set-row"
                classList={{ "set-sel": isSel("aia-row-enabled"), "set-dirty": switchDirty() }}
                onClick={() => moveTo("aia-row-enabled")}
              >
                <span class="set-mark" aria-hidden="true">
                  {isSel("aia-row-enabled") ? "▶" : ""}
                </span>
                <div class="set-id">
                  <div class="set-head">
                    <span class="set-key">AI assistant</span>
                    <InfoTip
                      id="aia-help-enabled"
                      for="aia-in-enabled"
                      label="Info for AI assistant"
                      text={
                        switchVal()
                          ? "Send cluster data the user can read to configured model providers, access groups, guardrails, and limits."
                          : "AI assistant is off. Turn on to configure providers, API keys, models, access groups, guardrails, and limits."
                      }
                      data={{ "data-ai-summary": "" }}
                    />
                    <SourceBadge
                      state={switchBadge().state}
                      inCluster={inCluster()}
                      localKind={switchBadge().localKind}
                      helmKey="ai.enabled"
                      secretName={inCluster() ? "k9w-settings" : undefined}
                      baselineValue={featureSetting()?.source === "web" ? (defaultEnabled() ? "on" : "off") : undefined}
                      tip={settingsManaged() ? switchReadOnlyReason() : undefined}
                      data={{ "data-switch-source": "" }}
                    />
                    <Show when={switchDirty()}>
                      <span class="set-edited">● edited</span>
                    </Show>
                  </div>
                  <div class="set-sub">
                    <span class="set-meta" data-switch-meta>
                      <Show
                        when={canEditSwitch()}
                        fallback={<span>{switchReadOnlyReason()}</span>}
                      >
                        <>
                          {inCluster() ? "Helm" : "default"} {defaultEnabled() ? "on" : "off"}
                          <Show when={switchReset()}>
                            <span class="set-was">
                              {inCluster() ? " · will revert to Helm on Save" : " · falls back to the flag, environment or default"}
                            </span>
                          </Show>
                          <Show when={switchDirty() && !switchReset()}>
                            <span class="set-was"> · was {savedEnabled() ? "on" : "off"}</span>
                          </Show>
                        </>
                      </Show>
                    </span>
                  </div>
                </div>
                <span class="set-edit">
                  <Show
                    when={canEditSwitch()}
                    fallback={
                      <span class={`set-value ${switchVal() ? "set-val-on" : "set-val-off"}`} data-switch-readonly>
                        {switchVal() ? "on" : "off"}
                      </span>
                    }
                  >
                    <button
                      id="aia-in-enabled"
                      type="button"
                      role="checkbox"
                      aria-checked={switchVal()}
                      aria-label="AI assistant enabled"
                      aria-describedby="aia-help-enabled"
                      class={`set-bool ${switchVal() ? "set-bool-on" : "set-bool-off"}`}
                      tabindex="-1"
                      disabled={switchHelmSet()}
                      title={switchHelmSet() ? switchHelmHint() : undefined}
                      onMouseDown={(e) => e.preventDefault()}
                      onClick={() => {
                        moveTo("aia-row-enabled");
                        toggleSwitch();
                        focusList();
                      }}
                    >
                      {switchVal() ? "[x] on" : "[ ] off"}
                    </button>
                  </Show>
                </span>
                <Show when={canEditSwitch()}>
                  <span class="set-act">
                    <Show
                      when={inCluster()}
                      fallback={
                        <>
                          <button
                            type="button"
                            class="tool set-ico"
                            tabindex="-1"
                            disabled={!canResetSwitchToDefault() || switchHelmSet()}
                            title={`Reset to default (${defaultEnabled() ? "on" : "off"})`}
                            aria-label="Reset AI assistant switch to default"
                            onMouseDown={(e) => e.preventDefault()}
                            onClick={() => {
                              moveTo("aia-row-enabled");
                              resetSwitchToDefault();
                            }}
                          >
                            ↺
                          </button>
                          <button
                            type="button"
                            class="tool set-ico"
                            tabindex="-1"
                            disabled={!switchDirty()}
                            title="Undo AI assistant switch change"
                            aria-label="Undo AI assistant switch change"
                            onMouseDown={(e) => e.preventDefault()}
                            onClick={() => {
                              moveTo("aia-row-enabled");
                              undoSwitch();
                            }}
                          >
                            ↶
                          </button>
                          <button
                            type="button"
                            class="tool set-ico"
                            tabindex="-1"
                            disabled={!canRemoveWebSwitch()}
                            title="Remove the web value: back to the flag, environment or default"
                            aria-label="Remove the web value of feature-ai"
                            onMouseDown={(e) => e.preventDefault()}
                            onClick={() => {
                              moveTo("aia-row-enabled");
                              removeWebSwitch();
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
                        disabled={!canRemoveWebSwitch()}
                        title={`Revert to Helm (${defaultEnabled() ? "on" : "off"}) — removes console override`}
                        aria-label="Revert feature-ai to Helm"
                        onMouseDown={(e) => e.preventDefault()}
                        onClick={() => {
                          moveTo("aia-row-enabled");
                          removeWebSwitch();
                        }}
                      >
                        ↺
                      </button>
                      <button
                        type="button"
                        class="tool set-ico"
                        tabindex="-1"
                        disabled={!switchDirty()}
                        title="Undo AI assistant switch change"
                        aria-label="Undo AI assistant switch change"
                        onMouseDown={(e) => e.preventDefault()}
                        onClick={() => {
                          moveTo("aia-row-enabled");
                          undoSwitch();
                        }}
                      >
                        ↶
                      </button>
                    </Show>
                  </span>
                </Show>
              </div>
            </section>

            <Show when={switchVal() && v() && !v()!.enabled}>
              <div class="cl-hint" role="status" data-ai-save-to-enable="">
                Save this change (s) to enable the assistant and edit providers below.
              </div>
            </Show>

            <Show when={switchVal() && v()!.enabled}>
              <section class="set-group aia-status" aria-label="Status">
            <h3 class="set-group-title">Status</h3>
            <div class="aia-line">
              <b class="aia-enabled" classList={{ "ai-on": status()!.enabled, "ai-off": !status()!.enabled }}>
                {status()!.enabled ? "on" : "off"}
              </b>{" "}
              <span class="aia-status-text">{status()!.text}</span>
            </div>
            <div class="aia-line">
              Configuration source:{" "}
              <SourceBadge
                state={v()!.source === "web" ? (v()!.file ? "override" : "console") : v()!.source === "file" ? "helm" : "default"}
                inCluster={inCluster()}
                localKind="file"
                helmKey="ai.config"
                secretName={inCluster() ? "k9w-ai" : undefined}
                tip={
                  v()!.source === "file"
                    ? `From ${inCluster() ? "Helm (ai.config)" : "the config file"}: the fields it sets are disabled here; the others can be changed here and are stored on their own${inCluster() ? " in Secret k9w-ai" : ""}.`
                    : undefined
                }
              />{" "}
              <span class="aia-source-text">{status()!.sourceText}.</span>
            </div>
            <Show when={(v()!.fileFields?.length ?? 0) > 0}>
              <p class="aia-dim aia-note" data-ai-file-fields>
                {inCluster() ? "Set by ai.config in Helm values" : "Set by the config file"} and disabled here: {v()!.fileFields!.join(", ")}. The other fields edit here.
              </p>
            </Show>
            <Show when={v()!.configWarning}>
              <div class="cl-warn" role="alert" data-ai-config-warning>
                Stored AI configuration failed validation and assistant access is disabled until fixed or reset: {v()!.configWarning}
              </div>
            </Show>
            <Show when={(v()!.staleGroups?.length ?? 0) > 0}>
              <div class="cl-warn" role="note" data-ai-stale-groups>
                Stored AI configuration references groups no longer in auth.groups (ignored): {v()!.staleGroups!.join(", ")}.
              </div>
            </Show>
            <Show when={v()!.source === "web"}>
              <div class="cl-warn" role="note" data-ai-overrides>
                <Show
                  when={v()!.file}
                  fallback={
                    <>
                      AI configuration is stored in the console{inCluster() ? " (Secret k9w-ai)" : ""}.{" "}
                      <button type="button" class="btn aia-to-helm" disabled={ro() || !status()!.canReset} title="Clear console AI configuration (r)" onClick={() => (setResetKeys(false), setAsk({ kind: "reset" }))}>
                        &lt;Clear console config&gt;
                      </button>
                    </>
                  }
                >
                  {(v()!.overriddenFields?.length ?? 0) > 0
                    ? `Console overrides active over ${inCluster() ? "ai.config in Helm values" : "the config file"} (${v()!.overriddenFields!.join(", ")}); unchanged fields still follow ${inCluster() ? "helm upgrade" : "the file"}.`
                    : `Console overrides active over ${inCluster() ? "ai.config in Helm values" : "the config file"}.`}{" "}
                  <button
                    type="button"
                    class="btn aia-to-helm"
                    disabled={ro() || !status()!.canReset}
                    title={inCluster() ? "Reset to Helm values (r)" : "Reset to file config (r)"}
                    onClick={() => (setResetKeys(false), setAsk({ kind: "reset" }))}
                  >
                    {inCluster() ? "<Reset to Helm>" : "<Reset to file>"}
                  </button>
                </Show>
              </div>
            </Show>
          </section>

          <section class="set-group aia-section" aria-label="Providers">
            <div class="set-group-head">
              <h3 class="set-group-title">Providers</h3>
              <FileBadge field="providers" />
            </div>
            <Show when={st.form().providers.length === 0}>
              <p class="aia-empty">No provider yet. Press a to add one: its type, the models people may pick, and a shared API key.</p>
            </Show>
            <Index each={st.form().providers}>
              {(p, i) => {
                const rid = `aia-row-p${i}`;
                const savedProvObj = () => (v()?.config.providers ?? []).find((x) => x.id === p().id.trim());
                const savedProv = () => !!savedProvObj();
                const hasConfiguredKey = () => savedProv() && (keyOf(p().id) === "web" || keyOf(p().id) === "file") && !endpointChanged(p(), savedProvObj());
                const nUser = () => v()?.userKeys[p().id.trim()] ?? 0;
                // The model list of this provider: asked for when the base URL and the key are there.
                const keyEl = () => document.getElementById(`aia-key-p${i}`) as HTMLInputElement | null;
                const [typed, setTyped] = createSignal(false);
                const [tick, setTick] = createSignal(0);
                const [editingKey, setEditingKey] = createSignal(false);
                const [keyTest, setKeyTest] = createSignal<KeyTestState | null>(null);
                let keyTestSeq = 0;
                const keyEndpointSig = createMemo(() => JSON.stringify([p().id, p().type, p().baseURL, p().allowInsecure]));
                createEffect(
                  on(
                    keyEndpointSig,
                    () => {
                      keyTestSeq++;
                      setKeyTest(null);
                    },
                    { defer: true },
                  ),
                );
                const plan = createMemo(() =>
                  planList(p(), {
                    typedKey: !hasConfiguredKey() && typed(),
                    tick: hasConfiguredKey() ? 0 : tick(),
                    saved: savedProvObj(),
                    keyState: keyOf(p().id),
                  }),
                );
                const list = createModelList({ plan, run: (req) => st.listModels(req, keyEl()) });
                const listed = () => loadedModels(list.state());
                // After a key is sent its field is empty again.
                createEffect(on(st.keyBusy, () => setTyped((keyEl()?.value.trim() ?? "") !== ""), { defer: true }));
                function startEditKey() {
                  if (!editable()) return;
                  keyTestSeq++;
                  setKeyTest(null);
                  setTyped(false);
                  setEditingKey(true);
                  queueMicrotask(() => suppressFocusTip(() => keyEl()?.focus()));
                }
                function cancelEditKey(refocus = true) {
                  keyTestSeq++;
                  const el = keyEl();
                  if (el) el.value = "";
                  setTyped(false);
                  setProviderTyped(i, false);
                  setKeyTest(null);
                  setEditingKey(false);
                  if (refocus) focusList();
                }
                async function testKey(fieldOverride?: KeyField): Promise<boolean> {
                  if (!editable() || keyTest()?.state === "running") return false;
                  const el = fieldOverride ?? keyEl();
                  if (!el) return false;
                  const taken = takeKey(el);
                  if ("problem" in taken) {
                    setKeyTest({ state: "err", error: taken.problem });
                    return false;
                  }
                  const kp = keyTestPlan(p());
                  if (!kp.req) {
                    setKeyTest({ state: "err", error: kp.problem });
                    return false;
                  }
                  const seq = ++keyTestSeq;
                  setKeyTest({ state: "running" });
                  try {
                    const m = p().models.find((x) => x.id.trim() !== "");
                    if (m) {
                      const r = await st.checkDraft({
                        req: kp.req,
                        model: { id: m.id, effort: (EFFORTS as readonly string[]).includes(m.effort) ? m.effort : "", maxTokens: "" },
                        field: el,
                      });
                      if (seq !== keyTestSeq) return false;
                      setKeyTest(r.ok ? { state: "ok", text: `ok, ${r.latencyMs} ms` } : { state: "err", error: r.error });
                      return r.ok;
                    } else {
                      const ms = await st.listModels(kp.req, el);
                      if (seq !== keyTestSeq) return false;
                      setKeyTest({ state: "ok", text: ms.length > 0 ? `ok, ${ms.length} ${ms.length === 1 ? "model" : "models"}` : "ok" });
                      return true;
                    }
                  } catch (e) {
                    if (seq !== keyTestSeq) return false;
                    setKeyTest({ state: "err", error: aiErrorText(e) });
                    return false;
                  }
                }
                async function saveKey() {
                  if (!editable()) return;
                  if (hasConfiguredKey() && keyTest()?.state !== "ok") {
                    env.flash("test the new key before saving it", "warn");
                    return;
                  }
                  const el = keyEl();
                  if (!el) return;
                  const ok = await submitKey(i, el);
                  keyTestSeq++;
                  setKeyTest(null);
                  setTyped(false);
                  setProviderTyped(i, false);
                  if (ok) {
                    setEditingKey(false);
                    focusList();
                  }
                }
                keyControls.set(i, {
                  open: () => (hasConfiguredKey() && !editingKey() ? startEditKey() : keyEl()?.focus()),
                  cancel: () => cancelEditKey(false),
                  onEnter: () => (hasConfiguredKey() ? (keyTest()?.state === "ok" ? void saveKey() : void testKey()) : void saveKey()),
                  tested: () => keyTest()?.state === "ok",
                  testWith: (key: string) => testKey({ value: key }),
                  afterSave: () => {
                    keyTestSeq++;
                    setKeyTest(null);
                    setTyped(false);
                    setProviderTyped(i, false);
                    setEditingKey(false);
                  },
                });
                onCleanup(() => {
                  keyControls.delete(i);
                  setProviderTyped(i, false);
                });

                // The add row: collapsed when models already exist, opened on demand or automatically when empty.
                const [addingModelOpen, setAddingModelOpen] = createSignal(false);
                const showAddModel = () => p().models.length === 0 || addingModelOpen();
                const [draft, setDraft] = createSignal<FModel>(emptyModel());
                const [adding, setAdding] = createSignal(false);
                const [addErr, setAddErr] = createSignal("");
                function openAddModel() {
                  if (!fieldEditable("providers")) return;
                  setAddingModelOpen(true);
                  queueMicrotask(() => {
                    const el = document.getElementById(`aia-add-id-p${i}`) as HTMLInputElement | null;
                    if (!el) return;
                    el.scrollIntoView({ block: "nearest" });
                    el.focus();
                    el.select();
                  });
                }
                function closeAddModel() {
                  setDraft(emptyModel());
                  setAddErr("");
                  setAddingModelOpen(false);
                  focusList();
                }
                function addAll() {
                  if (!fieldEditable("providers")) return;
                  const r = addListedModels(st.form(), i, listed());
                  if (r.added === 0) return env.flash(listed().length === 0 ? "no model is listed yet: press L to load them" : "every listed model is in the list already (or the 32-model limit is reached)", "warn");
                  st.edit(() => r.form);
                  if (!adding()) setAddingModelOpen(false);
                  env.flash(`${r.added} ${r.added === 1 ? "model" : "models"} added`);
                }
                lists.set(i, { list, addAll });
                onCleanup(() => lists.delete(i));

                const editDraft = (patch: Partial<FModel>) => {
                  setAddErr("");
                  setDraft((d) => ({ ...d, ...patch }));
                };
                async function submitAdd() {
                  if (adding() || !fieldEditable("providers")) return;
                  const d = draft();
                  const why = addModelProblem(st.form(), i, d);
                  if (why) return setAddErr(why);
                  const savedProv = (v()?.config.providers ?? []).find((x) => x.id === p().id.trim());
                  const cp = checkPlan(p(), { typedKey: (keyEl()?.value.trim() ?? "") !== "", saved: savedProv, keyState: keyOf(p().id) });
                  if (!cp.req) return setAddErr(cp.problem);
                  setAdding(true);
                  setAddErr("");
                  try {
                    const r = await st.checkDraft({ req: cp.req, model: d, field: keyEl() });
                    if (!r.ok) return setAddErr(`check failed: ${r.error}`);
                    const again = addModelProblem(st.form(), i, d);
                    if (again) return setAddErr(again);
                    st.edit((f) => appendModel(f, i, d));
                    setDraft(emptyModel());
                    setAddingModelOpen(false);
                    env.flash(`${d.id.trim()} checked (${r.latencyMs} ms) and added`, "ok");
                    focusList();
                  } catch (e) {
                    setAddErr(aiErrorText(e));
                  } finally {
                    setAdding(false);
                  }
                }
                adders.set(i, { submit: () => void submitAdd(), open: openAddModel });
                onCleanup(() => adders.delete(i));
                return (
                  <div class="aia-prov" classList={{ "aia-prov-bad": hasProblemUnder(probs(), `providers.${i}`) }} data-provider={p().id}>
                    <div id={rid} class="aia-row aia-prow" classList={{ "aia-sel": isSel(rid) }} onClick={() => moveTo(rid)}>
                      <span class="aia-mark" aria-hidden="true">
                        {isSel(rid) ? "▶" : ""}
                      </span>
                      <Fld label="id" cls="aia-f-id" path={`providers.${i}.id`}>
                        <input
                          class="set-input aia-id aia-first"
                          aria-label="Provider id"
                          placeholder="claude"
                          maxlength="32"
                          autocomplete="off"
                          autocapitalize="off"
                          spellcheck={false}
                          disabled={fro("providers")}
                          value={p().id}
                          aria-invalid={bad(`providers.${i}.id`) !== ""}
                          onInput={(e) => st.edit((f) => editProvider(f, i, { id: e.currentTarget.value }))}
                        />
                      </Fld>
                      <Fld label="label" cls="aia-f-label">
                        <input
                          class="set-input aia-label"
                          aria-label="Provider label"
                          placeholder="shown to people"
                          autocomplete="off"
                          spellcheck={false}
                          disabled={fro("providers")}
                          value={p().label}
                          onInput={(e) => st.edit((f) => editProvider(f, i, { label: e.currentTarget.value }))}
                        />
                      </Fld>
                      <Fld label="type" cls="aia-f-type" path={`providers.${i}.type`}>
                        <Select
                          class="set-input aia-type"
                          aria-label="Provider type"
                          disabled={fro("providers")}
                          value={p().type}
                          options={TYPES.map((t) => ({ value: t, label: typeLabel(t) }))}
                          onChange={(v) => st.edit((f) => editProvider(f, i, { type: v }))}
                        />
                      </Fld>
                      <div class="aia-end">
                        <span class={`aia-keystate aia-keystate-${keyOf(p().id) ?? "none"}`} title="Where the shared key comes from">
                          key: {savedProv() ? keyStateText(keyOf(p().id)) : "not saved"}
                        </span>
                        <button
                          type="button"
                          class="tool set-ico set-ico-danger aia-del"
                          tabindex="-1"
                          disabled={fro("providers")}
                          aria-label="Delete provider"
                          title="Delete the provider (ctrl-d)"
                          onClick={() => (moveTo(rid), setAsk({ kind: "provider", p: i }))}
                        >
                          ×
                        </button>
                      </div>
                    </div>
                    <div class="aia-detail">
                      <Fld label={p().type === COMPAT ? "base URL (required)" : "base URL"} cls="aia-f-url" path={`providers.${i}.baseURL`}>
                        <input
                          class="set-input aia-url"
                          placeholder={p().type === COMPAT ? "http://localhost:11434/v1" : p().type === "openai" ? "https://api.openai.com/v1 (default)" : p().type === "anthropic" ? "https://api.anthropic.com (default)" : "default"}
                          autocomplete="off"
                          autocapitalize="off"
                          spellcheck={false}
                          disabled={fro("providers")}
                          value={p().baseURL}
                          aria-invalid={bad(`providers.${i}.baseURL`) !== ""}
                          onInput={(e) => st.edit((f) => editProvider(f, i, { baseURL: e.currentTarget.value }))}
                        />
                      </Fld>
                      <div class="aia-flags">
                        <span class="info-tip-check">
                          <Check
                            id={`aia-http-p${i}`}
                            class="aia-flag"
                            enterToggles
                            aria-describedby={`aia-http-tip-p${i}`}
                            disabled={fro("providers")}
                            checked={p().allowInsecure}
                            onChange={(v) => st.edit((f) => editProvider(f, i, { allowInsecure: v }))}
                          >
                            allow http
                          </Check>
                          <InfoTip
                            id={`aia-http-tip-p${i}`}
                            for={`aia-http-p${i}`}
                            label="Info for allow http"
                            text="Allow an http:// base URL (a local model server)"
                          />
                        </span>
                        <span class="info-tip-check">
                          <Check
                            id={`aia-redact-p${i}`}
                            class="aia-flag"
                            enterToggles
                            aria-describedby={`aia-redact-tip-p${i}`}
                            disabled={fro("providers")}
                            checked={p().redact}
                            onChange={(v) => st.edit((f) => editProvider(f, i, { redact: v }))}
                          >
                            secret filter
                          </Check>
                          <InfoTip
                            id={`aia-redact-tip-p${i}`}
                            for={`aia-redact-p${i}`}
                            label="Info for secret filter"
                            text="Mask common secret patterns before cluster data is sent to this provider"
                          />
                        </span>
                        <span class="info-tip-check">
                          <Check
                            id={`aia-ukeys-p${i}`}
                            class="aia-flag"
                            enterToggles
                            aria-describedby={`aia-ukeys-tip-p${i}`}
                            disabled={fro("providers")}
                            checked={p().allowUserKeys}
                            onChange={(v) => st.edit((f) => editProvider(f, i, { allowUserKeys: v }))}
                          >
                            personal keys
                          </Check>
                          <InfoTip
                            id={`aia-ukeys-tip-p${i}`}
                            for={`aia-ukeys-p${i}`}
                            label="Info for personal keys"
                            text="People may add their own API key for this provider (:aikeys)"
                          />
                        </span>
                      </div>
                    </div>
                    <Show when={endpointChanged(p(), (v()?.config.providers ?? []).find((x) => x.id === p().id.trim()))}>
                      <p class="aia-dim aia-note aia-rebind" role="note">
                        Changing the type, base URL or allow http moves this provider to another server. Saving deletes its stored shared key and everyone&apos;s personal keys, and a key from the config file stops applying; enter the key again afterwards.
                      </p>
                    </Show>
                    <div class="aia-keyline">
                      <span class="aia-lim-name">shared key</span>
                      <Show
                        when={hasConfiguredKey() && !editingKey()}
                        fallback={
                          <>
                            <input
                              id={`aia-key-p${i}`}
                              class="set-input aia-key-input"
                              data-p={i}
                              type="password"
                              autocomplete="off"
                              autocapitalize="off"
                              spellcheck={false}
                              maxlength="600"
                              aria-label={`Shared API key of ${p().id || "the provider"}`}
                              placeholder={
                                hasConfiguredKey()
                                  ? "paste new key, then test before saving"
                                  : p().type === COMPAT
                                    ? "optional: paste the key if the server needs one"
                                    : "paste the key (never shown again)"
                              }
                              disabled={ro() || st.keyBusy() !== null || keyTest()?.state === "running"}
                              onInput={(e) => {
                                keyTestSeq++;
                                setKeyTest(null);
                                const hasVal = e.currentTarget.value.trim() !== "";
                                setTyped(hasVal);
                                setProviderTyped(i, hasVal);
                                if (!hasConfiguredKey()) setTick((n) => n + 1);
                              }}
                            />
                            <button
                              type="button"
                              class="btn aia-key-test"
                              disabled={ro() || st.keyBusy() !== null || keyTest()?.state === "running" || !typed()}
                              title={hasConfiguredKey() ? "Test the new key against this provider before saving" : "Test the typed key against this provider"}
                              onClick={() => void testKey()}
                            >
                              {keyTest()?.state === "running" ? "<Testing…>" : "<Test>"}
                            </button>
                            <button
                              type="button"
                              class="btn aia-key-set"
                              disabled={ro() || st.keyBusy() !== null || (hasConfiguredKey() && keyTest()?.state !== "ok")}
                              title={hasConfiguredKey() && keyTest()?.state !== "ok" ? "Test the new key first" : undefined}
                              onClick={() => void saveKey()}
                            >
                              {hasConfiguredKey() ? "<Save key>" : "<Set>"}
                            </button>
                            <Show when={hasConfiguredKey()}>
                              <button type="button" class="btn aia-key-cancel" disabled={st.keyBusy() !== null} title="Keep the current key" onClick={() => cancelEditKey(true)}>
                                &lt;Cancel&gt;
                              </button>
                            </Show>
                            <Show when={keyTest()}>
                              {(kt) => (
                                <span class="aia-key-test-state" classList={{ "aia-check-ok": kt().state === "ok", "aia-check-err": kt().state === "err" }} role="status" data-state={kt().state}>
                                  {keyTestText(kt(), hasConfiguredKey())}
                                </span>
                              )}
                            </Show>
                          </>
                        }
                      >
                        <span class="aia-key-masked" aria-label={`Shared API key of ${p().id || "the provider"} is configured`} title="Shared key is configured (never shown)">
                          ••••••••••••
                        </span>
                        <SourceBadge
                          state={keyOf(p().id) === "file" ? "helm" : "override"}
                          inCluster={inCluster()}
                          localKind="file"
                          helmKey="ai.existingSecret"
                          secretName={inCluster() ? "k9w-ai" : undefined}
                          class={`aia-key-status aia-keystate-${keyOf(p().id)}`}
                        />
                        <button type="button" class="btn aia-key-edit" disabled={ro() || st.keyBusy() !== null} title="Edit the shared key (w)" onClick={startEditKey}>
                          &lt;Edit&gt;
                        </button>
                        <Show when={keyOf(p().id) === "web"}>
                          <button type="button" class="btn btn-danger aia-key-del" disabled={ro() || st.keyBusy() !== null} onClick={() => setAsk({ kind: "key", id: p().id.trim() })}>
                            &lt;Delete key&gt;
                          </button>
                        </Show>
                      </Show>
                      <Show when={nUser() > 0}>
                        <span class="aia-dim">
                          {" "}
                          · {nUser()} personal {nUser() === 1 ? "key" : "keys"}
                        </span>
                      </Show>
                    </div>
                    <div class="aia-modelbar">
                      <span class="aia-lim-name">models</span>
                      <button
                        type="button"
                        class="btn aia-load-models"
                        tabindex="-1"
                        disabled={ro() || !plan().req || list.state().kind === "loading"}
                        title={plan().req ? "Ask the provider for its model list (L)" : plan().hint || "Enter the base URL first"}
                        onClick={() => list.refresh()}
                      >
                        &lt;Load models&gt;
                      </button>
                      <Show when={!showAddModel()}>
                        <button type="button" class="btn aia-show-add-model" tabindex="-1" disabled={fro("providers")} title="Add a model to this provider (m)" onClick={openAddModel}>
                          &lt;Add model&gt;
                        </button>
                      </Show>
                      <span class="aia-models-state" classList={{ "aia-models-err": list.state().kind === "err", "aia-models-ok": list.state().kind === "ok" }} role="status" data-state={list.state().kind}>
                        {modelsStatus(list.state())}
                      </span>
                      <Show when={listed().length > 0}>
                        <button type="button" class="btn aia-add-all" tabindex="-1" disabled={fro("providers")} title="Add every listed model that is not in the list yet (A)" onClick={addAll}>
                          &lt;Add all ({listed().length})&gt;
                        </button>
                      </Show>
                    </div>
                    <Prob path={`providers.${i}.models`} />
                    <Index each={p().models}>
                      {(m, j) => {
                        const mid = `aia-row-p${i}m${j}`;
                        const res = () => st.checks()[`${p().id.trim()}/${m().id.trim()}`];
                        const resText = () => {
                          const r = res();
                          return r?.state === "running" ? "checking…" : r?.state === "ok" ? `ok, ${r.ms} ms` : r?.state === "err" ? `failed: ${r.error}` : "";
                        };
                        return (
                          <div id={mid} class="aia-row aia-mrow" classList={{ "aia-sel": isSel(mid) }} data-model={m().id} onClick={() => moveTo(mid)}>
                            <span class="aia-mark" aria-hidden="true">
                              {isSel(mid) ? "▶" : ""}
                            </span>
                            <Fld label="model id" cls="aia-f-mid" path={`providers.${i}.models.${j}.id`}>
                              <ModelCombo
                                value={m().id}
                                models={listed}
                                disabled={fro("providers")}
                                invalid={bad(`providers.${i}.models.${j}.id`) !== ""}
                                onOpen={() => list.ensure()}
                                onInput={(id) => st.edit((f) => editModel(f, i, j, { id }))}
                                onPick={(lm) =>
                                  st.edit((f) => editModel(f, i, j, { id: lm.id, ...(lm.label && f.providers[i]?.models[j]?.label.trim() === "" ? { label: lm.label } : {}) }))
                                }
                              />
                            </Fld>
                            <Fld label="label" cls="aia-f-mlabel">
                              <input
                                class="set-input aia-mlabel"
                                aria-label="Model label"
                                placeholder="label"
                                autocomplete="off"
                                spellcheck={false}
                                disabled={fro("providers")}
                                value={m().label}
                                onInput={(e) => st.edit((f) => editModel(f, i, j, { label: e.currentTarget.value }))}
                              />
                            </Fld>
                            <Fld label="effort" path={`providers.${i}.models.${j}.effort`}>
                              <Select class="set-input aia-effort" aria-label="Effort" disabled={fro("providers")} value={m().effort} options={EFFORT_OPTS} onChange={(v) => st.edit((f) => editModel(f, i, j, { effort: v }))} />
                            </Fld>
                            <Fld label="max tokens" path={`providers.${i}.models.${j}.maxTokens`}>
                              <input
                                class="set-input aia-num aia-maxtokens"
                                aria-label="Max tokens"
                                inputmode="numeric"
                                placeholder="default"
                                autocomplete="off"
                                spellcheck={false}
                                disabled={fro("providers")}
                                value={m().maxTokens}
                                aria-invalid={bad(`providers.${i}.models.${j}.maxTokens`) !== ""}
                                onInput={(e) => st.edit((f) => editModel(f, i, j, { maxTokens: e.currentTarget.value }))}
                              />
                            </Fld>
                            <Fld
                              label="context tokens"
                              path={`providers.${i}.models.${j}.contextTokens`}
                              forId={`aia-ctx-p${i}m${j}`}
                              tipId={`aia-ctx-tip-p${i}m${j}`}
                              tip="The model's context window: the conversation is compacted before it fills it"
                            >
                              <input
                                id={`aia-ctx-p${i}m${j}`}
                                class="set-input aia-num aia-maxtokens"
                                aria-label="Context tokens"
                                aria-describedby={`aia-ctx-tip-p${i}m${j}`}
                                inputmode="numeric"
                                placeholder={`default ${DEFAULT_CONTEXT_TOKENS}`}
                                autocomplete="off"
                                spellcheck={false}
                                disabled={fro("providers")}
                                value={m().contextTokens ?? ""}
                                aria-invalid={bad(`providers.${i}.models.${j}.contextTokens`) !== ""}
                                onInput={(e) => st.edit((f) => editModel(f, i, j, { contextTokens: e.currentTarget.value }))}
                              />
                            </Fld>
                            <Fld label="price in $/1M" path={`providers.${i}.models.${j}.priceIn`}>
                              <input
                                class="set-input aia-num aia-price"
                                aria-label="Price per million input tokens (USD)"
                                inputmode="decimal"
                                placeholder="none"
                                autocomplete="off"
                                spellcheck={false}
                                disabled={fro("providers")}
                                value={m().priceIn ?? ""}
                                aria-invalid={bad(`providers.${i}.models.${j}.priceIn`) !== ""}
                                onInput={(e) => st.edit((f) => editModel(f, i, j, { priceIn: e.currentTarget.value }))}
                              />
                            </Fld>
                            <Fld label="price out $/1M" path={`providers.${i}.models.${j}.priceOut`}>
                              <input
                                class="set-input aia-num aia-price"
                                aria-label="Price per million output tokens (USD)"
                                inputmode="decimal"
                                placeholder="none"
                                autocomplete="off"
                                spellcheck={false}
                                disabled={fro("providers")}
                                value={m().priceOut ?? ""}
                                aria-invalid={bad(`providers.${i}.models.${j}.priceOut`) !== ""}
                                onInput={(e) => st.edit((f) => editModel(f, i, j, { priceOut: e.currentTarget.value }))}
                              />
                            </Fld>
                            <div class="aia-end">
                              <button
                                type="button"
                                class="tool set-ico aia-check-btn"
                                tabindex="-1"
                                disabled={ro() || res()?.state === "running"}
                                aria-label="Check model"
                                title="Ask the provider with a tiny request (c)"
                                onClick={() => runCheck(i, j)}
                              >
                                ✓
                              </button>
                              <button
                                type="button"
                                class="tool set-ico set-ico-danger aia-mdel"
                                tabindex="-1"
                                disabled={fro("providers")}
                                aria-label="Remove model"
                                title="Remove the model (ctrl-d)"
                                onClick={() => st.edit((f) => removeModel(f, i, j))}
                              >
                                ×
                              </button>
                            </div>
                            <span class="aia-check" classList={{ "aia-check-ok": res()?.state === "ok", "aia-check-err": res()?.state === "err" }} role="status">
                              {resText()}
                            </span>
                          </div>
                        );
                      }}
                    </Index>
                    <Show when={showAddModel()}>
                      <div class="aia-addmrow" id={`aia-addrow-p${i}`} data-p={i} role="group" aria-label={`Add a model to ${p().id || "the provider"}`}>
                        <Fld label="add a model" cls="aia-f-mid">
                          <ModelCombo
                            inputId={`aia-add-id-p${i}`}
                            value={draft().id}
                            models={listed}
                            disabled={fro("providers") || adding()}
                            invalid={addErr() !== ""}
                            onOpen={() => list.ensure()}
                            onInput={(id) => editDraft({ id })}
                            onPick={(lm) => editDraft({ id: lm.id, ...(lm.label && draft().label.trim() === "" ? { label: lm.label } : {}) })}
                          />
                        </Fld>
                        <Fld label="label" cls="aia-f-mlabel">
                          <input
                            class="set-input aia-mlabel"
                            aria-label="New model label"
                            placeholder="label"
                            autocomplete="off"
                            spellcheck={false}
                            disabled={fro("providers") || adding()}
                            value={draft().label}
                            onInput={(e) => editDraft({ label: e.currentTarget.value })}
                          />
                        </Fld>
                        <Fld label="effort">
                          <Select class="set-input aia-effort" aria-label="New model effort" disabled={fro("providers") || adding()} value={draft().effort} options={EFFORT_OPTS} onChange={(v) => editDraft({ effort: v })} />
                        </Fld>
                        <Fld label="max tokens">
                          <input
                            class="set-input aia-num aia-maxtokens"
                            aria-label="New model max tokens"
                            inputmode="numeric"
                            placeholder="default"
                            autocomplete="off"
                            spellcheck={false}
                            disabled={fro("providers") || adding()}
                            value={draft().maxTokens}
                            onInput={(e) => editDraft({ maxTokens: e.currentTarget.value })}
                          />
                        </Fld>
                        <Fld label="context tokens">
                          <input
                            class="set-input aia-num aia-maxtokens"
                            aria-label="New model context tokens"
                            inputmode="numeric"
                            placeholder={`default ${DEFAULT_CONTEXT_TOKENS}`}
                            autocomplete="off"
                            spellcheck={false}
                            disabled={fro("providers") || adding()}
                            value={draft().contextTokens ?? ""}
                            onInput={(e) => editDraft({ contextTokens: e.currentTarget.value })}
                          />
                        </Fld>
                        <div class="aia-end">
                          <button
                            type="button"
                            class="btn aia-add-model"
                            tabindex="-1"
                            disabled={fro("providers") || adding()}
                            title="Ask the provider with a tiny request; the model is added only when the answer is ok (Enter, or m to get here)"
                            onClick={() => void submitAdd()}
                          >
                            {adding() ? "<Checking…>" : "<Check & add>"}
                          </button>
                          <Show when={p().models.length > 0}>
                            <button type="button" class="btn aia-add-cancel" tabindex="-1" disabled={adding()} title="Cancel adding a model" onClick={closeAddModel}>
                              &lt;Cancel&gt;
                            </button>
                          </Show>
                        </div>
                        <Show when={addErr()}>
                          <span class="aia-addmsg aia-check-err" role="alert">
                            {addErr()}
                          </span>
                        </Show>
                      </div>
                    </Show>
                  </div>
                );
              }}
            </Index>
            <div class="aia-addprov">
              <button type="button" class="btn aia-add-provider" disabled={(ro() && !enablePending()) || fset("providers")} title={enablePending() ? "Save the AI assistant switch, then add a provider (a)" : "Add a provider (a)"} onClick={addProviderOrEnable}>
                &lt;Add provider&gt;
              </button>
            </div>
          </section>

          <section class="set-group aia-section aia-groups" aria-label="Who may use the assistant">
            <div class="set-group-head">
              <h3 class="set-group-title">Who may use it</h3>
              <InfoTip
                label="Info for Who may use it"
                text="With none ticked, members of k9w:editor and k9w:super-admin may use it."
              />
              <FileBadge field="allowedGroups" />
            </div>
            <div id="aia-row-groups" class="aia-row aia-grow" classList={{ "aia-sel": isSel("aia-row-groups") }} onClick={() => moveTo("aia-row-groups")}>
              <span class="aia-mark" aria-hidden="true">
                {isSel("aia-row-groups") ? "▶" : ""}
              </span>
              <For each={groups()}>
                {(g, k) => (
                  <Check
                    class="aia-flag"
                    inputClass={k() === 0 ? "aia-first" : undefined}
                    enterToggles
                    disabled={fro("allowedGroups")}
                    checked={st.form().allowedGroups.includes(g)}
                    onChange={(v) => st.edit((f) => toggleGroup(f, g, v))}
                  >
                    {g}
                  </Check>
                )}
              </For>
              <Prob path="allowedGroups" />
            </div>
          </section>

          <section class="set-group aia-section aia-guard" aria-label="Guardrails">
            <div class="set-group-head">
              <h3 class="set-group-title">Guardrails</h3>
              <InfoTip
                label="Info for Guardrails"
                text="What the assistant does with each message before it reaches the model. It applies at once when saved."
              />
              <FileBadge field="guard" />
            </div>
            <div
              id="aia-row-guard"
              class="aia-row aia-guardrow"
              classList={{ "aia-sel": isSel("aia-row-guard") }}
              role="radiogroup"
              aria-label="Guard mode"
              onClick={() => moveTo("aia-row-guard")}
            >
              <span class="aia-mark" aria-hidden="true">
                {isSel("aia-row-guard") ? "▶" : ""}
              </span>
              <For each={GUARDS}>
                {(g) => (
                  <label class="aia-guard-opt" classList={{ "aia-guard-on": st.form().guard === g, "aia-guard-off": g === "off" }}>
                    <input
                      type="radio"
                      name="aia-guard"
                      value={g}
                      class={st.form().guard === g ? "aia-first" : undefined}
                      disabled={fro("guard")}
                      checked={st.form().guard === g}
                      onChange={() => st.edit((f) => editGuard(f, guardOf(g)))}
                    />
                    <span class="aia-guard-name">{GUARD_TEXT[g].label}</span>
                    <span class="aia-guard-text">{GUARD_TEXT[g].text}</span>
                  </label>
                )}
              </For>
            </div>
            <Show when={st.form().guard === "off"}>
              <p class="aia-guard-warn" role="alert">
                Guardrails are off: nothing checks what people type before it reaches the model, so anyone who may use the assistant can try to make it ignore its instructions or help with harmful requests. Use this only on a closed, trusted install.
              </p>
            </Show>
            <div id="aia-row-qlog" class="aia-row aia-qlog" classList={{ "aia-sel": isSel("aia-row-qlog") }} onClick={() => moveTo("aia-row-qlog")}>
              <span class="aia-mark" aria-hidden="true">
                {isSel("aia-row-qlog") ? "▶" : ""}
              </span>
              <span class="aia-qlog-name">Question log</span>
              <InfoTip
                label="Info for Question log"
                text="Which questions super-admins can read in Statistics, for 30 days, with secrets masked. Refused only: what the guard, policy or the provider refused. All questions: every question. Off: no text is kept, only that something was refused. People see a notice in the assistant while it is on."
              />
              <Select
                class="set-input aia-first aia-qlog-select"
                aria-label="Question log"
                disabled={fro("questionLog")}
                value={st.form().questionLog}
                options={QUESTION_LOGS.map((q) => ({ value: q, label: QUESTION_LOG_LABEL[q] }))}
                onChange={(q) => st.edit((f) => editQuestionLog(f, questionLogOf(q)))}
              />
              <FileBadge field="questionLog" />
            </div>
          </section>

          <MetricsSection />

          <section class="set-group aia-section aia-limits" aria-label="Limits">
            <div class="set-group-head">
              <h3 class="set-group-title">Limits</h3>
              <InfoTip
                label="Info for Limits"
                text="0 or empty means unlimited. The most specific row wins: user, then group (the most permissive of the user's groups), then global."
              />
            </div>
            <div id="aia-row-lim-global" class="aia-row aia-lrow" classList={{ "aia-sel": isSel("aia-row-lim-global") }} onClick={() => moveTo("aia-row-lim-global")}>
              <span class="aia-mark" aria-hidden="true">
                {isSel("aia-row-lim-global") ? "▶" : ""}
              </span>
              <span class="aia-name">global</span>
              <LimitInputs
                l={st.form().limits}
                path="limits"
                edit={(patch) => st.edit((f) => editLimits(f, patch))}
                extra={
                  <>
                  <label class="aia-lim">
                    <span class="aia-lim-name">
                      tool calls/turn <FileBadge field="limits.toolCallsPerTurn" />
                    </span>
                    <input
                      class="set-input aia-num"
                      inputmode="numeric"
                      autocomplete="off"
                      spellcheck={false}
                      placeholder={`default ${DEFAULT_TOOL_CALLS}`}
                      disabled={fro("limits.toolCallsPerTurn")}
                      value={st.form().limits.toolCallsPerTurn}
                      aria-invalid={bad("limits.toolCallsPerTurn") !== ""}
                      onInput={(e) => st.edit((f) => editLimits(f, { toolCallsPerTurn: e.currentTarget.value }))}
                    />
                    <span class="aia-lim-text">{limitText(st.form().limits.toolCallsPerTurn, `default ${DEFAULT_TOOL_CALLS}`)}</span>
                    <Prob path="limits.toolCallsPerTurn" />
                  </label>
                  <div class="aia-lim">
                    <span class="info-tip-label">
                      <label class="aia-lim-name" for="aia-lim-compact">
                        compact at %
                      </label>
                      <InfoTip
                        id="aia-lim-compact-tip"
                        for="aia-lim-compact"
                        label="Info for compact at %"
                        text="Percent of the model's context window at which older turns are summarised"
                      />
                      <FileBadge field="limits.compactAt" />
                    </span>
                    <input
                      id="aia-lim-compact"
                      class="set-input aia-num"
                      aria-label="Compact at percent"
                      aria-describedby="aia-lim-compact-tip"
                      inputmode="numeric"
                      autocomplete="off"
                      spellcheck={false}
                      placeholder={`default ${DEFAULT_COMPACT_AT}`}
                      disabled={fro("limits.compactAt")}
                      value={st.form().limits.compactAt ?? ""}
                      aria-invalid={bad("limits.compactAt") !== ""}
                      onInput={(e) => st.edit((f) => editLimits(f, { compactAt: e.currentTarget.value }))}
                    />
                    <span class="aia-lim-text">{limitText(st.form().limits.compactAt ?? "", `default ${DEFAULT_COMPACT_AT}%`)}</span>
                    <Prob path="limits.compactAt" />
                  </div>
                  <div class="aia-lim">
                    <span class="info-tip-label">
                      <label class="aia-lim-name" for="aia-lim-keep">
                        keep results
                      </label>
                      <InfoTip
                        id="aia-lim-keep-tip"
                        for="aia-lim-keep"
                        label="Info for keep results"
                        text="How many of the latest tool results the model gets in full; older ones are left out of its requests"
                      />
                      <FileBadge field="limits.keepToolResults" />
                    </span>
                    <input
                      id="aia-lim-keep"
                      class="set-input aia-num"
                      aria-label="Tool results kept in full"
                      aria-describedby="aia-lim-keep-tip"
                      inputmode="numeric"
                      autocomplete="off"
                      spellcheck={false}
                      placeholder={`default ${DEFAULT_KEEP_RESULTS}`}
                      disabled={fro("limits.keepToolResults")}
                      value={st.form().limits.keepToolResults ?? ""}
                      aria-invalid={bad("limits.keepToolResults") !== ""}
                      onInput={(e) => st.edit((f) => editLimits(f, { keepToolResults: e.currentTarget.value }))}
                    />
                    <span class="aia-lim-text">{limitText(st.form().limits.keepToolResults ?? "", `default ${DEFAULT_KEEP_RESULTS}`)}</span>
                    <Prob path="limits.keepToolResults" />
                  </div>
                  </>
                }
              />
            </div>
            <div id="aia-row-lim-own" class="aia-row aia-lrow" classList={{ "aia-sel": isSel("aia-row-lim-own") }} onClick={() => moveTo("aia-row-lim-own")}>
              <span class="aia-mark" aria-hidden="true">
                {isSel("aia-row-lim-own") ? "▶" : ""}
              </span>
              <span class="aia-name info-tip-label">
                own key
                <InfoTip label="Info for own key" text="Used when a person's own API key pays for the turn" />
              </span>
              <LimitInputs l={st.form().ownKeyLimits} path="ownKeyLimits" edit={(patch) => st.edit((f) => editOwnKeyLimits(f, patch))} />
            </div>
            <h4 class="aia-sub">
              <span class="info-tip-label">
                Per group
                <InfoTip
                  label="Info for Per group"
                  text="A quota for each member of the group, instead of the general one; members do not share it. With several groups the widest applies. A Per user row or the person's own key comes first. 0 is no limit. Grants no access."
                />
              </span>{" "}
              <FileBadge field="groupLimits" />
            </h4>
            <Index each={st.form().groupLimits}>{(_, i) => <LimitRow kind="groupLimits" i={i} />}</Index>
            <div class="aia-addrow">
              <Select
                id="aia-add-group"
                class="set-input"
                aria-label="Group to add"
                disabled={fro("groupLimits")}
                value={freeGroups(st.form(), groups()).includes(groupPick()) ? groupPick() : (freeGroups(st.form(), groups())[0] ?? "")}
                options={freeGroups(st.form(), groups())}
                onChange={setGroupPick}
              />
              <button type="button" class="btn" disabled={fro("groupLimits") || freeGroups(st.form(), groups()).length === 0} title="Add a group limit (l)" onClick={addGroupRow}>
                &lt;Add group limit&gt;
              </button>
            </div>
            <h4 class="aia-sub">
              <span class="info-tip-label">
                Per user
                <InfoTip
                  label="Info for Per user"
                  text="A quota for one person, instead of the general and Per group ones. Turns paid with their own API key use the own key row. 0 is no limit. Grants no access."
                />
              </span>{" "}
              <FileBadge field="userLimits" />
            </h4>
            <Index each={st.form().userLimits}>{(_, i) => <LimitRow kind="userLimits" i={i} />}</Index>
            <div class="aia-addrow">
              <input id="aia-add-user" class="set-input" aria-label="User to add" placeholder="username" autocomplete="off" autocapitalize="off" spellcheck={false} disabled={fro("userLimits")} />
              <button type="button" class="btn" disabled={fro("userLimits")} title="Add a user limit (u)" onClick={(e) => addUserRow(e.currentTarget.parentElement!.querySelector("input")!)}>
                &lt;Add user limit&gt;
              </button>
            </div>
          </section>

          <section class="set-group aia-section aia-usage-sec" aria-label="Usage">
            <h3 class="set-group-title">Usage</h3>
            <Show when={usageLines(v()!).length > 0} fallback={<p class="aia-dim aia-note">Nobody has used the assistant today.</p>}>
              <table class="aia-usage">
                <thead>
                  <tr>
                    <th>USER</th>
                    <th>REQUESTS, LAST MINUTE</th>
                    <th>TOKENS TODAY</th>
                    <th>OWN-KEY TOKENS TODAY</th>
                  </tr>
                </thead>
                <tbody>
                  <For each={usageLines(v()!)}>
                    {(u) => (
                      <tr>
                        <td>{u.user}</td>
                        <td>{u.requests}</td>
                        <td>{u.tokens}</td>
                        <td>{u.ownTokens}</td>
                      </tr>
                    )}
                  </For>
                </tbody>
              </table>
            </Show>
            <p class="aia-dim aia-note aia-usage-note">{usageNote(v()!.usageSince, v()!.usageStore)}</p>
          </section>

              <StoredConvs disabled={ro()} />
            </Show>
          </div>
        </Show>
        <Show when={switchVal() && v() && v()!.enabled && !v()!.writable}>
          <Banner level="warn">This page is read-only: changes cannot be saved. {v()!.storeProblem}</Banner>
        </Show>
        <Show when={v()?.source === "file" && st.dirty()}>
          <Banner level="info">
            {inCluster()
              ? "Saving stores only the fields you change, in Secret k9w-ai; the fields ai.config sets stay as Helm has them."
              : "Saving stores only the fields you change; the fields the config file sets stay as the file has them."}
          </Banner>
        </Show>
        <Show when={st.error() || sst.error()}>
          <div class="auth-err set-error aia-error" role="alert">
            {st.error() || sst.error()}{" "}
            <Show when={st.error() && st.conflict()}>
              <button type="button" class="btn" onClick={() => void st.reload()}>
                &lt;Reload&gt;
              </button>
            </Show>
          </div>
        </Show>
        <SaveBar
          status={st.busy() || sst.busy() ? "saving…" : hasDirty() ? `${nChanges()} ${nChanges() === 1 ? "change" : "changes"}` : saved() ? "saved" : "no changes"}
          statusClass="aia-save-state"
          state={st.busy() || sst.busy() ? "saving" : st.error() || sst.error() ? "error" : hasDirty() ? "dirty" : saved() ? "saved" : "clean"}
          statusTitle={changeLabels().join("\n")}
          changedItems={changedItems()}
          canSave={!st.busy() && !sst.busy() && ((switchDirty() && canEditSwitch()) || ((st.dirty() || typedKeyEntries().length > 0) && !ro()))}
          canDiscard={hasDirty() && !st.busy() && !sst.busy()}
          saveClass="aia-save"
          discardClass="aia-discard"
          onSave={() => void doSave()}
          onDiscard={() => act({ action: "aiaDiscard" } as Binding)}
        />
        <Show when={leave()} keyed>
          {(l) => (
            <LeaveDialog
              title={`Unsaved changes in AI: ${nChanges()} ${nChanges() === 1 ? "change" : "changes"}`}
              message={`Leaving drops what you changed here: ${changeLabels().join(", ")}.`}
              onSave={() => {
                setLeave(null);
                if (switchDirty()) {
                  void doSave(l.go);
                  return;
                }
                void doSave().then((ok) => {
                  if (ok) l.go();
                  else env.flash("not saved, so you stay here: the form shows why", "err");
                });
              }}
              onDiscard={() => {
                setLeave(null);
                discardAll();
                l.go();
              }}
              onCancel={() => setLeave(null)}
            />
          )}
        </Show>
        <Show when={ask()} keyed>
          {(a) => (
            <ConfirmDialog
              title={
                a.kind === "reset"
                  ? v()?.file
                    ? inCluster()
                      ? "Reset to Helm values"
                      : "Reset to file config"
                    : "Clear console AI configuration"
                  : a.kind === "key"
                    ? "Delete the shared key"
                    : "Delete the provider"
              }
              confirmLabel={a.kind === "reset" ? (v()?.file ? "Reset" : "Clear") : "Delete"}
              danger
              message={confirmBody(a)}
              onConfirm={() => void confirmAsk()}
              onCancel={() => (setAsk(null), focusList())}
            />
          )}
        </Show>
      </Frame>
      <Show when={ownSettings}>
        <SettingsOverlays store={sst} />
      </Show>
    </>
  );
}
