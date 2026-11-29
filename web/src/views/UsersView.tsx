// :users — account administration for members of w9s:admin (local mode). A k9s-style
// table of the accounts; every change is a key (or a header hint, or a button) that
// opens a dialog. Changes need a recent TOTP step-up, asked for by withStepUp. The
// table is re-read every few seconds, so changes made with `w9s user` show up too.

import { createEffect, createSignal, onCleanup, Show, type JSX } from "solid-js";
import { ApiError, createUser, deleteUser, errorText, isAdmin, listUsers, patchUser, userOp, type AdminUser } from "../api";
import { withStepUp } from "../auth/stepup";
import { PasswordShownDialog, UserDialog } from "../components/AccountDialogs";
import { ConfirmDialog } from "../components/Dialogs";
import type { Binding } from "../keys";
import { createTableModel } from "../table/model";
import type { Col, Row } from "../ws/protocol";
import { useEnv } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";

const REFRESH_MS = 5000;

/** The route resource of the view: /ns/_/users. */
export const USERS_RES = "users";

export const USERS_COLS: Col[] = ["NAME", "GROUPS", "2FA", "RECOVERY CODES", "STATUS"].map((name) => ({ name, priority: 0 }));

/** STATUS: what the account can do now; the row colour follows it (Active green, the rest amber). */
export function userStatus(u: AdminUser): string {
  if (u.disabled) return "Disabled";
  return u.totp ? "Active" : "Pending 2FA";
}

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
  | { k: "add" }
  | { k: "groups"; u: AdminUser }
  | { k: "confirm"; title: string; message: JSX.Element; label: string; danger?: boolean; typeName?: string; run: () => Promise<void> }
  | { k: "password"; user: string; password: string; created: boolean };

/** What the API refusals mean for an admin, in words. */
function adminError(what: string, e: unknown): string {
  if (e instanceof ApiError) {
    if (e.code === "stepup_required") return `${what}: cancelled, it needs your authenticator code`;
    if (e.code === "admin_required") return `${what}: only members of w9s:admin can manage accounts`;
    return `${what}: ${e.message}`;
  }
  return `${what}: ${errorText(e)}`;
}

export function UsersView(): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [err, setErr] = createSignal<string | null>(isAdmin(env.me) ? null : "account administration is for members of w9s:admin, in local mode");
  const [users, setUsers] = createSignal<AdminUser[]>([]);
  const [groups, setGroups] = createSignal<string[]>([]);
  const [dlg, setDlg] = createSignal<Dlg | null>(null);
  let alive = true;
  let inflight = false;
  let first = true;

  function load(background = true) {
    if (inflight || !isAdmin(env.me)) return;
    inflight = true;
    listUsers({ background })
      .then((r) => {
        if (!alive) return;
        const sel = m.selectedRow();
        setUsers(r.users);
        setGroups(r.groups);
        m.apply({ id: "", t: "cols", cols: USERS_COLS });
        m.apply({ id: "", t: "rows", rows: userRows(r.users) });
        if (sel) m.selectKeyWhere((row) => row.name === sel.name);
        first = false;
        setErr(null);
      })
      .catch((e) => {
        if (!alive) return;
        setErr(`cannot read the accounts: ${errorText(e)}`);
        if (first) m.apply({ id: "", t: "rows", rows: [] });
        first = false;
      })
      .finally(() => (inflight = false));
  }
  m.clear(false);
  load(false);
  const timer = setInterval(load, REFRESH_MS);
  onCleanup(() => {
    alive = false;
    clearInterval(timer);
  });
  focusGrid();

  const selected = (): AdminUser | undefined => {
    const row = m.selectedRow();
    return row ? users().find((u) => u.username === row.name) : undefined;
  };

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
    const u = selected();
    if (!u) return undefined;
    if (u.self) {
      env.flash(`${what}: not on your own account (ask another admin; :passwd changes your password)`, "warn");
      return undefined;
    }
    return u;
  }

  function confirm(d: Omit<Extract<Dlg, { k: "confirm" }>, "k">) {
    setDlg({ k: "confirm", ...d });
  }

  function act(b: Binding) {
    if (tableKeys(env, m, b)) return;
    let u: AdminUser | undefined;
    switch (b.action) {
      case "userAdd":
        return setDlg({ k: "add" });
      case "select":
      case "userGroups":
        if ((u = target("edit groups"))) setDlg({ k: "groups", u });
        return;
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

  createEffect(() =>
    env.setView({
      ctxs: isAdmin(env.me) ? ["global", "nav", "table", "users"] : ["global", "nav", "table"],
      labels: { select: "Edit groups" },
      helpTitle: "Users",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
    }),
  );

  return (
    <>
      <TableFrame
        m={m}
        title="Users"
        label="User accounts"
        error={err()}
        onActivate={() => act({ action: "userGroups" } as Binding)}
      />
      <Show when={dlg()} keyed>
        {(d) =>
          d.k === "add" ? (
            <UserDialog
              groups={groups()}
              initial={["w9s:viewer"].filter((g) => groups().includes(g))}
              existing={users().map((u) => u.username)}
              onCancel={close}
              onSave={(name, gs) => {
                setDlg(null);
                void (async () => {
                  try {
                    const r = await withStepUp(() => createUser(name, gs));
                    setDlg({ k: "password", user: name, password: r.password, created: true });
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
