import { afterEach, describe, expect, it, vi } from "vitest";
import type { Features, Me } from "../api";
import { flatten, GUIDE, inline, placeOf, type Block, type Section } from "./content";
import { sectionFor } from "./from";
import { ATOMS, blocked, EVERYONE, guideFor, hiddenNote, levelOf, nearest, passkeysHere, readerOf, type Need } from "./need";
import { find, units } from "./search";

const ON: Features = {
  readOnly: false,
  exec: true,
  secretReveal: true,
  portForward: true,
  ai: true,
  rightsizing: true,
  trafficmap: true,
  security: true,
  debug: { enabled: true, node: true, images: [{ image: "busybox:1.36", description: "basic shell tools" }], profiles: ["general", "baseline", "restricted", "netadmin"] },
};
const OFF: Features = { readOnly: true, exec: false, secretReveal: false, portForward: false, ai: false, rightsizing: false, trafficmap: false, security: false };

function me(over: Partial<Me> = {}): Me {
  return { username: "u", groups: [], features: ON, csrfToken: "", mode: "local", adminClusters: [], superAdmin: false, ...over };
}
const here = { passkeys: true };
const viewer = readerOf(me({ topRole: "viewer", access: { role: "viewer", all: true, namespaces: [] } }), here);
const editor = readerOf(me({ topRole: "editor" }), here);
const clusterAdmin = readerOf(me({ topRole: "cluster-admin", adminClusters: ["lab"] }), here);
const superAdmin = readerOf(me({ superAdmin: true, groups: ["k9w:super-admin"] }), here);

/** Every key or name of the rows of a section's key and name tables. */
const rowKeys = (s: Section | undefined) => (s?.blocks ?? []).flatMap((b) => ("keys" in b ? b.keys : "table" in b ? b.table : []).map((r) => r[0]));
const rowsOf = (s: Section | undefined) => (s?.blocks ?? []).flatMap((b) => ("keys" in b ? b.keys : []).map((r) => `${r[0]} ${r[1]}`));
const sec = (secs: Section[], id: string) => flatten(secs).find((s) => s.id === id);
const ids = (secs: Section[]) => flatten(secs).map((s) => s.id);
const allText = (secs: Section[]) => JSON.stringify(secs);

describe("the reader", () => {
  it("takes the highest right anywhere: super-admin, k9w cluster admin, else the best access-table role", () => {
    expect(levelOf(me({ superAdmin: true }))).toBe("super-admin");
    expect(levelOf(me({ groups: ["k9w:super-admin"], superAdmin: undefined }))).toBe("super-admin");
    expect(levelOf(me({ adminClusters: ["a"] }))).toBe("cluster-admin");
    expect(levelOf(me({ adminClusters: undefined, topRole: "cluster-admin" }))).toBe("cluster-admin");
    expect(levelOf(me({ mode: "dev", access: { role: "cluster-admin", all: true, namespaces: [] } }))).toBe("admin");
    // The selected cluster says viewer, another cluster gives editor: editor.
    expect(levelOf(me({ topRole: "editor", access: { role: "viewer", all: true, namespaces: [] } }))).toBe("editor");
    expect(levelOf(me({ topRole: "admin" }))).toBe("admin");
    // An older server without topRole: the selected cluster's role; custom counts as editor.
    expect(levelOf(me({ access: { role: "custom", all: true, namespaces: [] } }))).toBe("editor");
    expect(levelOf(me({ topRole: "" }))).toBe("viewer");
    expect(levelOf(me())).toBe("viewer");
  });

  it("in dev mode is the server's kubeconfig: no console, no sign-in", () => {
    const dev = me({ mode: "dev", superAdmin: false, access: { role: "admin", all: true, namespaces: [] } });
    expect(levelOf(dev)).toBe("admin");
    const r = readerOf(dev, here);
    expect(r.miss.login).toBe("feature");
    expect(r.miss.passkeys).toBe("feature");
    expect(r.miss["cluster-admin"]).toBe("role");
    expect(r.miss.write).toBeNull();
  });

  it("tells a feature that is off from a role that is too low", () => {
    const ro = readerOf(me({ topRole: "editor", features: OFF }), here);
    expect(ro.miss.write).toBe("feature");
    expect(ro.miss.exec).toBe("feature");
    expect(viewer.miss.write).toBe("role");
    expect(viewer.miss.exec).toBe("role");
    expect(editor.miss.reveal).toBeNull(); // an editor may read Secrets where the install allows it (rbac.editorSecrets)
    expect(viewer.miss.reveal).toBe("role"); // a viewer never does
    expect(readerOf(me({ features: { ...ON, ai: false }, ai: { enabled: true, configured: true } }), here).miss.ai).toBe("role");
    expect(readerOf(me({ features: { ...ON, ai: false } }), here).miss.ai).toBe("feature");
    expect(readerOf(me(), { passkeys: false }).miss.passkeys).toBe("feature");
    expect(readerOf(me({ inCluster: true }), here).miss.local).toBe("feature");
  });

  it("sees everything when the account is not known", () => {
    expect(readerOf(undefined)).toBe(EVERYONE);
    expect(guideFor(GUIDE, EVERYONE).hidden).toEqual({ role: false, feature: false });
  });

  it("needs every atom of a list", () => {
    expect(blocked(editor, ["write", "admin"])).toEqual(["role"]);
    expect(blocked(superAdmin, ["write", "admin"])).toEqual([]);
    expect(blocked(superAdmin, "!super-admin")).toEqual(["alt"]);
    expect(blocked(clusterAdmin, "!super-admin")).toEqual([]);
  });
});

