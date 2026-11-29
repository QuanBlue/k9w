// Holds the app for one cluster at a time. The cluster is the one in the URL; when it changes
// (":ctx", a link, the browser's Back), everything that holds cluster data goes: the app is
// rebuilt (resource discovery, namespaces, lists, the header's /api/me info) and the socket is
// closed and opened again on the new cluster, since a socket is bound to one cluster.

import { createEffect, createResource, createSignal, on, onCleanup, onMount, Show, type JSX } from "solid-js";
import { App } from "./App";
import { ApiError, errorText, getMe, setClusterGoneHandler, type Me } from "./api";
import { BASE } from "./base";
import { DEFAULT_CLUSTER } from "./cluster";
import { Banner, Frame } from "./components/Frame";
import type { Router } from "./router";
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
  router.navigate({ cluster: DEFAULT_CLUSTER, ns: "default", resource: "pods" }, { replace: true });
}

function ClusterApp(props: ClusterHostProps & { id: string }): JSX.Element {
  // Before anything of the new app asks for data: the old socket and its streams are gone.
  props.ws.rebind(wsURL(window.location, BASE, props.id));
  const known = (props.me.clusterId ?? DEFAULT_CLUSTER) === props.id;
  const [me, { refetch }] = createResource<Me>(() => (known ? Promise.resolve(props.me) : getMe()));
  return (
    <Show
      when={me.state === "ready" && me()}
      fallback={
        <Show
          when={me.error}
          fallback={
            <Frame title={{ name: "k9w" }}>
              <Banner level="info">Switching to cluster {props.id}…</Banner>
            </Frame>
          }
        >
          <Failed id={props.id} error={me.error} onRetry={() => void refetch()} onDefault={() => leave(props.router)} />
        </Show>
      }
    >
      {(m) => <App router={props.router} ws={props.ws} me={m()} onLoggedOut={props.onLoggedOut} onDenied={props.onDenied} />}
    </Show>
  );
}

function Failed(props: { id: string; error: unknown; onRetry: () => void; onDefault: () => void }): JSX.Element {
  // A 404 unknown_cluster is also reported through the handler, which swaps this for the notice.
  const unknown = () => props.error instanceof ApiError && props.error.code === "unknown_cluster";
  let btn!: HTMLButtonElement;
  onMount(() => btn.focus());
  return (
    <Frame title={{ name: "Cluster", scope: props.id }}>
      <Banner level="err">
        {unknown() ? `cluster "${props.id}" does not exist, or you may not use it` : `cannot reach cluster "${props.id}": ${errorText(props.error)}`}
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
        Unknown cluster "{props.id}": it does not exist, it was removed, or your groups may not use it. Nothing was sent to it.
      </Banner>
      <div class="cluster-gone">
        <button ref={btn} type="button" class="btn" onClick={() => props.onDefault()}>
          &lt;Back to the default cluster&gt;
        </button>
      </div>
    </Frame>
  );
}
