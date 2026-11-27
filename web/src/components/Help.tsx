// "?" overlay, generated from the key table.

import { For, onMount, type JSX } from "solid-js";
import { BINDINGS, displayKey } from "../keys";

export function Help(props: { onClose: () => void }): JSX.Element {
  let el!: HTMLDivElement;
  onMount(() => el.focus());
  return (
    <div class="overlay" role="dialog" aria-modal="true" aria-labelledby="help-title" tabindex="-1" ref={el}>
      <div class="dialog">
        <div class="dialog-title" id="help-title">
          Help
        </div>
        <table class="help">
          <tbody>
            <For each={BINDINGS}>
              {(b) => (
                <tr>
                  <td class="help-keys">{b.keys.map((k) => `<${displayKey(k)}>`).join(" ")}</td>
                  <td>{b.help}</td>
                </tr>
              )}
            </For>
          </tbody>
        </table>
        <div class="dialog-foot">
          <button type="button" class="link" onClick={() => props.onClose()}>
            Esc to close
          </button>
        </div>
      </div>
    </div>
  );
}
