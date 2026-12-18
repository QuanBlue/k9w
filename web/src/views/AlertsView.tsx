// :alerts, the alerts of the cluster from every source (k9w's own rules, Prometheus, vmalert), read
// from Alertmanager API v2: one row per alert or per alert group. d shows the details, s silences,
// a asks the assistant, o opens the object. Its own chunk.

import { batch, createEffect, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { currentCluster } from "../cluster";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import {
  alertOfRow,
  ALERT_COLS,
  alertRows,
  askAboutAlert,
  cycle,
  groupRows,
  NO_FILTER,
  objectTarget,
  safeHttpUrl,
  severityOf,
  silenceOfAlert,
  SEVERITIES,
  stateOf,
  STATES,
  type AlertsFilter,
  type AlertsMode,
} from "../alertsView";
import { Modal } from "../components/Dialogs";
import { withRetryCtx, type Binding } from "../keys";
import { createTableModel } from "../table/model";
import { isPageHidden, onVisibilityChange } from "../viewLoad";
import { listV2AlertGroups, listV2Alerts, type V2Alert, type V2AlertGroup } from "./alerts/amApi";
import { SilenceDialog } from "./alerts/SilenceDialog";
import { useEnv } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";

const REFRESH_MS = 20_000;

export default function AlertsView(): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const [mode, setMode] = createSignal<AlertsMode>("alerts");
  const [filter, setFilter] = createSignal<AlertsFilter>(NO_FILTER);
  const [details, setDetails] = createSignal<V2Alert | null>(null);
  const [silencing, setSilencing] = createSignal<V2Alert | null>(null);
  let alerts: V2Alert[] = [];
  let groups: V2AlertGroup[] = [];
  let timer: ReturnType<typeof setTimeout> | undefined;
  let ctrl: AbortController | undefined;
  let alive = true;
  let latest = 0;

  const cluster = () => currentCluster();

  function render() {
    const rows = mode() === "alerts" ? alertRows(alerts, filter()) : groupRows(groups, filter());
    batch(() => {
      m.apply({ id: "", t: "cols", cols: ALERT_COLS });
      m.apply({ id: "", t: "rows", rows });
    });
  }

  // background: a refresh of its own, which is not user activity.
  async function load(background: boolean) {
    const mine = ++latest;
    clearTimeout(timer);
    ctrl?.abort();
    const c = new AbortController();
    ctrl = c;
    try {
      if (mode() === "alerts") alerts = await listV2Alerts(cluster(), { background, signal: c.signal });
      else groups = await listV2AlertGroups(cluster(), { background, signal: c.signal });
      if (!alive || mine !== latest || c.signal.aborted) return;
      render();
      setProblem(null);
    } catch (e) {
      if (!alive || mine !== latest || c.signal.aborted || isAbortError(e)) return;
      setProblem(classifyApiError(e, { prefix: "cannot read the alerts: ", retrying: true }));
      if (m.loading()) m.apply({ id: "", t: "rows", rows: [] });
    } finally {
      if (ctrl === c) ctrl = undefined;
    }
    if (alive && mine === latest && !isPageHidden()) timer = setTimeout(() => void load(true), REFRESH_MS);
  }

  m.clear(true);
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

  const selected = (): V2Alert | undefined => {
    const row = m.selectedRow();
    return row ? alertOfRow(row.uid, alerts, groups) : undefined;
  };

  function openObject(a: V2Alert) {
    const t = objectTarget(a.labels);
    const res = t ? env.reg.byGroupResource(t.group, t.resource) : undefined;
    if (!t || !res) return env.flash("this alert names no object that k9w can open", "warn");
    setDetails(null);
    env.router.navigate({ ns: t.namespace === "" ? "_" : t.namespace, resource: res.urlName, name: t.name, view: "describe" }, { child: true });
  }

  function ask(a: V2Alert) {
    if (!env.askAi) return env.flash("the assistant is not available here", "warn");
    env.askAi(askAboutAlert(a));
  }

  function setFilterAnd(next: AlertsFilter) {
    setFilter(next);
    render();
  }

  function act(b: Binding) {
    if (b.action === "retry" || b.action === "alRefresh") return void load(false);
    if (tableKeys(env, m, b)) return;
    if (b.action === "alMode") {
      setMode(mode() === "alerts" ? "groups" : "alerts");
      m.clear(true);
      void load(false);
      return;
    }
    if (b.action === "alSeverity") return setFilterAnd({ ...filter(), severity: cycle(SEVERITIES, filter().severity) });
    if (b.action === "alState") return setFilterAnd({ ...filter(), state: cycle(STATES, filter().state) });
    const a = selected();
    if (!a) return;
    if (b.action === "describe" || b.action === "select") setDetails(a);
    if (b.action === "alSilence") setSilencing(a);
    if (b.action === "alAsk") ask(a);
    if (b.action === "alOpen") openObject(a);
  }

  createEffect(() => {
    env.setView({
      ctxs: withRetryCtx(["global", "nav", "table", "alertsview"], !!problem()),
      labels: { select: "Details" },
      helpTitle: "Alerts",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
    });
  });

  const scopeText = () => {
    const f = filter();
    const parts = [mode() === "alerts" ? "alerts" : "groups", ...(f.severity ? [`severity ${f.severity}`] : []), ...(f.state ? [`state ${f.state}`] : [])];
    return `<${parts.join(" · ")}>`;
  };

  function closeDetails() {
    setDetails(null);
    focusGrid();
  }

  return (
    <>
      <TableFrame
        m={m}
        title="Alerts"
        extra={scopeText()}
        label="Alerts"
        error={problem()?.title ?? null}
        problem={problem()}
        onRetry={() => void load(false)}
        retryKey={!!problem()}
        onActivate={() => act({ action: "select" } as Binding)}
        empty={{ text: "No alerts", hint: "k9w's rules and the senders set up in Admin > Clusters > Edit > Alerts > Sources show up here" }}
      />
      <Show when={details()} keyed>
        {(a) => <AlertDetails alert={a} onClose={closeDetails} onOpenObject={() => openObject(a)} />}
      </Show>
      <Show when={silencing()} keyed>
        {(a) => {
          const s = silenceOfAlert(a);
          return (
            <SilenceDialog
              cluster={cluster()}
              matchers={s.matchers}
              pinNamespace={s.pinNamespace}
              comment={s.comment}
              flash={env.flash}
              onClose={() => {
                setSilencing(null);
                focusGrid();
              }}
              onCreated={() => {
                setSilencing(null);
                focusGrid();
                void load(false);
              }}
            />
          );
        }}
      </Show>
    </>
  );
}

