// Draws parseBlocks() output. Everything is a text node or a plain element made here:
// there is no innerHTML, no <a>, no <img>, so whatever the model wrote cannot load or open
// anything.

import { createMemo, For, Index, Match, Switch, type JSX } from "solid-js";
import { parseBlocks, type Block, type Inline } from "./render";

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

export function Markdown(props: { text: string }): JSX.Element {
  const blocks = createMemo(() => parseBlocks(props.text));
  return (
    <div class="ai-md">
      <Index each={blocks()}>
        {(b) => (
          <Switch>
            <Match when={b().t === "p"}>
              <p>
                <Inlines inl={(b() as Extract<Block, { t: "p" }>).inl} />
              </p>
            </Match>
            <Match when={b().t === "ul"}>
              <ul>
                <For each={(b() as Extract<Block, { t: "ul" }>).items}>{(it) => <li><Inlines inl={it} /></li>}</For>
              </ul>
            </Match>
            <Match when={b().t === "ol"}>
              <ol start={(b() as Extract<Block, { t: "ol" }>).start}>
                <For each={(b() as Extract<Block, { t: "ol" }>).items}>{(it) => <li><Inlines inl={it} /></li>}</For>
              </ol>
            </Match>
            <Match when={b().t === "code"}>
              <pre class="ai-code" tabindex="0">
                <code>{(b() as Extract<Block, { t: "code" }>).text}</code>
              </pre>
            </Match>
          </Switch>
        )}
      </Index>
    </div>
  );
}
