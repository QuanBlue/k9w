// Shared keyboard Tab focus trap for modal dialogs, Help, StepUpDialog, and modal MenuBoxes.

const FOCUSABLE =
  'a[href]:not([tabindex="-1"]), button:not([disabled]):not([tabindex="-1"]), input:not([disabled]):not([type="hidden"]):not([tabindex="-1"]), select:not([disabled]):not([tabindex="-1"]), textarea:not([disabled]):not([tabindex="-1"]), [tabindex]:not([tabindex="-1"])';

export function focusables(root: HTMLElement): HTMLElement[] {
  if (typeof root.querySelectorAll !== "function") return [];
  return [...root.querySelectorAll<HTMLElement>(FOCUSABLE)].filter((el) => {
    if (el.hasAttribute?.("hidden")) return false;
    if (typeof el.tabIndex === "number" && el.tabIndex < 0) return false;
    if (el.getAttribute?.("tabindex") === "-1") return false;
    if (el.offsetParent === null && typeof getComputedStyle === "function" && getComputedStyle(el).position !== "fixed") return false;
    return true;
  });
}

/** Keeps Tab / Shift+Tab cycling inside a modal dialog so focus never escapes behind the backdrop. */
export function trapTab(root: HTMLElement | undefined, e: KeyboardEvent): boolean {
  if (e.key !== "Tab" || e.ctrlKey || e.metaKey || e.altKey || !root) return false;
  const list = focusables(root);
  e.preventDefault();
  e.stopPropagation();
  if (list.length === 0) {
    root.focus?.({ preventScroll: true });
    return true;
  }
  const cur = document.activeElement as HTMLElement | null;
  const i = cur ? list.indexOf(cur) : -1;
  const next = e.shiftKey
    ? i <= 0
      ? list[list.length - 1]!
      : list[i - 1]!
    : i < 0 || i >= list.length - 1
      ? list[0]!
      : list[i + 1]!;
  next.focus?.();
  return true;
}
