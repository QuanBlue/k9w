// The logic of the right-click menu (ContextMenu.tsx), without a DOM: which actions a list row
// offers (the same bindings the header hints show), where the menu goes in the window, what a
// key does, and where the browser's own menu has to stay.

import { displayKey, type Binding } from "../keys";

/** One action of a row menu: `press` is the key a click on a hint would press. */
export interface RowAction {
  action: string;
  label: string;
  /** The key as shown ("d", "ctrl-d", "enter"). */
  key: string;
  press: string;
  /** Other keys that do the same thing (shown after `key`), e.g. "l" next to "enter" for Logs. */
  alsoKeys?: string[];
  /** Optional longer explanation shown in the row menu's info popover. */
  info?: string;
}

// Keys that mean something for the view as a whole, not for the row under the pointer.
const NOT_ROW_CTX = new Set(["global", "nav", "assist", "nsKeys"]);
const NOT_ROW_ACTION = new Set(["filter", "help", "ai", "escape", "command", "diag", "bookmark", "adminFocus", "pulseNext", "ovNext"]);

/**
 * The actions of a row menu, from the bindings of the view. The source is the one of the header
 * hints and the "?" help, so the menu never offers a key the view does not have; `hidden` holds
 * what the server or the user's role switches off (the hints leave it out too). Enter is listed
 * though it has no hint: it opens the row. Two actions with the same label (Enter and "l" both
 * open the logs of a container) share one row that shows both keys and runs the first.
 */
export function rowMenuItems(
  bs: readonly Binding[],
  labels: Partial<Record<string, string>> = {},
  hidden: readonly string[] = [],
  infos: Partial<Record<string, string>> = {},
): RowAction[] {
  const out: RowAction[] = [];
  const seen = new Set<string>();
  for (const b of bs) {
    if (NOT_ROW_CTX.has(b.ctx) || NOT_ROW_ACTION.has(b.action) || hidden.includes(b.action)) continue;
    if (!b.hint && b.action !== "select") continue;
    if (seen.has(b.action)) continue;
    seen.add(b.action);
    const label = labels[b.action] ?? b.help;
    const key = displayKey(b.keys[0]!);
    const same = out.find((o) => o.label === label);
    if (same) {
      if (same.key !== key && !same.alsoKeys?.includes(key)) same.alsoKeys = [...(same.alsoKeys ?? []), key];
      continue;
    }
    const info = infos[b.action] ?? b.info;
    out.push({ action: b.action, label, key, press: b.keys[0]!, ...(info ? { info } : {}) });
  }
  return out;
}

/**
 * Where an option's info popover goes next to the menu: to the right when it fits, else flipped to
 * the left, clamped inside the viewport (`room` px clear) and aligned with the hovered/selected row.
 */
export function placeInfoTip(
  menu: { left: number; top: number; width: number; height: number },
  row: { top: number; height: number },
  tip: { w: number; h: number },
  view: { w: number; h: number },
  gap = 8,
  room = 8,
): { left: number; top: number; side: "right" | "left" } {
  const rightLeft = menu.left + menu.width + gap;
  const leftLeft = menu.left - gap - tip.w;
  let side: "right" | "left";
  let rawLeft: number;
  if (rightLeft + tip.w <= view.w - room) {
    side = "right";
    rawLeft = rightLeft;
  } else if (leftLeft >= room) {
    side = "left";
    rawLeft = leftLeft;
  } else {
    const spaceRight = view.w - room - (menu.left + menu.width);
    const spaceLeft = menu.left - room;
    if (spaceRight >= spaceLeft) {
      side = "right";
      rawLeft = rightLeft;
    } else {
      side = "left";
      rawLeft = leftLeft;
    }
  }
  const maxLeft = Math.max(room, view.w - room - tip.w);
  const left = Math.round(Math.max(room, Math.min(rawLeft, maxLeft)));
  const maxTop = Math.max(room, view.h - room - tip.h);
  const top = Math.round(Math.max(room, Math.min(row.top - 4, maxTop)));
  return { left, top, side };
}

/**
 * Where the menu goes: at the pointer, moved back inside the window when it would run past an
 * edge (`room` px kept clear). A menu taller than the window scrolls (`maxH`).
 */
export function placeMenu(at: { x: number; y: number }, size: { w: number; h: number }, view: { w: number; h: number }, room = 8): { left: number; top: number; maxH: number } {
  const maxH = Math.max(0, view.h - 2 * room);
  const h = Math.min(size.h, maxH);
  const left = Math.max(room, Math.min(at.x, view.w - room - size.w));
  const top = Math.max(room, Math.min(at.y, view.h - room - h));
  return { left, top, maxH };
}

export interface KeyLike {
  key: string;
  ctrlKey?: boolean;
  metaKey?: boolean;
  altKey?: boolean;
}

export type CtxAct = { kind: "none" } | { kind: "move"; to: number } | { kind: "choose"; at: number } | { kind: "close" };

/**
 * What a key does in the open menu. `held`: the key is the menu's, so it goes no further (the
 * keys of the app, which would act under the dim). Ctrl, Alt and Meta combinations stay the
 * browser's. The ends wrap, as in a k9s menu.
 */
export function ctxKey(e: KeyLike, n: number, at: number): { act: CtxAct; held: boolean } {
  const none = { act: { kind: "none" } as CtxAct, held: false };
  if (e.ctrlKey || e.metaKey || e.altKey || n === 0) return none;
  const held = (act: CtxAct) => ({ act, held: true });
  switch (e.key) {
    case "ArrowDown":
    case "j":
      return held({ kind: "move", to: (at + 1) % n });
    case "ArrowUp":
    case "k":
      return held({ kind: "move", to: (at - 1 + n) % n });
    case "Home":
    case "g":
      return held({ kind: "move", to: 0 });
    case "End":
    case "G":
      return held({ kind: "move", to: n - 1 });
    case "Enter":
    case " ":
      return held({ kind: "choose", at });
    case "Escape":
      return held({ kind: "close" });
    case "Tab":
      return held({ kind: "close" });
  }
  return held({ kind: "none" });
}

/** Where the browser's own menu stays: text fields, the YAML editor, the terminal. */
export const NATIVE_SELECTOR = "input, textarea, select, [contenteditable]:not([contenteditable=false]), .cm-editor, .xterm";

interface Closest {
  closest?: (sel: string) => unknown;
}

/** True when the right click keeps the browser's menu: on a field, an editor or the terminal, or on selected text (copy). */
export function keepsNative(target: unknown, onSelection: boolean): boolean {
  if (onSelection) return true;
  const el = target as Closest | null;
  return !!el && typeof el.closest === "function" && !!el.closest(NATIVE_SELECTOR);
}
