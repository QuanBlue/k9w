// DELIVERY LOG section of ClusterAlertsPanel.

import { For, Show, type JSX } from "solid-js";
import { kindTitle, when } from "./shared";
import type { AlertsPanelStore } from "./store";

export function DeliveriesSection(props: { store: AlertsPanelStore }): JSX.Element {
  const v = () => props.store.view()!;

  return (
    <section class="set-group" aria-label="Delivery log">
      <h3 class="set-group-title">DELIVERY LOG ({v().deliveries.length})</h3>
      <Show when={v().deliveries.length} fallback={<p class="set-note">Nothing sent yet.</p>}>
        <table class="al-table al-log">
          <thead>
            <tr>
              <th scope="col">Time</th>
              <th scope="col">Alert</th>
              <th scope="col">What</th>
              <th scope="col">Result</th>
            </tr>
          </thead>
          <tbody>
            <For each={v().deliveries}>
              {(d) => (
                <tr data-delivery={d.result}>
                  <td>{when(d.at)}</td>
                  <td>
                    {kindTitle(d.kind)}
                    {d.state === "repeat" ? " (still open)" : d.state === "resolved" ? " (resolved)" : ""}
                  </td>
                  <td title={(d.items ?? []).join("\n")}>
                    {d.items?.[0] ?? ""}
                    {d.count > 1 ? ` and ${d.count - 1} more` : ""}
                  </td>
                  <td classList={{ "al-bad": d.result !== "sent" }}>
                    {d.result}
                    {d.error ? `: ${d.error}` : ""}
                  </td>
                </tr>
              )}
            </For>
          </tbody>
        </table>
      </Show>
    </section>
  );
}
