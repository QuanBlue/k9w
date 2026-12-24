import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { adminRoute } from "../admin";
import { takeSettingFocus } from "../adminSettings";
import { ApiError, CLUSTER_ADMIN_ONLY, type AdminCluster, type AdminGroup, type AdminUser, type SignInStatus } from "../api";
import { CLOSED, OPEN } from "../groups";
import { bindingsFor, type Binding } from "../keys";
import { rowMenuItems } from "../components/ctxmenu";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { passkeyHostLine, signInLine, userRows, userStatus, UsersView } from "./UsersView";
import { BUILTIN_GROUPS } from "../roles";

const h = vi.hoisted(() => ({
  listUsers: vi.fn(),
  listGroups: vi.fn(),
  listAdminClusters: vi.fn(),
  signInStatus: vi.fn(),
  listTelegramPairings: vi.fn(),
  adminUnpairTelegram: vi.fn(),
  adminUnpairMattermost: vi.fn(),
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
  toolbarProps: null as any,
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
  listTelegramPairings: (...a: unknown[]) => h.listTelegramPairings(...a),
  adminUnpairTelegram: (...a: unknown[]) => h.adminUnpairTelegram(...a),
  adminUnpairMattermost: (...a: unknown[]) => h.adminUnpairMattermost(...a),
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
  ToolbarActions: (p: any) => {
    h.toolbarProps = p;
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
  const navigate = vi.fn();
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
    router: { navigate },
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
  return { root, env, flash, navigate, view: () => view!, dispose };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.listUsers.mockReset();
  h.listGroups.mockReset().mockResolvedValue({ groups: [] });
  h.listAdminClusters.mockReset().mockResolvedValue({ clusters: [sampleCluster], writable: true });
  h.signInStatus.mockReset().mockResolvedValue({ delayed: [], unknownNames: 0, cap: 30, capPer: "1h0m0s" });
  h.listTelegramPairings.mockReset().mockResolvedValue({ pairings: {} });
  h.adminUnpairTelegram.mockReset().mockResolvedValue(undefined);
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

    const jumpBtns = findAll(t.root, "button").filter((b) => String(b.props.class ?? "").includes("banner-jump"));
    expect(jumpBtns).toHaveLength(2);
    jumpBtns[0]!.props.onClick();
    expect(takeSettingFocus()).toBe("trusted-proxies");
    jumpBtns[1]!.props.onClick();
    expect(takeSettingFocus()).toBe("external-url");
    expect(t.navigate).toHaveBeenCalledTimes(2);
    expect(t.navigate).toHaveBeenLastCalledWith(adminRoute("server"));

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
        expect(labels).toEqual(["edit groups", "reset password", "reset 2FA", "end sessions", "clear sign-in waits", "unpair Telegram", "unpair Mattermost", "disable", "remove from k9w:viewer", "delete"]);
        // Unpair item is hidden when not paired, and calling its handler when not paired is a safe no-op.
        const unpairItem = h.editModalProps.items.find((i: any) => i.label === "unpair Telegram");
        expect(unpairItem.hidden).toBe(true);
        unpairItem.onClick();
        h.editModalProps.items.find((i: any) => i.label === "reset password").onClick(); // -> onRow passwd
        expect(h.confirmDlgProps.title).toBe("Reset password");
        h.confirmDlgProps.onCancel();
        const focused = h.focusGrid.mock.calls.length;
        h.editModalProps.onClose();
        expect(h.focusGrid.mock.calls.length).toBe(focused + 1);
      }
      d();
    }

    // The menu of a row has the actions of its kind only: a user's or a group's.
    const menu = () => {
      const o = t.view().rowMenu!();
      return rowMenuItems(bindingsFor(t.view().ctxs), { ...t.view().labels, ...o.labels }, o.hidden).map((i) => i.label);
    };
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "g:k9w:viewer");
    expect(menu()).toEqual(["Fold group", "Add group", "Add members to group"]); // built in: no delete
    act("select");
    expect(menu()[0]).toBe("Unfold group");
    act("select");
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "g:team:empty");
    expect(menu()).toEqual(["Fold group", "Add group", "Add members to group", "Delete group"]);
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "u:team:dev/alice");
    const userMenu = menu();
    // The other actions on a user are in its edit modal (their keys still work).
    expect(userMenu).toEqual(["Edit", "End sessions", "Delete"]);
    // Edit (Enter) opens the edit modal of the user under the cursor.
    h.editModalProps = null;
    act("select");
    expect(h.editModalProps.title).toBe("Edit user alice");
    h.editModalProps.onClose();
    for (const l of ["Add group", "Add members to group", "Delete group", "Tree / flat", "What a group can do"]) expect(userMenu).not.toContain(l);
    // The keys follow: no group action on a user row.
    for (const a of ["groupMembers", "groupDelete"]) {
      act(a);
      expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("select a group"), "warn");
    }

    // Switch to flat list, with the button above the table
    const viewBtn = () => h.toolbarProps.items.find((i: any) => i.key === "v");
    expect(viewBtn()).toMatchObject({ label: "view: tree", hidden: false });
    viewBtn().onClick();
    expect(viewBtn().label).toBe("view: flat");
    expect(menu()).not.toContain("Remove from group");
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
    actS("select"); // nothing selected yet: no-op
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

