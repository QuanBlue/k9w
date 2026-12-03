// Text that comes from the cluster (or from the model) is shown as it is, except for the
// characters that change how text is ordered or hide it: a bidirectional override can make a
// name, a command or a card read differently from what it holds, a zero-width character can
// hide a difference between two names. Those are drawn as a visible marker instead.

// Soft hyphen, Arabic letter mark, Mongolian vowel separator, zero-width characters and marks,
// line/paragraph separators, bidi embeddings, overrides and isolates, word joiner and invisible
// operators, BOM, interlinear annotations, and the "tag" characters.
export const INVISIBLE = /[\u00AD\u061C\u180E\u200B-\u200F\u2028-\u202E\u2060-\u2064\u2066-\u206F\uFEFF\uFFF9-\uFFFB\u{E0000}-\u{E007F}]/gu;

/** `‹U+202E›` for each bidirectional-control or invisible character; everything else unchanged. */
export function visible(s: string): string {
  return s.replace(INVISIBLE, (c) => `‹U+${c.codePointAt(0)!.toString(16).toUpperCase().padStart(4, "0")}›`);
}
