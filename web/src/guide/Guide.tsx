// ":guide": the user guide, one section at a time with a table of contents.
// Loaded on first use (App imports it lazily), so it costs nothing until opened.

import { createSignal, For, Match, onCleanup, onMount, Show, Switch, type JSX } from "solid-js";
import { GUIDE, guideLang, inline, LANGS, saveGuideLang, type Block, type Lang } from "./content";
import { parts } from "./style";

type HintId = "scroll" | "section" | "tab" | "jump" | "lang" | "keys" | "close";

const UI: Record<Lang, { title: string; contents: string; side: string; hints: Record<HintId, [string, string]> }> = {
  en: {
    title: "User guide",
    contents: "CONTENTS",
    side: "Tab ⇄ content",
    hints: {
      scroll: ["j/k", "scroll"],
      section: ["h/l", "section"],
      tab: ["tab", "contents/content"],
      jump: ["1-9", "jump"],
      lang: ["L", "Tiếng Việt"],
      keys: ["?", "keys"],
      close: ["esc", "close"],
    },
  },
  vi: {
    title: "Hướng dẫn sử dụng",
    contents: "MỤC LỤC",
    side: "Tab ⇄ nội dung",
    hints: {
      scroll: ["j/k", "cuộn"],
      section: ["h/l", "chuyển mục"],
      tab: ["tab", "mục lục/nội dung"],
      jump: ["1-9", "tới mục"],
      lang: ["L", "English"],
      keys: ["?", "phím tắt"],
      close: ["esc", "đóng"],
    },
  },
};
const HINT_ORDER: HintId[] = ["scroll", "section", "tab", "jump", "lang", "keys", "close"];

/** Words of a key, command or value, each coloured by what it is (style.ts). */
function Words(props: { text: string }): JSX.Element {
  return <For each={parts(props.text)}>{(w) => (w.kind === "gap" ? w.text : <span class={`gk gk-${w.kind}`}>{w.text}</span>)}</For>;
}

function Text(props: { text: string }): JSX.Element {
  return (
    <For each={inline(props.text)}>
      {(part) =>
        part.code ? (
          <code class="guide-code">
            <Words text={part.text} />
          </code>
        ) : (
          part.text
        )
      }
    </For>
  );
}

function BlockView(props: { block: Block }): JSX.Element {
  const b = props.block;
  return (
    <Switch>
      <Match when={"p" in b && b}>{(x) => <p class="guide-p"><Text text={x().p} /></p>}</Match>
      <Match when={"tip" in b && b}>
        {(x) => (
          <p class="guide-tip">
            <Text text={x().tip} />
          </p>
        )}
      </Match>
      <Match when={"list" in b && b}>
        {(x) => (
          <ul class="guide-list">
            <For each={x().list}>{(li) => <li><Text text={li} /></li>}</For>
          </ul>
        )}
      </Match>
      <Match when={"keys" in b && b}>
        {(x) => (
          <table class="help guide-keys">
            <tbody>
              <For each={x().keys}>
                {([k, d]) => (
                  <tr>
                    <td class="help-keys">
                      <Words text={k} />
                    </td>
                    <td><Text text={d} /></td>
                  </tr>
                )}
              </For>
            </tbody>
          </table>
        )}
      </Match>
    </Switch>
  );
}

export interface GuideProps {
  onClose: () => void;
  /** "?" from the guide: show the key help instead. */
  onHelp: () => void;
}

