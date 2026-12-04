import { describe, expect, it } from "vitest";
import { GUIDE, placeOf } from "./content";
import { sectionFor } from "./from";
import { find, fold, ranges, units } from "./search";

describe("guide search", () => {
  it("ignores case and Vietnamese accents, one character for one", () => {
    expect(fold("Đăng NHẬP")).toBe("dang nhap");
    expect(fold("Đăng nhập")).toHaveLength("Đăng nhập".length);
    expect(ranges("Đăng nhập, đăng xuất", "dang")).toEqual([
      [0, 4],
      [11, 15],
    ]);
    expect(ranges("abc", "")).toEqual([]);
  });

  it("finds lines in reading order, in the language shown", () => {
    const en = find(units(GUIDE.en), "drain");
    expect(en.length).toBeGreaterThan(2);
    expect(en.map((u) => u.sec)).toEqual([...en.map((u) => u.sec)].sort((a, b) => a - b));
    expect(en.some((u) => u.sub === "operate")).toBe(true);
    expect(find(units(GUIDE.vi), "dang nhap").some((u) => u.sub === "account")).toBe(true);
    expect(find(units(GUIDE.en), "  ")).toEqual([]);
    expect(find(units(GUIDE.en), "zzzz")).toEqual([]);
  });

  it("searches the text of a link, and gives every line its own key", () => {
    expect(find(units(GUIDE.en), "5.3 Port forwarding").length).toBeGreaterThan(0);
    const keys = units(GUIDE.en).map((u) => u.key);
    expect(new Set(keys).size).toBe(keys.length);
  });
});

describe("the section of a view", () => {
  it("follows the title of the key help, then its contexts", () => {
    expect(sectionFor({ title: "Overview", ctxs: ["global", "nav", "overview"] })).toBe("health");
    expect(sectionFor({ title: "Logs", ctxs: [] })).toBe("logs");
    expect(sectionFor({ title: "Pods", ctxs: ["table"] })).toBe("lists");
    expect(sectionFor({ title: "Describe", ctxs: ["text"] })).toBe("text");
    expect(sectionFor({ title: "", ctxs: [] })).toBe("start");
  });

  it("names sections that exist", () => {
    for (const title of ["Logs", "Shell", "Edit", "Port Forwards", "Overview", "Pulses", "Bookmarks", "Can I", "Rules", "XRay", "Containers", "Rollout history", "History", "Assistant", "Users", "Audit log", "Security", "Server", "AI", "Clusters", "Statistics", "Backup", "Admin"]) {
      expect(placeOf(GUIDE.en, sectionFor({ title, ctxs: [] })), title).not.toBeNull();
    }
  });
});
