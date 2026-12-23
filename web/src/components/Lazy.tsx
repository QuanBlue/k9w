// Parts of the app that are their own chunk, fetched the first time they are shown: views and
// dialogs. While a chunk is on its way the keys stay under control (a view can be left with
// Esc; a dialog's keys are held for it by pendingKeys.ts, Esc or an outside click closes it), and a chunk that cannot be fetched
// says so (ChunkFailed.tsx) instead of leaving an empty, key-swallowing hole.

import { lazy, onCleanup, onMount, Suspense, type Component, type ComponentProps, type JSX } from "solid-js";
import { dropHold, holdKeys, overlayMounted } from "../pendingKeys";
import { useEnv } from "../views/env";
import { ChunkFailedDialog, chunkText, orElse, reloadPage } from "./ChunkFailed";
import { Banner, Frame } from "./Frame";

/**
 * The frame shown in a view's place (while loading, or when it failed). Its handle replaces the
 * one of the view that was there, so no key reaches that view: Esc goes back, the keys of the
 * app (":", "?", "!") work, and every other key is dropped, Enter included.
 */
function Placeholder(props: { title: string; level: "info" | "err"; children: JSX.Element }): JSX.Element {
  const env = useEnv();
  env.setView({ ctxs: ["global", "ended"], helpTitle: props.title, act: (b, e) => b.action === "escape" && e.key !== "Enter" && env.back() });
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
 * counts as a dialog for the app ([data-modal]) and closes on an outside click (Esc is the
 * key hold's). It does not take the focus, so the dialog still finds (and later restores) the
 * element that had it. With `appKeys` the app handles the dialog's keys itself (the help): then
 * this is no [data-modal], and it takes the focus so that no key reaches the page behind.
 */
function LoadingDialog(props: { onCancel: () => void; appKeys?: boolean }): JSX.Element {
  let el!: HTMLDivElement;
  onMount(() => props.appKeys && el.focus());
  return (
    <div
      class="overlay menu-backdrop menu-page"
      ref={el}
      tabindex={props.appKeys ? "-1" : undefined}
      data-modal={props.appKeys ? undefined : ""}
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

/**
 * A part opened over the page, in a chunk of its own. From the key that opens it until it is
 * mounted and focused, the keys are held (pendingKeys.ts). `close` closes it from its props,
 * `loading` is what shows meanwhile. Without `failed`, a chunk that cannot be fetched throws.
 * With `appKeys` nothing is held: the app's own key handler already acts for the open part.
 */
export function lazyOverlay<C extends Component<any>>(
  load: () => Promise<{ default: C }>,
  close: (props: ComponentProps<C>) => void,
  loading: (cancel: () => void) => JSX.Element,
  failed?: Component<ComponentProps<C>>,
  appKeys = false,
): Component<ComponentProps<C>> {
  type P = ComponentProps<C>;
  const Part = lazy<Component<P>>(() =>
    load().then(
      (m) => {
        const Loaded = m.default as Component<any>;
        return {
          default: (p: P) => {
            onMount(overlayMounted);
            return <Loaded {...(p as any)} />;
          },
        };
      },
      (e: unknown) => {
        dropHold();
        if (!failed) throw e;
        return { default: failed };
      },
    ),
  );
  return (props) => {
    // Released when this place is closed. Not by the loading part: it also goes when the chunk is here.
    let release: (() => void) | undefined;
    onCleanup(() => release?.());
    const Waiting = () => {
      const cancel = () => close(props);
      if (!appKeys) release = holdKeys(cancel);
      return loading(cancel);
    };
    return (
      <Suspense fallback={<Waiting />}>
        <Part {...(props as any)} />
      </Suspense>
    );
  };
}

/**
 * A dialog in a chunk of its own. `close` closes it from its props (loading or failed). `appKeys`:
 * its keys are the app's (App.tsx), so they work from the first moment, before the chunk is here.
 */
export function lazyDialog<C extends Component<any>>(
  load: () => Promise<{ default: C }>,
  what: string,
  close: (props: ComponentProps<C>) => void,
  appKeys = false,
): Component<ComponentProps<C>> {
  return lazyOverlay(
    load,
    close,
    (cancel) => <LoadingDialog onCancel={cancel} appKeys={appKeys} />,
    (p) => <ChunkFailedDialog what={what} onClose={() => close(p)} />,
    appKeys,
  );
}
