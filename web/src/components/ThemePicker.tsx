// ":theme" picker: themes grouped Dark / Light / Auto, each with a swatch strip. Moving
// previews the theme on the whole app; Enter keeps it, Esc goes back to the previous one.
// The list scrolls (there are dozens of themes); "/" filters it by name.

import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { autoPair, previewTheme, setTheme, themePref, type AutoPair } from "../theme";
import { THEMES, themeById } from "../themes";
import { Hints, MenuBox } from "./MenuBox";

type Row = { group: string } | { id: string };

const AUTO_NAME = "auto";

/** True when the letters of q appear in name in order (a substring is the tight case). */
function fuzzy(name: string, q: string): boolean {
  const n = name.toLowerCase();
  let at = 0;
  for (const c of q.toLowerCase().replace(/\s+/g, "")) {
    at = n.indexOf(c, at);
    if (at < 0) return false;
    at++;
  }
  return true;
}

function rowsFor(q: string): Row[] {
  const pick = (scheme: "dark" | "light") => THEMES.filter((t) => t.scheme === scheme && fuzzy(t.name, q)).map((t) => ({ id: t.id }));
  const dark = pick("dark");
  const light = pick("light");
  return [
    ...(dark.length ? [{ group: "Dark" }, ...dark] : []),
    ...(light.length ? [{ group: "Light" }, ...light] : []),
    ...(fuzzy(AUTO_NAME, q) ? [{ group: "Auto (follows the OS)" }, { id: "auto" }] : []),
  ];
}

/** Swatch strip: the theme's background with its main colours; the colours come from the
 *  theme's own CSS block, which the data-theme attribute applies to this element. */
function Swatch(props: { id: string }): JSX.Element {
  return (
    <span class="swatch" data-theme={props.id} aria-hidden="true">
      <i />
      <i />
      <i />
      <i />
      <i />
      <i />
      <i />
      <i />
    </span>
  );
}