describe("UsersView: the rest of the rows, lines and modal", () => {
  const act = (t: ReturnType<typeof setup>, action: string) => t.view().act({ action } as Binding, {} as KeyboardEvent);

  it("formats the STATUS cell of a waiting account and every wording of the sign-in line", () => {
    expect(userRows([uAlice], new Set(["alice"]))[0]!.cells[4]).toBe(`${userStatus(uAlice)}, sign-in wait`);
    expect(userRows([uAlice])[0]!.cells[4]).not.toContain("sign-in wait");
    const now = Date.parse("2026-12-05T10:00:00Z");
    const line = signInLine(
      {
        delayed: [
          { username: "a", addresses: 2, devices: 1, overCap: true, capUntil: "2026-12-05T10:00:30Z", failures: 9 },
          { username: "b", addresses: 0, devices: 0, overCap: true, failures: 9 },
          { username: "c", addresses: 0, devices: 0, overCap: false, failures: 1 },
        ],
        unknownNames: 2,
        cap: 30,
        capPer: "1h0m0s",
      },
      now,
    );
    expect(line).toContain("a (2 addresses, 1 known device, over 30 failures per hour: new devices wait ");
    expect(line).toContain("b (over 30 failures per hour: new devices wait )");
    expect(line).toContain("c ()");
    expect(line).toContain("2 names that are not accounts");
    expect(signInLine({ delayed: [], unknownNames: 0, cap: 30, capPer: "1h0m0s" })).toBe("");
    // An older server sends no stranded list.
    expect(passkeyHostLine({ delayed: [], unknownNames: 0, cap: 30, capPer: "1h0m0s", passkeys: { here: 0, hereAccounts: 0, hereOnly: [], orphaned: 1, rpId: "x" } as any })).toBe(
      "1 passkey made for another host name cannot be used at x.",
    );
  });

  it("draws the edit modal's head for every kind of account, and closes it when the account goes", async () => {
    const uNone: AdminUser = { username: "nogroup", groups: [], totp: false, passkeys: 0, recoveryCodes: 0, disabled: true };
    h.listUsers.mockResolvedValue({ users: [uSelf, uAlice, uNone], groups: ["k9w:viewer", "team:dev"] });
    h.listGroups.mockRejectedValue(new Error("no groups"));
    h.signInStatus.mockResolvedValue({ delayed: [{ username: "nogroup", addresses: 1, devices: 0, overCap: false, failures: 1 }], unknownNames: 0, cap: 30, capPer: "1h0m0s" });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.label).toBe("User accounts");
    // The flat list: roles of the account's first group; its own account cannot be edited.
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "alice");
    act(t, "roleInfo");
    expect(h.roleInfoDlgProps.group).toBe("k9w:viewer");
    expect(h.roleInfoDlgProps.details).toEqual([]); // the groups could not be read
    h.roleInfoDlgProps.onClose();
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "admin");
    act(t, "userGroups");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("not on your own account"), "warn");
    expect(h.userDlgProps).toBeNull();
    // Enter on its own account: no groups dialog either.
    t.flash.mockClear();
    act(t, "select");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("not on your own account"), "warn");
    expect(h.userDlgProps).toBeNull();

    const ra = createNode("ra");
    const d = render(() => h.frameProps.rowActions("nogroup"), ra);
    h.rowActionsProps.items[0].onClick();
    expect(h.editModalProps.items.find((i: any) => i.key === "s").label).toBe("enable");
    expect(h.editModalProps.items.find((i: any) => i.key === "e").title).toBe("Edit groups (e)");
    const head = textOf(t.root);
    expect(head).toContain("—");
    expect(head).toContain("not set up");
    expect(head).toContain(", sign-in wait");
    d();
    // nogroup is deleted elsewhere: the modal closes on the next read.
    h.listUsers.mockResolvedValue({ users: [uSelf, uAlice], groups: ["k9w:viewer", "team:dev"] });
    await vi.advanceTimersByTimeAsync(5_010); // the next read
    expect(textOf(t.root)).not.toContain("not set up");
    t.dispose();
  });

  it("role info falls back to the first group, then to the built-in ones; group titles and members of a locked group", async () => {
    h.listUsers.mockResolvedValue({ users: [], groups: [] });
    h.listGroups.mockResolvedValue({ groups: [] });
    const t0 = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.label).toBe("Groups and their users");
    act(t0, "roleInfo");
    expect(h.roleInfoDlgProps.group).toBe(BUILTIN_GROUPS[0]);
    expect(h.roleInfoDlgProps.groups).toEqual(BUILTIN_GROUPS);
    h.roleInfoDlgProps.onClose();
    // An empty tree: nothing under the cursor.
    act(t0, "groupMembers");
    expect(t0.flash).toHaveBeenLastCalledWith("add members: select a group", "warn");
    t0.dispose();

    h.listUsers.mockResolvedValue({ users: [], groups: ["team:dev"] });
    const t1 = setup();
    await vi.advanceTimersByTimeAsync(10);
    act(t1, "roleInfo");
    expect(h.roleInfoDlgProps.group).toBe("team:dev");
    h.roleInfoDlgProps.onClose();
    t1.dispose();

    const gTwo: AdminGroup = { name: "team:two", builtin: false, members: ["alice", "bob"], bindings: [] };
    h.listUsers.mockResolvedValue({ users: [uAlice, uBob], groups: ["team:two", "team:empty", "team:locked"], lockedGroups: ["team:locked"] });
    h.listGroups.mockResolvedValue({ groups: [gTwo, gEmpty, gLocked] });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    const ra = createNode("ra");
    const titles = (uid: string) => {
      const d = render(() => h.frameProps.rowActions(uid), ra);
      const out = h.rowActionsProps.items.map((i: any) => i.title);
      d();
      return out;
    };
    expect(titles("g:team:locked")).toEqual(["What this group can do (i)", CLUSTER_ADMIN_ONLY, CLUSTER_ADMIN_ONLY]);
    expect(titles("g:team:empty")[2]).toBe("Delete the group (D)");
    expect(titles("g:team:two")[2]).toBe("team:two still has members: remove them first");
    // The group buttons run the keys of the group row.
    const dg = render(() => h.frameProps.rowActions("g:team:two"), ra);
    h.rowActionsProps.items[1].onClick();
    expect(h.membersDlgProps.group).toBe("team:two");
    h.membersDlgProps.onCancel();
    h.rowActionsProps.items[2].onClick();
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("still has 2 members"), "warn");
    dg();
    // The last member of a group is drawn as the last branch.
    expect(h.frameProps.cellClass("NAME", "bob", "u:team:two/bob")).toBe("tree-user last");
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "g:team:two");
    act(t, "groupDelete");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("still has 2 members (alice, bob)"), "warn");
    // The members dialog of a group that becomes locked while it is open: no new account from it.
    act(t, "groupMembers");
    expect(h.membersDlgProps.newUserOff).toBe("");
    h.listUsers.mockResolvedValue({ users: [uAlice, uBob], groups: ["team:two", "team:empty", "team:locked"], lockedGroups: ["team:locked", "team:two"] });
    await vi.advanceTimersByTimeAsync(5_010); // the next read
    expect(h.membersDlgProps.newUserOff).toBe(CLUSTER_ADMIN_ONLY);
    t.dispose();
  });

  it("reset password with no link, a scoped admin's edit modal, and add for a non-admin", async () => {
    h.listUsers.mockResolvedValue({ users: [uAlice], groups: ["k9w:viewer"] });
    h.listGroups.mockResolvedValue({ groups: [gViewer] });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "u:k9w:viewer/alice");
    act(t, "userPassword");
    h.userOp.mockResolvedValueOnce({});
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.userOp).toHaveBeenCalledWith("alice", "reset-password");
    expect(h.enrollDlgProps).toBeNull();
    t.dispose();

    h.listUsers.mockResolvedValue({ users: [uAlice], groups: [] });
    const ts = setup({ groups: ["k9w:viewer"], adminClusters: ["prod"] });
    await vi.advanceTimersByTimeAsync(10);
    const ra = createNode("ra");
    const d = render(() => h.frameProps.rowActions("alice"), ra);
    h.rowActionsProps.items[0].onClick();
    expect(h.editModalProps.items[0]).toMatchObject({ label: "edit groups", title: "Groups are for members of k9w:super-admin", disabled: true });
    d();
    ts.dispose();

    // The view's act for a viewer (the users keys are not bound for them): the scoped dialog, with no clusters.
    const tv = setup({ groups: ["k9w:viewer"] });
    act(tv, "userAdd");
    expect(h.scopedDlgProps.clusters).toEqual([]);
    tv.dispose();
  });
});

