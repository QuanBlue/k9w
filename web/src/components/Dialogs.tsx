// Confirmation dialogs for write actions: delete and kill (typed name),
// restart, scale, apply conflict, discard changes. Each is modal: the app
// leaves keys alone while one is open ([data-modal]); Esc cancels.

import { createEffect, createSignal, createUniqueId, on, onCleanup, onMount, Show, type JSX } from "solid-js";
import { closeAction } from "../dirty";
import { trapTab } from "./focusTrap";
import { DialogBox, Hints } from "./MenuBox";

const HINT_ESC = [["tab", "next"], ["esc", "cancel"]] as const;

/** noFoot: no footer of key hints, for a dialog whose own row of actions names its keys. */
export function Modal(props: { title: string; onCancel: () => void; children: JSX.Element; danger?: boolean; foot?: JSX.Element; noFoot?: boolean; class?: string }): JSX.Element {
  let el!: HTMLDivElement;
  const titleId = `modal-title-${createUniqueId()}`;
  const prev = document.activeElement as HTMLElement | null;
  onCleanup(() => queueMicrotask(() => prev?.isConnected && prev.focus({ preventScroll: true })));
  // The focus can fall out of the dialog (a step-up closed over a disabled button):
  // Esc still cancels the topmost dialog, and Tab pulls focus back in, unless another overlay is open.
  const stray = (e: KeyboardEvent) => {
    if ((e.key !== "Escape" && e.key !== "Tab") || el.contains(document.activeElement)) return;
    const modals = document.querySelectorAll("[data-modal]");
    if (modals[modals.length - 1] !== el || document.querySelector("[data-stepup]")) return;
    if (e.key === "Tab") {
      trapTab(el, e);
      return;
    }
    e.preventDefault();
    props.onCancel();
  };
  document.addEventListener("keydown", stray);
  onCleanup(() => document.removeEventListener("keydown", stray));
  return (
    <div
      ref={el}
      class="overlay menu-backdrop menu-page"
      data-modal=""
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      onMouseDown={(e) => e.target === el && (e.preventDefault(), props.onCancel())}
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          props.onCancel();
          return;
        }
        if (trapTab(el, e)) return;
        moveBetweenButtons(el, e);
      }}
    >
      <DialogBox title={props.title} titleId={titleId} class={`dialog-confirm ${props.class ?? ""}`} danger={props.danger} foot={props.noFoot ? undefined : (props.foot ?? <Hints items={HINT_ESC} />)}>
        {props.children}
      </DialogBox>
    </div>
  );
}

const PREV = new Set(["ArrowLeft", "ArrowUp", "h", "k"]);
const NEXT = new Set(["ArrowRight", "ArrowDown", "l", "j"]);

/** In a dialog, the arrow keys (and h/j/k/l) move the focus between its buttons
 * (a link drawn as one counts) while a button has it; text fields keep their own
 * arrow keys. */
export function moveBetweenButtons(root: HTMLElement, e: KeyboardEvent): void {
  const t = e.target as HTMLElement;
  if (!(t instanceof HTMLButtonElement || t.matches?.("a.btn")) || e.ctrlKey || e.metaKey || e.altKey) return;
  const step = PREV.has(e.key) ? -1 : NEXT.has(e.key) ? 1 : e.key === "Home" ? -Infinity : e.key === "End" ? Infinity : 0;
  if (!step) return;
  const btns = [...root.querySelectorAll<HTMLElement>("button, a.btn")].filter((b) => !(b as HTMLButtonElement).disabled && b.tabIndex >= 0 && b.offsetParent !== null);
  const i = btns.indexOf(t);
  if (i < 0 || btns.length < 2) return;
  e.preventDefault();
  e.stopPropagation();
  const n = btns.length;
  const j = step === -Infinity ? 0 : step === Infinity ? n - 1 : (i + step + n) % n;
  btns[j]!.focus();
}

