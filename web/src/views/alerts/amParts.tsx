// Small controls shared by the Alertmanager sections of the Alerts panel and the :alerts view:
// a copy box, chips, a check list and the matchers editor.

import { createSignal, For, Index, Show, type JSX } from "solid-js";
import { Select } from "../../components/Select";
import { tokenizeYaml } from "../../text/highlight";
import { MATCH_OPS, matcherError, type Matcher, type MatchOp } from "./matchers";

/** Text in a monospace box with a Copy button. `onCopied` goes to the toast. */
export function CopyBox(props: { text: string; label: string; onCopied?: (msg: string) => void; secret?: boolean; yaml?: boolean }): JSX.Element {
  async function copy() {
    try {
      await navigator.clipboard.writeText(props.text);
      props.onCopied?.(`${props.label} copied`);
    } catch {
      props.onCopied?.("cannot copy: select the text and copy it");
    }
  }
  const lines = () => props.text.split("\n");
  return (
    <div class="am-copy">
      <pre class="am-pre" tabindex="0" aria-label={props.label} data-secret={props.secret ? "" : undefined}>
        <Show when={props.yaml} fallback={props.text}>
          <For each={lines()}>
            {(line, idx) => (
              <>
                <For each={tokenizeYaml(line)}>
                  {(tok) => (
                    <span class={tok.cls === "y-punct" && (tok.text === "- " || tok.text === "-") ? "y-punct y-dash" : tok.cls}>
                      {tok.text}
                    </span>
                  )}
                </For>
                {idx() < lines().length - 1 ? "\n" : ""}
              </>
            )}
          </For>
        </Show>
      </pre>
      <button type="button" class="btn am-copy-btn" onClick={() => void copy()}>
        &lt;Copy&gt;
      </button>
    </div>
  );
}

/** A list of short words (label names, `...`) as chips; Enter or a comma adds one. */
export function ChipsInput(props: { value: string[]; onChange: (v: string[]) => void; label: string; placeholder?: string; disabled?: boolean; id?: string }): JSX.Element {
  const [text, setText] = createSignal("");
  function add() {
    const parts = text().split(/[\s,]+/).filter(Boolean);
    if (parts.length === 0) return;
    props.onChange([...new Set([...props.value, ...parts])]);
    setText("");
  }
  return (
    <span class="am-chips" role="group" aria-label={props.label}>
      <For each={props.value}>
        {(c) => (
          <span class="am-chip">
            {c}
            <button type="button" class="am-chip-x" disabled={props.disabled} aria-label={`Remove ${c}`} onClick={() => props.onChange(props.value.filter((x) => x !== c))}>
              ×
            </button>
          </span>
        )}
      </For>
      <input
        id={props.id}
        class="set-input am-chip-in"
        type="text"
        value={text()}
        disabled={props.disabled}
        placeholder={props.placeholder ?? "add…"}
        aria-label={`Add to ${props.label}`}
        onInput={(e) => setText(e.currentTarget.value)}
        onBlur={add}
        onKeyDown={(e) => {
          if (e.key === "Enter" || e.key === ",") {
            e.preventDefault();
            e.stopPropagation();
            add();
          } else if (e.key === "Backspace" && text() === "" && props.value.length) {
            props.onChange(props.value.slice(0, -1));
          } else if (e.key === "Escape") {
            (e.currentTarget as HTMLElement).blur();
          }
        }}
      />
    </span>
  );
}

/** Several of a few options, each a checkbox. */
export function CheckList(props: {
  options: readonly { value: string; label: string }[];
  selected: string[];
  onChange: (v: string[]) => void;
  label: string;
  empty?: string;
  disabled?: boolean;
}): JSX.Element {
  return (
    <span class="am-checks" role="group" aria-label={props.label}>
      <Show when={props.options.length > 0} fallback={<span class="set-note">{props.empty ?? "none available"}</span>}>
        <Index each={props.options}>
          {(o) => (
            <label class="am-check">
              <input
                type="checkbox"
                checked={props.selected.includes(o().value)}
                disabled={props.disabled}
                onChange={(e) => props.onChange(e.currentTarget.checked ? [...props.selected, o().value] : props.selected.filter((x) => x !== o().value))}
              />
              {o().label}
            </label>
          )}
        </Index>
      </Show>
    </span>
  );
}

/** Rows of `label op value`; the operators are =, !=, =~ and !~. */
export function MatchersEditor(props: { value: Matcher[]; onChange: (v: Matcher[]) => void; label: string; disabled?: boolean; addLabel?: string }): JSX.Element {
  const set = (i: number, patch: Partial<Matcher>) => props.onChange(props.value.map((m, j) => (j === i ? { ...m, ...patch } : m)));
  return (
    <div class="am-matchers" role="group" aria-label={props.label}>
      {/* Index, not For: the matchers are new objects after each edit, and the field being typed in must stay. */}
      <Index each={props.value}>
        {(m, i) => (
          <div class="am-matcher">
            <input
              class="set-input am-m-name"
              type="text"
              value={m().name}
              disabled={props.disabled}
              aria-label={`${props.label}: label name ${i + 1}`}
              aria-invalid={!!matcherError(m())}
              title={matcherError(m()) || undefined}
              placeholder="label"
              onInput={(e) => set(i, { name: e.currentTarget.value })}
            />
            <Select
              class="set-input am-m-op"
              aria-label={`${props.label}: operator ${i + 1}`}
              value={m().op}
              disabled={props.disabled}
              options={MATCH_OPS.map((o) => ({ value: o, label: o }))}
              onChange={(v) => set(i, { op: v as MatchOp })}
            />
            <input
              class="set-input am-m-value"
              type="text"
              value={m().value}
              disabled={props.disabled}
              aria-label={`${props.label}: value ${i + 1}`}
              aria-invalid={m().op.endsWith("~") && !!matcherError(m())}
              title={matcherError(m()) || undefined}
              placeholder={m().op.endsWith("~") ? "regular expression" : "value"}
              onInput={(e) => set(i, { value: e.currentTarget.value })}
            />
            <button type="button" class="tool set-ico" disabled={props.disabled} aria-label={`Remove matcher ${i + 1} of ${props.label}`} onClick={() => props.onChange(props.value.filter((_, j) => j !== i))}>
              ×
            </button>
          </div>
        )}
      </Index>
      <button type="button" class="btn am-add" disabled={props.disabled} onClick={() => props.onChange([...props.value, { name: "", op: "=", value: "" }])}>
        {props.addLabel ?? "<Add matcher>"}
      </button>
    </div>
  );
}
