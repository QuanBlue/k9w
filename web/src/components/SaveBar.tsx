// The bottom bar of the admin configuration pages (Security, Server, AI): the same on each, so
// they stay in sync. Left: the meta (settings file) and the change status; right: Save and Discard.
import type { JSX } from "solid-js";
import { Show } from "solid-js";

export function SaveBar(props: {
  /** The status text ("no changes", "2 changes", "saving…"). */
  status: string;
  /** Extra classes / data of the status span (e2e and styling hooks). */
  statusClass?: string;
  state?: string;
  statusTitle?: string;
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
      {props.meta}
      <Show when={!props.hideButtons}>
        <span class="savebar-btns">
          <button type="button" class={`btn ${props.saveClass ?? ""}`} tabindex="-1" disabled={!props.canSave} title="Save the edits (s)" onMouseDown={(e) => e.preventDefault()} onClick={() => props.onSave()}>
            &lt;s&gt; Save
          </button>
          <button type="button" class={`btn btn-dim ${props.discardClass ?? ""}`} tabindex="-1" disabled={!props.canDiscard} title="Discard all the edits (d)" onMouseDown={(e) => e.preventDefault()} onClick={() => props.onDiscard()}>
            &lt;d&gt; Discard
          </button>
        </span>
      </Show>
    </div>
  );
}
