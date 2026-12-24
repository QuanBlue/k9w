import { afterEach, describe, expect, it, vi } from "vitest";
import { createSignal } from "solid-js";
import { parseDebugImages, serializeDebugImages } from "../adminSettings";
import type { DebugImage } from "../api";
import { MAX_DEBUG_IMAGES } from "../imageRef";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { DebugImagesField, DebugImagesReadOnly } from "./DebugImagesField";

afterEach(() => vi.unstubAllGlobals());

function mount(start: DebugImage[], disabled = false) {
  const [value, setValue] = createSignal(serializeDebugImages(start));
  const onChange = vi.fn((s: string) => setValue(s));
  const onFocus = vi.fn();
  const onDone = vi.fn();
  const root = createNode("root");
  const props = {
    id: "imgs",
    get value() {
      return value();
    },
    disabled,
    onChange,
    onFocus,
    onDone,
  };
  const dispose = render(() => createComponent(DebugImagesField as any, props) as any, root);
  const byLabel = (label: string) => findAll(root, "button").concat(findAll(root, "input")).find((n) => n.props["aria-label"] === label)!;
  const add = () => findAll(root, "button").find((b) => textOf(b).includes("Add image"))!;
  const images = () => parseDebugImages(value()).map((r) => r.image);
  const press = (label: string) => byLabel(label).props.onClick({ stopPropagation: vi.fn() });
  return { root, dispose, byLabel, add, images, press, value, onChange, onFocus, onDone };
}

const two = [
  { image: "busybox:1.36", description: "shell" },
  { image: "netshoot:v1", description: "" },
];

describe("DebugImagesField", () => {
  it("adds the first and further rows and puts the focus on the new one", async () => {
    const focused: string[] = [];
    vi.stubGlobal("document", { getElementById: (id: string) => ({ focus: () => focused.push(id) }) });
    const f = mount([]);
    expect(textOf(f.root)).toContain("No debug images configured");
    expect(f.add().props.id).toBe("imgs");
    f.add().props.onClick({ stopPropagation: vi.fn() });
    await Promise.resolve();
    expect(f.images()).toHaveLength(1);
    f.byLabel("Debug image 1").props.onInput({ currentTarget: { value: "alpine:3" } });
    f.add().props.onClick({ stopPropagation: vi.fn() });
    await Promise.resolve();
    expect(f.images()).toEqual(["alpine:3", ""]);
    expect(focused).toEqual(["imgs", "imgs-1"]);
    expect(f.add().props.id).toBe("imgs-add");
    f.dispose();
  });

  it("edits, reorders and removes rows", () => {
    const f = mount(two);
    f.byLabel("Debug image 2 description").props.onInput({ currentTarget: { value: "network" } });
    f.byLabel("Debug image 2 description").props.onFocus();
    f.byLabel("Debug image 1").props.onFocus();
    expect(parseDebugImages(f.value())[1]!.description).toBe("network");
    f.press("Move image 2 up");
    expect(f.images()).toEqual(["netshoot:v1", "busybox:1.36"]);
    f.press("Move image 1 down");
    expect(f.images()).toEqual(["busybox:1.36", "netshoot:v1"]);
    // Past either end nothing moves.
    f.onChange.mockClear();
    f.press("Move image 1 up");
    f.press("Move image 2 down");
    expect(f.onChange).not.toHaveBeenCalled();
    const preventDefault = vi.fn();
    for (const label of ["Move image 2 up", "Move image 1 down", "Remove image 1"]) f.byLabel(label).props.onMouseDown({ preventDefault });
    expect(preventDefault).toHaveBeenCalledTimes(3);
    f.press("Remove image 1");
    expect(f.images()).toEqual(["netshoot:v1"]);
    expect(f.onFocus).toHaveBeenCalled();
    f.dispose();
  });

  it("leaves the field on Escape or Enter only", () => {
    const f = mount(two);
    const key = (k: string) => {
      const e = { key: k, preventDefault: vi.fn(), stopPropagation: vi.fn() };
      const input = f.byLabel("Debug image 1");
      (input.props.onKeyDown ?? input.props["on:keydown"])(e);
      return e;
    };
    expect(key("a").preventDefault).not.toHaveBeenCalled();
    expect(key("Escape").preventDefault).toHaveBeenCalled();
    expect(key("Enter").stopPropagation).toHaveBeenCalled();
    expect(f.onDone).toHaveBeenCalledTimes(2);
    f.dispose();
  });

  it("shows what is wrong on the row and for the whole list", () => {
    const f = mount([{ image: "bad image", description: "x".repeat(500) }]);
    const alerts = findAll(f.root, "span").filter((s) => s.props.role === "alert");
    expect(alerts.length).toBeGreaterThanOrEqual(2);
    expect(f.byLabel("Debug image 1").props["aria-invalid"]).toBe(true);
    expect(f.byLabel("Debug image 1 description").props["aria-invalid"]).toBe(true);
    f.dispose();
  });

  it("changes nothing when it is read-only, even if a control is triggered", () => {
    const f = mount(two, true);
    f.byLabel("Debug image 1").props.onInput({ currentTarget: { value: "x" } });
    f.press("Move image 2 up");
    f.press("Remove image 1");
    f.add().props.onClick({ stopPropagation: vi.fn() });
    expect(f.onChange).not.toHaveBeenCalled();
    f.dispose();
  });

  it("says when the list itself is too long", () => {
    const f = mount(Array.from({ length: MAX_DEBUG_IMAGES + 1 }, (_, i) => ({ image: `img:${i}`, description: "" })));
    const alerts = findAll(f.root, "span").filter((s) => s.props.role === "alert");
    expect(alerts).toHaveLength(1);
    expect(textOf(alerts[0]!)).toContain(String(MAX_DEBUG_IMAGES));
    f.dispose();
  });

  it("stops at the largest list", () => {
    const f = mount(Array.from({ length: MAX_DEBUG_IMAGES }, (_, i) => ({ image: `img:${i}`, description: "" })));
    expect(f.add().props.disabled).toBe(true);
    f.add().props.onClick({ stopPropagation: vi.fn() });
    expect(f.onChange).not.toHaveBeenCalled();
    f.dispose();
  });
});