describe("UsersView in a cluster: members are changed on the users", () => {
  const users = (alice: string[] = ["k9w:viewer", "team:dev"]) => ({ users: [uSelf, { ...uAlice, groups: alice }, uBob], groups: ["k9w:viewer", "team:dev"] });

  it("adds members by patching each user's groups, skipping who is already in or unknown, and shows the new links", async () => {
    const erin: AdminUser = { ...uBob, username: "erin", groups: [] };
    h.listUsers.mockResolvedValue({ ...users(), users: [...users().users, erin] });
    const t = setup({ inCluster: true });
    await vi.advanceTimersByTimeAsync(10);
    const act = (action: string) => t.view().act({ action } as Binding, {} as KeyboardEvent);
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "g:team:dev");
    act("groupMembers");
    expect(h.membersDlgProps.group).toBe("team:dev");
    const link = { username: "bob", link: "https://k9w/p/2", expiresAt: "2026-12-06T00:00:00Z" };
    h.patchUser.mockResolvedValueOnce({ promoted: [link] }).mockResolvedValueOnce({});
    h.membersDlgProps.onSave(["bob", "alice", "ghost", "erin"]);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.groupMembers).not.toHaveBeenCalled();
    expect(h.patchUser.mock.calls).toEqual([
      ["bob", { groups: ["k9w:viewer", "team:dev"] }],
      ["erin", { groups: ["team:dev"] }],
    ]);
    expect(h.promotedDlgProps.links).toEqual([link]);
    expect(t.flash).toHaveBeenCalledWith("bob, alice, ghost, erin added to team:dev; their sessions ended");
    t.dispose();
  });

  it("replaces previous built-in role when adding a member to a built-in role, and exposes top create user button", async () => {
    const dev: AdminUser = { ...uBob, username: "dev", groups: ["k9w:viewer", "team:dev"] };
    h.listUsers.mockResolvedValue({ users: [uSelf, dev], groups: ["k9w:viewer", "k9w:editor", "k9w:super-admin", "team:dev"] });
    const t = setup({ inCluster: true });
    await vi.advanceTimersByTimeAsync(10);

    // Top toolbar has create user (a) and opens UserDialog when clicked.
    const createBtn = h.toolbarProps.items.find((i: any) => i.key === "a" && i.label === "create user");
    expect(createBtn).toBeDefined();
    createBtn.onClick();
    expect(h.userDlgProps).not.toBeNull();
    h.userDlgProps.onCancel();

    // Add dev (currently in k9w:viewer + team:dev) to k9w:editor -> replaces k9w:viewer, keeps team:dev.
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "g:k9w:editor");
    t.view().act({ action: "groupMembers" } as Binding, {} as KeyboardEvent);
    h.patchUser.mockResolvedValueOnce({});
    h.membersDlgProps.onSave(["dev"]);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.patchUser.mock.calls).toEqual([["dev", { groups: ["team:dev", "k9w:editor"] }]]);
    t.dispose();
  });

  it("removes a member from a group; one who left it or was deleted since the dialog opened is skipped", async () => {
    h.listUsers.mockResolvedValue(users());
    const t = setup({ inCluster: true });
    await vi.advanceTimersByTimeAsync(10);
    const act = (action: string) => t.view().act({ action } as Binding, {} as KeyboardEvent);
    const removeAlice = () => {
      h.frameProps.m.selectKeyWhere((r: any) => r.uid === "u:team:dev/alice");
      act("memberRemove");
      expect(h.confirmDlgProps.title).toBe("Remove from group");
    };
    removeAlice();
    h.patchUser.mockResolvedValueOnce({});
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.patchUser.mock.calls).toEqual([["alice", { groups: ["k9w:viewer"] }]]);
    expect(t.flash).toHaveBeenLastCalledWith("alice removed from team:dev; their sessions ended");
    expect(h.promotedDlgProps).toBeNull();

    // Removed elsewhere while the dialog was open: the re-read shows it, nothing is patched.
    h.listUsers.mockResolvedValue(users());
    await vi.advanceTimersByTimeAsync(5_000);
    removeAlice();
    h.listUsers.mockResolvedValue(users(["k9w:viewer"]));
    await vi.advanceTimersByTimeAsync(5_000);
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.patchUser).toHaveBeenCalledTimes(1);

    // Deleted elsewhere: the same.
    h.listUsers.mockResolvedValue(users());
    await vi.advanceTimersByTimeAsync(5_000);
    removeAlice();
    h.listUsers.mockResolvedValue({ users: [uSelf, uBob], groups: ["k9w:viewer", "team:dev"] });
    await vi.advanceTimersByTimeAsync(5_000);
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.patchUser).toHaveBeenCalledTimes(1);
    t.dispose();
  });

  it("the edit modal of an account deleted elsewhere offers no action", async () => {
    h.listUsers.mockResolvedValue({ users: [uSelf, uAlice, uBob], groups: [] });
    h.listGroups.mockRejectedValue(new Error("no groups"));
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    // Toolbar "create group" button opens GroupDialog.
    h.toolbarProps.items.find((i: any) => i.key === "n")!.onClick();
    expect(h.groupDlgProps).toBeTruthy();
    h.groupDlgProps.onCancel();
    const raRoot = createNode("ra");
    const d = render(() => h.frameProps.rowActions("alice"), raRoot);
    h.rowActionsProps.items[0].onClick();
    expect(h.editModalProps.items.length).toBeGreaterThan(0);
    h.listUsers.mockResolvedValue({ users: [uSelf, uBob], groups: [] });
    await vi.advanceTimersByTimeAsync(5_000);
    expect(h.editModalProps.items).toEqual([]);
    d();
    t.dispose();
  });

  it("shows Telegram pairing in the edit modal and lets a super-admin unpair another user", async () => {
    h.listUsers.mockResolvedValue({ users: [uSelf, uAlice, uBob], groups: [] });
    h.listGroups.mockRejectedValue(new Error("no groups"));
    h.listTelegramPairings.mockResolvedValueOnce({
      pairings: {
        alice: { username: "alice", tgUserId: 700, tgUsername: "alice_tg", tgName: "Alice TG", pairedAt: "2030-01-01T00:00:00Z" },
      },
    });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);

    const raRoot = createNode("ra");
    const d = render(() => h.frameProps.rowActions("alice"), raRoot);
    h.rowActionsProps.items[0].onClick();
    expect(textOf(t.root)).toContain("Alice TG (ID 700)");
    const unpairBtn = h.editModalProps.items.find((i: any) => i.label === "unpair Telegram");
    expect(unpairBtn.hidden).toBe(false);
    unpairBtn.onClick();
    // No Mattermost account is paired: its hidden entry asks nothing.
    const asked = h.confirmDlgProps;
    h.editModalProps.items.find((i: any) => i.label === "unpair Mattermost").onClick();
    expect(h.confirmDlgProps).toBe(asked);
    expect(h.confirmDlgProps.title).toBe("Unpair Telegram");

    // Confirm unpair -> calls adminUnpairTelegram, next reload handles pairings fetch failure gracefully
    h.listTelegramPairings.mockRejectedValueOnce(new Error("pairings down"));
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.adminUnpairTelegram).toHaveBeenCalledWith("alice");
    expect(t.flash).toHaveBeenLastCalledWith("alice: Telegram unpaired");
    d();
    t.dispose();
  });

  it("shows Mattermost-only pairing under Chat apps without ID undefined, unpairs Mattermost separately, and notes TOTP on Reset 2FA", async () => {
    h.adminUnpairMattermost.mockReset().mockResolvedValue(undefined);
    h.listUsers.mockResolvedValue({ users: [uSelf, uAlice, uBob], groups: [] });
    h.listGroups.mockRejectedValue(new Error("no groups"));
    h.listTelegramPairings.mockResolvedValueOnce({
      pairings: {
        alice: { username: "alice", mmUserId: "mm-u-1", mmUsername: "alice_mm", mmPairedAt: "2030-01-01T00:00:00Z" },
      },
    });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);

    const raRoot = createNode("ra");
    const d = render(() => h.frameProps.rowActions("alice"), raRoot);
    h.rowActionsProps.items[0].onClick();
    const txt = textOf(t.root);
    expect(h.editModalProps.head.map((x: any) => x[0])).toContain("Chat apps");
    expect(txt).toContain("Mattermost: @alice_mm (ID mm-u-1)");
    expect(txt).not.toContain("undefined");

    const tgBtn = h.editModalProps.items.find((i: any) => i.label === "unpair Telegram");
    const mmBtn = h.editModalProps.items.find((i: any) => i.label === "unpair Mattermost");
    expect(tgBtn.hidden).toBe(true);
    expect(tgBtn.key).toBe("c");
    expect(mmBtn.hidden).toBe(false);
    expect(mmBtn.key).toBe("m");

    // Reset 2FA mentions chat pairing TOTP requirement when user is paired.
    const reset2faBtn = h.editModalProps.items.find((i: any) => i.label === "reset 2FA");
    reset2faBtn.onClick();
    expect(textOf(h.confirmDlgProps.message)).toContain("private Secret viewing needs a new TOTP authenticator");
    h.confirmDlgProps.onCancel();

    // Reopen and unpair Mattermost only.
    h.rowActionsProps.items[0].onClick();
    h.editModalProps.items.find((i: any) => i.label === "unpair Mattermost").onClick();
    expect(h.confirmDlgProps.title).toBe("Unpair Mattermost");
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.adminUnpairMattermost).toHaveBeenCalledWith("alice");
    expect(t.flash).toHaveBeenLastCalledWith("alice: Mattermost unpaired");
    d();
    t.dispose();
  });
});