export interface ConfirmProps {
  title: string;
  message: JSX.Element;
  confirmLabel: string;
  danger?: boolean;
  /** When set, the user must type this to enable the confirm button. */
  typeName?: string;
  /** More fields of the form, above the buttons. */
  extra?: JSX.Element;
  onConfirm: () => void;
  onCancel: () => void;
}

export function ConfirmDialog(props: ConfirmProps): JSX.Element {
  let input: HTMLInputElement | undefined;
  let ok!: HTMLButtonElement;
  let cancel!: HTMLButtonElement;
  const [typed, setTyped] = createSignal("");
  const match = () => props.typeName === undefined || typed() === props.typeName;
  onMount(() => (input ? input.focus() : props.danger ? cancel.focus() : ok.focus()));
  return (
    <Modal title={props.title} onCancel={props.onCancel} danger={props.danger} foot={<Hints items={[["tab", "next"], ["enter", props.confirmLabel.toLowerCase()], ["esc", "cancel"]]} />}>
      <form
        class="auth-form"
        onSubmit={(e) => {
          e.preventDefault();
          if (match()) props.onConfirm();
        }}
      >
        <div class="confirm-msg">{props.message}</div>
        <Show when={props.typeName !== undefined}>
          <label for="confirm-name">
            Type <span class="confirm-name">{props.typeName}</span> to confirm
          </label>
          <input
            ref={input}
            id="confirm-name"
            autocomplete="off"
            spellcheck={false}
            autocapitalize="off"
            value={typed()}
            onInput={(e) => setTyped(e.currentTarget.value)}
          />
        </Show>
        {props.extra}
        <div class="row">
          <button ref={ok} type="submit" class="btn" classList={{ "btn-danger": !!props.danger, "btn-save": !props.danger }} disabled={!match()}>
            &lt;{props.confirmLabel}&gt;
          </button>
          <button ref={cancel} type="button" class="btn btn-dim" onClick={() => props.onCancel()}>
            &lt;Cancel&gt;
          </button>
        </div>
      </form>
    </Modal>
  );
}

/** Asked when someone leaves with unsaved edits: Save (then leave), Discard (and leave) or Cancel (stay). */
export function LeaveDialog(props: { title: string; message: JSX.Element; saveLabel?: string; onSave: () => void; onDiscard: () => void; onCancel: () => void }): JSX.Element {
  let save!: HTMLButtonElement;
  onMount(() => save.focus());
  return (
    <Modal title={props.title} onCancel={props.onCancel} foot={<Hints items={[["←/→", "move"], ["enter", "choose"], ["esc", "cancel"]]} />}>
      <div class="confirm-msg">
        <p>{props.message}</p>
      </div>
      <div class="row">
        <button ref={save} type="button" class="btn btn-save" onClick={() => props.onSave()}>
          &lt;{props.saveLabel ?? "Save"}&gt;
        </button>
        <button type="button" class="btn btn-discard" onClick={() => props.onDiscard()}>
          &lt;Discard&gt;
        </button>
        <button type="button" class="btn btn-dim" onClick={() => props.onCancel()}>
          &lt;Cancel&gt;
        </button>
      </div>
    </Modal>
  );
}

/** Asked when a changed form is closed: Discard (close it) or Keep editing (back to the form). */
export function DiscardDialog(props: { onDiscard: () => void; onKeep: () => void }): JSX.Element {
  let keep!: HTMLButtonElement;
  onMount(() => keep.focus());
  return (
    <Modal title="Discard the changes?" onCancel={props.onKeep} foot={<Hints items={[["←/→", "move"], ["enter", "choose"], ["esc", "keep editing"]]} />}>
      <div class="confirm-msg">
        <p>What you entered has not been saved.</p>
      </div>
      <div class="row">
        <button type="button" class="btn btn-discard" onClick={() => props.onDiscard()}>
          &lt;Discard&gt;
        </button>
        <button ref={keep} type="button" class="btn btn-dim" onClick={() => props.onKeep()}>
          &lt;Keep editing&gt;
        </button>
      </div>
    </Modal>
  );
}

