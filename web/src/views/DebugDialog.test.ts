import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DebugFeatures } from "../api";
import {
  buildDebugMsg,
  debugFormError,
  debugImageLabel,
  defaultTargetContainer,
  podContainers,
  splitCommand,
} from "../debug";
import { debugImageProblem } from "../imageRef";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";

const h = vi.hoisted(() => ({
  getObjectJson: vi.fn(),
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getObjectJson: (...args: unknown[]) => h.getObjectJson(...args),
}));

import DebugDialog from "./DebugDialog";

const BASE_FEATURES: DebugFeatures = {
  enabled: true,
  node: false,
  images: [
    { image: "busybox:1.36", description: "basic shell tools" },
    { image: "nicolaka/netshoot:v0.13", description: "network troubleshooting" },
    { image: "alpine:3.21", description: "" },
  ],
  profiles: ["general", "baseline", "restricted", "netadmin"],
};

const byId = (root: Node, id: string): Node | undefined => {
  const stack: Node[] = [root];
  while (stack.length > 0) {
    const n = stack.pop()!;
    if (n.props.id === id) return n;
    for (let i = n.kids.length - 1; i >= 0; i--) stack.push(n.kids[i]!);
  }
  return undefined;
};

const pickSelect = (root: Node, id: string, value: string) => {
  const btn = byId(root, id);
  expect(btn, `Select #${id} should exist`).toBeDefined();
  btn!.props.onClick?.({ detail: 1 });
  const opt = findAll(root, "li").find((li) => li.props["data-value"] === value);
  expect(opt, `Option ${value} in #${id}`).toBeDefined();
  opt!.props.onClick?.({ preventDefault() {} });
};

const flush = async () => {
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
};

beforeEach(() => {
  h.getObjectJson.mockReset();
  vi.stubGlobal("document", {
    activeElement: null,
    getElementById: () => null,
    querySelector: () => null,
    addEventListener() {},
    removeEventListener() {},
  });
  vi.stubGlobal("window", {
    innerWidth: 1000,
    innerHeight: 800,
    addEventListener() {},
    removeEventListener() {},
  });
});

afterEach(() => vi.unstubAllGlobals());

