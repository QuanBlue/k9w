// Draft state of the Routing section: the saved configuration of the cluster, the draft, the
// Form / YAML mode, Import / Export and the "test labels" probe. It is part of the panel's single
// Save / Discard.
//
// The draft lives in one of two shapes: a form (edited in Form mode; half-typed fields survive)
// or a YAML text with its bindings (edited in YAML mode). Switching the mode converts it, so
// changes are kept.

import { createMemo, createSignal } from "solid-js";
import { errorText } from "../../api";
import { withStepUp } from "../../auth/stepup";
import {
  configErrorOf,
  getAmConfig,
  putAmConfig,
  routeMissing,
  testAmConfig,
  type AmConfig,
  type Bindings,
  type ConfigError,
  type RouteTest,
} from "./amApi";
import { emptyForm, formToBindings, formToYaml, parseConfig, pruneBindings, type ConfigForm } from "./routing";

export type RoutingMode = "form" | "yaml";
export type RoutingState = "idle" | "loading" | "ready" | "unavailable" | "error";

/** The parts of the configuration a Helm lock can name. */
export type RoutingPart = "route" | "receivers" | "inhibit_rules" | "time_intervals" | "bindings";

function sortKeys(b: Bindings): Bindings {
  return Object.fromEntries(Object.keys(b).sort().map((k) => [k, b[k]!]));
}
export const sameBindings = (a: Bindings, b: Bindings): boolean => JSON.stringify(sortKeys(a)) === JSON.stringify(sortKeys(b));

