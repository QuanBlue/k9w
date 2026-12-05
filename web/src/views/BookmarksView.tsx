// ":bm": the bookmarks of this browser as a k9s-style list, and the name dialog "B" opens on a
// list. One chunk, fetched the first time either is used.

import { createEffect, createSignal, on, onCleanup, onMount, Show, type JSX } from "solid-js";
import {
  addBookmark,
  BOOKMARK_COLS,
  bookmarkRows,
  defaultName,
  describeRoute,
  loadBookmarks,
  MAX_BOOKMARKS,
  MAX_NAME,
  removeBookmark,
  renameBookmark,
  routeOf,
  rowChanges,
  saveBookmarks,
  storageKey,
  type Bookmark,
} from "../bookmarks";
import { ConfirmDialog, Modal, useDiscardGuard } from "../components/Dialogs";
import { Banner } from "../components/Frame";
import { Hints } from "../components/MenuBox";
import type { Binding } from "../keys";
import { formatRoute, type Route } from "../router";
import { createTableModel } from "../table/model";
import type { Row } from "../ws/protocol";
import { useEnv } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";

const NOT_KEPT = "this browser does not let k9w keep bookmarks (is its storage blocked or full?)";

/** A name, <OK> and <Cancel>. Leaving a changed name asks first. */
function NameDialog(props: { title: string; initial: string; note: JSX.Element; error: string | null; onOk: (name: string) => void; onCancel: () => void }): JSX.Element {
  let input!: HTMLInputElement;
  const initial = props.initial;
  const [name, setName] = createSignal(initial);
  const guard = useDiscardGuard(
    () => name() !== initial,
    () => props.onCancel(),
  );
  onMount(() => {
    input.focus();
    input.select();
  });
  return (
    <>
      <Modal title={props.title} onCancel={guard.request} foot={<Hints items={[["tab", "next"], ["enter", "ok"], ["esc", "cancel"]]} />}>
        <form
          class="auth-form"
          onSubmit={(e) => {
            e.preventDefault();
            if (name().trim()) props.onOk(name());
          }}
        >
          <div class="confirm-msg">{props.note}</div>
          <label for="bookmark-name">Name:</label>
          <input ref={(el) => (input = el)} id="bookmark-name" autocomplete="off" spellcheck={false} maxlength={MAX_NAME} value={name()} onInput={(e) => setName(e.currentTarget.value)} />
          <Show when={props.error}>
            <p class="confirm-warn" role="alert">
              {props.error}
            </p>
          </Show>
          <div class="row">
            <button type="submit" class="btn" disabled={!name().trim()}>
              &lt;OK&gt;
            </button>
            <button type="button" class="btn btn-dim" onClick={guard.request}>
              &lt;Cancel&gt;
            </button>
          </div>
        </form>
      </Modal>
      {guard.dialog()}
    </>
  );
}

/** "B" on a list: name the view and keep it. */
export function BookmarkDialog(props: { route: Route; onDone: (message?: string) => void }): JSX.Element {
  // The view as it was when the key was pressed.
  const route = props.route;
  const path = formatRoute(route);
  const old = loadBookmarks().find((b) => b.path === path);
  const d = describeRoute(route);
  const [error, setError] = createSignal<string | null>(null);
  function ok(name: string) {
    // Read again: another tab may have changed the list meanwhile.
    const change = addBookmark(loadBookmarks(), name, path);
    if ("error" in change) return setError(change.error);
    if (!saveBookmarks(change.list)) return setError(NOT_KEPT);
    props.onDone(`${old ? "bookmark renamed" : "bookmarked"}: ${name.trim()} (:bm lists them)`);
  }
  return (
    <NameDialog
      title={old ? "Rename bookmark" : "Bookmark"}
      initial={old?.name ?? defaultName(route)}
      error={error()}
      note={
        <>
          <Show when={old}>
            <p>This view is bookmarked already.</p>
          </Show>
          <p class="bm-target">
            {d.resource} · namespace {d.ns} · cluster {d.cluster}
            <Show when={d.filter}> · filter /{d.filter}</Show>
            <Show when={d.sort}> · sort {d.sort}</Show>
          </p>
        </>
      }
      onOk={ok}
      onCancel={() => props.onDone()}
    />
  );
}

