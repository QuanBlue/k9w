// The parts of :rightsizing besides its tables: the options dialog (headroom, horizon, machine
// size, target utilisation) and the projection page (the users now and by quarter, and what the
// totals of the report become). Part of the right-sizing chunk.

import { createEffect, createSignal, For, Index, on, onCleanup, onMount, Show, type JSX } from "solid-js";
import { errorText } from "../api";
import { ToolbarActions } from "../components/AdminBar";
import { Modal } from "../components/Dialogs";
import { Hints } from "../components/MenuBox";
import { Frame, Banner } from "../components/Frame";
import type { Period } from "../rightsizing";
import {
  EMPTY_OPTS,
  emptyProjection,
  getProjection,
  loadProjection,
  optsProblem,
  projectionBody,
  projectionCells,
  projectionProblem,
  PROJ_HEAD,
  saveProjection,
  type ProjectionResult,
  type ProjInput,
  type ReportParams,
  type SizingOpts,
} from "../sizing";

// ---- meta bar ----

export interface MetaItem {
  label: string;
  value: string;
}

/** Compact toolbar, meta line, and tab description above a :rightsizing table or the projection page. */
export function SizingBar(props: {
  meta: readonly MetaItem[];
  note: JSX.Element;
  action?: JSX.Element;
  tabs?: readonly { id: string; title: string }[];
  activeTab?: string;
  onTab?: (id: string) => void;
  onPeriod?: () => void;
  onGroup?: () => void;
  onOptions?: () => void;
  onRefresh?: () => void;
  onExport: () => void;
}): JSX.Element {
  const items = () => [
    ...(props.onPeriod ? [{ key: "p", label: "period", title: "Cycle period (p)", onClick: () => props.onPeriod!() }] : []),
    ...(props.onGroup ? [{ key: "v", label: "group", title: "Cycle grouping (v)", onClick: () => props.onGroup!() }] : []),
    ...(props.onOptions ? [{ key: "o", label: "options", title: "Report options (o)", onClick: () => props.onOptions!() }] : []),
    ...(props.onRefresh ? [{ key: "r", label: "refresh", title: "Read again (r)", onClick: () => props.onRefresh!() }] : []),
    { key: "x", label: "export", title: "Export the report: XLSX or CSV (x)", onClick: () => props.onExport() },
  ];
  return (
    <div class="rs-bar">
      <Show when={props.tabs?.length}>
        <div class="rs-tabs" role="tablist" aria-label="Right-sizing sections">
          <For each={props.tabs}>
            {(t) => (
              <button
                type="button"
                role="tab"
                tabindex="-1"
                aria-selected={t.id === props.activeTab}
                title={`${t.title} ([ / ] switches tabs)`}
                class="rs-tab"
                classList={{ "rs-tab-on": t.id === props.activeTab }}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => props.onTab?.(t.id)}
              >
                {t.title}
              </button>
            )}
          </For>
        </div>
      </Show>
      <div class="rs-bar-lead">
        <ToolbarActions label="Right-sizing actions" items={items()} />
        <Show when={props.meta.length}>
          <div class="rs-meta">
            <For each={props.meta}>
              {(item, i) => (
                <>
                  <Show when={i() > 0}>
                    <span class="rs-meta-sep" aria-hidden="true">
                      {" · "}
                    </span>
                  </Show>
                  <span class="rs-meta-item">
                    <span class="rs-meta-k">{item.label}</span> <span class="rs-meta-v">{item.value}</span>
                  </span>
                </>
              )}
            </For>
          </div>
        </Show>
        {props.action}
      </div>
      <p class="rs-desc">{props.note}</p>
    </div>
  );
}

// ---- options ----

const FIELDS: { key: keyof SizingOpts; label: string; hint: (p?: ReportParams) => string }[] = [
  { key: "headroom", label: "Headroom (%)", hint: (p) => (p ? `${p.headroomPercent}` : "20") },
  { key: "horizon", label: "Volume horizon (days)", hint: (p) => (p ? `${p.horizonDays}` : "90") },
  { key: "target", label: "Target utilisation (%)", hint: (p) => (p ? `${p.targetUtilisationPercent}` : "70") },
  { key: "vcpu", label: "Machine vCPU", hint: () => "none" },
  { key: "ramGiB", label: "Machine RAM (GiB)", hint: () => "none" },
];

