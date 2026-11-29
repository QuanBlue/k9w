// ":guide": the user guide, one section at a time with a table of contents.
// Loaded on first use (App imports it lazily), so it costs nothing until opened.

import { createSignal, For, Match, onCleanup, onMount, Switch, type JSX } from "solid-js";
import { GUIDE, guideLang, inline, LANGS, saveGuideLang, type Block, type Lang } from "./content";

const UI: Record<Lang, { title: string; contents: string; foot: string }> = {
  en: {
    title: "User guide",
    contents: "CONTENTS",
    foot: "<j/k> scroll  <h/l> section  <1-9> jump  <shift-l> Tiếng Việt  <?> keys  <esc> close",
  },
  vi: {
    title: "Hướng dẫn sử dụng",
    contents: "MỤC LỤC",
    foot: "<j/k> cuộn  <h/l> chuyển mục  <1-9> tới mục  <shift-l> English  <?> phím tắt  <esc> đóng",
  },
};

function Text(props: { text: string }): JSX.Element {
  return (
    <For each={inline(props.text)}>{(part) => (part.code ? <code class="guide-code">{part.text}</code> : part.text)}</For>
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
                    <td class="help-keys">{k}</td>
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
  const sections = () => GUIDE[lang()];
  const cur = () => sections()[at()]!;
  const ui = () => UI[lang()];

  function go(i: number) {
    const n = sections().length;
    setAt(Math.max(0, Math.min(n - 1, i)));
    body.scrollTop = 0;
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

  function onKey(e: KeyboardEvent) {
    if (e.metaKey || e.altKey) return;
    const row = 18;
    const page = Math.max(row, body.clientHeight - 2 * row);
    let handled = true;
    if (e.ctrlKey) {
      if (e.key === "f") scroll(page);
      else if (e.key === "b") scroll(-page);
      else handled = false;
    } else if (e.key === "j" || e.key === "ArrowDown") scroll(row);
    else if (e.key === "k" || e.key === "ArrowUp") scroll(-row);
    else if (e.key === "PageDown" || e.key === " ") scroll(page);
    else if (e.key === "PageUp") scroll(-page);
    else if (e.key === "g" || e.key === "Home") scroll("top");
    else if (e.key === "G" || e.key === "End") scroll("end");
    else if (e.key === "l" || e.key === "ArrowRight" || e.key === "]" || (e.key === "Tab" && !e.shiftKey)) go(at() + 1);
    else if (e.key === "h" || e.key === "ArrowLeft" || e.key === "[" || (e.key === "Tab" && e.shiftKey)) go(at() - 1);
    else if (/^[1-9]$/.test(e.key)) go(Number(e.key) - 1);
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
    <div class="overlay" role="dialog" aria-modal="true" aria-labelledby="guide-title" onClick={(e) => e.target === e.currentTarget && props.onClose()}>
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
          <nav class="guide-toc" aria-label={ui().contents}>
            <h2 class="help-h">{ui().contents}</h2>
            <ol>
              <For each={sections()}>
                {(s, i) => (
                  <li>
                    <button
                      type="button"
                      class="guide-toc-item"
                      classList={{ sel: i() === at() }}
                      aria-current={i() === at() ? "true" : undefined}
                      tabindex="-1"
                      onClick={() => go(i())}
                    >
                      <span class="mk-num">{i() < 9 ? `<${i() + 1}>` : "   "}</span> {s.title}
                    </button>
                  </li>
                )}
              </For>
            </ol>
          </nav>
          <div class="guide-body" ref={body} tabindex="0" role="document" aria-labelledby="guide-h">
            <h2 class="guide-h" id="guide-h">
              {at() + 1}. {cur().title}
            </h2>
            <For each={cur().blocks}>{(b) => <BlockView block={b} />}</For>
          </div>
        </div>
        <div class="dialog-foot">{ui().foot}</div>
      </div>
    </div>
  );
}

export default Guide;
