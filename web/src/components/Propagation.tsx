// The delete dialog's propagation choice, as k9s has it: what happens to the
// objects the deleted ones own.

import type { JSX } from "solid-js";
import type { Propagation } from "../api";

export const PROPAGATION_TEXT: Record<Propagation, string> = {
  Background: "Dependents are deleted in the background.",
  Foreground: "Dependents are deleted first; the object stays until they are gone.",
  Orphan: "Dependents are left running, without an owner.",
};

export function PropagationField(props: { value: Propagation; onChange: (p: Propagation) => void }): JSX.Element {
  return (
    <div class="propagation">
      <div class="propagation-row">
        <label for="propagation">Propagation:</label>
        <select id="propagation" value={props.value} onChange={(e) => props.onChange(e.currentTarget.value as Propagation)}>
          <option value="Background">Background</option>
          <option value="Foreground">Foreground</option>
          <option value="Orphan">Orphan</option>
        </select>
      </div>
      <p class="propagation-note" classList={{ "confirm-warn": props.value === "Orphan" }}>
        {PROPAGATION_TEXT[props.value]}
      </p>
    </div>
  );
}
