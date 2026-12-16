// Tests for live per-(namespace, role) access check marks, fix texts, Recheck, and non-blocking render in Admin > Clusters > Edit > Access.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf, type Node } from "./test/renderer";
import type { AccessCheckResult, AdminCluster } from "./api";
import { ClusterEditModal } from "./components/ClusterEditModal";
import type { ClusterEditModalProps } from "./components/clusterEdit/types";

const apiMocks = vi.hoisted(() => ({
  listUsers: vi.fn(async () => ({ users: [] })),
  listGroups: vi.fn(async () => ({ groups: [] })),
  getNamespaces: vi.fn(async () => ["ready-ns", "blocked-ns", "nobind-ns", "slow-ns"]),
}));

vi.mock("./api", async (orig) => ({
  ...(await orig<typeof import("./api")>()),
  listUsers: () => apiMocks.listUsers(),
  listGroups: () => apiMocks.listGroups(),
  getNamespaces: () => apiMocks.getNamespaces(),
}));

vi.mock("./components/Dialogs", () => ({
  Modal: (p: { children: unknown }) => p.children,
  useDiscardGuard: (_dirty: () => boolean, cancel: () => void) => ({ request: cancel, dialog: () => null }),
}));

vi.mock("./components/MenuBox", () => ({
  Hints: () => createNode("hints"),
}));

vi.mock("./components/Select", () => ({
  Select: () => createNode("select"),
  Combobox: () => createNode("combobox"),
}));

vi.mock("./components/RbacDialog", () => ({
  RbacBody: () => createNode("rbac-body"),
  scrollRbacKey: () => false,
}));

vi.mock("./components/ShortcutsModal", () => ({
  ShortcutsModal: () => createNode("shortcuts"),
}));

function makeCluster(overrides: Partial<AdminCluster> = {}): AdminCluster {
  return {
    id: "default",
    displayName: "default",
    server: "https://kubernetes.default.svc",
    primary: true,
    status: "ok",
    mode: "impersonation",
    access: [
      { subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] },
      { subject: "user", name: "alice", role: "viewer", namespaces: ["ready-ns", "blocked-ns", "nobind-ns", "slow-ns"] },
    ],
    accessNamespaces: ["ready-ns", "nobind-ns", "slow-ns"],
    ...overrides,
  };
}

function flush(): Promise<void> {
  return new Promise((r) => setTimeout(r, 0));
}

function makeModalProps(overrides: Partial<ClusterEditModalProps> = {}): ClusterEditModalProps {
  return {
    cluster: makeCluster(),
    initialTab: "access",
    writable: true,
    onTestCluster: vi.fn(),
    onSaveGeneral: vi.fn(),
    onSavePrimary: vi.fn(),
    onSaveAccess: vi.fn(async () => ({ rbacStale: true })),
    onCheckAccess: vi.fn<NonNullable<ClusterEditModalProps["onCheckAccess"]>>(async () => ({ cluster: "default", mode: "impersonation", items: [] })),
    onSaveLook: vi.fn(),
    onLoadMetrics: vi.fn<ClusterEditModalProps["onLoadMetrics"]>(async () => ({ cluster: "default", source: "none", writable: true })),
    onSaveMetrics: vi.fn(),
    onTestMetrics: vi.fn(),
    onClearMetrics: vi.fn(),
    onLoadSizing: vi.fn<ClusterEditModalProps["onLoadSizing"]>(async () => ({ enabled: false, enabledSource: "deployment", deploymentEnabled: false, writable: true })),
    onSaveSizing: vi.fn(),
    onMarkRbacApplied: vi.fn(async () => true),
    onSaved: vi.fn(),
    onFlash: vi.fn(),
    onClose: vi.fn(),
    ...overrides,
  };
}