describe("UsersView: sign-in warnings lead to the server settings", () => {
  it("opens the Server section at the setting each warning is about", async () => {
    h.listUsers.mockResolvedValue({ users: [], groups: [] });
    h.signInStatus.mockResolvedValue({
      delayed: [],
      unknownNames: 0,
      cap: 30,
      capPer: "1h0m0s",
      untrustedProxy: { peer: "10.0.0.9" },
      passkeys: { orphaned: 2, rpId: "k9w.example", stranded: [] },
    });
    for (const inCluster of [false, true]) {
      const t = setup({ inCluster });
      await vi.advanceTimersByTimeAsync(10);
      const jumps = findAll(t.root, "button").filter((b) => /Server →/.test(textOf(b)));
      expect(jumps).toHaveLength(2);
      for (const b of jumps) (b.props.onClick as () => void)();
      expect(t.navigate).toHaveBeenCalledTimes(2);
      expect(takeSettingFocus()).toBe("external-url");
      t.dispose();
    }
  });
});

describe("UsersView: a group's menu in a cluster", () => {
  it("has no Add group, since groups come from the deployment there", async () => {
    const builtin = BUILTIN_GROUPS.map((name) => ({ name, builtin: true, members: [] }));
    h.listUsers.mockResolvedValue({ users: [], groups: builtin });
    h.listGroups.mockResolvedValue({ groups: builtin });
    const t = setup({ inCluster: true });
    await vi.advanceTimersByTimeAsync(10);
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "g:k9w:viewer");
    const o = t.view().rowMenu!();
    expect(o.hidden).toContain("groupAdd");
    expect(o.hidden).toContain("groupDelete");
    expect(o.labels.select).toBe("Fold group");
    t.dispose();
  });
});

