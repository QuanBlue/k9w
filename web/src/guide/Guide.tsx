// ":guide": the user guide, one section at a time with a contents tree and a search.
// Loaded on first use (App imports it lazily), so it costs nothing until opened.

import { createContext, createEffect, createMemo, createSignal, For, Match, onCleanup, onMount, Show, Switch, useContext, type JSX } from "solid-js";
import { DialogBox } from "../components/MenuBox";
import { GlossaryColumns } from "../components/GlossaryDialog";
import { featuresOf, type Me } from "../api";
import { GUIDE, inline, placeOf, type Block, type Row, type Section } from "./content";
import { sectionFor, type GuideFrom } from "./from";
import { guideFor, hiddenNote, nearest, readerOf } from "./need";
import { find, ranges, units } from "./search";
import { parts } from "./style";

type HintId = "scroll" | "section" | "tab" | "jump" | "search" | "next" | "link" | "keys" | "close";

const UI = {
  title: "User guide",
  contents: "CONTENTS",
  side: "Tab ⇄ content",
  search: "Search the guide",
  none: "no match",
  tip: "Tip",
  warn: "Warning",
  keyHead: ["Key", "What it does"],
  progress: "Read",
  hints: {
    scroll: ["j/k", "scroll"],
    section: ["h/l", "section"],
    tab: ["tab", "contents/content"],
    jump: ["1-9", "jump"],
    search: ["/", "search"],
    next: ["n/N", "next/previous"],
    link: ["f", "links"],
    keys: ["?", "keys"],
    close: ["esc", "close"],
  },
};
const HINT_ORDER: HintId[] = ["scroll", "section", "tab", "jump", "search", "next", "link", "keys", "close"];

interface Ctx {
  /** The sections shown. */
  sections: () => Section[];
  query: () => string;
  /** The keys of the lines that match, and the one n/N is on. */
  hits: () => Set<string>;
  current: () => string;
  follow: (id: string) => void;
}
const GuideCtx = createContext<Ctx>();

/** The text with the matches of the search marked. */
function Marked(props: { text: string }): JSX.Element {
  const g = useContext(GuideCtx)!;
  const pieces = createMemo(() => {
    const out: { text: string; hit: boolean }[] = [];
    let at = 0;
    for (const [a, b] of ranges(props.text, g.query().trim())) {
      if (a > at) out.push({ text: props.text.slice(at, a), hit: false });
      out.push({ text: props.text.slice(a, b), hit: true });
      at = b;
    }
    if (at < props.text.length) out.push({ text: props.text.slice(at), hit: false });
    return out;
  });
  return <For each={pieces()}>{(p) => (p.hit ? <mark class="guide-mark">{p.text}</mark> : p.text)}</For>;
}

/** Words of a key, command or value, each coloured by what it is (style.ts). */
function Words(props: { text: string }): JSX.Element {
  return (
    <For each={parts(props.text)}>
      {(w) =>
        w.kind === "gap" ? (
          w.text
        ) : (
          <span class={`gk gk-${w.kind}`}>
            <Marked text={w.text} />
          </span>
        )
      }
    </For>
  );
}

function Ref(props: { id: string }): JSX.Element {
  const g = useContext(GuideCtx)!;
  const at = () => placeOf(g.sections(), props.id);
  return (
    <button type="button" class="guide-ref" onClick={() => g.follow(props.id)}>
      <Marked text={`${at()?.num ?? ""} ${at()?.title ?? props.id}`} />
    </button>
  );
}

function Text(props: { text: string }): JSX.Element {
  return (
    <For each={inline(props.text)}>
      {(part) =>
        part.ref ? (
          <Ref id={part.ref} />
        ) : part.code ? (
          <code class="guide-code">
            <Words text={part.text} />
          </code>
        ) : (
          <Marked text={part.text} />
        )
      }
    </For>
  );
}

/** The attributes of a line the search can land on. */
function useLine() {
  const g = useContext(GuideCtx)!;
  return (key: string) => ({
    "data-u": key,
    "data-hit": g.hits().has(key) ? (g.current() === key ? "current" : "yes") : undefined,
  });
}

