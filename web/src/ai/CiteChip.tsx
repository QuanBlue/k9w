// Citing in the transcript: the floating "Ask about this" button that follows a text selection,
// the quote chips above the input, and the dimmed quote inside a sent message. Logic is in cite.ts.

import { createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { chipText, pickSelection, splitCite, type Picked } from "./cite";
import { visible } from "./safe";
import { pieces } from "./mention";
import type { Registry } from "../resources";

/**
 * The button that appears next to text selected inside `root()`. The mouse is not allowed to take
 * the selection away from the page (mousedown is cancelled), so a click reads it as it was.
 */
export function CiteButton(props: { root: () => HTMLElement | undefined; onCite: (text: string) => void }): JSX.Element {
  const [pick, setPick] = createSignal<Picked | null>(null);
  const refresh = () => setPick(pickSelection(props.root()));
  onMount(() => {
    document.addEventListener("selectionchange", refresh);
    window.addEventListener("resize", refresh);
    onCleanup(() => {
      document.removeEventListener("selectionchange", refresh);
      window.removeEventListener("resize", refresh);
    });
  });
  const style = () => {
    const p = pick()!;
    const left = Math.max(4, Math.min(p.x - 8, window.innerWidth - 190));
    const top = Math.min(p.y + 6, window.innerHeight - 30);
    return { left: `${left}px`, top: `${top}px` };
  };
  return (
    <Show when={pick()}>
      {(p) => (
        <button
          type="button"
          class="ai-cite-btn"
          style={style()}
          tabindex="-1"
          title="Quote the selected text in your next question (q)"
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => {
            props.onCite(p().text);
            getSelection()?.removeAllRanges();
            setPick(null);
          }}
        >
          <span aria-hidden="true">❝</span> Ask about this <span class="ai-cite-key">q</span>
        </button>
      )}
    </Show>
  );
}

/** The quotes held for the next question, one chip each; a click drops it. */
export function CiteChips(props: { quotes: () => readonly string[]; onDrop: (i: number) => void }): JSX.Element {
  return (
    <Show when={props.quotes().length > 0}>
      <div class="ai-cites" role="group" aria-label="Quoted text, sent with your next question">
        <For each={props.quotes()}>
          {(q, i) => (
            <button type="button" class="ai-chip ai-cite-chip" tabindex="-1" title={q + "\n\nSent with your next question. Click to drop it"} onMouseDown={(e) => e.preventDefault()} onClick={() => props.onDrop(i())}>
              <span aria-hidden="true">❝</span> {visible(chipText(q))} <span aria-hidden="true">×</span>
            </button>
          )}
        </For>
      </div>
    </Show>
  );
}

/** A message of the person: the quote it carries dimmed above the question. */
export function CitedText(props: { text: string; reg?: Registry | null }): JSX.Element {
  const parts = () => splitCite(props.text);
  return (
    <>
      <Show when={parts().quote}>
        <div class="ai-cite-quote">
          <span aria-hidden="true">❝</span> {visible(parts().quote)}
        </div>
      </Show>
      <For each={pieces(visible(parts().rest), props.reg)}>{(p) => (p.chip ? <span class="ai-mention ai-mention-sent">{p.text}</span> : p.text)}</For>
    </>
  );
}
