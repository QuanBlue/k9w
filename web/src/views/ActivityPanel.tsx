// Profile > Activity panel (:activity): the signed-in user's own recent sign-ins,
// security events and changes from GET /api/auth/activity. Loaded lazily as its own chunk.

import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import {
  ACTIVITY_FILTERS,
  ACTIVITY_PAGE,
  activityEmptyMessage,
  activityFrom,
  activityObject,
  activitySourceNote,
  activityWhat,
  filterActivity,
  isOtherActor,
  readsNote,
  type ActivityFilter,
} from "../activity";
import { outcomeClass, shortTime } from "../adminAudit";
import { ApiError, errorText, listActivity, type ActivityPage, type AuditEvent } from "../api";
import { listPasskeys } from "../auth/webauthn";
import { Modal } from "../components/Dialogs";
import { currentTimezone, isUtcOverride } from "../timezone";

export interface ActivityPanelProps {
  username: string;
  /** Me.auditReads */
  reads?: "objects" | "all";
  onFlash?: (msg: string, level?: "info" | "warn" | "err") => void;
  /** Reports which focusable pane inside Activity has focus, for SideConsole Tab cycling. */
  onFocusIndex?: (i: number) => void;
  /** Reports total focusable pane count inside Activity (changes when Load more appears/disappears). */
  onPaneCount?: (n: number) => void;
  /** Exposes imperative pane focus handler to parent ActivitySection. */
  focusRef?: (fn: (i: number) => void) => void;
}

