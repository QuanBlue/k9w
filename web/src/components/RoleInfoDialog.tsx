// What a group can do, for an admin choosing one: the selected group (its rights, limits, rows per cluster
// and what its STATUS means), the roles of the access tables, and the built-in groups side by side.
// The facts are in ../roles.ts; the group's current state comes from the server.

import { createSignal, For, onMount, Show, type JSX } from "solid-js";
import { reachOf, reachText } from "../access";
import type { AdminCluster, AdminGroup } from "../api";
import { groupAccess, groupStatus } from "../groups";
import { ACCESS_ROLES, CAPABILITIES, CLUSTER_ADMIN_INFO, COLUMNS, groupInfo, isBuiltinGroup, SCOPE_RULE, SIGN_IN_RULE, WARNINGS } from "../roles";
import { Modal } from "./Dialogs";
import { Select } from "./Select";
import { Hints } from "./MenuBox";
import { ShortcutsModal } from "./ShortcutsModal";
import { GlossaryColumns } from "./GlossaryDialog";
import { USER_COLUMNS } from "../glossary";

const PAGES = ["This group", "Access roles", "Compare", "Columns"] as const;

/** A short head of the Compare table: "super-admin" for "k9w:super-admin"; the full name is its tooltip. */
export const shortHead = (g: string): string => g.replace(/^k9w[: ]/, "");

/** One line per cluster: what the table gives the group itself. */
export function groupRows(clusters: readonly AdminCluster[], group: string): { id: string; text: string }[] {
  return clusters.map((c) => {
    const r = reachOf(c.access, "", [group]);
    return { id: c.id, text: r ? reachText(r) : "no access" };
  });
}

