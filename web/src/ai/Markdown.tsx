// Draws parseBlocks() output. Everything is a text node or a plain element made here:
// there is no innerHTML, no <a>, no <img>, so whatever the model wrote cannot load or open
// anything.

import { createMemo, For, Index, Match, Show, Switch, type JSX } from "solid-js";
import { parseBlocks, splitQuestion, type Block, type Inline } from "./render";

function Inlines(props: { inl: Inline[] }): JSX.Element {
  return <Index each={props.inl}>{(i) => <Switch>
    <Match when={i().t === "code"}>
      <code class="ai-ic">{i().s}</code>
    </Match>
    <Match when={i().t === "b"}>
      <strong>{i().s}</strong>
    </Match>
    <Match when={true}>{i().s}</Match>
  </Switch>}</Index>;
}

function Code(props: { text: string }): JSX.Element {
  return (
    <pre class="ai-code" tabindex="0">
      <code>{props.text}</code>
    </pre>
  );
}

/** Blocks nested under a list item. */
function Sub(props: { blocks: Block[] }): JSX.Element {
  return (
    <For each={props.blocks}>
      {(b) => (
        <Switch>
          <Match when={b.t === "code"}>
            <Code text={(b as Extract<Block, { t: "code" }>).text} />
          </Match>
          <Match when={b.t === "p"}>
            <p>
              <Inlines inl={(b as Extract<Block, { t: "p" }>).inl} />
            </p>
          </Match>
        </Switch>
      )}
    </For>
  );
}

function Items(props: { items: Inline[][]; subs?: Block[][] }): JSX.Element {
  return (
    <For each={props.items}>
      {(it, i) => (
        <li>
          <Inlines inl={it} />
          <Show when={props.subs?.[i()]?.length}>
            <Sub blocks={props.subs![i()]!} />
          </Show>
        </li>
      )}
    </For>
  );
}

/** `callout`: the answer is finished and waiting for the person, so a closing question is set apart. */
export function Markdown(props: { text: string; callout?: boolean }): JSX.Element {
  const parts = createMemo(() => {
    const blocks = parseBlocks(props.text);
    return props.callout ? splitQuestion(blocks) : { rest: blocks, ask: null };
  });
  return (
    <div class="ai-md">
      <Index each={parts().rest}>
        {(b) => (
          <Switch>
            <Match when={b().t === "p"}>
              <p>
                <Inlines inl={(b() as Extract<Block, { t: "p" }>).inl} />
              </p>
            </Match>
            <Match when={b().t === "ul"}>
              <ul>
                <Items items={(b() as Extract<Block, { t: "ul" }>).items} subs={(b() as Extract<Block, { t: "ul" }>).subs} />
              </ul>
            </Match>
            <Match when={b().t === "ol"}>
              <ol start={(b() as Extract<Block, { t: "ol" }>).start}>
                <Items items={(b() as Extract<Block, { t: "ol" }>).items} subs={(b() as Extract<Block, { t: "ol" }>).subs} />
              </ol>
            </Match>
            <Match when={b().t === "code"}>
              <Code text={(b() as Extract<Block, { t: "code" }>).text} />
            </Match>
          </Switch>
        )}
      </Index>
      <Show when={parts().ask}>
        {(a) => (
          <div class="ai-ask" role="note" aria-label="The assistant is waiting for your answer">
            <span class="ai-prompt" aria-hidden="true">
              ?
            </span>{" "}
            <Inlines inl={a()} />
          </div>
        )}
      </Show>
    </div>
  );
}
