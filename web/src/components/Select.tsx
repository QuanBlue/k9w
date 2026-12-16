// The app's dropdowns, drawn in its own look instead of the browser's (a native <select> or
// <datalist> pops up a white, rounded, system-font list). Two controls share one pop-up:
//
// - Select: one value out of a fixed list (a button with role=combobox, like a <select>).
// - Combobox: a text field with suggestions under it (free text stays allowed), like <datalist>.
//
// The pop-up is a fixed-position list right after the control: above the dialog it is in, out of
// its scrolling boxes, kept inside the window, scrolling when long. It closes on Esc, on a click
// outside or when the focus leaves; while it is open its keys go no further (the dialog's Esc and
// the app's keys stay out: the listeners are native ones on the control, so they run before the
// app's and the dialog's). Keys: listbox.ts.

import { createEffect, createMemo, createSignal, createUniqueId, For, onCleanup, Show, splitProps, type JSX } from "solid-js";
import { comboKey, filterOpts, moveTo, placePopup, selectKey, toOpts, typeAhead, type KeyResult, type Opt, type OptIn } from "../listbox";
import "./select.css";

/** Suggestions shown at once in a Combobox; more are reached by typing. */
const MAX_SHOWN = 200;
/** A Select list this long shows its filter row from the start (/ or a click goes into it). */
const LONG = 12;

/** The shared pop-up behaviour: placement while open, and closing on a press outside. */
export function usePopup(anchor: () => HTMLElement | undefined, pop: () => HTMLElement | undefined, open: () => boolean, track: () => unknown, close: () => void): () => void {
  const place = () => {
    const a = anchor();
    const p = pop();
    if (!a || !p?.isConnected || typeof window === "undefined") return;
    const r = a.getBoundingClientRect();
    // The containing block of a fixed box can be a dialog's dimmed backdrop rather than the
    // window: measure its origin with the box at 0,0.
    Object.assign(p.style, { left: "0px", top: "0px", maxHeight: "", minWidth: `${r.width}px` });
    const o = p.getBoundingClientRect();
    const at = placePopup(r, { w: o.width, h: o.height }, { w: window.innerWidth, h: window.innerHeight });
    Object.assign(p.style, { left: `${at.left - o.left}px`, top: `${at.top - o.top}px`, maxHeight: `${at.maxH}px`, maxWidth: `${window.innerWidth - 8}px` });
  };
  createEffect(() => {
    if (!open() || typeof window === "undefined") return;
    track();
    queueMicrotask(place);
    const onScroll = (e: Event) => !pop()?.contains(e.target as Node) && place();
    // Capture, so that a press on a dialog's backdrop only closes the list, not the dialog too.
    const onDown = (e: MouseEvent) => {
      const t = e.target as Node | null;
      if (!t || anchor()?.contains(t) || pop()?.contains(t)) return;
      close();
      if ((t as Element).classList?.contains("menu-backdrop")) {
        e.stopPropagation();
        e.preventDefault();
      }
    };
    window.addEventListener?.("resize", place);
    window.addEventListener?.("scroll", onScroll, true);
    window.addEventListener?.("mousedown", onDown, true);
    onCleanup(() => {
      window.removeEventListener?.("resize", place);
      window.removeEventListener?.("scroll", onScroll, true);
      window.removeEventListener?.("mousedown", onDown, true);
    });
  });
  return place;
}

/** Stops a key the list keeps. */
function hold(e: KeyboardEvent, r: KeyResult): void {
  if (!r.held) return;
  e.preventDefault();
  e.stopPropagation();
}

