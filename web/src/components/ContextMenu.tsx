// The app's own right-click menu: a list of actions at the pointer, in the look of the other
// menus (dimmed backdrop, framed box with its title in the border, key hints in a footer).
// Up/Down/j/k move, Enter runs, Esc, a click outside or a right click on the backdrop close it.
// The logic (items, placement, keys) is in ctxmenu.ts.

import { createEffect, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { Hints } from "./MenuBox";
import { ctxKey, keepsNative, placeInfoTip, placeMenu } from "./ctxmenu";
import "./menu.css";

export interface CtxItem {
  label: string;
  /** The key that does the same, shown on the right ("d", "ctrl-d"). */
  key?: string;
  /** More keys that do the same, shown after `key` ("enter" then "l"). */
  alsoKeys?: string[];
  /** Optional longer explanation shown in a popover next to the menu on hover or keyboard selection. */
  info?: string;
  run: () => void;
  danger?: boolean;
  /** Thin top divider separating this group (e.g. destructive actions or Clear marks). */
  divider?: boolean;
  /** Visually dimmed (e.g. single-row actions while rows are marked). */
  disabled?: boolean;
}

/** "<enter> <l>": the keys of an item, as the header hints write them. */
export function keysText(it: Pick<CtxItem, "key" | "alsoKeys">): string {
  return [it.key, ...(it.alsoKeys ?? [])]
    .filter((k): k is string => !!k)
    .map((k) => `<${k}>`)
    .join(" ");
}

export interface CtxMenu {
  x: number;
  y: number;
  title: string;
  items: CtxItem[];
}

const [menu, setMenu] = createSignal<CtxMenu | null>(null);

export function openContextMenu(m: CtxMenu): void {
  if (m.items.length > 0) setMenu(m);
}
export function closeContextMenu(): void {
  setMenu(null);
}

/** Opens a menu at the pointer of a right click and keeps the browser's menu away. */
export function menuAt(e: MouseEvent, title: string, items: CtxItem[]): void {
  e.preventDefault();
  openContextMenu({ x: e.clientX, y: e.clientY, title, items });
}

// The list view asks the app shell for the actions of the view it shows (they depend on the
// view's keys, the server's features and the user's role, which only the shell knows).
let rowSource: ((at: { x: number; y: number }) => void) | undefined;
export function setRowMenuSource(f: ((at: { x: number; y: number }) => void) | undefined): void {
  rowSource = f;
}
/** A right click on a row of a list (the cursor is on the row already). */
export function openRowMenu(at: { x: number; y: number }): void {
  rowSource?.(at);
}

/**
 * Keeps the browser's menu away from the app, except on fields, the YAML editor, the terminal
 * and selected text, where copy and paste matter. Capture phase: it runs before the row and
 * list handlers, and a right click that keeps the native menu reaches none of them.
 */
export function installNativeGuard(): () => void {
  const onMenu = (e: MouseEvent) => {
    const sel = window.getSelection();
    const onText = !!sel && !sel.isCollapsed && sel.toString().trim() !== "" && e.target instanceof Node && sel.containsNode(e.target, true);
    if (keepsNative(e.target, onText)) {
      e.stopPropagation();
      return;
    }
    e.preventDefault();
  };
  document.addEventListener("contextmenu", onMenu, true);
  return () => document.removeEventListener("contextmenu", onMenu, true);
}

const TIP_ID = "ctx-item-tip";

function Menu(props: { m: CtxMenu }): JSX.Element {
  let box!: HTMLDivElement;
  let tipEl: HTMLDivElement | undefined;
  const rowEls: (HTMLDivElement | undefined)[] = [];
  const items = props.m.items;
  const hasInfo = items.some((it) => !!it.info);
  const [at, setAt] = createSignal(0);
  const [tipAt, setTipAt] = createSignal<number | null>(null);
  const [pos, setPos] = createSignal<{ left: number; top: number; maxH: number }>({ left: props.m.x, top: props.m.y, maxH: 0 });
  const [tipPos, setTipPos] = createSignal<{ left: number; top: number; side: "right" | "left" }>({ left: props.m.x, top: props.m.y, side: "right" });
  const returnTo = document.activeElement as HTMLElement | null;

  const tipIdx = (): number | null => {
    const i = tipAt();
    return i !== null && items[i]?.info ? i : null;
  };
  const tipItem = (): CtxItem | undefined => {
    const i = tipIdx();
    return i === null ? undefined : items[i];
  };

  function placeTip() {
    const i = tipIdx();
    if (i === null || !tipEl) return;
    const br = box.getBoundingClientRect();
    const rr = rowEls[i]?.getBoundingClientRect();
    const tr = tipEl.getBoundingClientRect();
    const menuRect = { left: br.left ?? pos().left, top: br.top ?? pos().top, width: br.width, height: br.height };
    const rowRect = { top: rr?.top ?? menuRect.top, height: rr?.height ?? 0 };
    setTipPos(placeInfoTip(menuRect, rowRect, { w: tr.width, h: tr.height }, { w: window.innerWidth, h: window.innerHeight }));
  }

  createEffect(() => {
    const i = tipIdx();
    pos();
    if (i === null) return;
    queueMicrotask(placeTip);
  });

  function hover(i: number) {
    if (at() !== i) setAt(i);
    if (tipAt() !== i) setTipAt(i);
  }
  function close(restore = true) {
    closeContextMenu();
    if (restore) queueMicrotask(() => returnTo?.isConnected && returnTo.focus({ preventScroll: true }));
  }
  function choose(i: number) {
    const it = items[i]!;
    close(false);
    it.run();
  }
  function onKey(e: KeyboardEvent) {
    const r = ctxKey(e, items.length, at());
    if (!r.held) return;
    e.preventDefault();
    e.stopPropagation();
    if (r.act.kind === "move") {
      setAt(r.act.to);
      setTipAt(r.act.to);
    } else if (r.act.kind === "choose") choose(r.act.at);
    else if (r.act.kind === "close") close();
  }
  onMount(() => {
    // Measured before the first paint: the menu never shows at the unclamped spot.
    const r = box.getBoundingClientRect();
    setPos(placeMenu({ x: props.m.x, y: props.m.y }, { w: r.width, h: r.height }, { w: window.innerWidth, h: window.innerHeight }, 14));
    box.focus({ preventScroll: true });
    document.addEventListener("keydown", onKey, true);
  });
  onCleanup(() => document.removeEventListener("keydown", onKey, true));

  return (
    <div
      class="overlay menu-backdrop menu-page ctx-backdrop"
      data-menu=""
      data-ctxmenu=""
      onMouseDown={(e) => {
        // Only the primary button closes here: a right click closes on its contextmenu event,
        // so that it does not open the menu of the row under the backdrop.
        if (e.target !== e.currentTarget) return;
        e.preventDefault();
        if (e.button === 0) close();
      }}
      onContextMenu={(e) => {
        e.preventDefault();
        if (e.target === e.currentTarget) close();
      }}
    >
      <div
        ref={box}
        class="menu-box ctx-box"
        classList={{ "ctx-has-info": hasInfo }}
        role="menu"
        tabindex="-1"
        aria-label={props.m.title}
        style={{ left: `${pos().left}px`, top: `${pos().top}px`, "max-height": pos().maxH ? `${pos().maxH}px` : undefined }}
      >
        <Show when={props.m.title}>
          <div class="ctx-title" title={props.m.title}>
            {props.m.title}
          </div>
        </Show>
        <div class="menu-body" onMouseLeave={() => setTipAt(null)}>
          <For each={items}>
            {(it, i) => (
              <div
                ref={(el) => (rowEls[i()] = el)}
                role="menuitem"
                class="picker-item ctx-item"
                classList={{ sel: at() === i(), "ctx-danger": !!it.danger, "ctx-sep": !!it.divider, "ctx-disabled": !!it.disabled }}
                aria-disabled={it.disabled ? "true" : undefined}
                aria-describedby={tipIdx() === i() ? TIP_ID : undefined}
                onMouseEnter={() => hover(i())}
                onMouseMove={() => hover(i())}
                onClick={() => choose(i())}
              >
                <span class="ctx-label">{it.label}</span>
                <Show when={it.key}>
                  <span class="ctx-key">{keysText(it)}</span>
                </Show>
              </div>
            )}
          </For>
        </div>
        <div class="menu-foot dialog-foot">
          <Hints
            items={[
              ["j/k", "move"],
              ["enter", "run"],
              ["esc", "close"],
            ]}
          />
        </div>
      </div>
      <Show when={tipItem()}>
        {(item) => (
          <div ref={tipEl} id={TIP_ID} class="ctx-tip" role="tooltip" data-side={tipPos().side} style={{ left: `${tipPos().left}px`, top: `${tipPos().top}px` }}>
            <div class="ctx-tip-head">
              <span>{item().label}</span>
              <Show when={item().key}>
                <span class="ctx-tip-key">{keysText(item())}</span>
              </Show>
            </div>
            <div class="ctx-tip-body">{item().info}</div>
          </div>
        )}
      </Show>
    </div>
  );
}

/** Mounted once in the app shell. */
export function ContextMenuHost(): JSX.Element {
  return <Show when={menu()} keyed>{(m) => <Menu m={m} />}</Show>;
}
