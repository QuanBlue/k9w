// :users — account and group administration for members of k9w:super-admin or k9w cluster admins (local mode). A k9s-style
// table: by default a tree, Group -> users (v toggles the flat list of accounts); every change
// is a key (or a header hint, or a button) that opens a dialog. Changes need a recent two-factor
// step-up, asked for by withStepUp. The table is re-read every few seconds, so changes made
// with `k9w user` show up too.

import { batch, createEffect, createMemo, createSignal, onCleanup, Show, type JSX } from "solid-js";
import {
  ApiError,
  CLUSTER_ADMIN_ONLY,
  type PromotedLink,
  type TelegramPairing,
  adminUnpairMattermost,
  adminUnpairTelegram,
  createGroup,
  createUser,
  deleteGroup,
  deleteUser,
  errorText,
  groupMembers,
  isAdmin,
  isSuperAdmin,
  listAdminClusters,
  listGroups,
  listTelegramPairings,
  listUsers,
  patchUser,
  signInStatus,
  type EnrollLink,
  userOp,
  waitText,
  type AdminCluster,
  type AdminGroup,
  type AdminUser,
  type SignInStatus,
} from "../api";
import { groupReachSummary, reachSummary } from "../access";
import { adminRoute } from "../admin";
import { isGroupAction, MANAGED_GROUPS_TEXT, presetSettingFocus } from "../adminSettings";
import { withStepUp } from "../auth/stepup";
import { EnrollLinkDialog, PromotedLinksDialog, ScopedUserDialog, UserDialog } from "../components/AccountDialogs";
import { BUILTIN_GROUPS, isBuiltinGroup } from "../roles";
import { RowActions, ToolbarActions, type BarItem } from "../components/AdminBar";
import { EditModal } from "../components/EditModal";
import { ConfirmDialog } from "../components/Dialogs";
import { GroupDialog, MembersDialog } from "../components/GroupDialogs";
import { RoleInfoDialog } from "../components/RoleInfoDialog";
import { accessClass, addableUsers, buildTree, chartGroups, CLOSED, groupUid, lastMembers, OPEN, sortGroupNames, TREE_COLS, treeRows, withOpen, type TreeRow } from "../groups";
import type { Action, Binding } from "../keys";
import { createTableModel } from "../table/model";
import type { Col, Row } from "../ws/protocol";
import { useEnv } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";
import { hasSecondFactor, userStatus, userStatusClass } from "./userStatus";

export { userStatus };

/**
 * Computes the next groups list when adding a user to gname: built-in roles (k9w:viewer, k9w:editor,
 * k9w:super-admin) are mutually exclusive levels, so adding to one replaces any prior built-in role
 * while preserving custom groups.
 */
export function groupsWithAddedMember(cur: readonly string[], gname: string): string[] {
  const replaceBuiltin = isBuiltinGroup(gname);
  return [...cur.filter((x) => x !== gname && (!replaceBuiltin || !isBuiltinGroup(x))), gname];
}

const REFRESH_MS = 5000;
/** A new group gets a custom access row, which can grant cluster-admin rights. */
const GROUP_CREATE_ADMIN_ONLY = "only members of k9w:super-admin can create a group (it gets a custom access row)";

/** The actions on an account, and on a group: the menu of a row offers only those of its kind. */
const USER_ACTIONS: readonly Action[] = ["userAdd", "userGroups", "userToggle", "userPassword", "userReset2fa", "userRevoke", "userUnlock", "userDelete", "memberRemove"];
const GROUP_ACTIONS: readonly Action[] = ["groupAdd", "groupMembers", "groupDelete"];

/** The route resource of the view: /ns/_/users. */
export const USERS_RES = "users";

export const USERS_COLS: Col[] = ["NAME", "GROUPS", "2FA", "RECOVERY CODES", "STATUS"].map((name) => ({ name, priority: 0 }));

/** Table rows; the row name is the username, the cell marks the caller's own account (*). waiting names the accounts with a sign-in wait. */
export function userRows(us: readonly AdminUser[], waiting?: ReadonlySet<string>): Row[] {
  return us.map((u) => ({
    uid: u.username,
    ns: "",
    name: u.username,
    cells: [
      u.self ? `${u.username}(*)` : u.username,
      u.groups.join(","),
      hasSecondFactor(u) ? "enrolled" : "not set up",
      u.recoveryCodes,
      userStatus(u) + (waiting?.has(u.username) ? ", sign-in wait" : ""),
    ],
  }));
}

