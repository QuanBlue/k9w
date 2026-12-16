// Tests for per-namespace impersonation_not_allowed hints (ViewProblem + Access table warnings).

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "./test/renderer";
import { accessNamespacesSnippet, canAdministerCluster, missingAccessNamespaces, rowMissingAccessNamespaces } from "./access";
import { ApiError, type AdminCluster, type Me } from "./api";
import { classifyApiError, classifyWsError } from "./apiProblem";
import { AccessDialog } from "./components/AccessDialog";
import { AccessTab } from "./components/clusterEdit/AccessTab";
import { createClusterEditStore } from "./components/clusterEdit/store";
import type { ClusterEditModalProps } from "./components/clusterEdit/types";
import { ViewProblem } from "./components/ViewStatus";
import { TableData } from "./table/data";
import { parseFrame } from "./ws/protocol";

const apiMocks = vi.hoisted(() => ({
  listUsers: vi.fn(async () => ({ users: [] })),
  listGroups: vi.fn(async () => ({ groups: [] })),
  getNamespaces: vi.fn(async () => ["default", "dms4", "kafka-kraft"]),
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

function makeMe(overrides: Partial<Me> = {}): Me {
  return {
    username: "alice",
    groups: ["k9w:viewer"],
    mode: "local",
    inCluster: true,
    clusterId: "default",
    superAdmin: false,
    adminClusters: [],
    features: { readOnly: true, exec: false, secretReveal: false, portForward: false },
    csrfToken: "tok",
    ...overrides,
  };
}

function makePrimaryCluster(overrides: Partial<AdminCluster> = {}): AdminCluster {
  return {
    id: "default",
    displayName: "default",
    server: "https://kubernetes.default.svc",
    primary: true,
    status: "ok",
    mode: "impersonation",
    access: [
      { subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] },
      { subject: "user", name: "bob", role: "viewer", namespaces: ["default", "dms-helpcenter", "dms4", "dms4-report", "kafka-kraft"] },
    ],
    accessNamespaces: [],
    ...overrides,
  };
}

let clipboardWrite: ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.clearAllMocks();
  clipboardWrite = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText: clipboardWrite } });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("accessNamespaces helpers", () => {
  it("builds a copyable YAML snippet merging current and sorted missing namespaces without duplicates", () => {
    expect(accessNamespacesSnippet([], ["dms4", "default", "dms4"])).toBe("rbac:\n  accessNamespaces: [default, dms4]");
    expect(accessNamespacesSnippet(["prod", "staging"], ["dms4", "default", "prod"])).toBe(
      "rbac:\n  accessNamespaces: [prod, staging, default, dms4]",
    );
  });

  it("computes missing namespaces only when allowed list is known", () => {
    const rows = [
      { role: "admin" as const, namespaces: [], none: false },
      { role: "viewer" as const, namespaces: ["default", "dms4", "kafka-kraft"], none: false },
      { role: "editor" as const, namespaces: ["dms4", "dms4-report"], none: false },
      { role: "viewer" as const, namespaces: [], none: true },
      { role: "cluster-admin" as const, namespaces: [], none: false },
      { role: "custom" as const, namespaces: [], none: false },
    ];
    expect(missingAccessNamespaces(rows, undefined)).toEqual([]);
    expect(missingAccessNamespaces(rows, ["default"])).toEqual(["dms4", "dms4-report", "kafka-kraft"]);
    expect(missingAccessNamespaces(rows, ["default", "dms4", "dms4-report", "kafka-kraft"])).toEqual([]);
    expect(rowMissingAccessNamespaces(rows[1]!, ["default"])).toEqual(["dms4", "kafka-kraft"]);
    expect(rowMissingAccessNamespaces(rows[0]!, [])).toEqual([]);
  });

  it("checks canAdministerCluster for super-admin, cluster-admin, and regular users", () => {
    expect(canAdministerCluster(makeMe({ superAdmin: true }), "default")).toBe(true);
    expect(canAdministerCluster(makeMe({ superAdmin: true }), "prod")).toBe(true);
    expect(canAdministerCluster(makeMe({ adminClusters: ["default"] }), "default")).toBe(true);
    expect(canAdministerCluster(makeMe({ adminClusters: ["default"] }), "prod")).toBe(false);
    expect(canAdministerCluster(makeMe(), "default")).toBe(false);
    expect(canAdministerCluster(makeMe({ mode: "dev", superAdmin: true }), "default")).toBe(false);
  });
});

