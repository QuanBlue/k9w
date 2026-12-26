// :rightsizing (:rsz), the sizing report of the cluster in four tabs, switched by [ / ]: Workloads
// (requests and limits against real use, with suggestions to apply), Volumes (PVC), Nodes and
// Projection (the users now and by quarter). Digits 0-9 switch namespaces. Every tab but the last
// is a table (sort, filter, totals underneath, v groups by namespace or StorageClass); o sets the
// options, x exports XLSX or CSV, p cycles the period. Enter and u on a workload show the change
// a suggestion makes and apply it to every flagged container of the workload. Its own chunk.

import { batch, createEffect, createSignal, For, onCleanup, onMount, Show, untrack, type JSX } from "solid-js";
import { errorText, isSuperAdmin } from "../api";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { adminRoute } from "../admin";
import { presetClusterEdit } from "../clusters";
import { withStepUp } from "../auth/stepup";
import { currentCluster } from "../cluster";
import { ConfirmDialog } from "../components/Dialogs";
import { Picker } from "../components/Picker";
import { downloadBytes } from "../download";
import { favourites } from "../favs";
import type { Action, Binding } from "../keys";
import {
  applyBody,
  applyRightSize,
  changesOf,
  cpuText,
  DEFAULT_PERIOD,
  flaggedOf,
  memText,
  nextPeriod,
  periodText,
  type Period,
  resourceOf,
  RIGHTSIZING_RES,
  SIZING_COLS,
  sizingId,
  sizingRows,
  totalSaving,
  type SizingRow,
} from "../rightsizing";
import { ALL_NS, type Route } from "../router";
import {
  getSizingReport,
  GROUP_WL_COLS,
  groupsOf,
  groupText,
  loadOpts,
  nextGroup,
  NODE_COLS,
  nodeRows,
  nodesFoot,
  NUMERIC_COLS,
  nsRows,
  saveOpts,
  TABS,
  groupTitle,
  vmOf,
  volumeGroupRows,
  volumeRows,
  VOL_COLS,
  VOL_GROUP_COLS,
  volumesFoot,
  workersLine,
  workloadsFoot,
  type FullReport,
  type Group,
  type NodeSection,
  type ProjectionResult,
  type ProjInput,
  type PvcSection,
  type Section,
  type SizingOpts,
  type Tab,
  type Workers,
  type WorkloadsSection,
} from "../sizing";
import { setNumericCols } from "../table/sort";
import { createTableModel } from "../table/model";
import { disabledReason, isViewer, writeErrorText } from "../writes";
import { scopeOf, useEnv, wireNs } from "./env";
import { OptionsDialog, ProjectionPage, SizingBar, type MetaItem, type ProjectionApi } from "./SizingParts";
import { focusGrid, tableKeys, TableFrame } from "./TableView";
import { isPageHidden, onVisibilityChange } from "../viewLoad";

const REFRESH_MS = 120_000;

const RES = { group: "apps", resource: "deployments" };

/** What the tabs have read so far, for the options and period in force. */
interface Data {
  meta?: FullReport;
  workloads?: WorkloadsSection;
  pvcs?: PvcSection;
  nodes?: NodeSection;
  workers?: Workers;
}

const sectionOf = (t: Tab): Section | undefined => TABS.find((x) => x.id === t)?.section;

type Dlg = "options" | "export" | null;

