// :security, the cluster security check view.
// Header with last/next scan and Scan button (canScan + 2FA step-up), severity counts,
// explicit "Not checked" gaps notice, category tabs (All / Endpoints / Images / Settings /
// Access / Accepted / Resolved), worst-first filterable/sortable table, and detail panel.
// Its own lazy-loaded chunk.

import "./security.css";
import { batch, createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { getAiInfo } from "../ai/api";
import { assistantOn } from "../ai/visibility";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { withStepUp } from "../auth/stepup";
import { Modal } from "../components/Dialogs";
import { Picker } from "../components/Picker";
import { downloadBytes } from "../download";
import { withRetryCtx, type Action, type Binding } from "../keys";
import {
  acceptSecurityFinding,
  buildGroupedRows,
  buildSecurityRows,
  categoryLabel,
  emptySecurityText,
  endSecurityAcceptance,
  findingRowState,
  findingRef,
  findingsForTab,
  formatCheckedSummary,
  formatDuration,
  formatObjectRef,
  formatTimestamp,
  getSecurityReport,
  GROUP_PREFIX,
  groupFindings,
  groupKey,
  nextSeverityFilter,
  routeForObjectRef,
  safeText,
  SCAN_STEPS,
  scanProgress,
  SECURITY_COLS,
  SECURITY_TABS,
  SEVERITIES,
  severityBadge,
  severityClass,
  severityCounts,
  tabCounts,
  triggerSecurityScan,
  type Finding,
  type ObjectRef,
  type SecurityReport,
  type SecurityTab,
  type Severity,
} from "../security";
import { lastMembers } from "../groups";
import type { SecurityExportKind } from "../securityExport";
import type { ReportAnalysis } from "../securityReportAnalysis";
import { createTableModel } from "../table/model";
import { isPageHidden, onVisibilityChange } from "../viewLoad";
import { writeErrorText } from "../writes";
import { useEnv } from "./env";
import { SecurityAcceptDialog } from "./SecurityAcceptDialog";
import { SecurityDetail } from "./SecurityDetail";
import { focusGrid, TableFrame, tableKeys } from "./TableView";

const REFRESH_MS = 60_000;
const RUNNING_POLL_MS = 2_000;
const EXPORT_ITEMS = [
  { value: "html", label: "HTML", note: "(.html)" },
  { value: "docx", label: "Word", note: "(.docx)" },
];

export default function SecurityView(): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  const [report, setReport] = createSignal<SecurityReport | null>(null);
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const [tab, setTab] = createSignal<SecurityTab>("all");
  const [sevFilter, setSevFilter] = createSignal<Severity | "">("");
  const [scanning, setScanning] = createSignal(false);
  const [showGaps, setShowGaps] = createSignal(false);
  const [exportOpen, setExportOpen] = createSignal(false);
  const [includeAnalysis, setIncludeAnalysis] = createSignal(false);
  const [analysisDisabled, setAnalysisDisabled] = createSignal("Checking assistant availability…");
  const [analysisProgress, setAnalysisProgress] = createSignal<{ done: number; total: number }>();
  const [analysisElapsed, setAnalysisElapsed] = createSignal(0);
  let analysisRequest: AbortController | undefined;
  // The problems whose findings are shown under their row.
  const [expanded, setExpanded] = createSignal<ReadonlySet<string>>(new Set<string>());
  const [detailId, setDetailId] = createSignal<string | null>(null);
  const [accepting, setAccepting] = createSignal<Finding | null>(null);
  const [acceptBusy, setAcceptBusy] = createSignal(false);
  const [acceptErr, setAcceptErr] = createSignal<string | null>(null);

  let timer: ReturnType<typeof setTimeout> | undefined;
  let ctrl: AbortController | undefined;
  let alive = true;
  let latest = 0;

  const aiOn = () => assistantOn(env.me);
  const canScan = () => !!report()?.canScan;
  const canEdit = () => !env.me.features.readOnly;
  const canExport = () => !!report() && report()!.state !== "never";
  const hasFindings = createMemo(() => !!report()?.findings?.length);

  const listed = createMemo(() => findingsForTab(report(), tab(), sevFilter()));
  const groups = createMemo(() => groupFindings(listed()));
  const counts = createMemo(() => severityCounts(report()?.findings));
  const tCounts = createMemo(() => tabCounts(report()));

  const findingById = createMemo(() => {
    const map = new Map<string, { finding: Finding; resolved: boolean }>();
    const r = report();
    if (!r) return map;
    for (const f of r.findings ?? []) map.set(f.id, { finding: f, resolved: false });
    for (const f of r.resolved ?? []) {
      if (!map.has(f.id)) map.set(f.id, { finding: f, resolved: true });
    }
    return map;
  });

  // Every read of the report builds new objects: a finding that did not change must not count as
  // new, or the open box is drawn again on each poll of a running scan.
  const detailEntry = createMemo(
    () => {
      const id = detailId();
      return id ? findingById().get(id) ?? null : null;
    },
    undefined,
    { equals: (a, b) => JSON.stringify(a) === JSON.stringify(b) },
  );

  let hasCols = false;
  let onScreen = new Set<string>();

  function renderRows() {
    // A filter searches every finding, not only the objects a group row names.
    const rows = m.filter() ? buildSecurityRows(listed()) : buildGroupedRows(listed(), expanded());
    const next = new Set(rows.map((r) => r.uid));
    const gone = [...onScreen].filter((uid) => !next.has(uid));
    batch(() => {
      // The columns once: sending them again empties the table, and the rows already drawn would
      // keep showing what they showed before.
      if (!hasCols) m.apply({ id: "", t: "cols", cols: SECURITY_COLS });
      if (gone.length) m.apply({ id: "", t: "diff", del: gone });
      m.apply({ id: "", t: "rows", rows });
    });
    hasCols = true;
    onScreen = next;
  }

  createEffect(() => {
    // Re-render table rows when report, tab, or severity filter changes.
    if (!report()) return;
    renderRows();
  });

  async function load(background: boolean) {
    const mine = ++latest;
    clearTimeout(timer);
    ctrl?.abort();
    const c = new AbortController();
    ctrl = c;
    try {
      const r = await getSecurityReport({ background, signal: c.signal });
      if (!alive || mine !== latest || c.signal.aborted) return;
      if (report()?.state === "running" && r.state === "ok") env.flash(`security scan finished: ${(r.findings ?? []).length} findings`, "ok");
      setReport(r);
      setProblem(null);
      if (alive && mine === latest && !isPageHidden()) {
        timer = setTimeout(() => void load(true), r.state === "running" ? RUNNING_POLL_MS : REFRESH_MS);
      }
    } catch (e) {
      if (!alive || mine !== latest || c.signal.aborted || isAbortError(e)) return;
      setProblem(classifyApiError(e, { prefix: "cannot read security check: ", retrying: true }));
      if (m.loading()) m.apply({ id: "", t: "rows", rows: [] });
    } finally {
      if (ctrl === c) ctrl = undefined;
    }
  }

  m.clear(false);
  const offVis = onVisibilityChange(() => {
    if (isPageHidden()) {
      clearTimeout(timer);
      ctrl?.abort();
    } else {
      void load(true);
    }
  });
  onMount(() => {
    void load(false);
    focusGrid();
  });
  onCleanup(() => {
    alive = false;
    ctrl?.abort();
    analysisRequest?.abort();
    clearTimeout(timer);
    offVis();
    m.dispose();
  });

  const selectedEntry = (): { finding: Finding; resolved: boolean } | undefined => {
    const row = m.selectedRow();
    return row ? findingById().get(row.uid) : undefined;
  };
  /** The finding of a row, or the first one of its group. */
  const rowEntry = (key: string) => {
    if (!key.startsWith(GROUP_PREFIX)) return findingById().get(key);
    const first = groups().get(key)?.[0];
    return first ? findingById().get(first.id) : undefined;
  };

  /** Opens or closes the findings under a problem's row; without `open`, the other of the two. */
  function toggleGroup(key: string, open = !expanded().has(key)) {
    const next = new Set(expanded());
    if (open) next.add(key);
    else next.delete(key);
    setExpanded(next);
    focusGrid();
  }

  /** The expanded problem the cursor is on or inside, when the table is a tree. */
  const openUnderCursor = (): string | undefined => {
    const row = m.selectedRow();
    const key = row?.parent ?? row?.uid;
    return !m.filter() && key && expanded().has(key) ? key : undefined;
  };

  function openDetail(f: Finding) {
    setDetailId(f.id);
  }

  function closeDetail() {
    setDetailId(null);
    focusGrid();
  }

  function openObject(ref: ObjectRef) {
    const route = routeForObjectRef(ref, env.reg, "describe");
    if (!route) return env.flash(`cannot open ${formatObjectRef(ref)} in k9w`, "warn");
    setDetailId(null);
    env.router.navigate(route, { child: true });
  }

  function editObject(ref: ObjectRef) {
    if (!canEdit()) return env.flash("editing is disabled in read-only mode", "warn");
    const route = routeForObjectRef(ref, env.reg, "edit");
    if (!route) return env.flash(`cannot edit ${formatObjectRef(ref)} in k9w`, "warn");
    setDetailId(null);
    env.router.navigate(route, { child: true });
  }

  async function runScan() {
    if (!canScan()) return env.flash("only a super-admin can start a security scan", "warn");
    if (scanning() || report()?.state === "running") return env.flash("a security scan is already running", "info");
    setScanning(true);
    try {
      await withStepUp(() => triggerSecurityScan());
      env.flash("security scan started", "ok");
      void load(false);
    } catch (e) {
      env.flash(writeErrorText("starting the security scan", e), "err");
    } finally {
      setScanning(false);
    }
  }

  function openAcceptDialog(f: Finding) {
    if (!canScan()) return env.flash("only a super-admin can accept a risk", "warn");
    setAcceptErr(null);
    setAccepting(f);
  }

  async function submitAccept(f: Finding, reason: string, days: number) {
    setAcceptBusy(true);
    setAcceptErr(null);
    try {
      await withStepUp(() => acceptSecurityFinding(f.id, { reason, days }));
      setAccepting(null);
      env.flash(`accepted risk for ${days} ${days === 1 ? "day" : "days"}`, "ok");
      await load(false);
      focusGrid();
    } catch (e) {
      const msg = writeErrorText("accepting the risk", e);
      setAcceptErr(msg);
      env.flash(msg, "err");
    } finally {
      setAcceptBusy(false);
    }
  }

  async function doEndAcceptance(f: Finding) {
    if (!canScan()) return env.flash("only a super-admin can end an acceptance", "warn");
    try {
      await withStepUp(() => endSecurityAcceptance(f.id));
      env.flash("acceptance ended", "ok");
      await load(false);
    } catch (e) {
      env.flash(writeErrorText("ending the acceptance", e), "err");
    }
  }

  // The answer comes in the assistant's own panel. Only the id goes to the server, which loads the
  // finding itself; one that is resolved is no longer in the report it reads.
  function askAssistant(f: Finding) {
    if (!aiOn()) return env.flash("the assistant is off for this account on this cluster", "warn");
    if (findingById().get(f.id)?.resolved) return env.flash("this finding is resolved; there is nothing to explain", "info");
    setDetailId(null);
    env.askFinding?.(f.id, findingRef(f));
  }

  async function copySample(sample: string) {
    try {
      await navigator.clipboard.writeText(sample);
      env.flash("sample copied", "ok");
    } catch {
      env.flash("could not copy to clipboard", "err");
    }
  }

  function closeExport() {
    setExportOpen(false);
    focusGrid();
  }

  function openExport() {
    setIncludeAnalysis(false);
    setExportOpen(true);
  }

  createEffect(() => {
    if (!exportOpen()) return;
    if (!hasFindings()) {
      setAnalysisDisabled("There are no current problems to analyze.");
      return;
    }
    if (!aiOn()) {
      setAnalysisDisabled("The assistant is unavailable for this account on this cluster.");
      return;
    }
    const check = new AbortController();
    setAnalysisDisabled("Checking assistant availability…");
    void getAiInfo(check.signal).then((info) => {
      if (!check.signal.aborted) setAnalysisDisabled(
        !info ? "Your account cannot use the assistant on this cluster." :
          info.models.some((m) => !m.unavailable) ? "" : "No assistant model is available on this cluster.",
      );
    }).catch(() => {
      if (!check.signal.aborted) setAnalysisDisabled("Could not check assistant availability.");
    });
    onCleanup(() => check.abort());
  });

  function cancelAnalysis() {
    analysisRequest?.abort();
    setAnalysisProgress(undefined);
    env.flash("Security report export canceled", "info");
    focusGrid();
  }

  async function exportReport(kind: SecurityExportKind) {
    const useAnalysis = includeAnalysis() && !analysisDisabled();
    closeExport();
    const snapshot = report();
    if (!snapshot || snapshot.state === "never") return;
    const meta = { cluster: env.me.cluster || env.me.clusterId || "", exportedBy: env.me.username, now: new Date() };
    const request = useAnalysis ? new AbortController() : undefined;
    let tick: ReturnType<typeof setInterval> | undefined;
    try {
      let analysis: ReportAnalysis | undefined;
      if (request) {
        const started = Date.now();
        analysisRequest = request;
        setAnalysisElapsed(0);
        setAnalysisProgress({ done: 0, total: 0 });
        tick = setInterval(() => setAnalysisElapsed((Date.now() - started) / 1000), 1000);
        const { analyzeSecurityReport } = await import("../securityReportAnalysis");
        request.signal.throwIfAborted();
        analysis = await analyzeSecurityReport(snapshot, request.signal, (done, total) => {
          if (!request.signal.aborted) setAnalysisProgress({ done, total });
        });
      }
      const { buildSecurityExport } = await import("../securityExport");
      if (!alive || request?.signal.aborted) return;
      const file = buildSecurityExport(kind, snapshot, analysis ? { ...meta, now: new Date(), analysis } : meta);
      downloadBytes(file.name, file.mime, file.bytes);
      env.flash(`Exported ${file.name}`, "ok");
    } catch {
      if (alive && !request?.signal.aborted) env.flash("Could not export the security report", "err");
    } finally {
      clearInterval(tick);
      if (request && analysisRequest === request) {
        analysisRequest = undefined;
        setAnalysisProgress(undefined);
      }
    }
  }

  function stepTab(delta: number) {
    const i = Math.max(0, SECURITY_TABS.findIndex((t) => t.id === tab()));
    setTab(SECURITY_TABS[(i + delta + SECURITY_TABS.length) % SECURITY_TABS.length]!.id);
  }

  function act(b: Binding, e: KeyboardEvent) {
    if (detailId() || accepting() || exportOpen() || analysisProgress()) return;
    if (b.action === "retry" || b.action === "secRefresh") return void load(false);
    if (b.action === "secExport") {
      if (canExport()) openExport();
      return;
    }
    const inside = openUnderCursor();
    if ((b.action === "escape" || b.action === "collapse") && inside) {
      // The cursor goes back to the problem's row before its findings leave the table.
      m.selectKeyWhere((r) => r.uid === inside);
      return toggleGroup(inside, false);
    }
    if (b.action === "collapse") return;
    if (tableKeys(env, m, b)) return;
    if (b.action === "secTab") return stepTab(e.key === "[" ? -1 : 1);
    if (b.action === "secSeverity") {
      const next = nextSeverityFilter(sevFilter());
      setSevFilter(next);
      env.flash(next ? `severity: ${next}` : "severity: all");
      return;
    }
    if (b.action === "secScan") return void runScan();
    const uid = m.selectedRow()?.uid;
    if (uid?.startsWith(GROUP_PREFIX)) {
      if (b.action === "describe" || b.action === "select") return toggleGroup(uid);
      if (b.action === "expand") return toggleGroup(uid, true);
      if (["secOpen", "secEdit", "secAccept", "secAsk"].includes(b.action)) env.flash("expand the problem first (Enter), then pick one finding", "info");
      return;
    }
    const entry = selectedEntry();
    if (!entry) return;
    const f = entry.finding;
    if (b.action === "describe" || b.action === "select") openDetail(f);
    if (b.action === "secOpen") openObject(f.object);
    if (b.action === "secEdit") editObject(f.object);
    if (b.action === "secAccept") {
      if (entry.resolved) return env.flash("resolved findings cannot be accepted", "warn");
      if (f.accepted) void doEndAcceptance(f);
      else openAcceptDialog(f);
    }
    if (b.action === "secAsk") askAssistant(f);
  }

  createEffect(() => {
    const hidden: Action[] = [];
    if (!canScan()) hidden.push("secScan", "secAccept");
    if (!canEdit()) hidden.push("secEdit");
    if (!aiOn()) hidden.push("secAsk");
    if (!canExport()) hidden.push("secExport");
    env.setView({
      ctxs: withRetryCtx(["global", "nav", "table", "securityview"], !!problem()),
      labels: { select: "Details" },
      hidden,
      helpTitle: "Security check",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
    });
  });

  // The elapsed time moves on between two reads of the report.
  const [now, setNow] = createSignal(Date.now());
  const running = () => report()?.state === "running";
  createEffect(() => {
    if (!running()) return;
    setNow(Date.now());
    const tick = setInterval(() => setNow(Date.now()), 1000);
    onCleanup(() => clearInterval(tick));
  });
  const scan = createMemo(() => (running() ? scanProgress(report()!, now()) : null));

  const scanStateLabel = () => {
    const r = report();
    if (!r) return "Loading…";
    if (r.state === "running") return "Scanning…";
    if (r.state === "never") return "Never scanned";
    if (r.state === "failed") return `Last scan failed${r.error ? `: ${safeText(r.error)}` : ""}`;
    if (r.finished) return `Last scan ${formatTimestamp(r.finished)}`;
    return `State: ${safeText(r.state)}`;
  };

  const isChild = (key: string) => {
    const f = key.startsWith(GROUP_PREFIX) || m.filter() ? undefined : findingById().get(key)?.finding;
    return !!f && (groups().get(groupKey(f))?.length ?? 0) > 1;
  };

  /** The findings that end their group as shown: the tree line stops there. */
  const lastKeys = createMemo(() => lastMembers(m.keys(), (k) => m.row(k)()?.parent));

  const cellClass = (col: string, _text: string, key: string): string | undefined => {
    const entry = rowEntry(key);
    if (!entry) return undefined;
    if (col === "SEVERITY") return severityClass(entry.finding.severity);
    if (col === "TITLE") {
      if (isChild(key)) return lastKeys().has(key) ? "sec-tree last" : "sec-tree";
      // A problem on one object has no arrow: it lines up with the titles that have one.
      return m.filter() || key.startsWith(GROUP_PREFIX) ? undefined : "sec-single";
    }
    return undefined;
  };

  const rowState = (key: string) => {
    // A finding under its problem's row is not painted again: the row above says it.
    if (isChild(key)) return undefined;
    const entry = rowEntry(key);
    if (!entry || entry.resolved) return undefined;
    return findingRowState(entry.finding);
  };

  const gaps = () => report()?.gaps ?? [];
  const empty = () => emptySecurityText(report(), tab(), sevFilter());

  return (
    <>
      <TableFrame
        m={m}
        title="Security"
        extra={sevFilter() ? `<${tab()} · ${sevFilter()}>` : `<${tab()}>`}
        label="Security findings"
        error={problem()?.title ?? null}
        problem={problem()}
        onRetry={() => void load(false)}
        retryKey={!!problem()}
        cellClass={cellClass}
        rowState={rowState}
        onActivate={() => {
          // A double click on a problem's row is its two clicks, which already toggled it.
          if (!m.selectedRow()?.uid.startsWith(GROUP_PREFIX)) act({ action: "select" } as Binding, {} as KeyboardEvent);
        }}
        onRowClick={(key, e) => {
          if (key.startsWith(GROUP_PREFIX) && e.detail < 2) toggleGroup(key);
        }}
        empty={empty()}
        bar={
          <div class="sec-bar" data-sec-bar="">
            <div class="sec-top">
              <div class="sec-status" role="status">
                <span
                  class="sec-state"
                  classList={{
                    "sec-state-err": report()?.state === "failed",
                    "sec-state-run": report()?.state === "running",
                  }}
                  data-sec-state=""
                >
                  {scanStateLabel()}
                </span>
                <Show when={report()?.next}>
                  <span class="sec-meta" data-sec-next="">
                    Next scan {formatTimestamp(report()!.next)}
                  </span>
                </Show>
                <Show when={report() && report()!.state !== "never" && !(running() && !report()!.finished)}>
                  <span class="sec-meta" data-sec-checked="">
                    Checked: {formatCheckedSummary(report()!.checked)}
                  </span>
                </Show>
              </div>
              <div class="sec-acts">
                <Show when={canScan()}>
                  <button
                    type="button"
                    class="btn"
                    data-sec-scan=""
                    disabled={scanning() || report()?.state === "running"}
                    title="Start a security scan now (s)"
                    onMouseDown={(e) => e.preventDefault()}
                    onClick={() => void runScan()}
                  >
                    {scanning() || report()?.state === "running" ? "<Scanning…>" : "<s> Scan"}
                  </button>
                </Show>
                <button
                  type="button"
                  class="btn btn-dim"
                  title="Read the report again (r)"
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={() => void load(false)}
                >
                  &lt;r&gt; Refresh
                </button>
                <button
                  type="button"
                  class="btn btn-dim"
                  disabled={!canExport()}
                  title="Export the security report (Shift+E)"
                  aria-haspopup="dialog"
                  aria-expanded={exportOpen()}
                  onClick={openExport}
                >
                  &lt;E&gt; Export
                </button>
              </div>
            </div>

            <Show when={scan()}>
              <div class="sec-prog" data-sec-progress="">
                <div class="sec-prog-track" role="progressbar" aria-label="Security scan" aria-valuemin="0" aria-valuemax="100" aria-valuenow={scan()!.percent} aria-valuetext={scan()!.label}>
                  <div class="sec-prog-fill" style={{ width: `${scan()!.percent}%` }} />
                </div>
                <div class="sec-prog-line">
                  <span class="sec-prog-label">{scan()!.label}</span>
                  <span class="sec-meta">
                    {scan()!.percent}% · {scan()!.time}
                  </span>
                </div>
                <ol class="sec-prog-steps" aria-hidden="true">
                  <For each={SCAN_STEPS}>
                    {(s, i) => (
                      <li classList={{ "sec-prog-done": i() < scan()!.step, "sec-prog-now": i() === scan()!.step }}>
                        <span class="sec-prog-mark">{i() < scan()!.step ? "✓" : i() === scan()!.step ? "" : "○"}</span>
                        {s.title}
                      </li>
                    )}
                  </For>
                </ol>
              </div>
            </Show>

            <div class="sec-counts" role="group" aria-label="Active findings by severity" data-sec-counts="">
              <For each={SEVERITIES}>
                {(sev) => {
                  const active = () => sevFilter() === sev;
                  return (
                    <button
                      type="button"
                      class="sec-cnt-btn"
                      classList={{ "sec-cnt-on": active() }}
                      aria-pressed={active()}
                      data-sec-sev={sev}
                      onMouseDown={(e) => e.preventDefault()}
                      onClick={() => setSevFilter(active() ? "" : sev)}
                    >
                      <span class={severityClass(sev)}>{severityBadge(sev)}</span>
                      <span class="sec-cnt-num">{counts()[sev]}</span>
                    </button>
                  );
                }}
              </For>
              <Show when={(report()?.truncated ?? 0) > 0}>
                <span class="sec-trunc" role="note">
                  Truncated: {report()!.truncated} lower-priority findings omitted
                </span>
              </Show>
            </div>

            <Show when={report()}>
              <div class="sec-gaps" role="note" aria-label="Coverage and checks not run" data-sec-gaps="">
                <Show
                  when={gaps().length > 0}
                  fallback={
                    <p class="sec-disclaimer" style={{ margin: 0 }}>
                      Coverage note: no scan gaps recorded. Exposure is derived from cluster configuration, not tested from outside, and rules at an external proxy are not visible. No finding does not mean secure.
                    </p>
                  }
                >
                  <div class="sec-gaps-head">
                    <span>
                      Not checked ({gaps().length} {gaps().length === 1 ? "gap" : "gaps"}) — unchecked parts are not safe
                    </span>
                    <button type="button" class="link" aria-expanded={showGaps()} onMouseDown={(e) => e.preventDefault()} onClick={() => setShowGaps((x) => !x)}>
                      {showGaps() ? "Hide" : "Show what"}
                    </button>
                  </div>
                  <Show when={showGaps()}>
                    <ul class="sec-gaps-list">
                      <For each={gaps()}>
                        {(g) => (
                          <li>
                            <span class="sec-gap-cat">[{categoryLabel(g.category)}]</span> {safeText(g.text)}
                            <Show when={g.object}>{(o) => ` (${formatObjectRef(o())})`}</Show>
                            <Show when={g.count && g.count > 0}> ({g.count})</Show>
                          </li>
                        )}
                      </For>
                    </ul>
                    <p class="sec-disclaimer">
                      Exposure is derived from cluster configuration, not tested from outside, and rules at an external proxy are not visible.
                    </p>
                  </Show>
                </Show>
              </div>
            </Show>

            <div class="sec-tabs" role="tablist" aria-label="Security categories">
              <For each={SECURITY_TABS}>
                {(t) => (
                  <button
                    type="button"
                    role="tab"
                    tabindex="-1"
                    aria-selected={tab() === t.id}
                    data-sec-tab={t.id}
                    class="sec-tab"
                    classList={{ "sec-tab-on": tab() === t.id }}
                    onMouseDown={(e) => e.preventDefault()}
                    onClick={() => {
                      setTab(t.id);
                      focusGrid();
                    }}
                  >
                    {t.title} ({tCounts()[t.id]})
                  </button>
                )}
              </For>
            </div>
          </div>
        }
      />

      <Show when={exportOpen()}>
        <div data-modal="" style={{ display: "contents" }}>
          <Picker
            title="Export security report"
            items={EXPORT_ITEMS}
            onPick={(value) => void exportReport(value as SecurityExportKind)}
            onCancel={closeExport}
            extra={
              <div class="sec-export-option">
                <label>
                  <input type="checkbox" checked={includeAnalysis()} disabled={!!analysisDisabled()} onChange={(e) => setIncludeAnalysis(e.currentTarget.checked)} />
                  Include AI analysis
                </label>
                <Show when={analysisDisabled()}>
                  <p class="sec-meta">{analysisDisabled()}</p>
                </Show>
              </div>
            }
          />
        </div>
      </Show>

      <Show when={analysisProgress()}>
        {(progress) => (
          <Modal title="Analyzing the security report" onCancel={cancelAnalysis} noFoot>
            <div class="sec-export-progress">
              <progress aria-label="Security report analysis" max={progress().total || 1} value={progress().done} />
              <p aria-live="polite">
                {progress().total ? `${progress().done} of ${progress().total} problems processed` : "Preparing analysis…"}
                {progress().total > 0 && progress().done === progress().total ? " · Preparing action plan" : ""}
              </p>
              <p class="sec-meta">{formatDuration(analysisElapsed())} elapsed</p>
              <button
                type="button"
                class="btn"
                ref={(button) => queueMicrotask(() => button.isConnected && button.focus())}
                onClick={cancelAnalysis}
              >Cancel</button>
            </div>
          </Modal>
        )}
      </Show>

      <Show when={detailEntry()}>
        {(entry) => (
          <SecurityDetail
            finding={entry().finding}
            advice={report()?.advice?.[entry().finding.rule]}
            reg={env.reg}
            canScan={canScan()}
            canEdit={canEdit()}
            aiOn={aiOn()}
            isResolved={entry().resolved}
            onOpenObject={openObject}
            onEditObject={editObject}
            onAccept={(f) => openAcceptDialog(f)}
            onEndAcceptance={(f) => void doEndAcceptance(f)}
            onAskAssistant={(f) => void askAssistant(f)}
            onCopySample={(s) => void copySample(s)}
            onClose={closeDetail}
          />
        )}
      </Show>

      <Show when={accepting()} keyed>
        {(f) => (
          <SecurityAcceptDialog
            finding={f}
            busy={acceptBusy()}
            error={acceptErr()}
            onSubmit={(reason, days) => void submitAccept(f, reason, days)}
            onCancel={() => {
              setAccepting(null);
              focusGrid();
            }}
          />
        )}
      </Show>
    </>
  );
}
