import { describe, expect, it } from "vitest";
import { GUIDE, placeOf } from "./content";
import { sectionFor } from "./from";
import { find, fold, plain, ranges, units } from "./search";

describe("guide search", () => {
  it("ignores case and accents, one character for one", () => {
    expect(fold("Đăng NHẬP")).toBe("dang nhap");
    expect(fold("Đăng nhập")).toHaveLength("Đăng nhập".length);
    expect(ranges("Đăng nhập, đăng xuất", "dang")).toEqual([
      [0, 4],
      [11, 15],
    ]);
    expect(ranges("abc", "")).toEqual([]);
  });

  it("finds lines in reading order", () => {
    const en = find(units(GUIDE), "drain");
    expect(en.length).toBeGreaterThan(2);
    expect(en.map((u) => u.sec)).toEqual([...en.map((u) => u.sec)].sort((a, b) => a - b));
    expect(en.some((u) => u.sub === "operate")).toBe(true);
    expect(find(units(GUIDE), "  ")).toEqual([]);
    expect(find(units(GUIDE), "zzzz")).toEqual([]);
  });

  it("searches the text of a link, and gives every line its own key", () => {
    expect(find(units(GUIDE), "5.3 Port forwarding").length).toBeGreaterThan(0);
    expect(plain(GUIDE, "see [[unknown]]")).toBe("see unknown");
    const keys = units(GUIDE).map((u) => u.key);
    expect(new Set(keys).size).toBe(keys.length);
  });
});

describe("the section of a view", () => {
  it("follows the title of the key help, then its contexts", () => {
    expect(sectionFor({ title: "Overview", ctxs: ["global", "nav", "overview"] })).toBe("health");
    expect(sectionFor({ title: "Logs", ctxs: [] })).toBe("logs");
    expect(sectionFor({ title: "Releases", ctxs: ["helm"] })).toBe("helm");
    expect(sectionFor({ title: "Pods", ctxs: ["table"] })).toBe("lists");
    expect(sectionFor({ title: "Describe", ctxs: ["text"] })).toBe("text");
    expect(sectionFor({ title: "", ctxs: [] })).toBe("start");
  });

  it("names sections that exist", () => {
    for (const title of ["Logs", "Shell", "Edit", "Port Forwards", "Overview", "Pulses", "Bookmarks", "Can I", "Rules", "XRay", "Containers", "Rollout history", "History", "Assistant", "Users", "Audit log", "Security", "Server", "AI", "Clusters", "Statistics", "Backup", "Admin"]) {
      expect(placeOf(GUIDE, sectionFor({ title, ctxs: [] })), title).not.toBeNull();
    }
  });
});
