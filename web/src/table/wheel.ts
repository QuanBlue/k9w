// Mouse wheel moves the selection, as in k9s: one row per row-height of
// scroll. Small trackpad deltas accumulate until they add up to a row.

const LINE_PX = 16; // WheelEvent.DOM_DELTA_LINE
const MAX_STEP = 10; // cap one event so a fast flick does not jump far

export function createWheelStepper(rowPx: number) {
  let acc = 0;
  let last = 0;
  return (deltaY: number, deltaMode: number, now: number): number => {
    // A pause or a change of direction starts a fresh gesture.
    if (now - last > 200 || Math.sign(deltaY) !== Math.sign(acc)) acc = 0;
    last = now;
    const px = deltaMode === 1 ? deltaY * LINE_PX : deltaMode === 2 ? deltaY * rowPx * 10 : deltaY;
    acc += px;
    const rows = Math.trunc(acc / rowPx);
    acc -= rows * rowPx;
    return Math.max(-MAX_STEP, Math.min(MAX_STEP, rows)) || 0; // no -0
  };
}
