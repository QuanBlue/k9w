// The inputs of the Security and Server rows that are not plain text: a duration as days,
// hours, minutes and seconds, and a pick of several values from a known set (MultiSelect:
// anchored .k-select dropdown with checkboxes), and the pick of one value from a fixed set
// (ChoiceField: anchored .k-select dropdown matching Select.tsx). Both lists use the shared
// anchored pop-up (.k-pop) so every dropdown in the app shares one look and key model.

import { createEffect, createSignal, For, on, Show, type JSX } from "solid-js";
import { usePopup } from "../components/Select";
import { DURATION_UNITS, durationParts, formatDuration, humanDuration, parseDuration, parseParts, partsSeconds, sameValue, type DurationUnit } from "../adminSettings";

const UNIT_NAMES: Record<DurationUnit, string> = { d: "days", h: "hours", m: "minutes", s: "seconds" };

type Texts = Record<DurationUnit, string>;

function textsOf(v: string): Texts | null {
  const secs = parseDuration(v);
  const p = secs === null ? null : durationParts(secs);
  return p ? { d: String(p.d), h: String(p.h), m: String(p.m), s: String(p.s) } : null;
}

/** Whether a Go duration can be shown as whole days, hours, minutes and seconds. */
export const fitsFields = (v: string): boolean => textsOf(v) !== null;

export function DurationField(props: {
  /** The id of the first field; the others add -h, -m and -s. */
  id: string;
  /** The Go duration the row shows (its edit, or the current value). */
  value: string;
  disabled: boolean;
  describedBy?: string;
  invalid: boolean;
  onChange(goDuration: string): void;
  onFocus(): void;
  /** Enter, Esc, or Tab out of the last (Shift-Tab out of the first) field. */
  onDone(): void;
}): JSX.Element {
  const [texts, setTexts] = createSignal<Texts>(textsOf(props.value) ?? { d: "0", h: "0", m: "0", s: "0" });
  const parsed = () => parseParts(texts());
  const bad = () => parsed() === null;
  // A value that arrives from outside (undo, default, discard, a reload) replaces what the fields show;
  // what the fields themselves produced does not.
  createEffect(
    on(
      () => props.value,
      (v) => {
        const p = parsed();
        if (p && sameValue("duration", v, formatDuration(partsSeconds(p)))) return;
        const t = textsOf(v);
        if (t) setTexts(t);
      },
      { defer: true },
    ),
  );

  function set(u: DurationUnit, text: string) {
    const next = { ...texts(), [u]: text };
    setTexts(next);
    const p = parseParts(next);
    props.onChange(p ? formatDuration(partsSeconds(p)) : "invalid duration");
  }

  return (
    <span class="set-dur" role="group" aria-label="Duration">
      <For each={DURATION_UNITS}>
        {(u, i) => (
          <span class="set-dur-cell">
            <input
              id={i() === 0 ? props.id : `${props.id}-${u}`}
              class="set-input set-num"
              inputmode="numeric"
              pattern="[0-9]*"
              size={3}
              value={texts()[u]}
              disabled={props.disabled}
              autocomplete="off"
              spellcheck={false}
              aria-label={UNIT_NAMES[u]}
              aria-describedby={props.describedBy}
              aria-invalid={props.invalid || bad()}
              onFocus={(e) => {
                props.onFocus();
                e.currentTarget.select();
              }}
              onInput={(e) => set(u, e.currentTarget.value)}
              onKeyDown={(e) => {
                const last = i() === DURATION_UNITS.length - 1;
                if (e.key === "Enter" || e.key === "Escape" || (e.key === "Tab" && (e.shiftKey ? i() === 0 : last))) {
                  e.preventDefault();
                  props.onDone();
                }
              }}
            />
            <span class="set-dur-unit" aria-hidden="true">
              {u}
            </span>
          </span>
        )}
      </For>
      <span class="set-dur-human" classList={{ "sr-only": !bad() }} aria-live="polite">
        <Show when={!bad()} fallback={<span class="set-problem">whole numbers, 0 or more</span>}>
          {humanDuration(partsSeconds(parsed()!))}
        </Show>
      </span>
    </span>
  );
}