export function Guide(props: GuideProps): JSX.Element {
  let body!: HTMLDivElement;
  const [lang, setLang] = createSignal<Lang>(guideLang());
  const [at, setAt] = createSignal(0);
  /** The subsection under the top of the body, "" while the section's own text is on top. */
  const [sub, setSub] = createSignal("");
  /** Which pane has the focus: the CONTENTS list or the text. */
  const [pane, setPane] = createSignal<"toc" | "body">("body");
  /** The cursor of the CONTENTS list, an index into entries(), while that pane has the focus. */
  const [tc, setTc] = createSignal(0);
  const sections = () => GUIDE[lang()];
  /** The CONTENTS rows in order: every section followed by its subsections. */
  const entries = () =>
    sections().flatMap((s, i) => [{ sec: i, sub: "" }, ...(s.children ?? []).map((c) => ({ sec: i, sub: c.id }))]);
  const tcIs = (sec: number, subId: string) => {
    const e = entries()[tc()];
    return !!e && e.sec === sec && e.sub === subId;
  };
  const cur = () => sections()[at()]!;
  const ui = () => UI[lang()];

  function go(i: number) {
    const n = sections().length;
    setAt(Math.max(0, Math.min(n - 1, i)));
    setSub("");
    body.scrollTop = 0;
  }
  /** Scrolls a subsection of the current section to the top of the body. */
  function goSub(id: string) {
    const el = body.querySelector<HTMLElement>(`[data-sub="${id}"]`);
    if (!el) return;
    body.scrollTop += el.getBoundingClientRect().top - body.getBoundingClientRect().top;
    syncSub();
  }
  /** The last subsection heading at or above the top of the body (with a little slack). */
  function syncSub() {
    const top = body.getBoundingClientRect().top + 8;
    let id = "";
    for (const el of body.querySelectorAll<HTMLElement>("[data-sub]")) {
      if (el.getBoundingClientRect().top <= top) id = el.dataset.sub ?? "";
    }
    // At the very end the last subsection counts, even when it is too short to reach the top.
    if (body.scrollTop > 0 && body.scrollTop + body.clientHeight >= body.scrollHeight - 1) {
      const all = body.querySelectorAll<HTMLElement>("[data-sub]");
      id = all[all.length - 1]?.dataset.sub ?? id;
    }
    setSub(id);
  }
  function focusBody() {
    setPane("body");
    body.focus({ preventScroll: true });
  }
  function focusToc() {
    const i = entries().findIndex((e) => e.sec === at() && e.sub === sub());
    setTc(Math.max(0, i));
    setPane("toc");
    showCursor();
  }
  function togglePane() {
    if (pane() === "toc") focusBody();
    else focusToc();
  }
  function showCursor() {
    queueMicrotask(() => document.querySelector<HTMLElement>(".guide-toc .cur")?.scrollIntoView?.({ block: "nearest" }));
  }
  function moveToc(to: number) {
    setTc(Math.max(0, Math.min(entries().length - 1, to)));
    showCursor();
  }
  /** Opens a CONTENTS row: shows its section, scrolls to its subsection, moves the focus to the text. */
  function open(sec: number, subId: string) {
    if (sec !== at() || !subId) go(sec);
    if (subId) goSub(subId);
    focusBody();
  }
  function toggleLang() {
    const next: Lang = lang() === "en" ? "vi" : "en";
    setLang(next);
    saveGuideLang(next);
  }
  function scroll(dy: number | "top" | "end") {
    if (dy === "top") body.scrollTop = 0;
    else if (dy === "end") body.scrollTop = body.scrollHeight;
    else body.scrollTop += dy;
  }

  const hintAct: Record<HintId, (() => void) | null> = {
    scroll: () => scroll(18),
    section: () => go(at() + 1),
    tab: togglePane,
    jump: null,
    lang: toggleLang,
    keys: () => props.onHelp(),
    close: () => props.onClose(),
  };

  function onKey(e: KeyboardEvent) {
    if (e.metaKey || e.altKey) return;
    const row = 18;
    const page = Math.max(row, body.clientHeight - 2 * row);
    let handled = true;
    const inToc = pane() === "toc";
    const here = entries()[tc()];
    if (e.ctrlKey) {
      if (e.key === "f") scroll(page);
      else if (e.key === "b") scroll(-page);
      else handled = false;
    } else if (e.key === "Tab") togglePane();
    else if (inToc && (e.key === "j" || e.key === "ArrowDown")) moveToc(tc() + 1);
    else if (inToc && (e.key === "k" || e.key === "ArrowUp")) moveToc(tc() - 1);
    else if (inToc && (e.key === "g" || e.key === "Home")) moveToc(0);
    else if (inToc && (e.key === "G" || e.key === "End")) moveToc(entries().length - 1);
    else if (inToc && (e.key === "Enter" || e.key === "l" || e.key === "ArrowRight")) {
      if (here) open(here.sec, here.sub);
    } else if (inToc && (e.key === "h" || e.key === "ArrowLeft")) {
      // To the section of the row, or to the one before it when already there.
      const top = entries().findIndex((x) => x.sec === here?.sec && x.sub === "");
      moveToc(top === tc() ? entries().findIndex((x) => x.sec === (here?.sec ?? 0) - 1 && x.sub === "") : top);
    } else if (e.key === "j" || e.key === "ArrowDown") scroll(row);
    else if (e.key === "k" || e.key === "ArrowUp") scroll(-row);
    else if (e.key === "PageDown" || e.key === " ") scroll(page);
    else if (e.key === "PageUp") scroll(-page);
    else if (e.key === "g" || e.key === "Home") scroll("top");
    else if (e.key === "G" || e.key === "End") scroll("end");
    else if (e.key === "l" || e.key === "ArrowRight" || e.key === "]") go(at() + 1);
    else if (e.key === "h" || e.key === "ArrowLeft" || e.key === "[") go(at() - 1);
    else if (/^[1-9]$/.test(e.key)) {
      if (Number(e.key) <= sections().length) go(Number(e.key) - 1);
    }
    else if (e.key === "L") toggleLang();
    else if (e.key === "?") props.onHelp();
    else if (e.key === "Escape" || e.key === "q") props.onClose();
    else handled = false;
    if (!handled) return;
    e.preventDefault();
    e.stopPropagation();
  }
  onMount(() => {
    document.addEventListener("keydown", onKey, true);
    queueMicrotask(() => body.focus({ preventScroll: true })); // after the prompt hands focus back
  });
  onCleanup(() => document.removeEventListener("keydown", onKey, true));

  return (
    <div class="overlay menu-backdrop menu-page" role="dialog" aria-modal="true" aria-labelledby="guide-title" onClick={(e) => e.target === e.currentTarget && props.onClose()}>
      <div class="dialog dialog-help dialog-guide" lang={lang()}>
        <div class="dialog-title guide-title" id="guide-title">
          {ui().title}
          <span class="guide-langs">
            <For each={LANGS}>
              {(l) => (
                <button
                  type="button"
                  class="link"
                  classList={{ "guide-lang-on": l.id === lang() }}
                  aria-pressed={l.id === lang()}
                  tabindex="-1"
                  onClick={() => l.id !== lang() && toggleLang()}
                >
                  [{l.name}]
                </button>
              )}
            </For>
          </span>
        </div>
        <div class="guide-cols">
          <nav class="guide-toc guide-pane" classList={{ focus: pane() === "toc" }} aria-label={ui().contents}>
            <h2 class="help-h">{ui().contents}</h2>
            <div class="guide-toc-scroll">
            <ol>
              <For each={sections()}>
                {(s, i) => (
                  <li>
                    <button
                      type="button"
                      class="guide-toc-item"
                      classList={{
                        sel: pane() === "toc" ? tcIs(i(), "") : i() === at(),
                        cur: pane() === "toc" && tcIs(i(), ""),
                        here: i() === at(),
                      }}
                      aria-current={i() === at() ? "true" : undefined}
                      tabindex="-1"
                      onClick={() => open(i(), "")}
                    >
                      <span class="mk-num">{`<${i() + 1}>`}</span> {s.title}
                    </button>
                    <Show when={s.children?.length}>
                      <ol class="guide-toc-sub">
                        <For each={s.children}>
                          {(c, k) => (
                            <li>
                              <button
                                type="button"
                                class="guide-toc-item guide-toc-child"
                                classList={{ on: i() === at() && sub() === c.id, cur: pane() === "toc" && tcIs(i(), c.id) }}
                                tabindex="-1"
                                onClick={() => open(i(), c.id)}
                              >
                                {`${i() + 1}.${k() + 1}`} {c.title}
                              </button>
                            </li>
                          )}
                        </For>
                      </ol>
                    </Show>
                  </li>
                )}
              </For>
            </ol>
            </div>
            <p class="side-hint">{ui().side}</p>
          </nav>
          <div class="guide-body guide-pane" classList={{ focus: pane() === "body" }} onMouseDown={() => setPane("body")} ref={body} tabindex="0" role="document" aria-labelledby="guide-h" onScroll={syncSub}>
            <h2 class="guide-h" id="guide-h">
              {at() + 1}. {cur().title}
            </h2>
            <For each={cur().blocks}>{(b) => <BlockView block={b} />}</For>
            <For each={cur().children}>
              {(c, k) => (
                <section>
                  <h3 class="guide-h guide-sub" data-sub={c.id}>
                    {at() + 1}.{k() + 1} {c.title}
                  </h3>
                  <For each={c.blocks}>{(b) => <BlockView block={b} />}</For>
                </section>
              )}
            </For>
          </div>
        </div>
        <div class="dialog-foot guide-foot">
          <For each={HINT_ORDER}>
            {(id) => (
              <button
                type="button"
                class="guide-hint"
                tabindex="-1"
                disabled={!hintAct[id]}
                // Keep the focus on the guide, so the keyboard goes on working after a click.
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => hintAct[id]?.()}
              >
                <span class="mk">&lt;{ui().hints[id][0]}&gt;</span> <span class="ml">{ui().hints[id][1]}</span>
              </button>
            )}
          </For>
        </div>
      </div>
    </div>
  );
}

export default Guide;