function OptRow(p: { o: Opt; id: string; hi: boolean; current?: boolean; onHover: () => void; onPick: () => void }): JSX.Element {
  return (
    <li
      id={p.id}
      role="option"
      class="k-opt"
      classList={{ "k-opt-hi": p.hi, "k-opt-has-desc": !!p.o.desc, "k-opt-off": !!p.o.disabled }}
      aria-selected={p.hi}
      aria-disabled={p.o.disabled ? "true" : undefined}
      data-value={p.o.value}
      title={p.o.note}
      // The control keeps the focus; the click decides.
      onMouseDown={(e) => e.preventDefault()}
      onMouseMove={() => !p.hi && p.onHover()}
      onClick={(e) => {
        e.preventDefault(); // not the activation of a <label> around the control
        if (!p.o.disabled) p.onPick();
      }}
    >
      <Show when={p.current !== undefined}>
        <span class="k-opt-mark" aria-hidden="true">
          {p.current ? "*" : " "}
        </span>
      </Show>
      {p.o.label}
      <Show when={p.o.note}>
        <span class="k-opt-note">{p.o.note}</span>
      </Show>
      <Show when={p.o.desc}>
        <span class="k-opt-desc">{p.o.desc}</span>
      </Show>
    </li>
  );
}

export type SelectProps = Omit<JSX.ButtonHTMLAttributes<HTMLButtonElement>, "value" | "onChange" | "children" | "type" | "role"> & {
  value: string;
  options: readonly OptIn[];
  onChange: (value: string) => void;
  buttonRef?: (el: HTMLButtonElement) => void;
};

/**
 * One value out of a fixed list, in place of a <select>. Give it an `id` (for a <label for>) or an
 * `aria-label`; other button attributes (title, aria-invalid, class, disabled) pass through. Its
 * value is on `data-value` (tests read it there). A value not in the list is shown as it is.
 */
