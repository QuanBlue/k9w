// The logic of the app's dropdowns (components/Select.tsx), without a DOM: which option a key
// moves to, what a key does with the list open or closed, the type-to-filter and type-ahead
// matches, and where the pop-up goes in the window.

/** One choice. `disabled` options are shown (dim, with their `note`) but cannot be chosen. */
export interface Opt {
  value: string;
  label: string;
  disabled?: boolean;
  /** A short reason or detail, shown dim after the label (and as its tooltip). */
  note?: string;
  /** A longer explanation shown under the label inside the open list (wraps). */
  desc?: string;
  /** Hidden extra search terms (e.g. legacy aliases or alternate offset labels). */
  keywords?: string;
}

/** An option as call sites give it: a bare string is its own label. */
export type OptIn = string | { value: string; label?: string; disabled?: boolean; note?: string; desc?: string; keywords?: string };

export const toOpts = (xs: readonly OptIn[]): Opt[] => xs.map((x) => (typeof x === "string" ? { value: x, label: x } : { ...x, label: x.label ?? x.value }));

/** The first enabled option from `start` going `dir` (±1), or -1. */
function scan(list: readonly Opt[], start: number, dir: 1 | -1): number {
  for (let i = start; i >= 0 && i < list.length; i += dir) if (!list[i]!.disabled) return i;
  return -1;
}

export type Move = "next" | "prev" | "first" | "last" | "pgdn" | "pgup";
const PAGE = 10;

/** The option a move lands on; disabled options are skipped and the ends do not wrap. */
export function moveTo(list: readonly Opt[], from: number, m: Move): number {
  switch (m) {
    case "first":
      return scan(list, 0, 1);
    case "last":
      return scan(list, list.length - 1, -1);
    case "next": {
      const i = scan(list, from + 1, 1);
      return i < 0 ? (from >= 0 ? from : -1) : i;
    }
    case "prev": {
      const i = scan(list, from < 0 ? list.length - 1 : from - 1, -1);
      return i < 0 ? from : i;
    }
    case "pgdn":
    case "pgup": {
      let at = from;
      for (let n = 0; n < PAGE; n++) at = moveTo(list, at, m === "pgdn" ? "next" : "prev");
      return at;
    }
  }
}

const norm = (s: string) => s.toLowerCase().replace(/_/g, " ");

function matchScore(o: Opt, s: string): number {
  const lbl = norm(o.label);
  const val = norm(o.value);
  if (lbl.startsWith(s) || val.startsWith(s)) return 0;
  for (const sep of ["/", " ", "-", "("]) {
    if (lbl.includes(sep + s) || val.includes(sep + s)) return 1;
  }
  if (lbl.includes(s) || val.includes(s)) return 2;
  if ((o.note && norm(o.note).includes(s)) || (o.keywords && norm(o.keywords).includes(s))) return 3;
  return -1;
}

/** The options whose label, value, note or keywords hold `q` (any case), ranked by prefix/word match. */
export function filterOpts(list: readonly Opt[], q: string): Opt[] {
  const s = norm(q.trim());
  if (s === "") return [...list];
  const out: { o: Opt; score: number }[] = [];
  for (const o of list) {
    const score = matchScore(o, s);
    if (score >= 0) out.push({ o, score });
  }
  out.sort((a, b) => a.score - b.score);
  return out.map((x) => x.o);
}

/** Type-ahead: the next enabled option whose label starts with `buf`. One letter steps on from
 * `from` (pressing "d" again goes to the next "d..."); more letters keep the current one when it
 * still matches. -1 when none does. */
export function typeAhead(list: readonly Opt[], buf: string, from: number): number {
  const s = buf.toLowerCase();
  const n = list.length;
  if (n === 0 || s === "") return -1;
  const start = s.length === 1 ? from + 1 : Math.max(from, 0);
  for (let k = 0; k < n; k++) {
    const i = (((start + k) % n) + n) % n;
    const o = list[i]!;
    if (!o.disabled && o.label.toLowerCase().startsWith(s)) return i;
  }
  return -1;
}

export interface KeyLike {
  key: string;
  ctrlKey?: boolean;
  metaKey?: boolean;
  altKey?: boolean;
}

export type Act =
  | { kind: "none" }
  | { kind: "open" }
  | { kind: "close" }
  | { kind: "move"; to: number }
  | { kind: "choose"; at: number }
  | { kind: "filter" }
  | { kind: "type"; ch: string };

