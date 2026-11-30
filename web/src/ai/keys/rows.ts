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

function keyState(p: UserKeyProvider, canSet: boolean): string {
  if (p.ownKeyStale) return "your key was entered for another address of this provider: enter it again";
  if (p.sharedKeyStale && !p.hasSharedKey) return "the shared key must be entered again (the provider's address changed): ask an admin";
  if (!canSet) return "shared key only";
  if (p.hasOwnKey) return "your key is set and used";
  if (p.hasSharedKey) return "no key of yours: the shared key is used";
  return "no key: add yours to use this provider";
}

export function keyRow(p: UserKeyProvider): KeyRow {
  const canSet = !!p.allowUserKeys;
  const state = keyState(p, canSet);
  return { id: p.id, label: p.label || p.id, canSet, hasOwn: canSet && !!p.hasOwnKey, state, action: p.hasOwnKey || p.ownKeyStale ? "Replace" : "Set" };
}

/** Providers that let people use their own key first, the rest after, each in the server's order. */
export const keyRows = (ps: readonly UserKeyProvider[]): KeyRow[] => {
  const rows = ps.map(keyRow);
  return [...rows.filter((r) => r.canSet), ...rows.filter((r) => !r.canSet)];
};

/** True when at least one provider takes a personal key. */
export const anyUserKeys = (ps: readonly UserKeyProvider[]): boolean => ps.some((p) => p.allowUserKeys);
