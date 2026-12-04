// The label and colour an administrator gave a cluster, shown wherever the cluster is named,
// so that a "prod" does not look like the lab. Nothing when it has neither.

import { Show, type JSX } from "solid-js";
import type { ClusterInfo } from "../api";
import { lookClass } from "../clusters";
import { visible } from "../text/visible";

export function ClusterMark(props: { cluster: Pick<ClusterInfo, "label" | "color"> | undefined }): JSX.Element {
  return (
    <Show when={props.cluster?.label || lookClass(props.cluster?.color)}>
      <span class={`cl-mark ${lookClass(props.cluster?.color)}`} title="Set by an administrator in Admin > Clusters">
        {visible(props.cluster?.label || props.cluster?.color || "")}
      </span>
    </Show>
  );
}
