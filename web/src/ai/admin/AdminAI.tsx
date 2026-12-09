// Admin console, section AI: the assistant's providers, models, shared keys, who may use it,
// limits and usage. Everything but the keys is edited locally and saved in one go (the whole
// document, with a step-up); a key is sent at once and never shown again. j/k move over the
// rows (provider, model, groups, limits), Enter edits the row, and Esc comes back to the list.
// While the assistant is off (--feature-ai) the page is read-only.

import { createEffect, createMemo, createRoot, createSignal, For, Index, on, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ConfirmDialog, LeaveDialog } from "../../components/Dialogs";
import { Banner, Frame } from "../../components/Frame";
import { SaveBar } from "../../components/SaveBar";
import { Check } from "../../components/Check";
import { Select } from "../../components/Select";
import type { Binding } from "../../keys";
import { adminRoute } from "../../admin";
import { presetSettingFocus } from "../../adminSettings";
import { useEnv } from "../../views/env";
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
  EFFORTS,
  editGuard,
  editMetrics,
  emptyModel,
  editLimits,
  editModel,
  editOwnKeyLimits,
  editProvider,
  editRow,
  freeGroups,
  GUARD_TEXT,
  GUARDS,
  guardOf,
  hasProblemUnder,
  keyStateText,
  limitText,
  PROM_AUTH,
  PROM_AUTH_LABEL,
  promMoved,
  problemAt,
  removeModel,
  removeProvider,
  removeRow,
  resetTarget,
  rowNameProblem,
  setMetricsOn,
  statusLine,
  toDoc,
  toggleGroup,
  TYPES,
  typeLabel,
  usageLines,
  usageNote,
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
type Ask = { kind: "provider"; p: number } | { kind: "reset" } | { kind: "key"; id: string } | { kind: "metricsSecret" };
type KeyTestState = { state: "running" } | { state: "ok"; text: string } | { state: "err"; error: string };

const keyTestText = (s: KeyTestState, hasConfigured: boolean): string =>
  s.state === "running" ? "testing…" : s.state === "ok" ? s.text : `failed: ${s.error}${hasConfigured ? " (keeping current key)" : ""}`;

const OFF = 'the assistant is off: turn on "feature-ai" in the Server section';

