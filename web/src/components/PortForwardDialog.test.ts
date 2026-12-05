import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { PortForward } from "../api";
import type { Node as BaseNode } from "../test/renderer";

interface InputNode extends BaseNode {
  select: ReturnType<typeof vi.fn>;
}

const h = vi.hoisted(() => ({
  getObjectJson: vi.fn(),
  createPortForward: vi.fn(),
  rememberLink: vi.fn(),
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getObjectJson: (...args: unknown[]) => h.getObjectJson(...args),
  createPortForward: (...args: unknown[]) => h.createPortForward(...args),
}));

vi.mock("../auth/stepup", () => ({
  withStepUp: <T,>(fn: () => Promise<T>) => fn(),
}));

vi.mock("../portforward", async (orig) => ({
  ...(await orig<typeof import("../portforward")>()),
  rememberLink: (...args: unknown[]) => h.rememberLink(...args),
}));

vi.mock("./Dialogs", async () => {
  const { createElement, insert, setProp } = await import("../test/renderer");
  return {
    Modal: (p: { title: string; class?: string; onCancel: () => void; children: unknown; foot?: unknown }) => {
      const el = createElement("div");
      setProp(el, "data-title", p.title);
      setProp(el, "class", p.class);
      setProp(el, "onCancel", p.onCancel);
      insert(el, () => p.children);
      insert(el, () => p.foot);
      return el;
    },
  };
});

vi.mock("../test/renderer", async (orig) => {
  const mod = await orig<typeof import("../test/renderer")>();
  return {
    ...mod,
    createElement: (tag: string) => {
      const n = mod.createElement(tag) as InputNode;
      n.select = vi.fn();
      return n;
    },
  };
});

import { ApiError } from "../api";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import PortForwardDialog, { FORWARD_NOTE, LinkDialog } from "./PortForwardDialog";

const all = (n: BaseNode, pred: (x: BaseNode) => boolean): BaseNode[] => [
  ...(pred(n) ? [n] : []),
  ...n.kids.flatMap((k) => all(k, pred)),
];

let activeEl: unknown = null;
const execCommand = vi.fn(() => true);
const writeText = vi.fn(async () => {});

beforeEach(() => {
  activeEl = null;
  execCommand.mockReset().mockReturnValue(true);
  writeText.mockReset().mockResolvedValue(undefined);
  h.getObjectJson.mockReset();
  h.createPortForward.mockReset();
  h.rememberLink.mockReset();
  vi.stubGlobal("document", {
    get activeElement() {
      return activeEl;
    },
    execCommand,
    getElementById: () => null,
    querySelector: () => null,
  });
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  vi.stubGlobal("window", {
    innerWidth: 1000,
    innerHeight: 800,
    addEventListener: () => {},
    removeEventListener: () => {},
  });
});

afterEach(() => vi.unstubAllGlobals());

const flush = async () => {
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
};

describe("LinkDialog", () => {
  it("renders HTTP forward link, opens, copies via clipboard API and execCommand fallbacks, and closes", async () => {
    const fwd: PortForward = { id: "pf-1", namespace: "default", pod: "web-0", port: 8080, url: "https://pf.example/_pf/1" } as PortForward;
    const onClose = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () => createComponent(LinkDialog as any, { forward: fwd, url: fwd.url!, onClose }) as any,
      root,
    );

    expect(textOf(root)).toContain("default/web-0, port 8080");
    expect(textOf(root)).toContain(FORWARD_NOTE);
    expect(findAll(root, "a").some((a) => a.props.href === fwd.url)).toBe(true);

    // Input focus selects text
    const urlInput = findAll(root, "input")[0] as InputNode;
    urlInput.props.onFocus({ currentTarget: urlInput });
    expect(urlInput.select).toHaveBeenCalledTimes(1);

    const copyBtn = findAll(root, "button").find((b) => textOf(b).includes("Copy"))!;
    // Clipboard API success
    copyBtn.props.onClick();
    await flush();
    expect(writeText).toHaveBeenCalledWith(fwd.url);
    expect(textOf(root)).toContain("Copied to the clipboard.");

    // Clipboard API rejects -> execCommand true
    writeText.mockRejectedValueOnce(new Error("no clip"));
    execCommand.mockReturnValueOnce(true);
    copyBtn.props.onClick();
    await flush();
    expect(execCommand).toHaveBeenCalledWith("copy");
    expect(textOf(root)).toContain("Copied to the clipboard.");

    // Clipboard API rejects -> execCommand false
    writeText.mockRejectedValueOnce(new Error("no clip"));
    execCommand.mockReturnValueOnce(false);
    copyBtn.props.onClick();
    await flush();
    expect(textOf(root)).toContain("Press ctrl-c to copy the selected text.");

    // Close button
    findAll(root, "button").find((b) => textOf(b).includes("Close"))!.props.onClick();
    expect(onClose).toHaveBeenCalledTimes(1);
    dispose();
  });

  it("renders TCP forward with command input and Copy command button", async () => {
    const fwd: PortForward = { id: "pf-2", namespace: "prod", pod: "db-0", port: 5432, tcp: true, url: "https://pf.example/_pf/2" } as PortForward;
    const root = createNode("root");
    const dispose = render(
      () => createComponent(LinkDialog as any, { forward: fwd, url: fwd.url!, onClose: () => {} }) as any,
      root,
    );

    expect(textOf(root)).toContain("127.0.0.1 only");
    const inputs = findAll(root, "input") as InputNode[];
    expect(inputs).toHaveLength(2);
    inputs[0]!.props.onFocus({ currentTarget: inputs[0]! });
    expect(inputs[0]!.select).toHaveBeenCalledTimes(1);

    const copyCmdBtn = findAll(root, "button").find((b) => textOf(b).includes("Copy command"))!;
    copyCmdBtn.props.onClick();
    await flush();
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining("5432"));
    dispose();
  });
});

