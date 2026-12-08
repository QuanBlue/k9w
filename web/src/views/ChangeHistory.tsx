// The change history of an object (shift-h on its list): when it changed, who changed it, and
// what. The diff under the table is that of the version under the cursor against the one before.
// r restores it, after showing what that would change. Fetched over HTTP and re-read now and then.

import { createEffect, createMemo, createSignal, For, on, onCleanup, Show, type JSX } from "solid-js";
import { unifiedDiff, type DiffLine } from "../ai/diff";
import { errorText, objectPath } from "../api";
import { withStepUp } from "../auth/stepup";
import { CHANGE_COLS, changeRows, getHistory, historyNote, restoreVersion, timeText, type ObjectHistory, type ObjectVersion } from "../changes";
import { ConfirmDialog } from "../components/Dialogs";
import type { Binding } from "../keys";
import type { ResourceInfo } from "../resources";
import { formatRoute, type Route } from "../router";
import { createTableModel } from "../table/model";
import { disabledReason, writeErrorText } from "../writes";
import { useEnv, wireNs } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";
import "./changes.css";

const REFRESH_MS = 15_000;

function Diff(props: { lines: DiffLine[]; label: string; ref?: (el: HTMLPreElement) => void }): JSX.Element {
  return (
    <pre ref={(el) => props.ref?.(el)} class="chg-diff" tabindex="0" aria-label={props.label}>
      <For each={props.lines}>
        {(l) => (
          <div classList={{ "dl-add": l.kind === "+", "dl-del": l.kind === "-", "dl-hunk": l.kind === "@" }}>
            {l.kind === "@" ? l.text : l.kind + l.text}
          </div>
        )}
      </For>
    </pre>
  );
}

