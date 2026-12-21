// Draws parseBlocks() output. Everything is a text node or a plain element made here:
// there is no innerHTML, no <a>, no <img>, so whatever the model wrote cannot load or open
// anything.

import { createMemo, createSignal, For, Index, Match, Show, Switch, type JSX } from "solid-js";
import { Dynamic } from "solid-js/web";
import { copyText } from "./clipboard";
import { highlight } from "./highlight";
import { parseBlocks, splitQuestion, type Align, type Block, type Cell, type Inline } from "./render";

function Inlines(props: { inl: Inline[] }): JSX.Element {
  return <Index each={props.inl}>{(i) => <Switch>
    <Match when={i().t === "code"}>
      <code class="ai-ic">{(i() as { s: string }).s}</code>
    </Match>
    <Match when={i().t === "b"}>
      <strong>{(i() as { s: string }).s}</strong>
    </Match>
    <Match when={i().t === "strong"}>
      <strong><Inlines inl={(i() as { c: Inline[] }).c} /></strong>
    </Match>
    <Match when={i().t === "i"}>
      <em><Inlines inl={(i() as { c: Inline[] }).c} /></em>
    </Match>
    <Match when={i().t === "del"}>
      <del><Inlines inl={(i() as { c: Inline[] }).c} /></del>
    </Match>
    <Match when={i().t === "u"}>
      <u><Inlines inl={(i() as { c: Inline[] }).c} /></u>
    </Match>
    <Match when={i().t === "link"}>
      <span class="ai-link"><Inlines inl={(i() as { c: Inline[] }).c} /></span>
      <span class="ai-url"> ({(i() as { url: string }).url})</span>
    </Match>
    <Match when={true}>{(i() as { s: string }).s}</Match>
  </Switch>}</Index>;
}

function Code(props: { lang: string; text: string }): JSX.Element {
  const toks = createMemo(() => highlight(props.lang, props.text));
  const [state, setState] = createSignal<"copy" | "copied" | "failed">("copy");
  let timer: ReturnType<typeof setTimeout> | undefined;
  async function copy() {
    setState((await copyText(props.text)) ? "copied" : "failed");
    clearTimeout(timer);
    timer = setTimeout(() => setState("copy"), 1500);
  }
  return (
    <div class="ai-codebox" data-lang={props.lang || undefined}>
      <button type="button" class="ai-copy" aria-label="Copy code" aria-live="polite" onClick={() => void copy()}>
        {state()}
      </button>
      <pre class="ai-code" tabindex="0">
        <code>
          <For each={toks()}>{(t) => (t.k ? <span class={"hl-" + t.k}>{t.s}</span> : t.s)}</For>
        </code>
      </pre>
    </div>
  );
}

const ALIGN: Record<string, string> = { l: "ai-al-l", c: "ai-al-c", r: "ai-al-r" };

function Table(props: { head: Cell[]; align: Align[]; rows: Cell[][]; partial?: boolean }): JSX.Element {
  const cls = (a: Align) => (a ? ALIGN[a] : undefined);
  return (
    <div class="ai-tablewrap" tabindex="0">
      <table class="ai-table" classList={{ "ai-table-partial": !!props.partial }}>
        <thead>
          <tr>
            <For each={props.head}>
              {(c, k) => (
                <th scope="col" class={cls(props.align[k()] ?? null)}>
                  <Inlines inl={c.inl} />
                </th>
              )}
            </For>
          </tr>
        </thead>
        <Show when={props.rows.length}>
          <tbody>
            <For each={props.rows}>
              {(r) => (
                <tr>
                  <For each={r}>
                    {(c, k) => (
                      <td class={cls(props.align[k()] ?? null)} classList={{ [`ai-tone-${c.tone}`]: !!c.tone }}>
                        <Inlines inl={c.inl} />
                      </td>
                    )}
                  </For>
                </tr>
              )}
            </For>
          </tbody>
        </Show>
      </table>
    </div>
  );
}

function Items(props: { items: Inline[][]; subs?: Block[][]; checks?: (boolean | null)[] }): JSX.Element {
  return (
    <For each={props.items}>
      {(it, i) => (
        <li classList={{ "ai-task": props.checks?.[i()] != null }}>
          <Show when={props.checks?.[i()] != null}>
            <input type="checkbox" class="ai-chk" disabled checked={!!props.checks![i()]} aria-label={props.checks![i()] ? "done" : "not done"} />
          </Show>
          <Inlines inl={it} />
          <Show when={props.subs?.[i()]?.length}>
            <Blocks blocks={props.subs![i()]!} />
          </Show>
        </li>
      )}
    </For>
  );
}

/** Blocks, at the top of an answer or nested under a list item or in a quote. */
function Blocks(props: { blocks: Block[] }): JSX.Element {
  return (
    <Index each={props.blocks}>
      {(b) => (
        <Switch>
          <Match when={b().t === "p"}>
            <p>
              <Inlines inl={(b() as Extract<Block, { t: "p" }>).inl} />
            </p>
          </Match>
          <Match when={b().t === "h"}>
            <Dynamic
              component={"h" + (2 + (b() as Extract<Block, { t: "h" }>).level)}
              class={"ai-h ai-h" + (b() as Extract<Block, { t: "h" }>).level}
            >
              <Inlines inl={(b() as Extract<Block, { t: "h" }>).inl} />
            </Dynamic>
          </Match>
          <Match when={b().t === "hr"}>
            <hr class="ai-hr" />
          </Match>
          <Match when={b().t === "ul"}>
            <ul>
              <Items {...(b() as Extract<Block, { t: "ul" }>)} />
            </ul>
          </Match>
          <Match when={b().t === "ol"}>
            <ol start={(b() as Extract<Block, { t: "ol" }>).start}>
              <Items {...(b() as Extract<Block, { t: "ol" }>)} />
            </ol>
          </Match>
          <Match when={b().t === "code"}>
            <Code lang={(b() as Extract<Block, { t: "code" }>).lang} text={(b() as Extract<Block, { t: "code" }>).text} />
          </Match>
          <Match when={b().t === "quote"}>
            <blockquote class="ai-quote">
              <Blocks blocks={(b() as Extract<Block, { t: "quote" }>).blocks} />
            </blockquote>
          </Match>
          <Match when={b().t === "table"}>
            <Table {...(b() as Extract<Block, { t: "table" }>)} />
          </Match>
        </Switch>
      )}
    </Index>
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
      <Blocks blocks={parts().rest} />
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
