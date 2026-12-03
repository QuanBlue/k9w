// Values shown in clear (decoded Secret, Helm values) do not stay on an unattended screen:
// they are dropped after a while without input, and as soon as the tab is hidden.

/** Seconds without a key, click, scroll or pointer move before revealed values are hidden. */
export const REVEAL_SECONDS = 60;

const ACTIVITY = ["keydown", "pointerdown", "pointermove", "wheel", "touchstart"] as const;

type Doc = Pick<Document, "addEventListener" | "removeEventListener" | "visibilityState">;

/** Calls hide once; returns the function that cancels the watch. */
export function hideWhenIdle(hide: () => void, doc: Doc = document, ms = REVEAL_SECONDS * 1000): () => void {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const stop = () => {
    clearTimeout(timer);
    for (const e of ACTIVITY) doc.removeEventListener(e, rearm, { capture: true });
    doc.removeEventListener("visibilitychange", onVisibility);
  };
  const done = () => {
    stop();
    hide();
  };
  const rearm = () => {
    clearTimeout(timer);
    timer = setTimeout(done, ms);
  };
  const onVisibility = () => {
    if (doc.visibilityState === "hidden") done();
  };
  for (const e of ACTIVITY) doc.addEventListener(e, rearm, { capture: true, passive: true });
  doc.addEventListener("visibilitychange", onVisibility);
  rearm();
  return stop;
}
