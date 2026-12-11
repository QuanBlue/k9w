// When the assistant is offered at all (the footer button, :ai, the key hint, the panel), and
// the words for a panel that is opened without a provider. Pure rules, plus the latest answer
// of /api/me so a saved provider shows the button without a page reload.

import { createSignal } from "solid-js";

export const NO_PROVIDER = "No AI provider is set up yet. An admin adds one in Admin → AI.";

/** The part of /api/me the rule reads. */
export interface MeAi {
  clusterId?: string;
  features?: { ai?: boolean };
  /** Absent on older servers, which only send features.ai. */
  ai?: { enabled?: boolean; configured?: boolean };
}

/**
 * The assistant is offered when the server has it on, this account may use it (features.ai) and
 * at least one provider with at least one model is set up (ai.configured; absent means yes, an
 * older server decides in features.ai alone).
 */
export function assistantOffered(me: MeAi): boolean {
  return !!me.features?.ai && me.ai?.enabled !== false && me.ai?.configured !== false;
}

/** The model list of the assistant has something to pick. */
export const hasProvider = (info: { models: readonly unknown[] } | null | undefined): boolean => (info?.models.length ?? 0) > 0;

const [latest, setLatest] = createSignal<{ cluster: string; on: boolean } | undefined>(undefined);

/** Remembers what the newest /api/me answer says for its cluster; the app reads it through assistantOn. */
export const noteMeAi = (me: MeAi): void => void setLatest({ cluster: me.clusterId ?? "", on: assistantOffered(me) });

/** The newest answer for the same cluster wins over the `me` the app was started with. */
export const assistantOn = (start: MeAi): boolean => {
  const cur = latest();
  return cur && cur.cluster === (start.clusterId ?? "") ? cur.on : assistantOffered(start);
};
