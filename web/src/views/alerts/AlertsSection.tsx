// Admin > Alerts (its own chunk): per-cluster overview of Telegram alerts.
// One row per cluster the caller administers (switch on/off, bot set or not,
// group linked or not, last poll, last error, open alerts). Enter or click on a
// row opens that cluster's Alerts settings dialog (ClusterAlertsDialog) — the
// exact same dialog opened from Admin > Clusters (`n`).
//
// Follows the mandatory Settings-page pattern (SettingsView):
//   - uppercase section heading (CLUSTERS);
//   - setting rows (.set-row) with j/k cursor (▶);
//   - no top button bar, no duplicate "? keys" hint (the bottom bar already has ? Help),
//     and no long key-hint string;
//   - small row-level action icons (configure, refresh) and single compact footer.

import { createMemo, createSignal, For, Match, onCleanup, onMount, Show, Switch, type JSX } from "solid-js";
import { errorText } from "../../api";
import { Banner, Frame } from "../../components/Frame";
import type { Binding } from "../../keys";
import { useEnv } from "../env";
import { listAlertsOverview, type AlertsOverview, type ClusterAlertSummary } from "./api";
import { ClusterAlertsDialog } from "./ClusterAlertsDialog";
import "./alerts.css";

const REFRESH_MS = 10_000;
const when = (s?: string) => (s ? new Date(s).toLocaleString() : "never");
const rowId = (cluster: string) => `al-ov-row-${cluster}`;

