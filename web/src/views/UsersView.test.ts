import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, type AdminCluster, type AdminGroup, type AdminUser, type SignInStatus } from "../api";
import { CLOSED, OPEN } from "../groups";
import type { Binding } from "../keys";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { passkeyHostLine, signInLine, UsersView } from "./UsersView";

const h = vi.hoisted(() => ({
  listUsers: vi.fn(),
  listGroups: vi.fn(),
  listAdminClusters: vi.fn(),
  signInStatus: vi.fn(),
  createUser: vi.fn(),
  patchUser: vi.fn(),
  deleteUser: vi.fn(),
  userOp: vi.fn(),
  createGroup: vi.fn(),
  deleteGroup: vi.fn(),
  groupMembers: vi.fn(),
  withStepUp: vi.fn((fn: () => Promise<unknown>) => fn()),
  focusGrid: vi.fn(),
  tableKeys: vi.fn((..._a: unknown[]) => false),
  frameProps: null as any,
  rowActionsProps: null as any,
  userDlgProps: null as any,
  scopedDlgProps: null as any,
  enrollDlgProps: null as any,
  promotedDlgProps: null as any,
  groupDlgProps: null as any,
  membersDlgProps: null as any,
  confirmDlgProps: null as any,
  roleInfoDlgProps: null as any,
  editModalProps: null as any,
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  listUsers: (...a: unknown[]) => h.listUsers(...a),
  listGroups: (...a: unknown[]) => h.listGroups(...a),
  listAdminClusters: (...a: unknown[]) => h.listAdminClusters(...a),
  signInStatus: (...a: unknown[]) => h.signInStatus(...a),
  createUser: (...a: unknown[]) => h.createUser(...a),
  patchUser: (...a: unknown[]) => h.patchUser(...a),
  deleteUser: (...a: unknown[]) => h.deleteUser(...a),
  userOp: (...a: unknown[]) => h.userOp(...a),
  createGroup: (...a: unknown[]) => h.createGroup(...a),
  deleteGroup: (...a: unknown[]) => h.deleteGroup(...a),
  groupMembers: (...a: unknown[]) => h.groupMembers(...a),
}));

vi.mock("../auth/stepup", () => ({
  withStepUp: (fn: () => Promise<unknown>) => h.withStepUp(fn),
}));

vi.mock("./TableView", () => ({
  focusGrid: () => h.focusGrid(),
  tableKeys: (...a: unknown[]) => h.tableKeys(...a),
  TableFrame: (p: any) => {
    h.frameProps = p;
    void p.label;
    void p.error;
    return p.bar ?? null;
  },
}));

vi.mock("../components/AdminBar", () => ({
  RowActions: (p: any) => {
    h.rowActionsProps = p;
    return null;
  },
}));

vi.mock("../components/AccountDialogs", () => ({
  UserDialog: (p: any) => {
    h.userDlgProps = p;
    void p.name;
    void p.groups;
    void p.locked;
    void p.initial;
    void p.existing;
    return null;
  },
  ScopedUserDialog: (p: any) => {
    h.scopedDlgProps = p;
    void p.clusters;
    void p.cluster;
    void p.existing;
    return null;
  },
  EnrollLinkDialog: (p: any) => {
    h.enrollDlgProps = p;
    void p.user;
    void p.url;
    void p.expiresAt;
    void p.created;
    return null;
  },
  PromotedLinksDialog: (p: any) => {
    h.promotedDlgProps = p;
    void p.links;
    return null;
  },
}));

vi.mock("../components/GroupDialogs", () => ({
  GroupDialog: (p: any) => {
    h.groupDlgProps = p;
    void p.existing;
    return null;
  },
  MembersDialog: (p: any) => {
    h.membersDlgProps = p;
    void p.group;
    void p.candidates;
    void p.added;
    void p.newUserOff;
    return null;
  },
}));

vi.mock("../components/Dialogs", () => ({
  ConfirmDialog: (p: any) => {
    h.confirmDlgProps = p;
    void p.title;
    void p.confirmLabel;
    void p.danger;
    void p.typeName;
    return p.message ?? null;
  },
}));

