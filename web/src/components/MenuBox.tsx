// The one design of every pop-up list and menu: a backdrop that dims what is behind, a framed
// box centred on it with the title in the top border (like a Frame), a scrolling body, and the
// key hints in a footer under a rule. Escape and a click on the backdrop are the caller's
// onClose; the keys of the list itself stay with the caller. Every pop-up of the app is one of
// these (MenuBox for lists, DialogBox for forms and documents): one dim, one frame, one close.

import { For, Show, type JSX } from "solid-js";
import { trapTab } from "./focusTrap";
import "./menu.css";

/** One key hint of a footer: "<j/k> move". */
export function Hint(props: { k: string; children: JSX.Element }): JSX.Element {
  return (
    <span class="menu-hint">
      <b>&lt;{props.k}&gt;</b> {props.children}
    </span>
  );
}

/** Footer hints from [key, what] pairs. */
export function Hints(props: { items: readonly (readonly [string, string])[] }): JSX.Element {
  return <For each={props.items}>{(h) => <Hint k={h[0]}>{h[1]}</Hint>}</For>;
}

/**
 * The box of an action dialog (confirm, scale, step-up...): the same frame as a menu, its title in
 * the top border, the content in a scrolling body, key hints in a footer. The caller keeps its own
 * backdrop element (role, data-modal, keys) and gives it the classes "overlay menu-backdrop menu-page".
 */
export function DialogBox(props: { title: string; titleId: string; class?: string; danger?: boolean; foot?: JSX.Element; children: JSX.Element }): JSX.Element {
  return (
    <div class={`dialog menu-dialog ${props.class ?? ""}`} classList={{ "dialog-danger": !!props.danger }}>
      <div class="menu-title dialog-title" id={props.titleId}>
        <span class="mt-name">{props.title}</span>
      </div>
      <div class="menu-dialog-body">{props.children}</div>
      <Show when={props.foot}>
        <div class="menu-foot dialog-foot">{props.foot}</div>
      </Show>
    </div>
  );
}

export interface MenuBoxProps {
  title: string;
  /** The number of rows: "Models(2)". */
  count?: number | string;
  titleId?: string;
  /** Dialog semantics for the backdrop (a modal menu; the pane menus leave the role to their list). */
  modal?: boolean;
  /** The backdrop is `.overlay` too, so the keys of the app leave the menu alone. */
  overlay?: boolean;
  /** Extra class of the box, e.g. its width variable. */
  class?: string;
  foot?: JSX.Element;
  /** Escape or a click on the backdrop. */
  onClose: () => void;
  children: JSX.Element;
}

export function MenuBox(props: MenuBoxProps): JSX.Element {
  let el!: HTMLDivElement;
  return (
    <div
      ref={el}
      class="menu-backdrop menu-page"
      classList={{ overlay: !!props.overlay }}
      role={props.modal ? "dialog" : undefined}
      aria-modal={props.modal ? "true" : undefined}
      aria-labelledby={props.modal ? props.titleId : undefined}
      data-menu=""
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) {
          e.preventDefault();
          props.onClose();
        }
      }}
      onKeyDown={(e) => {
        if (props.modal) trapTab(el, e);
      }}
    >
      <div class={`menu-box ${props.class ?? ""}`}>
        <div class="menu-title dialog-title" id={props.titleId}>
          <span class="mt-name">{props.title}</span>
          <Show when={props.count !== undefined}>
            (<span class="mt-count">{props.count}</span>)
          </Show>
        </div>
        <div class="menu-body">{props.children}</div>
        <Show when={props.foot}>
          <div class="menu-foot dialog-foot">{props.foot}</div>
        </Show>
      </div>
    </div>
  );
}