export default function ActivityPanel(props: ActivityPanelProps): JSX.Element {
  const [events, setEvents] = createSignal<AuditEvent[]>([]);
  const [more, setMore] = createSignal(false);
  const [pageMeta, setPageMeta] = createSignal<Pick<ActivityPage, "source" | "since"> | null>(null);
  const [filter, setFilter] = createSignal<ActivityFilter>("all");
  const [loading, setLoading] = createSignal(true);
  const [loadingMore, setLoadingMore] = createSignal(false);
  const [unavailable, setUnavailable] = createSignal(false);
  const [err, setErr] = createSignal("");
  const [sel, setSel] = createSignal(0);
  const [detail, setDetail] = createSignal<AuditEvent | null>(null);
  // Local accounts in k9w always use 2FA; default true so `login` success is never shown as completed sign-in.
  const [has2FA, setHas2FA] = createSignal(true);

  const filterBtns: (HTMLButtonElement | undefined)[] = [];
  let listBox: HTMLDivElement | undefined;
  let loadMoreBtn: HTMLButtonElement | undefined;
  let refreshBtn: HTMLButtonElement | undefined;
  let alive = true;
  onCleanup(() => (alive = false));

  const visibleEvents = createMemo(() => filterActivity(events(), filter(), props.username));
  const selectedIndex = createMemo(() => {
    const n = visibleEvents().length;
    return n === 0 ? 0 : Math.min(sel(), n - 1);
  });

  // Read timezone signals so timestamps and pod-memory "since" re-render when personal/server timezone changes.
  const tzTick = createMemo(() => `${currentTimezone()}|${isUtcOverride()}`);
  const formatTime = (iso: string) => {
    tzTick();
    return shortTime(iso);
  };
  const sourceNote = createMemo(() => {
    tzTick();
    return activitySourceNote(pageMeta());
  });
  const emptyNote = createMemo(() => {
    if (loading()) return null;
    return activityEmptyMessage(events().length, visibleEvents().length, filter(), more());
  });

  // Focusable panes: [All, Sign-in & security, Changes, (list if rows), (Load more if more), Refresh]
  const paneList = createMemo(() => {
    if (unavailable()) return [] as (() => HTMLElement | undefined)[];
    const items: (() => HTMLElement | undefined)[] = [
      () => filterBtns[0],
      () => filterBtns[1],
      () => filterBtns[2],
    ];
    if (visibleEvents().length > 0) items.push(() => listBox);
    if (more()) items.push(() => loadMoreBtn);
    items.push(() => refreshBtn);
    return items;
  });

  createEffect(() => {
    props.onPaneCount?.(Math.max(1, paneList().length));
  });

  /** The pane number of a control after the three filter buttons. */
  function indexOfPane(kind: "list" | "more" | "refresh"): number {
    let idx = 3;
    const hasRows = visibleEvents().length > 0;
    if (kind === "list") return hasRows ? idx : 0;
    if (hasRows) idx++;
    if (kind === "more") return more() ? idx : idx - 1;
    if (more()) idx++;
    return idx;
  }

  async function loadFirst() {
    setLoading(true);
    setErr("");
    setUnavailable(false);
    try {
      const page = await listActivity({ limit: ACTIVITY_PAGE });
      if (!alive) return;
      setEvents(page.events ?? []);
      setMore(!!page.more);
      setPageMeta({ source: page.source, since: page.since });
      setSel(0);
    } catch (e) {
      if (!alive) return;
      if (e instanceof ApiError && (e.status === 501 || e.code === "audit_unavailable")) {
        setUnavailable(true);
        setEvents([]);
        setMore(false);
        return;
      }
      setErr(errorText(e));
    } finally {
      if (alive) setLoading(false);
    }
  }

  async function loadOlder() {
    const all = events();
    const last = all[all.length - 1];
    if (!more() || loadingMore() || !last) return;
    setLoadingMore(true);
    setErr("");
    try {
      const page = await listActivity({ before: last.time, limit: ACTIVITY_PAGE });
      if (!alive) return;
      const incoming = page.events ?? [];
      setEvents([...all, ...incoming]);
      setMore(!!page.more);
    } catch (e) {
      if (!alive) return;
      const msg = `Cannot load older events: ${errorText(e)}`;
      setErr(msg);
      props.onFlash?.(msg, "err");
    } finally {
      if (alive) setLoadingMore(false);
    }
  }

  onMount(() => {
    props.focusRef?.((i) => {
      if (document.querySelector("[data-modal]")) return;
      const panes = paneList();
      const target = panes[i]?.() ?? listBox ?? filterBtns[0];
      target?.scrollIntoView?.({ block: "nearest" });
      target?.focus?.({ preventScroll: true });
    });
    void loadFirst();
    void listPasskeys().then(
      (p) => {
        if (alive) setHas2FA(p.totp || p.credentials.length > 0);
      },
      () => {},
    );
  });

  function onListKeyDown(e: KeyboardEvent) {
    if (e.ctrlKey || e.metaKey || e.altKey || detail()) return;
    const rows = visibleEvents();
    if (rows.length === 0) return;
    let next: number | null = null;
    if (e.key === "j" || e.key === "ArrowDown") next = Math.min(selectedIndex() + 1, rows.length - 1);
    else if (e.key === "k" || e.key === "ArrowUp") next = Math.max(selectedIndex() - 1, 0);
    else if (e.key === "g" || e.key === "Home") next = 0;
    else if (e.key === "G" || e.key === "End") next = rows.length - 1;
    else if (e.key === "Enter") {
      e.preventDefault();
      e.stopPropagation();
      const row = rows[selectedIndex()];
      if (row) setDetail(row);
      return;
    }
    if (next !== null) {
      e.preventDefault();
      e.stopPropagation();
      setSel(next);
      listBox?.querySelector?.(`[data-act-row="${next}"]`)?.scrollIntoView?.({ block: "nearest" });
    }
  }

  function closeDetail() {
    setDetail(null);
    queueMicrotask(() => alive && listBox?.focus?.({ preventScroll: true }));
  }

  return (
    <div id="profile-activity" class="prof-activity">
      <Show when={readsNote(props.reads)}>{(note) => <p class="acct-hint prof-act-reads">{note()}</p>}</Show>
      <Show when={unavailable()}>
        <div class="auth-notice" role="status">
          Activity history is not kept on this server.
        </div>
      </Show>

      <Show when={!unavailable()}>
        <Show when={sourceNote()}>
          {(note) => (
            <div class="auth-notice prof-act-note" role="status">
              {note()}
            </div>
          )}
        </Show>

        <div class="prof-act-bar">
          <div class="prof-act-filters" role="group" aria-label="Filter activity">
            <For each={ACTIVITY_FILTERS}>
              {(f, i) => (
                <button
                  ref={(el) => (filterBtns[i()] = el)}
                  type="button"
                  class="btn"
                  classList={{ "btn-save": filter() === f.id }}
                  aria-pressed={filter() === f.id}
                  onFocus={() => props.onFocusIndex?.(i())}
                  onClick={() => {
                    setFilter(f.id);
                    setSel(0);
                  }}
                >
                  {f.label}
                </button>
              )}
            </For>
          </div>
          <div class="prof-act-meta">
            <Show when={!loading() && events().length > 0}>
              <span class="acct-hint">
                <Show
                  when={filter() !== "all"}
                  fallback={`${events().length} ${events().length === 1 ? "event" : "events"} loaded${more() ? " (more available)" : ""}`}
                >
                  Showing {visibleEvents().length} of {events().length} loaded{more() ? " (older events exist)" : ""}
                </Show>
              </span>
            </Show>
            <button
              ref={refreshBtn}
              type="button"
              class="btn"
              disabled={loading()}
              onFocus={() => props.onFocusIndex?.(indexOfPane("refresh"))}
              onClick={() => void loadFirst()}
            >
              &lt;Refresh&gt;
            </button>
          </div>
        </div>

        <Show when={err()}>
          <div class="auth-err" role="alert">
            {err()}
          </div>
        </Show>

        <Show when={loading()}>
          <p class="acct-hint" role="status">
            Loading…
          </p>
        </Show>

        <Show when={emptyNote()}>
          {(msg) => (
            <p class="acct-hint prof-act-empty" role="status">
              {msg()}
            </p>
          )}
        </Show>

        <Show when={!loading() && visibleEvents().length > 0}>
          <div
            ref={listBox}
            class="prof-act-list"
            tabindex="0"
            role="region"
            aria-label="Account activity"
            onFocus={() => props.onFocusIndex?.(indexOfPane("list"))}
            on:keydown={onListKeyDown}
          >
            <table class="prof-act-table" aria-label="Account activity">
              <thead>
                <tr>
                  <th scope="col">TIME</th>
                  <th scope="col">WHAT</th>
                  <th scope="col">OBJECT</th>
                  <th scope="col">FROM WHERE</th>
                  <th scope="col">OUTCOME</th>
                </tr>
              </thead>
              <tbody>
                <For each={visibleEvents()}>
                  {(ev, i) => (
                    <tr
                      data-act-row={i()}
                      classList={{ "prof-act-sel": i() === selectedIndex() }}
                      aria-selected={i() === selectedIndex()}
                      onClick={() => setSel(i())}
                      onDblClick={() => {
                        setSel(i());
                        setDetail(ev);
                      }}
                    >
                      <td class="prof-act-time">{formatTime(ev.time)}</td>
                      <td>{activityWhat(ev, { has2FA: has2FA() })}</td>
                      <td>{activityObject(ev, props.username)}</td>
                      <td>{activityFrom(ev, props.username)}</td>
                      <td class={outcomeClass(ev.outcome)}>{ev.outcome}</td>
                    </tr>
                  )}
                </For>
              </tbody>
            </table>
          </div>
        </Show>

        <Show when={!loading() && more()}>
          <div class="prof-act-more">
            <button
              ref={loadMoreBtn}
              type="button"
              class="btn"
              disabled={loadingMore()}
              onFocus={() => props.onFocusIndex?.(indexOfPane("more"))}
              onClick={() => void loadOlder()}
            >
              {loadingMore() ? "<Loading…>" : "<Load more>"}
            </button>
          </div>
        </Show>
      </Show>

      <Show when={detail()}>
        {(ev) => (
          <Modal title="Activity details" onCancel={closeDetail}>
            <dl class="prof-dl">
              <dt>Time:</dt>
              <dd>{formatTime(ev().time)}</dd>
              <dt>What:</dt>
              <dd>{activityWhat(ev(), { has2FA: has2FA() })}</dd>
              <dt>Action:</dt>
              <dd>{ev().action}</dd>
              <dt>Object:</dt>
              <dd>{activityObject(ev(), props.username)}</dd>
              <dt>From where:</dt>
              <dd>{activityFrom(ev(), props.username)}</dd>
              <dt>Outcome:</dt>
              <dd class={outcomeClass(ev().outcome)}>{ev().outcome}</dd>
              <Show when={!isOtherActor(ev(), props.username) && ev().detail}>
                <dt>Detail:</dt>
                <dd>{ev().detail}</dd>
              </Show>
            </dl>
            <div class="row">
              <button type="button" class="btn btn-dim" onClick={closeDetail}>
                &lt;Close&gt;
              </button>
            </div>
          </Modal>
        )}
      </Show>
    </div>
  );
}