function BlockView(props: { block: Block; id: string }): JSX.Element {
  const line = useLine();
  const b = props.block;
  const ui = () => UI;
  const table = (rows: Row[], keys: boolean) => (
    <table class={`guide-keys${keys ? "" : " guide-names"}`}>
      <Show when={keys}>
        <thead>
          <tr>
            <th scope="col">{ui().keyHead[0]}</th>
            <th scope="col">{ui().keyHead[1]}</th>
          </tr>
        </thead>
      </Show>
      <tbody>
        <For each={rows}>
          {([k, d], i) => (
            <tr {...line(`${props.id}:${i()}`)}>
              <th scope="row">{keys ? <Words text={k} /> : <Text text={k} />}</th>
              <td>
                <Text text={d} />
              </td>
            </tr>
          )}
        </For>
      </tbody>
    </table>
  );
  const items = (list: string[]) => (
    <For each={list}>
      {(t, i) => (
        <li {...line(`${props.id}:${i()}`)}>
          <Text text={t} />
        </li>
      )}
    </For>
  );
  const note = (kind: "tip" | "warn", text: string) => (
    <p {...line(props.id)} class={`guide-note guide-${kind}`} role="note">
      <strong class="guide-label">{ui()[kind]}</strong> <Text text={text} />
    </p>
  );
  return (
    <Switch>
      <Match when={"text" in b && b}>
        {(x) => (
          <p {...line(props.id)} class="guide-p">
            <Text text={x().text} />
          </p>
        )}
      </Match>
      <Match when={"h" in b && b}>
        {(x) => (
          <h4 {...line(props.id)} class="guide-h4">
            <Text text={x().h} />
          </h4>
        )}
      </Match>
      <Match when={"tip" in b && b}>{(x) => note("tip", x().tip)}</Match>
      <Match when={"warn" in b && b}>{(x) => note("warn", x().warn)}</Match>
      <Match when={"steps" in b && b}>{(x) => <ol class="guide-steps">{items(x().steps)}</ol>}</Match>
      <Match when={"list" in b && b}>{(x) => <ul class="guide-list">{items(x().list)}</ul>}</Match>
      <Match when={"keys" in b && b}>{(x) => table(x().keys, true)}</Match>
      <Match when={"table" in b && b}>{(x) => table(x().table, false)}</Match>
      <Match when={"glossary" in b && b}>{(x) => <GlossaryColumns columns={x().glossary} attrs={(i) => line(`${props.id}:${i}`)} />}</Match>
    </Switch>
  );
}

function SectionBody(props: { section: Section; num: string; sub?: boolean }): JSX.Element {
  const line = useLine();
  const s = props.section;
  return (
    <section>
      <Show
        when={props.sub}
        fallback={
          <h2 {...line(`${s.id}:title`)} class="guide-h" id="guide-h">
            {props.num}. <Text text={s.title} />
          </h2>
        }
      >
        <h3 {...line(`${s.id}:title`)} class="guide-h guide-sub" data-sub={s.id}>
          {props.num} <Text text={s.title} />
        </h3>
      </Show>
      <p {...line(`${s.id}:summary`)} class="guide-summary">
        <Text text={s.summary} />
      </p>
      <For each={s.blocks}>{(b, i) => <BlockView block={b} id={`${s.id}:${i()}`} />}</For>
    </section>
  );
}

export interface GuideProps {
  onClose: () => void;
  /** "?" from the guide: show the key help instead. */
  onHelp: () => void;
  /** The view whose key help led here: open its section. */
  from?: GuideFrom;
  /** The reader: the guide shows only what this account can do (need.ts); all of it when absent. */
  me?: Me;
}

