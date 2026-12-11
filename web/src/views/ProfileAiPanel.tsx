// AI section of the personal profile page (Profile > AI): default model (k9w.ai.model),
// personal API keys dialog launcher, saved conversation count, and bulk deletion.
// Loaded lazily as its own chunk so ProfileView and the initial bundle stay small.

import { createEffect, createMemo, createSignal, on, onCleanup, onMount, Show, type JSX } from "solid-js";
import { deleteConversation, getAiInfo, listConversations } from "../ai/api";
import { keyNote, UNAVAILABLE } from "../ai/models";
import type { AiInfo, ConversationSummary } from "../ai/wire";
import { ApiError, errorText } from "../api";
import { ConfirmDialog } from "../components/Dialogs";
import { Banner } from "../components/Frame";
import { Select } from "../components/Select";
import type { Opt } from "../listbox";
import { onPrefsApplied, prefChanged } from "../prefsBus";
import { ProfileGroup, ProfileRow } from "./ProfileParts";

export const AI_MODEL_KEY = "k9w.ai.model";

function readSavedModel(): string {
  try {
    return typeof localStorage === "undefined" ? "" : (localStorage.getItem(AI_MODEL_KEY) ?? "");
  } catch {
    return "";
  }
}

function writeSavedModel(ref: string): void {
  try {
    if (typeof localStorage === "undefined") return;
    if (ref) localStorage.setItem(AI_MODEL_KEY, ref);
    else localStorage.removeItem(AI_MODEL_KEY);
  } catch {
    // storage disabled: keep in component state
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

export interface ProfileAiPanelProps {
  onApiKeys: () => void;
  onFlash?: (msg: string) => void;
  /** Called when at least one conversation was deleted, so the open assistant lets go of it. */
  onConversationsDeleted?: () => void;
  /** Incremented when KeysDialog closes after a change so model availability refreshes. */
  keysVersion?: () => number;
  /** Reports which inner control currently has focus (0 model, 1 keys, 2 delete all). */
  onFocusIndex?: (i: number) => void;
  /** Exposes focus handle for Tab pane cycling. */
  focusRef?: (fn: (index: number) => void) => void;
}

export default function ProfileAiPanel(props: ProfileAiPanelProps): JSX.Element {
  const [info, setInfo] = createSignal<AiInfo | null | undefined>(undefined);
  const [infoErr, setInfoErr] = createSignal("");
  const [model, setModel] = createSignal(readSavedModel());
  const [convs, setConvs] = createSignal<ConversationSummary[] | null>(null);
  const [convsErr, setConvsErr] = createSignal("");
  const [confirmDelete, setConfirmDelete] = createSignal(false);
  const [deleting, setDeleting] = createSignal(false);
  const [deleteNote, setDeleteNote] = createSignal("");
  const [deleteErr, setDeleteErr] = createSignal("");

  let modelBtn: HTMLButtonElement | undefined;
  let keysBtn!: HTMLButtonElement;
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

  onMount(() => {
    props.focusRef?.((i) => {
      if (document.querySelector("[data-modal]")) return;
      const target = i === 0 ? modelBtn : i === 1 ? keysBtn : delBtn;
      target?.scrollIntoView?.({ block: "nearest" });
      target?.focus?.({ preventScroll: true });
    });
    onCleanup(onPrefsApplied(() => setModel(readSavedModel())));
    void loadInfo();
    void loadConvs();
  });

  createEffect(
    on(
      () => props.keysVersion?.(),
      () => void loadInfo(),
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
    writeSavedModel(ref);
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
        setDeleteErr(msg);
        if (res.deleted > 0) setDeleteNote(`Deleted ${res.deleted} before stopping.`);
      } else {
        const msg =
          res.deleted > 0
            ? `Deleted ${res.deleted} saved ${res.deleted === 1 ? "conversation" : "conversations"}.`
            : "All saved conversations were already gone.";
        setDeleteNote(msg);
        props.onFlash?.(msg);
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
      <ProfileGroup id="profile-ai-model-group" title="Assistant model">
        <Show when={infoErr()}>
          <Banner level="err">Cannot load available models: {infoErr()}</Banner>
        </Show>
        <ProfileRow
          id="profile-ai-model"
          name="Default model"
          help="Model selected when you open a new assistant conversation. Changes apply immediately."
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
              buttonRef={(el) => (modelBtn = el)}
              value={model()}
              options={modelOptions()}
              disabled={info() === undefined && !infoErr()}
              onChange={pickModel}
            />
          }
        />
      </ProfileGroup>

      <ProfileGroup id="profile-ai-keys-group" title="API keys">
        <ProfileRow
          id="profile-ai-keys"
          name="Personal API keys"
          help="Use your own provider API keys for assistant questions instead of the shared key. Keys are stored encrypted on the server and never shown again."
          onFocusIn={() => props.onFocusIndex?.(1)}
          control={
            <button ref={keysBtn} type="button" class="btn" onClick={() => props.onApiKeys()}>
              &lt;Manage API keys&gt;
            </button>
          }
        />
      </ProfileGroup>

      <ProfileGroup id="profile-ai-convs-group" title="Saved conversations">
        <Show when={convsErr()}>
          <Banner level="err">Cannot load saved conversations: {convsErr()}</Banner>
        </Show>
        <ProfileRow
          id="profile-ai-convs"
          name="Conversation history"
          help="Your assistant conversations stored on this server for the current cluster."
          meta={
            <span class="prof-val" role={convs() === null ? "status" : undefined}>
              {convCountText()}
            </span>
          }
          onFocusIn={() => props.onFocusIndex?.(2)}
          control={
            <button
              ref={delBtn}
              type="button"
              class="btn btn-danger"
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
