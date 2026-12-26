// Bordered k9s frame with the title centred in the top border.

import { Show, useContext, type JSX } from "solid-js";
import { EnvCtx } from "../views/env";
import { Message } from "./Message";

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
  /** True when clicking the namespace scope opens the namespace picker. */
  namespaced?: boolean;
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
  const env = useContext(EnvCtx);
  const canPickNs = () => !!props.title.namespaced && !props.title.strong && !!env?.openNsPicker;
  return (
    <main role={env?.pane ? "region" : undefined} class={`frame ${props.class ?? ""}`} ref={(el) => props.ref?.(el)} aria-label={titleText(props.title)}>
      <div class="frame-title">
        <span class="t-name" aria-hidden="true">{props.title.name}</span>
        <Show when={props.title.scope !== undefined}>
          <span aria-hidden="true">(</span>
          <Show
            when={canPickNs()}
            fallback={
              <span aria-hidden="true">
                <span class={props.title.strong ? "t-name" : "t-ns"}>{props.title.scope}</span>
                <Show when={props.title.strong}>
                  :<span class="t-strong">{props.title.strong}</span>
                </Show>
              </span>
            }
          >
            <button
              type="button"
              class="frame-scope-btn"
              tabindex="-1"
              aria-label={`Switch namespace (${props.title.scope})`}
              title="Switch namespace (:ns)"
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => env?.openNsPicker?.()}
            >
              <span class="t-ns">{props.title.scope}</span>
              <span class="frame-scope-caret" aria-hidden="true" />
            </button>
          </Show>
          <span aria-hidden="true">)</span>
        </Show>
        <Show when={props.title.count !== undefined}>
          <span aria-hidden="true">
            [<span class="t-count">{props.title.count}</span>]
          </span>
        </Show>
        <Show when={props.title.extra}>
          <span class="t-extra" aria-hidden="true"> {props.title.extra}</span>
        </Show>
        <Show when={props.title.filter}>
          <span class="t-filter" aria-hidden="true"> &lt;/{props.title.filter}&gt;</span>
        </Show>
        <Show when={props.title.hint}>
          <span class="t-hint" aria-hidden="true"> {props.title.hint}</span>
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
  const body = () => {
    const c = props.children;
    return typeof c === "string" && props.level !== "info" ? <Message text={c} /> : c;
  };
  return (
    <div class={`banner ${props.level}`} role={props.level === "err" ? "alert" : "status"}>
      {body()}
    </div>
  );
}