vi.mock("../components/EditModal", () => ({
  EditModal: (p: any) => {
    h.editModalProps = p;
    void p.title;
    void p.items;
    void p.note;
    return p.head.map((row: any) => row[1]);
  },
}));

vi.mock("../components/RoleInfoDialog", () => ({
  RoleInfoDialog: (p: any) => {
    h.roleInfoDlgProps = p;
    void p.group;
    void p.groups;
    void p.details;
    void p.clusters;
    return null;
  },
}));

const uSelf: AdminUser = { username: "admin", groups: ["k9w:super-admin"], totp: true, passkeys: 0, recoveryCodes: 5, disabled: false, self: true };
const uAlice: AdminUser = { username: "alice", groups: ["k9w:viewer", "team:dev"], totp: true, passkeys: 0, recoveryCodes: 5, disabled: false };
const uBob: AdminUser = { username: "bob", groups: ["k9w:viewer"], totp: false, passkeys: 0, recoveryCodes: 0, disabled: true };
const uLocked: AdminUser = { username: "chief", groups: ["k9w:super-admin"], totp: true, passkeys: 1, recoveryCodes: 5, disabled: false, locked: true };

const gViewer: AdminGroup = { name: "k9w:viewer", builtin: true, members: ["alice", "bob"], bindings: [] };
const gDev: AdminGroup = { name: "team:dev", builtin: false, members: ["alice"], bindings: [] };
const gEmpty: AdminGroup = { name: "team:empty", builtin: false, members: [], bindings: [] };
const gLocked: AdminGroup = { name: "team:locked", builtin: false, members: [], bindings: [] };

const sampleCluster: AdminCluster = {
  id: "default",
  displayName: "Primary",
  server: "https://k8s",
  mode: "impersonation",
  primary: true,
  status: "ok",
  version: "v1.30",
  access: [{ subject: "group", name: "k9w:viewer", role: "viewer", namespaces: [] }],
  rbacStale: false,
};

function setup(opts: { groups?: string[]; adminClusters?: string[]; inCluster?: boolean; mode?: string } = {}) {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const env = {
    me: {
      username: "admin",
      groups: opts.groups ?? ["k9w:super-admin"],
      adminClusters: opts.adminClusters,
      clusterId: "prod",
      inCluster: opts.inCluster ?? false,
      mode: opts.mode ?? "local",
      features: {},
      csrfToken: "",
    },
    flash,
    setView: (v: ViewHandle | null) => {
      view = v;
    },
  } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(UsersView as any, {});
        },
      }) as any,
    root,
  );
  return { root, env, flash, view: () => view!, dispose };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.listUsers.mockReset();
  h.listGroups.mockReset().mockResolvedValue({ groups: [] });
  h.listAdminClusters.mockReset().mockResolvedValue({ clusters: [sampleCluster], writable: true });
  h.signInStatus.mockReset().mockResolvedValue({ delayed: [], unknownNames: 0, cap: 30, capPer: "1h0m0s" });
  h.createUser.mockReset();
  h.patchUser.mockReset();
  h.deleteUser.mockReset();
  h.userOp.mockReset();
  h.createGroup.mockReset();
  h.deleteGroup.mockReset();
  h.groupMembers.mockReset();
  h.withStepUp.mockImplementation((fn: () => Promise<unknown>) => fn());
  h.focusGrid.mockReset();
  h.tableKeys.mockReset().mockReturnValue(false);
  h.frameProps = null;
  h.rowActionsProps = null;
  h.userDlgProps = null;
  h.scopedDlgProps = null;
  h.enrollDlgProps = null;
  h.promotedDlgProps = null;
  h.groupDlgProps = null;
  h.membersDlgProps = null;
  h.confirmDlgProps = null;
  h.roleInfoDlgProps = null;
  h.editModalProps = null;
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("UsersView helpers", () => {
  it("formats passkeyHostLine and remaining signInLine branches", () => {
    const pk = { here: 0, hereAccounts: 0, hereOnly: [] as string[], stranded: [] as string[] };
    expect(passkeyHostLine(null)).toBe("");
    expect(passkeyHostLine({ delayed: [], unknownNames: 0, cap: 30, capPer: "1h0m0s", passkeys: { ...pk, orphaned: 0, rpId: "a" } })).toBe("");
    expect(passkeyHostLine({ delayed: [], unknownNames: 0, cap: 30, capPer: "1h0m0s", passkeys: { ...pk, orphaned: 1, rpId: "k9w.local" } })).toBe(
      "1 passkey made for another host name cannot be used at k9w.local.",
    );
    expect(
      passkeyHostLine({
        delayed: [],
        unknownNames: 0,
        cap: 30,
        capPer: "1h0m0s",
        passkeys: { ...pk, orphaned: 2, rpId: "", stranded: ["alice"] },
      }),
    ).toBe("2 passkeys made for another host name cannot be used at this address. No second factor left, reset two-factor (t): alice.");

    const now = Date.parse("2026-12-05T10:00:00Z");
    const line = signInLine(
      {
        delayed: [{ username: "bob", addresses: 1, devices: 2, overCap: true, failures: 10 }],
        unknownNames: 1,
        cap: 10,
        capPer: "15m",
      },
      now,
    );
    expect(line).toContain("1 address, 2 known devices, over 10 failures per 15m");
    expect(line).toContain("1 name that is not an account");
  });
});

