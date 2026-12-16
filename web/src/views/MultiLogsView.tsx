// "l" on a Deployment, StatefulSet, DaemonSet, ReplicaSet, Job or Service: the logs of all its
// pods in one logs view (logs/aggregate.ts). "shift-l" on a pod: the logs of all its containers
// in the same view. Its own chunk, fetched the first time it opens.

import { onCleanup, type JSX } from "solid-js";
import { errorText, getObjectJson, objectPath } from "../api";
import type { PodLike } from "../containers";
import { podQueryFor } from "../drill";
import { createAggregate } from "../logs/aggregate";
import type { ResourceInfo } from "../resources";
import type { Route } from "../router";
import { useEnv, wireNs } from "./env";
import { LOG_CAP, LogsView } from "./LogsView";

export default function MultiLogsView(props: { route: Route; res: ResourceInfo }): JSX.Element {
  const env = useEnv();
  // The view is rebuilt for another route, so these are read once.
  const { route, res } = props;
  const ns = wireNs(route.ns);
  const name = route.name!;
  // errorText says what a refused request means; the aggregate shows an Error's message.
  const plain = <T,>(p: Promise<T>) =>
    p.catch((e: unknown) => {
      throw new Error(errorText(e));
    });
  const onePod = res.group === "" && res.resource === "pods";
  const feed = createAggregate({
    onePod: onePod ? name : undefined,
    ws: env.ws,
    scope: `${ns}/${name}`,
    kind: res.kind.toLowerCase(),
    fileName: `${res.kind.toLowerCase()}-${name}`,
    cap: LOG_CAP,
    query: (signal) =>
      onePod
        ? Promise.resolve({ ns, fieldSelector: `metadata.name=${name}`, label: name })
        : plain(getObjectJson(objectPath(res, ns, name), { signal })).then(({ object }) => podQueryFor(res, object as Parameters<typeof podQueryFor>[1])),
    getPod: (podNs, pod, signal) => plain(getObjectJson<PodLike>(objectPath({ group: "", version: "v1", resource: "pods" }, podNs, pod), { signal })).then((r) => r.object),
  });
  onCleanup(() => feed.dispose());
  return <LogsView route={route} source={feed} />;
}
