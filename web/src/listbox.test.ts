import { describe, expect, it } from "vitest";
import { comboKey, filterOpts, moveTo, placePopup, selectKey, toOpts, typeAhead } from "./listbox";

const L = toOpts(["alpha", { value: "beta", disabled: true, note: "not for you" }, "gamma", "delta", { value: "d2", label: "delta two" }]);
const k = (key: string, mods: { ctrlKey?: boolean; altKey?: boolean; metaKey?: boolean } = {}) => ({ key, ...mods });

describe("moveTo", () => {
  it("skips disabled options and stops at the ends", () => {
    expect(moveTo(L, 0, "next")).toBe(2); // beta is disabled
    expect(moveTo(L, 2, "prev")).toBe(0);
    expect(moveTo(L, 0, "prev")).toBe(0);
    expect(moveTo(L, 4, "next")).toBe(4);
    expect(moveTo(L, -1, "next")).toBe(0);
    expect(moveTo(L, -1, "prev")).toBe(4);
    expect(moveTo(L, 3, "first")).toBe(0);
    expect(moveTo(L, 0, "last")).toBe(4);
    expect(moveTo(L, 0, "pgdn")).toBe(4);
    expect(moveTo(L, 4, "pgup")).toBe(0);
  });
  it("finds nothing in a list of disabled options", () => {
    const off = toOpts([{ value: "a", disabled: true }]);
    expect(moveTo(off, -1, "first")).toBe(-1);
    expect(moveTo(off, -1, "next")).toBe(-1);
  });
});

describe("filterOpts and typeAhead", () => {
  it("filters on the label, value, note or keywords (any case), ranking prefix and segment matches first", () => {
    expect(filterOpts(L, "DEL").map((o) => o.value)).toEqual(["delta", "d2"]);
    expect(filterOpts(L, "d2").map((o) => o.value)).toEqual(["d2"]);
    expect(filterOpts(L, "  ")).toHaveLength(5);

    const zones = toOpts([
      { value: "Africa/Nouakchott", note: "GMT" },
      { value: "Asia/Ho_Chi_Minh", note: "GMT+7", keywords: "UTC+7 Asia/Saigon" },
      { value: "Asia/Hong_Kong", note: "GMT+8" },
    ]);
    expect(filterOpts(zones, "ho").map((o) => o.value)).toEqual(["Asia/Ho_Chi_Minh", "Asia/Hong_Kong", "Africa/Nouakchott"]);
    expect(filterOpts(zones, "ho chi").map((o) => o.value)).toEqual(["Asia/Ho_Chi_Minh"]);
    expect(filterOpts(zones, "gmt+7").map((o) => o.value)).toEqual(["Asia/Ho_Chi_Minh"]);
    expect(filterOpts(zones, "saigon").map((o) => o.value)).toEqual(["Asia/Ho_Chi_Minh"]);
  });
  it("jumps to the next option starting with the letters, past disabled ones", () => {
    expect(typeAhead(L, "d", 0)).toBe(3);
    expect(typeAhead(L, "d", 3)).toBe(4); // the same letter again: the next one
    expect(typeAhead(L, "d", 4)).toBe(3); // and around
    expect(typeAhead(L, "de", 3)).toBe(3); // more letters keep a match
    expect(typeAhead(L, "b", 0)).toBe(-1); // beta is disabled
    expect(typeAhead(L, "z", 0)).toBe(-1);
  });
});

describe("selectKey", () => {
  it("lets every key but the openers go on while closed (the dialog's Esc, Tab)", () => {
    for (const key of ["ArrowDown", "ArrowUp", "Enter", " "]) expect(selectKey(false, false, L, 0, k(key))).toEqual({ act: { kind: "open" }, held: true });
    for (const key of ["Escape", "Tab", "j", "x"]) expect(selectKey(false, false, L, 0, k(key)).held).toBe(false);
  });
  it("keeps Esc while open: it closes the list, not the dialog", () => {
    expect(selectKey(true, false, L, 0, k("Escape"))).toEqual({ act: { kind: "close" }, held: true });
    expect(selectKey(true, true, L, 0, k("Escape"))).toEqual({ act: { kind: "close" }, held: true });
  });
  it("moves with the arrows, j/k, Home/End and PgUp/PgDn, skipping disabled options", () => {
    expect(selectKey(true, false, L, 0, k("j")).act).toEqual({ kind: "move", to: 2 });
    expect(selectKey(true, false, L, 2, k("k")).act).toEqual({ kind: "move", to: 0 });
    expect(selectKey(true, false, L, 0, k("ArrowDown")).act).toEqual({ kind: "move", to: 2 });
    expect(selectKey(true, false, L, 0, k("End")).act).toEqual({ kind: "move", to: 4 });
    expect(selectKey(true, false, L, 4, k("Home")).act).toEqual({ kind: "move", to: 0 });
    expect(selectKey(true, false, L, 0, k("PageDown")).act).toEqual({ kind: "move", to: 4 });
  });
  it("chooses with Enter and Space, and Tab closes and moves on", () => {
    expect(selectKey(true, false, L, 2, k("Enter"))).toEqual({ act: { kind: "choose", at: 2 }, held: true });
    expect(selectKey(true, false, L, 2, k(" "))).toEqual({ act: { kind: "choose", at: 2 }, held: true });
    expect(selectKey(true, false, L, 2, k("Tab"))).toEqual({ act: { kind: "close" }, held: false });
  });
  it("opens the filter with /, and letters there are text (j/k too), the arrows still move", () => {
    expect(selectKey(true, false, L, 0, k("/")).act).toEqual({ kind: "filter" });
    for (const key of ["j", "k", " ", "Home", "End", "x"]) expect(selectKey(true, true, L, 0, k(key))).toEqual({ act: { kind: "none" }, held: false });
    expect(selectKey(true, true, L, 0, k("ArrowDown")).act).toEqual({ kind: "move", to: 2 });
    expect(selectKey(true, true, L, 2, k("Enter")).act).toEqual({ kind: "choose", at: 2 });
  });
  it("type-ahead on other letters, and holds every other key so the app's keys stay out", () => {
    expect(selectKey(true, false, L, 0, k("d"))).toEqual({ act: { kind: "type", ch: "d" }, held: true });
    expect(selectKey(true, false, L, 0, k("F5")).held).toBe(true);
    expect(selectKey(true, false, L, 0, k("c", { ctrlKey: true })).held).toBe(false);
  });
});