/** The options of the report; an empty field means the default of the administrator (shown as the hint). */
export function OptionsDialog(props: { opts: SizingOpts; params?: ReportParams; onApply: (o: SizingOpts) => void; onCancel: () => void }): JSX.Element {
  const [o, setO] = createSignal<SizingOpts>({ ...props.opts });
  const problem = () => optsProblem(o());
  let first!: HTMLInputElement;
  onMount(() => {
    first.focus();
    first.select();
  });
  return (
    <Modal title="Report options" onCancel={props.onCancel} foot={<Hints items={[["tab", "next"], ["enter", "ok"], ["esc", "cancel"]]} />}>
      <form
        class="auth-form scale-form"
        onSubmit={(e) => {
          e.preventDefault();
          if (!problem()) props.onApply(o());
        }}
      >
        <For each={FIELDS}>
          {(f, i) => (
            <div class="scale-row">
              <label for={`rs-opt-${f.key}`} class="rs-opt-label">
                {f.label}:
              </label>
              <input
                ref={(el) => i() === 0 && (first = el)}
                id={`rs-opt-${f.key}`}
                class="scale-input"
                inputmode="decimal"
                autocomplete="off"
                placeholder={f.hint(props.params)}
                value={o()[f.key]}
                onInput={(e) => setO({ ...o(), [f.key]: e.currentTarget.value.trim() })}
              />
            </div>
          )}
        </For>
        <p class="acct-hint">Empty: the default of the administrator. A machine size (both fields) adds the workers needed.</p>
        <Show when={problem()}>
          <p class="auth-err" role="alert">
            {problem()}
          </p>
        </Show>
        <div class="row">
          <button type="submit" class="btn btn-save" disabled={!!problem()}>
            {"<OK>"}
          </button>
          <button type="button" class="btn btn-dim" onClick={() => setO({ ...EMPTY_OPTS })}>
            {"<Defaults>"}
          </button>
          <button type="button" class="btn btn-dim" onClick={() => props.onCancel()}>
            {"<Cancel>"}
          </button>
        </div>
      </form>
    </Modal>
  );
}

// ---- projection ----

export interface ProjectionApi {
  /** Puts the cursor in the first field. */
  edit(): void;
}

const DEBOUNCE_MS = 600;

/**
 * The projection: the users now and the users of each target (Q1...Q4, typed by the person), and the
 * totals of the report scaled to them, with the per-user ratios and the workers needed. The inputs
 * are kept in this browser, per cluster.
 */
