// Centered modal listing keyboard shortcuts (? key), shared by Admin Alerts, ClusterEditModal,
// GlossaryDialog, and RoleInfoDialog.

import { For, onMount, type JSX } from "solid-js";
import { Modal } from "./Dialogs";
import { Hints } from "./MenuBox";

export function ShortcutsModal(props: {
  title: string;
  items: readonly (readonly [string, string])[];
  onClose: () => void;
}): JSX.Element {
  let closeBtn: HTMLButtonElement | undefined;
  onMount(() => closeBtn?.focus?.({ preventScroll: true }));

  return (
    <Modal title={props.title} onCancel={props.onClose} class="dialog-keys" foot={<Hints items={[["?", "close"], ["esc", "close"]]} />}>
      <div
        class="al-keys-modal"
        data-keys-panel
        onKeyDown={(e) => {
          if (e.key === "?" && !e.ctrlKey && !e.metaKey && !e.altKey) {
            e.preventDefault();
            e.stopPropagation();
            props.onClose();
          }
        }}
      >
        <div class="al-keys-head">
          <span class="set-group-title al-keys-title">KEYBOARD SHORTCUTS</span>
          <button
            ref={(el) => (closeBtn = el)}
            type="button"
            class="tool set-ico"
            tabindex="-1"
            aria-label="Close keyboard shortcuts"
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => props.onClose()}
          >
            ×
          </button>
        </div>
        <dl class="al-keys-grid">
          <For each={props.items}>
            {([k, desc]) => (
              <>
                <dt>{k}</dt>
                <dd>{desc}</dd>
              </>
            )}
          </For>
        </dl>
      </div>
    </Modal>
  );
}
