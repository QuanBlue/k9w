// Holds the app for one cluster at a time. The cluster is the one in the URL; when it changes
// (":ctx", a link, the browser's Back), everything that holds cluster data goes: the app is
// rebuilt (resource discovery, namespaces, lists, the header's /api/me info) and the socket is
// closed and opened again on the new cluster, since a socket is bound to one cluster.

import { createEffect, createResource, createSignal, For, on, onCleanup, onMount, Show, type JSX } from "solid-js";
import { App } from "./App";
import { ApiError, errorText, getMe, listClusters, logout, setClusterGoneHandler, type ClusterInfo, type Me } from "./api";
import { classifyApiError } from "./apiProblem";
import { BASE } from "./base";
import { DEFAULT_CLUSTER } from "./cluster";
import { Banner, Frame } from "./components/Frame";
import { ViewWaiting } from "./components/ViewStatus";
import { DEFAULT_ROUTE, type Router } from "./router";
import { useSlowWait } from "./viewLoad";
import { wsURL, type WsClient } from "./ws/client";

export interface ClusterHostProps {
  router: Router;
  ws: WsClient;
  /** The answer of /api/me for the cluster the page was opened on. */
  me: Me;
  /** The cluster of the URL did not exist at load time: show the notice, not the app. */
  missing?: string;
  onLoggedOut: () => void;
  onDenied?: (e: ApiError) => void;
}

export function ClusterHost(props: ClusterHostProps): JSX.Element {
  const { router } = props;
  // The cluster that answered 404 unknown_cluster: removed, or hidden from this user's groups.
  const [gone, setGone] = createSignal<string | null>(props.missing ?? null);
  setClusterGoneHandler((id) => setGone(id));
  onCleanup(() => setClusterGoneHandler(undefined));
  return (
    <Show when={router.cluster()} keyed>
      {(id) => (
        <Show when={gone() !== id} fallback={<ClusterMissing id={id} onDefault={() => leave(router)} />}>
          <ClusterApp {...props} id={id} />
        </Show>
      )}
    </Show>
  );
}

function leave(router: Router) {
  router.navigate({ cluster: DEFAULT_CLUSTER, ...DEFAULT_ROUTE }, { replace: true });
}

function ClusterApp(props: ClusterHostProps & { id: string }): JSX.Element {
  // Before anything of the new app asks for data: the old socket and its streams are gone.
  props.ws.rebind(wsURL(window.location, BASE, props.id));
  const known = (props.me.clusterId ?? DEFAULT_CLUSTER) === props.id;
  let ctrl: AbortController | undefined;
  onCleanup(() => ctrl?.abort());
  const [me, { refetch }] = createResource<Me>(() => {
    if (known) return Promise.resolve(props.me);
    ctrl?.abort();
    ctrl = new AbortController();
    return getMe({ signal: ctrl.signal });
  });
  const wait = useSlowWait(() => !known && me.loading);
  return (
    <Show
      when={me.state === "ready" && me()}
      fallback={
        <Show
          when={me.error}
          fallback={
            <Frame title={{ name: "k9w" }}>
              <Banner level="info">Switching to cluster {props.id}…</Banner>
              <ViewWaiting slow={wait.slow()} elapsed={wait.elapsed()} label={`Connecting to ${props.id}…`} />
              <Show when={props.id !== DEFAULT_CLUSTER}>
                <div class="cluster-gone">
                  <button type="button" class="btn btn-dim" onClick={() => leave(props.router)}>
                    &lt;Default cluster&gt;
                  </button>
                </div>
              </Show>
            </Frame>
          }
        >
          <Failed id={props.id} error={me.error} onRetry={() => void refetch()} onDefault={() => leave(props.router)} />
        </Show>
      }
    >
      {(m) => (
        <Show when={!m().noAccess} fallback={<NoAccess id={props.id} me={m()} router={props.router} onLoggedOut={props.onLoggedOut} />}>
          <App router={props.router} ws={props.ws} me={m()} onLoggedOut={props.onLoggedOut} onDenied={props.onDenied} />
        </Show>
      )}
    </Show>
  );
}

