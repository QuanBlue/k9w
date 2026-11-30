// What the admin console keeps for the AI section while the admin moves between sections:
// the store (so the model checks and key messages stay) and how to dispose of it. Types only; the console
// creates the holder, the lazy AI chunk fills it.

import type { AiAdminStore } from "./store";

export interface AiKeep {
  store?: AiAdminStore;
  dispose?: () => void;
}
