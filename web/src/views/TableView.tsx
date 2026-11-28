// Resource lists (top-level and drill-down) and the containers view.

import { createEffect, createMemo, createSignal, on, onCleanup, Show, type JSX } from "solid-js";
import { errorText, getObjectJson, objectPath } from "../api";
import { buildContainerRows, CONTAINER_COLS, type PodLike } from "../containers";
import { enterAction, podQueryFor, type PodQuery } from "../drill";
import { favourites } from "../favs";
import type { Binding, KeyCtx } from "../keys";
import type { ResourceInfo } from "../resources";
import { ALL_NS, formatRoute, type Route } from "../router";
import { Banner, Frame } from "../components/Frame";
import { createTableModel, type TableModel } from "../table/model";
import { VirtualTable } from "../table/VirtualTable";
import { scopeOf, useEnv, wireNs, type Env } from "./env";

const GRID_ID = "main-grid";

const SORT_COLS: Partial<Record<string, string[]>> = {
  sortName: ["NAME"],
  sortAge: ["AGE", "LAST SEEN"],
  sortStatus: ["STATUS", "PHASE", "STATE"],
  sortReady: ["READY"],
  sortRestarts: ["RESTARTS"],
};

/** Shared table keys. Returns false when the binding is not a table key. */
function tableKeys(env: Env, m: TableModel, b: Binding): boolean {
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
  env.router.navigate(r, { child: true });
}

function focusGrid() {
  queueMicrotask(() => document.getElementById(GRID_ID)?.focus({ preventScroll: true }));
}

function TableFrame(props: { m: TableModel; title: string; scope?: string; extra?: string; label: string; error?: string | null; onActivate?: () => void }): JSX.Element {
  const m = props.m;
  return (
    <Frame title={{ name: props.title, scope: props.scope, count: countText(m), filter: m.filter() || undefined, extra: props.extra }}>
      <Show when={props.error}>
        <Banner level="err">{props.error}</Banner>
      </Show>
      <Show when={m.error()}>
        {(err) => (
          <Banner level="err">
            {err().code ? `${err().code}: ` : ""}
            {err().message}
          </Banner>
        )}
      </Show>
      <Show when={m.loading() && !m.error() && !props.error}>
        <Banner level="info">Loading… {m.total() > 0 ? `${m.total()} rows` : ""}</Banner>
      </Show>
      <VirtualTable model={m} id={GRID_ID} label={props.label} onActivate={() => props.onActivate?.()} />
    </Frame>
  );
}

