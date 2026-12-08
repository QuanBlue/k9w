// :rightsizing, the requests and limits of Deployments, StatefulSets and DaemonSets
// against their real use over a period (p cycles it). Enter and u show the change a
// suggestion makes and apply it to every flagged container of the workload. Its own chunk.

import { batch, createEffect, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { errorText } from "../api";
import { withStepUp } from "../auth/stepup";
import { ConfirmDialog } from "../components/Dialogs";
import type { Binding } from "../keys";
import {
  applyBody,
  applyRightSize,
  changesOf,
  cpuText,
  DEFAULT_PERIOD,
  flaggedOf,
  getRightSizing,
  memText,
  nextPeriod,
  periodText,
  type Period,
  resourceOf,
  SIZING_COLS,
  sizingId,
  sizingRows,
  totalSaving,
  type SizingReport,
  type SizingRow,
} from "../rightsizing";
import { ALL_NS, type Route } from "../router";
import { createTableModel } from "../table/model";
import { disabledReason, isViewer, writeErrorText } from "../writes";
import { scopeOf, useEnv, wireNs } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";

const REFRESH_MS = 60_000;

const RES = { group: "apps", resource: "deployments" };

export default function RightSizingView(props: { route: Route }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  const [report, setReport] = createSignal<SizingReport | null>(null);
  const [period, setPeriod] = createSignal<Period>(DEFAULT_PERIOD);
  const [err, setErr] = createSignal<string | null>(null);
  const [asking, setAsking] = createSignal<SizingRow[] | null>(null);
  let timer: ReturnType<typeof setTimeout> | undefined;
  let alive = true;
  let latest = 0;
  const ns = () => wireNs(props.route.ns);
  const rows = () => report()?.rows ?? [];

  // background: a refresh of its own, which is not user activity.
  async function load(background: boolean) {
    const mine = ++latest;
    clearTimeout(timer);
    try {
      const r = await getRightSizing(ns(), period(), { background });
      if (!alive || mine !== latest) return;
      batch(() => {
        setReport(r);
        m.apply({ id: "", t: "cols", cols: SIZING_COLS });
        m.apply({ id: "", t: "rows", rows: sizingRows(r.rows, r.minHours) });
      });
      setErr(r.supported ? null : (r.message ?? "right-sizing is not available for this cluster"));
    } catch (e) {
      if (!alive || mine !== latest) return;
      setErr(`cannot read the suggestions: ${errorText(e)}`);
      if (m.loading()) m.apply({ id: "", t: "rows", rows: [] });
    }
    timer = setTimeout(() => void load(true), REFRESH_MS);
  }

  createEffect(() => {
    // A NAMESPACE column of the model's own, as in the other lists, across all namespaces.
    m.clear(props.route.ns === ALL_NS);
    setReport(null);
    void load(false);
  });
  onMount(focusGrid);
  onCleanup(() => {
    alive = false;
    clearTimeout(timer);
    m.dispose();
  });

  const selected = () => {
    const row = m.selectedRow();
    return row && rows().find((r) => sizingId(r) === row.uid);
  };

  // Why this person cannot apply in namespace n, or null. The server and the
  // cluster's RBAC decide; this only spares a refusal.
  const refusal = (n: string) =>
    disabledReason("rightsize", RES, env.me.features) ?? (isViewer(env.me.access, n) ? "your role is read-only here: you can see suggestions but not apply them" : null);

  function ask(r: SizingRow) {
    const why = refusal(r.namespace);
    if (why) return env.flash(why, "warn");
    const flagged = flaggedOf(rows(), r);
    if (!flagged.length) return env.flash(r.status === "collecting" ? `${r.name}: still collecting data` : `${r.name}: nothing to change`, "warn");
    setAsking(flagged);
  }

  function close() {
    setAsking(null);
    focusGrid();
  }

  async function apply(list: SizingRow[]) {
    const r = list[0]!;
    close();
    try {
      await withStepUp(() => applyRightSize(r, applyBody(list)));
      env.flash(`applied the suggested resources to ${r.kind} ${r.namespace}/${r.name}`);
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

  function act(b: Binding) {
    if (tableKeys(env, m, b)) return;
    if (b.action === "rsRefresh") return void load(false);
    if (b.action === "rsPeriod") {
      const next = nextPeriod(period(), report()?.periods);
      if (next.skipped.length) env.flash(`${next.skipped.join(" and ")} need${next.skipped.length > 1 ? "" : "s"} a Prometheus`, "info");
      setPeriod(next.period);
      return void load(false);
    }
    const r = selected();
    if (!r) return;
    if (b.action === "rightsize" || b.action === "select") ask(r);
    if (b.action === "describe") open(r);
  }

  createEffect(() => {
    env.setView({
      ctxs: ["global", "nav", "table", "rightsizing"],
      labels: { select: "Review" },
      helpTitle: "Right-sizing",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
      hidden: disabledReason("rightsize", RES, env.me.features) ? ["rightsize"] : [],
      selection: () => {
        const r = selected();
        return r && { ns: r.namespace, name: r.name };
      },
    });
  });

  const extra = () => {
    const r = report();
    if (!r?.supported) return "";
    const t = totalSaving(r.rows);
    const saving = t.cpu > 0 || t.mem > 0 ? `saving ${cpuText(t.cpu)} CPU, ${memText(t.mem)}` : "";
    return [periodText(r), saving, r.source ? `from ${r.source}` : ""].filter(Boolean).join(" · ");
  };
  const notice = () => {
    const r = report();
    const parts = [...(r?.errors ?? []), ...(r?.truncated ? ["the list is cut short: choose a namespace to see all of it"] : [])];
    return parts.length ? parts.join("; ") : null;
  };

  return (
    <>
      <TableFrame
        m={m}
        title="Right-sizing"
        scope={scopeOf(props.route.ns)}
        namespaced
        extra={extra()}
        label="Right-sizing suggestions"
        error={err()}
        notice={notice()}
        onActivate={() => act({ action: "select" } as Binding)}
        bar={<p class="pf-bar">p95 and peak of use against requests and limits; /W is what all replicas would free.</p>}
      />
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
    </>
  );
}
