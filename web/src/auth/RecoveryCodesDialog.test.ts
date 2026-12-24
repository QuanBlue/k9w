import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { RecoveryCodesDialog } from "./RecoveryCodesDialog";

const codes = ["AAAA-1111", "BBBB-2222"];
const flush = () => new Promise<void>((r) => setImmediate(r));

let range: { selectNodeContents: ReturnType<typeof vi.fn> };
let selection: { removeAllRanges: ReturnType<typeof vi.fn>; addRange: ReturnType<typeof vi.fn> };

function stubPage(createRange: (() => unknown) | undefined) {
  vi.stubGlobal("document", { activeElement: null, querySelector: () => null, querySelectorAll: () => [], addEventListener: vi.fn(), removeEventListener: vi.fn(), createRange });
}

beforeEach(() => {
  range = { selectNodeContents: vi.fn() };
  selection = { removeAllRanges: vi.fn(), addRange: vi.fn() };
  stubPage(() => range);
  vi.stubGlobal("getSelection", () => selection);
});
afterEach(() => vi.unstubAllGlobals());

function mount() {
  const root = createNode("root");
  const onClose = vi.fn();
  const dispose = render(() => createComponent(RecoveryCodesDialog as any, { codes, onClose }) as any, root);
  const button = (label: string) => findAll(root, "button").find((b) => textOf(b).includes(label))!;
  return { root, onClose, dispose, button };
}

describe("RecoveryCodesDialog", () => {
  it("copies all codes, one per line", async () => {
    const writeText = vi.fn(async () => {});
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const m = mount();
    expect(textOf(m.root)).toContain("They are shown only now.");
    m.button("<Copy codes>").props.onClick();
    await flush();
    expect(writeText).toHaveBeenCalledWith("AAAA-1111\nBBBB-2222");
    expect(textOf(m.root)).toContain("<Copied>");
    m.dispose();
  });

  it.each([
    ["the clipboard refuses", { clipboard: { writeText: () => Promise.reject(new Error("no")) } }],
    ["there is no clipboard", {}],
  ])("selects the codes to copy by hand when %s", async (_name, nav) => {
    vi.stubGlobal("navigator", nav);
    const m = mount();
    m.button("<Copy codes>").props.onClick();
    await flush();
    expect(range.selectNodeContents).toHaveBeenCalled();
    expect(selection.addRange).toHaveBeenCalledWith(range);
    expect(textOf(m.root)).toContain("Selected: press Ctrl-c to copy.");
    m.dispose();
  });

  it("stays quiet when the codes cannot be selected either", () => {
    vi.stubGlobal("navigator", {});
    for (const createRange of [
      undefined,
      () => {
        throw new Error("blocked");
      },
    ]) {
      stubPage(createRange);
      const m = mount();
      m.button("<Copy codes>").props.onClick();
      expect(textOf(m.root)).not.toContain("Selected:");
      m.dispose();
    }
  });

  it("asks before closing unsaved codes, and closes at once after they are ticked as saved", async () => {
    vi.stubGlobal("navigator", {});
    const m = mount();
    const overlay = () => findAll(m.root, "div").find((d) => d.props["data-modal"] === "")!;
    const dismiss = () => (overlay().props.onMouseDown ?? overlay().props["on:mousedown"])({ target: overlay(), preventDefault() {} });
    const copy = m.button("<Copy codes>") as any;
    copy.focus = vi.fn();
    dismiss();
    expect(textOf(m.root)).toContain("Close without saving?");
    m.button("Cancel").props.onClick();
    await Promise.resolve();
    expect(textOf(m.root)).not.toContain("Close without saving?");
    expect(copy.focus).toHaveBeenCalled();
    expect(m.onClose).not.toHaveBeenCalled();

    dismiss();
    findAll(m.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    expect(m.onClose).toHaveBeenCalledTimes(1);

    findAll(m.root, "input")[0]!.props.onChange({ currentTarget: { checked: true } });
    dismiss();
    expect(m.onClose).toHaveBeenCalledTimes(2);
    expect(textOf(m.root)).not.toContain("Close without saving?");
    m.dispose();
  });
});
