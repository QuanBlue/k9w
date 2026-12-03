// Display of the computed volume columns: USED arrives as a byte count (column type "bytes") and
// is shown in binary units like kubectl and k9s (740Ki, 512Mi, 1.2Gi); %USED is coloured by how
// full the volume is.

import { visible } from "../text/visible";
import { cellText, type Col } from "../ws/protocol";

const UNITS = ["Ki", "Mi", "Gi", "Ti", "Pi", "Ei"];

/** 0 -> "0", 740*1024 -> "740Ki", 1.2*2^30 -> "1.2Gi". Values of 10 and more units are rounded to whole numbers. */
export function formatBytes(n: number): string {
  if (!Number.isFinite(n) || n < 0) return "n/a";
  if (n < 1024) return String(Math.round(n));
  let v = n / 1024;
  let u = 0;
  while (u < UNITS.length - 1 && Math.round(v) >= 1024) {
    v /= 1024;
    u++;
  }
  const whole = v >= 10 || Math.abs(v - Math.round(v)) < 0.05;
  return `${whole ? Math.round(v) : v.toFixed(1)}${UNITS[u]}`;
}

/** Text of a cell, formatted by its column type. */
export function formatCell(col: Col | undefined, v: unknown): string {
  if (col?.type === "bytes" && typeof v === "number") return formatBytes(v);
  return visible(cellText(v));
}

/** Class of a %USED cell: warn from 75, hot from 90. */
export function usedClass(col: string, text: string): string | undefined {
  if (col !== "%USED") return undefined;
  const n = Number.parseInt(text, 10);
  if (Number.isNaN(n)) return undefined;
  if (n >= 90) return "pct-hot";
  return n >= 75 ? "pct-warn" : undefined;
}