export function ResourceList(props: { route: Route; res: ResourceInfo }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const drill = () => props.route.view === "pods";
  const listRes = createMemo(() => (drill() ? (env.reg.byGroupResource("", "pods") ?? props.res) : props.res));
  const [query, setQuery] = createSignal<PodQuery | null>(null);
  const [qErr, setQErr] = createSignal<string | null>(null);
  const path = () => formatRoute(props.route);

  createEffect(
    on(path, () => {
      const r = props.route;
      const lr = listRes();
      let unsub: (() => void) | undefined;
      let alive = true;
      onCleanup(() => {
        alive = false;
        unsub?.();
      });
      setQErr(null);
      setQuery(null);
      let restored = false;
      const cursor = env.recallCursor(path());
      const onFrame = (f: Parameters<TableModel["apply"]>[0]) => {
        m.apply(f);
        if (!restored && cursor && !m.loading()) {
          restored = true;
          m.selectKeyWhere((row) => row.name === cursor.name && row.ns === cursor.ns);
        }
      };
      if (!drill()) {
        const ns = lr.namespaced ? wireNs(r.ns) : "";
        m.clear(lr.namespaced && r.ns === ALL_NS);
        unsub = env.ws.subscribe(lr.gvr, ns, onFrame);
        focusGrid();
        return;
      }
      m.clear(false);
      getObjectJson(objectPath(props.res, wireNs(r.ns), r.name!))
        .then(({ object }) => {
          if (!alive) return;
          const q = podQueryFor(props.res, object as Parameters<typeof podQueryFor>[1]);
          if ("error" in q) {
            setQErr(q.error);
            m.apply({ id: "", t: "rows", rows: [] });
            return;
          }
          setQuery(q);
          m.clear(q.ns === "");
          unsub = env.ws.subscribe(lr.gvr, q.ns, onFrame, { labelSelector: q.labelSelector, fieldSelector: q.fieldSelector });
        })
        .catch((e) => {
          if (!alive) return;
          setQErr(`cannot read ${props.res.kind} ${r.name}: ${errorText(e)}`);
          m.apply({ id: "", t: "rows", rows: [] });
          env.flash(errorText(e), "err");
        });
      focusGrid();
    }),
  );

  const isPods = () => listRes().group === "" && listRes().resource === "pods";
  const ctxs = createMemo<KeyCtx[]>(() => {
    const c: KeyCtx[] = ["global", "nav", "table", "res"];
    if (!drill() && listRes().namespaced) c.push("nsKeys");
    if (isPods()) c.push("pod");
    return c;
  });

  const enterLabel = (): string => {
    switch (enterAction(listRes())) {
      case "containers":
        return "Containers";
      case "pods":
        return "Pods";
      case "switchNs":
        return "Switch namespace (pods)";
      case "logs":
        return "Logs";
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
    const a = enterAction(listRes());
    if (a === "switchNs") {
      // A child, as in k9s: Esc returns to the namespaces list.
      env.rememberCursor(path(), row.ns, row.name);
      env.router.navigate({ ns: row.name, resource: "pods" }, { child: true });
      return;
    }
    child(row, a === "containers" ? "containers" : a === "pods" ? "pods" : "describe");
  }

  function act(b: Binding, e: KeyboardEvent) {
    if (tableKeys(env, m, b)) return;
    const row = m.selectedRow();
    switch (b.action) {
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
      case "shell":
        if (!row) return;
        env.rememberCursor(path(), row.ns, row.name);
        return openShell(env, { ns: row.ns, resource: "pods", name: row.name, view: "shell" });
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
      labels: { select: enterLabel() },
      helpTitle: listRes().title,
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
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
    <TableFrame
      m={m}
      title={listRes().title}
      scope={scope()}
      extra={extra()}
      label={`${listRes().title}${scope() ? " in " + scope() : ""}`}
      error={qErr()}
      onActivate={activate}
    />
  );
}

export function ContainersList(props: { route: Route }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [err, setErr] = createSignal<string | null>(null);
  const ns = () => wireNs(props.route.ns);
  const pod = () => props.route.name!;
  const path = () => formatRoute(props.route);

  createEffect(
    on(path, () => {
      let alive = true;
      let timer: ReturnType<typeof setTimeout> | undefined;
      let inflight = false;
      let again = false;
      m.clear(false);
      setErr(null);
      const p = objectPath({ group: "", version: "v1", resource: "pods" }, ns(), pod());
      const cursor = env.recallCursor(path());
      let first = true;
      const load = () => {
        if (inflight) {
          again = true;
          return;
        }
        inflight = true;
        getObjectJson<PodLike>(p)
          .then(({ object }) => {
            if (!alive) return;
            const sel = m.selectedRow();
            m.apply({ id: "", t: "cols", cols: CONTAINER_COLS });
            m.apply({ id: "", t: "rows", rows: buildContainerRows(object) });
            const want = sel ?? (first && cursor ? { ns: cursor.ns, name: cursor.name } : undefined);
            if (want) m.selectKeyWhere((r) => r.name === want.name);
            first = false;
            setErr(null);
          })
          .catch((e) => {
            if (!alive) return;
            setErr(`cannot read pod ${pod()}: ${errorText(e)}`);
            if (first) m.apply({ id: "", t: "rows", rows: [] });
          })
          .finally(() => {
            inflight = false;
            if (again && alive) {
              again = false;
              timer = setTimeout(load, 1000);
            }
          });
      };
      load();
      // Live updates: the pod's table row changes trigger a (throttled) re-read.
      const unsub = env.ws.subscribe(
        "v1/pods",
        ns(),
        (f) => {
          if (f.t === "diff" && !timer) timer = setTimeout(() => ((timer = undefined), load()), 1000);
        },
        { fieldSelector: `metadata.name=${pod()}` },
      );
      onCleanup(() => {
        alive = false;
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
    if (tableKeys(env, m, b)) return;
    switch (b.action) {
      case "select":
      case "logs":
        return forContainer("logs");
      case "prevLogs":
        return forContainer("logs", true);
      case "shell":
        return forContainer("shell");
    }
  }

  createEffect(() => {
    env.setView({
      ctxs: ["global", "nav", "table", "pod"],
      labels: { select: "Logs" },
      helpTitle: "Containers",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
    });
  });

  return <TableFrame m={m} title="Containers" scope={`${ns() ? ns() + "/" : ""}${pod()}`} label={`Containers of ${pod()}`} error={err()} onActivate={() => forContainer("logs")} />;
}
