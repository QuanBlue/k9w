// The rules of a Role or ClusterRole as a resource x verb matrix (k9s :rbac). The role is read
// through the object API with the user's identity, and read again (throttled) when the watch
// reports a change to it.

import { createEffect, createSignal, on, onCleanup, type JSX } from "solid-js";
import { getObjectJson, objectPath } from "../api";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { withRetryCtx, type Binding } from "../keys";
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
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const ns = () => wireNs(props.route.ns);
  const role = () => props.route.name!;
  const path = () => formatRoute(props.route);
  const scope = () => (ns() ? `${ns()}/${role()}` : role());
  let retryLoad: (() => void) | undefined;

  createEffect(
    on(path, () => {
      let alive = true;
      let timer: ReturnType<typeof setTimeout> | undefined;
      let ctrl: AbortController | undefined;
      let inflight = false;
      let again = false;
      m.clear(false);
      setProblem(null);
      const p = objectPath(props.res, ns(), role());
      let first = true;
      // background: a re-read the watch triggered, which is not user activity.
      const load = (background: boolean) => {
        if (inflight) {
          again = true;
          return;
        }
        inflight = true;
        ctrl?.abort();
        const c = new AbortController();
        ctrl = c;
        getObjectJson<{ rules?: PolicyRule[] }>(p, { background, signal: c.signal })
          .then(({ object }) => {
            if (!alive || c.signal.aborted) return;
            const sel = m.selectedRow();
            m.apply({ id: "", t: "cols", cols: RBAC_COLS });
            m.apply({ id: "", t: "rows", rows: rbacRows(object?.rules) });
            if (sel) m.selectKeyWhere((r) => r.uid === sel.uid);
            first = false;
            setProblem(null);
          })
          .catch((e) => {
            if (!alive || c.signal.aborted || isAbortError(e)) return;
            setProblem(classifyApiError(e, { prefix: `cannot read ${props.res.kind} ${scope()}: `, retrying: !first }));
            if (first) m.apply({ id: "", t: "rows", rows: [] });
          })
          .finally(() => {
            if (ctrl === c) ctrl = undefined;
            inflight = false;
            if (again && alive) {
              again = false;
              timer = setTimeout(() => load(true), 1000);
            }
          });
      };
      retryLoad = () => {
        setProblem(null);
        if (first) m.clear(false);
        load(false);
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
        ctrl?.abort();
        clearTimeout(timer);
        unsub();
      });
      focusGrid();
    }),
  );

  function act(b: Binding) {
    if (b.action === "retry") return retryLoad?.();
    if (tableKeys(env, m, b)) return;
    if (b.action === "describe" || b.action === "yaml") {
      env.router.navigate({ ns: props.route.ns, resource: props.route.resource, name: role(), view: b.action }, { child: true });
    }
  }

  createEffect(() => {
    env.setView({
      ctxs: withRetryCtx(["global", "nav", "table", "res"], !!problem()),
      helpTitle: "Rules",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
      hidden: ["select"],
    });
  });

  return (
    <TableFrame
      m={m}
      title="Rules"
      scope={scope()}
      label={`Rules of ${props.res.kind} ${scope()}`}
      error={problem()?.title ?? null}
      problem={problem()}
      onRetry={() => retryLoad?.()}
      retryKey={!!problem()}
      cellClass={verbClass}
    />
  );
}
