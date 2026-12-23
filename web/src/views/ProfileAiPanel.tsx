// AI section of the personal profile page (Profile > AI): default model (k9w.ai.model),
// answer language (k9w.ai.language), personal API keys launcher (when allowed), saved
// conversation count, and bulk deletion.
// Loaded lazily as its own chunk so ProfileView and the initial bundle stay small.

import { createEffect, createMemo, createSignal, on, onCleanup, onMount, Show, type JSX } from "solid-js";
import { getUserKeys } from "../ai/adminApi";
import { deleteConversation, getAiInfo, listConversations } from "../ai/api";
import { keyNote, questionLogNote, UNAVAILABLE } from "../ai/models";
import type { AiInfo, ConversationSummary } from "../ai/wire";
import { ApiError, errorText } from "../api";
import { ConfirmDialog } from "../components/Dialogs";
import { Banner } from "../components/Frame";
import type { SaveBarChangedItem } from "../components/SaveBar";
import { Select } from "../components/Select";
import type { Opt } from "../listbox";
import { flushPrefs } from "../prefs";
import { onPrefsApplied, prefChanged } from "../prefsBus";
import type { FlashLevel } from "./env";
import { ProfileGroup, ProfileRow } from "./ProfileParts";
import { LANGUAGE_OPTIONS, validLanguage } from "../ai/languages";

export const AI_MODEL_KEY = "k9w.ai.model";
export const AI_LANGUAGE_KEY = "k9w.ai.language";
const DEFAULT_LANGUAGE = "auto";

/** "auto" or a code of LANGUAGES (ai/languages.ts). */
export type AiLanguage = string;

export const AI_LANGUAGE_OPTIONS: readonly Opt[] = LANGUAGE_OPTIONS;

export function readSavedLanguage(): AiLanguage {
  try {
    const v = localStorage.getItem(AI_LANGUAGE_KEY);
    return validLanguage(v) ? v : DEFAULT_LANGUAGE;
  } catch {
    return DEFAULT_LANGUAGE;
  }
}

export function writeSavedLanguage(lang: string): AiLanguage {
  const next: AiLanguage = validLanguage(lang) ? lang : DEFAULT_LANGUAGE;
  try {
    if (next === DEFAULT_LANGUAGE) localStorage.removeItem(AI_LANGUAGE_KEY);
    else localStorage.setItem(AI_LANGUAGE_KEY, next);
  } catch {
    // storage disabled or unavailable: keep in component state
  }
  prefChanged();
  void flushPrefs();
  return next;
}

function readSavedModel(): string {
  try {
    return localStorage.getItem(AI_MODEL_KEY) ?? "";
  } catch {
    return "";
  }
}

function writeSavedModel(ref: string): void {
  try {
    if (ref) localStorage.setItem(AI_MODEL_KEY, ref);
    else localStorage.removeItem(AI_MODEL_KEY);
  } catch {
    // storage disabled or unavailable: keep in component state
  }
  prefChanged();
}

export interface BulkDeleteResult {
  deleted: number;
  skipped: number;
  left: number;
  error?: string;
}

/**
 * Deletes conversations one by one, skipping any already gone (404), and stopping on the first
 * other error while reporting how many conversations are left.
 */
export async function deleteConversationsSequentially(
  ids: readonly string[],
  remove: (id: string) => Promise<unknown> = deleteConversation,
): Promise<BulkDeleteResult> {
  let deleted = 0;
  let skipped = 0;
  for (let i = 0; i < ids.length; i++) {
    try {
      await remove(ids[i]!);
      deleted++;
    } catch (e) {
      if (e instanceof ApiError && (e.status === 404 || e.code === "not_found")) {
        skipped++;
        continue;
      }
      return { deleted, skipped, left: ids.length - i, error: errorText(e) };
    }
  }
  return { deleted, skipped, left: 0 };
}

export interface ProfileAiFormHandle {
  changes: () => readonly SaveBarChangedItem[];
  save: (after?: () => void) => boolean;
  discard: () => boolean;
}