describe("UsersView", () => {
  it("loads tree, banners, cellClass, rowActions, fold/unfold, mode switch, and all user/group actions", async () => {
    const signIn: SignInStatus = {
      delayed: [{ username: "alice", addresses: 1, devices: 0, overCap: false, until: "2026-12-05T10:05:00Z", failures: 3 }],
      unknownNames: 0,
      cap: 30,
      capPer: "1h0m0s",
      untrustedProxy: { peer: "10.0.0.1", first: "2026-12-05T09:00:00Z", last: "2026-12-05T10:00:00Z", count: 2 },
      passkeys: { here: 0, hereAccounts: 0, hereOnly: [], orphaned: 1, rpId: "k9w.local", stranded: ["bob"] },
    };
    let resolveSignIn!: (v: SignInStatus) => void;
    h.signInStatus.mockImplementationOnce(() => new Promise<SignInStatus>((r) => (resolveSignIn = r)));
    h.listUsers.mockResolvedValue({
      users: [uSelf, uAlice, uBob, uLocked],
      groups: ["k9w:viewer", "team:dev", "team:empty", "team:locked"],
      lockedGroups: ["team:locked"],
    });
    h.listGroups.mockResolvedValue({ groups: [gViewer, gDev, gEmpty, gLocked] });

    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    // Resolve signInStatus after initial load finished to cover post-load rebuild
    resolveSignIn(signIn);
    await vi.advanceTimersByTimeAsync(10);

    const txt = textOf(t.root);
    expect(txt).toContain("Untrusted proxy:");
    expect(txt).toContain("10.0.0.1");
    expect(txt).toContain("Sign-in waits:");
    expect(txt).toContain("1 passkey made for another host name");
    expect(txt).toContain("k9w:super-admin only:");
    expect(txt).toContain("Clusters:");

    // cellClass in tree mode
    expect(h.frameProps.cellClass("NAME", `${OPEN} k9w:viewer`)).toBe("grp");
    expect(h.frameProps.cellClass("NAME", `${CLOSED} k9w:viewer`)).toBe("grp");
    expect(h.frameProps.cellClass("NAME", "alice")).toBe("tree-user");
    expect(h.frameProps.cellClass("ACCESS", "⚠ no RBAC binding")).toBeTruthy();
    expect(h.frameProps.cellClass("STATUS", "Active")).toBeUndefined();

    const act = (action: string) => t.view().act({ action } as Binding, {} as KeyboardEvent);

    // Role info button & action -> RoleInfoDialog
    const roleBtn = findAll(t.root, "button").find((b) => textOf(b).includes("Roles"))!;
    roleBtn.props.onClick();
    expect(h.roleInfoDlgProps?.group).toBe("k9w:viewer");
    h.roleInfoDlgProps.onClose();
    act("roleInfo");
    h.roleInfoDlgProps.onClose();

    // tableKeys short-circuit
    h.tableKeys.mockReturnValueOnce(true);
    act("groupAdd");
    expect(h.groupDlgProps).toBeNull();

    // Fold & unfold group row via select, collapse, expand (and no-op when already open/closed)
    expect(h.frameProps.m.selectedKey()).toBe("g:k9w:viewer");
    act("expand"); // already open -> no-op
    act("select"); // folds k9w:viewer
    act("collapse"); // already closed -> no-op
    act("expand"); // opens k9w:viewer

    // Actions on group row warn when user expected
    act("userGroups");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("cursor is on a group"), "warn");
    act("memberRemove");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("cursor is on a group"), "warn");

    // groupDelete warnings: builtin, locked, has members (plural & singular), and success on empty custom group
    act("groupDelete");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("built into k9w"), "warn");

    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "g:team:locked");
    act("groupDelete");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("team:locked:"), "warn");
    act("groupMembers");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("team:locked:"), "warn");

    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "g:team:dev");
    act("groupDelete");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("1 member (alice)"), "warn");

    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "g:team:empty");
    act("groupDelete");
    expect(h.confirmDlgProps?.typeName).toBe("team:empty");
    h.deleteGroup.mockResolvedValueOnce({});
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("group team:empty deleted");

    // groupAdd: error (stepup + generic) and success (cluster-wide + namespaced)
    act("groupAdd");
    h.createGroup.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    expect(await h.groupDlgProps.onSave("team:x", "viewer", [])).toContain("two-factor verification");
    h.createGroup.mockRejectedValueOnce(new Error("exists"));
    expect(await h.groupDlgProps.onSave("team:x", "viewer", [])).toBe("exists");
    h.createGroup.mockResolvedValueOnce({});
    expect(await h.groupDlgProps.onSave("team:x", "viewer", [])).toBeNull();
    expect(t.flash).toHaveBeenLastCalledWith("group team:x created: viewer on the whole cluster");
    act("groupAdd");
    h.createGroup.mockResolvedValueOnce({});
    expect(await h.groupDlgProps.onSave("team:y", "editor", ["default"])).toBeNull();
    expect(t.flash).toHaveBeenLastCalledWith("group team:y created: editor in default");

    // groupMembers -> MembersDialog -> onInfo, onNewUser -> createMember (in group, not in group, error), onSave -> changeGroups with promoted links
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "g:team:dev");
    act("groupMembers");
    h.membersDlgProps.onInfo();
    expect(h.roleInfoDlgProps?.group).toBe("team:dev");
    h.roleInfoDlgProps.onClose();

    h.membersDlgProps.onNewUser();
    h.userDlgProps.onCancel();
    h.membersDlgProps.onNewUser();
    h.createUser.mockResolvedValueOnce({ enroll: { url: "https://k9w/e/1", expiresAt: "2026-12-06T00:00:00Z" } });
    h.userDlgProps.onSave("carol", ["team:dev"]);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.enrollDlgProps?.user).toBe("carol");
    h.enrollDlgProps.onClose();

    h.membersDlgProps.onNewUser();
    h.createUser.mockResolvedValueOnce({ enroll: { url: "https://k9w/e/2", expiresAt: "2026-12-06T00:00:00Z" } });
    h.userDlgProps.onSave("dave", ["k9w:viewer"]);
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("dave created, not in team:dev", "warn");
    h.enrollDlgProps.onClose();

    h.membersDlgProps.onNewUser();
    h.createUser.mockRejectedValueOnce(new Error("bad name"));
    h.userDlgProps.onSave("bad", ["team:dev"]);
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("add user: bad name", "err");

    h.groupMembers.mockResolvedValueOnce({ promoted: [{ username: "bob", link: "https://k9w/p/1", expiresAt: "2026-12-06T00:00:00Z" }] });
    h.membersDlgProps.onSave(["bob"]);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.promotedDlgProps?.links).toHaveLength(1);
    h.promotedDlgProps.onClose();

    // userAdd (super-admin): success -> EnrollLinkDialog + error
    act("userAdd");
    h.createUser.mockResolvedValueOnce({ enroll: { url: "https://k9w/e/3", expiresAt: "2026-12-06T00:00:00Z" } });
    h.userDlgProps.onSave("eve", ["team:dev"]);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.enrollDlgProps?.user).toBe("eve");
    h.enrollDlgProps.onClose();

    act("userAdd");
    h.createUser.mockRejectedValueOnce(new ApiError(403, "groups_managed", "managed"));
    h.userDlgProps.onSave("eve2", ["team:dev"]);
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("add user:"), "err");

    // Select alice under k9w:viewer
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "u:k9w:viewer/alice");
    // Collapse from user row folds group
    act("collapse");
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "g:k9w:viewer");
    act("expand");
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "u:k9w:viewer/alice");

    // memberRemove confirm
    act("memberRemove");
    h.groupMembers.mockResolvedValueOnce({});
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("alice removed from k9w:viewer; their sessions ended");

    // select & userGroups on alice -> UserDialog -> patchUser
    h.frameProps.onActivate();
    h.userDlgProps.onCancel();
    act("userGroups");
    h.patchUser.mockResolvedValueOnce({});
    h.userDlgProps.onSave("alice", ["k9w:viewer"]);
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("alice: groups k9w:viewer; their sessions ended");

    // userToggle (disable alice), userPassword (success + error), userReset2fa, userRevoke, userUnlock, userDelete
    act("userToggle");
    h.patchUser.mockResolvedValueOnce({});
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("alice disabled");

    act("userPassword");
    h.userOp.mockResolvedValueOnce({ enroll: { url: "https://k9w/r/1", expiresAt: "2026-12-06T00:00:00Z" } });
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.enrollDlgProps?.created).toBe(false);
    h.enrollDlgProps.onClose();

    act("userPassword");
    h.userOp.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("two-factor verification"), "err");

    act("userReset2fa");
    h.userOp.mockResolvedValueOnce({});
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("two-factor removed"));

    act("userRevoke");
    h.userOp.mockResolvedValueOnce({});
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("alice signed out everywhere");

    act("userUnlock");
    h.userOp.mockResolvedValueOnce({});
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("alice: sign-in waits cleared");

    // Exercise remaining adminError codes on userDelete
    for (const err of [
      new ApiError(403, "admin_required", "admin"),
      new ApiError(400, "self_change", "self"),
      new ApiError(400, "last_group", "last"),
      new ApiError(500, "other", "boom"),
    ]) {
      act("userDelete");
      h.deleteUser.mockRejectedValueOnce(err);
      h.confirmDlgProps.onConfirm();
      await vi.advanceTimersByTimeAsync(10);
      expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("delete:"), "err");
    }

    act("userDelete");
    h.deleteUser.mockResolvedValueOnce({});
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("user alice deleted");

    // Enable disabled bob directly (no confirm)
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "u:k9w:viewer/bob");
    h.patchUser.mockResolvedValueOnce({});
    act("userToggle");
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("bob enabled: they can sign in again");

    // rowActions in tree mode (user, group, locked group, unknown uid)
    const raRoot = createNode("ra");
    for (const uid of ["u:k9w:viewer/alice", "g:team:dev", "g:team:locked", "g:team:empty", "missing"]) {
      const d = render(() => h.frameProps.rowActions(uid), raRoot);
      if (uid === "g:team:dev") {
        h.rowActionsProps.items[0].onClick(); // info button
        h.roleInfoDlgProps.onClose();
      }
      if (uid === "u:k9w:viewer/alice") {
        // One "edit" button on a user row: it opens the edit modal with the user's facts and actions.
        expect(h.rowActionsProps.items.map((i: any) => i.label)).toEqual(["edit"]);
        h.rowActionsProps.items[0].onClick();
        expect(h.editModalProps.title).toBe("Edit user alice");
        expect(h.editModalProps.note).toBeUndefined();
        expect(textOf(t.root)).toContain("k9w:viewer, team:dev");
        expect(textOf(t.root)).toContain("enrolled, recovery codes 5");
        const labels = h.editModalProps.items.map((i: any) => i.label);
        expect(labels).toEqual(["edit groups", "reset password", "reset 2FA", "sign out", "clear sign-in waits", "disable", "remove from k9w:viewer", "delete"]);
        h.editModalProps.items.find((i: any) => i.label === "reset password").onClick(); // -> onRow passwd
        expect(h.confirmDlgProps.title).toBe("Reset password");
        h.confirmDlgProps.onCancel();
        const focused = h.focusGrid.mock.calls.length;
        h.editModalProps.onClose();
        expect(h.focusGrid.mock.calls.length).toBe(focused + 1);
      }
      d();
    }

    // Switch to flat list (treeToggle)
    act("treeToggle");
    expect(t.flash).toHaveBeenLastCalledWith("flat list of users");
    expect(h.frameProps.cellClass("NAME", "alice")).toBeUndefined();

    // Flat mode warnings & no-ops
    act("collapse");
    act("groupMembers");
    act("memberRemove");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("press v for the groups tree"), "warn");
    act("groupDelete");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("press v for the groups tree"), "warn");
    const dMissFlat = render(() => h.frameProps.rowActions("missing-flat"), raRoot);
    expect(h.rowActionsProps.items).toEqual([]);
    dMissFlat();

    // Self & locked user target() warnings & rowActions
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "admin");
    act("userDelete");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("not on your own account"), "warn");
    const dSelf = render(() => h.frameProps.rowActions("admin"), raRoot);
    expect(h.rowActionsProps.items).toEqual([]);
    dSelf();

    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "chief");
    act("userDelete");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("chief:"), "warn");
    const dLocked = render(() => h.frameProps.rowActions("chief"), raRoot);
    // A locked account still has its edit button; every action in the modal is off, with the reason.
    expect(h.rowActionsProps.items.map((i: any) => i.label)).toEqual(["edit"]);
    h.rowActionsProps.items[0].onClick();
    expect(h.editModalProps.title).toBe("Edit user chief");
    expect(h.editModalProps.note).toMatch(/^chief: /);
    expect(h.editModalProps.items.length).toBeGreaterThan(0);
    expect(h.editModalProps.items.every((i: any) => i.disabled && i.title === h.editModalProps.note.slice("chief: ".length))).toBe(true);
    expect(h.editModalProps.items.map((i: any) => i.label)).toContain("remove from group"); // flat list: no group
    h.editModalProps.onClose();
    dLocked();

    // Switch back to tree
    act("treeToggle");
    expect(t.flash).toHaveBeenLastCalledWith("groups tree");

    t.dispose();
  });

  it("handles scoped cluster-admin, inCluster mode, group/user load errors, inflight reread, non-admin, and stale unmount", async () => {
    // 1. Scoped cluster admin (flat list, ScopedUserDialog, warnings on group actions)
    h.listUsers.mockResolvedValue({ users: [uAlice], groups: [] });
    const ts = setup({ groups: ["k9w:viewer"], adminClusters: ["prod"] });
    await vi.advanceTimersByTimeAsync(10);

    const actS = (action: string) => ts.view().act({ action } as Binding, {} as KeyboardEvent);
    actS("select"); // scoped -> no-op
    actS("userGroups");
    expect(ts.flash).toHaveBeenLastCalledWith(expect.stringContaining("edit groups:"), "warn");
    actS("groupAdd");
    expect(ts.flash).toHaveBeenLastCalledWith(expect.stringContaining("new group:"), "warn");
    actS("groupMembers");
    expect(ts.flash).toHaveBeenLastCalledWith(expect.stringContaining("add members:"), "warn");
    actS("treeToggle");
    expect(ts.flash).toHaveBeenLastCalledWith("the groups could not be read: showing the flat list", "warn");

    // ScopedUserDialog success + error
    actS("userAdd");
    expect(h.scopedDlgProps?.clusters).toEqual(["prod"]);
    h.createUser.mockResolvedValueOnce({ enroll: { url: "https://k9w/s/1", expiresAt: "2026-12-06T00:00:00Z" } });
    h.scopedDlgProps.onSave("sc1", [{ cluster: "prod", role: "viewer" }]);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.enrollDlgProps?.user).toBe("sc1");
    h.enrollDlgProps.onClose();

    actS("userAdd");
    h.createUser.mockRejectedValueOnce(new Error("denied"));
    h.scopedDlgProps.onSave("sc2", []);
    await vi.advanceTimersByTimeAsync(10);
    expect(ts.flash).toHaveBeenLastCalledWith("add user: denied", "err");
    ts.dispose();

    // 2. inCluster mode warns on group actions
    const tic = setup({ inCluster: true });
    await vi.advanceTimersByTimeAsync(10);
    tic.view().act({ action: "groupAdd" } as Binding, {} as KeyboardEvent);
    expect(tic.flash).toHaveBeenLastCalledWith(expect.any(String), "warn");
    tic.dispose();

    // 3. listGroups error falls back to flat list with banner; listAdminClusters & signInStatus errors are ignored
    h.listGroups.mockRejectedValueOnce(new Error("groups down"));
    h.listAdminClusters.mockRejectedValueOnce(new Error("clusters down"));
    h.signInStatus.mockRejectedValueOnce(new Error("signin down"));
    const tge = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toContain("cannot read the groups");
    tge.dispose();

    // 4a. listUsers error on FIRST load
    h.listUsers.mockRejectedValueOnce(new Error("first err"));
    const tfe = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toContain("cannot read the accounts: first err");
    tfe.dispose();

    // 4. listUsers error + empty list actions + inflight coalescing (reread)
    let resUsers!: (v: unknown) => void;
    h.listUsers
      .mockImplementationOnce(() => new Promise((r) => (resUsers = r)))
      .mockRejectedValueOnce(new Error("accounts down"));
    h.listGroups.mockResolvedValue({ groups: [] });
    const tinf = setup();
    // Periodic background refresh while inflight -> ignored
    await vi.advanceTimersByTimeAsync(5000);
    // Non-background change triggers load(false) while inflight -> sets reread=true
    h.createUser.mockRejectedValueOnce(new Error("x"));
    tinf.view().act({ action: "userAdd" } as Binding, {} as KeyboardEvent);
    h.userDlgProps.onSave("x", []);
    await vi.advanceTimersByTimeAsync(10);
    resUsers({ users: [], groups: [] });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toContain("cannot read the accounts: accounts down");
    // Actions with no selected row are no-ops
    for (const a of ["userGroups", "userToggle", "userPassword", "userReset2fa", "userRevoke", "userUnlock", "userDelete", "memberRemove", "collapse"]) {
      tinf.view().act({ action: a } as Binding, {} as KeyboardEvent);
    }
    tinf.dispose();

    // 5. Non-admin user
    h.listUsers.mockReset();
    const tna = setup({ groups: ["k9w:viewer"] });
    expect(h.listUsers).not.toHaveBeenCalled();
    expect(h.frameProps.error).toContain("account administration is for members");
    expect(tna.view().ctxs).not.toContain("users");
    const raRoot = createNode("ra");
    const dNa = render(() => h.frameProps.rowActions("alice"), raRoot);
    expect(h.rowActionsProps.items).toEqual([]);
    dNa();
    tna.dispose();

    // 6. Stale unmount on resolve and reject
    let resStale!: (v: unknown) => void;
    h.listUsers.mockImplementationOnce(() => new Promise((r) => (resStale = r)));
    const tst1 = setup();
    tst1.dispose();
    resStale({ users: [], groups: [] });
    await vi.advanceTimersByTimeAsync(10);

    let rejStale!: (e: unknown) => void;
    h.listUsers.mockImplementationOnce(() => new Promise((_, rej) => (rejStale = rej)));
    const tst2 = setup();
    tst2.dispose();
    rejStale(new Error("late"));
    await vi.advanceTimersByTimeAsync(10);
  });
});
