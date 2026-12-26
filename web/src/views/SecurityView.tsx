// :security, the cluster security check view.
// Header with last/next scan and Scan button (canScan + 2FA step-up), severity counts,
// explicit "Not checked" gaps notice, category tabs (All / Endpoints / Images / Settings /
// Access / Accepted / Resolved), worst-first filterable/sortable table, and detail panel.
// Its own lazy-loaded chunk.

import "./security.css";
import { batch, createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { assistantOn } from "../ai/visibility";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { withStepUp } from "../auth/stepup";
import { withRetryCtx, type Action, type Binding } from "../keys";
import {
  acceptSecurityFinding,
  buildGroupedRows,
  buildSecurityRows,
  categoryLabel,
  emptySecurityText,
  endSecurityAcceptance,
  findingRowState,
  findingsForTab,
  formatCheckedSummary,
  formatObjectRef,
  formatTimestamp,
  getSecurityReport,
  GROUP_PREFIX,
  groupFindings,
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
import { createTableModel } from "../table/model";
import { isPageHidden, onVisibilityChange } from "../viewLoad";
import { writeErrorText } from "../writes";
import { useEnv } from "./env";
import { SecurityAcceptDialog } from "./SecurityAcceptDialog";
import { SecurityDetail } from "./SecurityDetail";
import { focusGrid, TableFrame, tableKeys } from "./TableView";

const REFRESH_MS = 60_000;
const RUNNING_POLL_MS = 2_000;

export default function SecurityView(): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  const [report, setReport] = createSignal<SecurityReport | null>(null);
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const [tab, setTab] = createSignal<SecurityTab>("all");
  const [sevFilter, setSevFilter] = createSignal<Severity | "">("");
  const [scanning, setScanning] = createSignal(false);
  const [showGaps, setShowGaps] = createSignal(false);
  // The group whose findings are listed one by one; null lists one row per problem.
  const [openGroup, setOpenGroup] = createSignal<string | null>(null);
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

  const listed = createMemo(() => findingsForTab(report(), tab(), sevFilter()));
  const groups = createMemo(() => groupFindings(listed()));
  const opened = () => (openGroup() ? groups().get(openGroup()!) : undefined);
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

  const detailEntry = createMemo(() => {
    const id = detailId();
    return id ? findingById().get(id) ?? null : null;
  });

  function renderRows() {
    // A filter searches every finding, not only the objects a group row names.
    const group = opened();
    const rows = group ? buildSecurityRows(group) : m.filter() ? buildSecurityRows(listed()) : buildGroupedRows(listed());
    batch(() => {
      m.apply({ id: "", t: "cols", cols: SECURITY_COLS });
      m.apply({ id: "", t: "rows", rows });
    });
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

  function showGroup(key: string | null) {
    setOpenGroup(key);
    focusGrid();
  }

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
    env.askFinding?.(f.id);
  }

  async function copySample(sample: string) {
    try {
      await navigator.clipboard.writeText(sample);
      env.flash("sample copied", "ok");
    } catch {
      env.flash("could not copy to clipboard", "err");
    }
  }

  function stepTab(delta: number) {
    const i = Math.max(0, SECURITY_TABS.findIndex((t) => t.id === tab()));
    setTab(SECURITY_TABS[(i + delta + SECURITY_TABS.length) % SECURITY_TABS.length]!.id);
  }

  function act(b: Binding, e: KeyboardEvent) {
    if (detailId() || accepting()) return;
    if (b.action === "retry" || b.action === "secRefresh") return void load(false);
    if (b.action === "escape" && opened() && !m.filter()) return showGroup(null);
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
      if (b.action === "describe" || b.action === "select") return showGroup(uid);
      if (["secOpen", "secEdit", "secAccept", "secAsk"].includes(b.action)) env.flash("open the group first (Enter), then pick one finding", "info");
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

  const cellClass = (col: string, _text: string, key: string): string | undefined => {
    const entry = rowEntry(key);
    if (!entry) return undefined;
    if (col === "SEVERITY") return severityClass(entry.finding.severity);
    return undefined;
  };

  const rowState = (key: string) => {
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
        onActivate={() => act({ action: "select" } as Binding, {} as KeyboardEvent)}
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
                        {i() < scan()!.step ? "✓" : i() === scan()!.step ? "▸" : "·"} {s.title}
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
                      setOpenGroup(null);
                      setTab(t.id);
                      focusGrid();
                    }}
                  >
                    {t.title} ({tCounts()[t.id]})
                  </button>
                )}
              </For>
            </div>

            <Show when={opened()}>
              <div class="sec-group" data-sec-group="">
                <button type="button" class="link" onMouseDown={(e) => e.preventDefault()} onClick={() => showGroup(null)}>
                  ‹ All problems (Esc)
                </button>
                <span class={severityClass(opened()![0]!.severity)}>{severityBadge(opened()![0]!.severity)}</span>
                <span>
                  {safeText(opened()![0]!.title)} ({opened()!.length})
                </span>
              </div>
            </Show>
          </div>
        }
      />

      <Show when={detailEntry()} keyed>
        {(entry) => (
          <SecurityDetail
            finding={entry.finding}
            advice={report()?.advice?.[entry.finding.rule]}
            reg={env.reg}
            canScan={canScan()}
            canEdit={canEdit()}
            aiOn={aiOn()}
            isResolved={entry.resolved}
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
