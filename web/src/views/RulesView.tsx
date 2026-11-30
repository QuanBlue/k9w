// The rules of a Role or ClusterRole as a resource x verb matrix (k9s :rbac). The role is read
// through the object API with the user's identity, and read again (throttled) when the watch
// reports a change to it.

import { createEffect, createSignal, on, onCleanup, type JSX } from "solid-js";
import { errorText, getObjectJson, objectPath } from "../api";
import type { Binding } from "../keys";
import { RBAC_COLS, rbacRows, verbClass, type PolicyRule } from "../rbac";
import type { ResourceInfo } from "../resources";
import { formatRoute, type Route } from "../router";
import { createTableModel } from "../table/model";
import { useEnv, wireNs } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";

export function RulesView(props: { route: Route; res: ResourceInfo }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [err, setErr] = createSignal<string | null>(null);
  const ns = () => wireNs(props.route.ns);
  const role = () => props.route.name!;
  const path = () => formatRoute(props.route);
  const scope = () => (ns() ? `${ns()}/${role()}` : role());

  createEffect(
    on(path, () => {
      let alive = true;
      let timer: ReturnType<typeof setTimeout> | undefined;
      let inflight = false;
      let again = false;
      m.clear(false);
      setErr(null);
      const p = objectPath(props.res, ns(), role());
      let first = true;
      // background: a re-read the watch triggered, which is not user activity.
      const load = (background: boolean) => {
        if (inflight) {
          again = true;
          return;
        }
        inflight = true;
        getObjectJson<{ rules?: PolicyRule[] }>(p, { background })
          .then(({ object }) => {
            if (!alive) return;
            const sel = m.selectedRow();
            m.apply({ id: "", t: "cols", cols: RBAC_COLS });
            m.apply({ id: "", t: "rows", rows: rbacRows(object?.rules) });
            if (sel) m.selectKeyWhere((r) => r.uid === sel.uid);
            first = false;
            setErr(null);
          })
          .catch((e) => {
            if (!alive) return;
            setErr(`cannot read ${props.res.kind} ${scope()}: ${errorText(e)}`);
            if (first) m.apply({ id: "", t: "rows", rows: [] });
          })
          .finally(() => {
            inflight = false;
            if (again && alive) {
              again = false;
              timer = setTimeout(() => load(true), 1000);
            }
          });
      };
      load(false);
      const unsub = env.ws.subscribe(
        props.res.gvr,
        ns(),
        (f) => {
          if (f.t === "diff" && !timer) timer = setTimeout(() => ((timer = undefined), load(true)), 1000);
        },
        { fieldSelector: `metadata.name=${role()}` },
      );
      onCleanup(() => {
        alive = false;
        clearTimeout(timer);
        unsub();
      });
      focusGrid();
    }),
  );

  function act(b: Binding) {
    if (tableKeys(env, m, b)) return;
    if (b.action === "describe" || b.action === "yaml") {
      env.router.navigate({ ns: props.route.ns, resource: props.route.resource, name: role(), view: b.action }, { child: true });
    }
  }

  createEffect(() => {
    env.setView({
      ctxs: ["global", "nav", "table", "res"],
      helpTitle: "Rules",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
      hidden: ["select"],
    });
  });

  return <TableFrame m={m} title="Rbac" scope={scope()} label={`Rules of ${props.res.kind} ${scope()}`} error={err()} cellClass={verbClass} />;
}
