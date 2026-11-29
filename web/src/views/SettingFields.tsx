// The inputs of the Security and Server rows that are not plain text: a duration as days,
// hours, minutes and seconds, and a pick of several values from a known set (a dropdown with
// checkboxes, in the terminal style: j/k move, Space toggles, Enter or Esc closes).

import { createEffect, createSignal, For, on, Show, type JSX } from "solid-js";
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
  describedBy: string;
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
  describedBy: string;
  onToggle(option: string): void;
  onOpen(): void;
  /** Closed with the keyboard or by leaving it. */
  onClose(): void;
  onFocus(): void;
}): JSX.Element {
  let wrap!: HTMLDivElement;
  let pop: HTMLUListElement | undefined;
  const [active, setActive] = createSignal(0);
  const optId = (i: number) => `${props.id}-opt-${i}`;
  const isOn = (o: string) => props.selected.includes(o);
  const move = (to: number) => {
    const i = Math.min(Math.max(to, 0), props.options.length - 1);
    setActive(i);
    document.getElementById(optId(i))?.scrollIntoView({ block: "nearest" });
  };

  createEffect(() => {
    if (props.open) {
      setActive(0);
      queueMicrotask(() => pop?.focus({ preventScroll: true }));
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
        if (props.open && !(to && wrap.contains(to))) props.onClose();
      }}
    >
      <button
        id={props.id}
        type="button"
        class="set-multi-btn"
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
        <span class="set-multi-caret" aria-hidden="true">
          {props.open ? "▴" : "▾"}
        </span>
      </button>
      <Show when={props.open}>
        <div class="set-pop">
        <ul
          ref={pop}
          class="set-pick"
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
                  class="set-opt"
                  classList={{ "set-opt-active": i() === active(), "set-opt-req": req() }}
                  aria-selected={isOn(o)}
                  aria-disabled={req()}
                  onMouseDown={(e) => e.preventDefault()}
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
                    <span class="set-opt-note"> required</span>
                  </Show>
                </li>
              );
            }}
          </For>
        </ul>
        <p class="set-pick-foot" aria-hidden="true">
          j/k move · Space toggles · Enter/Esc closes · new groups: Admin › Users, n
        </p>
        </div>
      </Show>
    </div>
  );
}
