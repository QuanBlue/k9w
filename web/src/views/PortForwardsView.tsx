// :pf, the person's active port forwards (k9s port-forwards): ctrl-d or Delete
// stops one, Enter shows the link of one made in this tab. Its own chunk.

import { batch, createEffect, createSignal, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ApiError, errorText, listPortForwards, stopPortForward, type PortForward } from "../api";
import { ConfirmDialog } from "../components/Dialogs";
import { LinkDialog } from "../components/PortForwardDialog";
import type { Binding } from "../keys";
import { FORWARD_COLS, forwardRows, linkOf } from "../portforward";
import { createTableModel } from "../table/model";
import { useEnv } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";

const REFRESH_MS = 3_000;

export default function PortForwardsView(): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  const [err, setErr] = createSignal<string | null>(null);
  const [limit, setLimit] = createSignal("");
  const [stopping, setStopping] = createSignal<PortForward | null>(null);
  const [showing, setShowing] = createSignal<{ forward: PortForward; url: string } | null>(null);
  let list: PortForward[] = [];
  let timer: ReturnType<typeof setTimeout> | undefined;
  let alive = true;
  let latest = 0;

  // background: a refresh of its own, which is not user activity.
  async function load(background: boolean) {
    const mine = ++latest;
    clearTimeout(timer);
    try {
      const r = await listPortForwards({ background });
      if (!alive || mine !== latest) return;
      list = r.forwards;
      batch(() => {
        m.apply({ id: "", t: "cols", cols: FORWARD_COLS });
        m.apply({ id: "", t: "rows", rows: forwardRows(list) });
      });
      setLimit(`<${list.length} of ${r.limit}>`);
      setErr(null);
    } catch (e) {
      if (!alive || mine !== latest) return;
      setErr(`cannot list the port forwards: ${errorText(e)}`);
      if (m.loading()) m.apply({ id: "", t: "rows", rows: [] });
    }
    timer = setTimeout(() => void load(true), REFRESH_MS);
  }

  m.clear(true);
  onMount(() => {
    void load(false);
    focusGrid();
  });
  onCleanup(() => {
    alive = false;
    clearTimeout(timer);
    m.dispose();
  });

  const selected = () => {
    const row = m.selectedRow();
    return row && list.find((f) => f.id === row.uid);
  };
  const name = (f: PortForward) => `${f.namespace}/${f.pod}:${f.port}`;

  async function stop(f: PortForward) {
    setStopping(null);
    focusGrid();
    try {
      await stopPortForward(f.id);
      env.flash(`stopped the port forward to ${name(f)}`);
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) env.flash(`the port forward to ${name(f)} had ended already`, "warn");
      else env.flash(`cannot stop the port forward to ${name(f)}: ${errorText(e)}`, "err");
    }
    void load(false);
  }

  function act(b: Binding) {
    if (tableKeys(env, m, b)) return;
    const f = selected();
    if (!f) return;
    if (b.action === "delete") setStopping(f);
    if (b.action === "select") {
      const url = linkOf(f.id);
      if (url) setShowing({ forward: f, url });
      else env.flash("the link is shown only when a forward is started, in the tab that started it: stop this one and start another", "warn");
    }
  }

  createEffect(() => {
    env.setView({
      ctxs: ["global", "nav", "table", "pfview"],
      labels: { select: "Link" },
      helpTitle: "Port Forwards",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
    });
  });

  return (
    <>
      <TableFrame
        m={m}
        title="PortForwards"
        extra={limit()}
        label="Port forwards"
        error={err()}
        onActivate={() => act({ action: "select" } as Binding)}
        bar={<p class="pf-bar">&lt;shift-f&gt; on a pod, container or service starts a forward. It ends after 15 minutes without traffic, and when you sign out or verify a new two-factor code.</p>}
      />
      <Show when={stopping()} keyed>
        {(f) => (
          <ConfirmDialog
            title="Stop port forward"
            confirmLabel="Stop"
            message={<p>Stop the port forward to {name(f)}? Its link stops working.</p>}
            onCancel={() => {
              setStopping(null);
              focusGrid();
            }}
            onConfirm={() => void stop(f)}
          />
        )}
      </Show>
      <Show when={showing()} keyed>
        {(s) => (
          <LinkDialog
            forward={s.forward}
            url={s.url}
            onClose={() => {
              setShowing(null);
              focusGrid();
            }}
          />
        )}
      </Show>
    </>
  );
}
