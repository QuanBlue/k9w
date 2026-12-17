// "?" overlay, generated from the key table for the current view (k9s layout:
// RESOURCE / GENERAL / NAVIGATION columns, plus the commands).

import { For, onMount, type JSX } from "solid-js";
import { COMMANDS as SLASH } from "../ai/slash";
import { commandRows, type CommandHelpOpts } from "../helpCommands";
import { displayKey, type Binding, type HelpGroup } from "../keys";
import { trapTab } from "./focusTrap";
import { DialogBox, Hint } from "./MenuBox";

const GROUPS: [HelpGroup, string][] = [
  ["resource", "RESOURCE"],
  ["general", "GENERAL"],
  ["navigation", "NAVIGATION"],
];

/** The assistant's slash commands (type "/" in its input), as help rows. */
const slashRows = (): [string, string][] => [
  ...SLASH.map((c): [string, string] => [`/${c.name}${c.args ? " " + c.args : ""}`, c.desc + (c.aliases ? ` (also /${c.aliases.join(", /")})` : "")]),
  ["//text", "Send a message that starts with a slash"],
];

export interface HelpProps {
  title: string;
  bindings: readonly Binding[];
  labels?: Partial<Record<string, string>>;
  /** Actions disabled on this server. */
  hidden?: readonly string[];
  /** Actions the account's role does not allow here. */
  denied?: readonly string[];
  /** Which commands there are for this server and account. */
  commands?: CommandHelpOpts;
  /** "g": open the user guide. */
  onGuide?: () => void;
  onClose: () => void;
}

export function Help(props: HelpProps): JSX.Element {
  let el!: HTMLDivElement;
  onMount(() => el.focus());
  const keysOf = (b: Binding) => {
    if (b.keys.length > 3 && b.keys.every((k) => /^(A-)?\d$/.test(k))) return `<${displayKey(b.keys[0]!)}>-<${displayKey(b.keys.at(-1)!)}>`;
    return b.keys.map((k) => `<${displayKey(k)}>`).join(" ");
  };
  return (
    <div
      class="overlay menu-backdrop menu-page"
      role="dialog"
      aria-modal="true"
      aria-labelledby="help-title"
      tabindex="-1"
      ref={el}
      onMouseDown={(e) => {
        if (e.target === el) {
          e.preventDefault();
          props.onClose();
        }
      }}
      onKeyDown={(e) => {
        trapTab(el, e);
      }}
    >
      <DialogBox
        title={`Help(${props.title})`}
        titleId="help-title"
        class="dialog-help"
        foot={
          <>
            <button type="button" class="link" onClick={() => props.onGuide?.()}>
              <Hint k="g">user guide</Hint>
            </button>
            <button type="button" class="link" onClick={() => props.onClose()}>
              <Hint k="esc">close</Hint>
            </button>
          </>
        }
      >
        <div class="help-cols">
          <For each={GROUPS}>
            {([g, name]) => (
              <section class="help-col" aria-label={name}>
                <h2 class="help-h">{name}</h2>
                <table class="help">
                  <tbody>
                    <For each={props.bindings.filter((b) => b.group === g)}>
                      {(b) => (
                        <tr>
                          <td class="help-keys">{keysOf(b)}</td>
                          <td>
                            {props.labels?.[b.action] ?? b.help}
                            {props.hidden?.includes(b.action) ? (
                              <span class="help-off"> (disabled on this server)</span>
                            ) : props.denied?.includes(b.action) ? (
                              <span class="help-off"> (not allowed for your role)</span>
                            ) : null}
                          </td>
                        </tr>
                      )}
                    </For>
                  </tbody>
                </table>
              </section>
            )}
          </For>
          <section class="help-col" aria-label="COMMANDS">
            <h2 class="help-h">{props.title === "Assistant" ? "SLASH COMMANDS" : "COMMANDS"}</h2>
            <table class="help">
              <tbody>
                <For each={props.title === "Assistant" ? slashRows() : commandRows(props.commands ?? {})}>
                  {([c, d]) => (
                    <tr>
                      <td class="help-keys">{c}</td>
                      <td>{d}</td>
                    </tr>
                  )}
                </For>
              </tbody>
            </table>
          </section>
        </div>
      </DialogBox>
    </div>
  );
}
