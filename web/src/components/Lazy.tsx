// Parts of the app that are their own chunk, fetched the first time they are shown: views and
// dialogs. While a chunk is on its way the keys stay under control (a view can be left with
// Esc, a dialog closed with Esc or an outside click), and a chunk that cannot be fetched
// says so (ChunkFailed.tsx) instead of leaving an empty, key-swallowing hole.

import { lazy, onCleanup, Suspense, type Component, type ComponentProps, type JSX } from "solid-js";
import { useEnv } from "../views/env";
import { ChunkFailedDialog, chunkText, orElse, reloadPage } from "./ChunkFailed";
import { Banner, Frame } from "./Frame";

/** The frame shown in a view's place, with Esc going back (while loading, or when it failed). */
function Placeholder(props: { title: string; level: "info" | "err"; children: JSX.Element }): JSX.Element {
  const env = useEnv();
  env.setView({ ctxs: ["global", "ended"], helpTitle: props.title, act: (b) => b.action === "escape" && env.back() });
  return (
    <Frame title={{ name: props.title }}>
      <Banner level={props.level}>{props.children}</Banner>
    </Frame>
  );
}

/** A view in a chunk of its own. `what` names it in the failure text, `title` titles the frame. */
export function lazyView<C extends Component<any>>(load: () => Promise<{ default: C }>, title: string, what: string): Component<ComponentProps<C>> {
  type P = ComponentProps<C>;
  const View = lazy(
    orElse<P>(load, () => (
      <Placeholder title={title} level="err">
        {chunkText(what)}{" "}
        <button type="button" class="tool" onClick={reloadPage}>
          reload
        </button>
      </Placeholder>
    )),
  );
  return (props) => (
    <Suspense
      fallback={
        <Placeholder title={title} level="info">
          Loading…
        </Placeholder>
      }
    >
      <View {...props} />
    </Suspense>
  );
}

/**
 * The backdrop of a dialog whose chunk is on its way: it dims the page like the dialog will,
 * takes the app's keys ([data-modal]) and closes on Esc or an outside click. It does not take
 * the focus, so the dialog still finds (and later restores) the element that had it.
 */
function LoadingDialog(props: { onCancel: () => void }): JSX.Element {
  const onKey = (e: KeyboardEvent) => {
    if (e.key !== "Escape" || e.defaultPrevented) return;
    e.preventDefault();
    props.onCancel();
  };
  document.addEventListener("keydown", onKey);
  onCleanup(() => document.removeEventListener("keydown", onKey));
  return (
    <div
      class="overlay menu-backdrop menu-page"
      data-modal=""
      data-loading=""
      aria-busy="true"
      onMouseDown={(e) => {
        if (e.target !== e.currentTarget) return;
        e.preventDefault();
        props.onCancel();
      }}
    >
      <span class="sr-only" role="status">
        Loading…
      </span>
    </div>
  );
}

/** A dialog in a chunk of its own. `close` closes it from its props (loading or failed). */
export function lazyDialog<C extends Component<any>>(load: () => Promise<{ default: C }>, what: string, close: (props: ComponentProps<C>) => void): Component<ComponentProps<C>> {
  type P = ComponentProps<C>;
  const Dialog = lazy(orElse<P>(load, (p) => <ChunkFailedDialog what={what} onClose={() => close(p)} />));
  return (props) => (
    <Suspense fallback={<LoadingDialog onCancel={() => close(props)} />}>
      <Dialog {...props} />
    </Suspense>
  );
}