export function ThemePicker(props: { onClose: (kept: boolean) => void }): JSX.Element {
  let list!: HTMLDivElement;
  let filterInput!: HTMLInputElement;
  const start = themePref();
  const [q, setQ] = createSignal("");
  const rows = createMemo(() => rowsFor(q()));
  const ids = createMemo(() => rows().flatMap((r) => ("id" in r ? [r.id] : [])));
  const [sel, setSel] = createSignal(start);
  const [pair, setPair] = createSignal<AutoPair>({ ...autoPair() });
  const [note, setNote] = createSignal("");
  const idx = () => ids().indexOf(sel());
  const cur = () => (idx() >= 0 ? sel() : (ids()[0] ?? start));
  const label = (id: string) => (id === "auto" ? `auto (${themeById(pair().dark)!.name} / ${themeById(pair().light)!.name})` : themeById(id)!.name);
  const move = (to: (i: number, n: number) => number) => {
    const l = ids();
    if (l.length) setSel(l[Math.max(0, Math.min(l.length - 1, to(Math.max(0, idx()), l.length)))]!);
  };

  // Live preview of the entry under the cursor (and of the staged Auto pair).
  createEffect(() => previewTheme({ pref: cur(), pair: pair() }));
  // Keep the selected row in view; the first row also brings its group header.
  createEffect(() => {
    const id = cur();
    queueMicrotask(() => {
      if (!document.contains(list)) return;
      if (ids()[0] === id) list.scrollTop = 0;
      else document.getElementById(`theme-${id}`)?.scrollIntoView({ block: "nearest" });
    });
  });

  function setAuto(id: string) {
    if (!ids().length) return;
    const t = themeById(id);
    if (!t) return;
    setPair((p) => ({ ...p, [t.scheme]: t.id }));
    setNote(`Auto ${t.scheme} set to ${t.name}`);
  }
  function keep() {
    if (!ids().length) return;
    setTheme(cur(), pair());
    props.onClose(true);
  }
  function cancel() {
    previewTheme(null);
    props.onClose(false);
  }
  /** Esc: the filter first, then the picker. */
  function escape() {
    if (q()) {
      setQ("");
      filterInput.blur();
      list.focus({ preventScroll: true });
    } else cancel();
  }
  function onKey(e: KeyboardEvent) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    const typing = e.target === filterInput;
    if (typing && e.key !== "Escape" && e.key !== "Enter" && e.key !== "ArrowDown" && e.key !== "ArrowUp") {
      e.stopPropagation(); // typed into the filter: no global key sees it
      return;
    }
    let handled = true;
    if (e.key === "ArrowDown" || (!typing && e.key === "j")) move((i) => i + 1);
    else if (e.key === "ArrowUp" || (!typing && e.key === "k")) move((i) => i - 1);
    else if (e.key === "Home" || (!typing && e.key === "g")) move(() => 0);
    else if (e.key === "End" || (!typing && e.key === "G")) move((_, n) => n - 1);
    else if (e.key === "Enter") keep();
    else if (e.key === "Escape" || (!typing && e.key === "q")) escape();
    else if (e.key === "/" && !typing) filterInput.focus();
    else if (e.key === "a" && !typing && cur() !== "auto") setAuto(cur());
    else handled = false;
    if (!handled) return;
    e.preventDefault();
    e.stopPropagation();
  }
  onMount(() => {
    document.addEventListener("keydown", onKey, true);
    queueMicrotask(() => list.focus({ preventScroll: true })); // after the prompt hands focus back
  });
  onCleanup(() => document.removeEventListener("keydown", onKey, true));

  return (
    <MenuBox
      title="Themes"
      count={ids().length}
      titleId="theme-title"
      modal
      overlay
      class="picker theme-picker"
      onClose={cancel}
      foot={<Hints items={[["j/k", "preview"], ["/", "filter"], ["enter", "keep"], ["a", "use for auto"], ["esc", "cancel"]]} />}
    >
        <input
          ref={filterInput}
          class="theme-filter"
          type="text"
          placeholder="/ to filter"
          aria-label="Filter themes"
          autocomplete="off"
          spellcheck={false}
          value={q()}
          onInput={(e) => setQ(e.currentTarget.value)}
        />
        <div ref={list} class="picker-list theme-list" role="listbox" tabindex="0" aria-labelledby="theme-title" aria-activedescendant={ids().length ? `theme-${cur()}` : undefined}>
          <For each={rows()}>
            {(r) =>
              "group" in r ? (
                <div class="picker-group" role="presentation">
                  {r.group}
                </div>
              ) : (
                <div
                  id={`theme-${r.id}`}
                  role="option"
                  class="picker-item theme-item"
                  classList={{ sel: cur() === r.id }}
                  aria-selected={cur() === r.id}
                  onClick={() => {
                    setSel(r.id);
                    keep();
                  }}
                >
                  <span class="theme-name">
                    {r.id === start ? "* " : "  "}
                    {label(r.id)}
                    <Show when={r.id !== "auto" && pair().dark === r.id}>
                      <span class="theme-auto-tag"> [auto-dark]</span>
                    </Show>
                    <Show when={r.id !== "auto" && pair().light === r.id}>
                      <span class="theme-auto-tag"> [auto-light]</span>
                    </Show>
                  </span>
                  <span class="theme-right">
                    <Show when={r.id !== "auto" && pair().dark !== r.id && pair().light !== r.id}>
                      <button
                        type="button"
                        class="theme-auto-btn"
                        tabindex="-1"
                        title={`Use ${themeById(r.id)!.name} for auto ${themeById(r.id)!.scheme} (a)`}
                        onClick={(e) => {
                          e.stopPropagation();
                          setSel(r.id);
                          setAuto(r.id);
                        }}
                      >
                        auto
                      </button>
                    </Show>
                    <span class="swatches">
                      <Show when={r.id === "auto"} fallback={<Swatch id={r.id} />}>
                        <Swatch id={pair().dark} />
                        <Swatch id={pair().light} />
                      </Show>
                    </span>
                  </span>
                </div>
              )
            }
          </For>
          <Show when={!ids().length}>
            <div class="picker-note">  no theme matches "{q()}"</div>
          </Show>
        </div>
        <Show when={note()}>
          <div class="theme-note" role="status">
            {note()}
          </div>
        </Show>
    </MenuBox>
  );
}