export function RoleInfoDialog(props: {
  group: string;
  /** Every group, to switch between them. */
  groups: readonly string[];
  /** The groups with their bindings; empty when they could not be read. */
  details: readonly AdminGroup[];
  clusters: readonly AdminCluster[];
  onClose: () => void;
}): JSX.Element {
  let first!: HTMLButtonElement;
  const [group, setGroup] = createSignal(props.group);
  const [page, setPage] = createSignal(0);
  const [showKeys, setShowKeys] = createSignal(false);
  const info = () => groupInfo(group());
  const detail = () => props.details.find((g) => g.name === group());
  const rows = () => groupRows(props.clusters, group());
  /** The texts the table shows for this group now. */
  const now = () => {
    const d = detail();
    const out = d ? [groupStatus(d)] : [];
    if (props.clusters.length > 0 && rows().every((r) => r.text === "no access")) out.push("no cluster");
    return out;
  };
  onMount(() => first.focus());

  return (
    <>
      <Modal title={`Roles: ${group()}`} onCancel={props.onClose} class="role-info" foot={<Hints items={[["1-4", "page"], ["tab", "next"], ["?", "keys"], ["esc", "close"]]} />}>
        <div
          class="auth-form role-form"
          onKeyDown={(e) => {
            if (e.ctrlKey || e.metaKey || e.altKey) return;
            if (e.key === "?") {
              e.preventDefault();
              e.stopPropagation();
              setShowKeys((x) => !x);
              return;
            }
            const n = ["1", "2", "3", "4"].indexOf(e.key);
            if (n < 0) return;
          e.preventDefault();
          e.stopPropagation();
          setPage(n);
          (e.currentTarget as HTMLElement | undefined)?.querySelectorAll<HTMLElement>(".role-tabs button")[n]?.focus();
        }}
      >
        <div class="role-tabs" role="group" aria-label="Pages">
          <For each={PAGES}>
            {(p, i) => (
              <button ref={(el) => i() === 0 && (first = el)} type="button" class="btn" classList={{ "btn-dim": page() !== i() }} aria-pressed={page() === i()} onClick={() => setPage(i())}>
                {i() + 1} {p}
              </button>
            )}
          </For>
          <Select aria-label="Group" value={group()} options={props.groups} onChange={setGroup} />
        </div>

        <div class="role-body" tabindex="0">
          <Show when={page() === 0}>
            <p>
              <b>{group()}</b>
              {isBuiltinGroup(group()) ? " (built-in)" : " (custom)"}: {info().summary}
            </p>
            <h4>In k9w</h4>
            <p>{info().inK9w}</p>
            <h4>On clusters</h4>
            <p>{info().onClusters}</p>
            <h4>Cannot</h4>
            <ul aria-label="Cannot">
              <For each={info().cannot}>{(c) => <li>× {c}</li>}</For>
            </ul>
            <h4>Sign-in</h4>
            <p>{SIGN_IN_RULE}</p>
            <h4>Give it to</h4>
            <p>{info().giveTo}</p>
            <h4>Now</h4>
            <ul aria-label="Access of the group now">
              <Show when={detail()}>
                {(d) => (
                  <li>
                    ACCESS (primary cluster's RBAC): {groupAccess(d())}. STATUS: {groupStatus(d())}.
                  </li>
                )}
              </Show>
              <For each={rows()} fallback={<li>The access tables could not be read.</li>}>
                {(r) => (
                  <li>
                    {r.id}: {r.text}
                  </li>
                )}
              </For>
            </ul>
            <h4>Warnings in the Users table</h4>
            <dl>
              <For each={WARNINGS}>
                {(w) => (
                  <>
                    <dt classList={{ "role-now": now().includes(w.text) }}>
                      {w.text}
                      {now().includes(w.text) ? " (this group, now)" : ""}
                    </dt>
                    <dd>
                      {w.means} <i>Fix:</i> {w.fix}
                    </dd>
                  </>
                )}
              </For>
            </dl>
          </Show>

          <Show when={page() === 1}>
            <p>The roles of a cluster's access table (Clusters, x). {SCOPE_RULE}</p>
            <table class="role-table">
              <thead>
                <tr>
                  <th>Role</th>
                  <th>Binds</th>
                  <th>What it can do</th>
                  <th>Given by</th>
                </tr>
              </thead>
              <tbody>
                <For each={ACCESS_ROLES}>
                  {(r) => (
                    <tr>
                      <th>{r.role === "cluster-admin" ? "cluster-admin (k9w cluster admin)" : r.role}</th>
                      <td>{r.binds}</td>
                      <td>{r.can}</td>
                      <td>{r.givenBy}</td>
                    </tr>
                  )}
                </For>
              </tbody>
            </table>
            <h4>The k9w cluster admin</h4>
            <p>{CLUSTER_ADMIN_INFO.summary}</p>
            <p>
              <i>In k9w:</i> {CLUSTER_ADMIN_INFO.inK9w}
            </p>
            <p>
              <i>On the cluster:</i> {CLUSTER_ADMIN_INFO.onClusters}
            </p>
            <ul aria-label="A k9w cluster admin cannot">
              <For each={CLUSTER_ADMIN_INFO.cannot}>{(c) => <li>× {c}</li>}</For>
            </ul>
            <p>
              <i>Give it to:</i> {CLUSTER_ADMIN_INFO.giveTo}
            </p>
          </Show>

          <Show when={page() === 2}>
            <table class="role-table role-compare">
              <thead>
                <tr>
                  <th>Capability</th>
                  <For each={COLUMNS}>
                    {(g) => (
                      <th title={g} classList={{ "role-mine": g === group() }} aria-label={g}>
                        {shortHead(g)}
                      </th>
                    )}
                  </For>
                </tr>
              </thead>
              <tbody>
                <For each={CAPABILITIES}>
                  {(c) => (
                    <tr>
                      <th>{c.label}</th>
                      <For each={c.who}>
                        {(yes, i) => (
                          <td aria-label={yes ? "yes" : "no"} classList={{ "role-yes": yes, "role-no": !yes, "role-mine": COLUMNS[i()] === group() }}>
                            {yes ? "✓" : "×"}
                          </td>
                        )}
                      </For>
                    </tr>
                  )}
                </For>
              </tbody>
            </table>
          </Show>

          <Show when={page() === 3}>
            <p class="gl-lead">What the columns of the Users table show, and what their values mean.</p>
            <GlossaryColumns columns={USER_COLUMNS} />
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
          title="Roles dialog shortcuts"
          items={[
            ["1-4", "Switch page"],
            ["Tab", "Next control"],
            ["?", "Toggle keyboard shortcuts"],
            ["Esc", "Close dialog"],
          ]}
          onClose={() => setShowKeys(false)}
        />
      </Show>
    </>
  );
}
