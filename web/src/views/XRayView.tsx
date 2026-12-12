// The xray of a workload (shift-x on its list, or :xray <resource>): what it owns down to
// the containers, and the ConfigMaps, Secrets, claims and ServiceAccount its pods name.
// Read-only, read again every few seconds without counting as user activity.

import { createEffect, createSignal, on, onCleanup, type JSX } from "solid-js";
import { errorText, getXRay } from "../api";
import { Banner } from "../components/Frame";
import { favourites } from "../favs";
import type { Binding, KeyCtx } from "../keys";
import { XRAY_RES } from "../names";
import type { ResourceInfo } from "../resources";
import { ALL_NS, formatRoute, type Route } from "../router";
import { createTableModel } from "../table/model";
import { xrayCols, xrayRows, type XEntry } from "../xray";
import { scopeOf, useEnv } from "./env";
import { focusGrid, openShell, tableKeys, TableFrame } from "./TableView";

const REFRESH_MS = 5_000;
/** A whole resource lists much more, so it is read less often. */
const REFRESH_ALL_MS = 15_000;

export function XRayView(props: { route: Route; res: ResourceInfo }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [err, setErr] = createSignal<string | null>(null);
  const [cut, setCut] = createSignal(false);
  let entries = new Map<string, XEntry>();
  // The whole-resource xray (:xray deploy) has no object of its own.
  const name = () => (props.route.resource === XRAY_RES ? undefined : props.route.name);
  const path = () => formatRoute(props.route);
  const withNs = () => props.route.ns === "_all";
  const scope = () => (name() ? `${props.route.ns}/${name()}` : scopeOf(props.route.ns));

  createEffect(
    on(path, () => {
      let alive = true;
      let timer: ReturnType<typeof setTimeout> | undefined;
      let shown = "";
      let restored = false;
      const cursor = env.recallCursor(path());
      m.clear(false);
      setErr(null);
      const later = () => {
        // A hidden tab is not read for.
        timer = setTimeout(() => (document.hidden ? later() : load(true)), name() ? REFRESH_MS : REFRESH_ALL_MS);
      };
      const load = (background: boolean) => {
        getXRay(props.res, props.route.ns, name(), { background })
          .then((tree) => {
            if (!alive) return;
            setErr(null);
            const text = JSON.stringify(tree);
            if (text === shown) return;
            shown = text;
            const r = xrayRows(tree, withNs());
            entries = r.entries;
            setCut(!!tree.truncated);
            const sel = m.selectedKey();
            m.apply({ id: "", t: "cols", cols: xrayCols(withNs()) });
            m.apply({ id: "", t: "rows", rows: r.rows });
            if (!restored && cursor) m.selectKeyWhere((row) => row.name === cursor.name);
            else if (!restored && r.focusKey) m.selectKeyWhere((row) => row.uid === r.focusKey);
            else if (sel) m.selectKeyWhere((row) => row.uid === sel);
            restored = true;
          })
          .catch((e) => {
            if (!alive) return;
            setErr(`cannot read the xray: ${errorText(e)}`);
            if (!shown) m.apply({ id: "", t: "rows", rows: [] });
          })
          .finally(() => {
            if (alive) later();
          });
      };
      load(false);
      onCleanup(() => {
        alive = false;
        clearTimeout(timer);
      });
      focusGrid();
    }),
  );

  /** The line under the cursor, with the resource that serves it. */
  function selected() {
    const key = m.selectedKey();
    const e = key ? entries.get(key) : undefined;
    if (!e) return undefined;
    const n = e.node;
    const res = n.resource ? env.reg.byGroupResource(n.group ?? "", n.resource) : undefined;
    return { e, n, res };
  }

  function open(route: Route) {
    env.rememberCursor(path(), "", m.selectedRow()?.name ?? "");
    env.router.navigate(route, { child: true });
  }

  /** The pod of the line: itself, or the one a container belongs to; with the container's name. */
  function podTarget(): { ns: string; name: string; container?: string } | undefined {
    const s = selected();
    if (!s) return undefined;
    if (s.n.kind === "Pod") return { ns: s.n.ns!, name: s.n.name };
    return s.e.pod ? { ns: s.e.pod.ns!, name: s.e.pod.name, container: s.n.name } : undefined;
  }

  function view(v: "describe" | "yaml" | "containers") {
    const s = selected();
    if (!s?.res) {
      const msg = s?.e.pod
        ? "a container has no object of its own: l shows its logs"
        : s?.n.kind === "Node"
          ? "no access to this node"
          : "no object on this line";
      return env.flash(msg, "warn");
    }
    open({ ns: s.n.ns || "_", resource: s.res.urlName, name: s.n.name, view: v });
  }

  function logs(previous: boolean) {
    const t = podTarget();
    if (!t) return env.flash("logs exist only for pods and containers", "warn");
    open({ ns: t.ns, resource: "pods", name: t.name, view: "logs", ...(t.container ? { container: t.container } : {}), ...(previous ? { previous } : {}) });
  }

  function act(b: Binding, e: KeyboardEvent) {
    // The tree keeps its order.
    if (b.action.startsWith("sort")) return env.flash("the xray keeps its tree order", "warn");
    if (tableKeys(env, m, b)) return;
    switch (b.action) {
      case "nsFav": {
        if (name() !== undefined) return;
        const favs = favourites();
        const i = Number(e.key);
        const target = favs[i];
        if (target === undefined) return void env.flash(`no namespace on <${i}>`, "warn");
        env.router.navigate({ ns: target === "" ? ALL_NS : target, resource: XRAY_RES, name: props.route.name });
        return;
      }
      case "select": {
        const s = selected();
        if (s?.e.pod) return logs(false);
        return view(s?.n.kind === "Pod" ? "containers" : "describe");
      }
      case "describe":
      case "yaml":
        return view(b.action);
      case "logs":
      case "prevLogs":
        return logs(b.action === "prevLogs");
      case "shell": {
        const t = podTarget();
        if (!t) return env.flash("a shell exists only for pods and containers", "warn");
        env.rememberCursor(path(), "", m.selectedRow()?.name ?? "");
        return openShell(env, { ns: t.ns, resource: "pods", name: t.name, view: "shell", ...(t.container ? { container: t.container } : {}) });
      }
    }
  }

  createEffect(() => {
    const ctxs: KeyCtx[] = name() === undefined ? ["global", "nav", "table", "res", "nsKeys", "pod"] : ["global", "nav", "table", "res", "pod"];
    env.setView({
      ctxs,
      labels: { select: "View" },
      helpTitle: "XRay",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
      hidden: ["wide", "sortName", "sortAge", "sortStatus", "sortReady", "sortRestarts", "debug"],
    });
  });

  return (
    <TableFrame
      m={m}
      title="XRay"
      scope={scope()}
      extra={`<${props.res.kind.toLowerCase()}>`}
      label={`XRay of ${props.res.title} ${scope() ?? ""}`}
      error={err()}
      rowState={(k) => entries.get(k)?.state}
      bar={cut() ? <Banner level="warn">The tree is cut at its limit: narrow it to one namespace or one object.</Banner> : undefined}
    />
  );
}
