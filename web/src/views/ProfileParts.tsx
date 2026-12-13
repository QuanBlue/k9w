// Small building blocks for personal profile sections (Overview, Security, Preferences, AI):
// titled groups and preference/action rows matching the Admin console's look.

import { Show, type JSX } from "solid-js";
import { InfoTip } from "../components/InfoTip";

export interface ProfileGroupProps {
  id?: string;
  title: string;
  children: JSX.Element;
  onFocusIn?: (e: FocusEvent) => void;
}

export function ProfileGroup(props: ProfileGroupProps): JSX.Element {
  return (
    <section
      id={props.id}
      class="set-group prof-group"
      aria-labelledby={props.id ? `${props.id}-title` : undefined}
      onFocusIn={props.onFocusIn}
    >
      <h2 id={props.id ? `${props.id}-title` : undefined} class="set-group-title prof-group-title">
        {props.title}
      </h2>
      <div class="prof-group-body">{props.children}</div>
    </section>
  );
}

export interface ProfileRowProps {
  id?: string;
  name: string;
  controlId?: string;
  help?: JSX.Element;
  meta?: JSX.Element;
  control?: JSX.Element;
  onFocusIn?: (e: FocusEvent) => void;
}

export function ProfileRow(props: ProfileRowProps): JSX.Element {
  return (
    <div id={props.id} class="prof-row" onFocusIn={props.onFocusIn}>
      <div class="prof-row-info">
        <div class="info-tip-label">
          <div id={props.id ? `${props.id}-name` : undefined} class="set-key prof-row-name">
            {props.name}
          </div>
          <Show when={props.help}>
            <InfoTip
              id={props.id ? `${props.id}-help` : undefined}
              for={props.controlId}
              label={`Info for ${props.name}`}
              text={props.help!}
            />
          </Show>
        </div>
        <Show when={props.meta}>
          <div class="set-meta prof-row-meta">{props.meta}</div>
        </Show>
      </div>
      <Show when={props.control}>
        <div class="prof-row-ctrl">{props.control}</div>
      </Show>
    </div>
  );
}