export default function BookmarksView(): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [list, setList] = createSignal<Bookmark[]>(loadBookmarks());
  const [dlg, setDlg] = createSignal<{ kind: "rename" | "delete"; mark: Bookmark } | null>(null);
  const [error, setError] = createSignal<string | null>(null);

  // The columns go in once: new ones in the same pass as the rows would leave the rows on screen
  // with their old cells. Later changes are a diff.
  m.apply({ id: "", t: "cols", cols: BOOKMARK_COLS });
  let shown: Row[] | undefined;
  createEffect(
    on(list, (l) => {
      // The cursor stays on its bookmark; back from a view it opened, it goes where it was.
      const selected = m.selectedKey() ?? env.recallCursor("bookmarks")?.name;
      const rows = bookmarkRows(l);
      m.apply(shown ? { id: "", t: "diff", ...rowChanges(shown, rows) } : { id: "", t: "rows", rows });
      shown = rows;
      if (selected !== undefined) m.selectKeyWhere((r) => r.uid === selected);
    }),
  );
  // Another tab changed them.
  const onStorage = (e: StorageEvent) => {
    if (e.key === storageKey() || e.key === null) setList(loadBookmarks());
  };
  window.addEventListener("storage", onStorage);
  onCleanup(() => window.removeEventListener("storage", onStorage));
  onMount(focusGrid);

  function closeDlg() {
    setDlg(null);
    setError(null);
    focusGrid();
  }
  function keep(next: Bookmark[], done: string): boolean {
    if (!saveBookmarks(next)) return false;
    setList(next);
    closeDlg();
    env.flash(done);
    return true;
  }
  const selected = () => {
    const key = m.selectedKey();
    return list().find((b) => b.id === key);
  };

  function open() {
    const mark = selected();
    const r = mark && routeOf(mark.path);
    if (!r) return;
    env.rememberCursor("bookmarks", "", mark.id);
    // A bookmark names its cluster; without a prefix that is the primary one, not "the one we are in".
    env.router.navigate({ ...r, cluster: r.cluster ?? "default" }, { child: true });
  }

  function act(b: Binding) {
    if (tableKeys(env, m, b)) return;
    const mark = selected();
    if (b.action === "select") return open();
    if (b.action === "bookmarkRename" && mark) return setDlg({ kind: "rename", mark });
    if (b.action === "bookmarkDelete" && mark) return setDlg({ kind: "delete", mark });
  }

  createEffect(() => {
    env.setView({
      ctxs: ["global", "nav", "table", "bookmarks"],
      labels: { select: "Open" },
      helpTitle: "Bookmarks",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
    });
  });
  return (
    <>
      <TableFrame
        m={m}
        title="Bookmarks"
        scope={`${list().length}/${MAX_BOOKMARKS} in this browser`}
        label="Bookmarks"
        bar={
          <Show when={list().length === 0}>
            <Banner level="info">No bookmarks yet: press shift-b on a list to keep it.</Banner>
          </Show>
        }
        onActivate={open}
      />
      <Show when={dlg()} keyed>
        {(d) =>
          d.kind === "rename" ? (
            <NameDialog
              title="Rename bookmark"
              initial={d.mark.name}
              error={error()}
              note={<p class="bm-target">{d.mark.path}</p>}
              onCancel={closeDlg}
              onOk={(name) => {
                const change = renameBookmark(loadBookmarks(), d.mark.id, name);
                if ("error" in change) return setError(change.error);
                if (!keep(change.list, "bookmark renamed")) setError(NOT_KEPT);
              }}
            />
          ) : (
            <ConfirmDialog
              title="Delete bookmark"
              confirmLabel="Delete"
              danger
              message={<p>Delete the bookmark "{d.mark.name}"? Nothing in the cluster changes.</p>}
              onCancel={closeDlg}
              onConfirm={() => {
                if (!keep(removeBookmark(loadBookmarks(), d.mark.id), "bookmark deleted")) {
                  closeDlg();
                  env.flash(NOT_KEPT, "err");
                }
              }}
            />
          )
        }
      </Show>
    </>
  );
}