/** What a key does. `held`: the key belongs to the list, so it must go no further (not to the
 * dialog, whose Esc would close it, nor to the app's keys). */
export interface KeyResult {
  act: Act;
  held: boolean;
}

const NONE: KeyResult = { act: { kind: "none" }, held: false };
const held = (act: Act): KeyResult => ({ act, held: true });
const MOVES: Record<string, Move> = { ArrowDown: "next", ArrowUp: "prev", PageDown: "pgdn", PageUp: "pgup", Home: "first", End: "last" };

/**
 * A key on a fixed-list dropdown (Select). Closed: the arrows, Enter, Space and Alt+↓ open it;
 * anything else goes on (Tab, the dialog's Esc). Open: the list keeps every key but Tab (which
 * closes it and moves on): ↑/↓ and j/k, PgUp/PgDn, Home/End move; Enter and Space choose; Esc
 * closes; `/` opens the filter; a letter jumps to the next option starting with it. In the
 * filter field (`inFilter`) letters, j/k, Space, Home/End are text; the arrows still move.
 */
export function selectKey(open: boolean, inFilter: boolean, list: readonly Opt[], active: number, e: KeyLike): KeyResult {
  if (e.ctrlKey || e.metaKey) return NONE;
  if (!open) {
    if (e.key === "ArrowDown" || e.key === "ArrowUp" || e.key === "Enter" || e.key === " ") return held({ kind: "open" });
    return NONE;
  }
  if (e.altKey && e.key === "ArrowUp") return held({ kind: "close" });
  if (e.key === "Tab") return { act: { kind: "close" }, held: false };
  if (e.key === "Escape") return held({ kind: "close" });
  if (e.key === "Enter" || (e.key === " " && !inFilter)) return held(active >= 0 ? { kind: "choose", at: active } : { kind: "none" });
  let m = MOVES[e.key];
  if (inFilter && (e.key === "Home" || e.key === "End")) m = undefined;
  if (!inFilter && e.key === "j") m = "next";
  if (!inFilter && e.key === "k") m = "prev";
  if (m) return held({ kind: "move", to: moveTo(list, active, m) });
  if (inFilter) return NONE; // typed into the filter
  if (e.key === "/") return held({ kind: "filter" });
  if (e.key.length === 1 && !e.altKey) return held({ kind: "type", ch: e.key });
  return held({ kind: "none" });
}

/**
 * A key in a type-to-filter field (Combobox). Text keys stay the field's (Home/End move the
 * caret). ↓ opens the list or moves down, ↑ moves up, PgUp/PgDn by a page; Enter takes the
 * highlighted option (with none highlighted it closes the list and goes on, to the field's own
 * Enter or the form);
 * Esc closes an open list and goes no further; Tab closes it and moves on.
 */
export function comboKey(open: boolean, list: readonly Opt[], active: number, e: KeyLike): KeyResult {
  if (e.ctrlKey || e.metaKey) return NONE;
  if (!open) {
    if ((e.key === "ArrowDown" || e.key === "ArrowUp") && list.length > 0) return held({ kind: "open" });
    return NONE;
  }
  switch (e.key) {
    case "Escape":
      return held({ kind: "close" });
    case "Tab":
      return { act: { kind: "close" }, held: false };
    case "Enter":
      return active >= 0 ? held({ kind: "choose", at: active }) : { act: { kind: "close" }, held: false };
    case "ArrowDown":
    case "ArrowUp":
    case "PageDown":
    case "PageUp":
      if (e.altKey && e.key === "ArrowUp") return held({ kind: "close" });
      return held({ kind: "move", to: moveTo(list, active, MOVES[e.key]!) });
  }
  return NONE;
}

export interface Rect {
  left: number;
  top: number;
  bottom: number;
  width: number;
}

/** Where the pop-up goes: under the field, or above it when there is more room there; never
 * past the window's edges (`room` px kept clear), scrolling when it is taller than the room. */
export function placePopup(a: Rect, pop: { w: number; h: number }, view: { w: number; h: number }, gap = 2, room = 4): { left: number; top: number; maxH: number } {
  const below = view.h - a.bottom - gap - room;
  const above = a.top - gap - room;
  const w = Math.min(pop.w, view.w - 2 * room);
  const left = Math.max(room, Math.min(a.left, view.w - room - w));
  if (pop.h <= below || below >= above) {
    return { left, top: a.bottom + gap, maxH: Math.max(below, 0) };
  }
  const h = Math.min(pop.h, above);
  return { left, top: a.top - gap - h, maxH: above };
}