export function createRoutingStore(cluster: () => string, flash: (msg: string, level?: "info" | "ok" | "warn" | "err") => void) {
  const [state, setState] = createSignal<RoutingState>("idle");
  const [loadErr, setLoadErr] = createSignal("");
  const [saved, setSaved] = createSignal<AmConfig | null>(null);
  const [draftForm, setDraftForm] = createSignal<ConfigForm | null>(null);
  const [draftYaml, setDraftYaml] = createSignal<string | null>(null);
  const [draftBindings, setDraftBindings] = createSignal<Bindings | null>(null);
  const [mode, setMode] = createSignal<RoutingMode>("form");
  const [saveErr, setSaveErr] = createSignal<ConfigError | null>(null);
  const [saving, setSaving] = createSignal(false);
  const [testLabels, setTestLabels] = createSignal<{ key: string; value: string }[]>([{ key: "alertname", value: "" }]);
  const [testResult, setTestResult] = createSignal<RouteTest | null>(null);
  const [testing, setTesting] = createSignal(false);
  let loading = false;
  let alive = true;

  /** What would be saved: the YAML and the bindings of the draft (or of the saved configuration). */
  const yamlText = (): string => {
    const f = draftForm();
    return f ? formToYaml(f) : (draftYaml() ?? saved()?.yaml ?? "");
  };
  const bindings = (): Bindings => {
    const f = draftForm();
    return f ? formToBindings(f) : (draftBindings() ?? saved()?.bindings ?? {});
  };

  const savedForm = createMemo((): ConfigForm => {
    const s = saved();
    if (!s) return emptyForm();
    const p = parseConfig(s.yaml, s.bindings);
    return p.ok ? p.form : emptyForm();
  });
  /** How the YAML of the draft parses (in YAML mode this is what the Form tab would show). */
  const parsed = createMemo(() => parseConfig(draftYaml() ?? saved()?.yaml ?? "", draftBindings() ?? saved()?.bindings ?? {}));

  /** The form to show: the draft form, else the parse of the YAML (empty while it does not parse). */
  const form = (): ConfigForm => {
    const f = draftForm();
    if (f) return f;
    const p = parsed();
    return p.ok ? p.form : emptyForm();
  };
  const parseError = (): { message: string; line?: number } | null => {
    if (draftForm()) return null;
    const p = parsed();
    return p.ok ? null : { message: p.error, line: p.line };
  };

  const dirty = (): boolean => {
    const s = saved();
    if (!s) return false;
    const f = draftForm();
    if (f) return formToYaml(f) !== formToYaml(savedForm()) || !sameBindings(formToBindings(f), formToBindings(savedForm()));
    const y = draftYaml();
    const b = draftBindings();
    return (y !== null && y !== s.yaml) || (b !== null && !sameBindings(b, s.bindings));
  };

  // ---- locks (Helm) ----
  const lockedList = () => saved()?.locked ?? [];
  const wholeLocked = () => {
    const s = saved();
    if (!s) return false;
    const l = lockedList();
    return l.includes("yaml") || l.includes("config") || (s.source === "helm" && l.length === 0);
  };
  const isLocked = (part: RoutingPart) => wholeLocked() || lockedList().includes(part);
  const anyLocked = () => wholeLocked() || lockedList().length > 0;
  /** YAML mode edits everything at once, so it is read-only when any part is locked. */
  const yamlLocked = () => anyLocked();

  async function load(force = false) {
    if (loading || (!force && (state() === "ready" || state() === "loading"))) return;
    loading = true;
    setState("loading");
    try {
      const c = await getAmConfig(cluster());
      if (!alive) return;
      setSaved({ ...c, yaml: c.yaml ?? "", bindings: c.bindings ?? {} });
      setState("ready");
      setLoadErr("");
    } catch (e) {
      if (!alive) return;
      if (routeMissing(e)) {
        setState("unavailable");
      } else {
        setState("error");
        setLoadErr(errorText(e));
      }
    } finally {
      loading = false;
    }
  }

  /** Converts a YAML draft into a form draft. False when the YAML does not parse. */
  function toForm(): boolean {
    if (draftForm()) return true;
    const p = parsed();
    if (!p.ok) return false;
    if (draftYaml() !== null || draftBindings() !== null) {
      setDraftForm(p.form);
      setDraftYaml(null);
      setDraftBindings(null);
    }
    return true;
  }

  /** Converts a form draft into a YAML draft. */
  function toYaml() {
    const f = draftForm();
    if (!f) return;
    setDraftYaml(formToYaml(f));
    setDraftBindings(formToBindings(f));
    setDraftForm(null);
  }

  /** Switching to the form needs a YAML text that parses; the changes are kept either way. */
  function switchMode(to: RoutingMode): boolean {
    if (to === mode()) return true;
    if (to === "form") {
      if (!toForm()) {
        flash("fix the YAML first: the form needs a configuration that parses", "warn");
        return false;
      }
    } else {
      toYaml();
    }
    setMode(to);
    return true;
  }

  function editYaml(text: string) {
    if (yamlLocked()) return;
    setDraftYaml(text);
    if (draftBindings() === null) setDraftBindings(bindings());
    setSaveErr(null);
  }

  /** Edits through the form. */
  function editForm(fn: (f: ConfigForm) => void) {
    const base = draftForm() ?? (parsed().ok ? (parsed() as { form: ConfigForm }).form : null);
    if (!base) return;
    const next = structuredClone(base);
    fn(next);
    setDraftForm(next);
    setDraftYaml(null);
    setDraftBindings(null);
    setSaveErr(null);
  }

  /** Imports an existing alertmanager.yml as the draft; the bindings of receivers that are gone are dropped. */
  function importYaml(text: string): boolean {
    if (yamlLocked()) {
      flash("the configuration is set by the deployment (Helm): change it there", "warn");
      return false;
    }
    const p = parseConfig(text, {});
    if (!p.ok) {
      flash(`cannot import: ${p.error}${p.line ? ` (line ${p.line})` : ""}`, "err");
      return false;
    }
    const keep = pruneBindings(text, bindings());
    setDraftForm(null);
    setDraftYaml(text);
    setDraftBindings(keep);
    if (mode() === "form") toForm();
    setSaveErr(null);
    flash("imported: review it, then Save", "ok");
    return true;
  }

  /** The YAML to download. */
  const exportText = () => yamlText();

  function discard() {
    setDraftForm(null);
    setDraftYaml(null);
    setDraftBindings(null);
    setSaveErr(null);
  }

  /** Saves the draft; the error text (with its line) on failure. */
  async function save(): Promise<string | null> {
    if (!dirty() || saving()) return null;
    const text = yamlText();
    const p = parseConfig(text, bindings());
    if (!p.ok) {
      setSaveErr({ message: p.error, line: p.line });
      return `the routing YAML does not parse: ${p.error}${p.line ? ` (line ${p.line})` : ""}`;
    }
    setSaving(true);
    try {
      const body = { yaml: text, bindings: pruneBindings(text, bindings()) };
      const out = await withStepUp(() => putAmConfig(cluster(), body));
      if (!alive) return null;
      const keep: AmConfig = { ...saved()!, yaml: body.yaml, bindings: body.bindings };
      setSaved(out && typeof out.yaml === "string" ? { ...keep, ...out, bindings: out.bindings ?? body.bindings } : keep);
      discard();
      setTestResult(null);
      return null;
    } catch (e) {
      const ce = configErrorOf(e);
      setSaveErr(ce);
      return `routing: ${ce.message}${ce.line ? ` (line ${ce.line})` : ""}`;
    } finally {
      if (alive) setSaving(false);
    }
  }

  async function runTest() {
    const labels: Record<string, string> = {};
    for (const { key, value } of testLabels()) if (key.trim()) labels[key.trim()] = value;
    if (Object.keys(labels).length === 0) return flash("add at least one label to test", "warn");
    setTesting(true);
    try {
      setTestResult(await testAmConfig(cluster(), labels));
    } catch (e) {
      setTestResult(null);
      flash(routeMissing(e) ? "testing labels is not available on this server" : `test failed: ${errorText(e)}`, "err");
    } finally {
      if (alive) setTesting(false);
    }
  }

  return {
    state,
    loadErr,
    saved,
    load,
    yamlText,
    bindings,
    form,
    parseError,
    mode,
    switchMode,
    editYaml,
    editForm,
    importYaml,
    exportText,
    dirty,
    discard,
    save,
    saving,
    saveErr,
    isLocked,
    anyLocked,
    wholeLocked,
    yamlLocked,
    testLabels,
    setTestLabels,
    testResult,
    testing,
    runTest,
    dispose: () => {
      alive = false;
    },
  };
}

export type RoutingStore = ReturnType<typeof createRoutingStore>;
