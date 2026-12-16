// Shared keyboard Tab focus trap for modal dialogs, Help, StepUpDialog, and modal MenuBoxes.

const FOCUSABLE =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

export function focusables(root: HTMLElement): HTMLElement[] {
  if (typeof root.querySelectorAll !== "function") return [];
  return [...root.querySelectorAll<HTMLElement>(FOCUSABLE)].filter((el) => {
    if (el.hasAttribute?.("hidden")) return false;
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