export default function AlertsSection(): JSX.Element {
  const env = useEnv();
  const [data, setData] = createSignal<AlertsOverview | null>(null);
  const [err, setErr] = createSignal("");
  const [sel, setSel] = createSignal(0);
  const [openCluster, setOpenCluster] = createSignal<ClusterAlertSummary | null>(null);
  let listEl: HTMLDivElement | undefined;
  let alive = true;

  const rows = createMemo(() => data()?.clusters ?? []);
  const current = (): ClusterAlertSummary | undefined => rows()[Math.min(sel(), Math.max(0, rows().length - 1))];

  const focusList = () =>
    queueMicrotask(() => {
      if (!document.querySelector("[data-modal]") && !document.activeElement?.closest(".admin-side")) {
        listEl?.focus({ preventScroll: true });
      }
    });

  async function load(background = false) {
    try {
      const d = await listAlertsOverview({ background });
      if (!alive) return;
      if (!background || JSON.stringify(d) !== JSON.stringify(data())) setData(d);
      setErr("");
      if (sel() >= d.clusters.length && d.clusters.length > 0) {
        setSel(d.clusters.length - 1);
      }
    } catch (e) {
      if (!alive) return;
      setErr(errorText(e));
    }
  }

  onMount(() => {
    void load(false);
    focusList();
  });
  const timer = setInterval(() => void load(true), REFRESH_MS);
  onCleanup(() => {
    alive = false;
    clearInterval(timer);
  });

  function move(to: number) {
    const n = rows().length;
    if (n === 0) return;
    const i = Math.min(Math.max(to, 0), n - 1);
    setSel(i);
    document.getElementById(rowId(rows()[i]!.cluster))?.scrollIntoView({ block: "nearest" });
  }

  function open(c: ClusterAlertSummary | undefined) {
    if (!c) return;
    setOpenCluster(c);
  }

  function act(b: Binding) {
    if (openCluster()) return;
    switch (b.action) {
      case "down":
        return move(sel() + 1);
      case "up":
        return move(sel() - 1);
      case "top":
        return move(0);
      case "bottom":
        return move(rows().length - 1);
      case "pageDown":
        return move(sel() + 5);
      case "pageUp":
        return move(sel() - 5);
      case "select":
        return open(current());
      case "alertsRefresh":
        return void load(false).then(() => env.flash("alerts refreshed"));
      case "escape":
        return env.back();
    }
  }

  env.setView({ ctxs: ["global", "nav", "alerts"], labels: {}, helpTitle: "Alerts", act });

  const statsText = createMemo(() => {
    const r = rows();
    if (!data()) return "loading…";
    const onCount = r.filter((c) => c.enabled).length;
    const openCount = r.reduce((sum, c) => sum + c.open, 0);
    return `${r.length} ${r.length === 1 ? "cluster" : "clusters"} · ${onCount} on · ${openCount} open`;
  });

  return (
    <>
      <Frame title={{ name: "Alerts", count: rows().length ? `${rows().length}` : undefined }} class="al-frame">
        <Show when={err()}>
          <Banner level="err">{err()}</Banner>
        </Show>
        <div class="set-wrap">
          <div
            id="alerts-root"
            ref={listEl}
            class="set-list"
            tabindex="0"
            role="listbox"
            aria-label="Cluster alerts overview"
            aria-activedescendant={current() ? rowId(current()!.cluster) : undefined}
          >
            <Switch>
              <Match when={!data() && !err()}>
                <Banner level="info">Loading cluster alerts…</Banner>
              </Match>
              <Match when={data()}>
                <section class="set-group" aria-label="Clusters">
                  <h3 class="set-group-title">CLUSTERS</h3>
                  <Show when={rows().length > 0} fallback={<p class="set-note">No clusters available.</p>}>
                    <For each={rows()}>
                      {(c, i) => {
                        const title = () => (c.displayName && c.displayName !== c.cluster ? `${c.displayName} (${c.cluster})` : c.cluster);
                        return (
                          <div
                            id={rowId(c.cluster)}
                            role="option"
                            aria-selected={sel() === i()}
                            data-cluster={c.cluster}
                            class="set-row al-ov-row"
                            classList={{ "set-sel": sel() === i() }}
                            onClick={(e) => {
                              setSel(i());
                              if (!(e.target as HTMLElement).closest("button")) focusList();
                            }}
                            onDblClick={() => open(c)}
                          >
                            <span class="set-mark" aria-hidden="true">
                              {sel() === i() ? "▶" : ""}
                            </span>
                            <div class="set-id">
                              <div class="set-head">
                                <span class="set-key">{title()}</span>
                                <Show when={c.primary}>
                                  <span class="set-src set-src-flag">primary</span>
                                </Show>
                                <span class={`set-src ${c.enabled ? "al-badge-on" : "al-badge-off"}`} data-state={c.enabled ? "on" : "off"}>
                                  {c.enabled ? "on" : "off"}
                                </span>
                                <Show when={c.open > 0}>
                                  <span class="set-tag" data-open>
                                    {c.open} open
                                  </span>
                                </Show>
                              </div>
                              <div class="set-sub">
                                <span class="set-help">
                                  {c.botName ? `Bot @${c.botName} · ` : ""}
                                  Last poll: {when(c.lastPoll)}
                                </span>
                                <span class="set-meta">
                                  {c.enabledSource === "web"
                                    ? `switch set here (${c.primary ? `deployment default ${c.deploymentEnabled ? "on" : "off"}` : "default off"})`
                                    : c.enabledSource === "deployment"
                                      ? `deployment default (${c.deploymentEnabled ? "on" : "off"})`
                                      : "default off"}
                                  {c.tokenSource === "file" ? " · bot token from deployment Secret" : ""}
                                </span>
                                <Show when={!c.tokenSet && c.tokenProblem && c.enabled && c.lastError !== c.tokenProblem}>
                                  <span class="set-problem" role="alert">
                                    Bot token: {c.tokenProblem}
                                  </span>
                                </Show>
                                <Show when={c.lastError}>
                                  <span class="set-problem" role="alert" data-last-error>
                                    Last error: {c.lastError} ({when(c.lastErrorAt)})
                                  </span>
                                </Show>
                              </div>
                            </div>
                            <span class="set-edit al-ov-summary">
                              <span class="al-ov-pill" data-bot={c.tokenSet ? "set" : "unset"}>
                                bot: <b>{c.tokenSet ? "set" : "not set"}</b>
                              </span>
                              <span class="al-ov-pill" data-group={c.linked ? "linked" : "unlinked"}>
                                group: <b>{c.linked ? c.chatTitle || "linked" : "not linked"}</b>
                              </span>
                              <span class="al-ov-pill" data-open-count>
                                open: <b>{c.open}</b>
                              </span>
                            </span>
                            <span class="set-act">
                              <span />
                              <button
                                type="button"
                                class="tool set-ico"
                                tabindex="-1"
                                data-act="open"
                                title={`Configure alerts for ${c.cluster} (Enter)`}
                                aria-label={`Configure alerts for ${c.cluster}`}
                                onMouseDown={(e) => e.preventDefault()}
                                onClick={() => {
                                  setSel(i());
                                  open(c);
                                }}
                              >
                                ⚙
                              </button>
                              <button
                                type="button"
                                class="tool set-ico"
                                tabindex="-1"
                                data-act="refresh"
                                title="Refresh cluster alerts status (r)"
                                aria-label="Refresh alerts overview"
                                onMouseDown={(e) => e.preventDefault()}
                                onClick={() => {
                                  setSel(i());
                                  void load(false).then(() => env.flash("alerts refreshed"));
                                }}
                              >
                                ↻
                              </button>
                            </span>
                          </div>
                        );
                      }}
                    </For>
                  </Show>
                </section>
              </Match>
            </Switch>
          </div>
          <div class="set-bar" role="status" aria-label="Alerts overview summary">
            <span class="set-count">{statsText()}</span>
            <span class="set-file">{"Enter opens a cluster's alerts settings"}</span>
          </div>
        </div>
      </Frame>
      <Show when={openCluster()} keyed>
        {(c) => (
          <ClusterAlertsDialog
            cluster={{ id: c.cluster, displayName: c.displayName, primary: c.primary }}
            onCancel={() => {
              setOpenCluster(null);
              focusList();
            }}
            onChanged={() => void load(false)}
            onFlash={env.flash}
          />
        )}
      </Show>
    </>
  );
}
