// :users — account and group administration for members of k9w:admin (local mode). A k9s-style
// table: by default a tree, Group -> users (v toggles the flat list of accounts); every change
// is a key (or a header hint, or a button) that opens a dialog. Changes need a recent TOTP
// step-up, asked for by withStepUp. The table is re-read every few seconds, so changes made
// with `k9w user` show up too.

import { batch, createEffect, createMemo, createSignal, onCleanup, Show, type JSX } from "solid-js";
import {
  ApiError,
  createGroup,
  createUser,
  deleteGroup,
  deleteUser,
  errorText,
  groupMembers,
  isAdmin,
  listGroups,
  listUsers,
  patchUser,
  userOp,
  type AdminGroup,
  type AdminUser,
} from "../api";
import { isGroupAction, MANAGED_GROUPS_TEXT } from "../adminSettings";
import { withStepUp } from "../auth/stepup";
import { PasswordShownDialog, UserDialog } from "../components/AccountDialogs";
import { AdminBar, RowActions, type BarItem } from "../components/AdminBar";
import { ConfirmDialog } from "../components/Dialogs";
import { GroupDialog, MembersDialog } from "../components/GroupDialogs";
import { accessClass, addableUsers, buildTree, CLOSED, groupUid, OPEN, TREE_COLS, treeRows, withOpen, type TreeRow } from "../groups";
import type { Action, Binding } from "../keys";
import { pressKey } from "../pressKey";
import { createTableModel } from "../table/model";
import type { Col, Row } from "../ws/protocol";
import { useEnv } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";
import { userStatus } from "./userStatus";

export { userStatus };

const REFRESH_MS = 5000;

/** The route resource of the view: /ns/_/users. */
export const USERS_RES = "users";

export const USERS_COLS: Col[] = ["NAME", "GROUPS", "2FA", "RECOVERY CODES", "STATUS"].map((name) => ({ name, priority: 0 }));

/** Table rows; the row name is the username, the cell marks the caller's own account (*). */
export function userRows(us: readonly AdminUser[]): Row[] {
  return us.map((u) => ({
    uid: u.username,
    ns: "",
    name: u.username,
    cells: [u.self ? `${u.username}(*)` : u.username, u.groups.join(","), u.totp ? "enrolled" : "not set up", u.recoveryCodes, userStatus(u)],
  }));
}

type Dlg =
  | { k: "add"; initial: string[] }
  | { k: "groups"; u: AdminUser }
  | { k: "group" }
  | { k: "members"; g: AdminGroup }
  | { k: "confirm"; title: string; message: JSX.Element; label: string; danger?: boolean; typeName?: string; run: () => Promise<void> }
  | { k: "password"; user: string; password: string; created: boolean };

/** The row under the cursor: a user (with its group in the tree) or a group. */
interface Cur {
  user?: AdminUser;
  group?: AdminGroup;
}

/** What the API refusals mean for an admin, in words. */
function adminError(what: string, e: unknown): string {
  if (e instanceof ApiError) {
    if (e.code === "groups_managed") return `${what}: ${MANAGED_GROUPS_TEXT}`;
    if (e.code === "stepup_required") return `${what}: cancelled, it needs your authenticator code`;
    if (e.code === "admin_required") return `${what}: only members of k9w:admin can manage accounts`;
    if (e.code === "self_change") return `${what}: not on your own account (ask another admin; :passwd changes your password)`;
    if (e.code === "last_group") return `${what}: that would leave the user in no group; add them to another group first`;
    return `${what}: ${e.message}`;
  }
  return `${what}: ${errorText(e)}`;
}

/** The same refusals, as the line inside a dialog. */
function inlineError(e: unknown): string {
  if (e instanceof ApiError && e.code === "stepup_required") return "cancelled, it needs your authenticator code";
  return errorText(e);
}