describe("the tags of the guide", () => {
  const needs: { where: string; need: Need }[] = [];
  for (const s of flatten(GUIDE)) {
    if (s.need) needs.push({ where: s.id, need: s.need });
    s.blocks.forEach((b: Block, i) => {
      if (b.need) needs.push({ where: `${s.id}:${i}`, need: b.need });
      for (const r of "keys" in b ? b.keys : "table" in b ? b.table : []) if (r[2]) needs.push({ where: `${s.id}:${i}:${r[0]}`, need: r[2] });
    });
  }

  it("name only known atoms", () => {
    expect(needs.length).toBeGreaterThan(50);
    for (const { where, need } of needs) for (const a of typeof need === "string" ? [need] : need) expect(ATOMS, where).toContain(a);
  });

  it("tag the shell, port forwarding, the assistant, the console and the writes", () => {
    const of = (id: string) => sec(GUIDE, id)?.need;
    expect(of("shell")).toBe("exec");
    expect(of("portforward")).toBe("pf");
    expect(of("debug")).toBe("anyDebug");
    expect(of("assistant")).toBe("ai");
    expect(of("admin")).toBe("cluster-admin");
    expect(of("backup")).toBe("super-admin");
    expect(of("server")).toBe("super-admin");
    expect(of("bulk")).toBe("write");
  });
});