export function ProjectionPage(props: {
  cluster: string;
  ns: string;
  period: Period;
  opts: SizingOpts;
  scope?: string;
  title: string;
  meta: readonly MetaItem[];
  tabs?: readonly { id: string; title: string }[];
  activeTab?: string;
  onTab?: (id: string) => void;
  onPeriod?: () => void;
  onOptions?: () => void;
  onExport: () => void;
  api: (a: ProjectionApi) => void;
  /** The result for the export, or null when there is none. */
  onResult: (r: { input: ProjInput; result: ProjectionResult } | null) => void;
}): JSX.Element {
  const [input, setInput] = createSignal<ProjInput>(loadProjection(props.cluster));
  const [result, setResult] = createSignal<ProjectionResult | null>(null);
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  let root!: HTMLDivElement;
  let firstField!: HTMLInputElement;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let latest = 0;
  props.api({ edit: () => firstField?.focus() });

  const patch = (f: (p: ProjInput) => ProjInput) => setInput(f(input()));
  const setTarget = (i: number, k: "label" | "users", v: string) => patch((p) => ({ ...p, targets: p.targets.map((t, j) => (j === i ? { ...t, [k]: v } : t)) }));
  const addTarget = () => patch((p) => (p.targets.length >= 24 ? p : { ...p, targets: [...p.targets, { label: `Q${p.targets.length + 1}`, users: "" }], perNamespace: p.perNamespace.map((n) => ({ ...n, users: [...n.users, ""] })) }));
  const delTarget = (i: number) => patch((p) => ({ ...p, targets: p.targets.filter((_, j) => j !== i), perNamespace: p.perNamespace.map((n) => ({ ...n, users: n.users.filter((_, j) => j !== i) })) }));
  const setNs = (i: number, k: "namespace" | "current", v: string) => patch((p) => ({ ...p, perNamespace: p.perNamespace.map((n, j) => (j === i ? { ...n, [k]: v } : n)) }));
  const setNsUsers = (i: number, t: number, v: string) => patch((p) => ({ ...p, perNamespace: p.perNamespace.map((n, j) => (j === i ? { ...n, users: n.users.map((u, k) => (k === t ? v : u)) } : n)) }));
  const addNs = () => patch((p) => (p.perNamespace.length >= 200 ? p : { ...p, perNamespace: [...p.perNamespace, { namespace: "", current: "", users: p.targets.map(() => "") }] }));
  const delNs = (i: number) => patch((p) => ({ ...p, perNamespace: p.perNamespace.filter((_, j) => j !== i) }));

  async function run() {
    const mine = ++latest;
    const p = input();
    const wanted = p.targets.some((t) => t.users.trim());
    if (!wanted) {
      setResult(null);
      setErr(null);
      props.onResult(null);
      return;
    }
    const problem = projectionProblem(p);
    if (problem) {
      setErr(problem);
      return;
    }
    setErr(null);
    setBusy(true);
    try {
      const r = await getProjection(projectionBody(p, props.ns, props.period, props.opts));
      if (mine !== latest) return;
      setResult(r);
      props.onResult({ input: p, result: r });
    } catch (e) {
      if (mine !== latest) return;
      setResult(null);
      props.onResult(null);
      setErr(`cannot calculate the projection: ${errorText(e)}`);
    } finally {
      if (mine === latest) setBusy(false);
    }
  }

  // The inputs are kept; the result is asked for a moment after the last key, and again when the period or the options change.
  createEffect(
    on(
      () => [JSON.stringify(input()), props.ns, props.period, JSON.stringify(props.opts)],
      () => {
        saveProjection(props.cluster, input());
        clearTimeout(timer);
        timer = setTimeout(() => void run(), DEBOUNCE_MS);
      },
    ),
  );
  onCleanup(() => {
    latest++;
    clearTimeout(timer);
    props.onResult(null);
  });
  onMount(() => root.focus({ preventScroll: true }));

  const cells = () => (result() ? projectionCells(Number(input().current) || 0, result()!) : []);
  const leave = (e: KeyboardEvent) => {
    if (e.key !== "Escape") return;
    e.preventDefault();
    e.stopPropagation();
    root.focus({ preventScroll: true });
  };
  const num = (value: string, set: (v: string) => void, label: string, ref?: (el: HTMLInputElement) => void) => (
    <input ref={ref} class="rs-in" inputmode="numeric" autocomplete="off" aria-label={label} value={value} onInput={(e) => set(e.currentTarget.value.trim())} onKeyDown={leave} />
  );

  return (
    <Frame title={{ name: props.title, scope: props.scope }}>
      {/* Single wrapper: toggling the error banner must not re-insert #main-grid and blur an active input. */}
      <div style={{ display: "contents" }}>
        <Show when={err()}>
          <Banner level="err">{err()}</Banner>
        </Show>
        <div class="tf-bar">
          <SizingBar
            meta={props.meta}
            tabs={props.tabs}
            activeTab={props.activeTab}
            onTab={props.onTab}
            onPeriod={props.onPeriod}
            onOptions={props.onOptions}
            onExport={props.onExport}
            note={
              <>
                The totals of the report scaled linearly to the users you type. Enter edits the first field, Tab moves on, Esc leaves a field; rows without users are left out.
                <Show when={busy()}> Calculating...</Show>
              </>
            }
          />
        </div>
        <div id="main-grid" ref={root} class="rs-proj" tabindex="0" role="group" aria-label="Projection">
        <div class="rs-proj-in">
          <label>
            Users now{" "}
            {num(input().current, (v) => patch((p) => ({ ...p, current: v })), "users now", (el) => (firstField = el))}
          </label>
        </div>
        <table class="rs-tbl" aria-label="Users by target">
          <thead>
            <tr>
              <th>TARGET</th>
              <th>USERS</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {/* Index: the row keeps its inputs (and the cursor) while the person types in them. */}
            <Index each={input().targets}>
              {(t, i) => (
                <tr>
                  <td>
                    <input class="rs-in rs-in-label" autocomplete="off" aria-label={`label of row ${i + 1}`} value={t().label} onInput={(e) => setTarget(i, "label", e.currentTarget.value)} onKeyDown={leave} />
                  </td>
                  <td>{num(t().users, (v) => setTarget(i, "users", v), `users of ${t().label || `row ${i + 1}`}`)}</td>
                  <td>
                    <button type="button" class="btn btn-danger" aria-label={`remove ${t().label || `row ${i + 1}`}`} onClick={() => delTarget(i)}>
                      {"<x>"}
                    </button>
                  </td>
                </tr>
              )}
            </Index>
          </tbody>
        </table>
        <div class="rs-proj-act">
          <button type="button" class="btn btn-dim" onClick={addTarget} disabled={input().targets.length >= 24}>
            {"<Add a row>"}
          </button>
          <button type="button" class="btn btn-dim" onClick={addNs}>
            {"<Add a namespace with its own users>"}
          </button>
          <button type="button" class="btn btn-danger" onClick={() => setInput(emptyProjection())}>
            {"<Clear>"}
          </button>
        </div>
        <Show when={input().perNamespace.length}>
          <table class="rs-tbl" aria-label="Users of namespaces that scale on their own">
            <thead>
              <tr>
                <th>NAMESPACE</th>
                <th>NOW</th>
                <Index each={input().targets}>{(t) => <th>{t().label}</th>}</Index>
                <th />
              </tr>
            </thead>
            <tbody>
              <Index each={input().perNamespace}>
                {(n, i) => (
                  <tr>
                    <td>
                      <input class="rs-in rs-in-label" autocomplete="off" aria-label="namespace" value={n().namespace} onInput={(e) => setNs(i, "namespace", e.currentTarget.value.trim())} onKeyDown={leave} />
                    </td>
                    <td>{num(n().current, (v) => setNs(i, "current", v), `${n().namespace || "namespace"}: users now`)}</td>
                    <Index each={input().targets}>{(t, k) => <td>{num(n().users[k] ?? "", (v) => setNsUsers(i, k, v), `${n().namespace || "namespace"}: users of ${t().label}`)}</td>}</Index>
                    <td>
                      <button type="button" class="btn btn-danger" aria-label={`remove ${n().namespace || "namespace"}`} onClick={() => delNs(i)}>
                        {"<x>"}
                      </button>
                    </td>
                  </tr>
                )}
              </Index>
            </tbody>
          </table>
        </Show>
        <Show when={cells().length}>
          <table class="rs-tbl rs-result" aria-label="Projection">
            <thead>
              <tr>
                <For each={PROJ_HEAD}>{(h) => <th>{h}</th>}</For>
              </tr>
            </thead>
            <tbody>
              <For each={cells()}>
                {(row) => (
                  <tr>
                    <For each={row}>{(c, i) => <td classList={{ num: i() > 0 }}>{c}</td>}</For>
                  </tr>
                )}
              </For>
            </tbody>
          </table>
          <p class="pf-bar">CPU in cores and memory and volumes in GiB, from the suggested totals (CPU/S, MEM/S, PVC AFTER); per-user figures are for one user at the target. Workers need the machine size (o).</p>
        </Show>
      </div>
      </div>
    </Frame>
  );
}
