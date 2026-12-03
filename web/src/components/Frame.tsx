// Bordered k9s frame with the title centred in the top border.

import { Show, type JSX } from "solid-js";

export interface TitleParts {
  /** "Pods", "Describe", "Logs"... */
  name: string;
  /** Text inside the parentheses: namespace, "all", "default/web-0"... */
  scope?: string;
  /** Appended to the scope as ":strong" in bold text colour (the container of a log view). */
  strong?: string;
  /** Text inside the square brackets: count, "tail"... */
  count?: string;
  /** Active filter, shown as </filter>. */
  filter?: string;
  /** Extra suffix such as a drill-down selector. */
  extra?: string;
  /** Key hint drawn dim after the title, e.g. how to leave a shell. */
  hint?: string;
}

export function titleText(t: TitleParts): string {
  let s = t.name;
  if (t.scope !== undefined) s += `(${t.scope}${t.strong ? `:${t.strong}` : ""})`;
  if (t.count !== undefined) s += `[${t.count}]`;
  if (t.extra) s += ` ${t.extra}`;
  if (t.filter) s += ` </${t.filter}>`;
  if (t.hint) s += ` ${t.hint}`;
  return s;
}

export function Frame(props: { title: TitleParts; children: JSX.Element; class?: string; ref?: (el: HTMLElement) => void }): JSX.Element {
  return (
    <main class={`frame ${props.class ?? ""}`} ref={(el) => props.ref?.(el)} aria-label={titleText(props.title)}>
      <div class="frame-title" aria-hidden="true">
        <span class="t-name">{props.title.name}</span>
        <Show when={props.title.scope !== undefined}>
          (<span class={props.title.strong ? "t-name" : "t-ns"}>{props.title.scope}</span>
          <Show when={props.title.strong}>
            :<span class="t-strong">{props.title.strong}</span>
          </Show>
          )
        </Show>
        <Show when={props.title.count !== undefined}>
          [<span class="t-count">{props.title.count}</span>]
        </Show>
        <Show when={props.title.extra}>
          <span class="t-extra"> {props.title.extra}</span>
        </Show>
        <Show when={props.title.filter}>
          <span class="t-filter"> &lt;/{props.title.filter}&gt;</span>
        </Show>
        <Show when={props.title.hint}>
          <span class="t-hint"> {props.title.hint}</span>
        </Show>
      </div>
      <h1 class="sr-only">
        {props.title.name}
        {props.title.scope !== undefined ? ` ${props.title.scope}` : ""}
      </h1>
      {props.children}
    </main>
  );
}

export function Banner(props: { level: "err" | "info" | "warn"; children: JSX.Element }): JSX.Element {
  return (
    <div class={`banner ${props.level}`} role={props.level === "err" ? "alert" : "status"}>
      {props.children}
    </div>
  );
}
