// The bottom bar of the admin configuration pages (Security, Server, AI): the same on each, so
// they stay in sync. Left: the meta (settings file) and the change status; right: Save and Discard.
import type { JSX } from "solid-js";
import { For, Show } from "solid-js";

export interface SaveBarChangedItem {
  id: string;
  label: string;
  active?: boolean;
  onJump: () => void;
}

export function SaveBar(props: {
  /** The status text ("no changes", "2 changes", "saving…"). */
  status: string;
  /** Extra classes / data of the status span (e2e and styling hooks). */
  statusClass?: string;
  state?: string;
  statusTitle?: string;
  /** Clickable pills listing which settings/items have unsaved edits. */
  changedItems?: readonly SaveBarChangedItem[];
  /** Left side, next to the status: the settings file path. */
  meta?: JSX.Element;
  canSave: boolean;
  canDiscard: boolean;
  /** Hide the buttons (a read-only page). */
  hideButtons?: boolean;
  onSave: () => void;
  onDiscard: () => void;
  saveClass?: string;
  discardClass?: string;
}) {
  return (
    <div class="set-bar savebar" role="toolbar" aria-label="Save actions">
      <span class={`set-count ${props.statusClass ?? ""}`} role="status" data-state={props.state} title={props.statusTitle}>
        {props.status}
      </span>
      <Show when={(props.changedItems?.length ?? 0) > 0}>
        <span class="ce-dirty-list" aria-label="Changed items">
          <For each={props.changedItems}>
            {(item) => (
              <a
                href="#"
                class="ce-dirty-pill"
                classList={{ "ce-dirty-pill-active": !!item.active }}
                title={`Jump to ${item.label}`}
                onClick={(e) => {
                  e.preventDefault();
                  item.onJump();
                }}
              >
                {item.label}
              </a>
            )}
          </For>
        </span>
      </Show>
      {props.meta}
      <Show when={!props.hideButtons}>
        <span class="savebar-btns">
          <button type="button" class={`btn btn-save ${props.saveClass ?? ""}`} tabindex="-1" disabled={!props.canSave} title="Save the edits (s)" onMouseDown={(e) => e.preventDefault()} onClick={() => props.onSave()}>
            &lt;s&gt; Save
          </button>
          <button type="button" class={`btn btn-dim btn-discard ${props.discardClass ?? ""}`} tabindex="-1" disabled={!props.canDiscard} title="Discard all the edits (d)" onMouseDown={(e) => e.preventDefault()} onClick={() => props.onDiscard()}>
            &lt;d&gt; Discard
          </button>
        </span>
      </Show>
    </div>
  );
}