export default function ChangeHistory(props: { route: Route; res: ResourceInfo }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [err, setErr] = createSignal<string | null>(null);
  const [data, setData] = createSignal<ObjectHistory | null>(null);
  const [dlg, setDlg] = createSignal<{ to: ObjectVersion; current: string; lines: DiffLine[] } | null>(null);
  const ns = () => (props.res.namespaced ? wireNs(props.route.ns) : "");
  const name = () => props.route.name!;
  const path = () => objectPath(props.res, ns(), name());
  const scope = () => (ns() ? `${ns()}/${name()}` : name());
  const what = () => `${props.res.kind} ${scope()}`;
  let reload: (() => void) | undefined;
  let diffEl: HTMLPreElement | undefined;

  createEffect(
    on(
      () => formatRoute(props.route),
      () => {
        let alive = true;
        let first = true;
        let inflight = false;
        m.clear(false);
        // Newest first.
        m.toggleSort("TIME");
        m.toggleSort("TIME");
        setErr(null);
        const load = () => {
          if (inflight) return;
          inflight = true;
          getHistory(path(), { background: !first })
            .then((h) => {
              if (!alive) return;
              const sel = m.selectedRow();
              setData(h);
              m.apply({ id: "", t: "cols", cols: CHANGE_COLS });
              m.apply({ id: "", t: "rows", rows: changeRows(ns(), h.versions) });
              const want = sel?.name ?? (first ? h.versions[0]?.id : undefined);
              if (want) m.selectKeyWhere((row) => row.name === want);
              first = false;
              setErr(null);
            })
            .catch((e) => {
              if (!alive) return;
              setErr(`cannot read the history of ${name()}: ${errorText(e)}`);
              if (first) m.apply({ id: "", t: "rows", rows: [] });
              first = false;
            })
            .finally(() => (inflight = false));
        };
        reload = load;
        load();
        const timer = setInterval(load, REFRESH_MS);
        onCleanup(() => {
          alive = false;
          clearInterval(timer);
        });
        focusGrid();
      },
    ),
  );

  /** The version under the cursor and the one it replaced. */
  const picked = createMemo(() => {
    const versions = data()?.versions ?? [];
    const i = versions.findIndex((v) => v.id === m.selectedRow()?.name);
    return i < 0 ? undefined : { v: versions[i]!, prev: versions[i + 1] };
  });

  const detail = createMemo(() => {
    const p = picked();
    if (!p) return undefined;
    const { v, prev } = p;
    if (!v.yaml) return { title: "this version was too large to keep", lines: [] as DiffLine[] };
    if (!prev?.yaml) {
      const lines = v.yaml.replace(/\n$/, "").split("\n").map((text): DiffLine => ({ kind: " ", text }));
      return { title: `the object at ${timeText(v.time)}`, lines };
    }
    return { title: `changes of ${timeText(v.time)}`, lines: unifiedDiff(prev.yaml, v.yaml) };
  });

  function restoreKey() {
    const off = disabledReason("restore", props.res, env.me.features);
    if (off) return env.flash(off, "err");
    const h = data();
    const p = picked();
    if (!h || !p) return;
    if (!h.restorable || !h.current) return env.flash(`${what()} cannot be restored from its history`, "warn");
    if (!p.v.yaml) return env.flash("this version was too large to keep and cannot be restored", "warn");
    if (p.v.hash === h.current.hash) return env.flash("the object already is as in this version", "warn");
    setDlg({ to: p.v, current: h.current.hash, lines: unifiedDiff(h.current.yaml, p.v.yaml) });
  }

  function closeDlg() {
    setDlg(null);
    focusGrid();
  }

  async function restore(to: ObjectVersion, current: string) {
    closeDlg();
    try {
      await withStepUp(() => restoreVersion(path(), to.id, current));
      env.flash(`restored ${what()} to the version of ${timeText(to.time)}`);
    } catch (e) {
      env.flash(writeErrorText("restore", e), "err");
    }
    reload?.();
  }

  function act(b: Binding) {
    if (b.action === "sortName") {
      m.toggleSort("TIME");
      env.flash(`sorted by TIME ${m.sort().desc ? "descending" : "ascending"}`);
      return;
    }
    if (tableKeys(env, m, b)) return;
    switch (b.action) {
      case "select":
        // The diff takes the focus, so the arrows scroll it.
        diffEl?.focus?.();
        return;
      case "restore":
        return restoreKey();
    }
  }

  createEffect(() => {
    env.setView({
      ctxs: ["global", "nav", "table", "changeshist"],
      labels: { select: "Scroll diff", sortName: "Sort Time" },
      helpTitle: "Change history",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
      hidden: data()?.restorable === false || disabledReason("restore", props.res, env.me.features) ? ["restore"] : [],
    });
  });

  const note = () => {
    const h = data();
    return h ? historyNote(h, props.res.resource) : null;
  };

  return (
    <>
      <TableFrame
        m={m}
        title="Change history"
        scope={scope()}
        label={`Change history of ${name()}`}
        error={err()}
        bar={
          <Show when={note()}>
            <div class="chg-note">{note()}</div>
          </Show>
        }
        foot={
          <Show when={detail()}>
            {(d) => (
              <div class="chg-detail">
                <div class="chg-title">{d().title}</div>
                <Diff ref={(el) => (diffEl = el)} lines={d().lines} label="Diff against the previous version" />
              </div>
            )}
          </Show>
        }
      />
      <Show when={dlg()} keyed>
        {(d) => (
          <ConfirmDialog
            title="Restore"
            danger
            confirmLabel="Restore"
            message={
              <>
                <p>
                  Restore {what()} to the version of {timeText(d.to.time)}?
                </p>
                <Diff lines={d.lines} label="Diff from the object as it is to that version" />
                <p class="confirm-warn">The object is updated: its labels, annotations and spec or data become those of that version.</p>
              </>
            }
            onCancel={closeDlg}
            onConfirm={() => void restore(d.to, d.current)}
          />
        )}
      </Show>
    </>
  );
}
