// Structured row editor for Admin > Server > Debug > debug-images (ADR 0027).
// Styled after Admin > AI provider rows (.set-input, .tool.set-ico, .btn, .set-problem).
// First row is the default image in the debug dialog.

import { suppressFocusTip } from "../components/InfoTip";
import { createMemo, For, Index, Show, type JSX } from "solid-js";
import type { DebugImage } from "../api";
import { debugImageRowsProblems, parseDebugImages, serializeDebugImages } from "../adminSettings";
import { MAX_DEBUG_IMAGE_DESC_LEN, MAX_DEBUG_IMAGES } from "../imageRef";

export function DebugImagesField(props: {
  id: string;
  value: string;
  disabled: boolean;
  describedBy?: string;
  onChange(serialized: string): void;
  onFocus(): void;
  onDone(): void;
}): JSX.Element {
  const rows = createMemo(() => parseDebugImages(props.value));
  const problems = createMemo(() => debugImageRowsProblems(rows()));

  function commit(next: readonly DebugImage[]) {
    props.onChange(serializeDebugImages(next));
  }

  function updateRow(i: number, patch: Partial<DebugImage>) {
    if (props.disabled) return;
    const cur = rows();
    if (i < 0 || i >= cur.length) return;
    commit(cur.map((r, idx) => (idx === i ? { ...r, ...patch } : r)));
  }

  function addRow() {
    if (props.disabled) return;
    const cur = rows();
    if (cur.length >= MAX_DEBUG_IMAGES) return;
    const idx = cur.length;
    props.onFocus();
    commit([...cur, { image: "", description: "" }]);
    queueMicrotask(() => {
      const id = idx === 0 ? props.id : `${props.id}-${idx}`;
      suppressFocusTip(() => document.getElementById(id)?.focus());
    });
  }

  function removeRow(i: number) {
    if (props.disabled) return;
    const cur = rows();
    if (i < 0 || i >= cur.length) return;
    props.onFocus();
    commit(cur.filter((_, idx) => idx !== i));
  }

  function moveRow(from: number, to: number) {
    if (props.disabled) return;
    const cur = rows();
    if (to < 0 || to >= cur.length || from === to) return;
    props.onFocus();
    const next = cur.slice();
    const [item] = next.splice(from, 1);
    next.splice(to, 0, item!);
    commit(next);
  }

  function onInputKey(e: KeyboardEvent) {
    if (e.key === "Escape" || e.key === "Enter") {
      e.preventDefault();
      e.stopPropagation();
      props.onDone();
    }
  }

  return (
    <div class="dbg-img-editor" role="group" aria-label="Debug images" aria-describedby={props.describedBy}>
      <Show
        when={rows().length > 0}
        fallback={
          <p class="dbg-img-empty">
            No debug images configured. Add an image below (the first row is the default in the debug dialog).
          </p>
        }
      >
        <div class="dbg-img-list">
          <Index each={rows()}>
            {(row, i) => {
              const prob = () => problems().rows[i] ?? { image: "", description: "" };
              const hasBad = () => prob().image !== "" || prob().description !== "";
              const imgId = i === 0 ? props.id : `${props.id}-${i}`;
              const descId = `${props.id}-desc-${i}`;
              return (
                <div class="dbg-img-row" classList={{ "dbg-img-row-bad": hasBad() }} data-dbg-img-row={i}>
                  <label class="dbg-img-fld dbg-img-f-ref" for={imgId}>
                    <span class="dbg-img-fld-name">
                      image
                      <Show when={i === 0}>
                        <span class="dbg-img-default">default</span>
                      </Show>
                    </span>
                    <input
                      id={imgId}
                      class="set-input dbg-img-ref"
                      type="text"
                      placeholder="e.g. busybox:1.36"
                      maxlength="255"
                      autocomplete="off"
                      autocapitalize="off"
                      spellcheck={false}
                      disabled={props.disabled}
                      value={row().image}
                      aria-label={`Debug image ${i + 1}`}
                      aria-invalid={prob().image !== ""}
                      onFocus={() => props.onFocus()}
                      onInput={(e) => updateRow(i, { image: e.currentTarget.value })}
                      onKeyDown={onInputKey}
                    />
                    <Show when={prob().image}>
                      <span class="set-problem dbg-img-prob" role="alert">
                        {prob().image}
                      </span>
                    </Show>
                  </label>

                  <label class="dbg-img-fld dbg-img-f-desc" for={descId}>
                    <span class="dbg-img-fld-name">description</span>
                    <input
                      id={descId}
                      class="set-input dbg-img-desc"
                      type="text"
                      placeholder="optional, e.g. network tools"
                      maxlength={MAX_DEBUG_IMAGE_DESC_LEN}
                      autocomplete="off"
                      spellcheck={false}
                      disabled={props.disabled}
                      value={row().description}
                      aria-label={`Debug image ${i + 1} description`}
                      aria-invalid={prob().description !== ""}
                      onFocus={() => props.onFocus()}
                      onInput={(e) => updateRow(i, { description: e.currentTarget.value })}
                      onKeyDown={onInputKey}
                    />
                    <Show when={prob().description}>
                      <span class="set-problem dbg-img-prob" role="alert">
                        {prob().description}
                      </span>
                    </Show>
                  </label>

                  <div class="dbg-img-act">
                    <button
                      type="button"
                      class="tool set-ico dbg-img-up"
                      tabindex="-1"
                      disabled={props.disabled || i === 0}
                      aria-label={`Move image ${i + 1} up`}
                      title="Move up"
                      onMouseDown={(e) => e.preventDefault()}
                      onClick={(e) => {
                        e.stopPropagation();
                        moveRow(i, i - 1);
                      }}
                    >
                      ↑
                    </button>
                    <button
                      type="button"
                      class="tool set-ico dbg-img-down"
                      tabindex="-1"
                      disabled={props.disabled || i === rows().length - 1}
                      aria-label={`Move image ${i + 1} down`}
                      title="Move down"
                      onMouseDown={(e) => e.preventDefault()}
                      onClick={(e) => {
                        e.stopPropagation();
                        moveRow(i, i + 1);
                      }}
                    >
                      ↓
                    </button>
                    <button
                      type="button"
                      class="tool set-ico set-ico-danger dbg-img-del"
                      tabindex="-1"
                      disabled={props.disabled}
                      aria-label={`Remove image ${i + 1}`}
                      title="Remove image"
                      onMouseDown={(e) => e.preventDefault()}
                      onClick={(e) => {
                        e.stopPropagation();
                        removeRow(i);
                      }}
                    >
                      ×
                    </button>
                  </div>
                </div>
              );
            }}
          </Index>
        </div>
      </Show>

      <Show when={problems().list}>
        <span class="set-problem dbg-img-prob" role="alert">
          {problems().list}
        </span>
      </Show>

      <div class="dbg-img-addbar">
        <button
          id={rows().length === 0 ? props.id : `${props.id}-add`}
          type="button"
          class="btn dbg-img-add"
          disabled={props.disabled || rows().length >= MAX_DEBUG_IMAGES}
          onClick={(e) => {
            e.stopPropagation();
            addRow();
          }}
        >
          &lt;Add image&gt;
        </button>
        <span class="dbg-img-count">
          {rows().length} / {MAX_DEBUG_IMAGES}
        </span>
      </div>
    </div>
  );
}

/** Read-only display of the debug image allowlist when settings are managed externally. */
export function DebugImagesReadOnly(props: { value: string }): JSX.Element {
  const rows = createMemo(() => parseDebugImages(props.value));
  return (
    <Show when={rows().length > 0} fallback={<span class="set-value">(empty)</span>}>
      <ul class="dbg-img-ro">
        <For each={rows()}>
          {(r, i) => (
            <li class="dbg-img-ro-item">
              <span class="dbg-img-ro-ref">{r.image}</span>
              <Show when={r.description.trim()}>
                <span class="dbg-img-ro-desc"> — {r.description.trim()}</span>
              </Show>
              <Show when={i() === 0}>
                <span class="dbg-img-default">default</span>
              </Show>
            </li>
          )}
        </For>
      </ul>
    </Show>
  );
}
