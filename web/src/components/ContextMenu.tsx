// The app's own right-click menu: a list of actions at the pointer, in the look of the other
// menus (dimmed backdrop, framed box with its title in the border, key hints in a footer).
// Up/Down/j/k move, Enter runs, Esc, a click outside or a right click on the backdrop close it.
// The logic (items, placement, keys) is in ctxmenu.ts.

import { createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { Hints } from "./MenuBox";
import { ctxKey, keepsNative, placeMenu } from "./ctxmenu";
import "./menu.css";

export interface CtxItem {
  label: string;
  /** The key that does the same, shown on the right ("d", "ctrl-d"). */
  key?: string;
  run: () => void;
  danger?: boolean;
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

function Menu(props: { m: CtxMenu }): JSX.Element {
  let box!: HTMLDivElement;
  const items = props.m.items;
  const [at, setAt] = createSignal(0);
  const [pos, setPos] = createSignal<{ left: number; top: number; maxH: number }>({ left: props.m.x, top: props.m.y, maxH: 0 });
  const returnTo = document.activeElement as HTMLElement | null;

  function close(restore = true) {
    closeContextMenu();
    if (restore) queueMicrotask(() => returnTo?.isConnected && returnTo.focus({ preventScroll: true }));
  }
  function choose(i: number) {
    const it = items[i];
    if (!it) return;
    close(false);
    it.run();
  }
  function onKey(e: KeyboardEvent) {
    const r = ctxKey(e, items.length, at());
    if (!r.held) return;
    e.preventDefault();
    e.stopPropagation();
    if (r.act.kind === "move") setAt(r.act.to);
    else if (r.act.kind === "choose") choose(r.act.at);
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
        role="menu"
        tabindex="-1"
        aria-label={props.m.title}
        style={{ left: `${pos().left}px`, top: `${pos().top}px`, "max-height": pos().maxH ? `${pos().maxH}px` : undefined }}
      >
        <div class="menu-title dialog-title">
          <span class="mt-name">{props.m.title}</span>
        </div>
        <div class="menu-body">
          <For each={items}>
            {(it, i) => (
              <div
                role="menuitem"
                class="picker-item ctx-item"
                classList={{ sel: at() === i(), "ctx-danger": !!it.danger }}
                onMouseMove={() => at() !== i() && setAt(i())}
                onClick={() => choose(i())}
              >
                <span class="ctx-label">{it.label}</span>
                <Show when={it.key}>
                  <span class="ctx-key">&lt;{it.key}&gt;</span>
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
    </div>
  );
}

/** Mounted once in the app shell. */
export function ContextMenuHost(): JSX.Element {
  return <Show when={menu()} keyed>{(m) => <Menu m={m} />}</Show>;
}
