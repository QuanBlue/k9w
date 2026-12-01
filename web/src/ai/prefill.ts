// A text another part of the app wants in the assistant's input (the cluster diagnostic's "Ask the
// assistant"). The conversation takes it when its input exists and clears it, so it is used once.

import { createSignal } from "solid-js";

const [pending, setPending] = createSignal<string | null>(null);

export const prefillText = pending;

/** Asks the assistant to show text in its input; the person reads it and presses Enter. */
export const prefillAssistant = (text: string): void => void setPending(text);

export const takePrefill = (): string | null => {
  const t = pending();
  if (t !== null) setPending(null);
  return t;
};