/** The line of the bar about sign-in waits: who waits and why, the untrusted proxy; "" when all is well. */
export function signInLine(s: SignInStatus | null, now = Date.now()): string {
  if (!s) return "";
  const left = (t?: string) => (t ? waitText(Math.max(1, Math.ceil((Date.parse(t) - now) / 1000))) : "");
  const parts = s.delayed.map((d) => {
    const why: string[] = [];
    if (d.addresses > 0) why.push(d.addresses === 1 ? "1 address" : `${d.addresses} addresses`);
    if (d.devices > 0) why.push(d.devices === 1 ? "1 known device" : `${d.devices} known devices`);
    if (d.overCap) why.push(`over ${s.cap} failures per ${s.capPer === "1h0m0s" ? "hour" : s.capPer}: new devices wait ${left(d.capUntil)}`);
    else if (d.until) why.push(`${left(d.until)} left`);
    return `${d.username} (${why.join(", ")})`;
  });
  if (s.unknownNames > 0) parts.push(s.unknownNames === 1 ? "1 name that is not an account" : `${s.unknownNames} names that are not accounts`);
  return parts.length ? `Sign-in waits: ${parts.join("; ")}. u clears the waits of the account under the cursor.` : "";
}

/** The line about passkeys that stopped working because k9w's host name changed; "" when none did. */
export function passkeyHostLine(s: SignInStatus | null): string {
  const p = s?.passkeys;
  if (!p || p.orphaned === 0) return "";
  const stranded = p.stranded ?? [];
  const who = stranded.length ? ` No second factor left, reset two-factor (t): ${stranded.join(", ")}.` : "";
  return `${p.orphaned} passkey${p.orphaned === 1 ? "" : "s"} made for another host name cannot be used at ${p.rpId || "this address"}.${who}`;
}

type Dlg =
  | { k: "promoted"; links: PromotedLink[] }
  | { k: "add"; initial: string[] }
  | { k: "addScoped" }
  | { k: "groups"; u: AdminUser }
  | { k: "group" }
  | { k: "members"; g: AdminGroup }
  | { k: "confirm"; title: string; message: JSX.Element; label: string; danger?: boolean; typeName?: string; run: () => Promise<void> }
  | { k: "link"; user: string; link: EnrollLink; created: boolean };

/** The row under the cursor: a user (with its group in the tree) or a group. */
interface Cur {
  user?: AdminUser;
  group?: AdminGroup;
}

/** What the API refusals mean for an admin, in words. */
function adminError(what: string, e: unknown): string {
  if (e instanceof ApiError) {
    if (e.code === "groups_managed") return `${what}: ${MANAGED_GROUPS_TEXT}`;
    if (e.code === "stepup_required") return `${what}: cancelled, it needs a two-factor verification`;
    if (e.code === "admin_required") return `${what}: only members of k9w:super-admin can do this`;
    if (e.code === "self_change") return `${what}: not on your own account (ask another admin; :passwd changes your password)`;
    if (e.code === "last_group") return `${what}: that would leave the user in no group; add them to another group first`;
    return `${what}: ${e.message}`;
  }
  return `${what}: ${errorText(e)}`;
}

/** The same refusals, as the line inside a dialog. */
function inlineError(e: unknown): string {
  if (e instanceof ApiError && e.code === "stepup_required") return "cancelled, it needs a two-factor verification";
  return errorText(e);
}

