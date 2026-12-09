// Loading the model list of a provider while the admin fills it in: when a listing is wanted,
// the debounce that waits for the typing to stop, the state of the last listing, and the
// filter of the combobox. A typed key never passes through here: the caller's `run` reads it
// from its password input at the moment of the request.

import { createEffect, createMemo, createSignal, on, onCleanup, type Accessor } from "solid-js";
import { aiErrorText, baseURLProblem, COMPAT, TYPES, type AiProviderDoc, type FProvider, type KeySource } from "./form";
import type { ListedModel, ModelsRequest } from "../adminApi";

/** How long the typing must pause before the list is asked for. */
export const MODELS_DEBOUNCE_MS = 600;
/** The combobox shows at most this many matches; the rest is "N more". */
export const MAX_SHOWN = 100;

export type ModelsState =
  | { kind: "idle"; hint: string }
  | { kind: "loading"; models?: ListedModel[] }
  | { kind: "ok"; models: ListedModel[] }
  | { kind: "err"; error: string };

/** The request of a listing without its key, or why there is none yet. */
export interface ListPlan {
  req?: Omit<ModelsRequest, "apiKey">;
  /** Changes when the listing should be asked for again. */
  sig: string;
  hint: string;
}

const strip = (s: string) => s.trim().replace(/\/+$/, "").toLowerCase();

/** The two base URLs are the same server (the server only sends a stored key to the URL it was stored for). */
export function sameBase(type: string, a: string, b: string): boolean {
  const def = (s: string) => (strip(s) !== "" ? strip(s) : type === "openai" ? "https://api.openai.com/v1" : type === "anthropic" ? "https://api.anthropic.com" : "");
  return def(a) === def(b);
}

/**
 * Saving would move the saved provider to another server (type, base URL or allow http): the
 * server then deletes its shared key and every personal key, and a key from the --ai-config
 * file stops applying, so the key has to be entered again.
 */
export function endpointChanged(p: FProvider, saved: AiProviderDoc | undefined): boolean {
  return !!saved && (saved.type !== p.type || saved.allowInsecure !== p.allowInsecure || !sameBase(p.type, saved.baseURL, p.baseURL));
}

/** The shared key stored for the saved provider may be used: same id, type and base URL. */
export function storedKey(p: FProvider, saved: AiProviderDoc | undefined, keyState: KeySource | undefined): boolean {
  return !!saved && saved.id === p.id.trim() && saved.type === p.type && sameBase(p.type, saved.baseURL, p.baseURL) && (keyState === "web" || keyState === "file");
}

/** The provider part of testing a newly typed shared key (never sends providerId so the old stored key is never used). */
export function keyTestPlan(p: FProvider): { req?: Omit<ModelsRequest, "apiKey">; problem: string } {
  if (!TYPES.includes(p.type as (typeof TYPES)[number])) return { problem: "choose the provider type first" };
  const url = p.baseURL.trim();
  const bad = baseURLProblem(url, p.allowInsecure);
  if (bad) return { problem: `base URL: ${bad}` };
  if (p.type === COMPAT && url === "") return { problem: "enter the base URL of the provider first" };
  return { req: { type: p.type, baseURL: url, allowInsecure: p.allowInsecure }, problem: "" };
}

/**
 * The provider part of a live check of one model (the add row, or the check button of a
 * model that is not saved), without its key; `problem` says why there is none. A key is
 * optional but for anthropic; the server tells a refused key.
 */
export function checkPlan(p: FProvider, o: { typedKey: boolean; saved: AiProviderDoc | undefined; keyState: KeySource | undefined }): { req?: Omit<ModelsRequest, "apiKey">; problem: string } {
  const base = keyTestPlan(p);
  if (!base.req) return base;
  const stored = storedKey(p, o.saved, o.keyState);
  if (p.type === "anthropic" && !o.typedKey && !stored) return { problem: "enter the shared key of the provider first: the check needs it" };
  return { req: { ...base.req, ...(stored ? { providerId: p.id.trim() } : {}) }, problem: "" };
}

/**
 * What a listing of provider `p` can use: the base URL must be fine, and a key must be there
 * (typed, or stored for the saved provider with this very type and base URL) unless the type
 * is OpenAI compatible, where a key is optional.
 */
