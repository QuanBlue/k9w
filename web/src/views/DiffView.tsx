// The YAML diff of two objects (shift-y on one row, then shift-y on another):
// both YAMLs are read once and shown as one unified diff, scrolled with the
// same keys as the diff of the change history. The object compared with
// (`with=`) is part of the address, so a diff can be shared as a link.

import { createEffect, createMemo, createSignal, on, onCleanup, Show, type JSX } from "solid-js";
import { diffStat, unifiedDiff } from "../ai/diff";
import { getObjectYaml, objectPath } from "../api";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import type { Binding, KeyCtx } from "../keys";
import type { ResourceInfo } from "../resources";
import { formatRoute, type Route } from "../router";
import { createTableModel } from "../table/model";
import { useEnv, wireNs } from "./env";
import { Diff } from "./diffText";
import { focusGrid, tableKeys, TableFrame } from "./TableView";
import "./changes.css";

/** The name shown for an object of a diff: `resource ns/name`, or `resource name` when cluster-scoped. */
function objectLabel(kind: string | undefined, res: string, ns: string, name: string): string {
  return `${kind ?? res} ${ns && ns !== "_" ? ns + "/" : ""}${name}`;
}

export default function DiffView(props: { route: Route; res: ResourceInfo }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const [data, setData] = createSignal<{ a: string; b: string; aLabel: string; bLabel: string } | null>(null);
  const ns = () => (props.res.namespaced ? wireNs(props.route.ns) : "");
  const name = () => props.route.name!;
  let reload: (() => void) | undefined;
  let diffEl: HTMLPreElement | undefined;

  createEffect(
    on(
      () => formatRoute(props.route),
      () => {
        const withParam = props.route.with;
        if (!withParam) return;
        const segs = withParam.split("/");
        // getObjectYaml takes the path with encoded segments, as objectPath() builds it.
        const withPath = segs.map(encodeURIComponent).join("/");
        const bPath = objectPath(props.res, ns(), name());
        const aLabel = objectLabel(undefined, decodeURIComponent(segs[2]!), decodeURIComponent(segs[3]!), decodeURIComponent(segs[4]!));
        const bLabel = `${props.res.kind} ${ns() ? ns() + "/" : ""}${name()}`;
        let alive = true;
        let first = true;
        let inflight = false;
        let ctrl: AbortController | undefined;
        setProblem(null);
        const load = (manual = false) => {
          if (inflight) {
            if (!manual) return;
            ctrl?.abort();
          }
          inflight = true;
          const c = new AbortController();
          ctrl = c;
          Promise.all([getObjectYaml(withPath, { signal: c.signal }), getObjectYaml(bPath, { signal: c.signal })])
            .then(([a, b]) => {
              if (!alive || c.signal.aborted) return;
              setData({ a: a.yaml, b: b.yaml, aLabel, bLabel });
              setProblem(null);
              first = false;
            })
            .catch((e) => {
              if (!alive || c.signal.aborted || isAbortError(e)) return;
              setProblem(classifyApiError(e, { prefix: `cannot read one of the objects: `, retrying: true }));
              if (first) setData(null);
              first = false;
            })
            .finally(() => {
              if (ctrl === c) {
                ctrl = undefined;
                inflight = false;
              }
            });
        };
        reload = () => {
          setProblem(null);
          load(true);
        };
        load(false);
        onCleanup(() => {
          alive = false;
          ctrl?.abort();
        });
        focusGrid();
      },
    ),
  );

  const detail = createMemo(() => {
    const d = data();
    if (!d) return undefined;
    return { d, lines: unifiedDiff(d.a, d.b) };
  });
  const stat = createMemo(() => {
    const d = detail();
    return d ? diffStat(d.lines) : { added: 0, removed: 0 };
  });

  function act(b: Binding) {
    if (b.action === "retry") return reload?.();
    if (tableKeys(env, m, b)) return;
    switch (b.action) {
      case "select":
        // The diff takes the focus, so the arrows scroll it.
        diffEl?.focus?.();
        return;
    }
  }

  createEffect(() => {
    const ctxs: KeyCtx[] = problem() && !data() ? ["global", "nav", "table", "retry"] : ["global", "nav", "table"];
    env.setView({
      ctxs,
      labels: { select: "Scroll diff" },
      helpTitle: "YAML diff",
      act,
    });
  });

  return (
    <TableFrame
      m={m}
      title="YAML diff"
      scope={ns() ? ns() : undefined}
      label={`YAML diff of ${detail()?.d.aLabel ?? "..."} and ${detail()?.d.bLabel ?? name()}`}
      error={problem()?.title ?? null}
      problem={problem()}
      onRetry={() => reload?.()}
      retryKey={!!problem() && !data()}
      empty={{ text: "the diff is shown under the table; press Y on two rows of a list to open one" }}
      bar={
        <Show when={detail()}>
          {(d) => (
            <div class="chg-bar" role="note">
              <span>
                {d().d.aLabel} → {d().d.bLabel}:{" "}
                <span class="dif-stat">
                  +{stat().added} −{stat().removed}
                </span>{" "}
                lines
              </span>
            </div>
          )}
        </Show>
      }
      foot={
        <Show when={detail()} fallback={<div class="chg-detail chg-title">reading the two objects…</div>}>
          {(d) => (
            <div class="chg-detail">
              <Diff ref={(el) => (diffEl = el)} lines={d().lines} label="YAML diff of the two objects" onExit={focusGrid} />
            </div>
          )}
        </Show>
      }
    />
  );
}