export interface ProfileAiPanelProps {
  onApiKeys: () => void;
  /** The toast: results of actions go there. Without it they show in the panel. */
  onFlash?: (msg: string, level?: FlashLevel) => void;
  /** Called when at least one conversation was deleted, so the open assistant lets go of it. */
  onConversationsDeleted?: () => void;
  /** Incremented when KeysDialog closes after a change so model and key availability refresh. */
  keysVersion?: () => number;
  /** Reports which inner control currently has focus (0 model, 1 language, [2 keys,] last delete all). */
  onFocusIndex?: (i: number) => void;
  /** Reports the current number of focusable controls (3 without API keys, 4 with API keys). */
  onFocusCount?: (n: number) => void;
  /** Exposes focus handle for Tab pane cycling. */
  focusRef?: (fn: (index: number) => void) => void;
  /** Exposes Save/Discard form handle so AiSection can render SaveBar and LeaveDialog. */
  formRef?: (handle: ProfileAiFormHandle) => void;
}

export default function ProfileAiPanel(props: ProfileAiPanelProps): JSX.Element {
  const [info, setInfo] = createSignal<AiInfo | null | undefined>(undefined);
  const [infoErr, setInfoErr] = createSignal("");
  const [savedModel, setSavedModel] = createSignal(readSavedModel());
  const [model, setModel] = createSignal(savedModel());
  const [savedLanguage, setSavedLanguage] = createSignal<AiLanguage>(readSavedLanguage());
  const [language, setLanguage] = createSignal<AiLanguage>(savedLanguage());
  const [allowUserKeys, setAllowUserKeys] = createSignal(false);
  const [convs, setConvs] = createSignal<ConversationSummary[] | null>(null);
  const [convsErr, setConvsErr] = createSignal("");
  const [confirmDelete, setConfirmDelete] = createSignal(false);
  const [deleting, setDeleting] = createSignal(false);
  const [deleteNote, setDeleteNote] = createSignal("");
  const [deleteErr, setDeleteErr] = createSignal("");

  let modelBtn: HTMLButtonElement | undefined;
  let langBtn: HTMLButtonElement | undefined;
  let keysBtn: HTMLButtonElement | undefined;
  let delBtn!: HTMLButtonElement;
  let alive = true;
  onCleanup(() => (alive = false));

  async function loadInfo() {
    try {
      const i = await getAiInfo();
      if (!alive) return;
      setInfo(i);
      setInfoErr("");
    } catch (e) {
      if (alive) setInfoErr(errorText(e));
    }
  }

  async function loadUserKeys() {
    try {
      const providers = await getUserKeys();
      if (!alive) return;
      setAllowUserKeys(providers.some((p) => p.allowUserKeys));
    } catch {
      if (alive) setAllowUserKeys(false);
    }
  }

  async function loadConvs() {
    try {
      const r = await listConversations();
      if (!alive) return;
      setConvs(r.conversations ?? []);
      setConvsErr("");
    } catch (e) {
      if (alive) setConvsErr(errorText(e));
    }
  }

  const focusTargets = () => (allowUserKeys() ? [modelBtn, langBtn, keysBtn, delBtn] : [modelBtn, langBtn, delBtn]);

  createEffect(() => {
    props.onFocusCount?.(allowUserKeys() ? 4 : 3);
  });

  const changes = createMemo<SaveBarChangedItem[]>(() => {
    const out: SaveBarChangedItem[] = [];
    if (model() !== savedModel()) {
      out.push({
        id: "ai-model",
        label: "Default model",
        onJump: () => {
          modelBtn?.scrollIntoView?.({ block: "center" });
          modelBtn?.focus?.({ preventScroll: true });
        },
      });
    }
    if (language() !== savedLanguage()) {
      out.push({
        id: "ai-language",
        label: "Answer language",
        onJump: () => {
          langBtn?.scrollIntoView?.({ block: "center" });
          langBtn?.focus?.({ preventScroll: true });
        },
      });
    }
    return out;
  });

  function save(after?: () => void): boolean {
    if (changes().length === 0) {
      props.onFlash?.("no changes to save", "warn");
      return false;
    }
    if (model() !== savedModel()) {
      writeSavedModel(model());
      setSavedModel(model());
    }
    if (language() !== savedLanguage()) {
      const next = writeSavedLanguage(language());
      setSavedLanguage(next);
      setLanguage(next);
    } else {
      void flushPrefs();
    }
    props.onFlash?.("AI preferences saved", "ok");
    after?.();
    return true;
  }

  function discard(): boolean {
    if (changes().length === 0) {
      props.onFlash?.("no edits to discard", "warn");
      return false;
    }
    setModel(savedModel());
    setLanguage(savedLanguage());
    props.onFlash?.("edits discarded");
    return true;
  }

  onMount(() => {
    props.formRef?.({ changes, save, discard });
    props.focusRef?.((i) => {
      if (document.querySelector("[data-modal]")) return;
      const targets = focusTargets();
      const target = targets[Math.max(0, Math.min(i, targets.length - 1))];
      target?.scrollIntoView?.({ block: "nearest" });
      target?.focus?.({ preventScroll: true });
    });
    onCleanup(
      onPrefsApplied(() => {
        const nextModel = readSavedModel();
        const nextLang = readSavedLanguage();
        if (model() === savedModel()) setModel(nextModel);
        if (language() === savedLanguage()) setLanguage(nextLang);
        setSavedModel(nextModel);
        setSavedLanguage(nextLang);
      }),
    );
    void loadInfo();
    void loadUserKeys();
    void loadConvs();
  });

  createEffect(
    on(
      () => props.keysVersion?.(),
      () => {
        void loadInfo();
        void loadUserKeys();
      },
      { defer: true },
    ),
  );

  const modelOptions = createMemo<Opt[]>(() => {
    const out: Opt[] = [{ value: "", label: "Automatic (first available)" }];
    const list = info()?.models ?? [];
    for (const m of list) {
      out.push({
        value: m.ref,
        label: m.label || m.ref,
        note: m.unavailable ? UNAVAILABLE : keyNote(m) || undefined,
        disabled: !!m.unavailable,
      });
    }
    const saved = model();
    if (saved && !list.some((m) => m.ref === saved)) {
      out.push({ value: saved, label: `${saved} (not currently listed)` });
    }
    return out;
  });

  function pickModel(ref: string) {
    setModel(ref);
  }

  function pickLanguage(lang: string) {
    setLanguage(validLanguage(lang) ? lang : "en");
  }

  async function deleteAll() {
    const list = convs() ?? [];
    setConfirmDelete(false);
    if (deleting() || list.length === 0) return;
    setDeleting(true);
    setDeleteErr("");
    setDeleteNote("");
    try {
      const res = await deleteConversationsSequentially(list.map((c) => c.id));
      if (res.deleted + res.skipped > 0) props.onConversationsDeleted?.();
      if (!alive) return;
      if (res.error) {
        const msg = `Stopped after error (${res.error}): ${res.left} ${res.left === 1 ? "conversation" : "conversations"} left.`;
        const done = res.deleted > 0 ? `Deleted ${res.deleted} before stopping.` : "";
        if (props.onFlash) props.onFlash(done ? `${msg} ${done}` : msg, "err");
        else {
          setDeleteErr(msg);
          if (done) setDeleteNote(done);
        }
      } else {
        const msg =
          res.deleted > 0
            ? `Deleted ${res.deleted} saved ${res.deleted === 1 ? "conversation" : "conversations"}.`
            : "All saved conversations were already gone.";
        if (props.onFlash) props.onFlash(msg, res.deleted > 0 ? "ok" : "warn");
        else setDeleteNote(msg);
      }
      await loadConvs();
    } finally {
      if (alive) setDeleting(false);
    }
  }

  const convCountText = () => {
    if (convsErr()) return "";
    const list = convs();
    if (list === null) return "Loading…";
    if (list.length === 0) return "No saved conversations.";
    return list.length === 1 ? "1 saved conversation." : `${list.length} saved conversations.`;
  };

  return (
    <>
      <ProfileGroup id="profile-ai-model-group" title="Assistant defaults">
        <Show when={infoErr()}>
          <Banner level="err">Cannot load available models: {infoErr()}</Banner>
        </Show>
        <ProfileRow
          id="profile-ai-model"
          name="Default model"
          controlId="profile-ai-model-select"
          help="Model selected when you open a new assistant conversation."
          meta={
            <Show when={info() !== undefined && (info()?.models.length ?? 0) === 0 && !infoErr()}>
              <span class="acct-hint">No models are currently available on this cluster.</span>
            </Show>
          }
          onFocusIn={() => props.onFocusIndex?.(0)}
          control={
            <Select
              id="profile-ai-model-select"
              aria-labelledby="profile-ai-model-name"
              aria-describedby="profile-ai-model-help"
              buttonRef={(el) => (modelBtn = el)}
              value={model()}
              options={modelOptions()}
              disabled={info() === undefined && !infoErr()}
              onChange={pickModel}
              onKeyDown={(e) => {
                if (e.key === "Escape") {
                  e.stopPropagation();
                  document.getElementById("profile-content")?.focus?.({ preventScroll: true });
                }
              }}
            />
          }
        />
        <ProfileRow
          id="profile-ai-language"
          name="Answer language"
          controlId="profile-ai-language-select"
          help="The assistant defaults to Same as the question in k9w and chat apps. Kubernetes terms, object names, commands and code stay in English."
          onFocusIn={() => props.onFocusIndex?.(1)}
          control={
            <Select
              id="profile-ai-language-select"
              aria-labelledby="profile-ai-language-name"
              aria-describedby="profile-ai-language-help"
              buttonRef={(el) => (langBtn = el)}
              value={language()}
              options={AI_LANGUAGE_OPTIONS}
              onChange={pickLanguage}
              onKeyDown={(e) => {
                if (e.key === "Escape") {
                  e.stopPropagation();
                  document.getElementById("profile-content")?.focus?.({ preventScroll: true });
                }
              }}
            />
          }
        />
      </ProfileGroup>

      <Show when={allowUserKeys()}>
        <ProfileGroup id="profile-ai-keys-group" title="API keys">
          <ProfileRow
            id="profile-ai-keys"
            name="Personal API keys"
            controlId="profile-ai-keys-btn"
            help="Use your own provider API keys for assistant questions instead of the shared key. Keys are stored encrypted on the server and never shown again."
            onFocusIn={() => props.onFocusIndex?.(2)}
            control={
              <button ref={keysBtn} id="profile-ai-keys-btn" type="button" class="btn" aria-describedby="profile-ai-keys-help" onClick={() => props.onApiKeys()}>
                &lt;Manage API keys&gt;
              </button>
            }
          />
        </ProfileGroup>
      </Show>

      <ProfileGroup id="profile-ai-convs-group" title="Saved conversations">
        <Show when={convsErr()}>
          <Banner level="err">Cannot load saved conversations: {convsErr()}</Banner>
        </Show>
        <ProfileRow
          id="profile-ai-convs"
          name="Conversation history"
          controlId="profile-ai-convs-btn"
          help="Your assistant conversations stored on this server for the current cluster. The 10 most recent of all clusters are kept, each for 7 days after its last use."
          meta={
            <span class="prof-val" role={convs() === null ? "status" : undefined}>
              {convCountText()}
            </span>
          }
          onFocusIn={() => props.onFocusIndex?.(allowUserKeys() ? 3 : 2)}
          control={
            <button
              ref={delBtn}
              id="profile-ai-convs-btn"
              type="button"
              class="btn btn-danger"
              aria-describedby="profile-ai-convs-help"
              disabled={deleting() || !convs() || convs()!.length === 0}
              onClick={() => {
                setDeleteErr("");
                setDeleteNote("");
                setConfirmDelete(true);
              }}
            >
              {deleting() ? "<Deleting…>" : "<Delete all my conversations>"}
            </button>
          }
        />
        <Show when={deleteNote()}>
          <div class="auth-notice" role="status">
            {deleteNote()}
          </div>
        </Show>
        <Show when={deleteErr()}>
          <div class="auth-err" role="alert">
            {deleteErr()}
          </div>
        </Show>
        <Show when={questionLogNote(info()?.questionLog)}>{(note) => <p class="acct-hint prof-ai-qlog">{note()}</p>}</Show>
      </ProfileGroup>

      <Show when={confirmDelete()}>
        <ConfirmDialog
          title="Delete all conversations"
          message={
            <p>
              Delete all {convs()?.length ?? 0} saved {convs()?.length === 1 ? "conversation" : "conversations"}? This cannot be undone.
            </p>
          }
          confirmLabel="Delete all"
          danger
          onCancel={() => setConfirmDelete(false)}
          onConfirm={() => void deleteAll()}
        />
      </Show>
    </>
  );
}
