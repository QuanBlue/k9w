// Port forwarding (k9s shift-f): the dialog picks a port of a pod or Service,
// asks the server for a forward and shows its link. Its own chunk.

import { createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ApiError, createPortForward, getObjectJson, objectPath, type PortForward } from "../api";
import { withStepUp } from "../auth/stepup";
import type { PodLike } from "../containers";
import { parsePort, podPorts, rememberLink, safeLink, servicePorts, tunnelCommand, type PortChoice, type ServiceLike } from "../portforward";
import { writeErrorText } from "../writes";
import { Modal } from "./Dialogs";
import { Hints } from "./MenuBox";
import "./portforward.css";

export interface ForwardTarget {
  kind: "pod" | "service";
  ns: string;
  name: string;
  /** Offer this container's ports only (the containers view). */
  container?: string;
}

export const FORWARD_NOTE =
  "Anyone who has this link can use the forward until it ends: when you stop it (:pf), after 15 minutes without traffic, or when you sign out or verify a new two-factor code.";

const FORM_HINTS = [["tab", "next"], ["enter", "ok"], ["esc", "cancel"]] as const;
const LINK_HINTS = [["←/→", "move"], ["enter", "choose"], ["esc", "close"]] as const;

/** Why a forward was not made. */
function failure(e: unknown): string {
  // These answers say it all; the general text would blame Kubernetes.
  if (e instanceof ApiError && (e.code === "namespace_protected" || e.code === "too_many_port_forwards")) return e.message;
  return writeErrorText("port forward", e);
}

/** Where the k9w program is downloaded: k9w port-forward runs on the user's computer. */
const DOWNLOAD_URL = "https://github.com/QuanBlue/k9w/releases";

/** The link of a forward: open it in a new tab, or copy it. */
function LinkBody(props: { forward: PortForward; url: string; onClose: () => void }): JSX.Element {
  let open: HTMLAnchorElement | undefined;
  let close!: HTMLButtonElement;
  let field!: HTMLInputElement;
  let command: HTMLInputElement | undefined;
  const tcp = () => !!props.forward.tcp;
  const [copied, setCopied] = createSignal("");
  const where = () => `${props.forward.namespace}/${props.forward.pod}, port ${props.forward.port}`;
  onMount(() => (open ?? close).focus());
  async function copy(text = props.url, from: HTMLInputElement = field) {
    try {
      await navigator.clipboard.writeText(text);
      setCopied("Copied to the clipboard.");
    } catch {
      // No clipboard API (plain http on another host): select it and try the old way.
      from.focus();
      from.select();
      setCopied(document.execCommand("copy") ? "Copied to the clipboard." : "Press ctrl-c to copy the selected text.");
    }
  }
  return (
    <div class="pf-link">
      <div class="confirm-msg">
        <p>Forwarding to {where()}.</p>
        <Show when={tcp()}>
          <p class="pf-note">
            1. Run this on your computer (it needs the k9w program,{" "}
            <a href={DOWNLOAD_URL} target="_blank" rel="noopener noreferrer">
              download
            </a>
            ):
          </p>
          <input ref={command} class="pf-url" readonly aria-label="Port forward command" value={tunnelCommand(props.forward.port)} onFocus={(e) => e.currentTarget.select()} />
          <p class="pf-note">2. When it asks, paste this link:</p>
        </Show>
        <input ref={field} class="pf-url" readonly aria-label="Port forward link" value={props.url} onFocus={(e) => e.currentTarget.select()} />
        <p class="confirm-warn">{FORWARD_NOTE}</p>
        <p class="pf-note">
          {tcp()
            ? "The command listens on 127.0.0.1 only: connect your client there. Any program on your computer can use that port."
            : "The page runs in a sandbox: it cannot keep cookies or local storage, so an application with its own login usually does not work."}
        </p>
        <p class="pf-note" role="status">
          {copied()}
        </p>
      </div>
      <div class="row">
        <Show when={tcp()}>
          <button type="button" class="btn" onClick={() => void copy(tunnelCommand(props.forward.port), command)}>
            &lt;Copy command&gt;
          </button>
        </Show>
        <Show when={!tcp() && safeLink(props.url)}>
          <a ref={open} class="btn" href={props.url} target="_blank" rel="noopener noreferrer">
            &lt;Open&gt;
          </a>
        </Show>
        <button type="button" class="btn" onClick={() => void copy()}>
          {tcp() ? "<Copy link>" : "<Copy>"}
        </button>
        <button ref={close} type="button" class="btn btn-dim" onClick={() => props.onClose()}>
          &lt;Close&gt;
        </button>
      </div>
    </div>
  );
}

/** The link of a forward made earlier in this tab (Enter in :pf). */
export function LinkDialog(props: { forward: PortForward; url: string; onClose: () => void }): JSX.Element {
  return (
    <Modal title="Port forward link" class="pf-dialog" onCancel={props.onClose} foot={<Hints items={LINK_HINTS} />}>
      <LinkBody forward={props.forward} url={props.url} onClose={props.onClose} />
    </Modal>
  );
}

