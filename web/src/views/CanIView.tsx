// :can-i, what an account may do in a namespace (kubectl auth can-i --list), as
// the same resource x verb matrix as the rules of a role. Read only. Its own
// chunk.

import { createEffect, createSignal, on, onCleanup, Show, type JSX } from "solid-js";
import { errorText, getCanIRules, type CanIRules } from "../api";
import { CANI_RES } from "../cani";
import { favourites } from "../favs";
import type { Binding } from "../keys";
import { RBAC_COLS, rbacRows, verbClass } from "../rbac";
import { formatRoute, type Route } from "../router";
import { createTableModel } from "../table/model";
import { useEnv } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";

export default function CanIView(props: { route: Route }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [err, setErr] = createSignal<string | null>(null);
  const [answer, setAnswer] = createSignal<CanIRules | null>(null);

  createEffect(
    on(
      () => formatRoute(props.route),
      () => {
        let alive = true;
        onCleanup(() => (alive = false));
        m.clear(false);
        setErr(null);
        setAnswer(null);
        const show = (rows: ReturnType<typeof rbacRows>) => {
          m.apply({ id: "", t: "cols", cols: RBAC_COLS });
          m.apply({ id: "", t: "rows", rows });
        };
        getCanIRules(props.route.ns, props.route.name).then(
          (r) => {
            if (!alive) return;
            setAnswer(r);
            show(rbacRows([...r.resourceRules, ...r.nonResourceRules]));
          },
          (e) => {
            if (!alive) return;
            setErr(`cannot read the rules of ${props.route.name ?? "your account"} in ${props.route.ns}: ${errorText(e)}`);
            show([]);
          },
        );
        focusGrid();
      },
    ),
  );

  function act(b: Binding, e: KeyboardEvent) {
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
    env.setView({
      ctxs: ["global", "nav", "table", "nsKeys"],
      helpTitle: "Can I",
      act,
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
      title="CanI"
      scope={props.route.name ? `${props.route.name}@${props.route.ns}` : props.route.ns}
      label="Your rights"
      error={err()}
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
