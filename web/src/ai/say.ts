// The questions k9w itself words, in the reader's answer language. English and Vietnamese only:
// with any other choice they stay English, and the answer still comes in that language.
// Kubernetes terms stay English in both.

/** The "Answer language" of Profile > AI (k9w.ai.language) is Vietnamese. */
export function vietnamese(): boolean {
  try {
    return localStorage.getItem("k9w.ai.language") === "vi";
  } catch {
    return false;
  }
}

export const say = (en: string, vi: string): string => (vietnamese() ? vi : en);
