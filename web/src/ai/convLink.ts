// A link to a conversation: the Telegram bot sends one with a proposed change, which is
// reviewed and approved here. The id is in the fragment, so it reaches no server log, and it
// opens nothing by itself: the server answers only the account the conversation belongs to.

import { createSignal } from "solid-js";
import { ApiError, errorText } from "../api";

const PREFIX = "#ai=";
const ID = /^[A-Za-z0-9_-]{1,128}$/;

/** The conversation a link asked for, until the app of its account opens it (a sign-in may come first). */
export const [linkedConv, setLinkedConv] = createSignal("");

/** Takes the conversation out of the address, if there is one. */
export function takeConvLink(loc: Pick<Location, "hash" | "pathname" | "search">, history: Pick<History, "state" | "replaceState">): void {
  if (!loc.hash?.startsWith(PREFIX)) return;
  const id = loc.hash.slice(PREFIX.length);
  history.replaceState(history.state, "", loc.pathname + loc.search);
  if (ID.test(id)) setLinkedConv(id);
}

/** Why the conversation of a link did not open. */
export function convLinkError(e: unknown): string {
  if (e instanceof ApiError && e.status === 404)
    return "conversation not found: it was deleted, or it belongs to another account. Sign in with the account you paired with Telegram";
  return `could not open the conversation: ${errorText(e)}`;
}
