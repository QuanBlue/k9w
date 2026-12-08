import { createSignal } from "solid-js";
import { describe, expect, it, vi } from "vitest";
import { createNode, findAll, render, textOf } from "../test/renderer";
import { Check } from "./Check";

describe("Check", () => {
  it("renders [x] on / [ ] off when unlabeled and toggles on change and Enter", () => {
    const root = createNode("root");
    const [on, setOn] = createSignal(false);
    const dispose = render(
      () =>
        Check({
          id: "chk-1",
          get checked() {
            return on();
          },
          enterToggles: true,
          onChange: setOn,
        }) as any,
      root,
    );

    expect(textOf(root)).toBe("[ ] off");
    const input = findAll(root, "input")[0]!;
    expect(input.props.type).toBe("checkbox");
    expect(input.props.id).toBe("chk-1");
    expect(input.props.checked).toBe(false);

    input.props.onChange({ currentTarget: { checked: true } });
    expect(on()).toBe(true);
    expect(textOf(root)).toBe("[x] on");

    const pd = vi.fn();
    input.props.onKeyDown({ key: "Enter", preventDefault: pd });
    expect(pd).toHaveBeenCalledTimes(1);
    expect(on()).toBe(false);
    expect(textOf(root)).toBe("[ ] off");

    // Non-Enter key does nothing
    input.props.onKeyDown({ key: "a", preventDefault: pd });
    expect(pd).toHaveBeenCalledTimes(1);
    expect(on()).toBe(false);

    dispose();
  });

  it("renders custom label, forwards classes/attributes, and ignores Enter when disabled", () => {
    const root = createNode("root");
    const onChange = vi.fn();
    const gotRef = vi.fn();
    const dispose = render(
      () =>
        Check({
          class: "aia-flag",
          inputClass: "aia-first",
          dataGroup: "k9w:editor",
          checked: true,
          disabled: true,
          enterToggles: true,
          inputRef: gotRef,
          onChange,
          children: "allow http",
        }) as any,
      root,
    );

    expect(textOf(root)).toBe("[x] allow http");
    const label = findAll(root, "label")[0]!;
    expect(label.props.class).toBe("k-check aia-flag");
    const input = findAll(root, "input")[0]!;
    expect(input.props.class).toBe("k-check-in aia-first");
    expect(input.props["data-group"]).toBe("k9w:editor");
    expect(input.props.disabled).toBe(true);

    // Disabled ignores Enter even with enterToggles
    const pd = vi.fn();
    input.props.onKeyDown({ key: "Enter", preventDefault: pd });
    expect(onChange).not.toHaveBeenCalled();

    dispose();
  });
});
