// State of the AI section: the page as the server reports it, the form being edited, the
// save (one PUT of the whole document, with step-up), the immediate key calls and the
// model checks. Created once per console (kept while the admin moves between sections).
// No key is ever stored here: the key calls take the input element, read it
// when they start and clear it when they end (keyinput.ts).

import { createMemo, createSignal, type Accessor } from "solid-js";
import { ApiError, getMe } from "../../api";
import { checkDraft, checkMetrics, checkModel, deleteAiConfig, deleteMetricsSecret, deleteSharedKey, getAdminAi, listModels, putAiConfig, putMetricsSecret, putSharedKey, type DraftCheckRequest, type ListedModel, type MetricsCheckRequest, type ModelsRequest } from "../adminApi";
import type { FlashLevel } from "../../views/env";
import { sendKey, takeKey, type KeyField } from "../keyinput";
import { aiErrorText, changeSummary, fromDoc, parseCount, sameForm, toDoc, validate, type AdminAIView, type CheckResult, type DraftCheckResult, type FForm, type MetricsCheckResult, type Problem } from "./form";

/** Everything the store asks of the server; tests give fakes. */
export interface AiAdminApi {
  get(o?: { background?: boolean }): Promise<AdminAIView>;
  put(doc: ReturnType<typeof toDoc>): Promise<AdminAIView>;
  reset(resetKeys?: boolean): Promise<AdminAIView>;
  setKey(provider: string, key: string): Promise<unknown>;
  deleteKey(provider: string): Promise<unknown>;
  check(provider: string, model: string): Promise<CheckResult>;
  models(req: ModelsRequest): Promise<ListedModel[]>;
  /** Reads /api/me again after a save, so the assistant button follows the providers. */
  refreshStatus?(): Promise<unknown>;
  checkDraft(req: DraftCheckRequest): Promise<DraftCheckResult>;
  setMetricsSecret(secret: string): Promise<unknown>;
  deleteMetricsSecret(): Promise<unknown>;
  checkMetrics(req: MetricsCheckRequest): Promise<MetricsCheckResult>;
}

export const realApi: AiAdminApi = { get: getAdminAi, put: putAiConfig, reset: deleteAiConfig, setKey: putSharedKey, deleteKey: deleteSharedKey, check: checkModel, models: listModels, checkDraft, setMetricsSecret: putMetricsSecret, deleteMetricsSecret, checkMetrics, refreshStatus: () => getMe({ background: true }) };

/** The provider as typed (without its key) and the model to check on it. */
export interface DraftCheckInput {
  req: Omit<ModelsRequest, "apiKey">;
  model: { id: string; effort: string; maxTokens: string };
  field?: KeyField | null;
}

/** The result of the last test of the Prometheus. */
export type MetricsCheckState = { state: "running" } | { state: "ok"; ms: number; version: string } | { state: "err"; error: string };

/** The result of the last check of a model, by "<provider>/<model>". */
export type CheckState = { state: "running" } | { state: "ok"; ms: number } | { state: "err"; error: string };

export interface AiAdminStore {
  view: Accessor<AdminAIView | null>;
  loadError: Accessor<string | null>;
  form: Accessor<FForm>;
  /** Changes the form (a pure edit from form.ts); clears the last refusal. */
  edit(fn: (f: FForm) => FForm): void;
  dirty: Accessor<boolean>;
  /** What the checks of the form say; save is refused while there are any. */
  problems: Accessor<Problem[]>;
  changes: Accessor<string[]>;
  discard(): void;
  /** The server's (or the form's) refusal of the last save or reset, shown by the form. */
  error: Accessor<string | null>;
  /** The refusal was a concurrent change: the form offers a reload. */
  conflict: Accessor<boolean>;
  busy: Accessor<boolean>;
  save(): Promise<boolean>;
  reset(resetKeys?: boolean): Promise<boolean>;
  reload(): Promise<void>;
  /**
   * Where the one-shot results of the key and secret calls go: the toast (env.flash). The page
   * sets it when it mounts; until then they are dropped.
   */
  flashTo(fn: (text: string, level?: FlashLevel) => void): void;
  keyBusy: Accessor<string | null>;
  setKey(provider: string, field: KeyField): Promise<boolean>;
  deleteKey(provider: string): Promise<boolean>;
  checks: Accessor<Record<string, CheckState>>;
  /** Checks the saved model; with `draft` (a model or provider that is not saved) it asks live instead. */
  check(provider: string, model: string, draft?: DraftCheckInput): Promise<void>;
  /** The live check of one model against the provider as typed. A typed key goes in this one request only. */
  checkDraft(input: DraftCheckInput): Promise<DraftCheckResult>;
  /**
   * Lists the models of a provider that may not be saved yet. A key typed in `field` goes in
   * this one request only (the field is left as it is, and nothing keeps the key).
   */
  listModels(req: Omit<ModelsRequest, "apiKey">, field?: KeyField | null): Promise<ListedModel[]>;
  /** Read-only: the assistant is off (feature-ai) or the settings cannot be stored. */
  readOnly: Accessor<boolean>;
  /** The Prometheus: whether a secret call runs, the last test. */
  metricsBusy: Accessor<boolean>;
  metricsCheck: Accessor<MetricsCheckState | null>;
  /** Stores the secret typed in `field` (read once, then cleared). */
  setMetricsSecret(field: KeyField): Promise<boolean>;
  deleteMetricsSecret(): Promise<boolean>;
  /** Tests the Prometheus as typed; a secret typed in `field` goes in this one request only. */
  checkMetrics(field?: KeyField | null): Promise<void>;
}