function mountModal(overrides: Partial<ClusterEditModalProps> = {}): { root: Node; dispose: () => void; props: ClusterEditModalProps } {
  const props = makeModalProps(overrides);
  const root = createNode("root");
  const dispose = render(() => createComponent(ClusterEditModal as any, props as any) as any, root);
  return { root, dispose, props };
}

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("AccessTab live namespace access check", () => {
  it("renders table immediately (non-blocking) and fills in ok, impersonation_not_allowed, no_binding, and unknown marks", async () => {
    let resolveCheck!: (v: AccessCheckResult) => void;
    const onCheckAccess = vi.fn(
      () =>
        new Promise<AccessCheckResult>((r) => {
          resolveCheck = r;
        }),
    );

    const { root, dispose } = mountModal({ onCheckAccess });
    try {
      // Non-blocking: table and chips render immediately before check resolves.
      expect(onCheckAccess).toHaveBeenCalledTimes(1);
      expect(onCheckAccess).toHaveBeenCalledWith(false);
      const chipsBefore = findAll(root, "span").filter((n) => String(n.props.class ?? "").includes("ac-chip"));
      expect(chipsBefore).toHaveLength(4);
      // blocked-ns is outside the Helm list: marked "!" at once, before any check.
      expect(chipsBefore.filter((c) => c.props["data-ac-status"] === "removed_from_helm").map((c) => textOf(c))).toEqual(["blocked-ns!"]);
      expect(chipsBefore.filter((c) => c.props["data-ac-status"] !== "removed_from_helm").every((c) => c.props["data-ac-status"] === undefined)).toBe(true);

      const recheckBefore = findAll(root, "button").find((n) => "data-ac-recheck" in n.props)!;
      expect(recheckBefore.props.disabled).toBe(true);
      expect(textOf(recheckBefore)).toContain("Checking…");

      // Resolve live check with all four statuses.
      resolveCheck({
        cluster: "default",
        mode: "impersonation",
        items: [
          { namespace: "ready-ns", role: "viewer", group: "k9w:ns:ready-ns:viewer", status: "ok" },
          { namespace: "blocked-ns", role: "viewer", group: "k9w:ns:blocked-ns:viewer", status: "impersonation_not_allowed" },
          { namespace: "nobind-ns", role: "viewer", group: "k9w:ns:nobind-ns:viewer", status: "no_binding", message: "cannot list pods in nobind-ns" },
          { namespace: "slow-ns", role: "viewer", group: "k9w:ns:slow-ns:viewer", status: "unknown", message: "API server timed out" },
        ],
      });
      await flush();

      const chips = findAll(root, "span").filter((n) => String(n.props.class ?? "").includes("ac-chip"));
      const byStatus = Object.fromEntries(chips.map((c) => [c.props["data-ac-status"], c]));

      expect(textOf(byStatus.ok!)).toContain("ready-ns");
      expect(textOf(byStatus.ok!)).toContain("✓");
      expect(String(byStatus.ok!.props.title)).toContain("ready");

      // Outside the Helm list, the "!" mark wins over the live impersonation_not_allowed result.
      expect(textOf(byStatus.removed_from_helm!)).toContain("blocked-ns");
      expect(textOf(byStatus.removed_from_helm!)).toContain("!");
      expect(String(byStatus.removed_from_helm!.props.title)).toContain("cannot see namespace blocked-ns");

      expect(textOf(byStatus.no_binding!)).toContain("nobind-ns");
      expect(textOf(byStatus.no_binding!)).toContain("⚠");
      expect(String(byStatus.no_binding!.props.title)).toContain("no RoleBinding");

      expect(textOf(byStatus.unknown!)).toContain("slow-ns");
      expect(textOf(byStatus.unknown!)).toContain("?");
      expect(String(byStatus.unknown!.props.title)).toContain("API server timed out");

      // In-cluster Helm snippet warning present for impersonation_not_allowed.
      const missingWarn = findAll(root, "div").find((n) => "data-ac-missing-ns" in n.props)!;
      expect(textOf(missingWarn)).toContain("Not allowed by Helm (rbac.accessNamespaces)");
      expect(textOf(missingWarn)).toContain("blocked-ns");
      expect(textOf(missingWarn)).toContain("rbac:\n  accessNamespaces:");

      // no_binding fix banner with exact Helm / y guidance.
      const noBindWarn = findAll(root, "div").find((n) => "data-ac-no-binding" in n.props)!;
      expect(textOf(noBindWarn)).toContain("No RoleBinding");
      expect(textOf(noBindWarn)).toContain("nobind-ns (viewer)");
      expect(textOf(noBindWarn)).toContain("Set rbac.accessBindings: true in Helm, or apply the RoleBindings from the RBAC YAML section below.");
      expect(textOf(noBindWarn)).toContain("Open RBAC YAML");

      // unknown banner with message.
      const unknownNote = findAll(root, "div").find((n) => "data-ac-check-unknown" in n.props)!;
      expect(textOf(unknownNote)).toContain("slow-ns (viewer): API server timed out");

      // Recheck button is enabled again.
      const recheckAfter = findAll(root, "button").find((n) => "data-ac-recheck" in n.props)!;
      expect(recheckAfter.props.disabled).toBe(false);
      expect(textOf(recheckAfter)).toContain("Recheck");
    } finally {
      dispose();
    }
  });

  it("rechecks with refresh=true on <Recheck> click, r key, and after Save", async () => {
    let callNum = 0;
    const onCheckAccess = vi.fn(async (_refresh?: boolean): Promise<AccessCheckResult> => {
      callNum++;
      return {
        cluster: "default",
        mode: "impersonation",
        items: [
          {
            namespace: "nobind-ns",
            role: "viewer",
            group: "k9w:ns:nobind-ns:viewer",
            status: callNum === 1 ? "no_binding" : "ok",
          },
        ],
      };
    });
    const cluster = makeCluster({
      access: [
        { subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] },
        { subject: "user", name: "alice", role: "viewer", namespaces: ["nobind-ns", "ready-ns"] },
      ],
      accessNamespaces: ["nobind-ns", "ready-ns"],
    });

    const onSaveAccess = vi.fn(async () => ({ rbacStale: true }));
    const { root, dispose } = mountModal({ cluster, onCheckAccess, onSaveAccess });
    try {
      await flush();
      expect(onCheckAccess).toHaveBeenNthCalledWith(1, false);
      expect(findAll(root, "div").filter((n) => "data-ac-no-binding" in n.props)).toHaveLength(1);

      // Click <Recheck> -> refresh=true, status flips to ok.
      const recheckBtn = findAll(root, "button").find((n) => "data-ac-recheck" in n.props)!;
      recheckBtn.props.onClick?.();
      await flush();
      expect(onCheckAccess).toHaveBeenNthCalledWith(2, true);
      expect(findAll(root, "div").filter((n) => "data-ac-no-binding" in n.props)).toHaveLength(0);
      const okChip = findAll(root, "span").find((n) => n.props["data-ac-status"] === "ok");
      expect(okChip).toBeTruthy();

      // Press 'r' key inside modal -> refresh=true.
      const wrap = findAll(root, "div").find((n) => n.props.class === "ce-wrap")!;
      const preventDefault = vi.fn();
      const stopPropagation = vi.fn();
      wrap.props.onKeyDown?.({ key: "r", metaKey: false, altKey: false, ctrlKey: false, target: null, preventDefault, stopPropagation });
      await flush();
      expect(preventDefault).toHaveBeenCalled();
      expect(onCheckAccess).toHaveBeenNthCalledWith(3, true);

      // Edit row 2, remove "ready-ns", click Save -> triggers onSaveAccess then onCheckAccess(true).
      const editBtn = findAll(root, "button").find((n) => n.props["aria-label"] === "edit row 2")!;
      editBtn.props.onClick?.();
      const removeNsBtn = findAll(root, "button").find((n) => n.props["aria-label"] === "remove namespace ready-ns")!;
      removeNsBtn.props.onClick?.();
      const saveBtn = findAll(root, "button").find((n) => String(n.props.class ?? "").includes("ce-save"))!;
      expect(saveBtn.props.disabled).toBe(false);
      saveBtn.props.onClick?.();
      await flush();
      expect(onSaveAccess).toHaveBeenCalledTimes(1);
      expect(onCheckAccess).toHaveBeenNthCalledWith(4, true);
    } finally {
      dispose();
    }
  });

  it("shows status marks for remote clusters without the Helm snippet", async () => {
    const remote = makeCluster({
      id: "prod",
      displayName: "Prod",
      primary: false,
      accessNamespaces: undefined,
      access: [
        { subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] },
        { subject: "user", name: "bob", role: "editor", namespaces: ["app-a", "app-b", "app-c"] },
      ],
    });
    const onCheckAccess = vi.fn(
      async (): Promise<AccessCheckResult> => ({
        cluster: "prod",
        mode: "impersonation",
        items: [
          { namespace: "app-a", role: "editor", group: "k9w:ns:app-a:editor", status: "ok" },
          { namespace: "app-b", role: "editor", group: "k9w:ns:app-b:editor", status: "impersonation_not_allowed" },
          { namespace: "app-c", role: "editor", group: "k9w:ns:app-c:editor", status: "no_binding", message: "cannot patch deployments in app-c" },
        ],
      }),
    );

    const { root, dispose } = mountModal({ cluster: remote, onCheckAccess });
    try {
      await flush();
      // Helm snippet callout must NOT appear on remote cluster.
      expect(findAll(root, "div").filter((n) => "data-ac-missing-ns" in n.props)).toHaveLength(0);
      // Remote impersonation-denied warning appears with RBAC YAML button and no Helm snippet.
      const remoteImp = findAll(root, "div").find((n) => "data-ac-remote-imp" in n.props)!;
      expect(textOf(remoteImp)).toContain("app-b (editor)");
      expect(textOf(remoteImp)).toContain("from the RBAC YAML section below");
      expect(textOf(remoteImp)).not.toContain("helm upgrade");

      // no_binding warning directs to RBAC YAML below without Helm rbac.accessBindings.
      const noBind = findAll(root, "div").find((n) => "data-ac-no-binding" in n.props)!;
      expect(textOf(noBind)).toContain("app-c (editor)");
      expect(textOf(noBind)).toContain("from the RBAC YAML section below");
      expect(textOf(noBind)).not.toContain("rbac.accessBindings");

      // Status marks appear on chips.
      const chips = findAll(root, "span").filter((n) => String(n.props.class ?? "").includes("ac-chip"));
      expect(chips.map((c) => c.props["data-ac-status"])).toEqual(["ok", "impersonation_not_allowed", "no_binding"]);
    } finally {
      dispose();
    }
  });

  it("skips live check on shared-identity clusters and handles check errors non-blockingly", async () => {
    const sharedCheck = vi.fn();
    const sharedMount = mountModal({
      cluster: makeCluster({ id: "ro", primary: false, mode: "shared" }),
      onCheckAccess: sharedCheck,
    });
    try {
      await flush();
      expect(sharedCheck).not.toHaveBeenCalled();
      expect(findAll(sharedMount.root, "button").filter((n) => "data-ac-recheck" in n.props)).toHaveLength(0);
    } finally {
      sharedMount.dispose();
    }

    const errMount = mountModal({
      onCheckAccess: vi.fn(async () => {
        throw new Error("503 cluster unreachable");
      }),
    });
    try {
      await flush();
      const unk = findAll(errMount.root, "div").find((n) => "data-ac-check-unknown" in n.props)!;
      expect(textOf(unk)).toContain("cluster unreachable");
      // Table still rendered.
      expect(findAll(errMount.root, "span").filter((n) => String(n.props.class ?? "").includes("ac-chip"))).toHaveLength(4);
    } finally {
      errMount.dispose();
    }
  });
});