function Pairs(props: { title: string; data: Record<string, string> | undefined }): JSX.Element {
  const entries = () => Object.entries(props.data ?? {}).sort(([x], [y]) => x.localeCompare(y));
  return (
    <Show when={entries().length > 0}>
      <h4 class="am-sub">{props.title}</h4>
      <div class="am-kv">
        <For each={entries()}>
          {([k, v]) => (
            <>
              <span class="am-k">{k}</span>
              <span class="am-v">{v}</span>
            </>
          )}
        </For>
      </div>
    </Show>
  );
}

function AlertDetails(props: { alert: V2Alert; onClose: () => void; onOpenObject: () => void }): JSX.Element {
  const a = () => props.alert;
  const generator = () => safeHttpUrl(a().generatorURL);
  const runbook = () => safeHttpUrl(a().annotations?.runbook_url);
  const canOpen = () => objectTarget(a().labels) !== null;
  return (
    <Modal title={`Alert ${a().labels.alertname ?? a().fingerprint}`} onCancel={props.onClose} class="am-silence-dlg">
      <div class="am-form" data-alert-details="">
        <div class="am-kv">
          <span class="am-k">State</span>
          <span class="am-v">
            {stateOf(a())}
            {severityOf(a()) ? `, ${severityOf(a())}` : ""}
          </span>
          <span class="am-k">Since</span>
          <span class="am-v">{a().startsAt}</span>
          <span class="am-k">Receivers</span>
          <span class="am-v">{(a().receivers ?? []).map((r) => r.name).join(", ") || "none"}</span>
          <Show when={(a().status?.silencedBy ?? []).length > 0}>
            <span class="am-k">Silenced by</span>
            <span class="am-v">{a().status.silencedBy.join(", ")}</span>
          </Show>
          <Show when={(a().status?.inhibitedBy ?? []).length > 0}>
            <span class="am-k">Inhibited by</span>
            <span class="am-v">{a().status.inhibitedBy.join(", ")}</span>
          </Show>
          <Show when={generator()}>
            {(u) => (
              <>
                <span class="am-k">Source</span>
                <span class="am-v">
                  <a href={u()} target="_blank" rel="noopener noreferrer">
                    {u()}
                  </a>
                </span>
              </>
            )}
          </Show>
          <Show when={runbook()}>
            {(u) => (
              <>
                <span class="am-k">Runbook</span>
                <span class="am-v">
                  <a href={u()} target="_blank" rel="noopener noreferrer">
                    {u()}
                  </a>
                </span>
              </>
            )}
          </Show>
        </div>
        <Pairs title="Labels" data={a().labels} />
        <Pairs title="Annotations" data={a().annotations} />
        <div class="dialog-actions">
          <Show when={canOpen()}>
            <button type="button" class="btn" onClick={props.onOpenObject}>
              &lt;Open object&gt;
            </button>
          </Show>
          <button type="button" class="btn" autofocus onClick={props.onClose}>
            &lt;Close&gt;
          </button>
        </div>
      </div>
    </Modal>
  );
}