export default function RightSizingView(props: { route: Route }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  const [tab, setTab] = createSignal<Tab>("workloads");
  const [group, setGroup] = createSignal<Group>("rows");
  const [period, setPeriod] = createSignal<Period>(DEFAULT_PERIOD);
  const [opts, setOpts] = createSignal<SizingOpts>(loadOpts());
  const [data, setData] = createSignal<Data>({});
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const err = () => problem()?.title ?? null;
  const [asking, setAsking] = createSignal<SizingRow[] | null>(null);
  const [dlg, setDlg] = createSignal<Dlg>(null);
  const [proj, setProj] = createSignal<{ input: ProjInput; result: ProjectionResult } | null>(null);
  let projApi: ProjectionApi | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let loadCtrl: AbortController | undefined;
  let alive = true;
  let latest = 0;
  // Changes with the period, the options and the namespace: an answer of an earlier one is dropped.
  let epoch = 0;
  let shape = "";
  const ns = () => wireNs(props.route.ns);
  const rows = () => data().workloads?.rows ?? [];

  /** The sections of the cluster as the report answers them, merged into what is shown. */
  function merge(d: Data, r: FullReport, secs: readonly Section[]): Data {
    return {
      meta: r,
      workloads: secs.includes("workloads") ? r.workloads : d.workloads,
      pvcs: secs.includes("pvcs") ? r.pvcs : d.pvcs,
      nodes: secs.includes("nodes") ? r.nodes : d.nodes,
      workers: r.workers ?? d.workers,
    };
  }

  /** Puts the rows of the tab and grouping on screen; a different shape starts a new table. */
  function show() {
    const t = tab();
    const g = group();
    if (t === "projection") return;
    const withNs = props.route.ns === ALL_NS && g === "rows" && t !== "nodes";
    const key = `${t}|${g}|${withNs}`;
    if (key !== shape) {
      shape = key;
      m.clear(withNs);
    }
    const d = data();
    let cols = SIZING_COLS;
    let list = null as ReturnType<typeof nodeRows> | null;
    if (t === "workloads" && d.workloads) {
      cols = g === "namespace" ? GROUP_WL_COLS : SIZING_COLS;
      list = g === "namespace" ? nsRows(d.workloads.byNamespace) : sizingRows(d.workloads.rows, d.workloads.minHours, !!d.workloads.noData);
    } else if (t === "volumes" && d.pvcs) {
      cols = g === "rows" ? VOL_COLS : VOL_GROUP_COLS;
      list = g === "rows" ? volumeRows(d.pvcs.rows) : volumeGroupRows(g === "namespace" ? d.pvcs.byNamespace : d.pvcs.byStorageClass);
    } else if (t === "nodes" && d.nodes) {
      cols = NODE_COLS;
      list = nodeRows(d.nodes.rows);
    }
    if (!list) return;
    batch(() => {
      m.apply({ id: "", t: "cols", cols });
      m.apply({ id: "", t: "rows", rows: list! });
    });
  }

  /** Reads the sections (those of the tab by default). background: a refresh of its own, not user activity. */
  async function load(background: boolean, secs?: readonly Section[]) {
    const s = sectionOf(tab());
    const want = secs ?? (s ? [s] : []);
    clearTimeout(timer);
    if (!want.length) return;
    loadCtrl?.abort();
    const ctrl = new AbortController();
    loadCtrl = ctrl;
    const mine = ++latest;
    const ep = epoch;
    try {
      const r = await getSizingReport(ns(), period(), opts(), want, { background, signal: ctrl.signal });
      if (!alive || ep !== epoch || ctrl.signal.aborted) return;
      setData((d) => merge(d, r, want));
      show();
      setProblem(null);
    } catch (e) {
      if (!alive || ep !== epoch || ctrl.signal.aborted || isAbortError(e)) return;
      setProblem(classifyApiError(e, { prefix: "cannot read the report: ", retrying: true }));
      if (m.loading()) m.apply({ id: "", t: "rows", rows: [] });
    } finally {
      if (loadCtrl === ctrl) loadCtrl = undefined;
    }
    if (mine === latest && alive && !isPageHidden()) timer = setTimeout(() => void load(true), REFRESH_MS);
  }

  /** What was read is stale (period, options): read the tab again. */
  function reset() {
    epoch++;
    setData({});
    setProblem(null);
    shape = "";
    void load(false);
  }

  createEffect(() => {
    // The namespace of the route: a new view is built for another one, but a link can change it.
    ns();
    untrack(reset);
  });
  onMount(() => {
    setNumericCols(NUMERIC_COLS);
    focusGrid();
  });
  const offVis = onVisibilityChange(() => {
    if (isPageHidden()) {
      clearTimeout(timer);
      loadCtrl?.abort();
    } else if (tab() !== "projection") {
      void load(true);
    }
  });
  onCleanup(() => {
    alive = false;
    loadCtrl?.abort();
    clearTimeout(timer);
    offVis();
    setNumericCols([]);
    m.dispose();
  });

  function gotoTab(t: Tab) {
    if (t === tab()) return;
    setTab(t);
    setGroup("rows");
    setProblem(null);
    if (t === "projection") {
      clearTimeout(timer);
      loadCtrl?.abort();
      return;
    }
    show();
    focusGrid();
    // Read again at once: what is there is shown first, and replaced as soon as the answer comes.
    void load(false);
  }

  const selected = () => {
    const row = m.selectedRow();
    return tab() === "workloads" && group() === "rows" ? row && rows().find((r) => sizingId(r) === row.uid) : undefined;
  };

  // Why this person cannot apply in namespace n, or null. The server and the
  // cluster's RBAC decide; this only spares a refusal.
  const refusal = (n: string) =>
    disabledReason("rightsize", RES, env.me.features) ?? (isViewer(env.me.access, n) ? "your role is read-only here: you can see suggestions but not apply them" : null);

  function ask(r: SizingRow) {
    const why = refusal(r.namespace);
    if (why) return env.flash(why, "warn");
    const flagged = flaggedOf(rows(), r);
    if (!flagged.length) return env.flash(data().workloads?.noData ? `${r.name}: no usage data, see the message above the table` : r.status === "collecting" ? `${r.name}: still collecting data` : `${r.name}: nothing to change`, "warn");
    setAsking(flagged);
  }

  function close() {
    setAsking(null);
    setDlg(null);
    if (tab() === "projection") {
      if (typeof document !== "undefined") document.getElementById("main-grid")?.focus({ preventScroll: true });
    } else focusGrid();
  }

  async function apply(list: SizingRow[]) {
    const r = list[0]!;
    close();
    try {
      await withStepUp(() => applyRightSize(r, applyBody(list)));
      env.flash(`applied the suggested resources to ${r.kind} ${r.namespace}/${r.name}`, "ok");
    } catch (e) {
      env.flash(writeErrorText("applying the suggestion", e), "err");
    }
    void load(false);
  }

  /** Enter: the workload's own page, where its pods roll after a change. */
  function open(r: SizingRow) {
    const res = env.reg.byGroupResource("apps", resourceOf(r.kind));
    if (!res) return;
    env.router.navigate({ ns: r.namespace, resource: res.urlName, name: r.name, view: "describe" }, { child: true });
  }

  function applyOpts(o: SizingOpts) {
    setOpts(o);
    saveOpts(o);
    close();
    reset();
  }

  /** The report as the export needs it: every section it names, read now if not yet. */
  async function exportNow(kind: "xlsx" | "csv-tab" | "csv-all") {
    close();
    const t = tab();
    const need: Section[] = kind === "csv-tab" ? (sectionOf(t) ? [sectionOf(t)!] : []) : ["workloads", "pvcs", "nodes"];
    const missing = need.filter((s) => !data()[s]);
    const ep = epoch;
    env.flash("preparing the export...", "info");
    try {
      if (missing.length) {
        const r = await getSizingReport(ns(), period(), opts(), missing);
        if (ep !== epoch) return;
        setData((d) => merge(d, r, missing));
      }
      const d = data();
      if (!d.meta) {
        // Only the projection tab: its numbers have no report of their own.
        if (kind === "csv-tab") return void env.flash(proj() ? "nothing to export without a report: open another tab first" : "the projection has no numbers yet: type the users first", "warn");
      }
      const mod = await import("../sizingExport");
      const meta = d.meta!;
      const built = mod.buildExport(
        kind,
        {
          cluster: currentCluster(),
          namespace: ns(),
          period: period(),
          opts: opts(),
          report: { ...meta, workloads: d.workloads, pvcs: d.pvcs, nodes: d.nodes, workers: d.workers },
          projection: proj() ?? undefined,
        },
        t,
      );
      if ("error" in built) return void env.flash(built.error, "warn");
      downloadBytes(built.name, built.mime, built.bytes);
      env.flash(`exported ${built.name}`);
    } catch (e) {
      env.flash(`cannot export: ${errorText(e)}`, "err");
    }
  }

  const openExport = () => setDlg("export");
  function cyclePeriod() {
    const next = nextPeriod(period(), data().meta?.periods);
    if (next.skipped.length) env.flash(`${next.skipped.join(" and ")} need${next.skipped.length > 1 ? "" : "s"} a Prometheus`, "info");
    setPeriod(next.period);
    reset();
  }
  function cycleGroup() {
    if (groupsOf(tab()).length < 2) return env.flash("nothing to group here", "info");
    setGroup(nextGroup(tab(), group()));
    show();
    env.flash(groupText(group()) ? `grouped ${groupText(group())}` : "every row");
  }

  function act(b: Binding, e: KeyboardEvent) {
    // A dialog on top (the export list, the options) owns the keys.
    if (dlg()) return;
    const onProj = tab() === "projection";
    if (onProj) {
      if (b.action === "escape") return env.back();
      if (b.action === "select") return projApi?.edit();
      const el = typeof document !== "undefined" ? document.getElementById("main-grid") : null;
      if (el) {
        if (b.action === "down") return void el.scrollBy?.({ top: 48 });
        if (b.action === "up") return void el.scrollBy?.({ top: -48 });
        if (b.action === "pageDown") return void el.scrollBy?.({ top: el.clientHeight * 0.9 });
        if (b.action === "pageUp") return void el.scrollBy?.({ top: -el.clientHeight * 0.9 });
        if (b.action === "top") return void el.scrollTo?.({ top: 0 });
        if (b.action === "bottom") return void el.scrollTo?.({ top: el.scrollHeight });
      }
    } else if (tableKeys(env, m, b)) return;
    switch (b.action) {
      case "rsRefresh":
        return void (onProj ? env.flash("the projection updates as you type", "info") : load(false));
      case "rsTab": {
        const i = Math.max(0, TABS.findIndex((x) => x.id === tab()));
        const delta = e.key === "[" ? -1 : 1;
        return gotoTab(TABS[(i + delta + TABS.length) % TABS.length]!.id);
      }
      case "nsFav": {
        const favs = favourites();
        const i = Number(e.key);
        const target = favs[i];
        if (target === undefined) return void env.flash(`no namespace on <${i}>`, "warn");
        env.router.navigate({ ns: target === "" ? ALL_NS : target, resource: RIGHTSIZING_RES });
        return;
      }
      case "rsGroup":
        return cycleGroup();
      case "rsOptions":
        return setDlg("options");
      case "rsExport":
        return openExport();
      case "rsPeriod":
        return cyclePeriod();
    }
    const r = selected();
    if (!r) return;
    if (b.action === "rightsize" || b.action === "select") ask(r);
    if (b.action === "describe") open(r);
  }

  createEffect(() => {
    const t = tab();
    const hidden: Action[] = [];
    if (disabledReason("rightsize", RES, env.me.features)) hidden.push("rightsize");
    if (t !== "workloads") hidden.push("rightsize", "describe");
    if (groupsOf(t).length < 2) hidden.push("rsGroup");
    env.setView({
      ctxs: ["global", "nav", "table", "nsKeys", "rightsizing"],
      labels: t === "workloads" ? { select: "Review" } : t === "projection" ? { select: "Edit" } : undefined,
      helpTitle: "Right-sizing",
      act,
      filter: t === "projection" ? undefined : { value: m.filter, set: m.setFilter, label: "Filter" },
      hidden,
      selection: () => {
        const r = selected();
        return r && { ns: r.namespace, name: r.name };
      },
    });
  });

  const meta = () => data().meta;
  const metaItems = (): MetaItem[] => {
    const d = data();
    const o = opts();
    const t = tab();
    const w = d.workloads;
    const when = t === "workloads" && w?.available && !w.noData ? periodText({ period: period(), coveredHours: w.coveredHours }) : period();
    const head = d.meta ? `${d.meta.params.headroomPercent}%` : o.headroom ? `${o.headroom}%` : "";
    const grp = groupText(group());
    const horizon = t === "volumes" && d.pvcs?.available ? `${d.pvcs.horizonDays}d` : "";
    const src = d.meta?.source && d.meta.source !== "none" ? d.meta.source : "";
    const t0 = t === "workloads" && w?.available ? totalSaving(w.rows) : { cpu: 0, mem: 0 };
    const saving = t0.cpu > 0 || t0.mem > 0 ? `${cpuText(t0.cpu)} CPU, ${memText(t0.mem)}` : "";
    const items: MetaItem[] = [{ label: "period", value: when }];
    if (head) items.push({ label: "headroom", value: head });
    if (grp) items.push({ label: "group", value: grp });
    if (horizon) items.push({ label: "horizon", value: horizon });
    if (src) items.push({ label: "source", value: src });
    if (saving) items.push({ label: "saving", value: saving });
    return items;
  };

  /** What the section could not give, as the API says it ("needs Prometheus: ..."). */
  const unavailable = () => {
    const d = data();
    const t = tab();
    const s = t === "workloads" ? d.workloads : t === "volumes" ? d.pvcs : t === "nodes" ? d.nodes : undefined;
    return s && !s.available ? (s.message ?? "not available for this cluster") : null;
  };
  const tableErr = () => err() ?? (unavailable() && !m.total() ? unavailable() : null);
  const notice = () => {
    const d = data();
    const t = tab();
    const parts = [...(d.meta?.errors ?? [])];
    if (t === "workloads" && d.workloads?.noData) parts.push(d.workloads.noData);
    if (t === "volumes" && d.pvcs?.noData) parts.push(d.pvcs.noData);
    if (t === "workloads" && d.workloads?.truncated) parts.push("the list is cut short: choose a namespace to see all of it");
    if (t === "volumes" && d.pvcs) {
      if (d.pvcs.truncated) parts.push("the list of volumes is cut short: choose a namespace to see all of it");
      if (d.pvcs.listError) parts.push(d.pvcs.listError);
      if (!d.pvcs.available && d.pvcs.rows.length && d.pvcs.message) parts.push(d.pvcs.message);
    }
    if (t === "nodes" && d.nodes) {
      if (d.nodes.truncated) parts.push("the list of nodes is cut short");
      if (!d.nodes.podsKnown && d.nodes.podsMessage) parts.push(d.nodes.podsMessage);
      if (!d.nodes.usageAvailable && d.nodes.usageMessage) parts.push(d.nodes.usageMessage);
    }
    return parts.length ? parts.join("; ") : null;
  };

  const foot = () => {
    const d = data();
    const t = tab();
    const lines: string[] = [];
    if (t === "workloads" && d.workloads?.available) lines.push(workloadsFoot(d.workloads.total, !!d.workloads.noData));
    if (t === "volumes" && d.pvcs) lines.push(volumesFoot(d.pvcs.total));
    if (t === "nodes" && d.nodes?.available) lines.push(nodesFoot(d.nodes), workersLine(d.workers, vmOf(opts())));
    return lines.filter(Boolean);
  };

  const bar = () =>
    ({
      workloads: "p95 and peak of use against requests and limits; /W is what all replicas would free.",
      volumes: "SIZE is the capacity now, AFTER the suggested size ((used + growth x horizon) x (1 + headroom), rounded up); GiB.",
      nodes: "Cores and GiB; CPU/R and MEM/R are the requests of the pods on the node, /L the limits, /P the p95 of use, /X its peak.",
      projection: "",
    })[tab()];

  const exportItems = () => [
    { value: "xlsx", label: "XLSX workbook", note: "a sheet per section" },
    { value: "csv-tab", label: "CSV of this tab" },
    { value: "csv-all", label: "CSV of every section", note: "a zip" },
  ];

  const clusterAction = (): JSX.Element | undefined => {
    if (!isSuperAdmin(env.me) || !env.router?.navigate) return undefined;
    const msg = `${tableErr() ?? ""} ${notice() ?? ""}`.toLowerCase();
    const needsProm = msg.includes("prometheus") || msg.includes("metrics source");
    const isOff = msg.includes("disabled");
    if (!needsProm && !isOff) return undefined;
    const targetTab = isOff ? "rightsizing" : "metrics";
    return (
      <button
        type="button"
        class="btn banner-jump"
        onClick={() => {
          presetClusterEdit({ clusterId: currentCluster(), tab: targetTab });
          env.router.navigate(adminRoute("clusters"));
        }}
      >
        {isOff ? "Enable Right-sizing →" : "Configure Metrics source →"}
      </button>
    );
  };

  return (
    <>
      <Show
        when={tab() === "projection"}
        fallback={
          <TableFrame
            m={m}
            title="Right-sizing"
            scope={scopeOf(props.route.ns)}
            titleScope={[scopeOf(props.route.ns) === "all" ? "" : scopeOf(props.route.ns), groupTitle(tab(), group())].filter(Boolean).join(" · ")}
            namespaced={tab() !== "nodes"}
            label={`Right-sizing: ${TABS.find((x) => x.id === tab())?.title}`}
            error={tableErr()}
            problem={problem()}
            onRetry={() => void load(false)}
            retryKey
            notice={notice()}
            onActivate={() => act({ action: "select" } as Binding, {} as KeyboardEvent)}
            bar={
              <SizingBar
                meta={metaItems()}
                note={bar()}
                action={clusterAction()}
                tabs={TABS}
                activeTab={tab()}
                onTab={(id) => gotoTab(id as Tab)}
                onPeriod={cyclePeriod}
                onGroup={groupsOf(tab()).length >= 2 ? cycleGroup : undefined}
                onOptions={() => setDlg("options")}
                onRefresh={() => void load(false)}
                onExport={openExport}
              />
            }
            foot={
              <Show when={foot().length}>
                <div class="rs-foot">
                  <For each={foot()}>{(l) => <p>{l}</p>}</For>
                </div>
              </Show>
            }
          />
        }
      >
        <ProjectionPage
          cluster={currentCluster()}
          ns={ns()}
          period={period()}
          opts={opts()}
          scope={scopeOf(props.route.ns)}
          title="Right-sizing"
          meta={metaItems()}
          tabs={TABS}
          activeTab={tab()}
          onTab={(id) => gotoTab(id as Tab)}
          onPeriod={cyclePeriod}
          onOptions={() => setDlg("options")}
          onExport={openExport}
          api={(a) => (projApi = a)}
          onResult={setProj}
        />
      </Show>
      <Show when={asking()} keyed>
        {(list) => (
          <ConfirmDialog
            title="Apply suggested resources"
            confirmLabel="Apply"
            message={
              <>
                <p>
                  Change {list[0]!.kind} {list[0]!.namespace}/{list[0]!.name}?
                </p>
                <p>Applying restarts the pods of this workload (rolling update) and may change their QoS class.</p>
                <pre class="rs-diff">
                  <For each={list}>
                    {(r) => (
                      <>
                        {`${r.container}\n`}
                        <For each={changesOf(r)}>{(c) => `  ${c.field}: ${c.from} -> ${c.to}\n`}</For>
                      </>
                    )}
                  </For>
                </pre>
              </>
            }
            onCancel={close}
            onConfirm={() => void apply(list)}
          />
        )}
      </Show>
      <Show when={dlg() === "options"}>
        <OptionsDialog opts={opts()} params={meta()?.params} onApply={applyOpts} onCancel={close} />
      </Show>
      <Show when={dlg() === "export"}>
        {/* data-modal: the keys of the app (tabs, rows) leave the list alone while it is open. */}
        <div data-modal="" style={{ display: "contents" }}>
          <Picker title="Export" items={exportItems()} onPick={(v) => void exportNow(v as "xlsx" | "csv-tab" | "csv-all")} onCancel={close} />
        </div>
      </Show>
    </>
  );
}