export function UsersView(): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [err, setErr] = createSignal<string | null>(isAdmin(env.me) ? null : "account administration is for members of k9w:admin, in local mode");
  const [users, setUsers] = createSignal<AdminUser[]>([]);
  const [groups, setGroups] = createSignal<string[]>([]);
  /** The groups with members and bindings; null when they could not be read (then the flat list shows). */
  const [glist, setGlist] = createSignal<AdminGroup[] | null>(null);
  const [wantTree, setWantTree] = createSignal(true);
  /** Collapsed groups, kept while the view lives; every group starts expanded. */
  const [collapsed, setCollapsed] = createSignal<ReadonlySet<string>>(new Set());
  const [dlg, setDlg] = createSignal<Dlg | null>(null);
  let alive = true;
  let inflight = false;
  let reread = false;
  let first = true;
  /** A row to put the cursor on after the next table build (a group just made, a group just folded). */
  let want: string | undefined;

  const tree = () => wantTree() && glist() !== null;
  const treeData = createMemo<TreeRow[]>(() => (tree() ? buildTree(users(), glist()!, collapsed()) : []));
  const byUid = createMemo(() => new Map(treeData().map((t) => [t.uid, t])));

  /** What the cursor is on. */
  const cur = (): Cur | undefined => {
    const k = m.selectedKey();
    if (k === undefined) return undefined;
    if (!tree()) {
      const user = users().find((u) => u.username === k);
      return user ? { user } : undefined;
    }
    const t = byUid().get(k);
    if (!t) return undefined;
    return t.kind === "group" ? { group: t.group } : { user: t.user, group: t.group };
  };
  const selected = (): AdminUser | undefined => cur()?.user;

  /** Puts the table in step with the data and the mode, keeping the cursor on its row. */
  function rebuild(prev?: { uid?: string; user?: string }) {
    const uid = want ?? prev?.uid ?? m.selectedKey();
    const user = prev?.user;
    want = undefined;
    // Not in a batch: the cols frame must empty the grid before the rows come, or its rows keep the old signals.
    if (tree()) {
      // The tree order is the table's default order: a column sort would scramble it.
      if (m.sort().col !== "") m.clear(false);
      m.apply({ id: "", t: "cols", cols: TREE_COLS });
      m.apply({ id: "", t: "rows", rows: treeRows(treeData()) });
    } else {
      m.apply({ id: "", t: "cols", cols: USERS_COLS });
      m.apply({ id: "", t: "rows", rows: userRows(users()) });
    }
    if (uid === undefined && user === undefined) return;
    const t = byUid();
    const isUser = (row: Row) => {
      const tr = t.get(row.uid);
      return tr?.kind === "user" ? tr.user.username === user : row.uid === user;
    };
    m.selectKeyWhere((row) => row.uid === uid || (user !== undefined && isUser(row)));
  }

  function load(background = true) {
    if (!isAdmin(env.me)) return;
    if (inflight) {
      // A read that started before a change may show the old state: read again when it ends.
      if (!background) reread = true;
      return;
    }
    inflight = true;
    // In a cluster the groups are the chart's (no groups API): the flat list, without an error.
    const readGroups: Promise<{ groups: AdminGroup[] } | { error: string } | { managed: true }> = env.me.inCluster
      ? Promise.resolve({ managed: true })
      : listGroups({ background }).then((r) => ({ groups: r.groups }), (e: unknown) => ({ error: errorText(e) }));
    Promise.all([listUsers({ background }), readGroups])
      .then(([r, g]) => {
        if (!alive) return;
        batch(() => {
          setUsers(r.users);
          setGroups(r.groups);
          setGlist("groups" in g ? g.groups : null);
        });
        rebuild();
        first = false;
        setErr("error" in g ? `cannot read the groups (showing the flat list): ${g.error}` : null);
      })
      .catch((e) => {
        if (!alive) return;
        setErr(`cannot read the accounts: ${errorText(e)}`);
        if (first) m.apply({ id: "", t: "rows", rows: [] });
        first = false;
      })
      .finally(() => {
        inflight = false;
        if (reread && alive) {
          reread = false;
          load(false);
        }
      });
  }
  m.clear(false);
  load(false);
  const timer = setInterval(load, REFRESH_MS);
  onCleanup(() => {
    alive = false;
    clearInterval(timer);
  });
  focusGrid();

  function close() {
    setDlg(null);
    focusGrid();
  }

  /** Runs a change with the step-up retry, then re-reads the table. */
  async function change(what: string, fn: () => Promise<unknown>, done?: string) {
    try {
      await withStepUp(fn);
      if (done) env.flash(done);
    } catch (e) {
      env.flash(adminError(what, e), "err");
    }
    load(false);
  }

  /** The selected user, unless it is the caller's own account. */
  function target(what: string): AdminUser | undefined {
    const c = cur();
    if (!c) return undefined;
    if (!c.user) {
      env.flash(`${what}: the cursor is on a group; pick one of its users`, "warn");
      return undefined;
    }
    if (c.user.self) {
      env.flash(`${what}: not on your own account (ask another admin; :passwd changes your password)`, "warn");
      return undefined;
    }
    return c.user;
  }

  /** The group under the cursor (the group row, or the group a user is listed under). */
  function groupHere(what: string): AdminGroup | undefined {
    const g = cur()?.group;
    if (!g) env.flash(`${what}: ${tree() ? "select a group or one of its users" : "this is the flat list; press v for the groups tree"}`, "warn");
    return g;
  }

  function confirm(d: Omit<Extract<Dlg, { k: "confirm" }>, "k">) {
    setDlg({ k: "confirm", ...d });
  }

  function setOpen(group: AdminGroup, open: boolean, onGroup = false) {
    if (open === !collapsed().has(group.name)) return;
    if (onGroup) want = groupUid(group.name);
    setCollapsed(withOpen(collapsed(), group.name, open));
    rebuild();
  }

  function switchMode() {
    const c = cur();
    const prev = { uid: undefined as string | undefined, user: c?.user?.username };
    if (!tree() && glist() === null) {
      env.flash("the groups could not be read: showing the flat list", "warn");
      return;
    }
    // From the tree to the flat list the cursor stays on the user (or the first row for a group).
    setWantTree(!wantTree());
    rebuild(prev);
    env.flash(tree() ? "groups tree" : "flat list of users");
  }

  function act(b: Binding) {
    if (b.action.startsWith("sort") && tree()) return env.flash("the groups tree keeps its order; press v for the flat list, which sorts", "warn");
    if (tableKeys(env, m, b)) return;
    if (env.me.inCluster && isGroupAction(b.action)) return env.flash(MANAGED_GROUPS_TEXT, "warn");
    let u: AdminUser | undefined;
    let g: AdminGroup | undefined;
    switch (b.action) {
      case "userAdd": {
        const here = cur()?.group?.name;
        const initial = here && groups().includes(here) ? [here] : ["k9w:viewer"].filter((x) => groups().includes(x));
        return setDlg({ k: "add", initial });
      }
      case "select": {
        // Enter on a group row folds it; on a user, edits the groups.
        const c = cur();
        if (c?.group && !c.user) return setOpen(c.group, collapsed().has(c.group.name));
        if ((u = target("edit groups"))) setDlg({ k: "groups", u });
        return;
      }
      case "userGroups":
        if ((u = target("edit groups"))) setDlg({ k: "groups", u });
        return;
      case "treeToggle":
        return switchMode();
      case "collapse":
      case "expand": {
        if (!tree()) return;
        const c = cur();
        if (!c?.group) return;
        // Collapsing from a user row folds its group and puts the cursor on the group.
        return setOpen(c.group, b.action === "expand", !c.user);
      }
      case "groupAdd":
        return setDlg({ k: "group" });
      case "groupMembers":
        if ((g = groupHere("add members"))) setDlg({ k: "members", g });
        return;
      case "memberRemove": {
        if (!tree()) return env.flash("remove from group: this is the flat list; press v for the groups tree", "warn");
        const c = cur();
        if (c?.group && !c.user) return env.flash("remove from group: the cursor is on a group; pick one of its users", "warn");
        if (!(u = target("remove from group")) || !c?.group) return;
        const name = u.username;
        const gname = c.group.name;
        return confirm({
          title: "Remove from group",
          label: "Remove",
          message: (
            <p>
              Remove <b>{name}</b> from <b>{gname}</b>? Their sessions end and they sign in again without the access this group gives. The account stays.
            </p>
          ),
          run: () => change("remove from group", () => groupMembers(gname, { remove: [name] }), `${name} removed from ${gname}; their sessions ended`),
        });
      }
      case "groupDelete": {
        if (!(g = groupHere("delete group"))) return;
        const name = g.name;
        if (g.builtin) return env.flash(`delete group: ${name} is built into k9w and stays`, "warn");
        if (g.members.length > 0) {
          return env.flash(`delete group: ${name} still has ${g.members.length} member${g.members.length === 1 ? "" : "s"} (${g.members.join(", ")}); remove them first (-)`, "warn");
        }
        return confirm({
          title: "Delete group",
          label: "Delete",
          danger: true,
          typeName: name,
          message: (
            <p>
              Delete the group <b>{name}</b>? k9w removes it from the allowed groups and deletes the RBAC bindings it made for it (labelled managed-by k9w). Bindings made by other means stay.
            </p>
          ),
          run: () => change("delete group", () => deleteGroup(name), `group ${name} deleted`),
        });
      }
      case "userToggle":
        if (!(u = target(selected()?.disabled ? "enable" : "disable"))) return;
        if (u.disabled) {
          const name = u.username;
          return void change("enable", () => patchUser(name, { disabled: false }), `${name} enabled: they can sign in again`);
        }
        return confirm({
          title: "Disable user",
          label: "Disable",
          danger: true,
          message: (
            <p>
              Disable <b>{u.username}</b>? Their sessions end at once and they cannot sign in until enabled again (<b>s</b>).
            </p>
          ),
          run: () => change("disable", () => patchUser(u!.username, { disabled: true }), `${u!.username} disabled`),
        });
      case "userPassword":
        if (!(u = target("reset password"))) return;
        return confirm({
          title: "Reset password",
          label: "Reset",
          message: (
            <p>
              Make a new one-time password for <b>{u.username}</b>? The old one stops working and their sessions end. Two-factor sign-in stays as it is.
            </p>
          ),
          run: async () => {
            const name = u!.username;
            try {
              const r = await withStepUp(() => userOp(name, "reset-password"));
              if (r.password) setDlg({ k: "password", user: name, password: r.password, created: false });
            } catch (e) {
              env.flash(adminError("reset password", e), "err");
            }
            load(false);
          },
        });
      case "userReset2fa":
        if (!(u = target("reset 2FA"))) return;
        return confirm({
          title: "Reset two-factor",
          label: "Reset 2FA",
          danger: true,
          message: (
            <p>
              Remove the authenticator and the recovery codes of <b>{u.username}</b>? Their sessions end; at the next sign-in they set up a new
              authenticator. Do this when they lost their phone.
            </p>
          ),
          run: () => change("reset 2FA", () => userOp(u!.username, "reset-2fa"), `${u!.username}: two-factor removed, they set it up again at the next sign-in`),
        });
      case "userRevoke":
        if (!(u = target("end sessions"))) return;
        return confirm({
          title: "End sessions",
          label: "End sessions",
          message: (
            <p>
              Sign <b>{u.username}</b> out everywhere? Their password and two-factor stay; they just sign in again.
            </p>
          ),
          run: () => change("end sessions", () => userOp(u!.username, "revoke-sessions"), `${u!.username} signed out everywhere`),
        });
      case "userDelete":
        if (!(u = target("delete"))) return;
        return confirm({
          title: "Delete user",
          label: "Delete",
          danger: true,
          typeName: u.username,
          message: (
            <p>
              Delete the account <b>{u.username}</b>? Their sessions end and the account is gone; a new account with this name starts from scratch.
            </p>
          ),
          run: () => change("delete", () => deleteUser(u!.username), `user ${u!.username} deleted`),
        });
    }
  }

  // ---- the mouse: the same actions, through act, as the keys ----

  /** Runs an action as the key would, on the row of the button (the cursor moves there first). */
  function onRow(uid: string, action: Action) {
    m.selectKeyWhere((r) => r.uid === uid);
    act({ action } as Binding);
  }

  /** The buttons of one row: what the keys do to a user or a group, as small buttons. */
  function rowItems(uid: string): BarItem[] {
    if (!isAdmin(env.me)) return [];
    const t = tree() ? byUid().get(uid) : undefined;
    const user = t ? (t.kind === "user" ? t.user : undefined) : users().find((u) => u.username === uid);
    const go = (action: Action) => () => onRow(uid, action);
    if (user) {
      // Nothing is allowed on your own account: the server refuses it, so no buttons.
      if (user.self) return [];
      return [
        { key: "e", label: "groups", title: "Edit groups (e)", onClick: go("userGroups") },
        { key: "p", label: "passwd", title: "Reset password (p)", onClick: go("userPassword") },
        { key: "t", label: "2fa", title: "Reset 2FA (t)", onClick: go("userReset2fa") },
        { key: "x", label: "signout", title: "End sessions (x)", onClick: go("userRevoke") },
        { key: "s", label: user.disabled ? "enable" : "disable", title: `${user.disabled ? "Enable" : "Disable"} (s)`, onClick: go("userToggle") },
        { key: "-", label: "remove", title: "Remove from this group (-)", hidden: !t, onClick: go("memberRemove"), danger: true },
        { key: "^d", label: "delete", title: "Delete the account (ctrl-d)", onClick: go("userDelete"), danger: true },
      ];
    }
    if (!t || t.kind !== "group") return [];
    const g = t.group;
    return [
      { key: "m", label: "add member", title: "Add members to the group (m)", onClick: go("groupMembers") },
      { key: t.open ? "h" : "l", label: t.open ? "fold" : "unfold", title: t.open ? "Collapse (h)" : "Expand (l)", onClick: go(t.open ? "collapse" : "expand") },
      {
        key: "D",
        label: "delete",
        title: g.members.length > 0 ? `${g.name} still has members: remove them first` : "Delete the group (D)",
        hidden: !!g.builtin,
        disabled: g.members.length > 0,
        danger: true,
        onClick: go("groupDelete"),
      },
    ];
  }

  /** The toolbar: what is not about one row. */
  const barItems = (): BarItem[] => {
    const admin = isAdmin(env.me);
    const here = cur();
    return [
      { key: "a", label: "New user", disabled: !admin, onClick: () => act({ action: "userAdd" } as Binding) },
      { key: "n", label: "New group", disabled: !admin, onClick: () => act({ action: "groupAdd" } as Binding) },
      {
        key: "m",
        label: "Add member",
        disabled: !admin || !here?.group,
        title: here?.group ? `Add members to ${here.group.name} (m)` : "Select a group (or one of its users) first",
        onClick: () => act({ action: "groupMembers" } as Binding),
      },
      {
        key: "v",
        label: tree() ? "Flat list" : "Groups tree",
        disabled: !tree() && glist() === null,
        title: "Switch between the groups tree and the flat list (v)",
        onClick: () => act({ action: "treeToggle" } as Binding),
      },
      { key: "/", label: "Filter", onClick: () => pressKey("/") },
      { label: "Refresh", title: "Read the accounts again", onClick: () => load(false) },
    ];
  };

  createEffect(() =>
    env.setView({
      ctxs: isAdmin(env.me) ? ["global", "nav", "table", "users"] : ["global", "nav", "table"],
      labels: { select: tree() ? "Fold group / Edit groups" : "Edit groups" },
      helpTitle: "Users",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
    }),
  );

  const cellClass = (col: string, text: string): string | undefined => {
    if (!tree()) return undefined;
    if (col === "NAME") return text.startsWith(OPEN) || text.startsWith(CLOSED) ? "grp" : "tree-user";
    if (col === "ACCESS") return accessClass(text);
    return undefined;
  };

  return (
    <>
      <TableFrame
        m={m}
        title="Users"
        label={tree() ? "Groups and their users" : "User accounts"}
        error={err()}
        cellClass={cellClass}
        bar={<AdminBar label="Users actions" items={barItems()} />}
        rowActions={(uid) => <RowActions label="Row actions" items={rowItems(uid)} />}
        onActivate={() => act({ action: "select" } as Binding)}
      />
      <Show when={dlg()} keyed>
        {(d) =>
          d.k === "add" ? (
            <UserDialog
              groups={groups()}
              initial={d.initial}
              existing={users().map((u) => u.username)}
              onCancel={close}
              onSave={(name, gs, typed) => {
                setDlg(null);
                void (async () => {
                  try {
                    const r = await withStepUp(() => createUser(name, gs, typed));
                    if (r.password) setDlg({ k: "password", user: name, password: r.password, created: true });
                    else env.flash(`${name} created with the password you typed; they must change it at the first sign-in`);
                  } catch (e) {
                    env.flash(adminError("add user", e), "err");
                    focusGrid();
                  }
                  load(false);
                })();
              }}
            />
          ) : d.k === "groups" ? (
            <UserDialog
              name={d.u.username}
              groups={groups()}
              initial={d.u.groups}
              existing={[]}
              onCancel={close}
              onSave={(name, gs) => {
                close();
                void change("edit groups", () => patchUser(name, { groups: gs }), `${name}: groups ${gs.join(", ")}; their sessions ended`);
              }}
            />
          ) : d.k === "group" ? (
            <GroupDialog
              existing={groups()}
              onCancel={close}
              onSave={async (name, role, namespaces) => {
                try {
                  await withStepUp(() => createGroup(name, role, namespaces));
                } catch (e) {
                  return inlineError(e);
                }
                want = groupUid(name);
                close();
                env.flash(`group ${name} created: ${role} ${namespaces.length === 0 ? "on the whole cluster" : `in ${namespaces.join(", ")}`}`);
                load(false);
                return null;
              }}
            />
          ) : d.k === "members" ? (
            <MembersDialog
              group={d.g.name}
              candidates={addableUsers(users(), d.g)}
              onCancel={close}
              onSave={(names) => {
                close();
                void change("add members", () => groupMembers(d.g.name, { add: names }), `${names.join(", ")} added to ${d.g.name}; their sessions ended`);
              }}
            />
          ) : d.k === "confirm" ? (
            <ConfirmDialog
              title={d.title}
              confirmLabel={d.label}
              danger={d.danger}
              typeName={d.typeName}
              message={d.message}
              onCancel={close}
              onConfirm={() => {
                close();
                void d.run();
              }}
            />
          ) : (
            <PasswordShownDialog user={d.user} password={d.password} created={d.created} onClose={close} />
          )
        }
      </Show>
    </>
  );
}