describe("debug pure helpers", () => {
  it("splits shell commands with quotes and escapes", () => {
    expect(splitCommand("sh")).toEqual({ args: ["sh"] });
    expect(splitCommand("sh -c 'echo hello world'")).toEqual({ args: ["sh", "-c", "echo hello world"] });
    expect(splitCommand('sh -c "printf \\"a b\\""')).toEqual({ args: ["sh", "-c", 'printf "a b"'] });
    expect(splitCommand("sleep   infinity")).toEqual({ args: ["sleep", "infinity"] });
    expect(splitCommand("   ")).toEqual({ args: [] });
    expect(splitCommand("sh -c 'unterminated")).toEqual({ args: [], error: "unclosed quote in command" });
  });

  it("validates OCI image references", () => {
    expect(debugImageProblem("busybox:1.36")).toBe("");
    expect(debugImageProblem("nicolaka/netshoot:v0.13")).toBe("");
    expect(debugImageProblem("registry.local:5000/tools/debug:1.0@sha256:" + "a".repeat(64))).toBe("");
    expect(debugImageProblem("localhost:5000/dbg")).toBe("");
    expect(debugImageProblem("")).toContain("required");
    expect(debugImageProblem("busybox 1.36")).toContain("spaces");
    expect(debugImageProblem("a".repeat(256))).toContain("255");
    expect(debugImageProblem("busybox:bad tag")).toContain("spaces");
    expect(debugImageProblem("busybox:-bad")).toContain("tag");
    expect(debugImageProblem("busybox:bad:tag")).toContain("invalid");
    expect(debugImageProblem("busybox@sha256:short")).toContain("digest");
    expect(debugImageProblem("/leading/slash")).toContain("invalid");
    expect(debugImageProblem("UPPER/case")).toContain("invalid");

    expect(debugImageLabel({ image: "busybox:1.36", description: "basic shell tools" })).toBe("busybox:1.36 — basic shell tools");
    expect(debugImageLabel({ image: "alpine:3.21", description: "" })).toBe("alpine:3.21");
  });

  it("extracts pod containers and chooses default Target container", () => {
    const pod = {
      spec: {
        containers: [
          { name: "init-wait", image: "busybox" },
          { name: "app", image: "nginx:1.27" },
          { name: "sidecar", image: "envoy:1.30" },
        ],
      },
      status: {
        containerStatuses: [
          { name: "init-wait", state: { waiting: { reason: "CrashLoopBackOff" } } },
          { name: "app", state: { running: {} } },
          { name: "sidecar", state: { running: {} } },
        ],
      },
    };
    expect(podContainers(pod)).toEqual([
      { name: "init-wait", image: "busybox", running: false },
      { name: "app", image: "nginx:1.27", running: true },
      { name: "sidecar", image: "envoy:1.30", running: true },
    ]);
    // Defaults to first running container
    expect(defaultTargetContainer(pod)).toBe("app");
    // Respects preferred container (from ContainersList) when present
    expect(defaultTargetContainer(pod, "sidecar")).toBe("sidecar");
    // Falls back to first running when preferred does not exist
    expect(defaultTargetContainer(pod, "eph-old")).toBe("app");
    // Falls back to "" ("(none)") when no container is running
    expect(defaultTargetContainer({ spec: { containers: [{ name: "app" }] }, status: { containerStatuses: [{ name: "app", state: { waiting: {} } }] } })).toBe("");
  });

  it("validates and builds DebugMsg payloads for ephemeral, copy, and node modes", () => {
    const base = {
      target: { kind: "pod" as const, ns: "default", name: "web-0" },
      features: BASE_FEATURES,
      mode: "ephemeral" as const,
      image: "busybox:1.36",
      profile: "general" as const,
      targetContainer: "app",
      command: "sh -l",
      shareProcesses: true,
      stripLabels: true,
      stripProbes: true,
      setImages: {},
      replaceContainer: "",
      replaceCommand: "sleep infinity",
      attachTo: "debug" as const,
    };
    expect(debugFormError(base)).toBe("");
    expect(buildDebugMsg(base)).toEqual({
      op: "debug",
      mode: "ephemeral",
      ns: "default",
      pod: "web-0",
      image: "busybox:1.36",
      profile: "general",
      target: "app",
      command: ["sh", "-l"],
    });

    // Rejects image outside allowlist and empty allowlist
    expect(debugFormError({ ...base, image: "evil/img:latest" })).toContain("allowlist");
    expect(debugFormError({ ...base, features: { ...BASE_FEATURES, images: [] } })).toContain("no debug images");
    // Rejects copy setImage outside allowlist
    expect(debugFormError({ ...base, mode: "copy", setImages: { app: "evil/img:latest" } })).toContain("allowlist");
    // Rejects disallowed profile
    expect(debugFormError({ ...base, profile: "sysadmin" })).toContain("not allowed");

    // Copy mode with setImage, replaceCommand, attachTo
    const copyMsg = buildDebugMsg({
      ...base,
      mode: "copy",
      setImages: { app: "alpine:3.21", sidecar: "" },
      replaceContainer: "app",
      replaceCommand: "sleep infinity",
      attachTo: "app",
    });
    expect(copyMsg).toEqual({
      op: "debug",
      mode: "copy",
      ns: "default",
      pod: "web-0",
      image: "busybox:1.36",
      profile: "general",
      command: ["sh", "-l"],
      copy: {
        shareProcesses: true,
        stripLabels: true,
        stripProbes: true,
        setImage: { app: "alpine:3.21" },
        replaceCommand: { container: "app", command: ["sleep", "infinity"] },
        attachTo: "app",
      },
    });

    // Node mode ignores pod fields
    const nodeMsg = buildDebugMsg({
      ...base,
      target: { kind: "node", name: "worker-1" },
      mode: "node",
      command: "sh",
    });
    expect(nodeMsg).toEqual({
      op: "debug",
      mode: "node",
      node: "worker-1",
      image: "busybox:1.36",
      profile: "general",
      command: ["sh"],
    });
  });
});