export function createAiAdminStore(api: AiAdminApi = realApi): AiAdminStore {
  const [view, setView] = createSignal<AdminAIView | null>(null);
  const [loadError, setLoadError] = createSignal<string | null>(null);
  const [form, setForm] = createSignal<FForm>(fromDoc(null));
  const [error, setError] = createSignal<string | null>(null);
  const [conflict, setConflict] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [keyBusy, setKeyBusy] = createSignal<string | null>(null);
  const [checks, setChecks] = createSignal<Record<string, CheckState>>({});
  const [metricsBusy, setMetricsBusy] = createSignal(false);
  const [metricsCheck, setMetricsCheck] = createSignal<MetricsCheckState | null>(null);

  const saved = createMemo(() => fromDoc(view()?.config));
  const dirty = createMemo(() => !sameForm(form(), saved()));
  const problems = createMemo(() => validate(form(), view()?.groups ?? []));
  const changes = createMemo(() => changeSummary(saved(), form()));

  /** Takes a view from the server as the new saved state and the new form. */
  function take(v: AdminAIView) {
    setView(v);
    setForm(fromDoc(v.config));
    setLoadError(null);
    setError(null);
    setConflict(false);
  }

  /** Takes only what is not part of the form (key states, usage), when the form has edits. */
  function takeAside(v: AdminAIView) {
    if (dirty()) setView({ ...v, config: view()!.config, source: view()!.source });
    else take(v);
  }

  async function reload() {
    try {
      take(await api.get());
    } catch (e) {
      if (!view()) setLoadError(aiErrorText(e));
      else setError(aiErrorText(e));
    }
  }

  let flash: (text: string, level?: FlashLevel) => void = () => undefined;

  async function run<T>(fn: () => Promise<T>): Promise<T | undefined> {
    setBusy(true);
    setError(null);
    setConflict(false);
    try {
      return await fn();
    } catch (e) {
      setError(aiErrorText(e));
      setConflict(e instanceof ApiError && e.code === "store_conflict");
      return undefined;
    } finally {
      setBusy(false);
    }
  }

  function liveCheck(input: DraftCheckInput): Promise<DraftCheckResult> {
    const k = input.field && input.field.value.trim() !== "" ? takeKey(input.field) : null;
    if (k && "problem" in k) return Promise.reject(new Error(`the key: ${k.problem}`));
    const tokens = parseCount(input.model.maxTokens) ?? 0;
    return api.checkDraft({ ...input.req, ...(k ? { apiKey: k.key } : {}), model: input.model.id.trim(), ...(input.model.effort ? { effort: input.model.effort } : {}), ...(tokens > 0 ? { maxTokens: tokens } : {}) });
  }

  const readOnly = () => !(view()?.enabled ?? false) || view()?.writable === false;

  return {
    view,
    loadError,
    form,
    edit(fn) {
      const prevMetrics = form().metrics;
      const next = fn(form());
      setError(null);
      setForm(next);
      if (JSON.stringify(prevMetrics) !== JSON.stringify(next.metrics)) {
        setMetricsCheck(null);
      }
    },
    dirty,
    problems,
    changes,
    discard() {
      setForm(saved());
      setError(null);
      setConflict(false);
      setMetricsCheck(null);
    },
    error,
    conflict,
    busy,
    readOnly,
    async save() {
      if (busy() || readOnly()) return false;
      const ps = problems();
      if (ps.length > 0) {
        setError(`${ps.length} ${ps.length === 1 ? "field needs" : "fields need"} a fix before this can be saved: ${ps[0]!.message}`);
        return false;
      }
      const v = await run(() => api.put(toDoc(form())));
      if (!v) return false;
      take(v);
      void api.refreshStatus?.().catch(() => undefined);
      return true;
    },
    async reset(resetKeys = false) {
      if (busy() || readOnly()) return false;
      const v = await run(() => api.reset(resetKeys));
      if (!v) return false;
      take(v);
      void api.refreshStatus?.().catch(() => undefined);
      return true;
    },
    reload,
    flashTo(fn) {
      flash = fn;
    },
    keyBusy,
    async setKey(provider, field) {
      if (keyBusy() || readOnly()) return false;
      if (!(view()?.config.providers ?? []).some((p) => p.id === provider)) {
        flash(`save the configuration first: the provider ${provider || "(no id)"} is not saved yet`, "warn");
        return false;
      }
      setKeyBusy(provider);
      try {
        const r = await sendKey(field, (key) => api.setKey(provider, key));
        if (r.problem) {
          flash(`key of ${provider}: ${r.problem}`, "warn");
          return false;
        }
        // The page says "saved" in the toast (it knows how the key was typed).
        try {
          takeAside(await api.get({ background: true }));
        } catch {
          // the key is saved; the state shows at the next reload
        }
        return true;
      } catch (e) {
        flash(`key of ${provider} not saved: ${aiErrorText(e)}`, "err");
        return false;
      } finally {
        setKeyBusy(null);
      }
    },
    async deleteKey(provider) {
      if (keyBusy() || readOnly()) return false;
      setKeyBusy(provider);
      try {
        await api.deleteKey(provider);
        // The page says "deleted" in the toast.
        try {
          takeAside(await api.get({ background: true }));
        } catch {
          // shows at the next reload
        }
        return true;
      } catch (e) {
        flash(`key of ${provider} not deleted: ${aiErrorText(e)}`, "err");
        return false;
      } finally {
        setKeyBusy(null);
      }
    },
    metricsBusy,
    metricsCheck,
    async setMetricsSecret(field) {
      if (metricsBusy() || readOnly()) return false;
      const saved = view()?.config.metrics?.prometheus;
      if (!saved || saved.authType === "none") {
        flash("save the configuration first: the Prometheus is not saved with authentication yet", "warn");
        return false;
      }
      setMetricsBusy(true);
      try {
        const r = await sendKey(field, (secret) => api.setMetricsSecret(secret));
        if (r.problem) {
          flash(`Prometheus secret: ${r.problem}`, "warn");
          return false;
        }
        flash("Prometheus secret saved: it is never shown again", "ok");
        try {
          takeAside(await api.get({ background: true }));
        } catch {
          // saved; the state shows at the next reload
        }
        return true;
      } catch (e) {
        flash(`Prometheus secret not saved: ${aiErrorText(e)}`, "err");
        return false;
      } finally {
        setMetricsBusy(false);
      }
    },
    async deleteMetricsSecret() {
      if (metricsBusy() || readOnly()) return false;
      setMetricsBusy(true);
      try {
        await api.deleteMetricsSecret();
        flash("Prometheus secret deleted", "ok");
        try {
          takeAside(await api.get({ background: true }));
        } catch {
          // shows at the next reload
        }
        return true;
      } catch (e) {
        flash(`Prometheus secret not deleted: ${aiErrorText(e)}`, "err");
        return false;
      } finally {
        setMetricsBusy(false);
      }
    },
    async checkMetrics(field) {
      const m = form().metrics;
      if (!m || metricsCheck()?.state === "running") return;
      const k = field && field.value.trim() !== "" ? takeKey(field) : null;
      if (k && "problem" in k) return void setMetricsCheck({ state: "err", error: `the secret: ${k.problem}` });
      setMetricsCheck({ state: "running" });
      try {
        const a = await api.checkMetrics({
          url: m.url.trim(),
          authType: m.authType,
          username: m.authType === "basic" ? m.username.trim() : "",
          caPEM: m.caPEM.trim(),
          insecureSkipTLSVerify: m.insecureSkipTLSVerify,
          timeout: m.timeout.trim() === "" ? "10s" : m.timeout.trim(),
          ...(k ? { secret: k.key } : {}),
        });
        setMetricsCheck(a.ok ? { state: "ok", ms: a.ms, version: a.version ?? "" } : { state: "err", error: a.error });
      } catch (e) {
        setMetricsCheck({ state: "err", error: aiErrorText(e) });
      }
    },
    listModels(req, field) {
      const k = field && field.value.trim() !== "" ? takeKey(field) : null;
      if (k && "problem" in k) return Promise.reject(new Error(`the key: ${k.problem}`));
      return api.models(k ? { ...req, apiKey: k.key } : req);
    },
    checks,
    checkDraft: liveCheck,
    async check(provider, model, draft) {
      const id = `${provider}/${model}`;
      const v = view();
      const known = v?.config.providers?.find((p) => p.id === provider)?.models?.some((m) => m.id === model);
      if (!known && !draft) return void setChecks((c) => ({ ...c, [id]: { state: "err", error: "this model is not saved: fill in the provider first" } }));
      if (checks()[id]?.state === "running") return;
      setChecks((c) => ({ ...c, [id]: { state: "running" } }));
      let r: CheckState;
      try {
        if (draft) {
          const a = await liveCheck(draft);
          r = a.ok ? { state: "ok", ms: a.latencyMs } : { state: "err", error: a.error };
        } else {
          const a = await api.check(provider, model);
          r = a.ok ? { state: "ok", ms: a.ms } : { state: "err", error: a.error };
        }
      } catch (e) {
        r = { state: "err", error: aiErrorText(e) };
      }
      setChecks((c) => ({ ...c, [id]: r }));
    },
  };
}