export function Guide(props: GuideProps): JSX.Element {
  let body!: HTMLDivElement;
  let input: HTMLInputElement | undefined;
  let nav!: HTMLElement;
  const [at, setAt] = createSignal(0);
  /** The subsection under the top of the body, "" while the section's own text is on top. */
  const [sub, setSub] = createSignal("");
  /** Which pane has the focus: the CONTENTS tree or the text. */
  const [pane, setPane] = createSignal<"toc" | "body">("body");
  /** The cursor of the CONTENTS tree, an index into entries(), while that pane has the focus. */
  const [tc, setTc] = createSignal(0);
  const [read, setRead] = createSignal(0);
  const [searching, setSearching] = createSignal(false);
  const [query, setQuery] = createSignal("");
  /** The match n/N is on, -1 before the first jump. */
  const [hit, setHit] = createSignal(-1);
  /** Where links were followed from, for Backspace. */
  const back: { sec: number; top: number }[] = [];

  // What this reader can do, read when the guide opens: it does not follow a cluster switch.
  const reader = readerOf(props.me, undefined, props.me && featuresOf(props.me));
  const view = guideFor(GUIDE, reader);
  const note = hiddenNote(view, reader);
  const sections = () => view.secs;
  const ui = () => UI;
  const cur = () => sections()[at()]!;
  const allUnits = createMemo(() => units(sections()));
  const matches = createMemo(() => find(allUnits(), query()));
  const hitKeys = createMemo(() => new Set(matches().map((m) => m.key)));
  const current = () => matches()[hit()]?.key ?? "";
  /** The CONTENTS rows in view: every section, and the subsections of the open one. */
  const entries = () =>
    sections().flatMap((s, i) => [{ sec: i, sub: "" }, ...(i === at() ? (s.children ?? []).map((c) => ({ sec: i, sub: c.id })) : [])]);
  const tcIs = (sec: number, subId: string) => {
    const e = entries()[tc()];
    return pane() === "toc" && !!e && e.sec === sec && e.sub === subId;
  };
  const count = (sec: number, subId?: string) => matches().filter((m) => m.sec === sec && (subId === undefined || m.sub === subId)).length;

  function measure() {
    const max = body.scrollHeight - body.clientHeight;
    setRead(max <= 0 ? 100 : Math.round((Math.min(body.scrollTop, max) / max) * 100));
  }
  /** The last subsection heading at or above the top of the body (with a little slack). */
  function syncSub() {
    measure();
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
  function go(i: number) {
    setAt(Math.max(0, Math.min(sections().length - 1, i)));
    setSub("");
    body.scrollTop = 0;
    measure();
  }
  /** Scrolls an element of the section to the top of the body, or a third down. */
  function reveal(selector: string, lower = false) {
    const el = body.querySelector<HTMLElement>(selector);
    if (!el) return;
    body.scrollTop += el.getBoundingClientRect().top - body.getBoundingClientRect().top - (lower ? body.clientHeight / 3 : 0);
    syncSub();
  }
  function showAt(sec: number, subId: string) {
    if (sec !== at() || !subId) go(sec);
    if (subId) reveal(`[data-sub="${subId}"]`);
  }
  function focusBody() {
    setPane("body");
    body.focus({ preventScroll: true });
  }
  function showCursor() {
    queueMicrotask(() => nav.querySelector<HTMLElement>(".cur")?.scrollIntoView?.({ block: "nearest" }));
  }
  function focusToc() {
    const i = entries().findIndex((e) => e.sec === at() && e.sub === sub());
    setTc(Math.max(0, i));
    setPane("toc");
    showCursor();
  }
  const togglePane = () => (pane() === "toc" ? focusBody() : focusToc());
  function moveToc(to: number) {
    setTc(Math.max(0, Math.min(entries().length - 1, to)));
    showCursor();
  }
  /** Opens a CONTENTS row: shows its section, scrolls to its subsection, moves the focus to the text. */
  function open(sec: number, subId: string) {
    setPane("body"); // first: on a narrow screen the text is hidden behind the contents
    showAt(sec, subId);
    body.focus({ preventScroll: true });
  }
  function follow(id: string) {
    const to = placeOf(sections(), id);
    if (!to) return;
    back.push({ sec: at(), top: body.scrollTop });
    open(to.sec, to.sub);
  }
  function goBack() {
    const to = back.pop();
    if (!to) return;
    go(to.sec);
    body.scrollTop = to.top;
    syncSub();
  }
  /** f: the next link in view, Shift-f the one before. Enter follows it. */
  function nextLink(step: 1 | -1) {
    setPane("body");
    const box = body.getBoundingClientRect();
    const links = [...body.querySelectorAll<HTMLElement>(".guide-ref")].filter((el) => {
      const r = el.getBoundingClientRect();
      return r.bottom > box.top && r.top < box.bottom;
    });
    if (!links.length) return;
    const i = links.indexOf(document.activeElement as HTMLElement);
    const to = i < 0 ? (step > 0 ? 0 : links.length - 1) : (i + step + links.length) % links.length;
    links[to]!.focus({ preventScroll: true });
  }

  function toHit(i: number) {
    const all = matches();
    if (!all.length) return;
    const n = ((i % all.length) + all.length) % all.length;
    setHit(n);
    const m = all[n]!;
    setPane("body");
    if (m.sec !== at()) go(m.sec);
    reveal(`[data-u="${m.key}"]`, true);
    body.focus({ preventScroll: true });
  }
  function nextHit(step: 1 | -1) {
    if (hit() >= 0) return toHit(hit() + step);
    const first = matches().findIndex((m) => m.sec >= at());
    toHit(first < 0 ? 0 : first);
  }
  function openSearch() {
    setSearching(true);
    queueMicrotask(() => {
      input?.focus();
      input?.select();
    });
  }
  function clearSearch() {
    setSearching(false);
    setQuery("");
    setHit(-1);
    focusBody();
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
    search: openSearch,
    next: () => nextHit(1),
    link: () => nextLink(1),
    keys: () => props.onHelp(),
    close: () => props.onClose(),
  };

  function onKey(e: KeyboardEvent) {
    if (e.metaKey || e.altKey) return;
    if (input && e.target === input) {
      // The search box: only Enter, Escape and Tab are the guide's, the rest is typed.
      if (e.isComposing) return;
      if (e.key === "Enter") {
        if (matches().length) {
          setHit(-1);
          nextHit(1);
        }
      } else if (e.key === "Escape") clearSearch();
      else if (e.key === "Tab") focusBody();
      else return;
      e.preventDefault();
      e.stopPropagation();
      return;
    }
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
      if (here) {
        const sec = here.sub ? here.sec : Math.max(0, here.sec - 1);
        setTc(Math.max(0, entries().findIndex((x) => x.sec === sec && x.sub === "")));
        showCursor();
      }
    } else if (e.key === "j" || e.key === "ArrowDown") scroll(row);
    else if (e.key === "k" || e.key === "ArrowUp") scroll(-row);
    else if (e.key === "PageDown" || e.key === " ") scroll(page);
    else if (e.key === "PageUp") scroll(-page);
    else if (e.key === "g" || e.key === "Home") scroll("top");
    else if (e.key === "G" || e.key === "End") scroll("end");
    else if (e.key === "l" || e.key === "ArrowRight" || e.key === "]") go(at() + 1);
    else if (e.key === "h" || e.key === "ArrowLeft" || e.key === "[") go(at() - 1);
    else if (/^[1-9]$/.test(e.key)) {
      if (Number(e.key) <= sections().length) {
        go(Number(e.key) - 1);
        if (inToc) focusToc();
      }
    } else if (e.key === "/") openSearch();
    else if (e.key === "n" && query()) nextHit(1);
    else if (e.key === "N" && query()) nextHit(-1);
    else if (e.key === "f") nextLink(1);
    else if (e.key === "F") nextLink(-1);
    else if (e.key === "Backspace") goBack();
    else if (e.key === "?") props.onHelp();
    else if (e.key === "Escape" && searching()) clearSearch();
    else if (e.key === "Escape" || e.key === "q") props.onClose();
    else handled = false;
    if (!handled) return;
    e.preventDefault();
    e.stopPropagation();
  }
  onMount(() => {
    document.addEventListener("keydown", onKey, true);
    queueMicrotask(() => {
      body.focus({ preventScroll: true }); // after the prompt hands focus back
      const to = props.from && placeOf(sections(), nearest(GUIDE, sections(), sectionFor(props.from)));
      if (to) showAt(to.sec, to.sub);
      else measure();
    });
  });
  onCleanup(() => document.removeEventListener("keydown", onKey, true));
  // The contents keep the current place in view.
  createEffect(() => {
    at();
    sub();
    queueMicrotask(() => nav.querySelector<HTMLElement>('[aria-current="true"]')?.scrollIntoView?.({ block: "nearest" }));
  });

  const crumb = () => {
    const top = placeOf(sections(), cur().id)!;
    const inner = sub() ? placeOf(sections(), sub()) : null;
    return { top: `${top.num} ${top.title}`, sub: inner ? `${inner.num} ${inner.title}` : "" };
  };

  const ctx: Ctx = { sections, query, hits: hitKeys, current, follow };

  return (
    <div
      class="overlay menu-backdrop menu-page"
      role="dialog"
      aria-modal="true"
      aria-labelledby="guide-title"
      lang="en"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) {
          e.preventDefault();
          props.onClose();
        }
      }}
    >
      <DialogBox
        title={ui().title}
        titleId="guide-title"
        class="dialog-help dialog-guide"
        foot={
          <For each={HINT_ORDER}>
            {(id) => (
              <Show when={id !== "next" || query()}>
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
              </Show>
            )}
          </For>
        }
      >
        <GuideCtx.Provider value={ctx}>
          <div class="guide-top">
            <button type="button" class="guide-toggle" tabindex="-1" aria-expanded={pane() === "toc"} onClick={togglePane}>
              ☰ {ui().contents}
            </button>
            <div class="guide-crumb">
              <span>{crumb().top}</span>
              <Show when={crumb().sub}>
                <span class="guide-crumb-sep" aria-hidden="true">
                  ›
                </span>
                <span class="guide-crumb-sub">{crumb().sub}</span>
              </Show>
            </div>
            <Show when={searching()}>
              <div class="guide-search" role="search">
                <span aria-hidden="true">/</span>
                <input
                  ref={input}
                  type="text"
                  aria-label={ui().search}
                  placeholder={ui().search}
                  value={query()}
                  spellcheck={false}
                  autocomplete="off"
                  onInput={(e) => {
                    setQuery(e.currentTarget.value);
                    setHit(-1);
                  }}
                />
                <span class="guide-count" role="status">
                  {!query().trim() ? "" : matches().length ? `${hit() + 1}/${matches().length}` : ui().none}
                </span>
                {/* mousedown is kept from moving the focus, so typing in the field goes on. */}
                <button type="button" class="btn btn-dim guide-step" tabindex="-1" title="Previous match (N)" aria-label="Previous match" disabled={!matches().length} onMouseDown={(e) => e.preventDefault()} onClick={() => nextHit(-1)}>
                  ▲
                </button>
                <button type="button" class="btn btn-dim guide-step" tabindex="-1" title="Next match (n)" aria-label="Next match" disabled={!matches().length} onMouseDown={(e) => e.preventDefault()} onClick={() => nextHit(1)}>
                  ▼
                </button>
              </div>
            </Show>
            <span class="guide-pct">{read()}%</span>
          </div>
          <div class="guide-progress" role="progressbar" aria-label={ui().progress} aria-valuemin="0" aria-valuemax="100" aria-valuenow={read()}>
            <div style={{ width: `${read()}%` }} />
          </div>
          <div class="guide-cols" classList={{ "show-toc": pane() === "toc" }}>
            <nav ref={nav} class="guide-toc guide-pane" classList={{ focus: pane() === "toc" }} aria-label={ui().contents}>
              <h2 class="help-h">{ui().contents}</h2>
              <div class="guide-toc-scroll">
                <ul role="tree">
                  <For each={sections()}>
                    {(s, i) => (
                      <li role="none">
                        <button
                          type="button"
                          role="treeitem"
                          class="guide-toc-item"
                          classList={{ sel: pane() !== "toc" && i() === at() && !sub(), cur: tcIs(i(), ""), here: i() === at() }}
                          aria-current={i() === at() && !sub() ? "true" : undefined}
                          aria-expanded={s.children?.length ? i() === at() : undefined}
                          tabindex="-1"
                          onClick={() => open(i(), "")}
                        >
                          <span class="mk-num">{`<${i() + 1}>`}</span>
                          <span class="guide-toc-title">{s.title}</span>
                          <Show when={query() && count(i())}>
                            <span class="guide-toc-count">{count(i())}</span>
                          </Show>
                          <span class="guide-toc-mark" aria-hidden="true">
                            {s.children?.length ? (i() === at() ? "▾" : "▸") : " "}
                          </span>
                        </button>
                        <Show when={i() === at() && s.children?.length}>
                          <ul class="guide-toc-sub" role="group">
                            <For each={s.children}>
                              {(c, k) => (
                                <li role="none">
                                  <button
                                    type="button"
                                    role="treeitem"
                                    class="guide-toc-item guide-toc-child"
                                    classList={{ on: sub() === c.id, cur: tcIs(i(), c.id) }}
                                    aria-current={sub() === c.id ? "true" : undefined}
                                    tabindex="-1"
                                    onClick={() => open(i(), c.id)}
                                  >
                                    <span class="guide-toc-num">{`${i() + 1}.${k() + 1}`}</span>
                                    <span class="guide-toc-title">{c.title}</span>
                                    <Show when={query() && count(i(), c.id)}>
                                      <span class="guide-toc-count">{count(i(), c.id)}</span>
                                    </Show>
                                  </button>
                                </li>
                              )}
                            </For>
                          </ul>
                        </Show>
                      </li>
                    )}
                  </For>
                </ul>
                <Show when={note}>
                  <p class="guide-hidden">{note}</p>
                </Show>
              </div>
              <p class="side-hint">{ui().side}</p>
            </nav>
            <div
              class="guide-body guide-pane"
              classList={{ focus: pane() === "body" }}
              onMouseDown={() => setPane("body")}
              ref={body}
              tabindex="0"
              role="document"
              aria-labelledby="guide-h"
              onScroll={syncSub}
            >
              {/* Keyed: a section is built anew, so its blocks never carry over. */}
              <Show when={cur()} keyed>
                {(s) => (
                  <>
                    <SectionBody section={s} num={`${at() + 1}`} />
                    <For each={s.children}>{(c, k) => <SectionBody section={c} num={`${at() + 1}.${k() + 1}`} sub />}</For>
                  </>
                )}
              </Show>
            </div>
          </div>
        </GuideCtx.Provider>
      </DialogBox>
    </div>
  );
}

export default Guide;
