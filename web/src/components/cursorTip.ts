import type { JSX } from "solid-js";

export interface CursorPt {
  x: number;
  y: number;
}

/** Extracts finite pointer coordinates from a mouse event, or null when absent (keyboard/synthetic calls). */
export function cursorPt(e?: { clientX?: number; clientY?: number } | null): CursorPt | null {
  if (!e || typeof e.clientX !== "number" || typeof e.clientY !== "number") return null;
  if (!Number.isFinite(e.clientX) || !Number.isFinite(e.clientY)) return null;
  return { x: e.clientX, y: e.clientY };
}

/** Fixed-position tooltip placement near the pointer, flipping near right or top viewport edges. */
export function cursorTipStyle(pt: CursorPt, estW = 240, estH = 72): JSX.CSSProperties {
  const vw = typeof window !== "undefined" && window.innerWidth > 0 ? window.innerWidth : 1280;
  const vh = typeof window !== "undefined" && window.innerHeight > 0 ? window.innerHeight : 800;
  const flipX = pt.x + 14 + estW > vw - 8;
  const flipY = pt.y - 14 - estH < 8 && pt.y + 18 + estH <= vh - 8;
  const left = flipX ? Math.max(8, Math.round(pt.x - 12)) : Math.min(vw - 8, Math.round(pt.x + 14));
  const top = flipY ? Math.round(pt.y + 18) : Math.max(8, Math.round(pt.y - 12));
  const transform = `translate(${flipX ? "-100%" : "0"}, ${flipY ? "0" : "-100%"})`;
  return { position: "fixed", left: `${left}px`, top: `${top}px`, right: "auto", bottom: "auto", transform, "z-index": 60 };
}