export function MultiSelect(props: {
  id: string;
  /** What the control is for (the setting's key). */
  label: string;
  options: readonly string[];
  selected: readonly string[];
  /** Always on, and cannot be turned off. */
  required: readonly string[];
  disabled: boolean;
  open: boolean;
  describedBy?: string;
  onToggle(option: string): void;
  onOpen(): void;
  /** Closed with the keyboard or by leaving it. */
  onClose(): void;
  onFocus(): void;
}): JSX.Element {
  let wrap!: HTMLDivElement;
  let btn: HTMLButtonElement | undefined;
  let pop: HTMLDivElement | undefined;
  let listEl: HTMLUListElement | undefined;
  const [active, setActive] = createSignal(0);
  const optId = (i: number) => `${props.id}-opt-${i}`;
  const isOn = (o: string) => props.selected.includes(o);
  const move = (to: number) => {
    const i = Math.min(Math.max(to, 0), props.options.length - 1);
    setActive(i);
    document.getElementById(optId(i))?.scrollIntoView({ block: "nearest" });
  };

  usePopup(() => btn, () => pop, () => props.open, () => props.options, props.onClose);

  createEffect(() => {
    if (props.open) {
      setActive(0);
      queueMicrotask(() => listEl?.focus({ preventScroll: true }));
    }
  });

  function onKey(e: KeyboardEvent) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    // Everything typed here belongs to the list: the app's own keys stay out.
    e.preventDefault();
    e.stopPropagation();
    switch (e.key) {
      case "j":
      case "ArrowDown":
        return move(active() + 1);
      case "k":
      case "ArrowUp":
        return move(active() - 1);
      case "g":
      case "Home":
        return move(0);
      case "G":
      case "End":
        return move(props.options.length - 1);
      case " ": {
        const o = props.options[active()];
        if (o !== undefined) props.onToggle(o);
        return;
      }
      case "Enter":
      case "Escape":
      case "Tab":
        return props.onClose();
    }
  }

  return (
    <div
      ref={wrap}
      class="set-multi"
      onFocusOut={(e) => {
        const to = e.relatedTarget as Node | null;
        if (props.open && !(to && (wrap?.contains?.(to) || pop?.contains?.(to)))) props.onClose();
      }}
    >
      <button
        ref={btn}
        id={props.id}
        type="button"
        class="k-select set-multi-btn"
        disabled={props.disabled}
        aria-haspopup="listbox"
        aria-expanded={props.open}
        aria-label={`${props.label}: ${props.selected.join(", ") || "none"}. Enter chooses the values`}
        aria-describedby={props.describedBy}
        tabindex="-1"
        onMouseDown={(e) => {
          // Keep the list's focus; the click decides.
          e.preventDefault();
        }}
        onClick={() => (props.open ? props.onClose() : props.onOpen())}
        onFocus={() => props.onFocus()}
      >
        <For each={props.selected} fallback={<span class="set-chip set-chip-none">none</span>}>
          {(o) => (
            <span class="set-chip" classList={{ "set-chip-req": props.required.includes(o) }} title={props.required.includes(o) ? "required" : undefined}>
              {o}
              <Show when={!props.required.includes(o)}>
                {" "}
                <span
                  class="set-chip-x"
                  role="button"
                  aria-label={`Remove ${o}`}
                  onClick={(e) => {
                    e.stopPropagation();
                    props.onToggle(o);
                  }}
                >
                  ×
                </span>
              </Show>
            </span>
          )}
        </For>
        <span class="k-sel-caret set-multi-caret" aria-hidden="true">
          {props.open ? "▴" : "▾"}
        </span>
      </button>
      <Show when={props.open}>
        <div ref={pop} class="k-pop" data-popup="">
          <ul
            ref={listEl}
            class="k-pop-list"
            role="listbox"
            tabindex="0"
            aria-label={`${props.label}: choose values`}
            aria-multiselectable="true"
            aria-activedescendant={optId(active())}
            onKeyDown={onKey}
          >
            <For each={props.options}>
              {(o, i) => {
                const req = () => props.required.includes(o);
                return (
                  <li
                    id={optId(i())}
                    role="option"
                    class="k-opt set-opt"
                    classList={{ "k-opt-hi": i() === active(), "k-opt-off": req(), "set-opt-req": req() }}
                    aria-selected={isOn(o)}
                    aria-disabled={req()}
                    onMouseDown={(e) => e.preventDefault()}
                    onMouseMove={() => setActive(i())}
                    onClick={() => {
                      setActive(i());
                      props.onToggle(o);
                    }}
                  >
                    <span class="set-opt-box" aria-hidden="true">
                      {isOn(o) ? "[x]" : "[ ]"}
                    </span>{" "}
                    <span class="set-opt-name">{o}</span>
                    <Show when={req()}>
                      <span class="k-opt-note">required</span>
                    </Show>
                  </li>
                );
              }}
            </For>
          </ul>
          <p class="k-pop-foot">New groups: Admin › Users, n</p>
        </div>
      </Show>
    </div>
  );
}