export function planList(p: FProvider, o: { typedKey: boolean; tick: number; saved: AiProviderDoc | undefined; keyState: KeySource | undefined }): ListPlan {
  const none = (hint: string): ListPlan => ({ sig: `none:${hint}`, hint });
  const url = p.baseURL.trim();
  if (!TYPES.includes(p.type as (typeof TYPES)[number])) return none("");
  const bad = baseURLProblem(url, p.allowInsecure);
  if (bad) return none(`base URL: ${bad}`);
  if (p.type === COMPAT && url === "") return none("enter the base URL to load the models");
  const id = p.id.trim();
  const stored = storedKey(p, o.saved, o.keyState);
  if (!o.typedKey && !stored && p.type !== COMPAT) return none("enter the key to load the models");
  const req = { type: p.type, baseURL: url, allowInsecure: p.allowInsecure, ...(stored ? { providerId: id } : {}) };
  return { req, sig: JSON.stringify([req, o.typedKey, o.tick]), hint: "" };
}

/** The line next to the "load models" button. */
export function modelsStatus(s: ModelsState): string {
  switch (s.kind) {
    case "idle":
      return s.hint;
    case "loading":
      return "loading…";
    case "err":
      return s.error;
    case "ok":
      return s.models.length === 0 ? "the server lists no model: type the model id" : `${s.models.length} ${s.models.length === 1 ? "model" : "models"}`;
  }
}

export const loadedModels = (s: ModelsState): ListedModel[] => (s.kind === "ok" ? s.models : s.kind === "loading" ? (s.models ?? []) : []);

/** The matches for what is typed. A value that is a listed id shows the whole list, to pick another. */
export function filterModels(models: readonly ListedModel[], value: string): { shown: ListedModel[]; more: number } {
  const q = value.trim().toLowerCase();
  const exact = models.some((m) => m.id.toLowerCase() === q);
  const hits = q === "" || exact ? [...models] : models.filter((m) => m.id.toLowerCase().includes(q) || (m.label ?? "").toLowerCase().includes(q));
  return { shown: hits.slice(0, MAX_SHOWN), more: Math.max(0, hits.length - MAX_SHOWN) };
}

export interface ModelList {
  state: Accessor<ModelsState>;
  /** Asks now, keeping the list that is shown meanwhile. */
  refresh(): void;
  /** Asks now when nothing was asked yet and a listing is possible (the combobox was opened). */
  ensure(): void;
}

/**
 * The listing of one provider. `plan` is reactive; when its `sig` changes the state resets
 * and, if a listing is possible, it is asked for after the debounce. Nothing is asked for at
 * the start: a saved provider loads when its combobox is used or its button pressed.
 */
export function createModelList(o: { plan: Accessor<ListPlan>; run: (req: NonNullable<ListPlan["req"]>) => Promise<ListedModel[]>; delay?: number }): ModelList {
  const [state, setState] = createSignal<ModelsState>({ kind: "idle", hint: o.plan().hint });
  let timer: ReturnType<typeof setTimeout> | undefined;
  let seq = 0;
  const cancel = () => {
    if (timer !== undefined) clearTimeout(timer);
    timer = undefined;
  };

  async function load(keep: boolean) {
    const req = o.plan().req;
    if (!req) return;
    const mine = ++seq;
    const prev = state();
    setState({ kind: "loading", models: keep ? loadedModels(prev) : undefined });
    try {
      const models = await o.run(req);
      if (mine === seq) setState({ kind: "ok", models });
    } catch (e) {
      if (mine === seq) setState({ kind: "err", error: aiErrorText(e) });
    }
  }

  // The signature as a value of its own: an edit that leaves it as it was (a label, a click) asks nothing.
  const sig = createMemo(() => o.plan().sig);
  createEffect(
    on(
      sig,
      () => {
        cancel();
        seq++;
        const p = o.plan();
        if (!p.req) return setState({ kind: "idle", hint: p.hint });
        setState({ kind: "loading" });
        timer = setTimeout(() => {
          timer = undefined;
          void load(false);
        }, o.delay ?? MODELS_DEBOUNCE_MS);
      },
      { defer: true },
    ),
  );
  onCleanup(() => {
    cancel();
    seq++;
  });

  const refresh = () => {
    cancel();
    void load(true);
  };
  return {
    state,
    refresh,
    ensure() {
      if (state().kind === "idle" && o.plan().req) refresh();
    },
  };
}
