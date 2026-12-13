// Multi-select namespace dropdown anchored via Select's .k-select / .k-pop primitives.

import { createMemo, createSignal, For, Show, type JSX } from "solid-js";
import { usePopup } from "../../components/Select";
import { parseList } from "./api";
import { noMouseFocus } from "./shared";

export interface NsMultiSelectProps {
  id: string;
  label: string;
  placeholder: string;
  selected: readonly string[];
  options: readonly string[];
  disabled?: boolean;
  describedBy?: string;
  onFocus?: () => void;
  onChange: (next: string[]) => void;
}

export function NsMultiSelect(props: NsMultiSelectProps): JSX.Element {
  const [open, setOpen] = createSignal(false);
  const [filter, setFilter] = createSignal("");
  const [active, setActive] = createSignal(0);
  let wrap: HTMLDivElement | undefined;
  let btn: HTMLButtonElement | undefined;
  let pop: HTMLDivElement | undefined;
  let filterEl: HTMLInputElement | undefined;

  const allOptions = createMemo(() => {
    const seen = new Set<string>();
    const out: string[] = [];
    for (const o of props.options) {
      if (!seen.has(o)) {
        seen.add(o);
        out.push(o);
      }
    }
    for (const o of props.selected) {
      if (!seen.has(o)) {
        seen.add(o);
        out.push(o);
      }
    }
    return out.sort();
  });

  const shown = createMemo(() => {
    const q = filter().trim().toLowerCase();
    const list = allOptions();
    return q ? list.filter((o) => o.toLowerCase().includes(q)) : list;
  });

  usePopup(() => btn, () => pop, () => open(), () => shown().length, () => setOpen(false));

  const toggle = (name: string) => {
    const cur = props.selected;
    props.onChange(cur.includes(name) ? cur.filter((x) => x !== name) : [...cur, name]);
  };

  const openMenu = () => {
    setFilter("");
    setActive(0);
    setOpen(true);
    queueMicrotask(() => filterEl?.focus?.());
  };

  const commitTypedOrActive = () => {
    const raw = filter().trim();
    const list = shown();
    const items = raw ? parseList(raw) : [];
    if (items.length === 1 && list.includes(items[0]!)) {
      toggle(items[0]!);
      setFilter("");
      setActive(0);
      return;
    }
    if (items.length > 0) {
      const merged = [...props.selected];
      for (const n of items) if (!merged.includes(n)) merged.push(n);
      props.onChange(merged);
      setFilter("");
      setActive(0);
      return;
    }
    const pick = list[active()];
    if (pick) toggle(pick);
  };

  return (
    <div
      ref={wrap}
      class="set-multi al-ns-multi"
      onFocusOut={(e) => {
        const to = e.relatedTarget as Node | null;
        if (open() && !(to && (wrap?.contains?.(to) || pop?.contains?.(to)))) setOpen(false);
      }}
    >
      <button
        ref={btn}
        id={props.id}
        type="button"
        class="k-select set-multi-btn al-ns-btn"
        disabled={props.disabled}
        aria-haspopup="listbox"
        aria-expanded={open()}
        aria-label={props.label}
        aria-describedby={props.describedBy}
        onMouseDown={noMouseFocus}
        onFocus={() => props.onFocus?.()}
        onClick={() => {
          props.onFocus?.();
          if (open()) setOpen(false);
          else openMenu();
        }}
        onKeyDown={(e) => {
          if (!open()) {
            if (e.key === "Enter" || e.key === " " || e.key === "ArrowDown") {
              e.preventDefault();
              e.stopPropagation();
              openMenu();
            }
            return;
          }
          if (e.key === "Escape") {
            e.preventDefault();
            e.stopPropagation();
            setOpen(false);
          }
        }}
      >
        <For each={props.selected} fallback={<span class="set-chip set-chip-none">{props.placeholder}</span>}>
          {(n) => (
            <span class="set-chip">
              {n}{" "}
              <span
                role="button"
                tabindex="-1"
                class="set-chip-x"
                aria-label={`Remove ${n}`}
                onMouseDown={noMouseFocus}
                onClick={(e) => {
                  e.stopPropagation();
                  toggle(n);
                }}
              >
                ×
              </span>
            </span>
          )}
        </For>
        <span class="k-sel-caret set-multi-caret" aria-hidden="true">
          {open() ? "▴" : "▾"}
        </span>
      </button>
      <Show when={open()}>
        <div ref={pop} class="k-pop al-ns-pop" data-popup="" tabindex="-1">
          <input
            ref={filterEl}
            class="k-pop-filter"
            placeholder="filter or type + Enter"
            aria-label={`Filter ${props.label}`}
            value={filter()}
            onInput={(e) => {
              setFilter(e.currentTarget.value);
              setActive(0);
            }}
            onKeyDown={(e) => {
              const len = shown().length;
              switch (e.key) {
                case "ArrowDown":
                  if (!len) return;
                  e.preventDefault();
                  e.stopPropagation();
                  setActive((a) => Math.min(a + 1, len - 1));
                  return;
                case "ArrowUp":
                  if (!len) return;
                  e.preventDefault();
                  e.stopPropagation();
                  setActive((a) => Math.max(a - 1, 0));
                  return;
                case "Enter":
                  e.preventDefault();
                  e.stopPropagation();
                  commitTypedOrActive();
                  return;
                case "Escape":
                  e.preventDefault();
                  e.stopPropagation();
                  setOpen(false);
                  btn?.focus?.();
                  return;
              }
            }}
          />
          <ul class="k-pop-list" role="listbox" aria-multiselectable="true" aria-label={props.label}>
            <For each={shown()}>
              {(n, idx) => {
                const picked = () => props.selected.includes(n);
                return (
                  <li
                    role="option"
                    aria-selected={picked()}
                    class="k-opt"
                    classList={{ "k-opt-hi": active() === idx() }}
                    onMouseMove={() => setActive(idx())}
                    onMouseDown={noMouseFocus}
                    onClick={() => toggle(n)}
                  >
                    <span class="k-opt-mark" aria-hidden="true">
                      {picked() ? "✓" : " "}
                    </span>
                    <span class="k-opt-text">{n}</span>
                  </li>
                );
              }}
            </For>
            <Show when={shown().length === 0}>
              <li class="k-opt-none">{filter().trim() ? "press Enter to add" : "no namespaces loaded"}</li>
            </Show>
          </ul>
          <div class="k-pop-foot">click toggles · enter adds custom · esc closes</div>
        </div>
      </Show>
    </div>
  );
}
