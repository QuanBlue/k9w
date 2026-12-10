import { afterEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render } from "../test/renderer";
import { disposeAiStore } from "./store";

const convProps: any[] = [];
vi.mock("./Conversation", () => ({
  Conversation: (props: any) => {
    convProps.push(props);
    return createNode("div", "mock-conversation");
  },
}));

import AiHost from "./Host";

describe("AiHost", () => {
  afterEach(() => {
    convProps.length = 0;
    disposeAiStore();
  });

  it("mounts the dock with panel/full classList and forwards props + listObjects to Conversation", () => {
    const sub = vi.fn(() => () => {});
    const ws = { openStream: vi.fn(), subscribe: sub } as any;
    const baseProps = {
      ws,
      mode: "panel" as const,
      context: () => null,
      reg: () => null,
      open: vi.fn(),
      onClose: vi.fn(),
      onToggleSize: vi.fn(),
      onFocusView: vi.fn(),
      onFocusChange: vi.fn(),
      onKeys: vi.fn(),
      onAdminAI: vi.fn(),
      namespaces: () => ["default"],
      ns: () => "default",
    };

    const root1 = createNode("root");
    const d1 = render(() => createComponent(AiHost as any, baseProps) as any, root1);
    const aside1 = findAll(root1, "aside")[0]!;
    expect(aside1.props.classList).toEqual({ "ai-dock-panel": true, "ai-dock-full": false });
    expect(convProps[0].mode).toBe("panel");
    expect(convProps[0].context).toBe(baseProps.context);
    expect(convProps[0].reg).toBe(baseProps.reg);
    expect(convProps[0].open).toBe(baseProps.open);
    expect(convProps[0].onClose).toBe(baseProps.onClose);
    expect(convProps[0].onToggleSize).toBe(baseProps.onToggleSize);
    expect(convProps[0].onFocusView).toBe(baseProps.onFocusView);
    expect(convProps[0].onFocusChange).toBe(baseProps.onFocusChange);
    expect(convProps[0].onKeys).toBe(baseProps.onKeys);
    expect(convProps[0].onAdminAI).toBe(baseProps.onAdminAI);
    expect(convProps[0].namespaces).toBe(baseProps.namespaces);
    expect(convProps[0].ns).toBe(baseProps.ns);

    const on = vi.fn();
    convProps[0].listObjects("v1/pods", "default", on);
    expect(sub).toHaveBeenCalledWith("v1/pods", "default", on);
    d1();

    const root2 = createNode("root");
    const d2 = render(() => createComponent(AiHost as any, { ...baseProps, mode: "full" }) as any, root2);
    const aside2 = findAll(root2, "aside")[0]!;
    expect(aside2.props.classList).toEqual({ "ai-dock-panel": false, "ai-dock-full": true });
    d2();
  });
});
