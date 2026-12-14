import { createSignal, For, Show, type JSX } from "solid-js";
import { errorText } from "../../api";
import { withStepUp } from "../../auth/stepup";
import { muteClusterAlert, unmuteClusterAlert, type AlertObject, type MuteDuration } from "./api";
import { kindTitle, when } from "./shared";
import type { AlertsPanelStore } from "./store";

function objectName(obj: AlertObject): string {
  return obj.namespace ? `${obj.namespace}/${obj.name}` : obj.name;
}

function objectKey(obj: AlertObject): string {
  return `${obj.kind}|${objectName(obj)}`;
}

export function MutedSection(props: { cluster: string; store: AlertsPanelStore }): JSX.Element {
  const [key, setKey] = createSignal("");
  const [duration, setDuration] = createSignal<MuteDuration>("1h");
  const [busy, setBusy] = createSignal(false);
  const openObjects = () => props.store.view()?.openObjects ?? [];
  const muted = () => props.store.view()?.muted ?? [];
  const selected = () => openObjects().find((obj) => objectKey(obj) === key());

  async function apply(obj: AlertObject, duration?: MuteDuration) {
    if (busy()) return;
    setBusy(true);
    const body = { kind: obj.kind, namespace: obj.namespace, name: obj.name };
    try {
      if (duration) {
        await withStepUp(() => muteClusterAlert(props.cluster, { ...body, duration }));
        setKey("");
        setDuration("1h");
      } else {
        await withStepUp(() => unmuteClusterAlert(props.cluster, body));
      }
      await props.store.load(false);
      props.store.flash(`${duration ? "Muted" : "Unmuted"} ${objectName(obj)}`, "ok");
    } catch (e) {
      props.store.flash(errorText(e), "err");
    } finally {
      setBusy(false);
    }
  }

  return (
    <section class="set-group" aria-label="Muted alerts">
      <h3 class="set-group-title">MUTED ({muted().length})</h3>
      <Show when={props.store.view()?.enabled && openObjects().length > 0}>
        <div class="al-mute-controls">
          <select
            class="set-input"
            aria-label="Alert to mute"
            value={key()}
            disabled={busy()}
            onChange={(e) => {
              setKey(e.currentTarget.value);
              setDuration("1h");
            }}
          >
            <option value="">Choose an open alert</option>
            <For each={openObjects()}>
              {(obj) => <option value={objectKey(obj)}>{objectName(obj)} · {kindTitle(obj.kind)}</option>}
            </For>
          </select>
          <select
            class="set-input"
            aria-label="Mute duration"
            value={duration()}
            disabled={busy()}
            onChange={(e) => setDuration(e.currentTarget.value as MuteDuration)}
          >
            <option value="1h">1 hour</option>
            <option value="1d">1 day</option>
            <Show when={selected()?.kind !== "security"}>
              <option value="resolved">Until resolved</option>
            </Show>
          </select>
          <button
            type="button"
            class="btn"
            disabled={!selected() || busy()}
            onClick={() => {
              const obj = selected();
              if (obj) void apply(obj, duration());
            }}
          >
            Mute
          </button>
        </div>
      </Show>
      <Show when={muted().length > 0} fallback={<p class="set-note">No muted alerts.</p>}>
        <table class="al-table al-log">
          <thead>
            <tr>
              <th scope="col">Object</th>
              <th scope="col">Kind</th>
              <th scope="col">Until</th>
              <th scope="col">By</th>
              <th scope="col">Action</th>
            </tr>
          </thead>
          <tbody>
            <For each={muted()}>
              {(m) => (
                <tr>
                  <td>{objectName(m)}</td>
                  <td>{kindTitle(m.kind)}</td>
                  <td>{m.until ? when(m.until) : "Until resolved"}</td>
                  <td>{m.by}</td>
                  <td>
                    <button type="button" class="btn" disabled={busy()} onClick={() => void apply(m)}>
                      Unmute
                    </button>
                  </td>
                </tr>
              )}
            </For>
          </tbody>
        </table>
      </Show>
    </section>
  );
}
