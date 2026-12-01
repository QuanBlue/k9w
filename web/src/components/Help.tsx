// "?" overlay, generated from the key table for the current view (k9s layout:
// RESOURCE / GENERAL / NAVIGATION columns, plus the commands).

import { For, onMount, type JSX } from "solid-js";
import { COMMANDS as SLASH } from "../ai/slash";
import { displayKey, type Binding, type HelpGroup } from "../keys";
import { DialogBox, Hint } from "./MenuBox";

const GROUPS: [HelpGroup, string][] = [
  ["resource", "RESOURCE"],
  ["general", "GENERAL"],
  ["navigation", "NAVIGATION"],
];

const COMMANDS: [string, string][] = [
  [":<resource> [ns]", "Open a resource (pods, svc, deploy, crd...)"],
  [":ns [name]", "Namespaces / switch namespace"],
  [":helm [ns]", "Helm releases (also :chart, :charts)"],
  [":pulses [ns|all]", "Dashboard of the cluster's state (also :pulse, :pu)"],
  [":rbac [role]", "Rules of a ClusterRole (:rbac <name>) or a Role (:rbac <ns>/<name>); no name lists ClusterRoles"],
  [":<res>.<group>", "Disambiguate (events.events.k8s.io)"],
  [":bm", "Bookmarks of this browser (also :bookmarks); shift-b on a list adds one"],
  [":ctx [id]", "Cluster picker, or switch to cluster <id> (also :context, :cluster)"],
  [":theme", "Theme picker (live preview)"],
  [":theme <name>|auto", "Set a theme; auto follows the OS"],
  [":aikeys", "My API keys for the assistant (when the server has it on)"],
  [":passwd", "Change your password (when you signed in)"],
  [":passkeys", "My passkeys: add, rename, delete (when you signed in)"],
  [":logout", "Sign out"],
  [":logout-all", "Sign out everywhere"],
  [":help", "This help"],
  [":guide", "User guide (English / Tiếng Việt)"],
  [":about", "About k9w: version, license, repository"],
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
  /** "g": open the user guide. */
  onGuide?: () => void;
  onClose: () => void;
}

export function Help(props: HelpProps): JSX.Element {
  let el!: HTMLDivElement;
  onMount(() => el.focus());
  const keysOf = (b: Binding) => {
    if (b.keys.length > 3 && b.keys.every((k) => /^\d$/.test(k))) return `<${b.keys[0]}>-<${b.keys.at(-1)}>`;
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
                            {props.hidden?.includes(b.action) ? <span class="help-off"> (disabled on this server)</span> : null}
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
                <For each={props.title === "Assistant" ? slashRows() : COMMANDS}>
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
