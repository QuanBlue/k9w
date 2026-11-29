// "My API keys": what each provider row says and offers. Pure.

import type { UserKeyProvider } from "../adminApi";

export interface KeyRow {
  id: string;
  label: string;
  /** The provider lets people use their own key; false: the shared key only. */
  canSet: boolean;
  hasOwn: boolean;
  /** One line about the key used for this provider. */
  state: string;
  /** "Set" or "Replace". */
  action: "Set" | "Replace";
}

export function keyRow(p: UserKeyProvider): KeyRow {
  const canSet = !!p.allowUserKeys;
  const state = !canSet
    ? "shared key only"
    : p.hasOwnKey
      ? "your key is set and used"
      : p.hasSharedKey
        ? "no key of yours: the shared key is used"
        : "no key: add yours to use this provider";
  return { id: p.id, label: p.label || p.id, canSet, hasOwn: canSet && !!p.hasOwnKey, state, action: p.hasOwnKey ? "Replace" : "Set" };
}

/** Providers that let people use their own key first, the rest after, each in the server's order. */
export const keyRows = (ps: readonly UserKeyProvider[]): KeyRow[] => {
  const rows = ps.map(keyRow);
  return [...rows.filter((r) => r.canSet), ...rows.filter((r) => !r.canSet)];
};

/** True when at least one provider takes a personal key. */
export const anyUserKeys = (ps: readonly UserKeyProvider[]): boolean => ps.some((p) => p.allowUserKeys);