export function Select(props: SelectProps): JSX.Element {
  const [own, rest] = splitProps(props, ["value", "options", "onChange", "class", "disabled", "onKeyDown", "buttonRef"]);
  const listId = `ksel-${createUniqueId()}`;
  const optId = (i: number) => `${listId}-${i}`;
  const all = createMemo(() => toOpts(own.options));
  const [open, setOpen] = createSignal(false);
  /** The filter text; null while the filter row is not shown. */
  const [q, setQ] = createSignal<string | null>(null);
  const shown = createMemo(() => (q() ? filterOpts(all(), q()!) : all()));
  const [active, setActive] = createSignal(-1);
  const current = () => all().find((o) => o.value === own.value);
  let btn: HTMLButtonElement | undefined;
  let pop: HTMLDivElement | undefined;
  let filterEl: HTMLInputElement | undefined;
  let buf = "";
  let bufTimer: ReturnType<typeof setTimeout> | undefined;

  const show = () => {
    if (own.disabled) return;
    setQ(null);
    const i = all().findIndex((o) => o.value === own.value && !o.disabled);
    setActive(i >= 0 ? i : moveTo(all(), -1, "first"));
    setOpen(true);
    // The list closes when the focus leaves the control, so the control must have it.
    if (document.activeElement !== btn) btn?.focus({ preventScroll: true });
    if (all().length > LONG) queueMicrotask(() => filterEl?.focus?.({ preventScroll: true }));
  };
  const close = (refocus: boolean) => {
    setOpen(false);
    setQ(null);
    if (refocus) btn?.focus({ preventScroll: true });
  };
  const choose = (i: number) => {
    const o = shown()[i];
    if (!o || o.disabled) return;
    // Closed first: the caller may move the focus on.
    close(true);
    if (o.value !== own.value) own.onChange(o.value);
  };
  const moveHi = (i: number) => {
    if (i < 0) return;
    setActive(i);
    document.getElementById(optId(i))?.scrollIntoView({ block: "nearest" });
  };
  usePopup(() => btn, () => pop, open, () => shown(), () => close(false));
  createEffect(() => own.disabled && open() && close(false));
  onCleanup(() => clearTimeout(bufTimer));
  createEffect(() => open() && active() >= 0 && queueMicrotask(() => document.getElementById(optId(active()))?.scrollIntoView({ block: "nearest" })));

  function onKey(e: KeyboardEvent, inFilter: boolean) {
    const r = selectKey(open(), inFilter, shown(), active(), e);
    hold(e, r);
    const a = r.act;
    switch (a.kind) {
      case "open":
        return show();
      case "close":
        return close(inFilter && e.key !== "Tab");
      case "move":
        return moveHi(a.to);
      case "choose":
        return choose(a.at);
      case "filter":
        setQ("");
        return queueMicrotask(() => filterEl?.focus());
      case "type": {
        clearTimeout(bufTimer);
        buf += a.ch;
        bufTimer = setTimeout(() => (buf = ""), 700);
        return moveHi(typeAhead(shown(), buf, active()));
      }
    }
  }
  const leaves = (e: FocusEvent) => {
    const to = e.relatedTarget as Node | null;
    if (open() && !(to && (btn?.contains(to) || pop?.contains(to)))) close(false);
  };

  return (
    <>
      <button
        {...rest}
        ref={(el) => {
          btn = el;
          own.buttonRef?.(el);
        }}
        type="button"
        class={`k-select ${own.class ?? ""}`}
        role="combobox"
        aria-haspopup="listbox"
        aria-expanded={open()}
        aria-controls={open() ? listId : undefined}
        aria-activedescendant={open() && active() >= 0 ? optId(active()) : undefined}
        data-value={own.value}
        disabled={own.disabled}
        on:keydown={(e) => {
          onKey(e, false);
          if (!e.defaultPrevented && typeof own.onKeyDown === "function") (own.onKeyDown as (e: KeyboardEvent) => void)(e);
        }}
        onClick={(e) => {
          // A click on a <label> of the control (detail 0) focuses it, as with a <select>; it does not open it.
          if (e.detail === 0) return btn?.focus({ preventScroll: true });
          if (open()) close(false);
          else show();
        }}
        onFocusOut={leaves}
      >
        <span class="k-sel-text">{current()?.label ?? own.value}</span>
        <span class="k-sel-caret" aria-hidden="true">
          {open() ? "▴" : "▾"}
        </span>
      </button>
      <Show when={open()}>
        <div ref={pop} class="k-pop" data-popup="">
          <Show when={q() !== null || all().length > LONG}>
            <div class="k-pop-filter">
              <span aria-hidden="true">/</span>
              <input
                ref={filterEl}
                aria-label="Filter the choices"
                placeholder="type to filter"
                aria-controls={listId}
                aria-activedescendant={active() >= 0 ? optId(active()) : undefined}
                autocomplete="off"
                autocapitalize="off"
                spellcheck={false}
                value={q() ?? ""}
                on:keydown={(e) => onKey(e, true)}
                onInput={(e) => {
                  setQ(e.currentTarget.value);
                  setActive(moveTo(shown(), -1, "first"));
                }}
                onFocusOut={leaves}
              />
            </div>
          </Show>
          {/* Its own name, not the control's: the focus stays on the control, which is what is
              read out, and a test's getByLabel then finds the control alone. */}
          <ul id={listId} class="k-pop-list" role="listbox" aria-label="Choices">
            <For each={shown()} fallback={<li class="k-opt-none">no match</li>}>
              {(o, i) => <OptRow o={o} id={optId(i())} hi={active() === i()} current={o.value === own.value} onHover={() => setActive(i())} onPick={() => choose(i())} />}
            </For>
          </ul>
        </div>
      </Show>
    </>
  );
}

export type ComboboxProps = Omit<JSX.InputHTMLAttributes<HTMLInputElement>, "value" | "list" | "role" | "onInput"> & {
  value: string;
  /** The suggestions; the list shows those holding the typed text. */
  options: readonly OptIn[];
  onInput: (value: string) => void;
  /** An option was taken from the list (the field's value is not set by itself). */
  onPick: (value: string) => void;
  /** Draw a ▾ like a Select, for a field whose usual input is a pick from the list. */
  caret?: boolean;
};

/**
 * A text field with suggestions, in place of <input list> + <datalist>: what is typed filters the
 * list; a click or ↓ opens it with every option (the current value only marks one); Enter takes the
 * highlighted one; free text stays allowed. Other input
 * attributes pass through; the field's own keys (onKeyDown) get what the list does not keep.
 */