/**
 * One value out of a fixed set (a log level): an anchored .k-select button and .k-pop listbox
 * matching Select.tsx. Enter or Space on the row opens it; j/k or the arrows move, Enter or Space
 * picks, Esc closes.
 */
export function ChoiceField(props: {
  id: string;
  /** What the control is for (the setting's key). */
  label: string;
  options: readonly string[];
  value: string;
  disabled: boolean;
  open: boolean;
  describedBy?: string;
  invalid: boolean;
  onPick(option: string): void;
  onOpen(): void;
  /** Closed with the keyboard, by a click outside, or by leaving it. */
  onClose(): void;
  onFocus(): void;
}): JSX.Element {
  let wrap!: HTMLDivElement;
  let btn: HTMLButtonElement | undefined;
  let pop: HTMLDivElement | undefined;
  let listEl: HTMLUListElement | undefined;
  const [active, setActive] = createSignal(0);
  const optId = (i: number) => `${props.id}-opt-${i}`;
  const move = (to: number) => {
    const i = Math.min(Math.max(to, 0), props.options.length - 1);
    setActive(i);
    document.getElementById(optId(i))?.scrollIntoView({ block: "nearest" });
  };
  const pick = (i: number) => {
    const o = props.options[i];
    if (o !== undefined) props.onPick(o);
    props.onClose();
  };

  usePopup(() => btn, () => pop, () => props.open, () => props.options, props.onClose);

  createEffect(() => {
    if (props.open) {
      setActive(Math.max(0, props.options.indexOf(props.value)));
      queueMicrotask(() => listEl?.focus({ preventScroll: true }));
    }
  });

  function onKey(e: KeyboardEvent) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    // Everything typed here belongs to the list: the app's own keys stay out.
    e.preventDefault();
    e.stopPropagation();
    switch (e.key) {
      case "j":
      case "ArrowDown":
        return move(active() + 1);
      case "k":
      case "ArrowUp":
        return move(active() - 1);
      case "g":
      case "Home":
        return move(0);
      case "G":
      case "End":
        return move(props.options.length - 1);
      case "Enter":
      case " ":
        return pick(active());
      case "Escape":
      case "Tab":
        return props.onClose();
    }
  }

  return (
    <div
      ref={wrap}
      class="set-multi set-choice"
      onFocusOut={(e) => {
        const to = e.relatedTarget as Node | null;
        if (props.open && !(to && (wrap?.contains?.(to) || pop?.contains?.(to)))) props.onClose();
      }}
    >
      <button
        ref={btn}
        id={props.id}
        type="button"
        class="k-select set-input set-choice-btn"
        disabled={props.disabled}
        aria-haspopup="listbox"
        aria-expanded={props.open}
        aria-invalid={props.invalid}
        aria-label={`${props.label}: ${props.value || "none"}. Enter chooses the value`}
        aria-describedby={props.describedBy}
        tabindex="-1"
        onMouseDown={(e) => e.preventDefault()}
        onClick={() => (props.open ? props.onClose() : props.onOpen())}
        onFocus={() => props.onFocus()}
      >
        <span class="k-sel-text">{props.value || "none"}</span>
        <span class="k-sel-caret" aria-hidden="true">
          {props.open ? "▴" : "▾"}
        </span>
      </button>
      <Show when={props.open}>
        <div ref={pop} class="k-pop" data-popup="">
          <ul
            ref={listEl}
            class="k-pop-list"
            role="listbox"
            tabindex="0"
            aria-label={`${props.label}: choose a value`}
            aria-activedescendant={optId(active())}
            onKeyDown={onKey}
          >
            <For each={props.options}>
              {(o, i) => (
                <li
                  id={optId(i())}
                  role="option"
                  class="k-opt"
                  classList={{ "k-opt-hi": i() === active() }}
                  aria-selected={o === props.value}
                  onMouseDown={(e) => e.preventDefault()}
                  onMouseMove={() => setActive(i())}
                  onClick={() => pick(i())}
                >
                  <span class="k-opt-mark" aria-hidden="true">
                    {o === props.value ? "*" : " "}
                  </span>
                  {o}
                </li>
              )}
            </For>
          </ul>
        </div>
      </Show>
    </div>
  );
}
