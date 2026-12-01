// Step-up (a recent two-factor verification) requests. Callers await requestStepUp(); the root
// renders the dialog while one is pending. Concurrent requests share it.

import { createSignal } from "solid-js";
import { ApiError } from "../api";

const [pending, setPending] = createSignal(false);
let waiters: ((ok: boolean) => void)[] = [];

export const stepUpPending = pending;

export function requestStepUp(): Promise<boolean> {
  return new Promise((resolve) => {
    waiters.push(resolve);
    setPending(true);
  });
}

/** Called by the dialog: true after a successful step-up (code or passkey), false on cancel. */
export function finishStepUp(ok: boolean) {
  const w = waiters;
  waiters = [];
  setPending(false);
  for (const f of w) f(ok);
}

/** Runs fn; on 401 stepup_required asks for a code once and retries. */
export async function withStepUp<T>(fn: () => Promise<T>): Promise<T> {
  try {
    return await fn();
  } catch (e) {
    if (e instanceof ApiError && e.status === 401 && e.code === "stepup_required" && (await requestStepUp())) return fn();
    throw e;
  }
}