export function UsersView(): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [err, setErr] = createSignal<string | null>(isAdmin(env.me) ? null : "account administration is for members of k9w:super-admin and k9w cluster admins, in local mode");
  const [users, setUsers] = createSignal<AdminUser[]>([]);
  const [groups, setGroups] = createSignal<string[]>([]);
  /** A k9w cluster admin: the accounts with rights on its clusters, no groups (the server sends none). */
  const scoped = !isSuperAdmin(env.me);
  /** Groups the caller may not give or change; empty (groups are for super-admins, and a cluster admin has none to give). */
  const [lockedGroups, setLockedGroups] = createSignal<string[]>([]);
  const anyLocked = () => lockedGroups().length > 0 || users().some((u) => u.locked);
  /** The clusters with their access tables, for the read-only "reach" line; empty when they could not be read. */
  const [clusters, setClusters] = createSignal<AdminCluster[]>([]);
  /** The groups with members and bindings; null when they could not be read (then the flat list shows). */
  const [glist, setGlist] = createSignal<AdminGroup[] | null>(null);
  const [wantTree, setWantTree] = createSignal(true);
  /** Collapsed groups, kept while the view lives; every group starts expanded. */
  const [collapsed, setCollapsed] = createSignal<ReadonlySet<string>>(new Set());
  const [dlg, setDlg] = createSignal<Dlg | null>(null);
  /** The sign-in waits; null when they could not be read. */
  const [signin, setSignin] = createSignal<SignInStatus | null>(null);
  /** Confirmed Telegram pairings by username (super-admins only); empty when unavailable. */
  const [pairings, setPairings] = createSignal<Record<string, TelegramPairing>>({});
  const waiting = createMemo(() => new Set((signin()?.delayed ?? []).map((d) => d.username)));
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

  /** Which clusters, with which role and namespaces, the account (or the group) under the cursor reaches. */
  const reachLine = (): string => {
    const c = cur();
    if (!c || clusters().length === 0) return "";
    if (c.user) return `${c.user.username}: ${reachSummary(clusters(), c.user.username, c.user.groups)}`;
    return c.group ? `group ${c.group.name}: ${groupReachSummary(clusters(), c.group.name)}` : "";
  };

  /** Puts the table in step with the data and the mode, keeping the cursor on its row. */
  function rebuild(prev?: { uid?: string; user?: string }) {
    const uid = want ?? prev?.uid ?? m.selectedKey();
    const user = prev?.user;
    want = undefined;
    // Not in a batch: the cols frame must empty the grid before the rows come, or its rows keep the old signals.
    if (tree()) {
      // A column sort keeps the tree: groups sort among themselves, users within their group (Row.parent).
      m.apply({ id: "", t: "cols", cols: TREE_COLS });
      m.apply({ id: "", t: "rows", rows: treeRows(treeData()) });
    } else {
      m.apply({ id: "", t: "cols", cols: USERS_COLS });
      m.apply({ id: "", t: "rows", rows: userRows(users(), waiting()) });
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
    // In a cluster the groups are the chart's (no groups API): the tree is built here from the chart's
    // groups and the accounts, read-only. A k9w cluster admin has no groups to manage: the flat list.
    const readGroups: Promise<{ groups: AdminGroup[] } | { error: string } | { managed: true } | { chart: true }> = scoped
      ? Promise.resolve({ managed: true })
      : env.me.inCluster
        ? Promise.resolve({ chart: true })
        : listGroups({ background }).then((r) => ({ groups: r.groups }), (e: unknown) => ({ error: errorText(e) }));
    // Only for the reach line: a failure leaves it empty, it is not an error of this view.
    listAdminClusters({ background }).then((r) => alive && setClusters(r.clusters), () => {});
    // The sign-in waits, for the bar and the STATUS column (super-admins only); a failure leaves them out.
    (scoped ? Promise.reject(new Error("super-admins only")) : signInStatus({ background })).then(
      (r) => {
        if (!alive) return;
        setSignin(r);
        // While the accounts are read, their rebuild shows the waits (and keeps the cursor target).
        if (!first && !inflight) rebuild();
      },
      () => alive && setSignin(null),
    );
    if (!scoped) {
      listTelegramPairings({ background }).then(
        (r) => alive && setPairings(r.pairings ?? {}),
        () => alive && setPairings({}),
      );
    }
    Promise.all([listUsers({ background }), readGroups])
      .then(([r, g]) => {
        if (!alive) return;
        batch(() => {
          setUsers(r.users);
          setGroups(sortGroupNames(r.groups));
          setLockedGroups(r.lockedGroups ?? []);
          setGlist("groups" in g ? g.groups : "chart" in g ? chartGroups(r.users, r.groups) : null);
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

  /** change() for a change of groups: shows the new links of the accounts it gave rights to. */
  /**
   * Adds or removes members of a group. In a cluster the groups are the chart's and have no API
   * of their own: the change is made on each user's groups, which the server allows.
   */
  async function membersChange(gname: string, ch: { add?: string[]; remove?: string[] }): Promise<{ promoted?: PromotedLink[] }> {
    if (!env.me.inCluster) return groupMembers(gname, ch);
    const promoted: PromotedLink[] = [];
    const byName = new Map(users().map((u) => [u.username, u] as const));
    for (const name of ch.add ?? []) {
      const u = byName.get(name);
      if (!u) continue;
      const next = groupsWithAddedMember(u.groups, gname);
      if (next.length === u.groups.length && next.every((g, i) => g === u.groups[i])) continue;
      promoted.push(...((await patchUser(name, { groups: next })).promoted ?? []));
    }
    for (const name of ch.remove ?? []) {
      const u = byName.get(name);
      if (!u || !u.groups.includes(gname)) continue;
      promoted.push(...((await patchUser(name, { groups: u.groups.filter((x) => x !== gname) })).promoted ?? []));
    }
    return { promoted };
  }

  async function changeGroups(what: string, fn: () => Promise<{ promoted?: PromotedLink[] }>, done: string) {
    let links: PromotedLink[] | undefined;
    await change(what, async () => (links = (await fn()).promoted), done);
    if (links?.length) setDlg({ k: "promoted", links });
  }

  // The add-user dialog and its link, over the members dialog. They live outside
  // it: closing that one while the account is made must not lose the link.
  const [sub, setSub] = createSignal<{ k: "add"; group: string } | { k: "link"; user: string; link: EnrollLink } | null>(null);
  const [added, setAdded] = createSignal<string[]>([]);
  const [creating, setCreating] = createSignal(false);
  /** The group whose rights are shown, over whatever dialog asked. */
  const [about, setAbout] = createSignal<string | null>(null);

  /** The group of the row under the cursor, else the first one. */
  function showRoles() {
    const c = cur();
    const g = c?.group?.name ?? c?.user?.groups[0] ?? groups()[0] ?? BUILTIN_GROUPS[0];
    if (g) setAbout(g);
  }

  async function createMember(group: string, name: string, gs: string[]) {
    setSub(null);
    setCreating(true);
    try {
      const r = await withStepUp(() => createUser(name, gs));
      if (gs.includes(group)) setAdded((a) => [...a, name]);
      else env.flash(`${name} created, not in ${group}`, "warn");
      setSub({ k: "link", user: name, link: r.enroll });
    } catch (e) {
      env.flash(adminError("add user", e), "err");
    }
    setCreating(false);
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
    if (c.user.locked) {
      env.flash(`${what}: ${c.user.username}: ${CLUSTER_ADMIN_ONLY}`, "warn");
      return undefined;
    }
    return c.user;
  }

  /** The group whose row is under the cursor; on a user row the group actions do nothing but say so. */
  function groupHere(what: string): AdminGroup | undefined {
    const c = cur();
    if (c?.group && !c.user) return c.group;
    env.flash(`${what}: ${tree() ? "select a group" : "this is the flat list; press v for the groups tree"}`, "warn");
    return undefined;
  }

  /** The right-click menu of the row under the cursor: a user's actions or a group's, never both. */
  function rowMenu(): { hidden: readonly Action[]; labels: Partial<Record<Action, string>> } {
    const c = cur();
    if (c?.group && !c.user) {
      const hidden: Action[] = [...USER_ACTIONS];
      if (env.me.inCluster) hidden.push("groupAdd");
      if (c.group.builtin || c.group.chart) hidden.push("groupDelete");
      return { hidden, labels: { select: collapsed().has(c.group.name) ? "Unfold group" : "Fold group" } };
    }
    // A user's row: Edit (Enter) opens the edit modal, which has the other actions; their keys still work.
    const hidden: Action[] = [...GROUP_ACTIONS, ...USER_ACTIONS.filter((a) => a !== "userRevoke" && a !== "userDelete")];
    return { hidden, labels: { select: "Edit" } };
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
    if (tableKeys(env, m, b)) return;
    if (env.me.inCluster && isGroupAction(b.action)) return env.flash(MANAGED_GROUPS_TEXT, "warn");
    let u: AdminUser | undefined;
    let g: AdminGroup | undefined;
    switch (b.action) {
      case "roleInfo":
        return showRoles();
      case "userAdd": {
        if (scoped) return setDlg({ k: "addScoped" });
        const here = cur()?.group?.name;
        const usable = (x: string) => groups().includes(x) && !lockedGroups().includes(x);
        // A custom group under the cursor is preselected (alone); otherwise the lowest role, viewer.
        const initial = here && usable(here) && !BUILTIN_GROUPS.includes(here as (typeof BUILTIN_GROUPS)[number]) ? [here] : ["k9w:viewer"].filter(usable);
        return setDlg({ k: "add", initial });
      }
      case "select": {
        // Enter on a group row folds it; on a user, opens the user's edit modal.
        const c = cur();
        if (c?.group && !c.user) return setOpen(c.group, collapsed().has(c.group.name));
        if (c?.user?.self) return void target("edit");
        if (c?.user) setEditing(String(m.selectedKey()));
        return;
      }
      case "userGroups":
        if (scoped) return env.flash("edit groups: groups are for members of k9w:super-admin to give", "warn");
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
        if (scoped) return env.flash(`new group: ${GROUP_CREATE_ADMIN_ONLY}`, "warn");
        return setDlg({ k: "group" });
      case "groupMembers":
        if (scoped) return env.flash("add members: groups are for members of k9w:super-admin", "warn");
        if (!(g = groupHere("add members"))) return;
        if (lockedGroups().includes(g.name)) return env.flash(`add members: ${g.name}: ${CLUSTER_ADMIN_ONLY}`, "warn");
        setAdded([]);
        return setDlg({ k: "members", g });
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
          run: () => change("remove from group", () => membersChange(gname, { remove: [name] }), `${name} removed from ${gname}; their sessions ended`),
        });
      }
      case "groupDelete": {
        if (!(g = groupHere("delete group"))) return;
        const name = g.name;
        if (g.builtin) return env.flash(`delete group: ${name} is built into k9w and stays`, "warn");
        if (lockedGroups().includes(name)) return env.flash(`delete group: ${name}: ${CLUSTER_ADMIN_ONLY}`, "warn");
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
              Make a one-time link with which <b>{u.username}</b> chooses a new password? The old password stops working and their sessions end. Two-factor
              sign-in stays as it is.
            </p>
          ),
          run: async () => {
            const name = u!.username;
            try {
              const r = await withStepUp(() => userOp(name, "reset-password"));
              if (r.enroll) setDlg({ k: "link", user: name, link: r.enroll, created: false });
            } catch (e) {
              env.flash(adminError("reset password", e), "err");
            }
            load(false);
          },
        });
      case "userReset2fa":
        if (!(u = target("reset 2FA"))) return;
        {
          const paired = pairings()[u.username];
          const hasChat = Boolean(paired && ((paired.tgUserId ?? 0) > 0 || paired.mmUserId));
          return confirm({
            title: "Reset two-factor",
            label: "Reset 2FA",
            danger: true,
            message: (
              <p>
                Remove the authenticator, the passkeys and the recovery codes of <b>{u.username}</b>? Their sessions end; at the next sign-in they set up a
                second factor again. Do this when they lost their phone or security key.
                {hasChat ? " Their chat pairing stays linked, but private Secret viewing needs a new TOTP authenticator (passkeys cannot be used in chat)." : ""}
              </p>
            ),
            run: () => change("reset 2FA", () => userOp(u!.username, "reset-2fa"), `${u!.username}: two-factor removed, they set it up again at the next sign-in`),
          });
        }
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
      case "userUnlock":
        if (!(u = target("clear sign-in waits"))) return;
        return confirm({
          title: "Clear sign-in waits",
          label: "Clear",
          message: (
            <p>
              Let <b>{u.username}</b> sign in again at once, from every address and device? Do this when you know the failed sign-ins were theirs. If
              someone else is guessing the password, the waits start again.
            </p>
          ),
          run: () => change("clear sign-in waits", () => userOp(u!.username, "unlock"), `${u!.username}: sign-in waits cleared`),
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

  /** The user of a row (in the tree, a member row; in the flat list, the account), and its tree row. */
  function rowUser(uid: string): { user?: AdminUser; t?: TreeRow } {
    const t = tree() ? byUid().get(uid) : undefined;
    return { user: t ? (t.kind === "user" ? t.user : undefined) : users().find((u) => u.username === uid), t };
  }

  function askUnpairTelegram(u: AdminUser) {
    const p = pairings()[u.username];
    if (!p || !(p.tgUserId && p.tgUserId > 0)) return;
    setEditing(null);
    confirm({
      title: "Unpair Telegram",
      label: "Unpair",
      danger: true,
      message: (
        <p>
          Unpair Telegram account <b>{p.tgName || (p.tgUsername ? `@${p.tgUsername}` : p.tgUserId)}</b> (ID <code>{p.tgUserId}</code>) from <b>{u.username}</b>? Any active
          Telegram private-chat session and pending Secret links end at once.{p.mmUserId ? " Their Mattermost pairing is kept." : ""}
        </p>
      ),
      run: () => change("unpair Telegram", () => adminUnpairTelegram(u.username), `${u.username}: Telegram unpaired`),
    });
  }

  function askUnpairMattermost(u: AdminUser) {
    const p = pairings()[u.username];
    if (!p || !p.mmUserId) return;
    setEditing(null);
    confirm({
      title: "Unpair Mattermost",
      label: "Unpair",
      danger: true,
      message: (
        <p>
          Unpair Mattermost account <b>{p.mmUsername ? `@${p.mmUsername}` : p.mmUserId}</b> (ID <code>{p.mmUserId}</code>) from <b>{u.username}</b>? Any active
          Mattermost direct-message session and pending Secret links end at once.{p.tgUserId && p.tgUserId > 0 ? " Their Telegram pairing is kept." : ""}
        </p>
      ),
      run: () => change("unpair Mattermost", () => adminUnpairMattermost(u.username), `${u.username}: Mattermost unpaired`),
    });
  }

  /** The actions on a user row, in its edit modal: what the keys do to the user. */
  function userItems(uid: string): BarItem[] {
    const { user, t } = rowUser(uid);
    if (!user || user.self) return [];
    const go = (action: Action) => () => onRow(uid, action);
    const p = pairings()[user.username];
    const hasTg = Boolean(p && p.tgUserId && p.tgUserId > 0);
    const hasMm = Boolean(p && p.mmUserId);
    const items: BarItem[] = [
      { key: "e", label: "edit groups", title: scoped ? "Groups are for members of k9w:super-admin" : "Edit groups (e)", disabled: scoped, onClick: go("userGroups") },
      { key: "p", label: "reset password", title: "Reset password (p)", onClick: go("userPassword") },
      { key: "t", label: "reset 2FA", title: "Reset 2FA (t)", onClick: go("userReset2fa") },
      { key: "x", label: "end sessions", title: "End sessions (x)", onClick: go("userRevoke") },
      { key: "u", label: "clear sign-in waits", title: "Clear sign-in waits (u)", hidden: !waiting().has(user.username), onClick: go("userUnlock") },
      { key: "c", label: "unpair Telegram", title: "Unpair Telegram account (c)", hidden: scoped || !hasTg, danger: true, onClick: () => askUnpairTelegram(user) },
      { key: "m", label: "unpair Mattermost", title: "Unpair Mattermost account (m)", hidden: scoped || !hasMm, danger: true, onClick: () => askUnpairMattermost(user) },
      { key: "s", label: user.disabled ? "enable" : "disable", title: `${user.disabled ? "Enable" : "Disable"} (s)`, onClick: go("userToggle") },
      { key: "-", label: t ? `remove from ${t.group.name}` : "remove from group", title: "Remove from this group (-)", hidden: !t, onClick: go("memberRemove"), danger: true },
      { key: "^d", label: "delete", title: "Delete the account (ctrl-d)", onClick: go("userDelete"), danger: true },
    ];
    // Shown, but off, with the reason: the server refuses each of them.
    return user.locked ? items.map((i) => ({ ...i, disabled: true, title: CLUSTER_ADMIN_ONLY })) : items;
  }

  /** The row whose edit modal is open; null when none is. */
  const [editing, setEditing] = createSignal<string | null>(null);
  // The account went away (deleted elsewhere) or the mode changed under it: no modal for it.
  createEffect(() => {
    const e = editing();
    if (e !== null && !rowUser(e).user) setEditing(null);
  });

  /** Top toolbar actions: create user (a), in local super-admin mode create group (n), and the tree or flat view (v). */
  function toolbar(): BarItem[] {
    return [
      { key: "a", label: "create user", title: "Create a new user account (a)", onClick: () => act({ action: "userAdd" } as Binding) },
      { key: "n", label: "create group", title: "Create a new group (n)", hidden: scoped || !!env.me.inCluster, onClick: () => act({ action: "groupAdd" } as Binding) },
      {
        key: "v",
        label: tree() ? "view: tree" : "view: flat",
        title: tree() ? "Switch to the flat list of users (v)" : "Switch to the groups tree (v)",
        hidden: glist() === null,
        onClick: switchMode,
      },
    ];
  }

  /** The buttons of one row: one edit button on a user, the group's own buttons on a group. */
  function rowItems(uid: string): BarItem[] {
    if (!isAdmin(env.me)) return [];
    const { user, t } = rowUser(uid);
    const go = (action: Action) => () => onRow(uid, action);
    if (user) {
      // Nothing is allowed on your own account: the server refuses it, so no button.
      if (user.self) return [];
      return [
        {
          label: "edit",
          title: `Edit user ${user.username}`,
          onClick: () => {
            m.selectKeyWhere((r) => r.uid === uid);
            setEditing(uid);
          },
        },
      ];
    }
    if (!t || t.kind !== "group") return [];
    const g = t.group;
    const off = lockedGroups().includes(g.name);
    return [
      { key: "i", label: "info", title: "What this group can do (i)", onClick: () => setAbout(g.name) },
      { key: "m", label: "add member", title: off ? CLUSTER_ADMIN_ONLY : "Add members to the group (m)", disabled: off, onClick: go("groupMembers") },
      {
        key: "D",
        label: "delete",
        title: off ? CLUSTER_ADMIN_ONLY : g.members.length > 0 ? `${g.name} still has members: remove them first` : "Delete the group (D)",
        // The chart's groups (in a cluster) are deleted with helm upgrade, not here.
        hidden: !!g.builtin || !!g.chart,
        disabled: off || g.members.length > 0,
        danger: true,
        onClick: go("groupDelete"),
      },
    ];
  }

  createEffect(() =>
    env.setView({
      ctxs: isAdmin(env.me) ? ["global", "nav", "table", "users"] : ["global", "nav", "table"],
      labels: { select: tree() ? "Fold group / Edit user" : "Edit user" },
      helpTitle: "Users",
      act,
      rowMenu,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
    }),
  );

  /** The member rows that end their group as shown: drawn `└─`, the others `├─` (CSS, so the glyph is not in the text the filter and sort read). */
  const lastKeys = createMemo(() => (tree() ? lastMembers(m.keys(), (k) => m.row(k)()?.parent) : new Set<string>()));

  const cellClass = (col: string, text: string, key: string): string | undefined => {
    if (!tree()) return undefined;
    if (col === "NAME") return text.startsWith(OPEN) || text.startsWith(CLOSED) ? "grp" : lastKeys().has(key) ? "tree-user last" : "tree-user";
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
        bar={
          <>
            {/* One line: create user / group actions, clusters reached, and Roles hint. */}
            <div class="adm-toolbar">
              <Show when={isAdmin(env.me)}>
                <ToolbarActions label="User actions" items={toolbar()} />
              </Show>
              <Show when={reachLine()}>
                {(t) => (
                  <div class="us-reach" role="status" aria-label="Clusters reached">
                    <b>Clusters:</b> {t()}
                  </div>
                )}
              </Show>
              <span class="role-hint">
                <button type="button" tabindex="-1" class="linklike" title="What each group and role can do (i)" onClick={showRoles}>
                  ⓘ Roles (i)
                </button>
              </span>
            </div>
            <Show when={signin()?.untrustedProxy}>
              {(p) => (
                <div class="us-warn" role="alert">
                  <b>Untrusted proxy:</b> {p().peer} sends X-Forwarded-For or Forwarded but is not in trusted-proxies, so every client behind it shares one
                  address.{" "}
                  <Show
                    when={env.me.inCluster}
                    fallback={
                      <>Add it to trusted-proxies (Admin &gt; Server &gt; trusted-proxies); until then its limit per address is relaxed.{" "}</>
                    }
                  >
                    Set <code>trustedProxies</code> in Helm values (<code>helm upgrade --set trustedProxies=…</code>); until then its limit per address is relaxed.{" "}
                  </Show>
                  <Show when={isSuperAdmin(env.me) && env.router?.navigate}>
                    <button
                      type="button"
                      class="btn banner-jump"
                      onClick={() => {
                        presetSettingFocus("trusted-proxies");
                        env.router.navigate(adminRoute("server"));
                      }}
                    >
                      {env.me.inCluster ? "Inspect in Server →" : "Open Server →"}
                    </button>
                  </Show>
                </div>
              )}
            </Show>
            <Show when={signInLine(signin())}>
              {(t) => (
                <div class="us-warn" role="status" aria-label="Sign-in waits">
                  {t()}
                </div>
              )}
            </Show>
            <Show when={passkeyHostLine(signin())}>
              {(t) => (
                <div class="us-warn" role="status" aria-label="Passkeys of another host name">
                  {t()}
                  <Show when={env.me.inCluster}>
                    {" "}
                    (Set <code>externalURL</code> in Helm values with <code>helm upgrade --set externalURL=…</code>.)
                  </Show>{" "}
                  <Show when={isSuperAdmin(env.me) && env.router?.navigate}>
                    <button
                      type="button"
                      class="btn banner-jump"
                      onClick={() => {
                        presetSettingFocus("external-url");
                        env.router.navigate(adminRoute("server"));
                      }}
                    >
                      {env.me.inCluster ? "Inspect in Server →" : "Open Server →"}
                    </button>
                  </Show>
                </div>
              )}
            </Show>
            <Show when={anyLocked()}>
              <div class="us-reach" role="note" aria-label="Cluster administrators">
                <b>k9w:super-admin only:</b> the accounts marked locked have rights you could not give (on another cluster, beyond viewer and editor in listed namespaces) or are administrators: they are read-only for you.
              </div>
            </Show>
          </>
        }
        rowActions={(uid) => <RowActions label="Row actions" items={rowItems(uid)} />}
        onActivate={() => act({ action: "select" } as Binding)}
      />
      <Show when={dlg()} keyed>
        {(d) =>
          d.k === "add" ? (
            <UserDialog
              onInfo={setAbout}
              groups={groups()}
              locked={lockedGroups()}
              initial={d.initial}
              existing={users().map((u) => u.username)}
              onCancel={close}
              onSave={(name, gs) => {
                setDlg(null);
                void (async () => {
                  try {
                    const r = await withStepUp(() => createUser(name, gs));
                    setDlg({ k: "link", user: name, link: r.enroll, created: true });
                  } catch (e) {
                    env.flash(adminError("add user", e), "err");
                    focusGrid();
                  }
                  load(false);
                })();
              }}
            />
          ) : d.k === "addScoped" ? (
            <ScopedUserDialog
              clusters={env.me.adminClusters ?? []}
              cluster={env.me.clusterId}
              existing={users().map((u) => u.username)}
              onCancel={close}
              onSave={(name, access) => {
                setDlg(null);
                void (async () => {
                  try {
                    const r = await withStepUp(() => createUser(name, [], access));
                    setDlg({ k: "link", user: name, link: r.enroll, created: true });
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
              onInfo={setAbout}
              name={d.u.username}
              groups={groups()}
              locked={lockedGroups()}
              initial={d.u.groups}
              existing={[]}
              onCancel={close}
              onSave={(name, gs) => {
                close();
                void changeGroups("edit groups", () => patchUser(name, { groups: gs }), `${name}: groups ${gs.join(", ")}; their sessions ended`);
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
              added={added()}
              onInfo={() => setAbout(d.g.name)}
              newUserOff={lockedGroups().includes(d.g.name) ? CLUSTER_ADMIN_ONLY : ""}
              // One at a time: the button stays on, so the focus comes back to it.
              onNewUser={() => !creating() && setSub({ k: "add", group: d.g.name })}
              onCancel={close}
              onSave={(names) => {
                close();
                void changeGroups("add members", () => membersChange(d.g.name, { add: names }), `${names.join(", ")} added to ${d.g.name}; their sessions ended`);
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
          ) : d.k === "promoted" ? (
            <PromotedLinksDialog links={d.links} onClose={close} />
          ) : (
            <EnrollLinkDialog user={d.user} url={d.link.url} expiresAt={d.link.expiresAt} created={d.created} onClose={close} />
          )
        }
      </Show>
      <Show when={sub()} keyed>
        {(s) =>
          s.k === "add" ? (
            <UserDialog
              onInfo={setAbout}
              groups={groups()}
              locked={lockedGroups()}
              initial={[s.group]}
              existing={users().map((u) => u.username)}
              onCancel={() => setSub(null)}
              onSave={(name, gs) => void createMember(s.group, name, gs)}
            />
          ) : (
            <EnrollLinkDialog user={s.user} url={s.link.url} expiresAt={s.link.expiresAt} created onClose={() => setSub(null)} />
          )
        }
      </Show>
      <Show when={editing()} keyed>
        {(uid) => (
          // The row is re-read every few seconds: the modal follows it, and closes when it is gone.
          <Show when={rowUser(uid).user}>
            {(u) => (
              <EditModal
                title={`Edit user ${u().username}`}
                head={[
                  ["Groups", u().groups.length ? u().groups.join(", ") : <span class="cl-dim">—</span>],
                  [
                    "2FA",
                    hasSecondFactor(u()) ? (
                      <>
                        <span class="cl-ok">enrolled</span>, recovery codes {u().recoveryCodes}
                      </>
                    ) : (
                      <span class="cl-warnc">not set up</span>
                    ),
                  ],
                  [
                    "Status",
                    <span class={userStatusClass(userStatus(u()))}>
                      {userStatus(u())}
                      {waiting().has(u().username) ? <span class="cl-warnc">, sign-in wait</span> : ""}
                    </span>,
                  ],
                  ...(!scoped
                    ? [
                        [
                          "Chat apps",
                          (() => {
                            const p = pairings()[u().username];
                            const hasTg = Boolean(p && p.tgUserId && p.tgUserId > 0);
                            const hasMm = Boolean(p && p.mmUserId);
                            if (!hasTg && !hasMm) return <span class="cl-dim">not paired</span>;
                            return (
                              <span>
                                {hasTg ? (
                                  <span>
                                    Telegram: {p!.tgName || (p!.tgUsername ? `@${p!.tgUsername}` : "paired")} (ID {p!.tgUserId})
                                  </span>
                                ) : null}
                                {hasTg && hasMm ? " · " : null}
                                {hasMm ? (
                                  <span>
                                    Mattermost: {p!.mmUsername ? `@${p!.mmUsername}` : "paired"} (ID {p!.mmUserId})
                                  </span>
                                ) : null}
                              </span>
                            );
                          })(),
                        ] as [string, JSX.Element],
                      ]
                    : []),
                ]}
                items={userItems(uid)}
                note={u().locked ? `${u().username}: ${CLUSTER_ADMIN_ONLY}` : undefined}
                onClose={() => {
                  setEditing(null);
                  focusGrid();
                }}
              />
            )}
          </Show>
        )}
      </Show>
      <Show when={about()} keyed>
        {(g) => (
          <RoleInfoDialog
            group={g}
            groups={groups().length > 0 ? groups() : BUILTIN_GROUPS}
            details={glist() ?? []}
            clusters={clusters()}
            onClose={() => {
              setAbout(null);
              if (!dlg() && !sub()) focusGrid();
            }}
          />
        )}
      </Show>
    </>
  );
}