describe("DebugDialog", () => {
  it("renders pod ephemeral defaults, allowlist Select, hides sysadmin unless enabled, and submits", async () => {
    h.getObjectJson.mockResolvedValueOnce({
      object: {
        spec: {
          containers: [
            { name: "stopped", image: "app:1" },
            { name: "web", image: "nginx:1.27" },
          ],
        },
        status: {
          containerStatuses: [
            { name: "stopped", state: { terminated: {} } },
            { name: "web", state: { running: {} } },
          ],
        },
      },
    });
    const onStart = vi.fn();
    const onClose = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(DebugDialog as any, {
          target: { kind: "pod", ns: "prod", name: "api-0" },
          features: BASE_FEATURES,
          onStart,
          onClose,
        }) as any,
      root,
    );
    await flush();

    // Title in k9s border, ephemeral persistence note, no copy options yet
    expect(textOf(root)).toContain("Debug pod prod/api-0");
    expect(byId(root, "dbg-mode")?.props["data-value"]).toBe("ephemeral");
    // Allowlist-only -> Select button showing the default first image; options show the description under it
    const imgBtn = byId(root, "dbg-image")!;
    expect(imgBtn.tag).toBe("button");
    expect(imgBtn.props["data-value"]).toBe("busybox:1.36");
    expect(textOf(imgBtn)).toContain("busybox:1.36");
    // Opening image dropdown shows descriptions when present and plain image when empty
    imgBtn.props.onClick({ detail: 1 });
    const imgOptTexts = findAll(root, "li").map((li) => textOf(li));
    expect(imgOptTexts.some((t) => t.includes("busybox:1.36") && t.includes("basic shell tools"))).toBe(true);
    expect(imgOptTexts.some((t) => t.includes("nicolaka/netshoot:v0.13") && t.includes("network troubleshooting"))).toBe(true);
    expect(imgOptTexts.some((t) => t.includes("alpine:3.21") && !t.includes("—"))).toBe(true);
    findAll(root, "li").find((li) => li.props["data-value"] === "busybox:1.36")!.props.onClick({ preventDefault() {} });
    // Default target container = first running ("web")
    expect(byId(root, "dbg-target")?.props["data-value"]).toBe("web");
    // Profile list does NOT contain sysadmin
    byId(root, "dbg-profile")!.props.onClick({ detail: 1 });
    const profVals = findAll(root, "li").map((li) => li.props["data-value"]);
    expect(profVals).toEqual(["general", "baseline", "restricted", "netadmin"]);
    expect(profVals).not.toContain("sysadmin");
    // Close profile popup by picking netadmin
    findAll(root, "li").find((li) => li.props["data-value"] === "netadmin")!.props.onClick({ preventDefault() {} });

    // Submit form
    findAll(root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    expect(onStart).toHaveBeenCalledWith({
      op: "debug",
      mode: "ephemeral",
      ns: "prod",
      pod: "api-0",
      image: "busybox:1.36",
      profile: "netadmin",
      target: "web",
      command: ["sh"],
    });
    dispose();
  });

  it("always uses allowlist Select and shows sysadmin when in profiles", async () => {
    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { containers: [{ name: "app", image: "distroless" }] }, status: {} } });
    const onStart = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(DebugDialog as any, {
          target: { kind: "pod", ns: "default", name: "app-0" },
          features: { ...BASE_FEATURES, profiles: [...BASE_FEATURES.profiles, "sysadmin"] },
          onStart,
          onClose: vi.fn(),
        }) as any,
      root,
    );
    await flush();

    // Image picker is always an allowlist Select button (never a free-text input)
    const imgBtn = byId(root, "dbg-image")!;
    expect(imgBtn.tag).toBe("button");
    pickSelect(root, "dbg-image", "nicolaka/netshoot:v0.13");
    expect(imgBtn.props["data-value"]).toBe("nicolaka/netshoot:v0.13");

    // Target defaults to "(none)" when no container is running
    expect(byId(root, "dbg-target")?.props["data-value"]).toBe("");

    // sysadmin profile is offered and displays privileged warning
    pickSelect(root, "dbg-profile", "sysadmin");
    expect(textOf(root)).toContain("privileged");

    findAll(root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    expect(onStart).toHaveBeenCalledWith({
      op: "debug",
      mode: "ephemeral",
      ns: "default",
      pod: "app-0",
      image: "nicolaka/netshoot:v0.13",
      profile: "sysadmin",
      command: ["sh"],
    });
    dispose();
  });

  it("switches to Copy pod mode with shareProcesses, stripLabels, stripProbes, setImage, replaceCommand, and attachTo", async () => {
    h.getObjectJson.mockResolvedValueOnce({
      object: {
        spec: {
          containers: [
            { name: "app", image: "myapp:1" },
            { name: "sidecar", image: "proxy:1" },
          ],
        },
        status: { containerStatuses: [{ name: "app", state: { running: {} } }] },
      },
    });
    const onStart = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(DebugDialog as any, {
          target: { kind: "pod", ns: "default", name: "crash-0" },
          features: BASE_FEATURES,
          onStart,
          onClose: vi.fn(),
        }) as any,
      root,
    );
    await flush();

    pickSelect(root, "dbg-mode", "copy");
    expect(byId(root, "dbg-target")).toBeUndefined();
    expect(textOf(root)).toContain("Copy options");
    // All three checkboxes default to checked; no keep-labels warning yet
    expect(byId(root, "dbg-share-proc")?.props.checked).toBe(true);
    expect(byId(root, "dbg-strip-labels")?.props.checked).toBe(true);
    expect(byId(root, "dbg-strip-probes")?.props.checked).toBe(true);
    const keepLabelsWarn = () => findAll(root, "p").find((p) => p.props.class === "confirm-warn" && textOf(p).includes("ReplicaSet"));
    expect(keepLabelsWarn()).toBeUndefined();

    // Unchecking stripLabels displays the ReplicaSet/Service adoption warning in confirm-warn style
    byId(root, "dbg-strip-labels")!.props.onChange({ currentTarget: { checked: false } });
    const warn = keepLabelsWarn();
    expect(warn).toBeDefined();
    expect(textOf(warn!)).toContain("Service");
    expect(textOf(warn!)).toContain("scale");
    // Re-checking stripLabels hides the warning again
    byId(root, "dbg-strip-labels")!.props.onChange({ currentTarget: { checked: true } });
    expect(keepLabelsWarn()).toBeUndefined();

    // Uncheck stripProbes
    byId(root, "dbg-strip-probes")!.props.onChange({ currentTarget: { checked: false } });
    // Pick container to replace command (default command is "sleep infinity")
    pickSelect(root, "dbg-replace-c", "app");
    expect(byId(root, "dbg-replace-cmd")?.props.value).toBe("sleep infinity");
    pickSelect(root, "dbg-attach", "app");
    // Set image override for sidecar also shows the image with its description
    byId(root, "dbg-img-sidecar")!.props.onClick({ detail: 1 });
    expect(findAll(root, "li").some((li) => textOf(li).includes("busybox:1.36") && textOf(li).includes("basic shell tools"))).toBe(true);
    findAll(root, "li").find((li) => li.props["data-value"] === "alpine:3.21")!.props.onClick({ preventDefault() {} });

    findAll(root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    expect(onStart).toHaveBeenCalledWith({
      op: "debug",
      mode: "copy",
      ns: "default",
      pod: "crash-0",
      image: "busybox:1.36",
      profile: "general",
      command: ["sh"],
      copy: {
        shareProcesses: true,
        stripLabels: true,
        stripProbes: false,
        setImage: { sidecar: "alpine:3.21" },
        replaceCommand: { container: "app", command: ["sleep", "infinity"] },
        attachTo: "app",
      },
    });
    dispose();
  });

  it("renders Node-only mode for node targets and closes on Cancel", () => {
    const onStart = vi.fn();
    const onClose = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(DebugDialog as any, {
          target: { kind: "node", name: "node-a" },
          features: { ...BASE_FEATURES, node: true },
          onStart,
          onClose,
        }) as any,
      root,
    );

    expect(h.getObjectJson).not.toHaveBeenCalled();
    expect(textOf(root)).toContain("Debug node node-a");
    expect(byId(root, "dbg-mode")).toBeUndefined();
    expect(textOf(root)).toContain("Node (host namespaces + /host)");
    expect(byId(root, "dbg-target")).toBeUndefined();

    findAll(root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    expect(onStart).toHaveBeenCalledWith({
      op: "debug",
      mode: "node",
      node: "node-a",
      image: "busybox:1.36",
      profile: "general",
      command: ["sh"],
    });

    const cancel = findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!;
    cancel.props.onClick();
    expect(onClose).toHaveBeenCalledTimes(1);
    dispose();
  });

  it("shows dynamic dim help lines under every field that update with selection", async () => {
    h.getObjectJson.mockResolvedValueOnce({
      object: {
        spec: { containers: [{ name: "app", image: "nginx:1.27" }] },
        status: { containerStatuses: [{ name: "app", state: { running: {} } }] },
      },
    });
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(DebugDialog as any, {
          target: { kind: "pod", ns: "default", name: "web-0" },
          features: { ...BASE_FEATURES, profiles: [...BASE_FEATURES.profiles, "sysadmin"] },
          onStart: vi.fn(),
          onClose: vi.fn(),
        }) as any,
      root,
    );
    await flush();

    const helpText = (key: string) => {
      const el = findAll(root, "div").find((d) => d.props["data-dbg-help"] === key);
      expect(el, `help line ${key} should render`).toBeDefined();
      return textOf(el!);
    };

    // The help of a dropdown is in its open list, under each choice; the ⓘ stays for the others.
    const optDesc = (id: string, value: string) => {
      byId(root, id)!.props.onClick?.({ detail: 1 });
      const li = findAll(root, "li").find((l) => l.props["data-value"] === value);
      expect(li, `Option ${value} in #${id}`).toBeDefined();
      const d = findAll(li!, "span").find((s) => s.props.class === "k-opt-desc");
      const text = d ? textOf(d) : "";
      byId(root, id)!.props.onClick?.({ detail: 1 });
      return text;
    };
    for (const k of ["mode", "image", "profile", "target"]) {
      expect(findAll(root, "div").find((d) => d.props["data-dbg-help"] === k), `no ⓘ for ${k}`).toBeUndefined();
    }
    expect(optDesc("dbg-mode", "ephemeral")).toContain("cannot be removed");
    expect(optDesc("dbg-mode", "copy")).toContain("CrashLoopBackOff");
    expect(helpText("command")).toContain("netshoot");
    for (const [prof, expectWord] of [
      ["general", "kubectl default"],
      ["baseline", "No extra privileges"],
      ["restricted", "RuntimeDefault seccomp"],
      ["netadmin", "NET_ADMIN"],
      ["sysadmin", "Privileged"],
    ] as const) {
      expect(optDesc("dbg-profile", prof)).toContain(expectWord);
    }
    expect(optDesc("dbg-target", "app")).toContain("/proc/<pid>/root");
    expect(optDesc("dbg-target", "")).toContain("only the pod network");

    // Copy pod: checkbox ⓘ tips, and the help of its dropdowns in their lists
    pickSelect(root, "dbg-mode", "copy");
    expect(helpText("share-processes")).toContain("process namespace");
    expect(helpText("strip-labels")).toContain("Services and ReplicaSets");
    expect(helpText("strip-probes")).toContain("liveness, readiness, and startup");
    expect(helpText("set-image")).toContain("admin list");
    expect(optDesc("dbg-replace-c", "")).toContain("CrashLoopBackOff");
    expect(optDesc("dbg-replace-c", "app")).toContain("app");
    pickSelect(root, "dbg-replace-c", "app");
    expect(helpText("replace-command")).toContain("sleep infinity");
    expect(optDesc("dbg-attach", "debug")).toContain("debug container");
    expect(optDesc("dbg-attach", "app")).toContain("directly to app");

    dispose();

    // Node mode shows node mode help line, configured namespace, and maps PSA/missing-namespace errors
    const nodeRoot = createNode("root");
    const disposeNode = render(
      () =>
        createComponent(DebugDialog as any, {
          target: { kind: "node", name: "worker-1" },
          features: { ...BASE_FEATURES, node: true, nodeNamespace: "ops-debug" },
          error: 'pods "k9w-node-1" is forbidden: violates PodSecurity "restricted:latest"',
          onStart: vi.fn(),
          onClose: vi.fn(),
        }) as any,
      nodeRoot,
    );
    const nodeModeHelp = findAll(nodeRoot, "div").find((d) => d.props["data-dbg-help"] === "mode");
    expect(textOf(nodeModeHelp!)).toContain("/host");
    expect(textOf(nodeModeHelp!)).toContain("admin only");
    const nodeNs = findAll(nodeRoot, "span").find((s) => s.props["data-dbg-node-ns"] === "ops-debug");
    expect(textOf(nodeNs!)).toBe("ops-debug");
    const errEl = findAll(nodeRoot, "p").find((p) => p.props["data-dbg-error"] !== undefined);
    expect(textOf(errEl!)).toContain("ops-debug");
    expect(textOf(errEl!)).toContain("pod-security.kubernetes.io/enforce=privileged");
    disposeNode();

    const missingRoot = createNode("root");
    const disposeMissing = render(
      () =>
        createComponent(DebugDialog as any, {
          target: { kind: "node", name: "worker-1" },
          features: { ...BASE_FEATURES, node: true, nodeNamespace: "no-such-ns" },
          error: 'namespaces "no-such-ns" not found',
          onStart: vi.fn(),
          onClose: vi.fn(),
        }) as any,
      missingRoot,
    );
    const missingErr = findAll(missingRoot, "p").find((p) => p.props["data-dbg-error"] !== undefined);
    expect(textOf(missingErr!)).toContain("no-such-ns");
    expect(textOf(missingErr!)).toContain("kubectl create namespace no-such-ns");
    disposeMissing();
  });
});

