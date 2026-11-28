// Mouse wheel moves the selection, as in k9s: one row per wheel notch.
//
// A mouse wheel sends one event per notch, about 100 px in Chrome on Windows
// (more with a high scroll-lines setting), or a line/page delta in Firefox.
// Each such event is one row, whatever its size. A trackpad sends many small
// pixel deltas; they add up until they reach TRACKPAD_PX per row, so a swipe
// does not race through the list.

const NOTCH_MIN_PX = 40; // a pixel delta this large is a wheel notch, not a trackpad
const TRACKPAD_PX = 50; // trackpad travel per row

export function createWheelStepper() {
  let acc = 0;
  let last = 0;
  return (deltaY: number, deltaMode: number, now: number): number => {
    // A pause or a change of direction starts a fresh gesture.
    if (now - last > 200 || Math.sign(deltaY) !== Math.sign(acc)) acc = 0;
    last = now;
    if (deltaY === 0) return 0;
    if (deltaMode !== 0 || Math.abs(deltaY) >= NOTCH_MIN_PX) {
      acc = 0;
      return Math.sign(deltaY);
    }
    acc += deltaY;
    const rows = Math.trunc(acc / TRACKPAD_PX);
    acc -= rows * TRACKPAD_PX;
    return rows || 0; // no -0
  };
}
