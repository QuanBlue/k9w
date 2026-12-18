// SILENCES section: the silences of the cluster from Alertmanager API v2, New silence, Expire.
// It replaces the Muted section; muting a whole object (kind and name) stays below, as it was.

import { createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { errorText } from "../../api";
import { InfoTip } from "../../components/InfoTip";
import { Select } from "../../components/Select";
import { expireV2Silence, listV2Silences, routeMissing, type SilenceState, type V2Silence } from "./amApi";
import { SilenceDialog } from "./SilenceDialog";
import { silenceMatchersText } from "./silence";
import { when } from "./shared";
import type { AlertsPanelStore } from "./store";

const REFRESH_MS = 15_000;
const STATE_ORDER: Record<SilenceState, number> = { active: 0, pending: 1, expired: 2 };

export function SilencesSection(props: { cluster: string; store: AlertsPanelStore }): JSX.Element {
  const [list, setList] = createSignal<V2Silence[] | null>(null);
  const [problem, setProblem] = createSignal("");
  const [missing, setMissing] = createSignal(false);
  const [adding, setAdding] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [show, setShow] = createSignal<"live" | "all">("live");
  let alive = true;

  async function load(background: boolean) {
    try {
      const l = await listV2Silences(props.cluster, { background });
      if (!alive) return;
      setList([...l].sort((a, b) => STATE_ORDER[a.status.state] - STATE_ORDER[b.status.state] || a.endsAt.localeCompare(b.endsAt)));
      setProblem("");
      setMissing(false);
    } catch (e) {
      if (!alive) return;
      if (routeMissing(e)) setMissing(true);
      else setProblem(errorText(e));
    }
  }

  onMount(() => {
    void load(false);
    const t = setInterval(() => void load(true), REFRESH_MS);
    onCleanup(() => {
      alive = false;
      clearInterval(t);
    });
  });

  const shown = () => (list() ?? []).filter((s) => show() === "all" || s.status.state !== "expired");
  const live = () => (list() ?? []).filter((s) => s.status.state !== "expired").length;

  async function expire(s: V2Silence) {
    if (busy()) return;
    setBusy(true);
    try {
      await expireV2Silence(props.cluster, s.id);
      await load(false);
      props.store.flash(`expired the silence of ${silenceMatchersText(s) || s.id}`, "ok");
    } catch (e) {
      props.store.flash(errorText(e), "err");
    } finally {
      setBusy(false);
    }
  }

  return (
    <section class="set-group" aria-label="Silences">
      <h3 class="set-group-title">
        SILENCES ({live()})
        <InfoTip
          id="am-help-silences"
          label="Info for silences"
          text="A silence mutes alerts whose labels match its matchers, for a time. Silenced alerts are still kept and shown, but nothing is sent. The same silences are in amtool, Grafana and :alerts."
        />
      </h3>
      <Show when={!missing()} fallback={<p class="set-note" role="note">Silences are not available on this server.</p>}>
        <Show when={problem()}>
          <p class="set-problem" role="alert">{problem()}</p>
        </Show>
        <div class="al-mute-controls">
          <button type="button" class="btn" onClick={() => setAdding(true)}>
            &lt;New silence&gt;
          </button>
          <Select
            class="set-input"
            aria-label="Silences shown"
            value={show()}
            options={[
              { value: "live", label: "active and pending" },
              { value: "all", label: "all, with expired" },
            ]}
            onChange={(v) => setShow(v as "live" | "all")}
          />
        </div>
        <Show when={list()} fallback={<p class="set-note">Loading silences…</p>}>
          <Show when={shown().length > 0} fallback={<p class="set-note">No silences.</p>}>
            <table class="al-table al-log" aria-label="Silences">
              <thead>
                <tr>
                  <th scope="col">State</th>
                  <th scope="col">Matchers</th>
                  <th scope="col">Starts</th>
                  <th scope="col">Ends</th>
                  <th scope="col">By</th>
                  <th scope="col">Comment</th>
                  <th scope="col">Action</th>
                </tr>
              </thead>
              <tbody>
                <For each={shown()}>
                  {(s) => (
                    <tr data-silence={s.id} classList={{ "am-expired": s.status.state === "expired" }}>
                      <td>{s.status.state}</td>
                      <td>
                        <code>{silenceMatchersText(s)}</code>
                      </td>
                      <td>{when(s.startsAt)}</td>
                      <td>{when(s.endsAt)}</td>
                      <td>{s.createdBy}</td>
                      <td>{s.comment}</td>
                      <td>
                        <Show when={s.status.state !== "expired"}>
                          <button type="button" class="btn" disabled={busy()} onClick={() => void expire(s)}>
                            &lt;Expire&gt;
                          </button>
                        </Show>
                      </td>
                    </tr>
                  )}
                </For>
              </tbody>
            </table>
          </Show>
        </Show>
      </Show>
      <Show when={adding()}>
        <SilenceDialog
          cluster={props.cluster}
          flash={props.store.flash}
          onClose={() => setAdding(false)}
          onCreated={() => {
            setAdding(false);
            void load(false);
          }}
        />
      </Show>
    </section>
  );
}
