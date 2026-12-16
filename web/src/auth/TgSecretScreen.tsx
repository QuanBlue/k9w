// One-time Secret view behind a Telegram private-chat link (#tgsecret=<token>,
// ADR 0021 item 5). Never auto-redeems on load (protects against link previews),
// never creates a session, and clears every Secret value from state and the DOM
// after 60 seconds, on Hide, or when the page is hidden.

import { createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ApiError, errorText, redeemTelegramSecret, type TelegramSecretPayload } from "../api";
import { decodeValue } from "../writes";
import { AuthBox, ErrLine, useRateLimit } from "./AuthScreens";
import "./tgsecret.css";

export const VIEW_SECONDS = 60;

interface Entry {
  key: string;
  value: string;
}

export interface TgSecretScreenProps {
  token: string;
  onDone: () => void;
}

export default function TgSecretScreen(props: TgSecretScreenProps): JSX.Element {
  let token: string | null = props.token;
  let showBtn: HTMLButtonElement | undefined;
  let hideBtn: HTMLButtonElement | undefined;
  let timer: ReturnType<typeof setInterval> | undefined;
  let gone = false;

  const [phase, setPhase] = createSignal<"ready" | "loading" | "shown" | "hidden" | "error">("ready");
  const [meta, setMeta] = createSignal<Pick<TelegramSecretPayload, "cluster" | "namespace" | "name" | "type"> | null>(null);
  const [entries, setEntries] = createSignal<Entry[]>([]);
  const [left, setLeft] = createSignal(VIEW_SECONDS);
  const [copied, setCopied] = createSignal<string | null>(null);
  const [hiddenMsg, setHiddenMsg] = createSignal("");
  const [err, setErr] = createSignal<string | null>(null);
  const rl = useRateLimit();

  function stopTimer() {
    if (timer !== undefined) {
      clearInterval(timer);
      timer = undefined;
    }
  }

  function clearSecret(reason: string) {
    stopTimer();
    token = null;
    setMeta(null);
    setEntries([]);
    setCopied(null);
    setHiddenMsg(reason);
    setPhase("hidden");
  }

  async function reveal() {
    const t = token;
    if (!t || phase() === "loading" || rl.wait() > 0) return;
    token = null;
    setErr(null);
    setPhase("loading");
    try {
      const res = await redeemTelegramSecret(t);
      // The page was left or hidden while the answer was on its way: show nothing.
      if (gone) return;
      if (document.hidden) {
        clearSecret("Hidden because this tab moved to the background. Request a new link from the bot in your chat app to view it again.");
        return;
      }
      const keys = Object.keys(res.data ?? {}).sort();
      setMeta({ cluster: res.cluster, namespace: res.namespace, name: res.name, type: res.type });
      setEntries(keys.map((key) => ({ key, value: decodeValue(res.data[key] ?? "") })));
      setLeft(VIEW_SECONDS);
      setPhase("shown");
      timer = setInterval(() => {
        const next = left() - 1;
        if (next <= 0) {
          clearSecret("Hidden after 60 seconds. Request a new link from the bot in your chat app to view it again.");
        } else {
          setLeft(next);
        }
      }, 1000);
      queueMicrotask(() => hideBtn?.focus());
    } catch (ex) {
      rl.note(ex);
      setErr(ex instanceof ApiError ? ex.message : errorText(ex));
      setPhase("error");
    }
  }

  async function copyKey(key: string, value: string) {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(key);
    } catch {
      setCopied(null);
    }
  }

  const onVis = () => {
    if (document.hidden && phase() === "shown") {
      clearSecret("Hidden because this tab moved to the background. Request a new link from the bot in your chat app to view it again.");
    }
  };
  const onPageHide = () => {
    if (phase() === "shown") {
      clearSecret("Hidden because the page closed.");
    }
  };
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.key === "Escape" && phase() === "shown") {
      e.preventDefault();
      clearSecret("Secret hidden. Request a new link from the bot in your chat app to view it again.");
    }
  };

  onMount(() => {
    showBtn?.focus();
    document.addEventListener("visibilitychange", onVis);
    window.addEventListener("pagehide", onPageHide);
    document.addEventListener("keydown", onKeyDown);
  });

  onCleanup(() => {
    gone = true;
    stopTimer();
    token = null;
    setMeta(null);
    setEntries([]);
    setCopied(null);
    document.removeEventListener("visibilitychange", onVis);
    window.removeEventListener("pagehide", onPageHide);
    document.removeEventListener("keydown", onKeyDown);
  });

  return (
    <AuthBox
      title="One-time Secret"
      wide
      keys={
        <Show
          when={phase() === "shown"}
          fallback={
            <span>
              <kbd>&lt;enter&gt;</kbd> show Secret
            </span>
          }
        >
          <span>
            <kbd>&lt;esc&gt;</kbd> hide Secret
          </span>
        </Show>
      }
    >
      <Show when={phase() === "ready"}>
        <div class="auth-form">
          <p class="auth-help">
            This one-time Secret link opens without signing you into k9w. Press <b>Show Secret</b> to reveal its values for 60 seconds; they are
            cleared when the timer ends, when you press Hide, or when you switch away from this tab.
          </p>
          <div class="tgsec-actions">
            <button ref={showBtn} type="button" class="btn btn-primary" disabled={rl.wait() > 0} onClick={() => void reveal()}>
              &lt;Show Secret&gt;
            </button>
            <button type="button" class="btn btn-dim" onClick={() => props.onDone()}>
              &lt;Go to k9w&gt;
            </button>
          </div>
        </div>
      </Show>

      <Show when={phase() === "loading"}>
        <div class="auth-form">
          <p class="auth-help" role="status">
            Loading Secret…
          </p>
        </div>
      </Show>

      <Show when={phase() === "shown" && meta()}>
        {(m) => (
          <div class="auth-form">
            <div class="tgsec-meta">
              <span>
                Cluster: <b>{m().cluster}</b>
              </span>
              <span>
                Secret: <b>{m().namespace}/{m().name}</b>
              </span>
              <Show when={m().type}>
                <span>
                  Type: <b>{m().type}</b>
                </span>
              </Show>
            </div>
            <p class="tgsec-timer" role="status" aria-live="polite">
              Hiding in {left()} s
            </p>
            <Show
              when={entries().length > 0}
              fallback={<p class="auth-help">This Secret has no data keys.</p>}
            >
              <div class="tgsec-list">
                <For each={entries()}>
                  {(entry) => (
                    // One line a key: key, value (wrapped when long), copy button.
                    <div class="tgsec-item" data-secret-key={entry.key}>
                      <span class="tgsec-key">{entry.key}</span>
                      <pre class="tgsec-val">{entry.value}</pre>
                      <button type="button" class="btn" onClick={() => void copyKey(entry.key, entry.value)}>
                        {copied() === entry.key ? "<Copied>" : "<Copy>"}
                      </button>
                    </div>
                  )}
                </For>
              </div>
            </Show>
            <div class="tgsec-actions">
              <button
                ref={hideBtn}
                type="button"
                class="btn btn-primary"
                onClick={() => clearSecret("Secret hidden. Request a new link from the bot in your chat app to view it again.")}
              >
                &lt;Hide&gt;
              </button>
            </div>
          </div>
        )}
      </Show>

      <Show when={phase() === "hidden"}>
        <div class="auth-form">
          <p class="auth-help" role="status">
            {hiddenMsg()}
          </p>
          <div class="tgsec-actions">
            <button type="button" class="btn" onClick={() => props.onDone()}>
              &lt;Go to k9w&gt;
            </button>
          </div>
        </div>
      </Show>

      <Show when={phase() === "error"}>
        <div class="auth-form">
          <ErrLine text={err()} limit={rl.text()} />
          <div class="tgsec-actions">
            <button type="button" class="btn" onClick={() => props.onDone()}>
              &lt;Go to k9w&gt;
            </button>
          </div>
        </div>
      </Show>
    </AuthBox>
  );
}
