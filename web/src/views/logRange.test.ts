import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { parseZonedInput, setPersonalTimezone } from "../timezone";
import { LogExportForm, rangeProblem } from "./LogRange";

describe("rangeProblem", () => {
  const min = Date.parse("2026-12-21T09:00:00.400Z");
  const max = Date.parse("2026-12-21T10:00:00Z");
  const at = (hm: string) => Date.parse(`2026-12-21T${hm}:00Z`);

  it("accepts a range inside the log, the first second included", () => {
    expect(rangeProblem(at("09:00"), at("09:30"), min, max)).toBe("");
  });

  it("refuses what is missing, reversed or outside", () => {
    expect(rangeProblem(NaN, max, min, max)).toBe("Enter both times.");
    expect(rangeProblem(at("09:30"), at("09:10"), min, max)).toContain("before the end");
    expect(rangeProblem(at("07:00"), at("08:00"), min, max)).toContain("Nothing is logged then");
    expect(rangeProblem(at("08:00"), at("09:30"), min, max)).toContain("before the first line");
    expect(rangeProblem(at("09:30"), at("11:00"), min, max)).toContain("after the latest time");
  });
});

describe("parseZonedInput", () => {
  it("reads a wall time in the given zone", () => {
    expect(parseZonedInput("2026-12-21T16:00:30", "Asia/Ho_Chi_Minh")).toBe(Date.parse("2026-12-21T09:00:30Z"));
    expect(parseZonedInput("2026-07-01T12:00", "America/New_York")).toBe(Date.parse("2026-07-01T16:00:00Z"));
    expect(parseZonedInput("")).toBeNaN();
  });
});

