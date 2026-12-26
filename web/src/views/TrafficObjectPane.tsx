// Describe, pods and logs of a workload inside the side panel of the traffic graph: the views of
// the app, with a router of their own. What they open that is also a reading view stays in the
// panel (a pod's containers, their logs); anything else (a shell, the editor) takes the page.

import { createMemo, ErrorBoundary, lazy, Match, onCleanup, Show, Suspense, Switch, type JSX } from "solid-js";
import { errorText } from "../api";
import { Banner } from "../components/Frame";
import { ViewWaiting } from "../components/ViewStatus";
import { ALL_CONTAINERS, createRouter, formatRoute, withoutListState, type HistoryLike, type NavOpts, type Route, type Router, type View } from "../router";
import { EnvCtx, useEnv, type Env, type ViewHandle } from "./env";
import { LogsView } from "./LogsView";
import { ContainersList, ResourceList } from "./TableView";
import { TextView } from "./TextView";

const MultiLogsView = lazy(() => import("./MultiLogsView"));

/** The views the panel can show. */
const INSIDE: ReadonlySet<View | undefined> = new Set<View>(["describe", "yaml", "pods", "containers", "logs"]);

/** A router that lives in memory: the address bar and the browser's Back keep the page the panel is on. */
export function paneRouter(start: Route, leave: (r: Route, opts: NavOpts) => void): Router {
  // The panel has nothing above its first view: Esc there goes back to the details.
  const entries: { url: string; state: unknown }[] = [{ url: formatRoute(start), state: { k9w: 1, stack: [], child: false } }];
  const split = (url: string): [string, string] => {
    const q = url.indexOf("?");
    return q < 0 ? [url, ""] : [url.slice(0, q), url.slice(q)];
  };
  const history: HistoryLike = {
    get state() {
      return entries[entries.length - 1]!.state;
    },
    pushState: (state, _unused, url) => void entries.push({ url, state }),
    replaceState: (state, _unused, url) => void (entries[entries.length - 1] = { url, state }),
    back() {
      if (entries.length > 1) entries.pop();
      const top = entries[entries.length - 1]!;
      inner.sync(...split(top.url), top.state);
    },
    go() {},
  };
  const inner: Router = createRouter(history, ...split(entries[0]!.url));
  return {
    ...inner,
    navigate(to, opts = {}) {
      if (to.name !== undefined && INSIDE.has(to.view)) inner.navigate(to, opts);
      else leave(to, { child: true });
    },
  };
}

export interface TrafficObjectPaneProps {
  /** What it opens with; later moves are its own. */
  route: Route;
  /** The keys of the view shown now. */
  onView: (v: ViewHandle | null) => void;
  onRoute: (r: Route) => void;
  /** Esc on the first view. */
  onBack: () => void;
  /** Opens something that needs the page. */
  onLeave: (r: Route) => void;
  onFullScreen: (on: boolean) => void;
}

export function TrafficObjectPane(props: TrafficObjectPaneProps): JSX.Element {
  const outer = useEnv();
  const router = paneRouter(props.route, (r) => props.onLeave(r));
  const env: Env = Object.assign(Object.create(outer) as Env, {
    pane: true,
    router,
    setView: (v: ViewHandle | null) => props.onView(v),
    back: () => {
      if (!router.back()) props.onBack();
    },
    setFullScreen: (on: boolean) => props.onFullScreen(on),
  } satisfies Partial<Env>);
  onCleanup(() => props.onView(null));

  const key = createMemo(() => formatRoute(withoutListState(router.route())));
  const body = () => {
    const route = router.route();
    props.onRoute(route);
    const hit = outer.reg.resolve(route.resource);
    const res = hit && "ok" in hit ? hit.ok : undefined;
    if (!res) return <Banner level="err">unknown resource "{route.resource}"</Banner>;
    const onePod = res.group === "" && res.resource === "pods";
    return (
      <Switch>
        <Match when={route.view === "describe" || route.view === "yaml"}>
          <TextView route={route} res={res} kind={route.view as "describe" | "yaml"} />
        </Match>
        <Match when={route.view === "pods"}>
          <ResourceList route={route} res={res} />
        </Match>
        <Match when={route.view === "containers"}>
          <ContainersList route={route} />
        </Match>
        <Match when={onePod && route.container !== ALL_CONTAINERS}>
          <LogsView route={route} />
        </Match>
        <Match when={true}>
          <MultiLogsView route={route} res={res} />
        </Match>
      </Switch>
    );
  };

  return (
    <EnvCtx.Provider value={env}>
      <ErrorBoundary fallback={(e) => <Banner level="err">Could not open this view here ({errorText(e)}).</Banner>}>
        <Suspense fallback={<ViewWaiting class="view-wait-full" slow={false} elapsed={0} />}>
          <Show when={key()} keyed>
            {(_k) => body()}
          </Show>
        </Suspense>
      </ErrorBoundary>
    </EnvCtx.Provider>
  );
}
