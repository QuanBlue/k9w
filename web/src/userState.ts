// What this browser keeps about a signed-in person: recently used namespaces, the id of the
// last assistant conversation, the usage history of the header, and their bookmarks. The next
// person on a shared browser must see none of it. The first three are dropped at sign-out and
// when another account signs in; bookmarks are kept per account (bookmarks.ts).

import { BASE } from "./base";
import { setBookmarkOwner } from "./bookmarks";
import { forgetRecent } from "./favs";
import { START_KEY } from "./startPage";
import { reloadPersonalTimezone, TIMEZONE_KEY } from "./timezone";

type Store = Pick<Storage, "getItem" | "setItem" | "removeItem">;

const ownerKey = (base: string) => `k9w.owner:${base || "/"}`;
const SESSION_KEYS = ["k9w.ai.conv", "k9w.pulse"];

function browser(kind: "localStorage" | "sessionStorage"): Store | null {
  try {
    return typeof window === "undefined" ? null : window[kind];
  } catch {
    return null; // storage disabled
  }
}

function dropSession(session: Store | null) {
  for (const k of SESSION_KEYS) session?.removeItem(k);
}

/** Sign-out. */
export function clearUserState(session: Store | null = browser("sessionStorage")) {
  forgetRecent();
  dropSession(session);
}

/**
 * Before the app of `user` is built: drops what another account left (each store knows its own owner).
 * Answers whether another account used this browser last (its preferences are not this one's: prefs.ts).
 */
export function claimUser(user: string, local = browser("localStorage"), session = browser("sessionStorage"), base: string = BASE): boolean {
  setBookmarkOwner(user);
  const key = ownerKey(base);
  let foreign = false;
  try {
    const was = local?.getItem(key);
    foreign = !!was && was !== user;
    if (foreign) {
      forgetRecent();
      // Their own come with the account's preferences, which this server may not be able to read.
      local?.removeItem(START_KEY);
      local?.removeItem(TIMEZONE_KEY);
      reloadPersonalTimezone();
    }
    local?.setItem(key, user);
    const tab = session?.getItem(key);
    if (tab && tab !== user) dropSession(session);
    session?.setItem(key, user);
  } catch {
    // storage full or blocked
  }
  return foreign;
}
