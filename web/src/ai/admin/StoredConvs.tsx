// The stored conversations of each account, in the AI page of the admin console: how many
// and how big, and a delete. An administrator never sees what a conversation says
// (docs/decisions/0014-central-conversations.md).

import { createSignal, For, onMount, Show, type JSX } from "solid-js";
import { ApiError } from "../../api";
import { ConfirmDialog } from "../../components/Dialogs";
import { useEnv } from "../../views/env";
import { deleteStoredConversations, getStoredConversations, type StoredConversationsView } from "../adminApi";

/** 1536 -> "1.5 KiB". */
export function humanBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`;
  return `${(n / 1024 / 1024).toFixed(1)} MiB`;
}

/** Where the conversations are kept, in words. */
export function storeNote(store: string): string {
  switch (store) {
    case "secret":
      return "Kept in the Secrets k9w-conv-0 to k9w-conv-15, encrypted with conv-key of k9w-keys; any replica continues a conversation.";
    case "file":
      return "Kept in the conversations directory next to the users file, encrypted.";
    case "memory":
      return "Kept in this process only (dev mode): a restart drops them.";
  }
  return "The assistant is off.";
}

export function StoredConvs(props: { disabled?: boolean }): JSX.Element {
  const env = useEnv();
  const [view, setView] = createSignal<StoredConversationsView | null>(null);
  const [error, setError] = createSignal("");
  const [ask, setAsk] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);

  async function load() {
    try {
      setView(await getStoredConversations());
      setError("");
    } catch (e) {
      setError(e instanceof ApiError ? e.message : "the stored conversations cannot be read");
    }
  }
  onMount(() => void load());

  async function confirm() {
    const user = ask();
    setAsk(null);
    if (!user) return;
    setBusy(true);
    try {
      await deleteStoredConversations(user);
      env.flash(`conversations of ${user} deleted`, "ok");
    } catch (e) {
      env.flash(e instanceof ApiError ? e.message : "not deleted", "err");
    } finally {
      setBusy(false);
      await load();
    }
  }

  return (
    <section class="set-group aia-section aia-convs-sec" aria-label="Stored conversations">
      <h3 class="set-group-title">Stored conversations</h3>
      <Show when={error()}>
        <p class="auth-err" role="alert">
          {error()}
        </p>
      </Show>
      <Show when={view()}>
        {(v) => (
          <>
            <Show when={v().users.length > 0} fallback={<p class="aia-dim aia-note">No stored conversations.</p>}>
              <table class="aia-usage aia-convs">
                <thead>
                  <tr>
                    <th>USER</th>
                    <th>CONVERSATIONS</th>
                    <th>SIZE</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  <For each={v().users}>
                    {(u) => (
                      <tr>
                        <td>{u.user}</td>
                        <td>{u.count}</td>
                        <td>{humanBytes(u.bytes)}</td>
                        <td>
                          <button
                            type="button"
                            class="tool set-ico set-ico-danger aia-convs-del"
                            disabled={props.disabled || busy()}
                            aria-label={`Delete conversations of ${u.user}`}
                            title={`Delete the conversations of ${u.user}`}
                            onClick={() => setAsk(u.user)}
                          >
                            ×
                          </button>
                        </td>
                      </tr>
                    )}
                  </For>
                </tbody>
              </table>
            </Show>
            <p class="aia-dim aia-note">
              {storeNote(v().store)} Only the owner can read a conversation. They are deleted after 7 days without use, beyond 10 per account, and when an account is deleted, disabled, has its
              second factors reset or signs out everywhere.
            </p>
          </>
        )}
      </Show>
      <Show when={ask()} keyed>
        {(user) => (
          <ConfirmDialog
            title="Delete stored conversations"
            confirmLabel="Delete"
            danger
            message={
              <p>
                Delete every stored assistant conversation of <b>{user}</b>? They cannot be read or continued afterwards. This cannot be undone.
              </p>
            }
            onConfirm={() => void confirm()}
            onCancel={() => setAsk(null)}
          />
        )}
      </Show>
    </section>
  );
}