describe("UsersView: sparse pairing answers", () => {
  const open = (name: string) => {
    const d = render(() => h.frameProps.rowActions(name), createNode("ra"));
    h.rowActionsProps.items[0].onClick();
    return d;
  };
  const ask = (label: string) => {
    h.editModalProps.items.find((i: any) => i.label === label).onClick();
    const text = textOf(render2(h.confirmDlgProps.message));
    h.confirmDlgProps.onCancel();
    return text;
  };
  const render2 = (message: unknown) => {
    const root = createNode("msg");
    render(() => message as any, root);
    return root;
  };

  it("names a paired account by its id when the chat app gave no name, and says which pairing stays", async () => {
    h.listUsers.mockResolvedValue({ users: [uSelf, uAlice, uBob], groups: [] });
    h.listGroups.mockRejectedValue(new Error("no groups"));
    h.listTelegramPairings.mockResolvedValue({
      pairings: {
        alice: { username: "alice", tgUserId: 700, mmUserId: "mm-u-1" },
        bob: { username: "bob", tgUserId: 800, tgUsername: "bobby" },
      },
    });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    let d = open("alice");
    expect(textOf(t.root)).toContain("Telegram: paired (ID 700) · Mattermost: paired (ID mm-u-1)");
    const tg = ask("unpair Telegram");
    expect(tg).toContain("Unpair Telegram account 700 (ID 700)");
    expect(tg).toContain("Their Mattermost pairing is kept.");
    open("alice")();
    h.rowActionsProps.items[0].onClick();
    const mm = ask("unpair Mattermost");
    expect(mm).toContain("Unpair Mattermost account mm-u-1");
    expect(mm).toContain("Their Telegram pairing is kept.");
    d();
    d = open("bob");
    expect(textOf(t.root)).toContain("Telegram: @bobby (ID 800)");
    expect(ask("unpair Telegram")).toContain("Unpair Telegram account @bobby (ID 800)");
    d();
    t.dispose();
  });

  it("treats a pairing answer without a list as nobody paired, and ignores Enter on an empty list", async () => {
    h.listUsers.mockResolvedValue({ users: [], groups: [] });
    h.listTelegramPairings.mockResolvedValue({});
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(h.editModalProps).toBeNull();
    t.dispose();
  });
});
