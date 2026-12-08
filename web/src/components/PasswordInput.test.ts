import { describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render } from "../test/renderer";
import { PasswordInput } from "./PasswordInput";

describe("PasswordInput", () => {
  it("toggles visibility, keeps focus on input, hides on Enter, and forwards ref and onKeyDown", () => {
    let refEl: unknown = null;
    const onKeyDown = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(PasswordInput as any, {
          id: "pw-1",
          class: "extra",
          ref: (el: unknown) => (refEl = el),
          onKeyDown,
        }) as any,
      root,
    );

    const input = findAll(root, "input")[0]! as any;
    input.focus = vi.fn();
    const btn = findAll(root, "button")[0]!;
    expect(refEl).toBe(input);
    expect(input.props.type).toBe("password");
    expect(btn.props["aria-label"]).toBe("Show the password");
    expect(btn.props.title).toBe("Show the password");
    expect(findAll(btn, "path")).toHaveLength(1);

    // Clicking the eye prevents mousedown blur, toggles to text, renders slash path, and focuses input
    const pd = vi.fn();
    btn.props.onMouseDown({ preventDefault: pd });
    expect(pd).toHaveBeenCalledTimes(1);
    btn.props.onClick();
    expect(input.props.type).toBe("text");
    expect(btn.props["aria-label"]).toBe("Hide the password");
    expect(btn.props.title).toBe("Hide the password");
    expect(findAll(btn, "path")).toHaveLength(2);
    expect(input.focus).toHaveBeenCalledTimes(1);

    // Non-Enter key keeps text visible and forwards onKeyDown
    input.props.onKeyDown({ key: "a" });
    expect(input.props.type).toBe("text");
    expect(onKeyDown).toHaveBeenCalledTimes(1);

    // Enter hides password again and forwards onKeyDown
    input.props.onKeyDown({ key: "Enter" });
    expect(input.props.type).toBe("password");
    expect(onKeyDown).toHaveBeenCalledTimes(2);
    dispose();
  });

  it("works without ref or onKeyDown callbacks", () => {
    const root = createNode("root");
    const dispose = render(() => createComponent(PasswordInput as any, { id: "pw-2" }) as any, root);
    const input = findAll(root, "input")[0]!;
    expect(() => input.props.onKeyDown({ key: "Enter" })).not.toThrow();
    expect(input.props.type).toBe("password");
    dispose();
  });
});
