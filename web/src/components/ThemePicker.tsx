// ":theme" picker: themes grouped Dark / Light / Auto, each with a swatch strip. Moving
// previews the theme on the whole app; Enter keeps it, Esc goes back to the previous one.

import { createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { autoPair, previewTheme, setTheme, themePref, type AutoPair } from "../theme";
import { THEMES, themeById } from "../themes";

type Row = { group: string } | { id: string };

const ROWS: Row[] = [
  { group: "Dark" },
  ...THEMES.filter((t) => t.scheme === "dark").map((t) => ({ id: t.id })),
  { group: "Light" },
  ...THEMES.filter((t) => t.scheme === "light").map((t) => ({ id: t.id })),
  { group: "Auto (follows the OS)" },
  { id: "auto" },
];
const IDS = ROWS.flatMap((r) => ("id" in r ? [r.id] : []));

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
  const start = themePref();
  const [i, setI] = createSignal(Math.max(0, IDS.indexOf(start)));
  const [pair, setPair] = createSignal<AutoPair>({ ...autoPair() });
  const cur = () => IDS[i()]!;
  const label = (id: string) => (id === "auto" ? `auto (${themeById(pair().dark)!.name} / ${themeById(pair().light)!.name})` : themeById(id)!.name);

  // Live preview of the entry under the cursor (and of the staged Auto pair).
  const shown = createMemo(() => ({ pref: cur(), pair: pair() }));
  const preview = () => previewTheme(shown());

  function keep() {
    setTheme(cur(), pair());
    props.onClose(true);
  }
  function cancel() {
    previewTheme(null);
    props.onClose(false);
  }
  function onKey(e: KeyboardEvent) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    const n = IDS.length;
    let handled = true;
    if (e.key === "j" || e.key === "ArrowDown") setI((x) => Math.min(n - 1, x + 1));
    else if (e.key === "k" || e.key === "ArrowUp") setI((x) => Math.max(0, x - 1));
    else if (e.key === "g" || e.key === "Home") setI(0);
    else if (e.key === "G" || e.key === "End") setI(n - 1);
    else if (e.key === "Enter") keep();
    else if (e.key === "Escape" || e.key === "q") cancel();
    else if (e.key === "a" && cur() !== "auto") {
      const t = themeById(cur())!;
      setPair((p) => ({ ...p, [t.scheme]: t.id }));
    } else handled = false;
    if (!handled) return;
    e.preventDefault();
    e.stopPropagation();
    if (document.contains(list)) {
      preview();
      document.getElementById(`theme-${cur()}`)?.scrollIntoView({ block: "nearest" });
    }
  }
  onMount(() => {
    document.addEventListener("keydown", onKey, true);
    queueMicrotask(() => list.focus({ preventScroll: true })); // after the prompt hands focus back
    preview();
  });
  onCleanup(() => document.removeEventListener("keydown", onKey, true));

  return (
    <div class="overlay overlay-clear" role="dialog" aria-modal="true" aria-labelledby="theme-title">
      <div class="dialog picker theme-picker">
        <div class="dialog-title" id="theme-title">
          Themes
        </div>
        <div ref={list} class="picker-list" role="listbox" tabindex="0" aria-labelledby="theme-title" aria-activedescendant={`theme-${cur()}`}>
          <For each={ROWS}>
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
                    setI(IDS.indexOf(r.id));
                    keep();
                  }}
                >
                  <span class="theme-name">
                    {r.id === start ? "* " : "  "}
                    {label(r.id)}
                  </span>
                  <span class="swatches">
                    <Show when={r.id === "auto"} fallback={<Swatch id={r.id} />}>
                      <Swatch id={pair().dark} />
                      <Swatch id={pair().light} />
                    </Show>
                  </span>
                </div>
              )
            }
          </For>
        </div>
        <div class="dialog-foot">&lt;j/k&gt; preview · &lt;enter&gt; keep · &lt;a&gt; use for auto · &lt;esc&gt; cancel</div>
      </div>
    </div>
  );
}

