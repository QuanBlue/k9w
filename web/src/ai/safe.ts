// Text that comes from the cluster or from the model is shown as it is, except for the
// characters that change how text is ordered or hide it: a bidirectional override can make
// a card or the transcript read differently from what it holds, a zero-width character can
// hide a difference between two names. Those are drawn as a visible marker instead.

const INVISIBLE = /[‪-‮⁦-⁩​-‏﻿]/g;

/** `‹U+202E›` for each bidirectional-control or zero-width character; everything else unchanged. */
export function visible(s: string): string {
  return s.replace(INVISIBLE, (c) => `‹U+${c.charCodeAt(0).toString(16).toUpperCase().padStart(4, "0")}›`);
}