export function Combobox(props: ComboboxProps): JSX.Element {
  const [own, rest] = splitProps(props, ["value", "options", "onInput", "onPick", "disabled", "onBlur", "onKeyDown", "caret"]);
  const listId = `kcmb-${createUniqueId()}`;
  const optId = (i: number) => `${listId}-${i}`;
  const [open, setOpen] = createSignal(false);
  const [active, setActive] = createSignal(-1);
  // Typing filters; a list opened by a click or a key shows every option, as a dropdown does.
  const [typing, setTyping] = createSignal(false);
  const matches = createMemo(() => filterOpts(toOpts(own.options), typing() ? own.value : ""));
  const shown = createMemo(() => matches().slice(0, MAX_SHOWN));
  const visible = () => open() && !own.disabled && shown().length > 0;
  let input: HTMLInputElement | undefined;
  let pop: HTMLDivElement | undefined;

  const close = () => {
    setOpen(false);
    setActive(-1);
  };
  const pick = (i: number) => {
    const o = shown()[i];
    if (!o || o.disabled) return;
    close();
    own.onPick(o.value);
  };
  usePopup(() => input, () => pop, visible, () => shown(), close);

  function onKey(e: KeyboardEvent) {
    const r = comboKey(visible(), shown(), active(), e);
    hold(e, r);
    const a = r.act;
    if (a.kind === "open") {
      setTyping(false);
      setOpen(true);
      setActive(moveTo(shown(), -1, e.key === "ArrowUp" ? "last" : "first"));
    } else if (a.kind === "close") close();
    else if (a.kind === "choose") pick(a.at);
    else if (a.kind === "move" && a.to >= 0) {
      setActive(a.to);
      document.getElementById(optId(a.to))?.scrollIntoView({ block: "nearest" });
    }
  }

  const field = (
      <input
        autocomplete="off"
        autocapitalize="off"
        spellcheck={false}
        {...rest}
        ref={input}
        role="combobox"
        aria-autocomplete="list"
        aria-expanded={visible()}
        aria-controls={visible() ? listId : undefined}
        aria-activedescendant={visible() && active() >= 0 ? optId(active()) : undefined}
        disabled={own.disabled}
        value={own.value}
        on:keydown={(e) => {
          onKey(e);
          if (!e.defaultPrevented && typeof own.onKeyDown === "function") (own.onKeyDown as (e: KeyboardEvent) => void)(e);
        }}
        onInput={(e) => {
          // Emptied: no list over the form (↓ or a click shows them all).
          setOpen(e.currentTarget.value !== "");
          setTyping(true);
          setActive(-1);
          own.onInput(e.currentTarget.value);
        }}
        onClick={() => {
          if (visible()) return close();
          setTyping(false);
          setOpen(true);
        }}
        onBlur={(e) => {
          const to = e?.relatedTarget as Node | null;
          if (to && pop?.contains?.(to)) return;
          close();
          if (typeof own.onBlur === "function") (own.onBlur as (e: FocusEvent) => void)(e);
        }}
      />
  );
  return (
    <>
      <Show when={own.caret} fallback={field}>
        <span class="k-cmb">
          {field}
          <span class="k-sel-caret k-cmb-caret" aria-hidden="true" onMouseDown={(e) => {
            // The caret opens or closes the list like a Select, keeping the focus in the field.
            e.preventDefault();
            if (own.disabled) return;
            input?.focus();
            if (visible()) close();
            else {
              setTyping(false);
              setOpen(true);
            }
          }}>
            {visible() ? "▴" : "▾"}
          </span>
        </span>
      </Show>
      <Show when={visible()}>
        <div ref={pop} class="k-pop" data-popup="" tabindex="-1">
          <ul id={listId} class="k-pop-list" role="listbox" aria-label="Suggestions">
            <For each={shown()}>{(o, i) => <OptRow o={o} id={optId(i())} hi={active() === i()} current={o.value === own.value} onHover={() => setActive(i())} onPick={() => pick(i())} />}</For>
            <Show when={matches().length > shown().length}>
              <li class="k-opt-none">{matches().length - shown().length} more: keep typing</li>
            </Show>
          </ul>
        </div>
      </Show>
    </>
  );
}
