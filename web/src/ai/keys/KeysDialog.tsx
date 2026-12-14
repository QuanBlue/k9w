// "My API keys" (:aikeys, or <a> in the model list): the providers of the assistant, and
// for those that allow it, the person's own key. A key is typed into a password input,
// sent once and wiped from the input when the request ends; the dialog never shows it again
// and keeps no copy. Esc closes.

import { createSignal, For, onMount, Show, type JSX } from "solid-js";
import { Modal } from "../../components/Dialogs";
import { deleteUserKey, getUserKeys, putUserKey, type UserKeyProvider } from "../adminApi";
import { aiErrorText } from "../admin/form";
import type { FlashLevel } from "../../views/env";
import { sendKey } from "../keyinput";
import { anyUserKeys, keyRows, type KeyRow } from "./rows";
import "./keys.css";

export interface KeysDialogProps {
  /** changed: a key was set or deleted, so the model list should be read again. */
  onClose: (changed: boolean) => void;
  /** The toast: results of the key calls go there. Without it they show in the provider's row. */
  onFlash?: (text: string, level?: FlashLevel) => void;
}

export default function KeysDialog(props: KeysDialogProps): JSX.Element {
  const [list, setList] = createSignal<UserKeyProvider[] | null>(null);
  const [loadErr, setLoadErr] = createSignal("");
  const [busy, setBusy] = createSignal("");
  const [msgs, setMsgs] = createSignal<Record<string, { text: string; bad: boolean }>>({});
  const [editingKeys, setEditingKeys] = createSignal<Record<string, boolean>>({});
  let changed = false;
  let root!: HTMLDivElement;

  const say = (id: string, text: string, bad = false) => setMsgs((m) => ({ ...m, [id]: { text, bad } }));
  /** The one-shot result of a key call: the toast, or the provider's row without one. */
  function result(r: KeyRow, text: string, level: FlashLevel) {
    if (props.onFlash) props.onFlash(`${r.label}: ${text}`, level);
    else say(r.id, text, level === "err" || level === "warn");
  }

  async function load() {
    try {
      setList(await getUserKeys());
      setLoadErr("");
    } catch (e) {
      setLoadErr(aiErrorText(e));
    }
  }
  /** The rows are drawn again after a change: the focus goes back to the provider's input (or the dialog), so Esc still closes it. */
  const refocus = (id?: string) =>
    queueMicrotask(() =>
      (root.querySelector<HTMLElement>(id ? `[data-provider="${id}"] .aikeys-input, [data-provider="${id}"] .aikeys-edit` : ".aikeys-input, .aikeys-edit") ?? root).focus(),
    );
  onMount(async () => {
    await load();
    refocus();
  });

  async function save(r: KeyRow, input: HTMLInputElement) {
    if (busy()) return;
    setBusy(r.id);
    say(r.id, "");
    try {
      const out = await sendKey(input, (key) => putUserKey(r.id, key));
      if (out.problem) return result(r, out.problem, "warn");
      changed = true;
      setEditingKeys((m) => ({ ...m, [r.id]: false }));
      result(r, "key saved", "ok");
      await load();
      refocus(r.id);
    } catch (e) {
      result(r, aiErrorText(e), "err");
    } finally {
      setBusy("");
    }
  }

  async function remove(r: KeyRow) {
    if (busy()) return;
    setBusy(r.id);
    say(r.id, "");
    try {
      await deleteUserKey(r.id);
      changed = true;
      setEditingKeys((m) => ({ ...m, [r.id]: false }));
      result(r, "key deleted", "ok");
      await load();
      refocus(r.id);
    } catch (e) {
      result(r, aiErrorText(e), "err");
    } finally {
      setBusy("");
    }
  }

  return (
    <Modal title="My API keys" onCancel={() => props.onClose(changed)}>
      <div ref={root} class="aikeys auth-form acct-form" tabindex="-1">
        <p class="acct-hint">
          Your own key is used for your questions instead of the shared one, and counts against your own limits. It is stored encrypted on the server and never shown again.
        </p>
        <Show when={loadErr()}>
          <div class="auth-err" role="alert">
            {loadErr()}
          </div>
        </Show>
        <Show when={!list() && !loadErr()}>
          <p class="acct-hint" role="status">
            Loading…
          </p>
        </Show>
        <Show when={list()}>
          {(ps) => (
            <>
              <Show when={!anyUserKeys(ps())}>
                <p class="acct-hint aikeys-none">No provider on this server lets you add your own key: the shared keys are used.</p>
              </Show>
              <For each={keyRows(ps())}>
                {(r) => {
                  let input: HTMLInputElement | undefined;
                  const msg = () => msgs()[r.id];
                  const editing = () => !r.hasOwn || !!editingKeys()[r.id];
                  return (
                    <form
                      class="aikeys-row"
                      classList={{ "aikeys-muted": !r.canSet, "aikeys-own": r.hasOwn }}
                      data-provider={r.id}
                      onSubmit={(e) => {
                        e.preventDefault();
                        if (r.canSet && input) void save(r, input);
                      }}
                    >
                      <span class="aikeys-name">{r.label}</span>
                      <span class="aikeys-id">{r.id}</span>
                      <span class="aikeys-state">{r.state}</span>
                      <Show when={r.canSet}>
                        <Show
                          when={editing()}
                          fallback={
                            <>
                              <span class="sec-masked aikeys-masked" aria-label={`API key for ${r.label} is set`}>
                                ••••••••••••
                              </span>
                              <span class="aikeys-btns">
                                <button type="button" class="btn aikeys-edit" disabled={busy() !== ""} onClick={() => setEditingKeys((m) => ({ ...m, [r.id]: true }))}>
                                  &lt;Edit&gt;
                                </button>
                                <button type="button" class="btn btn-danger aikeys-delete" disabled={busy() !== ""} onClick={() => void remove(r)}>
                                  &lt;Delete&gt;
                                </button>
                              </span>
                            </>
                          }
                        >
                          <label class="sr-only" for={`aikey-${r.id}`}>
                            API key for {r.label}
                          </label>
                          <input
                            ref={input}
                            id={`aikey-${r.id}`}
                            class="aikeys-input"
                            type="password"
                            autocomplete="off"
                            autocapitalize="off"
                            spellcheck={false}
                            maxlength="600"
                            placeholder={r.hasOwn ? "new key (replaces yours)" : "paste your key"}
                            disabled={busy() !== ""}
                          />
                          <span class="aikeys-btns">
                            <button type="submit" class="btn aikeys-set" disabled={busy() !== ""}>
                              &lt;{r.action}&gt;
                            </button>
                            <Show when={r.hasOwn}>
                              <button type="button" class="btn btn-dim aikeys-cancel" disabled={busy() !== ""} onClick={() => setEditingKeys((m) => ({ ...m, [r.id]: false }))}>
                                &lt;Cancel&gt;
                              </button>
                              <button type="button" class="btn btn-danger aikeys-delete" disabled={busy() !== ""} onClick={() => void remove(r)}>
                                &lt;Delete&gt;
                              </button>
                            </Show>
                          </span>
                        </Show>
                      </Show>
                      <Show when={msg()?.text}>
                        <span class="aikeys-msg" classList={{ "aikeys-bad": msg()!.bad }} role={msg()!.bad ? "alert" : "status"}>
                          {msg()!.text}
                        </span>
                      </Show>
                    </form>
                  );
                }}
              </For>
            </>
          )}
        </Show>
        <div class="row">
          <button type="button" class="btn btn-dim" onClick={() => props.onClose(changed)}>
            &lt;Close&gt;
          </button>
        </div>
      </div>
    </Modal>
  );
}