describe("comboKey", () => {
  it("leaves text keys and Home/End to the field", () => {
    for (const key of ["a", "j", " ", "Home", "End", "Backspace"]) expect(comboKey(true, L, 0, k(key)).held).toBe(false);
  });
  it("opens with the arrows when there is something to show", () => {
    expect(comboKey(false, L, -1, k("ArrowDown"))).toEqual({ act: { kind: "open" }, held: true });
    expect(comboKey(false, [], -1, k("ArrowDown")).held).toBe(false);
    expect(comboKey(false, L, -1, k("Escape")).held).toBe(false); // the dialog's Esc
  });
  it("takes the highlighted option on Enter; with none, Enter goes on to the field and the form", () => {
    expect(comboKey(true, L, 2, k("Enter"))).toEqual({ act: { kind: "choose", at: 2 }, held: true });
    expect(comboKey(true, L, -1, k("Enter"))).toEqual({ act: { kind: "close" }, held: false });
  });
  it("keeps Esc while open, closes on Tab and lets it move on", () => {
    expect(comboKey(true, L, 0, k("Escape"))).toEqual({ act: { kind: "close" }, held: true });
    expect(comboKey(true, L, 0, k("Tab"))).toEqual({ act: { kind: "close" }, held: false });
    expect(comboKey(true, L, 0, k("ArrowDown")).act).toEqual({ kind: "move", to: 2 });
  });
});

describe("placePopup", () => {
  const view = { w: 1000, h: 800 };
  it("goes under the field when it fits", () => {
    expect(placePopup({ left: 100, top: 100, bottom: 128, width: 80 }, { w: 200, h: 300 }, view)).toEqual({ left: 100, top: 130, maxH: 666 });
  });
  it("goes above when there is more room there, never past the top", () => {
    const at = placePopup({ left: 100, top: 700, bottom: 728, width: 80 }, { w: 200, h: 300 }, view);
    expect(at).toEqual({ left: 100, top: 398, maxH: 694 });
    const tall = placePopup({ left: 100, top: 700, bottom: 728, width: 80 }, { w: 200, h: 5000 }, view);
    expect(tall.top).toBe(4);
    expect(tall.maxH).toBe(694);
  });
  it("is kept inside the window's right and left edges", () => {
    expect(placePopup({ left: 900, top: 100, bottom: 128, width: 80 }, { w: 300, h: 100 }, view).left).toBe(696);
    expect(placePopup({ left: -50, top: 100, bottom: 128, width: 80 }, { w: 300, h: 100 }, view).left).toBe(4);
    expect(placePopup({ left: 0, top: 100, bottom: 128, width: 80 }, { w: 3000, h: 100 }, view).left).toBe(4);
  });
});

describe("listbox edge cases", () => {
  const opts = [{ value: "a", label: "Alpha" }];
  it("handles empty typeAhead, Alt+ArrowUp, Enter with active -1, and comboKey ctrl/meta", () => {
    expect(typeAhead([], "a", 0)).toBe(-1);
    expect(typeAhead(opts, "", 0)).toBe(-1);
    expect(selectKey(true, false, opts, 0, { key: "ArrowUp", altKey: true })).toEqual({ act: { kind: "close" }, held: true });
    expect(selectKey(true, false, opts, -1, { key: "Enter" })).toEqual({ act: { kind: "none" }, held: true });
    expect(comboKey(true, opts, 0, { key: "ArrowDown", ctrlKey: true })).toEqual({ act: { kind: "none" }, held: false });
    expect(comboKey(true, opts, 0, { key: "ArrowUp", altKey: true })).toEqual({ act: { kind: "close" }, held: true });
  });
});
