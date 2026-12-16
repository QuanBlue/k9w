// Tests for the Helm rbac.accessNamespaces-restricted namespace picker in Admin > Clusters > Edit > Access and AccessDialog.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  namespacePickerDecision,
  namespacePickerOptions,
  newAccessNamespaceProblem,
  typedWantedNamespace,
} from "./access";
import type { AccessCheckResult, AccessEntry, AdminCluster } from "./api";
import { AccessDialog } from "./components/AccessDialog";
import { ClusterEditModal } from "./components/ClusterEditModal";
import type { ClusterEditModalProps } from "./components/clusterEdit/types";
import { createComponent, createNode, findAll, render, textOf, type Node } from "./test/renderer";

const apiMocks = vi.hoisted(() => ({
  listUsers: vi.fn(async () => ({ users: [{ username: "alice" }, { username: "bob" }, { username: "carol" }] })),
  listGroups: vi.fn(async () => ({ groups: [{ name: "k9w:super-admin" }] })),
  getNamespaces: vi.fn(async () => ["default", "kube-system", "team-a", "team-b"]),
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

const combos = vi.hoisted(() => [] as Array<any>);
const selects = vi.hoisted(() => [] as Array<any>);
vi.mock("./components/Select", () => ({
  Select: (p: any) => {
    void p.value;
    void p.options;
    void p.disabled;
    selects.push(p);
    return createNode("select");
  },
  Combobox: (p: any) => {
    void p.value;
    void p.options;
    void p.disabled;
    void p.placeholder;
    void p.title;
    combos.push(p);
    const n = createNode("combobox");
    n.props = p;
    return n;
  },
}));

vi.mock("./components/RbacDialog", () => ({
  RbacBody: () => createNode("rbac-body"),
  scrollRbacKey: () => false,
}));

vi.mock("./components/ShortcutsModal", () => ({
  ShortcutsModal: () => createNode("shortcuts"),
}));

function flush(): Promise<void> {
  return new Promise((r) => setTimeout(r, 0));
}

function makePrimaryCluster(overrides: Partial<AdminCluster> = {}): AdminCluster {
  return {
    id: "default",
    displayName: "default",
    server: "https://kubernetes.default.svc",
    primary: true,
    status: "ok",
    mode: "impersonation",
    access: [{ subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] }],
    accessNamespaces: ["team-a", "ghost-ns"],
    ...overrides,
  };
}

function makeModalProps(overrides: Partial<ClusterEditModalProps> = {}): ClusterEditModalProps {
  return {
    cluster: makePrimaryCluster(),
    initialTab: "access",
    writable: true,
    onTestCluster: vi.fn(),
    onSaveGeneral: vi.fn(),
    onSavePrimary: vi.fn(),
    onSaveAccess: vi.fn(async () => ({ rbacStale: true })),
    onCheckAccess: vi.fn<NonNullable<ClusterEditModalProps["onCheckAccess"]>>(async () => ({
      cluster: "default",
      mode: "impersonation",
      items: [],
    })),
    onSaveLook: vi.fn(),
    onLoadMetrics: vi.fn<ClusterEditModalProps["onLoadMetrics"]>(async () => ({
      cluster: "default",
      source: "none",
      writable: true,
    })),
    onSaveMetrics: vi.fn(),
    onTestMetrics: vi.fn(),
    onClearMetrics: vi.fn(),
    onLoadSizing: vi.fn<ClusterEditModalProps["onLoadSizing"]>(async () => ({
      enabled: false,
      enabledSource: "deployment",
      deploymentEnabled: false,
      writable: true,
    })),
    onSaveSizing: vi.fn(),
    onMarkRbacApplied: vi.fn(async () => true),
    onSaved: vi.fn(),
    onFlash: vi.fn(),
    onClose: vi.fn(),
    ...overrides,
  };
}

function mountModal(overrides: Partial<ClusterEditModalProps> = {}): {
  root: Node;
  dispose: () => void;
  props: ClusterEditModalProps;
} {
  const props = makeModalProps(overrides);
  const root = createNode("root");
  const dispose = render(() => createComponent(ClusterEditModal as any, props as any) as any, root);
  return { root, dispose, props };
}

let clipboardWrite: ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.clearAllMocks();
  combos.length = 0;
  selects.length = 0;
  clipboardWrite = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText: clipboardWrite } });
  vi.stubGlobal("document", { querySelectorAll: () => [] });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("namespace picker pure helpers", () => {
  it("intersects rbac.accessNamespaces with live namespaces and marks missing ones as does not exist", () => {
    const live = ["default", "kube-system", "team-a", "team-b"];
    expect(namespacePickerOptions([], live, true, ["team-a", "ghost-ns"])).toEqual([
      { value: "team-a", label: "team-a" },
      { value: "ghost-ns", label: "ghost-ns", disabled: true, note: "does not exist" },
    ]);
    // Already-selected chips are omitted.
    expect(namespacePickerOptions(["team-a"], live, true, ["team-a", "ghost-ns"])).toEqual([
      { value: "ghost-ns", label: "ghost-ns", disabled: true, note: "does not exist" },
    ]);
    // Before live namespaces load, do not falsely mark entries as missing.
    expect(namespacePickerOptions([], [], false, ["team-a", "ghost-ns"])).toEqual([
      { value: "team-a", label: "team-a" },
      { value: "ghost-ns", label: "ghost-ns" },
    ]);
    // Unrestricted (undefined allowed) offers all live namespaces.
    expect(namespacePickerOptions(["default"], live, true, undefined)).toEqual(["kube-system", "team-a", "team-b"]);
  });

  it("evaluates typed namespaces and detects wanted namespaces outside Helm", () => {
    const live = ["default", "team-a", "team-b"];
    expect(namespacePickerDecision("team-a", ["team-a", "ghost-ns"], live, true)).toEqual({
      kind: "ok",
      namespace: "team-a",
    });
    expect(namespacePickerDecision("team-b", ["team-a", "ghost-ns"], live, true)).toEqual({
      kind: "not_in_helm",
      namespace: "team-b",
    });
    expect(namespacePickerDecision("ghost-ns", ["team-a", "ghost-ns"], live, true)).toEqual({
      kind: "does_not_exist",
      namespace: "ghost-ns",
    });
    expect(namespacePickerDecision("team-b", undefined, live, true)).toEqual({
      kind: "ok",
      namespace: "team-b",
    });

    // Prefix of an allowed option waits; non-matching valid name reports immediately.
    expect(typedWantedNamespace("team", ["team-a"], [])).toBe("");
    expect(typedWantedNamespace("team-b", ["team-a"], [])).toBe("team-b");
    expect(typedWantedNamespace("team-b", undefined, [])).toBe("");
  });

  it("validates new rows against rbac.accessNamespaces while keeping existing stale rows", () => {
    const prev: AccessEntry[] = [
      { subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] },
      { subject: "user", name: "alice", role: "viewer", namespaces: ["stale-ns"] },
    ];
    // Keeping alice's stale row + adding allowed team-a row passes.
    expect(
      newAccessNamespaceProblem(
        prev,
        [...prev, { subject: "user", name: "bob", role: "viewer", namespaces: ["team-a"] }],
        ["team-a"],
      ),
    ).toBe("");
    // Adding bob in team-b fails and names rbac.accessNamespaces.
    expect(
      newAccessNamespaceProblem(
        prev,
        [...prev, { subject: "user", name: "bob", role: "viewer", namespaces: ["team-b"] }],
        ["team-a"],
      ),
    ).toContain("rbac.accessNamespaces");
    // Escalating alice's role on stale-ns fails.
    expect(
      newAccessNamespaceProblem(
        prev,
        [{ subject: "user", name: "alice", role: "editor", namespaces: ["stale-ns"] }],
        ["team-a"],
      ),
    ).toContain("rbac.accessNamespaces");
    // Unrestricted when allowed is undefined.
    expect(
      newAccessNamespaceProblem(
        prev,
        [...prev, { subject: "user", name: "bob", role: "viewer", namespaces: ["team-b"] }],
        undefined,
      ),
    ).toBe("");
  });
});