describe("the guide for a reader", () => {
  it("shows a viewer no write keys, no console and says why", () => {
    const v = guideFor(GUIDE, viewer);
    const lists = rowsOf(sec(v.secs, "lists"));
    expect(lists.some((r) => r.startsWith("e ctrl-d"))).toBe(false);
    expect(lists.some((r) => r.startsWith("s Workloads: scale"))).toBe(false);
    expect(lists.some((r) => r.startsWith("l p"))).toBe(true);
    expect(ids(v.secs)).not.toContain("admin");
    expect(ids(v.secs)).not.toContain("bulk");
    expect(ids(v.secs)).not.toContain("helm");
    expect(ids(v.secs)).toContain("assistant"); // the assistant is on here
    expect(rowsOf(sec(v.secs, "assistant")).some((r) => r.startsWith("y n"))).toBe(false);
    expect(v.hidden).toEqual({ role: true, feature: false });
    expect(hiddenNote(v, viewer)).toContain("(viewer)");
  });

  it("shows an editor the writes and the Secret key, but not Helm or the console", () => {
    const v = guideFor(GUIDE, editor);
    expect(rowsOf(sec(v.secs, "lists")).some((r) => r.startsWith("e ctrl-d"))).toBe(true);
    expect(ids(v.secs)).toContain("bulk");
    expect(ids(v.secs)).toContain("editor");
    expect(rowKeys(sec(v.secs, "text"))).toContain("x");
    expect(ids(v.secs)).not.toContain("helm");
    expect(ids(v.secs)).not.toContain("admin");
    // Cordon and drain need a cluster-wide admin.
    expect(rowKeys(sec(v.secs, "operate"))).not.toContain("c");
  });

  it("hides what the server has off, and says so", () => {
    const r = readerOf(me({ superAdmin: true, features: OFF }), here);
    const v = guideFor(GUIDE, r);
    expect(ids(v.secs)).not.toContain("shell");
    expect(ids(v.secs)).not.toContain("portforward");
    expect(ids(v.secs)).not.toContain("assistant");
    expect(ids(v.secs)).not.toContain("traffic");
    expect(ids(v.secs)).not.toContain("secscan");
    expect(ids(v.secs)).not.toContain("editor");
    expect(ids(v.secs)).toContain("admin");
    expect(rowKeys(sec(v.secs, "tasks"))).not.toContain("s");
    expect(v.hidden).toEqual({ role: false, feature: true });
    expect(hiddenNote(v, r)).toBe("Some parts are hidden: they are off on this server.");
  });

  it("shows a k9w cluster admin its four sections and not the super-admin keys", () => {
    const v = guideFor(GUIDE, clusterAdmin);
    expect(sec(v.secs, "admin")?.children?.map((c) => c.id)).toEqual(["users", "clusters", "alertsadmin", "stats", "audit"]);
    const admin = rowsOf(sec(v.secs, "admin"));
    expect(admin.filter((r) => /^\d /.test(r)).map((r) => r.replace(/ \(.*/, ""))).toEqual(["1 Users", "2 Clusters", "3 Statistics", "4 Audit log"]);
    expect(rowKeys(sec(v.secs, "users"))).not.toContain("n");
    expect(rowKeys(sec(v.secs, "users"))).toContain("a");
    expect(rowKeys(sec(v.secs, "clusters"))).not.toContain("y");
    expect(rowKeys(sec(v.secs, "clusters"))).toContain("m");
    expect(rowKeys(sec(v.secs, "clusters"))).toContain("n");
    expect(JSON.stringify(sec(v.secs, "admin")?.blocks)).not.toContain("k9w:app-admin");
    expect(allText(v.secs)).toContain("Mattermost-compatible");
    expect(allText(v.secs)).not.toContain("bot-gateway.example.com");
    expect(hiddenNote(v, clusterAdmin)).toContain("(k9w cluster admin)");
  });

  it("shows a super-admin everything, without the cluster admin's own variants, and no note", () => {
    const v = guideFor(GUIDE, superAdmin);
    expect(ids(v.secs)).toEqual(ids(GUIDE));
    expect(rowsOf(sec(v.secs, "admin")).filter((r) => /^\d /.test(r))).toHaveLength(8);
    expect(allText(v.secs)).not.toContain("A k9w cluster admin sees the events of its clusters only");
    expect(allText(v.secs)).toContain("bot-gateway.example.com");
    expect(v.hidden).toEqual({ role: false, feature: false });
    expect(hiddenNote(v, superAdmin)).toBe("");
  });

  it("hides the debug section when role is too low or debug feature is off, and hides node debug from editors", () => {
    // Viewer: debug section hidden by role
    expect(ids(guideFor(GUIDE, viewer).secs)).not.toContain("debug");
    // Super-admin with debug off: hidden by feature (including when feature-debug is off while node is true)
    const noDbg = readerOf(me({ superAdmin: true, features: { ...ON, debug: undefined } }), here);
    expect(ids(guideFor(GUIDE, noDbg).secs)).not.toContain("debug");
    const masterOff = readerOf(me({ superAdmin: true, features: { ...ON, debug: { ...ON.debug!, enabled: false, node: true } } }), here);
    expect(ids(guideFor(GUIDE, masterOff).secs)).not.toContain("debug");
    expect(guideFor(GUIDE, noDbg).hidden).toEqual({ role: false, feature: true });
    // Editor with debug on: sees pod debug, does NOT see node debug
    const edView = guideFor(GUIDE, editor);
    expect(ids(edView.secs)).toContain("debug");
    expect(JSON.stringify(sec(edView.secs, "debug"))).toContain("Ephemeral container");
    expect(JSON.stringify(sec(edView.secs, "debug"))).not.toContain("Node debug");
    // Super-admin with debug on: sees both pod debug and node debug
    const admView = guideFor(GUIDE, superAdmin);
    expect(JSON.stringify(sec(admView.secs, "debug"))).toContain("Node debug");
    // Help shortcut from Debug view opens the debug section
    expect(sectionFor({ title: "Debug", ctxs: [] })).toBe("debug");
  });

  it("shows viewers chat app pairing but hides admin Mattermost-compatible setup", () => {
    const v = guideFor(GUIDE, viewer);
    expect(allText(v.secs)).toContain("pair `<code>`".replace("`<code>`", "<code>"));
    expect(allText(v.secs)).not.toContain("bot-gateway.example.com");
    expect(allText(v.secs)).not.toContain("Channel ID");
  });

  it("keeps no heading without its blocks, and merges lists split to tag a part", () => {
    const v = guideFor(GUIDE, viewer);
    for (const s of flatten(v.secs)) {
      s.blocks.forEach((b, i) => {
        if ("h" in b) expect(s.blocks[i + 1] && !("h" in s.blocks[i + 1]!), `${s.id}: ${b.h}`).toBe(true);
        if ("list" in b) expect(s.blocks[i + 1] && "list" in s.blocks[i + 1]!, `${s.id}:${i}`).toBeFalsy();
        expect(b.need).toBeUndefined();
      });
    }
    expect(sec(v.secs, "tasks")?.blocks.filter((b) => "list" in b)).toHaveLength(1);
  });

  it("turns a link to a hidden section into its title, and keeps the others", () => {
    const v = guideFor(GUIDE, viewer);
    const refs = flatten(v.secs).flatMap((s) => JSON.stringify(s.blocks).match(/\[\[[a-z]+\]\]/g) ?? []);
    expect(refs.length).toBeGreaterThan(5);
    for (const r of refs) expect(placeOf(v.secs, r.slice(2, -2)), r).not.toBeNull();
    const lockout = sec(v.secs, "security")!.blocks.flatMap((b) => ("list" in b ? b.list : [])).find((t) => t.includes("clears waits"))!;
    expect(lockout).toContain("with `u` (Users)");
    expect(inline(lockout).some((p) => p.ref)).toBe(false);
  });

  it("numbers the visible sections in a row, so the number keys match the contents", () => {
    const v = guideFor(GUIDE, readerOf(me({ topRole: "viewer", features: OFF }), here));
    expect(ids(v.secs)).not.toContain("admin");
    expect(v.secs.map((s) => placeOf(v.secs, s.id)!.num)).toEqual(v.secs.map((_, i) => `${i + 1}`));
    expect(placeOf(v.secs, "themes")!.num).toBe(`${v.secs.length - 1}`);
    expect(placeOf(v.secs, "logs")!.num).toBe("5.1");
    expect(sec(v.secs, "logsshell")!.children!.map((c) => c.id)).toEqual(["logs"]);
  });

  it("searches only what is shown", () => {
    const v = guideFor(GUIDE, viewer);
    expect(find(units(v.secs), "uninstall")).toEqual([]);
    expect(find(units(v.secs), "drain")).toEqual([]);
    expect(find(units(GUIDE), "uninstall").length).toBeGreaterThan(0);
    expect(find(units(v.secs), "previous logs").length).toBeGreaterThan(0);
  });
});

describe("the section of a view, for a reader", () => {
  const noExec = guideFor(GUIDE, readerOf(me({ topRole: "editor", features: { ...ON, exec: false } }), here)).secs;
  const v = guideFor(GUIDE, viewer).secs;
  it("is the section itself when it is shown", () => {
    expect(nearest(GUIDE, v, "logs")).toBe("logs");
  });
  it("falls back to the parent of a hidden subsection", () => {
    expect(nearest(GUIDE, noExec, sectionFor({ title: "Shell", ctxs: [] }))).toBe("logsshell");
    expect(nearest(GUIDE, v, "helm")).toBe("writes");
  });
  it("falls back to the closest top-level section, the one before first", () => {
    const none = guideFor(GUIDE, readerOf(me({ features: OFF }), here)).secs;
    expect(ids(none)).not.toContain("admin");
    expect(nearest(GUIDE, none, "users")).toBe("writes");
    expect(nearest(GUIDE, none, "admin")).toBe("writes");
    expect(nearest(GUIDE, none, "nope")).toBe("start");
    expect(nearest(GUIDE, [], "nope")).toBe("nope");
    expect(nearest(GUIDE, [], "logs")).toBe("logs");
    expect(nearest(GUIDE, [{ id: "other", title: "Other", summary: "", blocks: [] }], "logs")).toBe("other");
  });
});

describe("passkeysHere and edge cases", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("allows passkeys only in a secure context on localhost or a hostname", () => {
    expect(passkeysHere()).toBe(false);
    vi.stubGlobal("PublicKeyCredential", function () {});
    vi.stubGlobal("window", { isSecureContext: false, location: { hostname: "localhost" } });
    expect(passkeysHere()).toBe(false);
    vi.stubGlobal("window", { isSecureContext: true, location: { hostname: "localhost" } });
    expect(passkeysHere()).toBe(true);
    vi.stubGlobal("window", { isSecureContext: true, location: { hostname: "k9w.example.com" } });
    expect(passkeysHere()).toBe(true);
    vi.stubGlobal("window", { isSecureContext: true, location: { hostname: "127.0.0.1" } });
    expect(passkeysHere()).toBe(false);
    vi.stubGlobal("window", { isSecureContext: true, location: { hostname: "[::1]" } });
    expect(passkeysHere()).toBe(false);
    vi.stubGlobal("window", { isSecureContext: true, location: { hostname: "::1" } });
    expect(passkeysHere()).toBe(false);
  });

  it("reports both role and feature hidden note, drops empty tables, and keeps unknown refs as ids", () => {
    const r = readerOf(me({ topRole: "viewer", features: OFF }), here);
    const v = guideFor(GUIDE, r);
    expect(hiddenNote(v, r)).toBe("Some parts are hidden: they need more than your role (viewer), or are off on this server.");

    const custom: Section[] = [
      {
        id: "s",
        title: "S",
        summary: "see [[missing]]",
        blocks: [
          { table: [["a", "b", "super-admin"]] },
          { keys: [["k", "d", "super-admin"]] },
          { text: "ref [[missing]]" },
        ],
      },
    ];
    const filtered = guideFor(custom, viewer);
    expect(filtered.secs[0]!.summary).toBe("see missing");
    expect(filtered.secs[0]!.blocks).toEqual([{ text: "ref missing" }]);
  });
});
