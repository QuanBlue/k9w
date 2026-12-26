// Resource lists (top-level and drill-down) and the containers view.

import { createEffect, createMemo, createSignal, ErrorBoundary, lazy, on, onCleanup, Show, Suspense, untrack, type JSX } from "solid-js";
import { deleteObject, errorText, getObjectJson, objectAction, objectPath, restartObject, scaleObject, uninstallHelm, type Propagation } from "../api";
import { classifyApiError, classifyWsError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { isClusterLevelAdmin } from "../access";
import { withStepUp } from "../auth/stepup";
import type { ForwardTarget } from "../components/PortForwardDialog";
import type { DebugTarget } from "./DebugDialog";
import { ConfirmDialog, ScaleDialog } from "../components/Dialogs";
import { isBindingRes, RBAC_GROUP, roleRefTarget } from "../rbac";
import { isBulkAction, riskyNamespaces, SINGLE_ONLY, type BulkAction, type BulkRow } from "../bulk";
import { openRowMenu } from "../components/ContextMenu";
import { PropagationField } from "../components/Propagation";
import { buildContainerRows, CONTAINER_COLS, type PodLike } from "../containers";
import { aggregatesLogs, enterAction, podQueryFor, type PodQuery } from "../drill";
import { favourites } from "../favs";
import { helmHidden, isHelmRes, valuesKey } from "../helm";
import { canBindRetry, withRetryCtx, type Action, type Binding, type KeyCtx } from "../keys";
import { ownedFrame, ownerOf, resourceOfCrd, resourceOfKind, trafficable, xrayable, type OwnerRef } from "../nav";
import { isServiceRes } from "../portforward";
import type { ResourceInfo } from "../resources";
import { ALL_CONTAINERS, ALL_NS, formatRoute, withoutListState, type Route } from "../router";
import { filterError, parseTableFilter } from "../filter";
import { fieldEquals, joinSelectors } from "../selector";
import { parseSort, sortParam } from "../table/sort";
import { Banner, Frame } from "../components/Frame";
import { lazyDialog } from "../components/Lazy";
import { StaleBanner, ViewProblem, ViewWaiting } from "../components/ViewStatus";
import { emptyText, whereOf, type EmptyText } from "../table/empty";
import { createTableModel, type TableModel } from "../table/model";
import type { RowState } from "../table/status";
import { VirtualTable } from "../table/VirtualTable";
import { armDebug, armReveal, armShell, disabledReason, hiddenActions, isHistoryRes, isPodRes, writeCtxs, writeErrorText, type DebugLaunch } from "../writes";
import { scopeOf, useEnv, wireNs, type Env } from "./env";
import { trackViewLoading, useSlowWait } from "../viewLoad";

const GRID_ID = "main-grid";
// Set image and drain are forms of their own: a chunk fetched the first time one opens.
const ActionDialogs = lazyDialog(
  () => import("../components/ActionDialogs"),
  "this dialog",
  (p) => p.onClose(),
);

// The dialog of a bulk action is its own chunk: most lists are never marked.
const BulkDialog = lazyDialog(
  () => import("../components/BulkDialog"),
  "the bulk action dialog",
  (p) => p.onClose(),
);

// Port forwarding (shift-f) is its own chunk: many servers do not offer it.
const ForwardDialog = lazyDialog(
  () => import("../components/PortForwardDialog"),
  "the port forward dialog",
  (p) => p.onClose(),
);

// Debug containers (shift-d) is its own chunk: off by default and only opened on demand.
const DebugDialog = lazyDialog(
  () => import("./DebugDialog"),
  "the debug dialog",
  (p) => p.onClose(),
);

// Traffic callers notice in Delete / Scale-to-0 dialogs: lazy so traffic.ts stays out of the initial bundle.
const TrafficCallersLazy = lazy(() => import("../components/TrafficCallers"));

function TrafficCallersNote(props: { kind: string; namespace: string; name: string }): JSX.Element {
  return (
    <ErrorBoundary fallback={() => null}>
      <Suspense>
        <TrafficCallersLazy kind={props.kind} namespace={props.namespace} name={props.name} />
      </Suspense>
    </ErrorBoundary>
  );
}

const SORT_COLS: Partial<Record<string, string[]>> = {
  sortName: ["NAME"],
  sortAge: ["AGE", "LAST SEEN"],
  sortStatus: ["STATUS", "PHASE", "STATE"],
  sortReady: ["READY"],
  sortRestarts: ["RESTARTS"],
};

/** Shared table keys. Returns false when the binding is not a table key. */
export function tableKeys(env: Env, m: TableModel, b: Binding): boolean {
  switch (b.action) {
    case "down":
      m.move(1);
      return true;
    case "up":
      m.move(-1);
      return true;
    case "top":
      m.moveTo(0);
      return true;
    case "bottom":
      m.moveTo(m.keys().length - 1);
      return true;
    case "pageDown":
      m.page(1);
      return true;
    case "pageUp":
      m.page(-1);
      return true;
    case "wide":
      m.setWide(!m.wide());
      return true;
    case "escape":
      if (m.filter()) m.setFilter("");
      else env.back();
      return true;
    case "sortName":
    case "sortAge":
    case "sortStatus":
    case "sortReady":
    case "sortRestarts": {
      const names = SORT_COLS[b.action]!;
      const col = names.find((n) => m.cols().some((c) => c.name.toUpperCase() === n));
      if (!col || !m.toggleSort(col)) env.flash(`no ${names[0]} column in this view`, "warn");
      else env.flash(`sorted by ${col} ${m.sort().desc ? "descending" : "ascending"}`);
      return true;
    }
    case "sortCpu":
    case "sortMem": {
      // k9s shift-c / shift-m: the biggest first; the same key again reverses.
      const col = b.action === "sortCpu" ? "CPU" : "MEM";
      if (!m.toggleSort(col, true)) env.flash(`no ${col} column in this view`, "warn");
      else if (!m.hasUsage(col)) env.flash(`no ${col} figures to sort by: is metrics-server installed?`, "warn");
      else env.flash(`sorted by ${col} ${m.sort().desc ? "descending" : "ascending"}`);
      return true;
    }
    default:
      return false;
  }
}

function countText(m: TableModel): string {
  return String(m.keys().length);
}

export function openShell(env: Env, r: Route) {
  if (!env.me.features.exec) {
    env.flash("shell is disabled on this server (features.exec is false)", "err");
    return;
  }
  armShell(formatRoute(r));
  env.router.navigate(r, { child: true });
}

export function openDebug(env: Env, r: Route, spec: DebugLaunch) {
  const off = disabledReason(
    spec.mode === "node" ? "nodeDebug" : "debug",
    { group: "", resource: spec.mode === "node" ? "nodes" : "pods" },
    env.me.features,
  );
  if (off) {
    env.flash(off, "err");
    return;
  }
  const cluster = r.cluster ?? env.router.route?.()?.cluster;
  const full: Route = cluster ? { ...r, cluster } : r;
  armDebug(formatRoute(full), spec);
  env.router.navigate(full, { child: true });
}

export function focusGrid() {
  queueMicrotask(() => document.getElementById(GRID_ID)?.focus({ preventScroll: true }));
}

export function TableFrame(props: {
  m: TableModel;
  title: string;
  scope?: string;
  /** The scope shown in the frame title, when it differs from the namespace scope (Right-sizing shows its grouping). */
  titleScope?: string;
  namespaced?: boolean;
  extra?: string;
  label: string;
  error?: string | null;
  /** Structured API problem (timeout, unreachable, error); overrides plain `error` when given. */
  problem?: ViewProblemInfo | null;
  /** A problem that leaves the rows in place (a filter that is not applied). */
  notice?: string | null;
  /** Said before the server's error, when it comes from what the view asked for. */
  explain?: (code: number) => string;
  onActivate?: () => void;
  /** A click on a row, after the cursor went to it. */
  onRowClick?: (key: string, e: MouseEvent) => void;
  /** A bar between the banners and the table (the audit filters). */
  bar?: JSX.Element;
  /** A line under the table, for what depends on the row under the cursor: it comes and goes
   *  below the rows, so they never move. */
  foot?: JSX.Element;
  cellClass?: (col: string, text: string, key: string) => string | undefined;
  cellView?: (col: string, key: string) => JSX.Element | undefined;
  rowState?: (key: string) => RowState | undefined;
  /** Buttons on the selected or hovered row (the admin console). */
  rowActions?: (key: string) => JSX.Element;
  /** Rows can be marked for a bulk action. */
  markable?: boolean;
  /** Called by the "<Clear filter>" button when a filter hides every row. */
  onClearFilter?: () => void;
  /** Called by the "<Retry>" button on stale or error states. */
  onReconnect?: () => void;
  /** Alias for onReconnect for HTTP-backed views. */
  onRetry?: () => void;
  /** True when the "r" key triggers Retry in this view. */
  retryKey?: boolean;
  /** False disables clicking column headers to sort (e.g. XRay tree order). */
  sortable?: boolean;
  /** Override for the empty-table message when total === 0 and no filter is active. */
  empty?: EmptyText;
}): JSX.Element {
  const m = props.m;
  const env = useEnv();
  const activeProblem = createMemo<ViewProblemInfo | null>(() => {
    if (props.problem) return props.problem;
    const merr = m.error();
    if (merr) return classifyWsError(merr, { prefix: props.explain?.(merr.code) });
    if (props.error) return { kind: "error", title: props.error };
    return null;
  });
  const extraPropErr = () => (props.error && props.error !== activeProblem()?.title ? props.error : null);
  const isWaiting = () => m.loading() && !activeProblem();
  // The shell keeps the previous screen and shows its spinner while this one waits for its rows.
  trackViewLoading(isWaiting);
  const wait = useSlowWait(isWaiting);
  const empty = () =>
    props.empty && m.total() === 0 && !m.filter()
      ? props.empty
      : emptyText({ total: m.total(), filter: m.filter(), what: props.title, where: whereOf(props.scope, !!props.namespaced), missingNs: props.namespaced ? env.missingNs?.() : undefined });
  // Rows that stopped updating say so, with their age.
  const [now, setNow] = createSignal(Date.now());
  createEffect(() => {
    if (!m.stale()) return;
    setNow(Date.now());
    const t = setInterval(() => setNow(Date.now()), 1000);
    onCleanup(() => clearInterval(t));
  });
  const staleAge = () => {
    const s = m.stale();
    return s ? Math.max(0, Math.floor((now() - s.since) / 1000)) : 0;
  };
  const staleTag = () => {
    const s = m.stale();
    if (s && !m.loading()) return `[stale · retrying ${staleAge()}s]`;
    const p = activeProblem();
    if (p && m.total() > 0) return p.retrying !== false ? "[stale · retrying]" : "[stale]";
    return undefined;
  };
  const hasRetry = () => !!(props.onRetry || props.onReconnect || env.ws?.retryNow);
  const doRetry = () => {
    if (props.onRetry) props.onRetry();
    else if (props.onReconnect) props.onReconnect();
    else env.ws?.retryNow?.();
  };
  const staleMsg = () => {
    const s = m.stale();
    if (!s) return "";
    const cls = classifyWsError(s, { retrying: true });
    return cls.kind === "timeout" || cls.kind === "unavailable"
      ? cls.detail
        ? `${cls.title} (${cls.detail})`
        : cls.title
      : s.message;
  };
  return (
    <Frame title={{ name: props.title, scope: props.titleScope ?? props.scope, namespaced: props.namespaced, count: countText(m), filter: m.filter() || undefined, extra: [props.extra, m.markedCount() ? `<${m.markedCount()} marked>` : undefined, staleTag()].filter(Boolean).join(" ") || undefined }}>
      {/* Single wrapper: keeps Solid's array reconciliation on <Frame> from re-inserting #main-grid (blurring it) when a banner or footer toggles. */}
      <div style={{ display: "contents" }}>
        <Show when={m.stale()}>
          {(s) => (
            <Show
              when={!m.loading() && m.total() > 0}
              fallback={
                <Banner level="warn">
                  Still waiting: {s().message}. Trying again.
                  <Show when={hasRetry()}>
                    {" "}
                    <button
                      type="button"
                      class="btn banner-jump"
                      tabindex="-1"
                      onMouseDown={(e) => e.preventDefault()}
                      onClick={doRetry}
                    >
                      &lt;Retry&gt;
                    </button>
                  </Show>
                </Banner>
              }
            >
              <StaleBanner retrying ageSec={staleAge()} message={staleMsg()} onRetry={hasRetry() ? doRetry : undefined} retryKey={props.retryKey} />
            </Show>
          )}
        </Show>
        <Show when={extraPropErr()}>
          <Banner level="err">{extraPropErr()}</Banner>
        </Show>
        <Show when={m.total() > 0 && !m.stale() && activeProblem()}>
          {(p) => {
            const msg = () => (p().detail ? `${p().title} (${p().detail})` : p().title);
            return <StaleBanner retrying={p().retrying !== false} message={msg()} onRetry={hasRetry() ? doRetry : undefined} retryKey={props.retryKey} />;
          }}
        </Show>
        {/* Rows kept under an error or a stalled watch are dimmed (styles.css). */}
        <Show when={m.total() > 0 && (activeProblem() || m.stale())}>
          <span class="rows-old" hidden />
        </Show>
        <Show when={props.notice}>
          <Banner level="err">{props.notice}</Banner>
        </Show>
        <Show when={filterError(m.filter())}>
          <Banner level="err">{filterError(m.filter())}</Banner>
        </Show>
        {/* The view's own bar (toolbar, notices, filters), set off from the column headers by a rule. */}
        <div class="tf-bar">{props.bar}</div>
        <Show when={m.total() === 0 && activeProblem()}>
          {(p) => <ViewProblem problem={p()} onRetry={hasRetry() ? doRetry : undefined} retryKey={props.retryKey} />}
        </Show>
        <Show when={m.total() === 0 && m.loading() && !activeProblem()}>
          <ViewWaiting class="view-wait-full" slow={wait.slow()} elapsed={wait.elapsed()} skeleton />
        </Show>
        <VirtualTable
          model={m}
          id={GRID_ID}
          label={props.label}
          cellClass={props.cellClass}
          cellView={props.cellView}
          rowState={props.rowState}
          rowActions={props.rowActions}
          markable={props.markable}
          sortable={props.sortable}
          hideEmpty={!!activeProblem() || m.loading()}
          onActivate={() => props.onActivate?.()}
          onRowClick={props.onRowClick}
          empty={
            <>
              <span class="empty-text">{empty().text}</span>
              <Show when={empty().hint}>
                <span class="empty-hint">{empty().hint}</span>
              </Show>
              <Show when={m.filter()}>
                <button
                  type="button"
                  class="btn btn-dim empty-clear"
                  tabindex="-1"
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={() => (props.onClearFilter ? props.onClearFilter() : m.setFilter(""))}
                >
                  &lt;Clear filter&gt;
                </button>
              </Show>
            </>
          }
        />
        {/* The view's foot (detail of the row, notices), set off from the rows by a rule. */}
        <div class="tf-foot">{props.foot}</div>
      </div>
    </Frame>
  );
}

export function ResourceList(props: { route: Route; res: ResourceInfo }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  // A drill-down lists the pods of an object, or the Jobs of a CronJob.
  const drill = () => props.route.view === "pods" || props.route.view === "jobs";
  const listRes = createMemo(() => {
    if (!drill()) return props.res;
    const jobs = props.route.view === "jobs";
    return env.reg.byGroupResource(jobs ? "batch" : "", jobs ? "jobs" : "pods") ?? props.res;
  });
  const [query, setQuery] = createSignal<PodQuery | null>(null);
  const [qErr, setQErr] = createSignal<string | null>(null);
  const [qProblem, setQProblem] = createSignal<ViewProblemInfo | null>(null);
  const actionCtrl = new AbortController();
  onCleanup(() => actionCtrl.abort());
  /** This page, whatever its filter and order: what the cursor memory is keyed by. */
  const base = formatRoute(withoutListState(props.route));
  const path = () => base;
  const here = (r: Route) => formatRoute(withoutListState(r)) === base;
  // The filter and order of the address. They change without the view being rebuilt (a commit,
  // Back); a route of another page, seen while this view is being replaced, is ignored.
  const address = createMemo(
    (prev: { filter: string; sort: string }) => {
      const r = env.router.route();
      return here(r) ? { filter: r.filter ?? "", sort: r.sort ?? "" } : prev;
    },
    { filter: props.route.filter ?? "", sort: props.route.sort ?? "" },
    { equals: (a, b) => a.filter === b.filter && a.sort === b.sort },
  );
  /** "-l" is applied by the server, so only what the address holds (a finished filter) is sent. */
  const applied = createMemo(() => parseTableFilter(address().filter));
  const labelSel = createMemo(() => {
    const f = applied();
    return f?.kind === "label" && !isHelmRes(listRes()) ? f.selector : "";
  });
  const [selErr, setSelErr] = createSignal<string | null>(null);
  const notice = () => {
    const f = applied();
    if (f?.kind === "label-error") return `Invalid label selector: ${f.error}. The rows are not filtered by labels: / edits the filter, Esc clears it.`;
    if (f?.kind === "label" && isHelmRes(listRes())) return "Label filters do not apply to Helm releases: the rows are not filtered.";
    return selErr();
  };

  createEffect(
    on(address, (a) =>
      untrack(() => {
        if (a.filter !== m.filter()) m.setFilter(a.filter);
        if (a.sort !== sortParam(m.sort())) m.setSort(parseSort(a.sort));
      }),
    ),
  );
  /** Writes into the address, in place: the view, its history entry and the stack stay. */
  function toAddress(change: Partial<Pick<Route, "filter" | "sort">>) {
    const r = untrack(env.router.route);
    const differs = ("filter" in change && change.filter !== r.filter) || ("sort" in change && change.sort !== r.sort);
    if (differs && here(r)) env.router.navigate({ ...r, ...change }, { replace: true });
  }
  const commitFilter = (v: string) => toAddress({ filter: v.trim() ? v : undefined });
  createEffect(on(m.sort, (s) => toAddress({ sort: sortParam(s) || undefined }), { defer: true }));

  let focused = false;
  const [reconnectTick, setReconnectTick] = createSignal(0);
  const retryList = () => {
    env.ws?.retryNow?.();
    setReconnectTick((n) => n + 1);
  };
  createEffect(
    on([labelSel, reconnectTick], ([labels]) => {
      const r = props.route;
      const lr = listRes();
      let unsub: (() => void) | undefined;
      let alive = true;
      const ctrl = new AbortController();
      onCleanup(() => {
        alive = false;
        ctrl.abort();
        unsub?.();
      });
      setQErr(null);
      setQProblem(null);
      setQuery(null);
      setSelErr(null);
      let restored = false;
      const cursor = env.recallCursor(path());
      // Only the first time: a later run follows a new label filter, and the focus stays where it is.
      const focus = () => {
        if (!focused) focusGrid();
        focused = true;
      };
      const onFrame = (f: Parameters<TableModel["apply"]>[0]) => {
        m.apply(f);
        if (!restored && cursor && !m.loading()) {
          restored = true;
          m.selectKeyWhere((row) => row.name === cursor.name && row.ns === cursor.ns);
        }
      };
      if (!drill()) {
        const ns = lr.namespaced ? wireNs(r.ns) : "";
        m.clear(lr.namespaced && r.ns === ALL_NS, true);
        unsub = env.ws.subscribe(lr.gvr, ns, onFrame, { labelSelector: labels || undefined });
        focus();
        return;
      }
      m.clear(false, true);
      getObjectJson(objectPath(props.res, wireNs(r.ns), r.name!), { signal: ctrl.signal })
        .then(({ object }) => {
          if (!alive) return;
          if (r.view === "jobs") {
            // Jobs carry no label of their CronJob: the rows it controls are picked out by uid.
            const uid = (object as { metadata?: { uid?: string } }).metadata?.uid ?? "";
            m.clear(false, true);
            unsub = env.ws.subscribe(lr.gvr, wireNs(r.ns), (f) => onFrame(ownedFrame(f, uid)), { labelSelector: labels || undefined });
            return;
          }
          const q = podQueryFor(props.res, object as Parameters<typeof podQueryFor>[1]);
          if ("error" in q) {
            setQErr(q.error);
            setQProblem({ kind: "error", title: q.error });
            m.apply({ id: "", t: "rows", rows: [] });
            return;
          }
          setQuery(q);
          m.clear(q.ns === "", true);
          // The drill-down's selector and the filter's: a row must match both.
          const both = joinSelectors(q.labelSelector, labels);
          if ("error" in both) setSelErr(`The filter is not applied: ${both.error}.`);
          const labelSelector = ("ok" in both ? both.ok : q.labelSelector) || undefined;
          unsub = env.ws.subscribe(lr.gvr, q.ns, onFrame, { labelSelector, fieldSelector: q.fieldSelector });
        })
        .catch((e) => {
          if (!alive || isAbortError(e)) return;
          const p = classifyApiError(e, { prefix: `cannot read ${props.res.kind} ${r.name}: ` });
          setQErr(p.title);
          setQProblem(p);
          m.apply({ id: "", t: "rows", rows: [] });
          env.flash(errorText(e), "err");
        });
      focus();
    }),
  );

  const isPods = () => isPodRes(listRes());
  const helm = () => isHelmRes(listRes());
  const hasProblem = () => !!(qProblem() || qErr() || m.error() || m.stale());
  const baseCtxs = createMemo<KeyCtx[]>(() => {
    const c: KeyCtx[] = ["global", "nav", "table", "res"];
    if (!drill() && listRes().namespaced) c.push("nsKeys");
    if (isPods()) c.push("pod", "alllogs");
    if (isPods() || (listRes().group === "" && listRes().resource === "nodes")) c.push("usage");
    if (aggregatesLogs(listRes())) c.push("wlogs");
    if (helm()) c.push("helm");
    if (isBindingRes(listRes())) c.push("rbac");
    // A Helm release is not an object: it is uninstalled one at a time.
    if (!helm()) c.push("marks");
    if (!helm()) c.push("owner");
    if (xrayable(listRes())) c.push("xray");
    if (env.me.features.trafficmap === true && trafficable(listRes())) c.push("traffic");
    if (env.me.features.portForward && (isPods() || isServiceRes(listRes()))) c.push("pf");
    c.push(...writeCtxs(listRes()));
    if (env.me.features.history && isHistoryRes(listRes())) c.push("changes");
    return c;
  });
  const canRetryKey = createMemo(() => {
    if (!hasProblem()) return false;
    if (canBindRetry(baseCtxs())) return true;
    // When no rows exist yet, row-only "r" bindings (restart, helm history, rbac rules) cannot act anyway.
    return m.total() === 0;
  });
  const ctxs = createMemo<KeyCtx[]>(() => {
    const base = baseCtxs();
    if (!canRetryKey()) return base;
    if (canBindRetry(base)) return withRetryCtx(base, true);
    return [...base.filter((x) => x !== "restart" && x !== "helm" && x !== "rbac"), "retry"];
  });

  type Row = { ns: string; name: string };
  type Dlg = {
    kind: "delete" | "kill" | "restart" | "uninstall" | "scale" | "cordon" | "uncordon" | "drain" | "image" | "trigger" | "suspend" | "resume" | "portforward" | "debug" | "nodeDebug";
    row: Row;
  };
  const [dlg, setDlg] = createSignal<Dlg | null>(null);
  /** The bulk action asked for, on the rows marked then. */
  const [bulk, setBulk] = createSignal<{ action: BulkAction; rows: BulkRow[]; hidden: number } | null>(null);
  const [propagation, setPropagation] = createSignal<Propagation>("Background");
  function openBulk(action: BulkAction) {
    const rows = m.markedRows().map(({ key, row }) => ({ key, ns: row.ns, name: row.name }));
    if (rows.length) setBulk({ action, rows, hidden: m.hiddenMarked() });
  }
  function closeBulk() {
    setBulk(null);
    focusGrid();
  }
  // The scale dialog's current count arrives after it opens; kept apart from dlg so its arrival
  // does not remount the dialog (the keyed Show) and drop what was typed meanwhile.
  const [scaleCurrent, setScaleCurrent] = createSignal<number | null | undefined>(undefined);
  const rowPath = (row: Row) => objectPath(listRes(), row.ns, row.name);
  const rowText = (row: Row) => `${helm() ? "release" : listRes().kind} ${row.ns ? row.ns + "/" : ""}${row.name}`;
  function closeDlg() {
    setDlg(null);
    focusGrid();
  }

  /** Runs a confirmed write; the table follows through the watch. */
  async function write<T>(what: string, fn: () => Promise<T>, done: string | ((result: T) => string)) {
    closeDlg();
    try {
      const result = await withStepUp(fn);
      env.flash(typeof done === "string" ? done : done(result));
    } catch (e) {
      env.flash(writeErrorText(what, e), "err");
    }
  }

  /** A confirm dialog for a D.3 action on the row: cordon, uncordon, trigger, suspend, resume. */
  function confirmAction(d: Dlg, title: string, message: string, done: string) {
    return (
      <ConfirmDialog
        title={title}
        confirmLabel={title}
        message={<p>{message}</p>}
        onCancel={closeDlg}
        onConfirm={() =>
          void write(
            d.kind,
            () => objectAction<{ job?: string }>(d.kind, rowPath(d.row)),
            (r) => (r.job ? `${done}: created Job ${r.job}` : done),
          )
        }
      />
    );
  }

  /** s on a CronJob: suspend or resume, whichever changes it. */
  function openSuspend(row: Row) {
    const at = path();
    getObjectJson<{ spec?: { suspend?: boolean } }>(rowPath(row), { signal: actionCtrl.signal }).then(
      ({ object }) => {
        if (path() === at && !dlg()) setDlg({ kind: object?.spec?.suspend ? "resume" : "suspend", row });
      },
      (e) => {
        if (!isAbortError(e)) env.flash(errorText(e), "err");
      },
    );
  }

  type WriteKey = "edit" | "delete" | "kill" | "scale" | "restart" | "decode" | "cordon" | "uncordon" | "drain" | "setImage" | "trigger" | "suspend";

  function writeKey(action: WriteKey, row: Row) {
    const off = disabledReason(action, listRes(), env.me.features);
    if (off) return env.flash(off, "err");
    if (m.markedCount()) {
      if (isBulkAction(action, listRes())) return openBulk(action);
      if (SINGLE_ONLY.has(action)) return env.flash("this key acts on one row: ctrl-\\ clears the marks first", "warn");
    }
    switch (action) {
      case "edit":
      case "decode":
        if (listRes().group === "" && listRes().resource === "secrets") armReveal(rowPath(row));
        return child(row, action);
      case "delete":
        setPropagation("Background");
        return setDlg({ kind: helm() ? "uninstall" : "delete", row });
      case "kill":
      case "restart":
      case "cordon":
      case "uncordon":
      case "drain":
      case "trigger":
        return setDlg({ kind: action, row });
      case "setImage":
        return setDlg({ kind: "image", row });
      case "suspend":
        return openSuspend(row);
      case "scale": {
        setScaleCurrent(undefined);
        const d0: Dlg = { kind: "scale", row };
        setDlg(d0);
        getObjectJson<{ spec?: { replicas?: number } }>(rowPath(row), { signal: actionCtrl.signal }).then(
          ({ object }) => {
            const n = object?.spec?.replicas;
            if (dlg() === d0) setScaleCurrent(typeof n === "number" ? n : null);
          },
          () => {
            if (dlg() === d0) setScaleCurrent(null);
          },
        );
        return;
      }
    }
  }

  const enterLabel = (): string => {
    switch (enterAction(listRes())) {
      case "containers":
        return "Containers";
      case "pods":
        return "Pods";
      case "switchNs":
        return "Switch namespace (pods)";
      case "rules":
        return "Rules";
      case "jobs":
        return "Jobs";
      case "instances":
        return "Instances";
      default:
        return "Describe";
    }
  };

  function child(row: { ns: string; name: string }, view: Route["view"], extra: Partial<Route> = {}) {
    env.rememberCursor(path(), row.ns, row.name);
    env.router.navigate({ ns: row.ns || "_", resource: listRes().urlName, name: row.name, view, ...extra }, { child: true });
  }

  function activate() {
    const row = m.selectedRow();
    if (!row) return;
    // Enter does not arm the reveal of Helm values: the values view asks first.
    if (helm()) return child(row, "values");
    const a = enterAction(listRes());
    if (a === "switchNs") {
      // A child, as in k9s: Esc returns to the namespaces list.
      env.rememberCursor(path(), row.ns, row.name);
      env.router.navigate({ ns: row.name, resource: "pods" }, { child: true });
      return;
    }
    if (a === "instances") return openInstances(row);
    child(row, a === "containers" || a === "pods" || a === "rules" || a === "jobs" ? a : "describe");
  }

  /** Enter on a CustomResourceDefinition: the objects it defines (Esc returns). */
  function openInstances(row: Row) {
    const res = resourceOfCrd(env.reg, row.name);
    if (!res) return env.flash(`${row.name} is not in the cluster's discovery (not served yet, or added after this page loaded: reload)`, "warn");
    env.rememberCursor(path(), row.ns, row.name);
    env.router.navigate({ ns: res.namespaced ? env.currentNs() : "_", resource: res.urlName }, { child: true });
  }

  /** shift-j: the list of the row's controlling owner, with the cursor on it. */
  function jumpOwner(row: Row) {
    const at = path();
    getObjectJson<{ metadata?: { ownerReferences?: OwnerRef[]; namespace?: string } }>(rowPath(row), { signal: actionCtrl.signal }).then(
      ({ object }) => {
        if (path() !== at || env.router.route().resource !== props.route.resource) return;
        const owner = ownerOf(object);
        if (!owner) return env.flash(`${rowText(row)} has no owner`, "warn");
        const res = resourceOfKind(env.reg, owner);
        if (!res) return env.flash(`${rowText(row)} is owned by ${owner.kind} ${owner.name}, which k9w cannot list`, "warn");
        // An owner is in the object's own namespace, or is cluster-scoped.
        const ns = res.namespaced ? (object.metadata?.namespace ?? "") : "";
        const list: Route = { ns: ns || "_", resource: res.urlName };
        if (props.route.cluster) list.cluster = props.route.cluster;
        env.rememberCursor(path(), row.ns, row.name);
        env.rememberCursor(formatRoute(list), ns, owner.name);
        env.flash(`owner: ${owner.kind} ${owner.name}`);
        if (formatRoute(list) === path()) m.selectKeyWhere((r) => r.name === owner.name && r.ns === ns);
        else env.router.navigate(list, { child: true });
      },
      (e) => {
        if (!isAbortError(e)) env.flash(errorText(e), "err");
      },
    );
  }

  /** r on a (Cluster)RoleBinding: the rules of the role its roleRef names. */
  function openRoleRules(row: Row) {
    getObjectJson(rowPath(row), { signal: actionCtrl.signal }).then(
      ({ object }) => {
        const t = roleRefTarget(object);
        if (!t) return env.flash(`${rowText(row)} has no usable roleRef`, "err");
        const res = env.reg.byGroupResource(RBAC_GROUP, t.clusterScoped ? "clusterroles" : "roles");
        env.rememberCursor(path(), row.ns, row.name);
        env.router.navigate({ ns: t.clusterScoped ? "_" : t.ns, resource: res?.urlName ?? (t.clusterScoped ? "clusterroles" : "roles"), name: t.name, view: "rules" }, { child: true });
      },
      (e) => {
        if (!isAbortError(e)) env.flash(errorText(e), "err");
      },
    );
  }

  function act(b: Binding, e: KeyboardEvent) {
    if (b.action === "retry") return retryList();
    if (b.action === "escape" && m.filter()) {
      m.setFilter("");
      commitFilter("");
      return;
    }
    if (b.action === "escape" && m.markedCount()) return m.clearMarks();
    if (tableKeys(env, m, b)) return;
    const row = m.selectedRow();
    switch (b.action) {
      case "markRow": {
        const k = m.selectedKey();
        if (k !== undefined) m.toggleMark(k);
        return;
      }
      case "markRange":
        return m.markRange();
      case "markAll":
        return m.markAll();
      case "markClear":
        return m.clearMarks();
      case "select":
        return activate();
      case "describe":
      case "yaml":
        if (row) child(row, b.action);
        return;
      case "logs":
      case "prevLogs":
        if (row) child(row, "logs", b.action === "prevLogs" ? { previous: true } : {});
        return;
      case "allLogs":
        if (row) child(row, "logs", { container: ALL_CONTAINERS });
        return;
      case "shell":
        if (!row) return;
        env.rememberCursor(path(), row.ns, row.name);
        return openShell(env, { ns: row.ns, resource: "pods", name: row.name, view: "shell" });
      case "debug": {
        if (!row) return;
        const off = disabledReason("debug", listRes(), env.me.features);
        if (off) return env.flash(off, "err");
        setDlg({ kind: "debug", row: { ns: row.ns, name: row.name } });
        return;
      }
      case "nodeDebug": {
        if (!row) return;
        const off = disabledReason("nodeDebug", listRes(), env.me.features);
        if (off) return env.flash(off, "err");
        if (!isClusterLevelAdmin(env.me)) return env.flash("node debug requires an administrator or cluster-admin role", "err");
        setDlg({ kind: "nodeDebug", row: { ns: row.ns, name: row.name } });
        return;
      }
      case "edit":
      case "delete":
      case "kill":
      case "scale":
      case "restart":
      case "decode":
      case "cordon":
      case "uncordon":
      case "drain":
      case "setImage":
      case "trigger":
      case "suspend":
        if (row) writeKey(b.action, { ns: row.ns, name: row.name });
        return;
      case "values": {
        if (!row) return;
        const off = disabledReason("values", listRes(), env.me.features);
        if (off) return env.flash(off, "err");
        // This key press is the confirmation: the view loads the values at once.
        armReveal(valuesKey(row.ns, row.name));
        return child(row, "values");
      }
      case "history":
        if (row) child(row, "history");
        return;
      case "changes":
        if (row) child(row, "changes");
        return;
      case "rules":
        if (row) openRoleRules(row);
        return;
      case "jumpOwner":
        if (row) jumpOwner({ ns: row.ns, name: row.name });
        return;
      case "xray":
        if (row) child(row, "xray");
        return;
      case "traffic":
        if (row) child(row, "traffic");
        return;
      case "portForward":
        if (row) setDlg({ kind: "portforward", row: { ns: row.ns, name: row.name } });
        return;
      case "nsFav": {
        const favs = favourites();
        const i = Number(e.key);
        const ns = favs[i];
        if (ns === undefined) {
          env.flash(`no namespace on <${i}>`, "warn");
          return;
        }
        env.router.navigate({ ns: ns === "" ? ALL_NS : ns, resource: listRes().urlName });
        return;
      }
    }
  }

  createEffect(() => {
    env.setView({
      ctxs: ctxs(),
      labels: helm() ? { select: "Values", describe: "Notes", yaml: "Manifest", delete: "Uninstall" } : { select: enterLabel() },
      helpTitle: listRes().title,
      act,
      selection: () => {
        const r = m.selectedRow();
        return r ? { ns: r.ns, name: r.name } : undefined;
      },
      filter: { value: m.filter, set: m.setFilter, label: "Filter", commit: commitFilter, labels: true },
      hidden: helm() ? helmHidden(env.me.features) : hiddenActions(listRes(), env.me.features),
      rowMenu: () => {
        const n = m.markedCount();
        if (n === 0) return { hidden: [], labels: {} };
        const res = listRes();
        const baseLabels: Partial<Record<Action, string>> = helm()
          ? { delete: "Uninstall" }
          : { delete: "Delete", kill: "Kill", restart: "Restart", scale: "Scale", cordon: "Cordon", uncordon: "Uncordon", drain: "Drain" };
        const labels: Partial<Record<Action, string>> = {};
        for (const [k, lbl] of Object.entries(baseLabels) as [Action, string][]) {
          if (isBulkAction(k, res)) labels[k] = `${lbl} (${n} marked)`;
        }
        return {
          title: `${n} marked ${res.resource}`,
          hidden: [],
          labels,
          disabled: [...SINGLE_ONLY] as Action[],
          extra: [{ label: "Clear marks", key: "ctrl-\\", press: "C-\\", divider: true }],
        };
      },
    });
  });

  const scope = () => {
    if (!drill()) return listRes().namespaced ? scopeOf(props.route.ns) : undefined;
    const q = query();
    return q ? (q.ns === "" ? "all" : q.ns) : wireNs(props.route.ns) || "all";
  };
  const extra = () => {
    if (!drill()) return undefined;
    return `<${props.res.kind.toLowerCase()}:${props.route.name}>`;
  };

  return (
    <>
      <TableFrame
        m={m}
        title={listRes().title}
        scope={scope()}
        namespaced={!drill() && listRes().namespaced}
        extra={extra()}
        label={`${listRes().title}${scope() ? " in " + scope() : ""}`}
        error={qErr()}
        problem={qProblem()}
        notice={notice()}
        explain={(code) => (code === 400 && labelSel() ? "The cluster refused the label filter. " : "")}
        onActivate={activate}
        onClearFilter={() => {
          m.setFilter("");
          commitFilter("");
        }}
        onReconnect={retryList}
        retryKey={canRetryKey()}
        rowActions={(key) => (
          <span class="adm-row-acts" role="group" aria-label="Row actions">
            <button
              type="button"
              class="adm-ra adm-act-more"
              tabindex="-1"
              aria-label="Row actions"
              title="Actions"
              onMouseDown={(e) => e.preventDefault()}
              onClick={(e) => {
                e.stopPropagation();
                m.selectKeyWhere((r) => r.uid === key);
                const rect = e.currentTarget.getBoundingClientRect?.();
                openRowMenu({ x: rect?.left ?? e.clientX ?? 0, y: rect?.bottom ?? e.clientY ?? 0 });
              }}
            >
              ⋯
            </button>
          </span>
        )}
        markable={!helm()}
      />
      <Show when={bulk()} keyed>
        {(b) => (
          <BulkDialog
            action={b.action}
            rows={b.rows}
            res={listRes()}
            what={listRes().resource}
            hidden={b.hidden}
            protectedNamespaces={env.me.protectedNamespaces}
            path={(row) => objectPath(listRes(), row.ns, row.name)}
            onDone={(keys) => m.unmark(keys)}
            flash={env.flash}
            onClose={closeBulk}
          />
        )}
      </Show>
      <Show when={dlg()} keyed>
        {(d) =>
          d.kind === "drain" || d.kind === "image" ? (
            <ActionDialogs
              kind={d.kind}
              res={listRes()}
              path={rowPath(d.row)}
              name={d.row.name}
              title={rowText(d.row)}
              flash={env.flash}
              onClose={closeDlg}
            />
          ) : d.kind === "cordon" ? (
            confirmAction(d, "Cordon", `Cordon ${rowText(d.row)}? No new pods are scheduled on it; the pods it runs stay.`, `cordoned ${rowText(d.row)}`)
          ) : d.kind === "uncordon" ? (
            confirmAction(d, "Uncordon", `Uncordon ${rowText(d.row)}? New pods can be scheduled on it again.`, `uncordoned ${rowText(d.row)}`)
          ) : d.kind === "trigger" ? (
            confirmAction(d, "Trigger", `Trigger ${rowText(d.row)}? A Job is created from its job template and runs now.`, `triggered ${rowText(d.row)}`)
          ) : d.kind === "suspend" ? (
            confirmAction(d, "Suspend", `Suspend ${rowText(d.row)}? Its schedule creates no new Jobs; Jobs that run continue.`, `suspended ${rowText(d.row)}`)
          ) : d.kind === "resume" ? (
            confirmAction(d, "Resume", `Resume ${rowText(d.row)}? Its schedule creates Jobs again.`, `resumed ${rowText(d.row)}`)
          ) : d.kind === "portforward" ? (
            <ForwardDialog target={{ kind: isPods() ? "pod" : "service", ns: d.row.ns, name: d.row.name }} onClose={closeDlg} />
          ) : d.kind === "debug" || d.kind === "nodeDebug" ? (
            <DebugDialog
              target={d.kind === "nodeDebug" ? { kind: "node", name: d.row.name } : { kind: "pod", ns: d.row.ns, name: d.row.name }}
              features={env.me.features.debug!}
              onStart={(spec) => {
                closeDlg();
                env.rememberCursor(path(), d.row.ns, d.row.name);
                openDebug(
                  env,
                  d.kind === "nodeDebug"
                    ? { ns: "_", resource: "nodes", name: d.row.name, view: "debug" }
                    : { ns: d.row.ns, resource: "pods", name: d.row.name, view: "debug" },
                  spec,
                );
              }}
              onClose={closeDlg}
            />
          ) : d.kind === "scale" ? (
            <ScaleDialog
              title={`Scale ${rowText(d.row)}`}
              current={scaleCurrent()}
              zeroNote={
                env.me.features.trafficmap === true && trafficable(listRes()) ? (
                  <TrafficCallersNote kind={listRes().kind} namespace={d.row.ns} name={d.row.name} />
                ) : undefined
              }
              onCancel={closeDlg}
              onApply={(n) => void write("scale", () => scaleObject(rowPath(d.row), n), `scaled ${rowText(d.row)} to ${n}`)}
            />
          ) : d.kind === "restart" ? (
            <ConfirmDialog
              title="Restart"
              confirmLabel="Restart"
              message={<p>Restart {rowText(d.row)}? Its pods are replaced one by one, as kubectl rollout restart does.</p>}
              onCancel={closeDlg}
              onConfirm={() => void write("restart", () => restartObject(rowPath(d.row)), `restarted ${rowText(d.row)}`)}
            />
          ) : d.kind === "uninstall" ? (
            <ConfirmDialog
              title="Uninstall"
              danger
              confirmLabel="Uninstall"
              typeName={d.row.name}
              message={
                <>
                  <p>Uninstall {rowText(d.row)}?</p>
                  <p class="confirm-warn">
                    This deletes the resources of its latest revision and then every revision of its history, as helm uninstall does. Hooks are not run. Resources
                    with the annotation helm.sh/resource-policy: keep stay.
                  </p>
                </>
              }
              onCancel={closeDlg}
              onConfirm={() => void write("uninstall", () => uninstallHelm(d.row.ns, d.row.name), "uninstalled " + rowText(d.row))}
            />
          ) : d.kind === "kill" ? (
            <ConfirmDialog
              title="Kill"
              danger
              confirmLabel="Kill"
              typeName={d.row.name}
              message={
                <>
                  <p>Kill {rowText(d.row)}?</p>
                  <p class="confirm-warn">
                    This force-deletes the pod at once (grace period 0): its containers get no time to shut down, and they may keep running on the node for a
                    while. A controller may start a replacement before they stop.
                  </p>
                </>
              }
              onCancel={closeDlg}
              onConfirm={() => void write("kill", () => deleteObject(rowPath(d.row), true), `killed ${rowText(d.row)}`)}
            />
          ) : (
            (() => {
              const protNs = riskyNamespaces([{ key: "", ns: d.row.ns, name: d.row.name }], listRes(), env.me.protectedNamespaces);
              return (
                <ConfirmDialog
                  title="Delete"
                  danger
                  confirmLabel="Delete"
                  typeName={d.row.name}
                  message={
                    <>
                      <p>Delete {rowText(d.row)}?</p>
                      <Show when={protNs.length > 0}>
                        <p class="confirm-warn">
                          Protected namespace ({protNs[0]}): deleting resources here can disrupt the cluster.
                        </p>
                      </Show>
                      <Show when={env.me.features.trafficmap === true && trafficable(listRes())}>
                        <TrafficCallersNote kind={listRes().kind} namespace={d.row.ns} name={d.row.name} />
                      </Show>
                    </>
                  }
                  extra={<PropagationField value={propagation()} onChange={setPropagation} />}
                  onCancel={closeDlg}
                  onConfirm={() => {
                    const p = propagation();
                    void write("delete", () => deleteObject(rowPath(d.row), false, undefined, p), `deleted ${rowText(d.row)}`);
                  }}
                />
              );
            })()
          )
        }
      </Show>
    </>
  );
}

export function ContainersList(props: { route: Route }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const [forward, setForward] = createSignal<ForwardTarget | null>(null);
  const [debug, setDebug] = createSignal<DebugTarget | null>(null);
  const ns = () => wireNs(props.route.ns);
  const pod = () => props.route.name!;
  const path = () => formatRoute(props.route);
  let retryLoad: (() => void) | undefined;

  createEffect(
    on(path, () => {
      let alive = true;
      let timer: ReturnType<typeof setTimeout> | undefined;
      let ctrl: AbortController | undefined;
      let inflight = false;
      let again = false;
      m.clear(false);
      setProblem(null);
      const p = objectPath({ group: "", version: "v1", resource: "pods" }, ns(), pod());
      const cursor = env.recallCursor(path());
      let first = true;
      // background: a re-read the watch triggered, which is not user activity.
      const load = (background: boolean) => {
        if (inflight) {
          again = true;
          return;
        }
        inflight = true;
        ctrl?.abort();
        const c = new AbortController();
        ctrl = c;
        getObjectJson<PodLike>(p, { background, signal: c.signal })
          .then(({ object }) => {
            if (!alive) return;
            const sel = m.selectedRow();
            m.apply({ id: "", t: "cols", cols: CONTAINER_COLS });
            m.apply({ id: "", t: "rows", rows: buildContainerRows(object) });
            const want = sel ?? (first && cursor ? { ns: cursor.ns, name: cursor.name } : undefined);
            if (want) m.selectKeyWhere((r) => r.name === want.name);
            first = false;
            setProblem(null);
          })
          .catch((e) => {
            if (!alive || isAbortError(e)) return;
            setProblem(classifyApiError(e, { prefix: `cannot read pod ${pod()}: `, retrying: !first }));
            if (first) m.apply({ id: "", t: "rows", rows: [] });
          })
          .finally(() => {
            if (ctrl === c) ctrl = undefined;
            inflight = false;
            if (again && alive) {
              again = false;
              timer = setTimeout(() => load(true), 1000);
            }
          });
      };
      retryLoad = () => {
        setProblem(null);
        if (first) m.clear(false);
        load(false);
      };
      load(false);
      // Live updates: the pod's table row changes trigger a (throttled) re-read.
      const unsub = env.ws.subscribe(
        "v1/pods",
        ns(),
        (f) => {
          if (f.t === "diff" && !timer) timer = setTimeout(() => ((timer = undefined), load(true)), 1000);
        },
        { fieldSelector: fieldEquals("metadata.name", pod()) },
      );
      onCleanup(() => {
        alive = false;
        ctrl?.abort();
        clearTimeout(timer);
        unsub();
      });
      focusGrid();
    }),
  );

  function forContainer(view: "logs" | "shell", previous = false) {
    const row = m.selectedRow();
    if (!row) return;
    env.rememberCursor(path(), row.ns, row.name);
    const r: Route = { ns: props.route.ns, resource: "pods", name: pod(), view, container: row.name, ...(previous ? { previous } : {}) };
    if (view === "shell") openShell(env, r);
    else env.router.navigate(r, { child: true });
  }

  function act(b: Binding) {
    if (b.action === "retry") return retryLoad?.();
    if (tableKeys(env, m, b)) return;
    switch (b.action) {
      case "select":
      case "logs":
        return forContainer("logs");
      case "prevLogs":
        return forContainer("logs", true);
      case "shell":
        return forContainer("shell");
      case "debug": {
        const off = disabledReason("debug", { group: "", resource: "pods" }, env.me.features);
        if (off) return env.flash(off, "err");
        setDebug({ kind: "pod", ns: ns(), name: pod(), container: m.selectedRow()?.name });
        return;
      }
      case "portForward": {
        const row = m.selectedRow();
        if (row) setForward({ kind: "pod", ns: ns(), name: pod(), container: row.name });
        return;
      }
    }
  }

  createEffect(() => {
    // No "alllogs" here: the logs of all containers belong to the pod (pod lists); a row of this list is one container.
    const base: KeyCtx[] = env.me.features.portForward ? ["global", "nav", "table", "pod", "pf"] : ["global", "nav", "table", "pod"];
    env.setView({
      ctxs: withRetryCtx(base, !!problem()),
      labels: { select: "Logs" },
      helpTitle: "Containers",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
      hidden: disabledReason("debug", { group: "", resource: "pods" }, env.me.features) ? ["debug"] : [],
    });
  });

  return (
    <>
      <TableFrame
        m={m}
        title="Containers"
        scope={`${ns() ? ns() + "/" : ""}${pod()}`}
        label={`Containers of ${pod()}`}
        error={problem()?.title ?? null}
        problem={problem()}
        onRetry={() => retryLoad?.()}
        retryKey={!!problem()}
        onActivate={() => forContainer("logs")}
      />
      <Show when={forward()} keyed>
        {(t) => (
          <ForwardDialog
            target={t}
            onClose={() => {
              setForward(null);
              focusGrid();
            }}
          />
        )}
      </Show>
      <Show when={debug()} keyed>
        {(t) => (
          <DebugDialog
            target={t}
            features={env.me.features.debug!}
            onStart={(spec) => {
              setDebug(null);
              const row = m.selectedRow();
              if (row) env.rememberCursor(path(), row.ns, row.name);
              openDebug(env, { ns: props.route.ns, resource: "pods", name: pod(), view: "debug" }, spec);
            }}
            onClose={() => {
              setDebug(null);
              focusGrid();
            }}
          />
        )}
      </Show>
    </>
  );
}