describe("PortForwardDialog", () => {
  it("loads pod ports, picks a port, switches to TCP, handles protected/generic errors, and starts forward", async () => {
    h.getObjectJson.mockResolvedValueOnce({
      object: {
        spec: {
          containers: [
            {
              name: "app",
              ports: [
                { name: "http", containerPort: 8080 },
                { name: "metrics", containerPort: 9090 },
              ],
            },
          ],
        },
      },
    });

    const onClose = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () => createComponent(PortForwardDialog as any, { target: { kind: "pod", ns: "default", name: "web-0" }, onClose }) as any,
      root,
    );

    const portInput = findAll(root, "input")[0] as InputNode;
    activeEl = portInput;
    expect(textOf(root)).toContain("reading…");

    await flush();
    expect(portInput.select).toHaveBeenCalledTimes(1);
    expect(portInput.props.value).toBe("8080");

    // Pick second port via Select
    const choiceSelect = findAll(root, "button").find((b) => b.props.id === "pf-choice")!;
    choiceSelect.props.onClick({ detail: 1 });
    const choiceOpts = all(root, (n) => n.props.role === "option");
    choiceOpts[1]!.props.onClick({ preventDefault() {} });
    expect(portInput.props.value).toBe("9090");

    // Type custom port (shows "another port" in select)
    portInput.props.onInput({ currentTarget: { value: " 3000 " } });
    expect(portInput.props.value).toBe("3000");

    // Switch type to TCP
    const typeSelect = findAll(root, "button").find((b) => b.props.id === "pf-type")!;
    typeSelect.props.onClick({ detail: 1 });
    const typeOpts = all(root, (n) => n.props.role === "option");
    typeOpts[1]!.props.onClick({ preventDefault() {} });

    const form = findAll(root, "form")[0]!;

    // Submit with invalid port -> ignored
    portInput.props.onInput({ currentTarget: { value: "not-a-port" } });
    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(h.createPortForward).not.toHaveBeenCalled();

    // Submit with valid port -> namespace_protected error shows API message directly
    portInput.props.onInput({ currentTarget: { value: "3000" } });
    h.createPortForward.mockRejectedValueOnce(new ApiError(403, "namespace_protected", "protected ns"));
    form.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(root)).toContain("protected ns");

    // Generic error falls back to writeErrorText
    h.createPortForward.mockRejectedValueOnce(new Error("boom"));
    form.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(root)).toContain("boom");

    // Success -> remembers link and transitions to LinkBody
    h.createPortForward.mockResolvedValueOnce({
      id: "pf-9",
      namespace: "default",
      pod: "web-0",
      port: 3000,
      tcp: true,
      url: "https://pf.example/_pf/9",
    });
    form.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(h.createPortForward).toHaveBeenLastCalledWith({ namespace: "default", pod: "web-0", port: 3000, tcp: true });
    expect(h.rememberLink).toHaveBeenCalledWith("pf-9", "https://pf.example/_pf/9");
    expect(textOf(root)).toContain("Forwarding to default/web-0, port 3000.");

    dispose();
  });

  it("supports service target, failed object fetch fallback, cancel button, and unmount before resolve", async () => {
    // Service target where getObjectJson rejects -> falls back to "none declared: type a port"
    h.getObjectJson.mockRejectedValueOnce(new Error("forbidden"));
    const onClose = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () => createComponent(PortForwardDialog as any, { target: { kind: "service", ns: "default", name: "api" }, onClose }) as any,
      root,
    );
    await flush();
    expect(textOf(root)).toContain("none declared: type a port");

    const portInput = findAll(root, "input")[0]!;
    portInput.props.onInput({ currentTarget: { value: "80" } });
    h.createPortForward.mockResolvedValueOnce({ id: "pf-svc", namespace: "default", pod: "api-0", port: 80 });
    findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(h.createPortForward).toHaveBeenCalledWith({ namespace: "default", service: "api", port: 80 });
    expect(h.rememberLink).not.toHaveBeenCalled();
    dispose();

    // Cancel button & unmount while pending
    let resolveObj!: (v: unknown) => void;
    h.getObjectJson.mockImplementationOnce(() => new Promise((r) => (resolveObj = r)));
    const root2 = createNode("root");
    const onClose2 = vi.fn();
    const dispose2 = render(
      () => createComponent(PortForwardDialog as any, { target: { kind: "service", ns: "default", name: "api" }, onClose: onClose2 }) as any,
      root2,
    );
    findAll(root2, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    expect(onClose2).toHaveBeenCalledTimes(1);
    dispose2();
    resolveObj({ object: { spec: { ports: [{ port: 80 }] } } });
    await flush();
  });
});