describe("wire protocol & classification for impersonation_not_allowed", () => {
  it("parses WS err frame fields and preserves them in TableData", () => {
    const frame = parseFrame(
      JSON.stringify({
        id: "1",
        t: "err",
        code: 403,
        reason: "impersonation_not_allowed",
        message: 'groups "k9w:ns:default:viewer" is forbidden: cannot impersonate resource "groups"',
        group: "k9w:ns:default:viewer",
        namespace: "default",
        role: "viewer",
      }),
    );
    expect(frame).toEqual({
      id: "1",
      t: "err",
      code: 403,
      reason: "impersonation_not_allowed",
      message: 'groups "k9w:ns:default:viewer" is forbidden: cannot impersonate resource "groups"',
      group: "k9w:ns:default:viewer",
      namespace: "default",
      role: "viewer",
    });

    const td = new TableData();
    td.apply(frame as any);
    expect(td.error).toMatchObject({
      code: 403,
      reason: "impersonation_not_allowed",
      group: "k9w:ns:default:viewer",
      namespace: "default",
      role: "viewer",
    });

    const prob = classifyWsError(td.error!);
    expect(prob).toEqual({
      kind: "error",
      title: "k9w is not allowed to act as k9w:ns:default:viewer on this cluster.",
      impersonation: { group: "k9w:ns:default:viewer", namespace: "default", role: "viewer" },
      retrying: false,
    });
  });

  it("classifies REST 403 impersonation_not_allowed ApiError", () => {
    const err = new ApiError(403, "impersonation_not_allowed", "forbidden", undefined, {
      error: {
        code: "impersonation_not_allowed",
        message: 'groups "k9w:ns:dms4:editor" is forbidden',
        group: "k9w:ns:dms4:editor",
        namespace: "dms4",
        role: "editor",
      },
    });
    expect(classifyApiError(err)).toEqual({
      kind: "error",
      title: "k9w is not allowed to act as k9w:ns:dms4:editor on this cluster.",
      impersonation: { group: "k9w:ns:dms4:editor", namespace: "dms4", role: "editor" },
      retrying: false,
    });
  });
});

describe("ViewProblem impersonation panel", () => {
  const impProblem = classifyWsError({
    code: 403,
    reason: "impersonation_not_allowed",
    message: 'groups "k9w:ns:default:viewer" is forbidden',
    group: "k9w:ns:default:viewer",
    namespace: "default",
    role: "viewer",
  });

  it("shows Helm values fix, copyable snippet, RoleBindings instruction, and Retry for cluster admins", async () => {
    const onRetry = vi.fn();
    const onFlash = vi.fn();
    const me = makeMe({
      superAdmin: true,
      accessNamespaces: ["team-a"],
      access: { role: "viewer", all: false, namespaces: ["default", "dms4"] },
    });
    const root = createNode("root");
    const dispose = render(
      () => createComponent(ViewProblem as any, { problem: impProblem, me, onRetry, onFlash }) as any,
      root,
    );
    try {
      const txt = textOf(root);
      expect(txt).toContain("k9w is not allowed to act as k9w:ns:default:viewer on this cluster.");
      expect(txt).toContain("Add the namespace to rbac.accessNamespaces in the Helm values and run helm upgrade:");
      expect(txt).toContain("rbac:\n  accessNamespaces: [team-a, default, dms4]");
      expect(txt).toContain("then apply the RoleBindings from Admin › Clusters (y on the row).");
      expect(txt).toContain("Retry");

      const copyBtn = findAll(root, "button").find((n) => "data-vp-copy" in n.props)!;
      copyBtn.props.onClick?.();
      await Promise.resolve();
      expect(clipboardWrite).toHaveBeenCalledWith("rbac:\n  accessNamespaces: [team-a, default, dms4]");

      const retryBtn = findAll(root, "button").find((n) => String(n.props.class ?? "").includes("vp-retry"))!;
      retryBtn.props.onClick?.();
      expect(onRetry).toHaveBeenCalledTimes(1);
    } finally {
      dispose();
    }
  });

  it("shows plain ask-an-admin hint without Helm snippet for non-admin users", () => {
    const onRetry = vi.fn();
    const me = makeMe({ superAdmin: false, adminClusters: [] });
    const root = createNode("root");
    const dispose = render(
      () => createComponent(ViewProblem as any, { problem: impProblem, me, onRetry }) as any,
      root,
    );
    try {
      const txt = textOf(root);
      expect(txt).toContain("k9w is not allowed to act as k9w:ns:default:viewer on this cluster.");
      expect(txt).toContain("Ask a k9w admin to allow namespace default (Helm value rbac.accessNamespaces).");
      expect(txt).not.toContain("helm upgrade");
      expect(txt).not.toContain("accessNamespaces: [");
      expect(findAll(root, "button").some((n) => String(n.props.class ?? "").includes("vp-retry"))).toBe(true);
    } finally {
      dispose();
    }
  });

  it("shows remote-cluster RBAC manifest guidance when clusterId is not default", () => {
    const adminMe = makeMe({ superAdmin: true, clusterId: "prod" });
    const root = createNode("root");
    const dispose = render(
      () => createComponent(ViewProblem as any, { problem: impProblem, me: adminMe, onRetry: vi.fn() }) as any,
      root,
    );
    try {
      const txt = textOf(root);
      expect(txt).toContain("Apply the updated RBAC manifest from Admin › Clusters (y on the row)");
      expect(txt).not.toContain("helm upgrade");
    } finally {
      dispose();
    }
  });
});

