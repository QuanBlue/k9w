// Shared inline info icon (ⓘ) + floating tooltip for form/setting options.
// - Hover or keyboard focus shows the note; Esc hides it without closing any parent dialog.
// - Touch tap toggles the tooltip; tapping outside closes it.
// - Linked to its control via `id` + `aria-describedby`; when `for` is provided, the ⓘ button
//   stays out of Tab order (`tabindex="-1"`) and keyboard focus on the control opens the tooltip.
// - Positioned fixed via viewport geometry (measuring origin at 0,0 so backdrop-filter dialogs
//   and overflow-auto scroll containers never clip or misplace it).

import { createEffect, createSignal, createUniqueId, onCleanup, onMount, type JSX } from "solid-js";
import "./infotip.css";

export interface TipRect {
  left: number;
  top: number;
  bottom: number;
}

/** Places a tooltip below `anchor` when it fits (or below >= above), otherwise flips above; clamped inside `view`. */
export function placeTip(
  anchor: TipRect,
  pop: { w: number; h: number },
  view: { w: number; h: number },
  gap = 6,
  room = 8,
): { left: number; top: number; side: "below" | "above" } {
  const below = view.h - anchor.bottom - gap - room;
  const above = anchor.top - gap - room;
  const maxLeft = Math.max(room, view.w - room - pop.w);
  const left = Math.round(Math.max(room, Math.min(anchor.left, maxLeft)));
  if (pop.h <= below || below >= above) {
    const maxTop = Math.max(room, view.h - room - pop.h);
    return { left, top: Math.round(Math.min(anchor.bottom + gap, maxTop)), side: "below" };
  }
  return { left, top: Math.round(Math.max(room, anchor.top - gap - pop.h)), side: "above" };
}

interface TipEntry {
  tipId: () => string;
  forId: () => string | undefined;
  onFocusIn: () => void;
  onFocusOut: () => void;
  onDismiss: () => void;
}

let focusSuppressed = false;

/** Runs `fn` (such as initial dialog focus on mount) without opening the control's InfoTip. */
export function suppressFocusTip(fn: () => void): void {
  focusSuppressed = true;
  try {
    fn();
  } finally {
    focusSuppressed = false;
  }
}

const docEntries = new WeakMap<object, Set<TipEntry>>();
const docStates = new WeakMap<object, { recentPointer: boolean; timer: ReturnType<typeof setTimeout> | undefined }>();

function matchesControl(el: unknown, entry: TipEntry): boolean {
  const node = el as { id?: string; getAttribute?: (k: string) => string | null } | null;
  if (!node) return false;
  const f = entry.forId();
  if (f && node.id === f) return true;
  const desc = node.getAttribute?.("aria-describedby");
  if (!desc) return false;
  return desc.split(/\s+/).includes(entry.tipId());
}

function ensureDocListeners(doc: Document): Set<TipEntry> {
  let set = docEntries.get(doc);
  if (set) return set;
  set = new Set<TipEntry>();
  docEntries.set(doc, set);
  const st = { recentPointer: false, timer: undefined as ReturnType<typeof setTimeout> | undefined };
  docStates.set(doc, st);

  if (typeof doc.addEventListener !== "function") return set;

  const markPointer = () => {
    st.recentPointer = true;
    clearTimeout(st.timer);
    st.timer = setTimeout(() => {
      st.recentPointer = false;
    }, 60);
  };

  doc.addEventListener("pointerdown", markPointer, true);
  doc.addEventListener("mousedown", markPointer, true);

  // The control that had the focus when the browser window lost it (another window was used, a file
  // is dragged in). The browser gives it back on return, which is not the user going to the field.
  let left: EventTarget | null = null;

  doc.addEventListener(
    "focusin",
    (e: FocusEvent) => {
      const restored = left !== null && left === e.target;
      left = null;
      if (restored || focusSuppressed || st.recentPointer) return;
      const t = e.target as { getAttribute?: (k: string) => string | null } | null;
      if (!t || t.getAttribute?.("aria-expanded") === "true") return;
      for (const entry of set!) {
        if (matchesControl(t, entry)) entry.onFocusIn();
      }
    },
    true,
  );

  doc.addEventListener(
    "focusout",
    (e: FocusEvent) => {
      const t = e.target;
      const next = e.relatedTarget;
      left = doc.hasFocus?.() === false ? t : null;
      for (const entry of set!) {
        if (matchesControl(t, entry) && !matchesControl(next, entry)) {
          entry.onFocusOut();
        }
      }
    },
    true,
  );

  const checkExpanded = (e: Event) => {
    const t = e.target as { getAttribute?: (k: string) => string | null } | null;
    if (!t) return;
    queueMicrotask(() => {
      if (t.getAttribute?.("aria-expanded") !== "true") return;
      for (const entry of set!) {
        if (matchesControl(t, entry)) entry.onDismiss();
      }
    });
  };
  doc.addEventListener("click", checkExpanded, true);
  doc.addEventListener("keydown", checkExpanded, true);

  return set;
}

export interface InfoTipProps {
  /** Explanation text or JSX shown in the tooltip. */
  text: JSX.Element | string;
  /** Optional DOM id on the tooltip element (referenced by `aria-describedby`). */
  id?: string;
  /** Optional DOM id of the associated control; focuses on that control show the tooltip without an extra Tab stop. */
  for?: string;
  /** Accessible label for the ⓘ trigger button. */
  label?: string;
  /** Extra class on the `.info-tip` wrapper. */
  class?: string;
  /** Extra attributes (e.g. `data-dbg-help`, `data-ai-summary`) spread onto the tooltip element. */
  data?: Readonly<Record<string, string | undefined>>;
  /** Explicit tabIndex override on the ⓘ trigger button (defaults to -1 when `for` is set, 0 otherwise). */
  tabIndex?: number;
}