describe("DebugDialog: errors, missing data and edits", () => {
  const mount = (props: Record<string, unknown>) => {
    const root = createNode("root");
    const onStart = vi.fn();
    const onClose = vi.fn();
    const dispose = render(() => createComponent(DebugDialog as any, { features: BASE_FEATURES, onStart, onClose, ...props }) as any, root);
    const submit = () => findAll(root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    return { root, onStart, onClose, dispose, submit };
  };
  const pod = { kind: "pod", ns: "prod", name: "api-0" };
  const errorText = (root: Node) => findAll(root, "p").filter((p) => p.props["data-dbg-error"] === "").map(textOf).join("");

  it("says nothing can start without an allowed image, and does not submit", () => {
    h.getObjectJson.mockReturnValueOnce(new Promise(() => {}));
    const m = mount({ target: { kind: "pod", name: "bare" }, features: { ...BASE_FEATURES, images: [], profiles: [] }, cluster: "c2" });
    expect(textOf(m.root)).toContain("No debug images configured");
    expect(textOf(m.root)).toContain("reading pod containers…");
    expect(textOf(m.root)).toContain("Debug pod bare");
    expect(h.getObjectJson).toHaveBeenLastCalledWith(expect.stringContaining("/pods/_/bare"), { cluster: "c2" });
    expect(findAll(m.root, "p").some((p) => p.props["data-dbg-problem"] === "")).toBe(true);
    m.submit();
    expect(m.onStart).not.toHaveBeenCalled();
    m.dispose();
  });

  it("still works when the pod cannot be read, and ignores an answer after closing", async () => {
    h.getObjectJson.mockRejectedValueOnce(new Error("forbidden"));
    const failed = mount({ target: pod, features: { ...BASE_FEATURES, profiles: ["baseline"] } });
    await flush();
    pickSelect(failed.root, "dbg-mode", "copy");
    expect(textOf(failed.root)).not.toContain("Set image per container");
    failed.submit();
    expect(failed.onStart).toHaveBeenCalledWith(expect.objectContaining({ mode: "copy", profile: "baseline" }));
    failed.dispose();

    for (const settle of ["resolve", "reject"] as const) {
      let done!: () => void;
      h.getObjectJson.mockReturnValueOnce(new Promise((res, rej) => (done = () => (settle === "resolve" ? res({ object: {} }) : rej(new Error("late"))))));
      const gone = mount({ target: pod });
      gone.dispose();
      done();
      await flush();
      expect(textOf(gone.root)).not.toContain("(none)");
    }
  });

  it("keeps the target the user picked before the pod was read, and sends the typed command", async () => {
    let answer!: (v: unknown) => void;
    h.getObjectJson.mockReturnValueOnce(new Promise((r) => (answer = r)));
    const m = mount({ target: pod });
    answer({ object: { spec: { containers: [{ name: "a" }, { name: "b" }] }, status: {} } });
    await flush();
    pickSelect(m.root, "dbg-target", "b");
    byId(m.root, "dbg-command")!.props.onInput({ currentTarget: { value: "bash -l" } });
    m.submit();
    expect(m.onStart).toHaveBeenCalledWith(expect.objectContaining({ target: "b", command: ["bash", "-l"] }));
    m.dispose();
  });

  it("sends the edited container command, and attaches to the debug container again when the choice goes", async () => {
    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { containers: [{ name: "app" }, { name: "side" }] } } });
    const m = mount({ target: pod });
    await flush();
    pickSelect(m.root, "dbg-mode", "copy");
    byId(m.root, "dbg-share-proc")!.props.onChange({ currentTarget: { checked: false } });
    byId(m.root, "dbg-img-app")!.props.onClick({ detail: 1 });
    expect(findAll(m.root, "li").some((li) => textOf(li).includes("(keep current)"))).toBe(true);
    byId(m.root, "dbg-img-app")!.props.onClick({ detail: 1 });
    pickSelect(m.root, "dbg-replace-c", "app");
    byId(m.root, "dbg-replace-cmd")!.props.onInput({ currentTarget: { value: "top" } });
    pickSelect(m.root, "dbg-attach", "app");
    // Another container: the old attach choice is not valid for it.
    pickSelect(m.root, "dbg-replace-c", "side");
    expect(byId(m.root, "dbg-attach")!.props["data-value"]).toBe("debug");
    m.submit();
    expect(m.onStart).toHaveBeenLastCalledWith(
      expect.objectContaining({ copy: expect.objectContaining({ shareProcesses: false, replaceCommand: { container: "side", command: ["top"] }, attachTo: "debug" }) }),
    );
    pickSelect(m.root, "dbg-replace-c", "");
    expect(byId(m.root, "dbg-replace-cmd")).toBeUndefined();
    m.dispose();
  });

  it("closes on a click outside the dialog", () => {
    h.getObjectJson.mockReturnValue(new Promise(() => {}));
    const m = mount({ target: pod });
    const overlay = findAll(m.root, "div").find((d) => d.props["data-modal"] === "")!;
    (overlay.props.onMouseDown ?? overlay.props["on:mousedown"])({ target: overlay, preventDefault() {} });
    expect(m.onClose).toHaveBeenCalledTimes(1);
    m.dispose();
  });

  it("shows a refusal from the server, explaining node ones", () => {
    h.getObjectJson.mockReturnValue(new Promise(() => {}));
    for (const [error, want] of [
      ["pods is forbidden", "pods is forbidden"],
      [{ message: "denied by policy" }, "denied by policy"],
    ] as const) {
      const m = mount({ target: pod, error });
      expect(errorText(m.root)).toBe(want);
      m.dispose();
    }
    const node = { kind: "node", name: "n1" };
    for (const error of ["violates PodSecurity", { message: "namespaces \"debug\" not found", code: 404 }]) {
      const m = mount({ target: node, error, features: { ...BASE_FEATURES, node: true, nodeNamespace: "  debug  " } });
      expect(errorText(m.root)).toContain("debug");
      m.dispose();
    }
  });

  it("offers no per-container choices before the containers arrived", async () => {
    let answer!: (v: unknown) => void;
    h.getObjectJson.mockReturnValueOnce(new Promise((r) => (answer = r)));
    const m = mount({ target: pod, features: { ...BASE_FEATURES, profiles: ["baseline"] } });
    pickSelect(m.root, "dbg-mode", "copy");
    expect(textOf(m.root)).not.toContain("Set image per container");
    pickSelect(m.root, "dbg-mode", "ephemeral");
    answer({ object: { spec: { containers: [{ name: "a" }] } } });
    await flush();
    m.submit();
    expect(m.onStart).toHaveBeenCalledWith(expect.objectContaining({ mode: "ephemeral" }));
    m.dispose();
  });
});

describe("debug requests from sparse input", () => {
  it("sends no namespace, command or replacement it was not given", () => {
    const msg = buildDebugMsg({
      mode: "copy",
      target: { kind: "pod", name: "p1" },
      image: "busybox",
      command: "",
      profile: "general",
      replaceContainer: "app",
      replaceCommand: "",
      attachTo: "app",
      setImages: {},
    } as never);
    expect(msg.ns).toBe("");
    expect(msg.command).toBeUndefined();
    expect(msg.copy?.replaceCommand).toBeUndefined();
    expect(msg.copy?.attachTo).toBe("app");
  });

  it("lists no containers for a pod without a spec", () => {
    expect(podContainers({})).toEqual([]);
  });
});