describe("Admin > Clusters Access table missing-namespaces warning", () => {
  function mountAccessTab(cluster: AdminCluster) {
    const modalProps: ClusterEditModalProps = {
      cluster,
      initialTab: "access",
      writable: true,
      onTestCluster: vi.fn(),
      onSaveGeneral: vi.fn(),
      onSavePrimary: vi.fn(),
      onSaveAccess: vi.fn(async () => ({})),
      onSaveLook: vi.fn(),
      onLoadMetrics: vi.fn(),
      onSaveMetrics: vi.fn(),
      onTestMetrics: vi.fn(),
      onClearMetrics: vi.fn(),
      onLoadSizing: vi.fn(),
      onSaveSizing: vi.fn(),
      onMarkRbacApplied: vi.fn(),
      onSaved: vi.fn(),
      onFlash: vi.fn(),
      onClose: vi.fn(),
    };
    const root = createNode("root");
    const dispose = render(() => {
      const store = createClusterEditStore(modalProps);
      return createComponent(AccessTab as any, { store }) as any;
    }, root);
    return { root, dispose };
  }

  it("warns non-blockingly on in-cluster primary cluster with all missing namespaces in the Helm snippet", async () => {
    const cluster = makePrimaryCluster({ accessNamespaces: ["default"] });
    const { root, dispose } = mountAccessTab(cluster);
    try {
      const warn = findAll(root, "div").filter((n) => "data-ac-missing-ns" in n.props);
      expect(warn).toHaveLength(1);
      const txt = textOf(warn[0]!);
      expect(txt).toContain("dms-helpcenter, dms4, dms4-report, kafka-kraft");
      expect(txt).toContain("rbac:\n  accessNamespaces: [default, dms-helpcenter, dms4, dms4-report, kafka-kraft]");
      expect(txt).toContain("helm upgrade");

      const chips = findAll(root, "span").filter((n) => String(n.props.class ?? "").includes("ac-chip"));
      const missingChips = chips.filter((n) => Boolean(n.props.classList?.["ac-chip-missing"]) || String(n.props.title ?? "").includes("not in Helm rbac.accessNamespaces"));
      expect(missingChips.map((c) => textOf(c))).toEqual(["dms-helpcenter!", "dms4!", "dms4-report!", "kafka-kraft!"]);

      const copyBtn = findAll(root, "button").find((n) => "data-ac-ns-copy" in n.props)!;
      copyBtn.props.onClick?.();
      await Promise.resolve();
      expect(clipboardWrite).toHaveBeenCalledWith(
        "rbac:\n  accessNamespaces: [default, dms-helpcenter, dms4, dms4-report, kafka-kraft]",
      );
    } finally {
      dispose();
    }
  });

  it("never warns for remote clusters, unknown accessNamespaces, shared identity, or fully covered namespaces", () => {
    const cases: AdminCluster[] = [
      // Remote cluster
      makePrimaryCluster({ id: "prod", primary: false, accessNamespaces: [] }),
      // Local/dev mode (accessNamespaces undefined = unknown)
      makePrimaryCluster({ accessNamespaces: undefined }),
      // Shared identity mode
      makePrimaryCluster({ mode: "shared", accessNamespaces: [] }),
      // All listed namespaces already covered
      makePrimaryCluster({ accessNamespaces: ["default", "dms-helpcenter", "dms4", "dms4-report", "kafka-kraft"] }),
    ];
    for (const c of cases) {
      const { root, dispose } = mountAccessTab(c);
      try {
        expect(findAll(root, "div").filter((n) => "data-ac-missing-ns" in n.props)).toHaveLength(0);
      } finally {
        dispose();
      }
    }
  });

  it("also shows the non-blocking warning in AccessDialog for in-cluster primary cluster", () => {
    const cluster = makePrimaryCluster({ accessNamespaces: [] });
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(AccessDialog as any, {
          cluster,
          onSave: async () => null,
          onCancel: () => {},
        }) as any,
      root,
    );
    try {
      const warn = findAll(root, "div").filter((n) => "data-ac-missing-ns" in n.props);
      expect(warn).toHaveLength(1);
      expect(textOf(warn[0]!)).toContain("rbac:\n  accessNamespaces: [default, dms-helpcenter, dms4, dms4-report, kafka-kraft]");
    } finally {
      dispose();
    }
  });
});
