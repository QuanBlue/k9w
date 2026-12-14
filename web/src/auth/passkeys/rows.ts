import { formatYMDHM } from "../../timezone";

// The logic of the passkeys dialog that needs no DOM.

export type KeyAction = { kind: "add" | "rename" | "delete" } | { kind: "move"; to: number };

/** What a key does in the list of `count` passkeys with row `sel` selected, as in the tables. */
export function keyAction(e: { key: string; ctrlKey: boolean; metaKey: boolean; altKey: boolean }, sel: number, count: number): KeyAction | undefined {
  if (e.metaKey || e.altKey) return undefined;
  if (e.ctrlKey) return e.key === "d" ? { kind: "delete" } : undefined;
  const to = (i: number): KeyAction | undefined => (count > 0 ? { kind: "move", to: Math.max(0, Math.min(i, count - 1)) } : undefined);
  switch (e.key) {
    case "j":
    case "ArrowDown":
      return to(sel + 1);
    case "k":
    case "ArrowUp":
      return to(sel - 1);
    case "g":
    case "Home":
      return to(0);
    case "G":
    case "End":
      return to(count - 1);
    case "a":
      return { kind: "add" };
    case "r":
      return { kind: "rename" };
    case "d":
      return { kind: "delete" };
  }
  return undefined;
}

/** "My passkey", or the next free "My passkey N". */
export function nextName(taken: readonly string[]): string {
  const used = new Set(taken);
  let name = "My passkey";
  for (let n = 2; used.has(name); n++) name = `My passkey ${n}`;
  return name;
}

/** A time of the server in configured/local form, to the minute; `none` when there is none. */
export function whenText(iso: string | undefined, none = "-"): string {
  const d = iso ? new Date(iso) : undefined;
  if (!d || Number.isNaN(d.getTime()) || d.getUTCFullYear() < 2000) return none;
  return formatYMDHM(d);
}

/** k9s AGE style for the Profile lists: "3m", "5h", "2d" since the time; `none` when there is none. Pair with whenText in a title. */
export function ageText(iso: string | undefined, none = "-", now = Date.now()): string {
  const d = iso ? new Date(iso) : undefined;
  if (!d || Number.isNaN(d.getTime()) || d.getUTCFullYear() < 2000) return none;
  const s = Math.max(0, Math.round((now - d.getTime()) / 1000));
  if (s < 60) return "now";
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 86400) return `${Math.floor(s / 3600)}h`;
  return `${Math.floor(s / 86400)}d`;
}
