// The diff block shared by the change history (a version against the one
// before) and the YAML diff of two objects (shift-y twice): one rendered
// unified diff, scrolled with the same keys.

import { For, type JSX } from "solid-js";
import type { DiffLine } from "../ai/diff";

export function onDiffKeyDown(e: KeyboardEvent, onExit: () => void) {
  const el = e.currentTarget as HTMLPreElement;
  const step = 36;
  const page = Math.max(step, el.clientHeight * 0.85);
  switch (e.key) {
    case "j":
    case "ArrowDown":
      e.preventDefault();
      e.stopPropagation();
      el.scrollTop += step;
      return;
    case "k":
    case "ArrowUp":
      e.preventDefault();
      e.stopPropagation();
      el.scrollTop -= step;
      return;
    case "PageDown":
    case " ":
      e.preventDefault();
      e.stopPropagation();
      el.scrollTop += page;
      return;
    case "PageUp":
      e.preventDefault();
      e.stopPropagation();
      el.scrollTop -= page;
      return;
    case "Home":
    case "g":
      e.preventDefault();
      e.stopPropagation();
      el.scrollTop = 0;
      return;
    case "End":
    case "G":
      e.preventDefault();
      e.stopPropagation();
      el.scrollTop = el.scrollHeight;
      return;
    case "Escape":
      e.preventDefault();
      e.stopPropagation();
      onExit();
  }
}

export function Diff(props: { lines: DiffLine[]; label: string; ref?: (el: HTMLPreElement) => void; onExit?: () => void }): JSX.Element {
  return (
    <pre
      ref={(el) => props.ref?.(el)}
      class="chg-diff"
      tabindex="0"
      aria-label={props.label}
      onKeyDown={(e) => props.onExit && onDiffKeyDown(e, props.onExit)}
    >
      <For each={props.lines}>
        {(l) => (
          <div classList={{ "dl-add": l.kind === "+", "dl-del": l.kind === "-", "dl-hunk": l.kind === "@" }}>
            {l.kind === "@" ? l.text : l.kind + l.text}
          </div>
        )}
      </For>
    </pre>
  );
}
