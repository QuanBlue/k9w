// The model list as the picker shows it: which key each model uses, and which models
// cannot be picked yet. Pure.

import type { ModelInfo } from "./wire";

/** Why a model is greyed out; the same words wherever it is refused. */
export const UNAVAILABLE = "no API key: add yours with :aikeys or ask an admin";

export const usable = (m: ModelInfo): boolean => !m.unavailable;

/** "own" or "shared" for a model with a key, "" when the server did not say or there is none. */
export function keyNote(m: ModelInfo): string {
  if (m.unavailable) return "";
  return m.key === "own" || m.key === "shared" ? `${m.key} key` : "";
}

/** The saved model if it can be used, else the first one that can, else the first. */
export function pickUsable(models: readonly ModelInfo[], saved: string | null | undefined): string {
  return models.find((m) => m.ref === saved && usable(m))?.ref ?? models.find(usable)?.ref ?? models[0]?.ref ?? "";
}

/** Next index in a direction that lands on a usable model (the cursor may rest on a greyed one too, to read why). */
export const firstUsable = (models: readonly ModelInfo[]): number => Math.max(0, models.findIndex(usable));

/** The notice of what admins can read of the questions; "" when none is kept. */
export function questionLogNote(level: string | undefined): string {
  if (level === "all") return "Administrators can read the questions you ask the assistant.";
  if (level === "refused") return "Administrators can read questions the assistant refused.";
  return "";
}