describe("AccessTab Helm rbac.accessNamespaces picker", () => {
  it("offers only rbac.accessNamespaces (marking missing ones does not exist) and blocks unlisted namespaces with inline note + snippet", async () => {
    const { root, dispose } = mountModal({
      cluster: makePrimaryCluster({ accessNamespaces: ["team-a", "ghost-ns"] }),
    });
    try {
      await flush();

      // Add a new row so the namespace picker Combobox is visible.
      const addBtn = findAll(root, "button").find((b) => textOf(b).includes("Add entry"))!;
      addBtn.props.onClick();

      const nsCombo = combos.filter((c) => c["aria-label"] === "row 2 add namespace").at(-1)!;
      expect(nsCombo.disabled).toBe(false);
      // Only team-a (exists) and ghost-ns (greyed with "does not exist"); default/kube-system/team-b are NOT offered.
      expect(nsCombo.options).toEqual([
        { value: "team-a", label: "team-a" },
        { value: "ghost-ns", label: "ghost-ns", disabled: true, note: "does not exist" },
      ]);

      // No picker note yet (list is non-empty and nothing unlisted was typed).
      expect(findAll(root, "div").filter((d) => "data-ac-ns-picker-note" in d.props)).toHaveLength(0);

      // Typing a namespace not in rbac.accessNamespaces shows the inline note + copyable YAML snippet instead of adding it.
      nsCombo.onInput("team-b");
      nsCombo.onKeyDown({ key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn() });

      // Must NOT have been added as a chip.
      const chipsAfterBlocked = findAll(root, "span").filter((n) => String(n.props.class ?? "").includes("ac-chip"));
      expect(chipsAfterBlocked).toHaveLength(0);

      // Visible note under the picker with exact wording, snippet, copy button, and accessBindings sentence.
      const note = findAll(root, "div").find((d) => "data-ac-ns-picker-note" in d.props)!;
      expect(note).toBeTruthy();
      const txt = textOf(note);
      expect(txt).toContain("team-b");
      expect(txt).toContain(
        "Only namespaces in the Helm value rbac.accessNamespaces can be granted here. To grant more, add them in Helm and run helm upgrade:",
      );
      expect(txt).toContain("rbac:\n  accessNamespaces: [team-a, ghost-ns, team-b]");
      expect(txt).toContain("Set rbac.accessBindings: true to let the chart create the RoleBindings.");

      const copyBtn = findAll(root, "button").find((b) => "data-ac-picker-copy" in b.props)!;
      copyBtn.props.onClick();
      await Promise.resolve();
      expect(clipboardWrite).toHaveBeenCalledWith("rbac:\n  accessNamespaces: [team-a, ghost-ns, team-b]");

      // Typing a listed-but-missing namespace does NOT add it and shows a does-not-exist note.
      nsCombo.onInput("ghost-ns");
      nsCombo.onKeyDown({ key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn() });
      expect(findAll(root, "span").filter((n) => String(n.props.class ?? "").includes("ac-chip"))).toHaveLength(0);
      const nonExist = findAll(root, "div").find((d) => "data-ac-ns-nonexistent" in d.props)!;
      expect(textOf(nonExist)).toContain("ghost-ns");
      expect(textOf(nonExist)).toContain("does not exist");

      // Picking an allowed existing namespace adds the chip and clears the note.
      nsCombo.onPick("team-a");
      const chips = findAll(root, "span").filter((n) => String(n.props.class ?? "").includes("ac-chip"));
      expect(chips.map((c) => textOf(c))).toEqual(["team-a×"]);
      expect(findAll(root, "div").filter((d) => "data-ac-ns-picker-note" in d.props)).toHaveLength(0);
    } finally {
      dispose();
    }
  });

  it("shows empty-list note, disables namespace-scoped additions, and keeps all-namespaces rows available when rbac.accessNamespaces is empty", async () => {
    // 1. Restricted k9w cluster admin (who can only add namespace-scoped rows): Add entry button is disabled.
    const restrictedMount = mountModal({
      cluster: makePrimaryCluster({ accessNamespaces: [] }),
      restricted: true,
    });
    try {
      await flush();
      const addBtn = findAll(restrictedMount.root, "button").find((b) => textOf(b).includes("Add entry"))!;
      expect(addBtn.props.disabled).toBe(true);
      const note = findAll(restrictedMount.root, "div").find((d) => "data-ac-ns-picker-note" in d.props)!;
      expect(textOf(note)).toContain(
        "Only namespaces in the Helm value rbac.accessNamespaces can be granted here. To grant more, add them in Helm and run helm upgrade:",
      );
      expect(textOf(note)).toContain("rbac:\n  accessNamespaces: []");
      expect(textOf(note)).toContain("Set rbac.accessBindings: true to let the chart create the RoleBindings.");
    } finally {
      restrictedMount.dispose();
    }

    // 2. Super-admin: visible note shown, namespace picker disabled, but all-namespaces rows can still be added and saved.
    const onSaveAccess = vi.fn(async () => ({ rbacStale: true }));
    const superMount = mountModal({
      cluster: makePrimaryCluster({ accessNamespaces: [] }),
      restricted: false,
      onSaveAccess,
    });
    try {
      await flush();
      const note = findAll(superMount.root, "div").find((d) => "data-ac-ns-picker-note" in d.props)!;
      expect(note).toBeTruthy();

      const addBtn = findAll(superMount.root, "button").find((b) => textOf(b).includes("Add entry"))!;
      expect(addBtn.props.disabled).toBe(false);
      addBtn.props.onClick();

      const nsCombo = combos.filter((c) => c["aria-label"] === "row 2 add namespace").at(-1)!;
      expect(nsCombo.disabled).toBe(true);
      expect(nsCombo.options).toEqual([]);

      // Fill user name and switch scope from none -> all, then Save.
      const nameCombo = combos.filter((c) => c["aria-label"] === "row 2 name").at(-1)!;
      nameCombo.onInput("carol");
      const scopeBtn = findAll(superMount.root, "button").find((b) =>
        String(b.props["aria-label"] ?? "").startsWith("row 2 scope"),
      )!;
      scopeBtn.props.onClick(); // none -> all

      const saveBtn = findAll(superMount.root, "button").find((b) => String(b.props.class ?? "").includes("ce-save"))!;
      expect(saveBtn.props.disabled).toBe(false);
      saveBtn.props.onClick();
      await flush();

      expect(onSaveAccess).toHaveBeenCalledTimes(1);
      expect(onSaveAccess).toHaveBeenCalledWith([
        { subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] },
        { subject: "user", name: "carol", role: "viewer", namespaces: [] },
      ]);
    } finally {
      superMount.dispose();
    }
  });

  it("keeps existing stale rows with ⚠ mark and preserves them when saving the table", async () => {
    const onSaveAccess = vi.fn(async () => ({ rbacStale: true }));
    const onCheckAccess = vi.fn(
      async (): Promise<AccessCheckResult> => ({
        cluster: "default",
        mode: "impersonation",
        items: [
          {
            namespace: "stale-ns",
            role: "viewer",
            group: "k9w:ns:stale-ns:viewer",
            status: "impersonation_not_allowed",
          },
        ],
      }),
    );

    const { root, dispose } = mountModal({
      cluster: makePrimaryCluster({
        access: [
          { subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] },
          { subject: "user", name: "alice", role: "viewer", namespaces: ["stale-ns"] },
        ],
        accessNamespaces: ["team-a"],
      }),
      onSaveAccess,
      onCheckAccess,
    });
    try {
      await flush();

      // Stale row chip is rendered with "!" and a hover text saying Helm removed it.
      const staleChip = findAll(root, "span").find(
        (n) => String(n.props.class ?? "").includes("ac-chip") && textOf(n).includes("stale-ns"),
      )!;
      expect(staleChip).toBeTruthy();
      expect(textOf(staleChip)).toContain("!");
      expect(String(staleChip.props.title)).toContain("not (or no longer) in rbac.accessNamespaces in Helm");
      expect(String(staleChip.props.title)).toContain("cannot see namespace stale-ns");
      // The row can only be removed: no <Edit>, the delete button stays.
      const staleRow = findAll(root, "fieldset").find((n) => Boolean(n.props.classList?.["ac-removed"]))!;
      expect(staleRow).toBeTruthy();
      expect(findAll(staleRow, "button").some((b) => textOf(b).includes("Edit"))).toBe(false);
      expect(findAll(staleRow, "button").some((b) => String(b.props.class ?? "").includes("ac-del"))).toBe(true);

      // Add a new row for bob in allowed team-a and Save -> alice's stale row MUST NOT be dropped.
      findAll(root, "button")
        .find((b) => textOf(b).includes("Add entry"))!
        .props.onClick();
      combos
        .filter((c) => c["aria-label"] === "row 3 name")
        .at(-1)!
        .onInput("bob");
      combos
        .filter((c) => c["aria-label"] === "row 3 add namespace")
        .at(-1)!
        .onPick("team-a");

      const saveBtn = findAll(root, "button").find((b) => String(b.props.class ?? "").includes("ce-save"))!;
      saveBtn.props.onClick();
      await flush();

      expect(onSaveAccess).toHaveBeenCalledTimes(1);
      expect(onSaveAccess).toHaveBeenCalledWith([
        { subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] },
        { subject: "user", name: "alice", role: "viewer", namespaces: ["stale-ns"] },
        { subject: "user", name: "bob", role: "viewer", namespaces: ["team-a"] },
      ]);
    } finally {
      dispose();
    }
  });

  it("keeps remote clusters, shared-identity clusters, and unknown accessNamespaces unrestricted", async () => {
    const cases: AdminCluster[] = [
      makePrimaryCluster({ id: "prod", primary: false, accessNamespaces: [] }),
      makePrimaryCluster({ accessNamespaces: undefined }),
      makePrimaryCluster({
        mode: "shared",
        accessNamespaces: [],
        ceiling: {
          known: true,
          wide: "admin",
          listed: true,
          namespaces: [
            { name: "team-a", max: "admin" },
            { name: "team-b", max: "admin" },
          ],
          hidden: 0,
        },
      }),
    ];

    for (const c of cases) {
      combos.length = 0;
      const { root, dispose } = mountModal({ cluster: c });
      try {
        await flush();
        expect(findAll(root, "div").filter((d) => "data-ac-ns-picker-note" in d.props)).toHaveLength(0);
        findAll(root, "button")
          .find((b) => textOf(b).includes("Add entry"))!
          .props.onClick();
        const nsCombo = combos.filter((x) => x["aria-label"] === "row 2 add namespace").at(-1)!;
        expect(nsCombo.disabled).toBe(false);
        nsCombo.onInput("team-b,");
        const chips = findAll(root, "span").filter((n) => String(n.props.class ?? "").includes("ac-chip"));
        expect(chips.map((x) => textOf(x))).toContain("team-b×");
      } finally {
        dispose();
      }
    }
  });
});

