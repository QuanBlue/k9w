// A Telegram one-time Secret link carries its token in the fragment, which is
// never sent to a server or written to an HTTP log.

const PREFIX = "#tgsecret=";

/** The token of the address, which is removed from it and from the history; "" when there is none. */
export function takeTgSecretToken(loc: Pick<Location, "hash" | "pathname" | "search">, history: Pick<History, "state" | "replaceState">): string {
  if (!loc.hash?.startsWith(PREFIX)) return "";
  const token = loc.hash.slice(PREFIX.length);
  history.replaceState(history.state, "", loc.pathname + loc.search);
  return token;
}