function Failed(props: { id: string; error: unknown; onRetry: () => void; onDefault: () => void }): JSX.Element {
  // A 404 unknown_cluster is also reported through the handler, which swaps this for the notice.
  const unknown = () => props.error instanceof ApiError && props.error.code === "unknown_cluster";
  // 503 cluster_checking: just after a start, the cluster's credentials are still being read.
  const checking = () => props.error instanceof ApiError && props.error.code === "cluster_checking";
  const prob = () => classifyApiError(props.error);
  let btn!: HTMLButtonElement;
  onMount(() => btn.focus());
  return (
    <Frame title={{ name: "Cluster", scope: props.id }}>
      <Banner level="err">
        {unknown()
          ? `cluster "${props.id}" does not exist, or you may not use it`
          : checking()
            ? `cluster "${props.id}": ${errorText(props.error)}`
            : prob().kind === "timeout" || prob().kind === "unavailable"
              ? `cluster "${props.id}": ${prob().title}`
              : `cannot reach cluster "${props.id}": ${errorText(props.error)}`}
      </Banner>
      <div class="cluster-gone">
        <button ref={btn} type="button" class="btn" onClick={() => props.onRetry()}>
          &lt;Retry&gt;
        </button>{" "}
        <button type="button" class="btn btn-dim" onClick={() => props.onDefault()}>
          &lt;Default cluster&gt;
        </button>
      </div>
    </Frame>
  );
}

/** The notice for a cluster that is gone (or never was): a clear message and the way back. */
export function ClusterMissing(props: { id: string; onDefault: () => void }): JSX.Element {
  let btn!: HTMLButtonElement;
  onMount(() => btn.focus());
  createEffect(on(() => props.id, () => btn?.focus(), { defer: true }));
  return (
    <Frame title={{ name: "Cluster", scope: props.id }} class="cluster-missing">
      <Banner level="err">
        Unknown cluster "{props.id}": it does not exist, it was removed, or you may not use it (the access table of the cluster does not list you). Nothing was sent to it.
      </Banner>
      <div class="cluster-gone">
        <button ref={btn} type="button" class="btn" onClick={() => props.onDefault()}>
          &lt;Back to the default cluster&gt;
        </button>
      </div>
    </Frame>
  );
}

/**
 * Signed in, but the access table of this cluster lists neither the user nor one of its groups:
 * nothing of the cluster is shown. The clusters the user may use are offered, and signing out.
 */
function NoAccess(props: { id: string; me: Me; router: Router; onLoggedOut: () => void }): JSX.Element {
  const [open, setOpen] = createSignal<ClusterInfo[]>([]);
  let first!: HTMLButtonElement;
  onMount(() => {
    first.focus();
    listClusters({ background: true }).then(
      (r) => setOpen(r.clusters.filter((c) => c.id !== props.id)),
      () => {},
    );
  });
  const signOut = async () => {
    try {
      await logout();
    } catch {
      // The session ends with the page anyway.
    }
    props.onLoggedOut();
  };
  return (
    <Frame title={{ name: "Cluster", scope: props.id }} class="cluster-missing">
      <Banner level="err">
        {props.me.username}: you have no access to cluster "{props.id}". Ask an administrator of k9w to add you (or a group of yours) to the access table of the cluster. Nothing of it is shown.
      </Banner>
      <div class="cluster-gone">
        <For each={open()}>
          {(c) => (
            <>
              <button type="button" class="btn" onClick={() => props.router.navigate({ cluster: c.id, ...DEFAULT_ROUTE })}>
                &lt;Open {c.id}&gt;
              </button>{" "}
            </>
          )}
        </For>
        <button ref={first} type="button" class="btn btn-dim" onClick={() => void signOut()}>
          &lt;Sign out&gt;
        </button>
      </div>
    </Frame>
  );
}