describe("AccessDialog Helm rbac.accessNamespaces picker", () => {
  it("restricts picker options, blocks unlisted namespaces with note+snippet, disables on empty, and keeps stale rows on Save", async () => {
    const onSave = vi.fn(async () => null);
    const cluster = makePrimaryCluster({
      access: [
        { subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] },
        { subject: "user", name: "alice", role: "viewer", namespaces: ["stale-ns"] },
      ],
      accessNamespaces: ["team-a", "ghost-ns"],
    });
    const root = createNode("root");
    const dispose = render(
      () => createComponent(AccessDialog as any, { cluster, onSave, onCancel: vi.fn() }) as any,
      root,
    );
    try {
      await flush();
      findAll(root, "button")
        .find((b) => textOf(b).includes("Add entry"))!
        .props.onClick();

      const nsCombo = combos.filter((c) => c["aria-label"] === "row 3 add namespace").at(-1)!;
      expect(nsCombo.options).toEqual([
        { value: "team-a", label: "team-a" },
        { value: "ghost-ns", label: "ghost-ns", disabled: true, note: "does not exist" },
      ]);

      // Typing an unlisted namespace shows the picker note and does not add it.
      nsCombo.onInput("team-b");
      nsCombo.onKeyDown({ key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn() });
      const note = findAll(root, "div").find((d) => "data-ac-ns-picker-note" in d.props)!;
      expect(textOf(note)).toContain("rbac:\n  accessNamespaces: [team-a, ghost-ns, team-b]");
      expect(textOf(note)).toContain("Set rbac.accessBindings: true to let the chart create the RoleBindings.");

      // Fill bob with allowed team-a and Save -> alice's stale-ns row is preserved.
      combos
        .filter((c) => c["aria-label"] === "row 3 name")
        .at(-1)!
        .onInput("bob");
      nsCombo.onPick("team-a");
      await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
      expect(onSave).toHaveBeenCalledWith([
        { subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] },
        { subject: "user", name: "alice", role: "viewer", namespaces: ["stale-ns"] },
        { subject: "user", name: "bob", role: "viewer", namespaces: ["team-a"] },
      ]);
    } finally {
      dispose();
    }

    // Empty list in AccessDialog disables Add entry for restricted cluster admin and shows note.
    const emptyRoot = createNode("root");
    const disposeEmpty = render(
      () =>
        createComponent(AccessDialog as any, {
          cluster: makePrimaryCluster({ accessNamespaces: [] }),
          restricted: true,
          onSave: vi.fn(async () => null),
          onCancel: vi.fn(),
        }) as any,
      emptyRoot,
    );
    try {
      await flush();
      const addBtn = findAll(emptyRoot, "button").find((b) => textOf(b).includes("Add entry"))!;
      expect(addBtn.props.disabled).toBe(true);
      const note = findAll(emptyRoot, "div").find((d) => "data-ac-ns-picker-note" in d.props)!;
      expect(textOf(note)).toContain("Only namespaces in the Helm value rbac.accessNamespaces can be granted here.");
    } finally {
      disposeEmpty();
    }
  });
});
