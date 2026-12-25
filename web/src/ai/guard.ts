// A proposal must not be confirmable by a key that was already on its way when the card
// appeared (a "y" typed for something else, a key held down). The confirm and force keys are
// ignored while the key repeats and for a short time after the card was first shown; the
// buttons are disabled for the same time. The clock is passed in so tests do not wait.

/** How long after a card first appears confirm and force stay unavailable. */
export const ARM_MS = 700;

export interface ShownTracker {
  /** Notes that the card is on screen now; only the first call per id counts. */
  see(id: string): void;
  /** Milliseconds until the card may be confirmed (0 when it may, or when it was never seen: see() first). */
  waitMs(id: string): number;
  /** Whether a confirm or force key press may act on this card now. */
  allowed(id: string, repeat: boolean): boolean;
}

// performance.now: the time of day can be set back while the card is on screen, which made an enabled button refuse.
export function shownTracker(clock: () => number = () => performance.now()): ShownTracker {
  const first = new Map<string, number>();
  const waitMs = (id: string) => {
    const at = first.get(id);
    return at === undefined ? ARM_MS : Math.max(0, at + ARM_MS - clock());
  };
  return {
    see(id) {
      if (!first.has(id)) first.set(id, clock());
    },
    waitMs,
    allowed: (id, repeat) => !repeat && waitMs(id) === 0,
  };
}