export default function PortForwardDialog(props: { target: ForwardTarget; onClose: () => void }): JSX.Element {
  const t = props.target; // fixed for the life of the dialog
  const pod = t.kind === "pod";
  const [choices, setChoices] = createSignal<PortChoice[] | null>(null);
  const [typed, setTyped] = createSignal<string | null>(null);
  const [picked, setPicked] = createSignal(0);
  const value = () => typed() ?? String(choices()?.[0]?.port ?? "");
  /** The listed port that matches the field, or -1 for one typed by hand. */
  const listed = () => {
    const list = choices() ?? [];
    return String(list[picked()]?.port) === value() ? picked() : list.findIndex((c) => String(c.port) === value());
  };
  const [busy, setBusy] = createSignal(false);
  const [tcp, setTcp] = createSignal(false);
  const [error, setError] = createSignal("");
  const [made, setMade] = createSignal<PortForward | null>(null);
  let alive = true;
  onCleanup(() => (alive = false));
  let input!: HTMLInputElement;

  onMount(() => {
    input.focus();
    const res = { group: "", version: "v1", resource: pod ? "pods" : "services" };
    getObjectJson(objectPath(res, t.ns, t.name)).then(
      ({ object }) => {
        if (!alive) return;
        setChoices(pod ? podPorts(object as PodLike, t.container) : servicePorts(object as ServiceLike));
        // So that typing replaces the port that was filled in.
        if (typed() === null && document.activeElement === input) queueMicrotask(() => input.select());
      },
      // A port can still be typed.
      () => alive && setChoices([]),
    );
  });

  async function submit(e: Event) {
    e.preventDefault();
    const port = parsePort(value());
    if (port === null || busy()) return;
    setBusy(true);
    setError("");
    try {
      const f = await withStepUp(() => createPortForward({ namespace: t.ns, ...(pod ? { pod: t.name } : { service: t.name }), port, ...(tcp() ? { tcp: true } : {}) }));
      if (f.url) rememberLink(f.id, f.url);
      if (alive) setMade(f);
    } catch (err) {
      if (alive) setError(failure(err));
    } finally {
      if (alive) setBusy(false);
    }
  }

  return (
    <Modal
      title={made() ? "Port forward started" : `Port forward ${t.kind} ${t.ns}/${t.name}`}
      class="pf-dialog"
      onCancel={props.onClose}
      foot={<Hints items={made() ? LINK_HINTS : FORM_HINTS} />}
    >
      <Show
        when={made()}
        fallback={
          <form class="auth-form pf-form" onSubmit={(e) => void submit(e)}>
            <div class="pf-fields">
              <label for="pf-choice">{pod ? "Declared ports:" : "Service ports:"}</label>
              <Show
                when={(choices()?.length ?? 0) > 0}
                fallback={<span class="pf-note">{choices() === null ? "reading…" : "none declared: type a port"}</span>}
              >
                <select
                  id="pf-choice"
                  onChange={(e) => {
                    const i = Number(e.currentTarget.value);
                    const c = choices()?.[i];
                    if (!c) return;
                    setPicked(i);
                    setTyped(String(c.port));
                  }}
                >
                  <For each={choices()}>
                    {(c, i) => (
                      <option value={i()} selected={listed() === i()}>
                        {c.label}
                      </option>
                    )}
                  </For>
                  <Show when={listed() < 0}>
                    <option value="-1" selected>
                      another port
                    </option>
                  </Show>
                </select>
              </Show>
              <label for="pf-port">{pod ? "Container port:" : "Port:"}</label>
              <input
                ref={input}
                id="pf-port"
                class="scale-input"
                inputmode="numeric"
                autocomplete="off"
                value={value()}
                onInput={(e) => setTyped(e.currentTarget.value.trim())}
              />
              <label for="pf-type">Type:</label>
              <select id="pf-type" onChange={(e) => setTcp(e.currentTarget.value === "tcp")}>
                <option value="http">HTTP (open in the browser)</option>
                <option value="tcp">TCP (k9w command line)</option>
              </select>
            </div>
            <Show when={error()}>
              <p class="pf-error" role="alert">
                {error()}
              </p>
            </Show>
            <div class="row">
              <button type="submit" class="btn" disabled={busy() || parsePort(value()) === null}>
                {busy() ? "Starting…" : "<OK>"}
              </button>
              <button type="button" class="btn btn-dim" onClick={() => props.onClose()}>
                &lt;Cancel&gt;
              </button>
            </div>
          </form>
        }
      >
        {(f) => <LinkBody forward={f()} url={f().url ?? ""} onClose={props.onClose} />}
      </Show>
    </Modal>
  );
}
