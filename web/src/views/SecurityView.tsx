// :security, the cluster security check view.
// Header with last/next scan and Scan button (canScan + 2FA step-up), severity counts,
// explicit "Not checked" gaps notice, category tabs (All / Endpoints / Images / Settings /
// Access / Accepted / Resolved), worst-first filterable/sortable table, and detail panel.
// Its own lazy-loaded chunk.

import "./security.css";
import { batch, createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { assistantOn } from "../ai/visibility";
import { setLinkedConv } from "../ai/convLink";
import { errorText } from "../api";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { withStepUp } from "../auth/stepup";
import { withRetryCtx, type Action, type Binding } from "../keys";
import {
  acceptSecurityFinding,
  askFindingAssistant,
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
  nextSeverityFilter,
  routeForObjectRef,
  safeText,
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
const RUNNING_POLL_MS = 3_000;
const COLLAPSED_GAPS = 5;

export default function SecurityView(): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  const [report, setReport] = createSignal<SecurityReport | null>(null);
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const [tab, setTab] = createSignal<SecurityTab>("all");
  const [sevFilter, setSevFilter] = createSignal<Severity | "">("");
  const [scanning, setScanning] = createSignal(false);
  const [showAllGaps, setShowAllGaps] = createSignal(false);
  const [detailId, setDetailId] = createSignal<string | null>(null);
  const [accepting, setAccepting] = createSignal<Finding | null>(null);
  const [acceptBusy, setAcceptBusy] = createSignal(false);
  const [acceptErr, setAcceptErr] = createSignal<string | null>(null);
  const [aiBusy, setAiBusy] = createSignal(false);
  const [aiAnswer, setAiAnswer] = createSignal<string | null>(null);
  const [aiError, setAiError] = createSignal<string | null>(null);

  let timer: ReturnType<typeof setTimeout> | undefined;
  let ctrl: AbortController | undefined;
  let alive = true;
  let latest = 0;

  const aiOn = () => assistantOn(env.me);
  const canScan = () => !!report()?.canScan;
  const canEdit = () => !env.me.features.readOnly;

  const activeFindings = createMemo(() => findingsForTab(report(), tab(), sevFilter()));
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
    const rows = buildSecurityRows(activeFindings());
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

  function openDetail(f: Finding) {
    setAiAnswer(null);
    setAiError(null);
    setDetailId(f.id);
  }

  function closeDetail() {
    setDetailId(null);
    setAiAnswer(null);
    setAiError(null);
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
      const next = await withStepUp(() => triggerSecurityScan());
      if (next && typeof next === "object" && "state" in next && Array.isArray(next.findings)) {
        setReport(next);
      }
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

  async function askAssistant(f: Finding) {
    if (!aiOn()) return env.flash("the assistant is off for this account on this cluster", "warn");
    setDetailId(f.id);
    setAiBusy(true);
    setAiError(null);
    setAiAnswer(null);
    try {
      const res = await askFindingAssistant(f.id);
      if (res?.conversationId) {
        setDetailId(null);
        setLinkedConv(res.conversationId);
        return;
      }
      const txt = res?.answer ?? res?.explanation ?? res?.text;
      if (txt) setAiAnswer(txt);
      else env.flash("the assistant returned no explanation", "warn");
    } catch (e) {
      const msg = `assistant failed: ${errorText(e)}`;
      setAiError(msg);
      env.flash(msg, "err");
    } finally {
      setAiBusy(false);
    }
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
    if (tableKeys(env, m, b)) return;
    if (b.action === "secTab") return stepTab(e.key === "[" ? -1 : 1);
    if (b.action === "secSeverity") {
      const next = nextSeverityFilter(sevFilter());
      setSevFilter(next);
      env.flash(next ? `severity: ${next}` : "severity: all");
      return;
    }
    if (b.action === "secScan") return void runScan();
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
    if (b.action === "secAsk") void askAssistant(f);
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
    const entry = findingById().get(key);
    if (!entry) return undefined;
    if (col === "SEVERITY") return severityClass(entry.finding.severity);
    return undefined;
  };

  const rowState = (key: string) => {
    const entry = findingById().get(key);
    if (!entry || entry.resolved) return undefined;
    return findingRowState(entry.finding);
  };

  const gaps = () => report()?.gaps ?? [];
  const visibleGaps = () => (showAllGaps() ? gaps() : gaps().slice(0, COLLAPSED_GAPS));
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
                <Show when={report() && report()!.state !== "never"}>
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
                    <Show when={gaps().length > COLLAPSED_GAPS}>
                      <button
                        type="button"
                        class="link"
                        onMouseDown={(e) => e.preventDefault()}
                        onClick={() => setShowAllGaps((x) => !x)}
                      >
                        {showAllGaps() ? "Show fewer" : `Show all ${gaps().length}`}
                      </button>
                    </Show>
                  </div>
                  <ul class="sec-gaps-list">
                    <For each={visibleGaps()}>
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
            aiBusy={aiBusy()}
            aiAnswer={aiAnswer()}
            aiError={aiError()}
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
