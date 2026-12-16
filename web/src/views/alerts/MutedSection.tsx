import { createMemo, createSignal, For, Show, type JSX } from "solid-js";
import { errorText } from "../../api";
import { withStepUp } from "../../auth/stepup";
import { Select } from "../../components/Select";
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
  const objectOptions = createMemo(() => [
    { value: "", label: "Choose an open alert" },
    ...openObjects().map((obj) => ({ value: objectKey(obj), label: `${objectName(obj)} · ${kindTitle(obj.kind)}` })),
  ]);
  const durationOptions = createMemo(() => {
    const opts: { value: MuteDuration; label: string }[] = [
      { value: "1h", label: "1 hour" },
      { value: "1d", label: "1 day" },
    ];
    if (selected()?.kind !== "security") opts.push({ value: "resolved", label: "Until resolved" });
    return opts;
  });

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
          <Select
            class="set-input"
            aria-label="Alert to mute"
            value={key()}
            disabled={busy()}
            options={objectOptions()}
            onChange={(v) => {
              setKey(v);
              setDuration("1h");
            }}
          />
          <Select
            class="set-input"
            aria-label="Mute duration"
            value={duration()}
            disabled={busy()}
            options={durationOptions()}
            onChange={(v) => setDuration(v as MuteDuration)}
          />
          <button
            type="button"
            class="btn"
            disabled={!selected() || busy()}
            onClick={() => {
              const obj = selected();
              if (obj) void apply(obj, duration());
            }}
          >
            &lt;Mute&gt;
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
