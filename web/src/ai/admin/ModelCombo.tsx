// The model id field of the AI admin page: a text input that filters the models the provider
// listed as you type and offers them in a list under it. Free text stays allowed (a model the
// server does not list). The arrows move in the list, Enter picks, Esc closes it; with the
// list closed those two keys go on to the page (Esc leaves the field, Enter too).

import { createEffect, createMemo, createSignal, createUniqueId, For, onCleanup, Show, type JSX } from "solid-js";
import type { ListedModel } from "../adminApi";
import { filterModels } from "./models";

export interface ModelComboProps {
  value: string;
  models: () => ListedModel[];
  onInput: (v: string) => void;
  onPick: (m: ListedModel) => void;
  /** The field got the focus: a chance to load the list. */
  onOpen?: () => void;
  disabled?: boolean;
  invalid?: boolean;
  /** The DOM id of the input (the toolbar's m key focuses the add row's). */
  inputId?: string;
}

export function ModelCombo(p: ModelComboProps): JSX.Element {
  const uid = createUniqueId();
  const listId = `aia-combo-${uid}`;
  const optId = (i: number) => `${listId}-${i}`;
  const [open, setOpen] = createSignal(false);
  const [hi, setHi] = createSignal(-1);
  const match = createMemo(() => filterModels(p.models(), p.value));
  const visible = () => open() && !p.disabled && match().shown.length > 0;
  let input: HTMLInputElement | undefined;
  let ul: HTMLUListElement | undefined;

  /**
   * The list is fixed to the window, so the scrolling section does not cut it off: under the
   * input, or above it when there is no room below.
   */
  function place() {
    if (!input || !ul) return;
    const r = input.getBoundingClientRect();
    const gap = 2;
    const room = 8;
    ul.style.left = `${r.left}px`;
    ul.style.minWidth = `${r.width}px`;
    ul.style.maxHeight = "";
    const h = ul.offsetHeight;
    const below = window.innerHeight - r.bottom - gap - room;
    const above = r.top - gap - room;
    if (h <= below || below >= above) {
      ul.style.top = `${r.bottom + gap}px`;
      ul.style.bottom = "";
      if (h > below) ul.style.maxHeight = `${Math.max(below, 80)}px`;
    } else {
      ul.style.top = "";
      ul.style.bottom = `${window.innerHeight - r.top + gap}px`;
      if (h > above) ul.style.maxHeight = `${Math.max(above, 80)}px`;
    }
  }
  createEffect(() => {
    if (!visible()) return;
    match();
    queueMicrotask(place);
    window.addEventListener("scroll", place, true);
    window.addEventListener("resize", place);
    onCleanup(() => {
      window.removeEventListener("scroll", place, true);
      window.removeEventListener("resize", place);
    });
  });

  const pick = (m: ListedModel) => {
    setOpen(false);
    setHi(-1);
    p.onPick(m);
  };
  const moveHi = (to: number) => {
    const n = match().shown.length;
    const i = (to + n) % n;
    setHi(i);
    document.getElementById(optId(i))?.scrollIntoView({ block: "nearest" });
  };

  function onKey(e: KeyboardEvent) {
    switch (e.key) {
      case "ArrowDown":
      case "ArrowUp":
        if (match().shown.length === 0) return;
        e.preventDefault();
        e.stopPropagation();
        if (!open()) {
          setOpen(true);
          return;
        }
        return moveHi(hi() < 0 ? (e.key === "ArrowDown" ? 0 : -1) : hi() + (e.key === "ArrowDown" ? 1 : -1));
      case "Enter": {
        const m = visible() ? match().shown[hi()] : undefined;
        if (!m) return;
        e.preventDefault();
        e.stopPropagation();
        return pick(m);
      }
      case "Escape":
        if (!visible()) return;
        e.preventDefault();
        e.stopPropagation();
        setOpen(false);
        setHi(-1);
    }
  }

  return (
    <div class="k-cmb aia-combo" classList={{ "aia-combo-has": p.models().length > 0 }}>
      <input
        ref={input}
        id={p.inputId}
        class="set-input aia-mid aia-first"
        role="combobox"
        aria-label="Model id"
        aria-expanded={visible()}
        aria-controls={listId}
        aria-autocomplete="list"
        aria-activedescendant={visible() && hi() >= 0 ? optId(hi()) : undefined}
        aria-invalid={p.invalid}
        placeholder={p.models().length > 0 ? "type to filter, or pick" : "model id"}
        autocomplete="off"
        autocapitalize="off"
        spellcheck={false}
        disabled={p.disabled}
        value={p.value}
        // Native listeners: the section's own key handler (also native, on the container) would
        // otherwise see Enter and Esc first.
        on:keydown={onKey}
        onInput={(e) => {
          setOpen(true);
          setHi(-1);
          p.onInput(e.currentTarget.value);
        }}
        onFocus={() => {
          setOpen(true);
          p.onOpen?.();
        }}
        onClick={() => setOpen(true)}
        onBlur={() => {
          setOpen(false);
          setHi(-1);
        }}
      />
      <Show when={p.models().length > 0 && !p.disabled}>
        {/* The affordance of the loaded list: a click opens or closes it, and the input keeps the focus. */}
        <span
          class="k-sel-caret k-cmb-caret aia-combo-caret"
          role="presentation"
          title={`${p.models().length} models: click to ${visible() ? "close" : "open"} the list`}
          onMouseDown={(e) => {
            e.preventDefault();
            if (visible()) return setOpen(false);
            input?.focus();
            setOpen(true);
            p.onOpen?.();
          }}
        >
          {visible() ? "▴" : "▾"}
        </span>
      </Show>
      <Show when={visible()}>
        <ul
          ref={(el) => {
            ul = el;
            onCleanup(() => (ul = undefined));
          }}
          id={listId}
          class="k-pop k-pop-list aia-combo-list"
          data-popup=""
          role="listbox"
          aria-label="Models of the provider"
        >
          <For each={match().shown}>
            {(m, i) => (
              <li
                id={optId(i())}
                class="k-opt aia-combo-opt"
                classList={{ "k-opt-hi aia-combo-hi": hi() === i() }}
                role="option"
                aria-selected={hi() === i()}
                data-model={m.id}
                // The mouse must not move the focus off the input before the pick.
                onMouseDown={(e) => {
                  e.preventDefault();
                  pick(m);
                }}
                onMouseMove={() => setHi(i())}
              >
                <span class="aia-combo-id">{m.id}</span>
                <Show when={m.label}>
                  <span class="k-opt-note aia-combo-label">{m.label}</span>
                </Show>
              </li>
            )}
          </For>
          <Show when={match().more > 0}>
            <li class="k-opt-none aia-combo-more" role="presentation">
              {match().more} more: keep typing to narrow the list
            </li>
          </Show>
        </ul>
      </Show>
    </div>
  );
}