describe("LogExportForm", () => {
  const first = "2026-12-21T09:00:00.000Z";
  const lastLine = "2026-12-21T10:00:00.000Z";
  const msg = { t: "logs" as const, ns: "default", pod: "web-0", container: "app" };
  let listeners: Record<string, (e: unknown) => void>;

  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-21T11:00:00Z"));
    listeners = {};
    setPersonalTimezone("UTC");
    vi.stubGlobal("document", {
      addEventListener: (n: string, f: (e: unknown) => void) => void (listeners[n] = f),
      removeEventListener: (n: string) => void delete listeners[n],
    });
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
    setPersonalTimezone("");
  });

  function mount(o: { previous?: boolean; shown?: { from: number; to: number } | null } = {}) {
    const streams: { m: any; onFrame: (f: any) => void; close: ReturnType<typeof vi.fn> }[] = [];
    const ws = {
      openStream: vi.fn((m: any, h: any) => {
        const s = { m, onFrame: h.onFrame, close: vi.fn() };
        streams.push(s);
        return { close: s.close, sendData: vi.fn(), resize: vi.fn() };
      }),
    };
    const onExport = vi.fn();
    const onClose = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () => createComponent(LogExportForm as any, { ws, msg: { ...msg, previous: o.previous }, shown: () => o.shown ?? null, onExport, onClose }) as any,
      root,
    );
    const pop = findAll(root, "div")[0]!;
    const inside = new Set<unknown>([pop]);
    (pop as any).contains = (t: unknown) => inside.has(t);
    const input = (id: string) => findAll(root, "input").find((i) => i.props.id === id)!;
    const button = (label: string) => findAll(root, "button").find((b) => textOf(b).includes(label))!;
    const alert = () => findAll(root, "div").find((d) => d.props.role === "alert");
    const key = (k: string, target: unknown = pop) => {
      const e = { key: k, target, preventDefault: vi.fn(), stopPropagation: vi.fn() };
      pop.props.onKeyDown(e);
      return e;
    };
    const line = (i: number, ts: string) => streams[i]!.onFrame({ t: "log", lines: [`${ts} hello`] });
    const type = (id: string, v: string) => input(id).props.onInput({ currentTarget: { value: v } });
    return { root, pop, inside, streams, onExport, onClose, input, button, alert, key, line, type, dispose };
  }

  it("reads the first line, then offers the full log without a window until a time is changed", () => {
    const t = mount();
    expect(textOf(t.root)).toContain("Reading what the log holds…");
    expect(t.streams[0]!.m).toMatchObject({ pod: "web-0", timestamps: true });
    expect(t.input("log-from").props.disabled).toBe(true);
    expect(t.input("log-from").props.value).toBe("");
    expect(t.input("log-from").props.min).toBeUndefined();
    t.line(0, first);
    expect(textOf(t.root)).toContain("Log starts 2026-12-21 09:00:00");
    expect(textOf(t.root)).not.toContain(", ends");
    expect(t.input("log-from").props.value).toBe("2026-12-21T09:00:00");
    expect(t.input("log-to").props.value).toBe("2026-12-21T11:00:00");
    expect(t.input("log-to").props.min).toBe("2026-12-21T09:00:00");
    const form = findAll(t.root, "form")[0]!;
    const preventDefault = vi.fn();
    form.props.onSubmit({ preventDefault });
    expect(preventDefault).toHaveBeenCalled();
    expect(t.onExport).toHaveBeenCalledWith("all", undefined);
  });

  it("exports only the typed window, and refuses a window outside the log", () => {
    const t = mount();
    t.line(0, first);
    t.type("log-from", "2026-12-21T09:10:00");
    expect(t.input("log-from").props.value).toBe("2026-12-21T09:10:00");
    findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    expect(t.onExport).toHaveBeenLastCalledWith("all", { from: Date.parse("2026-12-21T09:10:00Z"), to: Date.parse("2026-12-21T11:00:00Z") });
    t.type("log-to", "2026-12-21T09:05:00");
    expect(textOf(t.alert()!)).toContain("The start must be before the end.");
    expect(t.button("&lt;Export&gt;").props.disabled).toBe(true);
    findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    expect(t.onExport).toHaveBeenCalledTimes(1);
  });

  it("takes an ended container's last line as the end of the log", () => {
    const t = mount({ previous: true });
    t.line(0, first);
    expect(t.streams[1]!.m).toMatchObject({ tailLines: 1 });
    t.line(1, lastLine);
    expect(textOf(t.root)).toContain("ends 2026-12-21 10:00:00");
    expect(t.input("log-to").props.value).toBe("2026-12-21T10:00:00");
    t.type("log-from", "2026-12-21T09:30:00");
    findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    expect(t.onExport).toHaveBeenLastCalledWith("all", { from: Date.parse("2026-12-21T09:30:00Z"), to: Date.parse(lastLine) });
  });

  it("starts at the first line when only the end was typed", () => {
    const t = mount();
    t.line(0, first);
    t.type("log-to", "2026-12-21T10:30:00");
    findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    expect(t.onExport).toHaveBeenLastCalledWith("all", { from: Date.parse("2026-12-21T09:00:00Z"), to: Date.parse("2026-12-21T10:30:00Z") });
    t.dispose();
  });

  it("says why the log cannot be read or is empty", () => {
    const failed = mount();
    failed.streams[0]!.onFrame({ t: "err", code: 500, message: "boom" });
    expect(textOf(failed.root)).toContain("Cannot read the log:");
    const none = mount();
    none.streams[0]!.onFrame({ t: "end" });
    expect(textOf(none.root)).toContain("This log has no lines.");
    const noLast = mount({ previous: true });
    noLast.line(0, first);
    noLast.streams[1]!.onFrame({ t: "end" });
    expect(textOf(noLast.root)).toContain("This log has no lines.");
    const lastFails = mount({ previous: true });
    lastFails.line(0, first);
    lastFails.streams[1]!.onFrame({ t: "err", reason: "disconnected" });
    expect(textOf(lastFails.root)).toContain("Cannot read the log: connection lost");
  });

  it("switches to the shown lines by number key or click, with their times read only", () => {
    const t = mount({ shown: { from: Date.parse("2026-12-21T09:20:00Z"), to: Date.parse("2026-12-21T09:40:00.200Z") } });
    t.line(0, first);
    expect(t.key("1").preventDefault).toHaveBeenCalled();
    expect(t.input("log-from").props.value).toBe("2026-12-21T09:20:00");
    expect(t.input("log-to").props.value).toBe("2026-12-21T09:40:01");
    expect(t.input("log-to").props.disabled).toBe(true);
    t.key("Enter", { tagName: "BUTTON", getAttribute: () => "radio" });
    expect(t.onExport).toHaveBeenLastCalledWith("shown", undefined);
    t.button("Full log").props.onClick();
    expect(t.input("log-to").props.disabled).toBe(false);
    t.button("Shown lines").props.onClick();
    expect(t.button("Shown lines").props["aria-checked"]).toBe(true);
  });

  it("refuses the shown lines when the screen has none", () => {
    const t = mount({ shown: null });
    t.key("1");
    expect(textOf(t.alert()!)).toBe("No lines are shown.");
    expect(t.input("log-from").props.value).toBe("");
    t.key("Enter");
    expect(t.onExport).not.toHaveBeenCalled();
  });

  it("leaves typed digits and Enter in a field alone", () => {
    const t = mount();
    const field = { tagName: "INPUT", getAttribute: () => null };
    expect(t.key("1", field).preventDefault).not.toHaveBeenCalled();
    expect(t.key("Enter", field).preventDefault).not.toHaveBeenCalled();
    expect(t.key("9").preventDefault).not.toHaveBeenCalled();
    expect(t.onExport).not.toHaveBeenCalled();
  });

  it("closes by Escape, the buttons and an outside click, and cancels the read", () => {
    const t = mount();
    expect(t.key("Escape").preventDefault).toHaveBeenCalled();
    t.button("×").props.onClick();
    t.button("&lt;Close&gt;").props.onClick();
    expect(t.onClose).toHaveBeenCalledTimes(3);
    listeners.mousedown!({ target: t.pop });
    listeners.mousedown!({ target: { closest: () => ({}) } });
    expect(t.onClose).toHaveBeenCalledTimes(3);
    listeners.mousedown!({ target: { closest: () => null } });
    expect(t.onClose).toHaveBeenCalledTimes(4);
    t.dispose();
    expect(t.streams[0]!.close).toHaveBeenCalled();
    expect(listeners.mousedown).toBeUndefined();
  });
});
