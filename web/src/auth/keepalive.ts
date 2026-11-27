// Session keep-alive (docs/api.md B.5). WebSocket traffic does not count as
// activity, so while the user is active (keys, pointer, wheel, terminal
// typing) the client sends GET /api/me at most once per interval. Nothing is
// sent on a timer: an idle tab lets the session's idle timeout run.

export const KEEPALIVE_MS = 60_000;

/** Events that mean "the user is here". Captured on window, so the terminal's own handlers cannot hide them. */
export const ACTIVITY_EVENTS = ["keydown", "pointerdown", "wheel", "touchstart", "paste"] as const;

export interface KeepAliveOpts {
  /** Sends GET /api/me. */
  ping: () => Promise<unknown>;
  /** Epoch ms of the last request that carried the cookie (any API call counts). */
  lastRequest: () => number;
  now?: () => number;
  intervalMs?: number;
}

/** Returns the activity handler. Call it on every activity event. */
export function createKeepAlive(o: KeepAliveOpts): () => void {
  const now = o.now ?? Date.now;
  const every = o.intervalMs ?? KEEPALIVE_MS;
  let inflight = false;
  return () => {
    if (inflight || now() - o.lastRequest() < every) return;
    inflight = true;
    o.ping().then(
      () => (inflight = false),
      () => (inflight = false),
    );
  };
}

/** Installs the handler on window; returns the uninstaller. */
export function installKeepAlive(onActivity: () => void, target: Pick<Window, "addEventListener" | "removeEventListener"> = window): () => void {
  const opts = { capture: true, passive: true };
  for (const ev of ACTIVITY_EVENTS) target.addEventListener(ev, onActivity, opts);
  return () => {
    for (const ev of ACTIVITY_EVENTS) target.removeEventListener(ev, onActivity, opts);
  };
}
