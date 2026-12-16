// :can-i, what an account may do in a namespace (kubectl auth can-i --list), as
// the same resource x verb matrix as the rules of a role. Read only. Its own
// chunk.

import { createEffect, createSignal, on, onCleanup, Show, type JSX } from "solid-js";
import { getCanIRules, type CanIRules } from "../api";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { CANI_RES } from "../cani";
import { favourites } from "../favs";
import { withRetryCtx, type Binding } from "../keys";
import { RBAC_COLS, rbacRows, verbClass } from "../rbac";
import { formatRoute, type Route } from "../router";
import { createTableModel } from "../table/model";
import { useEnv } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";

export default function CanIView(props: { route: Route }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const [answer, setAnswer] = createSignal<CanIRules | null>(null);
  const [retrySeq, setRetrySeq] = createSignal(0);

  createEffect(
    on(
      () => [formatRoute(props.route), retrySeq()] as const,
      () => {
        let alive = true;
        const ctrl = new AbortController();
        onCleanup(() => {
          alive = false;
          ctrl.abort();
        });
        m.clear(false);
        setProblem(null);
        setAnswer(null);
        const show = (rows: ReturnType<typeof rbacRows>) => {
          m.apply({ id: "", t: "cols", cols: RBAC_COLS });
          m.apply({ id: "", t: "rows", rows });
        };
        getCanIRules(props.route.ns, props.route.name, { signal: ctrl.signal }).then(
          (r) => {
            if (!alive || ctrl.signal.aborted) return;
            setAnswer(r);
            show(rbacRows([...r.resourceRules, ...r.nonResourceRules]));
          },
          (e) => {
            if (!alive || ctrl.signal.aborted || isAbortError(e)) return;
            setProblem(classifyApiError(e, { prefix: `cannot read the rules of ${props.route.name ?? "your account"} in ${props.route.ns}: ` }));
            show([]);
          },
        );
        focusGrid();
      },
    ),
  );

  function act(b: Binding, e: KeyboardEvent) {
    if (b.action === "retry") return setRetrySeq((n) => n + 1);
    if (tableKeys(env, m, b)) return;
    if (b.action === "nsFav") {
      const favs = favourites();
      const i = Number(e.key);
      const ns = favs[i];
      if (ns === undefined) return void env.flash(`no namespace on <${i}>`, "warn");
      if (ns === "") return void env.flash("rules are listed for one namespace", "warn");
      env.router.navigate({ ns, resource: CANI_RES, ...(props.route.name ? { name: props.route.name } : {}) });
    }
  }

  createEffect(() => {
    const cur = props.route.ns;
    const numHints = favourites()
      .map((ns, i) => ({ ns, i }))
      .filter((x) => x.ns !== "")
      .map(({ ns, i }) => ({ key: String(i), label: ns, num: true, press: String(i), active: ns === cur }));
    env.setView({
      ctxs: withRetryCtx(["global", "nav", "table", "nsKeys"], !!problem()),
      helpTitle: "Can I",
      act,
      numHints,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
      hidden: ["select"],
    });
  });

  const note = (a: CanIRules) =>
    [
      `Rights of ${a.user} in namespace ${a.namespace}, cluster-wide grants included.`,
      a.noAccess ? `k9w refuses this account here: ${a.reason ?? "no access"}.` : "",
      !a.noAccess && a.readOnly ? "This server is read-only: no change is accepted, whatever the rules say." : "",
      a.incomplete ? "The cluster could not list every rule." : "",
      "Check one action with :can-i <verb> <resource>.",
    ]
      .filter(Boolean)
      .join(" ");

  return (
    <TableFrame
      m={m}
      title="Can I"
      scope={props.route.name ? `${props.route.name}@${props.route.ns}` : props.route.ns}
      namespaced={!props.route.name}
      label="Your rights"
      error={problem()?.title ?? null}
      problem={problem()}
      onRetry={() => setRetrySeq((n) => n + 1)}
      retryKey={!!problem()}
      cellClass={verbClass}
      bar={
        <Show when={answer()} keyed>
          {(a) => (
            <p class="pf-bar cani-note" role="status">
              {note(a)}
            </p>
          )}
        </Show>
      }
    />
  );
}
