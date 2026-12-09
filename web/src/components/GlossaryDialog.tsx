// A modal glossary (Admin > Clusters ⓘ Columns, page 4 of the Users role dialog): pages with tabs
// and number keys, one fixed height. A column is its name and one short line, then its values as
// a small table: the value as a chip in the table's colour, what it means, what to do. Terms are a
// short definition list. "/" filters across the pages. The text is glossary.ts, as in the guide.

import { createSignal, For, onMount, Show, type JSX } from "solid-js";
import type { Row } from "../guide/content";
import { columnMatches, termMatches, type GColumn, type GPage, type Tone } from "../glossary";
import { Modal } from "./Dialogs";
import { Hints } from "./MenuBox";
import { ShortcutsModal } from "./ShortcutsModal";

/** The class of a value chip: the table's colour classes. */
export const toneClass = (t: Tone): string => `gl-chip gl-${t}`;

/** A value as the table shows it. */
export function ValueChip(props: { v: string; tone: Tone }): JSX.Element {
  return <span class={toneClass(props.tone)}>{props.v}</span>;
}

/** The header of the table column under the mouse ("" when the mouse is not over a table cell). */
export function columnUnderMouse(doc: Document = document): string {
  const hovered = doc.querySelectorAll(":hover");
  const cell = (hovered[hovered.length - 1] as HTMLElement | undefined)?.closest<HTMLElement>('[role="gridcell"], [role="columnheader"]');
  const row = cell?.parentElement;
  const grid = row?.closest('[role="grid"], [role="table"]') ?? row?.parentElement?.parentElement?.parentElement;
  if (!cell || !row || !grid) return "";
  const i = [...row.children].filter((c) => c.getAttribute("role") === cell.getAttribute("role")).indexOf(cell);
  const head = grid.querySelectorAll('[role="columnheader"]')[i];
  return (head?.firstChild?.textContent ?? head?.textContent ?? "").replace(/[↑↓]/g, "").trim();
}

/** Columns: the name, one line, then the values (grouped by kind of row when they differ). */
export function GlossaryColumns(props: { columns: readonly GColumn[]; attrs?: (i: number) => Record<string, string | undefined> }): JSX.Element {
  return (
    <div class="gl-cols">
      <For each={props.columns}>
        {(c, i) => (
          <section class="gl-col" aria-label={c.name} {...(props.attrs?.(i()) ?? {})}>
            <div class="gl-head">
              <span class="gl-name">{c.name}</span>
              <span class="gl-line">{c.line}</span>
            </div>
            <For each={c.values ?? []}>
              {(g) => (
                <>
                  <Show when={g.label}>
                    <div class="gl-sub">{g.label}:</div>
                  </Show>
                  <table class="gl-values">
                    <tbody>
                      <For each={g.values}>
                        {(x) => (
                          <tr>
                            <td class="gl-v">
                              <ValueChip v={x.v} tone={x.tone} />
                            </td>
                            <td class="gl-means">{x.means}</td>
                            <td class="gl-todo">{x.todo ?? ""}</td>
                          </tr>
                        )}
                      </For>
                    </tbody>
                  </table>
                </>
              )}
            </For>
          </section>
        )}
      </For>
    </div>
  );
}

/** Terms: a short definition list, the term in bold. */
export function GlossaryTerms(props: { rows: readonly Row[] }): JSX.Element {
  return (
    <dl class="gl-terms">
      <For each={props.rows}>
        {(r) => (
          <>
            <dt>{r[0]}</dt>
            <dd>{r[1]}</dd>
          </>
        )}
      </For>
    </dl>
  );
}

function PageView(props: { page: GPage }): JSX.Element {
  return (
    <>
      <Show when={props.page.lead}>
        <p class="gl-lead">{props.page.lead}</p>
      </Show>
      <Show when={props.page.columns}>{(cs) => <GlossaryColumns columns={cs()} />}</Show>
      <Show when={props.page.terms}>{(ts) => <GlossaryTerms rows={ts()} />}</Show>
    </>
  );
}