export default function AdminAI(props: { keep: AiKeep }): JSX.Element {
  const env = useEnv();
  const keep = props.keep;
  const st: AiAdminStore =
    keep.store ??
    createRoot((dispose) => {
      keep.dispose = dispose;
      return (keep.store = createAiAdminStore());
    });
  let list: HTMLDivElement | undefined;
  const [sel, setSel] = createSignal(0);
  const [ask, setAsk] = createSignal<Ask | null>(null);
  const [saved, setSaved] = createSignal(false);
  const [groupPick, setGroupPick] = createSignal("");
  const [editingPromSecret, setEditingPromSecret] = createSignal(false);
  const [leave, setLeave] = createSignal<Leave | null>(null);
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
      needsTest: () => boolean;
      tested: () => boolean;
      testWith: (key: string) => Promise<boolean>;
      afterSave: () => void;
    }
  >();

  const v = () => st.view();
  const ro = () => st.readOnly();
  const rows = createMemo(() => cursorRows(st.form()));
  const current = (): Cursor => rows()[Math.min(sel(), rows().length - 1)]!;
  const isSel = (id: string) => current()?.id === id;
  const status = createMemo(() => (v() ? statusLine(v()!) : null));
  const groups = () => v()?.groups ?? [];
  const nChanges = () => st.changes().length;
  const probs = () => st.problems();
  const bad = (path: string) => problemAt(probs(), path);

  onMount(() => {
    if (!st.view() || !st.dirty()) void st.reload();
  });
  createEffect(on(st.form, () => setSaved(false)));

  // Leaving with unsaved edits, by any route (another section, Esc, a command, a breadcrumb,
  // the browser's back, signing out), asks first, like the Security and Server sections.
  onMount(() => {
    const off = env.router.setGuard((_to, go) => {
      if (!st.dirty()) return true;
      setAsk(null);
      setLeave({ go });
      return false;
    });
    const unload = (e: BeforeUnloadEvent) => {
      if (!st.dirty()) return;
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
  const editable = (): boolean => {
    if (!ro()) return true;
    env.flash(v()?.enabled === false ? OFF : `read-only: ${v()?.storeProblem || "changes cannot be saved"}`, "warn");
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

  async function doSave(): Promise<boolean> {
    if (!editable()) return false;
    const promEl = document.getElementById("aia-prom-secret") as HTMLInputElement | null;
    const promSecret = promEl?.value.trim() ?? "";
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

    const curProm = toDoc(st.form()).metrics?.prometheus ?? null;
    const savedPromDoc = v()?.config.metrics?.prometheus ?? null;
    const promConfigChanged = JSON.stringify(curProm) !== JSON.stringify(savedPromDoc);
    const hasMetricsProb = st.problems().some((pr) => pr.path.startsWith("metrics."));
    if (curProm !== null && (promConfigChanged || promSecret !== "" || st.metricsCheck()?.state === "err") && st.metricsCheck()?.state !== "ok" && !hasMetricsProb) {
      await st.checkMetrics(promSecret ? ({ value: promSecret } as KeyField) : null);
      if (st.metricsCheck()?.state !== "ok") {
        env.flash("Prometheus connection test failed — fix the error before saving", "err");
        return false;
      }
    }

    const wasDirty = st.dirty();
    if (!wasDirty && pending.length === 0 && promSecret === "") {
      env.flash("nothing to save: no edits", "warn");
      return false;
    }
    if (wasDirty) {
      if (!(await st.save())) return false;
      setSaved(true);
    }
    if (promSecret !== "") {
      const okSecret = await st.setMetricsSecret({ value: promSecret });
      if (!okSecret) return false;
      if (promEl) promEl.value = "";
      setEditingPromSecret(false);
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
    if ((wasDirty || promSecret !== "") && savedKeys === 0) {
      env.flash("AI configuration saved: it applies now, no restart");
    }
    return true;
  }

  function addProviderRow() {
    if (!editable()) return;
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
        return focusRow(c);
      case "aiaAdd":
        return addProviderRow();
      case "aiaModel": {
        const p = provOf(c);
        if (p < 0) return env.flash("move to a provider or one of its models first", "warn");
        return addModelRow(p);
      }
      case "aiaDelete":
        if (!c || !editable()) return;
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
        const p = provOf(c);
        if (p < 0) return env.flash("move to a model first", "warn");
        const mi = c?.kind === "model" ? c.m : 0;
        if (!st.form().providers[p]!.models[mi]) return env.flash("this provider has no model to check", "warn");
        return runCheck(p, mi);
      }
      case "aiaGroupRow":
        if (!editable()) return;
        return void document.getElementById("aia-add-group")?.focus();
      case "aiaUserRow":
        if (!editable()) return;
        return void document.getElementById("aia-add-user")?.focus();
      case "aiaLoad": {
        const p = provOf(c);
        if (p < 0) return env.flash("move to a provider first", "warn");
        return loadModels(p);
      }
      case "aiaAddAll": {
        const p = provOf(c);
        if (p < 0) return env.flash("move to a provider first", "warn");
        return lists.get(p)?.addAll();
      }
      case "aiaSave":
        return void doSave();
      case "aiaDiscard":
        if (!st.dirty()) return env.flash("no edits to discard", "warn");
        st.discard();
        setEditingPromSecret(false);
        for (const kc of keyControls.values()) kc.cancel();
        return env.flash("edits discarded");
      case "aiaReset":
        if (!editable()) return;
        if (!status()?.canReset) return env.flash(v()?.source === "file" ? "the configuration is the file already" : "no configuration was saved on the web: nothing to reset", "warn");
        return setAsk({ kind: "reset" });
      case "escape":
        return env.back();
    }
  }

  createEffect(() => env.setView({ ctxs: ["global", "nav", "aiadmin"], labels: {}, helpTitle: "AI", act }));

  /** Keys typed in a control of the section stay there; Esc and Enter bring the focus back to the list. */
  function onFieldKey(e: KeyboardEvent) {
    const t = e.target as HTMLElement;
    if (t === list) {
      if ((e.key === "L" || e.key === "A") && !e.ctrlKey && !e.metaKey && !e.altKey) {
        const p = provOf(current());
        if (p < 0) return void env.flash("move to a provider first", "warn");
        e.preventDefault();
        e.stopPropagation();
        if (e.key === "L") loadModels(p);
        else lists.get(p)?.addAll();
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
    if (t.classList.contains("aia-mkey-input")) return void submitMetricsSecret(t);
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
    if (ok) env.flash(`key of ${id} saved: it is never shown again`);
    return ok;
  }

  async function submitMetricsSecret(input: HTMLInputElement) {
    if (await st.setMetricsSecret(input)) {
      setEditingPromSecret(false);
      env.flash("secret of the Prometheus saved: it is never shown again");
    }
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
      if (await st.reset()) {
        setEditingPromSecret(false);
        for (const kc of keyControls.values()) kc.cancel();
        env.flash("back to the file configuration");
      }
    } else if (a.kind === "metricsSecret") {
      if (await st.deleteMetricsSecret()) {
        setEditingPromSecret(false);
        env.flash("secret of the Prometheus deleted");
      }
    } else if (await st.deleteKey(a.id)) {
      for (const kc of keyControls.values()) kc.cancel();
      env.flash(`shared key of ${a.id} deleted`);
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
  const Fld = (p: { label: string; path?: string; cls?: string; children: JSX.Element }): JSX.Element => (
    <label class={`aia-fld ${p.cls ?? ""}`}>
      <span class="aia-fld-name">{p.label}</span>
      {p.children}
      <Show when={p.path}>
        <Prob path={p.path!} />
      </Show>
    </label>
  );

  function LimitInputs(p: { l: FLimits; path: string; edit: (patch: Partial<FLimits>) => void; extra?: JSX.Element }): JSX.Element {
    const field = (key: keyof FLimits, label: string) => (
      <label class="aia-lim">
        <span class="aia-lim-name">{label}</span>
        <input
          class="set-input aia-num"
          classList={{ "aia-first": key === "requestsPerMinute" }}
          inputmode="numeric"
          autocomplete="off"
          spellcheck={false}
          placeholder="unlimited"
          disabled={ro()}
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
          disabled={ro()}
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
    const m = () => st.form().metrics;
    const savedProm = () => v()?.config.metrics?.prometheus ?? null;
    const secretState = () => v()?.metricsSecret ?? "";
    const res = () => st.metricsCheck();
    const resText = () => {
      const r = res();
      if (!r) return "";
      if (r.state === "running") return "testing…";
      return r.state === "ok" ? `ok, ${r.ms} ms${r.version ? `, Prometheus ${r.version}` : ""}` : `failed: ${r.error}`;
    };
    const busy = () => ro() || st.metricsBusy();
    return (
      <section class="set-group aia-section aia-metrics" aria-label="Metrics (Prometheus)">
        <h3 class="set-group-title">Metrics (Prometheus)</h3>
        <p class="aia-dim aia-note">
          Lets the assistant read metrics history (CPU, memory, restarts, throttling, OOM kills, network, disk) from a Prometheus, or a server that speaks its API: Thanos, VictoriaMetrics, Mimir. PromQL does not know Kubernetes permissions, so k9w builds every query itself from fixed
          templates, and checks that the person may list the pods (or nodes) before it asks. Node metrics show the load of every namespace on the node.
        </p>
        <div id="aia-row-metrics" class="aia-row aia-metricsrow" classList={{ "aia-sel": isSel("aia-row-metrics") }} onClick={() => moveTo("aia-row-metrics")}>
          <span class="aia-mark" aria-hidden="true">
            {isSel("aia-row-metrics") ? "▶" : ""}
          </span>
          <Check id="aia-prom-on" class="aia-flag" inputClass="aia-first" enterToggles disabled={ro()} checked={m() !== null} onChange={(v) => st.edit((f) => setMetricsOn(f, v))}>
            connect a Prometheus
          </Check>
        </div>
        <Show when={m()}>
          {(p) => (
            <div class="aia-prom">
              <Fld label="URL" cls="aia-f-url" path="metrics.url">
                <input
                  id="aia-prom-url"
                  class="set-input"
                  placeholder="http://prometheus.monitoring:9090"
                  autocomplete="off"
                  autocapitalize="off"
                  spellcheck={false}
                  disabled={ro()}
                  value={p().url}
                  aria-invalid={bad("metrics.url") !== ""}
                  onInput={(e) => st.edit((f) => editMetrics(f, { url: e.currentTarget.value }))}
                />
              </Fld>
              <Fld label="authentication" path="metrics.authType">
                <Select
                  id="aia-prom-auth"
                  class="set-input"
                  disabled={ro()}
                  value={p().authType}
                  options={PROM_AUTH.map((a) => ({ value: a, label: PROM_AUTH_LABEL[a] }))}
                  onChange={(v) => st.edit((f) => editMetrics(f, { authType: v }))}
                />
              </Fld>
              <Show when={p().authType === "basic"}>
                <Fld label="user name" path="metrics.username">
                  <input
                    id="aia-prom-user"
                    class="set-input"
                    autocomplete="off"
                    autocapitalize="off"
                    spellcheck={false}
                    disabled={ro()}
                    value={p().username}
                    aria-invalid={bad("metrics.username") !== ""}
                    onInput={(e) => st.edit((f) => editMetrics(f, { username: e.currentTarget.value }))}
                  />
                </Fld>
              </Show>
              <Fld label="timeout" path="metrics.timeout">
                <input
                  id="aia-prom-timeout"
                  class="set-input aia-num"
                  placeholder="10s"
                  autocomplete="off"
                  spellcheck={false}
                  disabled={ro()}
                  value={p().timeout}
                  aria-invalid={bad("metrics.timeout") !== ""}
                  onInput={(e) => st.edit((f) => editMetrics(f, { timeout: e.currentTarget.value }))}
                />
              </Fld>
              <Show when={p().authType !== "none"}>
                <div class="aia-keyline aia-mkeyline">
                  <span class="aia-lim-name">{p().authType === "basic" ? "password" : "token"}</span>
                  <Show
                    when={!((secretState() === "web" || secretState() === "file") && !editingPromSecret())}
                    fallback={
                      <>
                        <span class="sec-masked" aria-label="Prometheus secret is set">
                          ••••••••••••
                        </span>
                        <button type="button" class="btn aia-mkey-edit" disabled={busy()} onClick={() => setEditingPromSecret(true)}>
                          &lt;Edit&gt;
                        </button>
                      </>
                    }
                  >
                    <input
                      id="aia-prom-secret"
                      class="set-input aia-mkey-input"
                      type="password"
                      autocomplete="off"
                      autocapitalize="off"
                      spellcheck={false}
                      maxlength="600"
                      aria-label={p().authType === "basic" ? "Prometheus password" : "Prometheus bearer token"}
                      placeholder={secretState() === "web" ? "new secret (replaces the stored one)" : "paste it (never shown again)"}
                      disabled={busy()}
                    />
                    <button type="button" class="btn aia-mkey-set" disabled={busy()} onClick={(e) => void submitMetricsSecret(e.currentTarget.parentElement!.querySelector<HTMLInputElement>(".aia-mkey-input")!)}>
                      {secretState() === "web" ? "<Replace>" : "<Set>"}
                    </button>
                    <Show when={editingPromSecret()}>
                      <button type="button" class="btn btn-dim aia-mkey-cancel" disabled={busy()} onClick={() => setEditingPromSecret(false)}>
                        &lt;Cancel&gt;
                      </button>
                    </Show>
                  </Show>
                  <Show when={secretState() === "web"}>
                    <button type="button" class="btn btn-danger aia-mkey-del" disabled={busy()} onClick={() => setAsk({ kind: "metricsSecret" })}>
                      &lt;Delete secret&gt;
                    </button>
                  </Show>
                  <span class={`aia-keystate aia-keystate-${secretState() || "none"}`} title="Where the secret comes from">
                    {keyStateText((secretState() || "none") as "web" | "file" | "none" | "stale")}
                  </span>
                  <Show when={st.metricsNote()}>
                    <span class="aia-keynote" role="status">
                      {" "}
                      {st.metricsNote()}
                    </span>
                  </Show>
                </div>
                <Show when={promMoved(p(), savedProm()) && secretState() === "web"}>
                  <p class="aia-dim aia-note aia-rebind" role="note">
                    Changing the URL or the authentication moves this to another server. Saving deletes the stored secret; enter it again afterwards.
                  </p>
                </Show>
                <Show when={p().url.trim().startsWith("http:")}>
                  <p class="aia-guard-warn aia-prom-http" role="alert">
                    This URL is plain http: the {p().authType === "basic" ? "password" : "token"} would travel unencrypted. Use https unless the network is trusted.
                  </p>
                </Show>
              </Show>
              <Fld label="extra CA certificate (PEM, for https)" cls="aia-f-ca" path="metrics.caPEM">
                <textarea
                  id="aia-prom-ca"
                  class="set-input aia-ca"
                  rows="3"
                  placeholder="-----BEGIN CERTIFICATE-----"
                  spellcheck={false}
                  disabled={ro()}
                  value={p().caPEM}
                  aria-invalid={bad("metrics.caPEM") !== ""}
                  onInput={(e) => st.edit((f) => editMetrics(f, { caPEM: e.currentTarget.value }))}
                />
              </Fld>
              <div class="aia-flags">
                <Check
                  id="aia-prom-insecure"
                  class="aia-flag"
                  enterToggles
                  title="Do not check the certificate of the server"
                  disabled={ro()}
                  checked={p().insecureSkipTLSVerify}
                  onChange={(v) => st.edit((f) => editMetrics(f, { insecureSkipTLSVerify: v }))}
                >
                  skip the TLS certificate check
                </Check>
                <Check
                  id="aia-prom-raw"
                  class="aia-flag"
                  enterToggles
                  title="Members of k9w:super-admin may send their own PromQL through the assistant"
                  disabled={ro()}
                  checked={p().allowRawPromQL}
                  onChange={(v) => st.edit((f) => editMetrics(f, { allowRawPromQL: v }))}
                >
                  allow raw PromQL for k9w administrators
                </Check>
              </div>
              <Show when={p().insecureSkipTLSVerify}>
                <p class="aia-guard-warn aia-prom-tls" role="alert">
                  The certificate of the Prometheus is not checked: anyone on the path can read the answers and the credentials, and pose as the server. Prefer adding its CA above.
                </p>
              </Show>
              <Show when={p().allowRawPromQL}>
                <p class="aia-dim aia-note aia-prom-raw-note" role="note">
                  Raw PromQL is not limited by Kubernetes permissions: an administrator can read the metrics of every namespace through it. Only members of k9w:super-admin may use it; every use is written to the audit log.
                </p>
              </Show>
              <div class="aia-modelbar">
                <button
                  type="button"
                  id="aia-prom-test"
                  class="btn aia-prom-test"
                  disabled={ro() || res()?.state === "running" || bad("metrics.url") !== ""}
                  title="Ask the Prometheus for its version (or a trivial query), with what is typed above"
                  onClick={() => void st.checkMetrics(document.getElementById("aia-prom-secret") as HTMLInputElement | null)}
                >
                  &lt;Test connection&gt;
                </button>
                <span class="aia-check" classList={{ "aia-check-ok": res()?.state === "ok", "aia-check-err": res()?.state === "err" }} role="status" data-state={res()?.state ?? ""}>
                  {resText()}
                </span>
              </div>
            </div>
          )}
        </Show>
      </section>
    );
  }

  const confirmBody = (a: Ask): JSX.Element => {
    if (a.kind === "reset") {
      return (
        <p>
          The configuration saved on this page is dropped and k9w goes back to {resetTarget(v()!)}. Shared and personal keys of providers that still exist there are kept; the others are deleted.
        </p>
      );
    }
    if (a.kind === "key") {
      return (
        <p>
          Delete the shared key of <b>{a.id}</b>? Questions to this provider stop working for people without their own key, until a key is set again.
        </p>
      );
    }
    if (a.kind === "metricsSecret") {
      return <p>Delete the stored secret of the Prometheus? The metrics tool then fails to authenticate until a secret is set again.</p>;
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
          <section class="set-group aia-status" aria-label="Status">
            <h3 class="set-group-title">Status</h3>
            <div class="aia-line">
              <b class="aia-enabled" classList={{ "ai-on": status()!.enabled, "ai-off": !status()!.enabled }}>
                {status()!.enabled ? "on" : "off"}
              </b>{" "}
              <span class="aia-status-text">{status()!.text}</span>
            </div>
            <div class="aia-line">
              Configuration from <b class={`aia-source aia-source-${status()!.source}`}>{status()!.source}</b>: {status()!.sourceText}.{" "}
              <Show when={status()!.canReset}>
                <button type="button" class="btn btn-danger aia-reset" disabled={st.busy()} title="Drop the web configuration (r)" onClick={() => act({ action: "aiaReset" } as Binding)}>
                  &lt;Reset to file&gt;
                </button>
              </Show>
            </div>
          </section>

          <section class="set-group aia-section" aria-label="Providers">
            <h3 class="set-group-title">Providers</h3>
            <Show when={st.form().providers.length === 0}>
              <p class="aia-empty">No provider yet. Press a to add one: its type, the models people may pick, and a shared API key.</p>
            </Show>
            <Index each={st.form().providers}>
              {(p, i) => {
                const rid = `aia-row-p${i}`;
                const note = () => st.keyNote()[p().id.trim()] ?? "";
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
                  queueMicrotask(() => keyEl()?.focus());
                }
                function cancelEditKey(refocus = true) {
                  keyTestSeq++;
                  const el = keyEl();
                  if (el) el.value = "";
                  setTyped(false);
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
                  if (ok) {
                    setEditingKey(false);
                    focusList();
                  }
                }
                keyControls.set(i, {
                  open: () => (hasConfiguredKey() && !editingKey() ? startEditKey() : keyEl()?.focus()),
                  cancel: () => cancelEditKey(false),
                  onEnter: () => (hasConfiguredKey() ? (keyTest()?.state === "ok" ? void saveKey() : void testKey()) : void saveKey()),
                  needsTest: () => hasConfiguredKey(),
                  tested: () => keyTest()?.state === "ok",
                  testWith: (key: string) => testKey({ value: key }),
                  afterSave: () => {
                    keyTestSeq++;
                    setKeyTest(null);
                    setTyped(false);
                    setEditingKey(false);
                  },
                });
                onCleanup(() => keyControls.delete(i));

                // The add row: collapsed when models already exist, opened on demand or automatically when empty.
                const [addingModelOpen, setAddingModelOpen] = createSignal(false);
                const showAddModel = () => p().models.length === 0 || addingModelOpen();
                const [draft, setDraft] = createSignal<FModel>(emptyModel());
                const [adding, setAdding] = createSignal(false);
                const [addErr, setAddErr] = createSignal("");
                function openAddModel() {
                  if (!editable()) return;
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
                  if (!editable()) return;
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
                  if (!editable() || adding()) return;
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
                    env.flash(`${d.id.trim()} checked (${r.latencyMs} ms) and added`);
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
                          disabled={ro()}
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
                          disabled={ro()}
                          value={p().label}
                          onInput={(e) => st.edit((f) => editProvider(f, i, { label: e.currentTarget.value }))}
                        />
                      </Fld>
                      <Fld label="type" cls="aia-f-type" path={`providers.${i}.type`}>
                        <Select
                          class="set-input aia-type"
                          aria-label="Provider type"
                          disabled={ro()}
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
                          disabled={ro()}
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
                          placeholder={p().type === COMPAT ? "http://localhost:11434/v1" : p().type === "openai" ? "https://api.openai.com/v1 (default)" : "default"}
                          autocomplete="off"
                          autocapitalize="off"
                          spellcheck={false}
                          disabled={ro()}
                          value={p().baseURL}
                          aria-invalid={bad(`providers.${i}.baseURL`) !== ""}
                          onInput={(e) => st.edit((f) => editProvider(f, i, { baseURL: e.currentTarget.value }))}
                        />
                      </Fld>
                      <div class="aia-flags">
                        <Check
                          class="aia-flag"
                          enterToggles
                          title="Allow an http:// base URL (a local model server)"
                          disabled={ro()}
                          checked={p().allowInsecure}
                          onChange={(v) => st.edit((f) => editProvider(f, i, { allowInsecure: v }))}
                        >
                          allow http
                        </Check>
                        <Check
                          class="aia-flag"
                          enterToggles
                          title="Mask common secret patterns before cluster data is sent to this provider"
                          disabled={ro()}
                          checked={p().redact}
                          onChange={(v) => st.edit((f) => editProvider(f, i, { redact: v }))}
                        >
                          secret filter
                        </Check>
                        <Check
                          class="aia-flag"
                          enterToggles
                          title="People may add their own API key for this provider (:aikeys)"
                          disabled={ro()}
                          checked={p().allowUserKeys}
                          onChange={(v) => st.edit((f) => editProvider(f, i, { allowUserKeys: v }))}
                        >
                          personal keys
                        </Check>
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
                                setTyped(e.currentTarget.value.trim() !== "");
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
                        <span
                          class={`aia-key-status aia-keystate-${keyOf(p().id)}`}
                          title={keyOf(p().id) === "file" ? "From the config file; saving a key here takes its place" : "Saved in k9w"}
                        >
                          {keyOf(p().id) === "web" ? "saved" : "from file"}
                        </span>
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
                      <Show when={note()}>
                        <span class="aia-keynote" role="status">
                          {" "}
                          {note()}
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
                        <button type="button" class="btn aia-show-add-model" tabindex="-1" disabled={ro()} title="Add a model to this provider (m)" onClick={openAddModel}>
                          &lt;Add model&gt;
                        </button>
                      </Show>
                      <span class="aia-models-state" classList={{ "aia-models-err": list.state().kind === "err", "aia-models-ok": list.state().kind === "ok" }} role="status" data-state={list.state().kind}>
                        {modelsStatus(list.state())}
                      </span>
                      <Show when={listed().length > 0}>
                        <button type="button" class="btn aia-add-all" tabindex="-1" disabled={ro()} title="Add every listed model that is not in the list yet (A)" onClick={addAll}>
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
                                disabled={ro()}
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
                                disabled={ro()}
                                value={m().label}
                                onInput={(e) => st.edit((f) => editModel(f, i, j, { label: e.currentTarget.value }))}
                              />
                            </Fld>
                            <Fld label="effort" path={`providers.${i}.models.${j}.effort`}>
                              <Select class="set-input aia-effort" aria-label="Effort" disabled={ro()} value={m().effort} options={EFFORT_OPTS} onChange={(v) => st.edit((f) => editModel(f, i, j, { effort: v }))} />
                            </Fld>
                            <Fld label="max tokens" path={`providers.${i}.models.${j}.maxTokens`}>
                              <input
                                class="set-input aia-num aia-maxtokens"
                                aria-label="Max tokens"
                                inputmode="numeric"
                                placeholder="default"
                                autocomplete="off"
                                spellcheck={false}
                                disabled={ro()}
                                value={m().maxTokens}
                                aria-invalid={bad(`providers.${i}.models.${j}.maxTokens`) !== ""}
                                onInput={(e) => st.edit((f) => editModel(f, i, j, { maxTokens: e.currentTarget.value }))}
                              />
                            </Fld>
                            <Fld label="context tokens" path={`providers.${i}.models.${j}.contextTokens`}>
                              <input
                                class="set-input aia-num aia-maxtokens"
                                aria-label="Context tokens"
                                inputmode="numeric"
                                placeholder={`default ${DEFAULT_CONTEXT_TOKENS}`}
                                title="The model's context window: the conversation is compacted before it fills it"
                                autocomplete="off"
                                spellcheck={false}
                                disabled={ro()}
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
                                disabled={ro()}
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
                                disabled={ro()}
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
                                disabled={ro()}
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
                            disabled={ro() || adding()}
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
                            disabled={ro() || adding()}
                            value={draft().label}
                            onInput={(e) => editDraft({ label: e.currentTarget.value })}
                          />
                        </Fld>
                        <Fld label="effort">
                          <Select class="set-input aia-effort" aria-label="New model effort" disabled={ro() || adding()} value={draft().effort} options={EFFORT_OPTS} onChange={(v) => editDraft({ effort: v })} />
                        </Fld>
                        <Fld label="max tokens">
                          <input
                            class="set-input aia-num aia-maxtokens"
                            aria-label="New model max tokens"
                            inputmode="numeric"
                            placeholder="default"
                            autocomplete="off"
                            spellcheck={false}
                            disabled={ro() || adding()}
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
                            disabled={ro() || adding()}
                            value={draft().contextTokens ?? ""}
                            onInput={(e) => editDraft({ contextTokens: e.currentTarget.value })}
                          />
                        </Fld>
                        <div class="aia-end">
                          <button
                            type="button"
                            class="btn aia-add-model"
                            tabindex="-1"
                            disabled={ro() || adding()}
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
              <button type="button" class="btn aia-add-provider" disabled={ro()} title="Add a provider (a)" onClick={addProviderRow}>
                &lt;Add provider&gt;
              </button>
            </div>
          </section>

          <section class="set-group aia-section aia-groups" aria-label="Who may use the assistant">
            <h3 class="set-group-title">Who may use it</h3>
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
                    disabled={ro()}
                    checked={st.form().allowedGroups.includes(g)}
                    onChange={(v) => st.edit((f) => toggleGroup(f, g, v))}
                  >
                    {g}
                  </Check>
                )}
              </For>
              <Prob path="allowedGroups" />
            </div>
            <p class="aia-dim aia-note">With none ticked, members of k9w:editor and k9w:super-admin may use it.</p>
          </section>

          <section class="set-group aia-section aia-guard" aria-label="Guardrails">
            <h3 class="set-group-title">Guardrails</h3>
            <p class="aia-dim aia-note">What the assistant does with each message before it reaches the model. It applies at once when saved.</p>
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
                      disabled={ro()}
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
          </section>

          <MetricsSection />

          <section class="set-group aia-section aia-limits" aria-label="Limits">
            <h3 class="set-group-title">Limits</h3>
            <p class="aia-dim aia-note">0 or empty means unlimited. The most specific row wins: user, then group (the most permissive of the user's groups), then global.</p>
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
                    <span class="aia-lim-name">tool calls/turn</span>
                    <input
                      class="set-input aia-num"
                      inputmode="numeric"
                      autocomplete="off"
                      spellcheck={false}
                      placeholder={`default ${DEFAULT_TOOL_CALLS}`}
                      disabled={ro()}
                      value={st.form().limits.toolCallsPerTurn}
                      aria-invalid={bad("limits.toolCallsPerTurn") !== ""}
                      onInput={(e) => st.edit((f) => editLimits(f, { toolCallsPerTurn: e.currentTarget.value }))}
                    />
                    <span class="aia-lim-text">{limitText(st.form().limits.toolCallsPerTurn, `default ${DEFAULT_TOOL_CALLS}`)}</span>
                    <Prob path="limits.toolCallsPerTurn" />
                  </label>
                  <label class="aia-lim">
                    <span class="aia-lim-name" title="Percent of the model's context window at which older turns are summarised">compact at %</span>
                    <input
                      class="set-input aia-num"
                      aria-label="Compact at percent"
                      inputmode="numeric"
                      autocomplete="off"
                      spellcheck={false}
                      placeholder={`default ${DEFAULT_COMPACT_AT}`}
                      disabled={ro()}
                      value={st.form().limits.compactAt ?? ""}
                      aria-invalid={bad("limits.compactAt") !== ""}
                      onInput={(e) => st.edit((f) => editLimits(f, { compactAt: e.currentTarget.value }))}
                    />
                    <span class="aia-lim-text">{limitText(st.form().limits.compactAt ?? "", `default ${DEFAULT_COMPACT_AT}%`)}</span>
                    <Prob path="limits.compactAt" />
                  </label>
                  <label class="aia-lim">
                    <span class="aia-lim-name" title="How many of the latest tool results the model gets in full; older ones are left out of its requests">keep results</span>
                    <input
                      class="set-input aia-num"
                      aria-label="Tool results kept in full"
                      inputmode="numeric"
                      autocomplete="off"
                      spellcheck={false}
                      placeholder={`default ${DEFAULT_KEEP_RESULTS}`}
                      disabled={ro()}
                      value={st.form().limits.keepToolResults ?? ""}
                      aria-invalid={bad("limits.keepToolResults") !== ""}
                      onInput={(e) => st.edit((f) => editLimits(f, { keepToolResults: e.currentTarget.value }))}
                    />
                    <span class="aia-lim-text">{limitText(st.form().limits.keepToolResults ?? "", `default ${DEFAULT_KEEP_RESULTS}`)}</span>
                    <Prob path="limits.keepToolResults" />
                  </label>
                  </>
                }
              />
            </div>
            <div id="aia-row-lim-own" class="aia-row aia-lrow" classList={{ "aia-sel": isSel("aia-row-lim-own") }} onClick={() => moveTo("aia-row-lim-own")}>
              <span class="aia-mark" aria-hidden="true">
                {isSel("aia-row-lim-own") ? "▶" : ""}
              </span>
              <span class="aia-name" title="Used when a person's own API key pays for the turn">
                own key
              </span>
              <LimitInputs l={st.form().ownKeyLimits} path="ownKeyLimits" edit={(patch) => st.edit((f) => editOwnKeyLimits(f, patch))} />
            </div>
            <h4 class="aia-sub">Per group</h4>
            <Index each={st.form().groupLimits}>{(_, i) => <LimitRow kind="groupLimits" i={i} />}</Index>
            <div class="aia-addrow">
              <Select
                id="aia-add-group"
                class="set-input"
                aria-label="Group to add"
                disabled={ro()}
                value={freeGroups(st.form(), groups()).includes(groupPick()) ? groupPick() : (freeGroups(st.form(), groups())[0] ?? "")}
                options={freeGroups(st.form(), groups())}
                onChange={setGroupPick}
              />
              <button type="button" class="btn" disabled={ro() || freeGroups(st.form(), groups()).length === 0} title="Add a group limit (l)" onClick={addGroupRow}>
                &lt;Add group limit&gt;
              </button>
            </div>
            <h4 class="aia-sub">Per user</h4>
            <Index each={st.form().userLimits}>{(_, i) => <LimitRow kind="userLimits" i={i} />}</Index>
            <div class="aia-addrow">
              <input id="aia-add-user" class="set-input" aria-label="User to add" placeholder="username" autocomplete="off" autocapitalize="off" spellcheck={false} disabled={ro()} />
              <button type="button" class="btn" disabled={ro()} title="Add a user limit (u)" onClick={(e) => addUserRow(e.currentTarget.parentElement!.querySelector("input")!)}>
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
        </div>
      </Show>
      <Show when={ro() && v() && !v()!.enabled}>
        <Banner level="warn">
          The assistant is off, so this page is read-only. Turn on "feature-ai" in the Server section (or start k9w with --feature-ai).
          <Show when={env.router?.navigate}>
            {" "}
            <button
              type="button"
              class="btn banner-jump"
              onClick={() => {
                presetSettingFocus("feature-ai");
                env.router.navigate(adminRoute("server"));
              }}
            >
              Open Server → feature-ai
            </button>
          </Show>
        </Banner>
      </Show>
      <Show when={v() && v()!.enabled && !v()!.writable}>
        <Banner level="warn">This page is read-only: changes cannot be saved. {v()!.storeProblem}</Banner>
      </Show>
      <Show when={st.error()}>
        <div class="auth-err set-error aia-error" role="alert">
          {st.error()}{" "}
          <Show when={st.conflict()}>
            <button type="button" class="btn" onClick={() => void st.reload()}>
              &lt;Reload&gt;
            </button>
          </Show>
        </div>
      </Show>
      <SaveBar
        status={st.busy() ? "saving…" : st.dirty() ? `${nChanges()} ${nChanges() === 1 ? "change" : "changes"}` : saved() ? "saved" : "no changes"}
        statusClass="aia-save-state"
        state={st.busy() ? "saving" : st.error() ? "error" : st.dirty() ? "dirty" : saved() ? "saved" : "clean"}
        statusTitle={st.changes().join("\n")}
        canSave={st.dirty() && !st.busy() && !ro()}
        canDiscard={st.dirty()}
        saveClass="aia-save"
        discardClass="aia-discard"
        onSave={() => void doSave()}
        onDiscard={() => act({ action: "aiaDiscard" } as Binding)}
      />
      <Show when={leave()} keyed>
        {(l) => (
          <LeaveDialog
            title={`Unsaved changes in AI: ${nChanges()} ${nChanges() === 1 ? "change" : "changes"}`}
            message={`Leaving drops what you changed here: ${st.changes().join(", ")}.`}
            onSave={() => {
              setLeave(null);
              void doSave().then((ok) => {
                if (ok) l.go();
                else env.flash("not saved, so you stay here: the form shows why", "err");
              });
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
      <Show when={ask()} keyed>
        {(a) => (
          <ConfirmDialog
            title={a.kind === "reset" ? "Reset to the file" : a.kind === "key" ? "Delete the shared key" : a.kind === "metricsSecret" ? "Delete the Prometheus secret" : "Delete the provider"}
            confirmLabel={a.kind === "reset" ? "Reset" : "Delete"}
            danger
            message={confirmBody(a)}
            onConfirm={() => void confirmAsk()}
            onCancel={() => (setAsk(null), focusList())}
          />
        )}
      </Show>
    </Frame>
  );
}
