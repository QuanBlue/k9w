// "More to the left/right" markers over a scroller with wrap off: a « or » on a short
// fade at the edge of each visible line that is cut there (text/edges.ts finds them).

import { For, Show, type JSX } from "solid-js";
import type { Cue } from "../text/edges";

/** width: the scroller's client width (the » sits just inside it, clear of a scrollbar). */
export function EdgeCues(props: { cues: readonly Cue[]; width: number }): JSX.Element {
  return (
    <For each={props.cues}>
      {(c) => (
        <>
          <Show when={c.left}>
            <div class="edge edge-left" aria-hidden="true" style={{ top: `${c.y}px`, height: `${c.height}px` }}>
              «
            </div>
          </Show>
          <Show when={c.right}>
            <div class="edge edge-right" aria-hidden="true" style={{ top: `${c.y}px`, height: `${c.height}px`, left: `calc(${props.width}px - 3ch)` }}>
              »
            </div>
          </Show>
        </>
      )}
    </For>
  );
}
