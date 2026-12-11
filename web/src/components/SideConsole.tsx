// Shared two-pane sidebar + framed content shell used by the Admin console (:admin) and
// the personal Profile page (:profile). 1-9 jump to a section, Tab cycles sidebar <-> content
// (and any inner panes declared by the active section), j/k move in the sidebar, Esc goes back.

import { createEffect, createSignal, For, type JSX } from "solid-js";
import type { Action, Binding, KeyCtx } from "../keys";
import type { Route } from "../router";
import { EnvCtx, useEnv, type Env, type ViewHandle } from "../views/env";
import type { Hint } from "./Header";
import { Splitter } from "./Splitter";

export interface SideSection<Id extends string = string> {
  readonly id: Id;
  readonly title: string;
}

export interface SideConsoleProps<Id extends string> {
  title: string;
  ariaLabel: string;
  sideId: string;
  storeKey: string;
  sections: () => readonly SideSection<Id>[];
  section: () => Id;
  routeOf: (id: Id) => Route;
  step: (from: Id, delta: number, list: readonly SideSection<Id>[]) => Id;
  sectionAction: Action;
  focusAction: Action;
  ctx: KeyCtx;
  sideCtx: KeyCtx;
  contentSelector: string;
  onExtraAct?: (b: Binding, e: KeyboardEvent) => boolean;
  beforeMain?: JSX.Element;
  afterMain?: JSX.Element;
  children: JSX.Element;
}

type Focus = "side" | "content";

export function SideConsole<Id extends string>(props: SideConsoleProps<Id>): JSX.Element {
  const env = useEnv();
  const [focus, setFocus] = createSignal<Focus>("content");
  const [child, setChild] = createSignal<ViewHandle | null>(null);
  let side!: HTMLUListElement;
  // Sections talk to this env: the same, except their ViewHandle comes here.
  const inner = Object.create(env, { setView: { value: (h: ViewHandle | null) => setChild(h) } }) as Env;

  // Not while a dialog is open: it owns the keyboard.
  const focusSide = () => queueMicrotask(() => !document.querySelector("[data-modal]") && side?.focus({ preventScroll: true }));
  const focusContent = () => queueMicrotask(() => document.querySelector<HTMLElement>(props.contentSelector)?.focus({ preventScroll: true }));

  function go(id: Id) {
    if (id !== props.section()) env.router.navigate(props.routeOf(id), { replace: true });
    // The section takes the focus when it opens; from the sidebar it stays in the sidebar.
    if (focus() === "side") focusSide();
  }

  function stepFocus(shift: boolean) {
    const cp = child()?.panes;
    if (!cp) return focus() === "side" ? focusContent() : focusSide();
    const total = 1 + cp.count;
    const cur = focus() === "side" ? 0 : 1 + cp.current();
    const next = (cur + (shift ? -1 : 1) + total) % total;
    if (next === 0) focusSide();
    else cp.go(next - 1);
  }

  function act(b: Binding, e: KeyboardEvent) {
    const list = props.sections();
    if (b.action === props.sectionAction) {
      const s = list[Number(e.key) - 1];
      if (s) go(s.id);
      return;
    }
    if (b.action === props.focusAction) return stepFocus(!!e.shiftKey);
    if (props.onExtraAct?.(b, e)) return;
    if (focus() !== "side") return child()?.act(b, e);
    switch (b.action) {
      case "down":
        return go(props.step(props.section(), 1, list));
      case "up":
        return go(props.step(props.section(), -1, list));
      case "pageDown":
      case "bottom":
        return list.length > 0 ? go(list[list.length - 1]!.id) : undefined;
      case "pageUp":
      case "top":
        return list.length > 0 ? go(list[0]!.id) : undefined;
      case "select": {
        const cp = child()?.panes;
        return cp ? cp.go(0) : focusContent();
      }
      case "escape":
        return env.back();
    }
  }

  const numHints = (): Hint[] =>
    props.sections().map((s, i) => ({ key: String(i + 1), label: s.title, num: true, press: String(i + 1), active: s.id === props.section() }));

  createEffect(() => {
    const c = child();
    const onSide = focus() === "side";
    const cp = c?.panes;
    const ctxs: KeyCtx[] = onSide ? ["global", "nav", props.ctx, props.sideCtx] : [...(c?.ctxs ?? ["global"]), props.ctx];
    env.setView({
      ctxs,
      labels: onSide ? { select: "Open" } : c?.labels,
      infos: onSide ? undefined : c?.infos,
      helpTitle: onSide ? props.title : (c?.helpTitle ?? props.title),
      act,
      filter: onSide ? undefined : c?.filter,
      numHints: numHints(),
      hidden: onSide ? undefined : c?.hidden,
      rowMenu: onSide ? undefined : c?.rowMenu,
      panes: cp
        ? {
            count: 1 + cp.count,
            current: () => (focus() === "side" ? 0 : 1 + cp.current()),
            go: (i) => (i === 0 ? focusSide() : cp.go(i - 1)),
          }
        : {
            count: 2,
            current: () => (focus() === "side" ? 0 : 1),
            go: (i) => (i === 0 ? focusSide() : focusContent()),
          },
    });
  });

  return (
    <div
      class="admin"
      onFocusIn={(e) => setFocus((e.target as HTMLElement).closest(".admin-side") ? "side" : "content")}
    >
      <aside class="frame admin-side" aria-label={props.ariaLabel}>
        <div class="side-title" aria-hidden="true">
          <span class="t-name">{props.title}</span>
        </div>
        <ul id={props.sideId} ref={side} class="side-list" tabindex="0" role="listbox" aria-label={props.ariaLabel} aria-activedescendant={`side-${props.section()}`}>
          <For each={props.sections()}>
            {(s, i) => (
              <li id={`side-${s.id}`} role="option" aria-selected={s.id === props.section()} class="side-item" classList={{ active: s.id === props.section() }} onClick={() => go(s.id)}>
                <span class="side-mark" aria-hidden="true">
                  ▶
                </span>
                <span class="side-num">{i() + 1}</span>
                <span class="side-name">{s.title}</span>
                <span class="side-mark" aria-hidden="true">
                  ◀
                </span>
              </li>
            )}
          </For>
        </ul>
        <p class="side-hint">
          <b>&lt;tab&gt;</b> ⇄ content
        </p>
      </aside>
      <Splitter storeKey={props.storeKey} edge="start" cssVar="--side-w" minSized={22} minOther={30} label="Sidebar width" />
      <div class="admin-main">
        {props.beforeMain}
        <EnvCtx.Provider value={inner}>{props.children}</EnvCtx.Provider>
      </div>
      {props.afterMain}
    </div>
  );
}
