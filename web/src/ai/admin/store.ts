// State of the AI section: the page as the server reports it, the form being edited, the
// save (one PUT of the whole document, with step-up), the immediate key calls and the
// model checks. Created once per console (kept while the admin moves between sections), so
// edits survive. No key is ever stored here: the key calls take the input element, read it
// when they start and clear it when they end (keyinput.ts).

import { createMemo, createSignal, type Accessor } from "solid-js";
import { ApiError } from "../../api";
import { checkModel, deleteAiConfig, deleteSharedKey, getAdminAi, listModels, putAiConfig, putSharedKey, type ListedModel, type ModelsRequest } from "../adminApi";
import { sendKey, takeKey, type KeyField } from "../keyinput";
import { aiErrorText, changeSummary, fromDoc, sameForm, toDoc, validate, type AdminAIView, type CheckResult, type FForm, type Problem } from "./form";

/** Everything the store asks of the server; tests give fakes. */
export interface AiAdminApi {
  get(o?: { background?: boolean }): Promise<AdminAIView>;
  put(doc: ReturnType<typeof toDoc>): Promise<AdminAIView>;
  reset(): Promise<AdminAIView>;
  setKey(provider: string, key: string): Promise<unknown>;
  deleteKey(provider: string): Promise<unknown>;
  check(provider: string, model: string): Promise<CheckResult>;
  models(req: ModelsRequest): Promise<ListedModel[]>;
}

export const realApi: AiAdminApi = { get: getAdminAi, put: putAiConfig, reset: deleteAiConfig, setKey: putSharedKey, deleteKey: deleteSharedKey, check: checkModel, models: listModels };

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
  reset(): Promise<boolean>;
  reload(): Promise<void>;
  /** Messages of the key calls, by provider id. */
  keyNote: Accessor<Record<string, string>>;
  keyBusy: Accessor<string | null>;
  setKey(provider: string, field: KeyField): Promise<boolean>;
  deleteKey(provider: string): Promise<boolean>;
  checks: Accessor<Record<string, CheckState>>;
  check(provider: string, model: string): Promise<void>;
  /**
   * Lists the models of a provider that may not be saved yet. A key typed in `field` goes in
   * this one request only (the field is left as it is, and nothing keeps the key).
   */
  listModels(req: Omit<ModelsRequest, "apiKey">, field?: KeyField | null): Promise<ListedModel[]>;
  /** Read-only: the assistant is off (feature-ai) or the settings cannot be stored. */
  readOnly: Accessor<boolean>;
}

export function createAiAdminStore(api: AiAdminApi = realApi): AiAdminStore {
  const [view, setView] = createSignal<AdminAIView | null>(null);
  const [loadError, setLoadError] = createSignal<string | null>(null);
  const [form, setForm] = createSignal<FForm>(fromDoc(null));
  const [error, setError] = createSignal<string | null>(null);
  const [conflict, setConflict] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [keyNote, setKeyNote] = createSignal<Record<string, string>>({});
  const [keyBusy, setKeyBusy] = createSignal<string | null>(null);
  const [checks, setChecks] = createSignal<Record<string, CheckState>>({});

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

  const note = (provider: string, text: string) => setKeyNote((n) => ({ ...n, [provider]: text }));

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

  const readOnly = () => !(view()?.enabled ?? false) || view()?.writable === false;

  return {
    view,
    loadError,
    form,
    edit(fn) {
      setError(null);
      setForm((f) => fn(f));
    },
    dirty,
    problems,
    changes,
    discard() {
      setForm(saved());
      setError(null);
      setConflict(false);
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
      return true;
    },
    async reset() {
      if (busy() || readOnly()) return false;
      const v = await run(() => api.reset());
      if (!v) return false;
      take(v);
      return true;
    },
    reload,
    keyNote,
    keyBusy,
    async setKey(provider, field) {
      if (keyBusy() || readOnly()) return false;
      if (!(view()?.config.providers ?? []).some((p) => p.id === provider)) {
        note(provider, "save the configuration first: this provider is not saved yet");
        return false;
      }
      setKeyBusy(provider);
      note(provider, "");
      try {
        const r = await sendKey(field, (key) => api.setKey(provider, key));
        if (r.problem) {
          note(provider, r.problem);
          return false;
        }
        note(provider, "key saved");
        try {
          takeAside(await api.get({ background: true }));
        } catch {
          // the key is saved; the state shows at the next reload
        }
        return true;
      } catch (e) {
        note(provider, aiErrorText(e));
        return false;
      } finally {
        setKeyBusy(null);
      }
    },
    async deleteKey(provider) {
      if (keyBusy() || readOnly()) return false;
      setKeyBusy(provider);
      note(provider, "");
      try {
        await api.deleteKey(provider);
        note(provider, "key deleted");
        try {
          takeAside(await api.get({ background: true }));
        } catch {
          // shows at the next reload
        }
        return true;
      } catch (e) {
        note(provider, aiErrorText(e));
        return false;
      } finally {
        setKeyBusy(null);
      }
    },
    listModels(req, field) {
      const k = field && field.value.trim() !== "" ? takeKey(field) : null;
      if (k && "problem" in k) return Promise.reject(new Error(`the key: ${k.problem}`));
      return api.models(k ? { ...req, apiKey: k.key } : req);
    },
    checks,
    async check(provider, model) {
      const id = `${provider}/${model}`;
      const v = view();
      const known = v?.config.providers?.find((p) => p.id === provider)?.models?.some((m) => m.id === model);
      if (!known) return void setChecks((c) => ({ ...c, [id]: { state: "err", error: "save the configuration first: the check uses the saved model" } }));
      if (checks()[id]?.state === "running") return;
      setChecks((c) => ({ ...c, [id]: { state: "running" } }));
      let r: CheckState;
      try {
        const a = await api.check(provider, model);
        r = a.ok ? { state: "ok", ms: a.ms } : { state: "err", error: a.error };
      } catch (e) {
        r = { state: "err", error: aiErrorText(e) };
      }
      setChecks((c) => ({ ...c, [id]: r }));
    },
  };
}
