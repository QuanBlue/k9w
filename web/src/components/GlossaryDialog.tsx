// A modal glossary (Admin > Clusters ⓘ Columns, the Users role dialog): name and meaning, the
// text from glossary.ts with `x` drawn as code, the same text the guide shows.

import { For, onMount, type JSX } from "solid-js";
import type { Row } from "../guide/content";
import { Modal } from "./Dialogs";
import { Hints } from "./MenuBox";

/** A text with `x` parts drawn as code. */
export function Ticked(props: { text: string }): JSX.Element {
  return <For each={props.text.split("`")}>{(p, i) => (i() % 2 === 1 ? <code>{p}</code> : p)}</For>;
}

/** The rows of one part of a glossary, as a definition list. */
export function GlossaryList(props: { rows: readonly Row[] }): JSX.Element {
  return (
    <dl class="glossary">
      <For each={props.rows}>
        {(r) => (
          <>
            <dt>{r[0]}</dt>
            <dd>
              <Ticked text={r[1]} />
            </dd>
          </>
        )}
      </For>
    </dl>
  );
}

export function GlossaryDialog(props: { title: string; parts: readonly { h: string; rows: readonly Row[] }[]; onClose: () => void }): JSX.Element {
  let close!: HTMLButtonElement;
  // The Close button takes the keys; the glossary stays at its top.
  onMount(() => close.focus({ preventScroll: true }));
  return (
    <Modal title={props.title} onCancel={props.onClose} class="dialog-glossary" foot={<Hints items={[["esc", "close"]]} />}>
      <For each={props.parts}>
        {(p) => (
          <section aria-label={p.h}>
            <h3 class="glossary-h">{p.h}</h3>
            <GlossaryList rows={p.rows} />
          </section>
        )}
      </For>
      <div class="row">
        <button ref={close} type="button" class="btn btn-dim" onClick={() => props.onClose()}>
          &lt;Close&gt;
        </button>
      </div>
    </Modal>
  );
}