describe("DebugImagesField while disabled", () => {
  it("changes nothing from a late keystroke or remove", () => {
    const f = mount(two, true);
    const input = findAll(f.root, "input")[0]!;
    input.props.onInput({ currentTarget: { value: "other:1" } });
    const remove = findAll(f.root, "button").find((b) => String(b.props["aria-label"]).startsWith("Remove"))!;
    remove.props.onClick({ stopPropagation: vi.fn() });
    expect(f.onChange).not.toHaveBeenCalled();
    expect(f.images()).toEqual(["busybox:1.36", "netshoot:v1"]);
    f.dispose();
  });

  it("ignores the handlers of a row that was removed", () => {
    const f = mount(two);
    const input = findAll(f.root, "input").find((n) => n.props["aria-label"] === "Debug image 2")!;
    const late = input.props.onInput;
    const remove = findAll(f.root, "button").find((n) => n.props["aria-label"] === "Remove image 2")!.props.onClick;
    remove({ stopPropagation: vi.fn() });
    f.onChange.mockClear();
    late({ currentTarget: { value: "other:1" } });
    remove({ stopPropagation: vi.fn() });
    expect(f.onChange).not.toHaveBeenCalled();
    expect(f.images()).toEqual(["busybox:1.36"]);
    f.dispose();
  });
});

describe("DebugImagesReadOnly", () => {
  const show = (value: string): Node => {
    const root = createNode("root");
    render(() => createComponent(DebugImagesReadOnly as any, { value }) as any, root);
    return root;
  };

  it("lists the images, marking the first as default", () => {
    const text = textOf(show(serializeDebugImages(two)));
    expect(text).toContain("busybox:1.36 — shelldefault");
    expect(text).toContain("netshoot:v1");
    expect(textOf(show(""))).toBe("(empty)");
  });
});