/** Guards a form dialog's close: `request` closes at once when the form is clean, else shows
 * `dialog` (render it next to the form's Modal, so it stacks on top and has the keys). Pass
 * `request` as the Modal's onCancel and the Cancel button's handler. After "Keep editing" the
 * focus goes back into the form. */
export function useDiscardGuard(dirty: () => boolean, onCancel: () => void): { request: () => void; dialog: () => JSX.Element } {
  const [asking, setAsking] = createSignal(false);
  let form: Element | null = null;
  let from: Element | null = null;
  const request = () => {
    const a = closeAction(dirty(), asking());
    if (a === "close") onCancel();
    else if (a === "ask") {
      const modals = document.querySelectorAll("[data-modal]");
      form = modals[modals.length - 1] ?? null;
      from = document.activeElement;
      setAsking(true);
    }
  };
  const keep = () => {
    setAsking(false);
    // After the confirm's own focus restore (a microtask queued when it unmounts).
    queueMicrotask(() =>
      queueMicrotask(() => {
        const target = from && from.isConnected && form?.contains(from) ? from : form?.querySelector("input:not([disabled]), textarea:not([disabled]), button:not([disabled])");
        (target as HTMLElement | null)?.focus({ preventScroll: true });
      }),
    );
  };
  const dialog = () => (
    <Show when={asking()}>
      <DiscardDialog onKeep={keep} onDiscard={onCancel} />
    </Show>
  );
  return { request, dialog };
}

const MAX_REPLICAS =2 ** 31 - 1;

export function ScaleDialog(props: { title: string; current: number | null | undefined; zeroNote?: JSX.Element; onApply: (n: number) => void; onCancel: () => void }): JSX.Element {
  let input!: HTMLInputElement;
  const [v, setV] = createSignal("");
  const [touched, setTouched] = createSignal(false);
  const value = () => (touched() ? v() : props.current != null ? String(props.current) : "");
  const valid = () => /^\d{1,10}$/.test(value()) && Number(value()) <= MAX_REPLICAS;
  onMount(() => {
    input.focus();
    input.select();
  });
  // The current count arrives after the dialog opens: select it then too, so typing replaces it
  // (unless the person has already typed).
  createEffect(
    on(
      () => props.current,
      () => {
        if (!touched() && document.activeElement === input) queueMicrotask(() => input.select());
      },
      { defer: true },
    ),
  );
  return (
    <Modal title={props.title} onCancel={props.onCancel} foot={<Hints items={[["tab", "next"], ["enter", "ok"], ["esc", "cancel"]]} />}>
      <form
        class="auth-form scale-form"
        onSubmit={(e) => {
          e.preventDefault();
          if (valid()) props.onApply(Number(value()));
        }}
      >
        {/* Like the k9s form: one row, the label and a short field holding the current count. */}
        <div class="scale-row">
          <label for="scale-replicas">Replicas:</label>
          <input
            ref={input}
            id="scale-replicas"
            class="scale-input"
            inputmode="numeric"
            autocomplete="off"
            value={value()}
            onInput={(e) => {
              // Read before setTouched: the value binding rewrites the input at once.
              setV(e.currentTarget.value.trim());
              setTouched(true);
            }}
          />
        </div>
        <Show when={valid() && Number(value()) === 0}>
          <p class="confirm-warn" role="alert">
            Scaling to 0 stops all pods of this workload.
          </p>
          {props.zeroNote}
        </Show>
        <div class="row">
          <button type="submit" class="btn btn-save" disabled={!valid()}>
            &lt;OK&gt;
          </button>
          <button type="button" class="btn btn-dim" onClick={() => props.onCancel()}>
            &lt;Cancel&gt;
          </button>
        </div>
      </form>
    </Modal>
  );
}
