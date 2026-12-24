import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render } from "../test/renderer";
import { EnvCtx, useEnv, type ViewHandle } from "../views/env";
import { SideConsole } from "./SideConsole";

vi.mock("./Splitter", () => ({ Splitter: () => null }));

const sideFocus = vi.fn();
const contentFocus = vi.fn();

beforeEach(() => {
  vi.clearAllMocks();
  vi.stubGlobal("document", { querySelector: (sel: string) => (sel === "[data-modal]" ? null : { focus: contentFocus }) });
});
afterEach(() => vi.unstubAllGlobals());

const tick = () => new Promise<void>((r) => setTimeout(r, 0));

function mount(o: { sections?: { id: string; title: string }[]; panes?: ViewHandle["panes"] } = {}) {
  const handles: ViewHandle[] = [];
  const env = {
    router: { navigate: vi.fn() },
    back: vi.fn(),
    setView: (h: ViewHandle | null) => void (h && handles.push(h)),
  };
  // The section inside the shell: it declares its own panes when the test gives some.
  const Section = () => {
    if (o.panes) useEnv().setView({ ctxs: ["global"], act: () => {}, panes: o.panes } as unknown as ViewHandle);
    return null;
  };
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env as never,
        get children() {
          return createComponent(SideConsole as any, {
            title: "Admin",
            ariaLabel: "Sections",
            sideId: "side",
            storeKey: "k",
            sections: () => o.sections ?? [{ id: "a", title: "A" }, { id: "b", title: "B" }],
            section: () => "a",
            routeOf: (id: string) => ({ view: "admin", section: id }) as never,
            step: (from: string) => from,
            sectionAction: "section" as never,
            focusAction: "focus" as never,
            ctx: "admin" as never,
            sideCtx: "adminSide" as never,
            contentSelector: ".content",
            get children() {
              return createComponent(Section as any, {});
            },
          });
        },
      }) as never,
    root,
  );
  const shell = findAll(root, "div").find((d) => d.props.class === "admin")!;
  const list = findAll(root, "ul")[0]!;
  (list as unknown as { focus: unknown }).focus = sideFocus;
  const focusIn = (side: boolean) => shell.props.onFocusIn({ target: { closest: () => (side ? {} : null) } });
  const view = () => handles.at(-1)!;
  const act = (action: string, e: Partial<KeyboardEvent> = {}) => view().act!({ action } as never, e as KeyboardEvent);
  return { env, view, act, focusIn, dispose };
}

describe("SideConsole with the sidebar focused", () => {
  it("does nothing on the jump-to-end keys when there are no sections", () => {
    const m = mount({ sections: [] });
    m.focusIn(true);
    for (const a of ["pageDown", "bottom", "pageUp", "top"]) m.act(a);
    expect(m.env.router.navigate).not.toHaveBeenCalled();
    m.dispose();
  });

  it("counts itself as the first pane before the section's own panes", async () => {
    const panes = { count: 2, current: () => 1, go: vi.fn() };
    const m = mount({ panes });
    m.focusIn(true);
    expect(m.view().panes!.count).toBe(3);
    expect(m.view().panes!.current()).toBe(0);
    m.view().panes!.go(0);
    await tick();
    expect(sideFocus).toHaveBeenCalled();

    // Tab goes on to the section's first pane, Shift+Tab wraps to its last.
    m.act("focus");
    expect(panes.go).toHaveBeenLastCalledWith(0);
    m.act("focus", { shiftKey: true });
    expect(panes.go).toHaveBeenLastCalledWith(1);
    m.act("select");
    expect(panes.go).toHaveBeenLastCalledWith(0);
    m.dispose();
  });

  it("moves focus to the content on Enter when the section has no panes", async () => {
    const m = mount();
    m.focusIn(true);
    m.act("select");
    await tick();
    expect(contentFocus).toHaveBeenCalled();
    m.dispose();
  });
});

describe("SideConsole with the content focused", () => {
  it("numbers the section's panes after the sidebar, both ways", async () => {
    const panes = { count: 2, current: () => 1, go: vi.fn() };
    const m = mount({ panes });
    m.focusIn(false);
    expect(m.view().panes!.current()).toBe(2);
    m.view().panes!.go(2);
    expect(panes.go).toHaveBeenLastCalledWith(1);
    // Tab on the last pane wraps back to the sidebar.
    m.act("focus");
    await tick();
    expect(sideFocus).toHaveBeenCalled();
    m.dispose();
  });
});