export function GlossaryDialog(props: { title: string; pages: readonly GPage[]; start?: number; onClose: () => void }): JSX.Element {
  let first!: HTMLButtonElement;
  let filterEl!: HTMLInputElement;
  const [page, setPage] = createSignal(Math.max(0, Math.min(props.start ?? 0, props.pages.length - 1)));
  const [q, setQ] = createSignal("");
  const [filtering, setFiltering] = createSignal(false);
  const [showKeys, setShowKeys] = createSignal(false);
  const n = () => props.pages.length;
  /** The matches of the filter, page by page; pages with none are left out. */
  const hits = () =>
    props.pages
      .map((p) => ({
        title: p.title,
        columns: (p.columns ?? []).filter((c) => columnMatches(c, q())),
        terms: p.lead ? [] : (p.terms ?? []).filter((t) => termMatches(t, q())),
      }))
      .filter((p) => p.columns.length + p.terms.length > 0);
  onMount(() => first.focus({ preventScroll: true }));
  const openFilter = () => {
    setFiltering(true);
    queueMicrotask(() => filterEl?.focus());
  };
  return (
    <>
      <Modal
        title={props.title}
        onCancel={props.onClose}
        class="role-info dialog-glossary"
        foot={
          <Hints
            items={[
              [`1-${n()}`, "page"],
              ["/", "filter"],
              ["tab", "next"],
              ["?", "keys"],
              ["esc", "close"],
            ]}
          />
        }
      >
        <div
          class="auth-form role-form"
          onKeyDown={(e) => {
            if (e.target instanceof HTMLInputElement || e.ctrlKey || e.metaKey || e.altKey) return;
            if (e.key === "?") {
              e.preventDefault();
              e.stopPropagation();
              setShowKeys((x) => !x);
              return;
            }
            if (e.key === "/") {
            e.preventDefault();
            e.stopPropagation();
            return openFilter();
          }
          const k = Number(e.key);
          if (!Number.isInteger(k) || k < 1 || k > n()) return;
          e.preventDefault();
          e.stopPropagation();
          setQ("");
          setPage(k - 1);
          // The focus follows to the open tab, so only one tab is lit.
          (e.currentTarget as HTMLElement | undefined)?.querySelectorAll<HTMLElement>(".role-tabs button")[k - 1]?.focus();
        }}
      >
        <div class="role-tabs" role="group" aria-label="Pages">
          <For each={props.pages}>
            {(p, i) => (
              <button
                ref={(el) => i() === 0 && (first = el)}
                type="button"
                class="btn"
                classList={{ "btn-dim": q() !== "" || page() !== i() }}
                aria-pressed={q() === "" && page() === i()}
                onClick={() => {
                  setQ("");
                  setPage(i());
                }}
              >
                {i() + 1} {p.title}
              </button>
            )}
          </For>
          <Show when={filtering() || q()}>
            <input
              ref={filterEl}
              class="gl-filter"
              aria-label="Filter the glossary"
              placeholder="/ filter"
              autocomplete="off"
              spellcheck={false}
              value={q()}
              onInput={(e) => setQ(e.currentTarget.value)}
              onKeyDown={(e) => {
                // Esc drops the filter and goes back to the page; Enter keeps the matches.
                if (e.key !== "Escape" && e.key !== "Enter") return;
                e.preventDefault();
                e.stopPropagation();
                if (e.key === "Escape" || !q()) {
                  setQ("");
                  setFiltering(false);
                }
                first.focus();
              }}
            />
          </Show>
        </div>

        <div class="role-body gl-body" tabindex="0" aria-label={q() ? "Matches" : props.pages[page()]?.title}>
          <Show when={q()} fallback={<PageView page={props.pages[page()]!} />}>
            <For each={hits()} fallback={<p class="gl-lead">Nothing matches “{q()}”.</p>}>
              {(h) => (
                <>
                  <h4>{h.title}</h4>
                  <Show when={h.columns.length}>
                    <GlossaryColumns columns={h.columns} />
                  </Show>
                  <Show when={h.terms.length}>
                    <GlossaryTerms rows={h.terms} />
                  </Show>
                </>
              )}
            </For>
          </Show>
        </div>

        <div class="row">
          <button type="button" class="btn btn-dim" onClick={() => props.onClose()}>
            &lt;Close&gt;
          </button>
        </div>
      </div>
      </Modal>
      <Show when={showKeys()}>
        <ShortcutsModal
          title="Glossary shortcuts"
          items={[
            [`1-${n()}`, "Switch page"],
            ["/", "Filter columns and terms"],
            ["Tab", "Next control"],
            ["?", "Toggle keyboard shortcuts"],
            ["Esc", "Clear filter or close"],
          ]}
          onClose={() => setShowKeys(false)}
        />
      </Show>
    </>
  );
}