export function InfoTip(props: InfoTipProps): JSX.Element {
  const uid = `infotip-${createUniqueId()}`;
  const tipId = () => props.id ?? uid;

  const [hovered, setHovered] = createSignal(false);
  const [focused, setFocused] = createSignal(false);
  const [toggled, setToggled] = createSignal(false);
  const [dismissed, setDismissed] = createSignal(false);
  const [side, setSide] = createSignal<"below" | "above">("below");

  let btn: HTMLButtonElement | undefined;
  let tip: HTMLDivElement | undefined;
  let lastPointer = "";

  const open = () => !dismissed() && (hovered() || focused() || toggled());

  const place = () => {
    if (!btn || !tip || typeof window === "undefined") return;
    if (typeof btn.getBoundingClientRect !== "function" || typeof tip.getBoundingClientRect !== "function") return;
    const a = btn.getBoundingClientRect();
    // Measure origin at (0, 0) so dialogs using backdrop-filter (fixed containing block) align accurately.
    Object.assign(tip.style, { left: "0px", top: "0px" });
    const o = tip.getBoundingClientRect();
    const at = placeTip(a, { w: o.width, h: o.height }, { w: window.innerWidth, h: window.innerHeight });
    setSide(at.side);
    Object.assign(tip.style, { left: `${at.left - o.left}px`, top: `${at.top - o.top}px` });
  };

  const dismiss = () => {
    setDismissed(true);
    setToggled(false);
  };

  onMount(() => {
    if (typeof document === "undefined") return;
    const doc = document;
    const set = ensureDocListeners(doc);
    const entry: TipEntry = {
      tipId,
      forId: () => props.for,
      onFocusIn: () => {
        setDismissed(false);
        setFocused(true);
      },
      onFocusOut: () => {
        setFocused(false);
        setDismissed(false);
      },
      onDismiss: () => {
        setFocused(false);
        setToggled(false);
      },
    };
    set.add(entry);
    onCleanup(() => set.delete(entry));
  });

  createEffect(() => {
    if (!open()) return;
    props.text;
    queueMicrotask(place);
    if (typeof document === "undefined") return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      // A tip opened only by focusing its field must not cost an extra Esc: it closes and the key
      // still reaches the view (leave a Select, close a dialog, go back). A tip the user opened
      // (hover or tap) takes the Esc for itself.
      const explicit = hovered() || toggled();
      dismiss();
      if (!explicit) return;
      e.preventDefault();
      e.stopPropagation();
    };
    const onOutside = (e: Event) => {
      if (!toggled()) return;
      const t = e.target as Node | null;
      if (t && (btn?.contains?.(t) || tip?.contains?.(t))) return;
      setToggled(false);
    };
    document.addEventListener?.("keydown", onKey, true);
    document.addEventListener?.("pointerdown", onOutside, true);
    document.addEventListener?.("mousedown", onOutside, true);
    if (typeof window !== "undefined") {
      window.addEventListener?.("resize", place);
      window.addEventListener?.("scroll", place, true);
    }
    onCleanup(() => {
      document.removeEventListener?.("keydown", onKey, true);
      document.removeEventListener?.("pointerdown", onOutside, true);
      document.removeEventListener?.("mousedown", onOutside, true);
      if (typeof window !== "undefined") {
        window.removeEventListener?.("resize", place);
        window.removeEventListener?.("scroll", place, true);
      }
    });
  });

  return (
    <span class={props.class ? `info-tip ${props.class}` : "info-tip"}>
      <button
        ref={btn}
        type="button"
        class="info-tip-btn"
        tabindex={props.tabIndex ?? (props.for ? -1 : 0)}
        aria-label={props.label ?? "More info"}
        aria-expanded={open()}
        onMouseDown={(e) => e.preventDefault()}
        onPointerDown={(e) => {
          lastPointer = e.pointerType ?? "";
          if (lastPointer === "touch") setHovered(false);
        }}
        onPointerEnter={(e) => {
          if (e.pointerType) lastPointer = e.pointerType;
        }}
        onMouseEnter={() => {
          if (lastPointer === "touch") return;
          setDismissed(false);
          setHovered(true);
        }}
        onMouseLeave={() => {
          setHovered(false);
          setDismissed(false);
          if (lastPointer === "touch") lastPointer = "";
        }}
        onFocus={() => {
          const st = typeof document !== "undefined" ? docStates.get(document) : undefined;
          if (st?.recentPointer) return;
          setDismissed(false);
          setFocused(true);
        }}
        onBlur={() => {
          setFocused(false);
          setDismissed(false);
        }}
        onClick={(e) => {
          e.preventDefault();
          e.stopPropagation();
          if (lastPointer === "touch" || !hovered()) {
            setDismissed(false);
            setToggled((v) => !v);
            return;
          }
          // Desktop mouse click while hovered: toggle pinned state (or dismiss if already open via toggle).
          if (toggled()) {
            setToggled(false);
            setDismissed(true);
          } else {
            setDismissed(false);
            setToggled(true);
          }
        }}
      >
        <span aria-hidden="true">ⓘ</span>
      </button>
      <div
        ref={tip}
        id={tipId()}
        role="tooltip"
        class={open() ? "info-tip-pop info-tip-open" : "info-tip-pop"}
        data-side={open() ? side() : undefined}
        {...props.data}
      >
        {props.text}
      </div>
    </span>
  );
}
