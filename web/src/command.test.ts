import { describe, expect, it } from "vitest";
import { completions, parseCommand, type Command } from "./command";
import { Registry } from "./resources";
import { DISCOVERY } from "./test/fixtures";

const reg = new Registry(DISCOVERY);

const res = (c: Command | null) => (c && c.kind === "resource" ? `${c.res.urlName}${c.ns !== undefined ? " ns=" + c.ns : ""}` : c);

describe("Registry.resolve: k9s aliases", () => {
  it.each([
    ["pods", "pods"],
    ["po", "pods"],
    ["Pod", "pods"],
    ["svc", "services"],
    ["service", "services"],
    ["deploy", "deployments"],
    ["dp", "deployments"],
    ["deployment", "deployments"],
    ["no", "nodes"],
    ["ing", "ingresses"],
    ["cm", "configmaps"],
    ["sec", "secrets"],
    ["secrets", "secrets"],
    ["sts", "statefulsets"],
    ["ds", "daemonsets"],
    ["pvc", "persistentvolumeclaims"],
    ["pv", "persistentvolumes"],
    ["sa", "serviceaccounts"],
    ["crd", "customresourcedefinitions"],
    ["crds", "customresourcedefinitions"],
    ["ev", "events"],
    ["events", "events"],
    ["rs", "replicasets"],
    ["job", "jobs"],
    ["jo", "jobs"],
    ["cj", "cronjobs"],
    ["cert", "certificates.cert-manager.io"],
    ["certificates.cert-manager.io", "certificates.cert-manager.io"],
    ["certificates.acme.example.io", "certificates.acme.example.io"],
    ["events.events.k8s.io", "events.events.k8s.io"],
    ["events.k8s.io/v1/events", "events.events.k8s.io"],
    ["v1/pods", "pods"],
    ["_/v1/pods", "pods"],
    ["apps/v1/deployments", "deployments"],
    ["DEPLOY", "deployments"],
  ])("%s -> %s", (name, want) => {
    const r = reg.resolve(name);
    expect(r && "ok" in r ? r.ok.urlName : r).toBe(want);
  });

  it("prefers the core group for duplicated plurals (events)", () => {
    const r = reg.resolve("events");
    expect(r && "ok" in r && r.ok.group).toBe("");
  });

  it("reports ambiguity when no core resource wins", () => {
    const r = reg.resolve("certificates");
    expect(r && "ambiguous" in r && r.ambiguous.map((x) => x.group).sort()).toEqual(["acme.example.io", "cert-manager.io"]);
  });

  it("ignores subresources and unknown names", () => {
    expect(reg.resolve("pods/log")).toBeNull();
    expect(reg.resolve("nope")).toBeNull();
    expect(reg.resolve("np")).toBeNull(); // alias without a target in discovery
  });

  it("builds wire gvr and URL names", () => {
    const d = reg.byUrlName("deployments")!;
    expect(d.gvr).toBe("apps/v1/deployments");
    expect(reg.byUrlName("pods")!.gvr).toBe("v1/pods");
    expect(reg.byUrlName("certificates.cert-manager.io")!.gvr).toBe("cert-manager.io/v1/certificates");
    expect(reg.byUrlName("events")!.group).toBe("");
    expect(d.title).toBe("Deployments");
  });
});

describe("parseCommand", () => {
  it.each([
    ["pods", "pods"],
    [":pods", "pods"],
    ["  po  ", "pods"],
    ["svc kube-system", "services ns=kube-system"],
    ["deploy all", "deployments ns="],
    ["po -A", "pods ns="],
    ["cert", "certificates.cert-manager.io"],
  ])("%j", (input, want) => {
    expect(res(parseCommand(input, reg))).toBe(want);
  });

  it.each([
    ["ns", { kind: "ns" }],
    ["namespaces", { kind: "ns" }],
    ["ns kube-system", { kind: "ns", name: "kube-system" }],
    [":ns   team-a ", { kind: "ns", name: "team-a" }],
    ["ns all", { kind: "ns", name: "" }],
    ["help", { kind: "help" }],
    ["guide", { kind: "guide" }],
    [":manual", { kind: "guide" }],
    ["about", { kind: "about" }],
    [":version", { kind: "about" }],
    ["q", { kind: "quit" }],
    ["quit", { kind: "quit" }],
    ["logout", { kind: "logout", all: false }],
    ["logout-all", { kind: "logout", all: true }],
  ])("%j", (input, want) => {
    expect(parseCommand(input, reg)).toEqual(want);
  });

  it("returns null for empty input", () => {
    expect(parseCommand("", reg)).toBeNull();
    expect(parseCommand(" : ", reg)).toBeNull();
  });

  it.each([
    ["ns Bad_Name", "invalid namespace"],
    ["ns a b", "usage"],
    ["ns " + "a".repeat(64), "invalid namespace"],
    ["pods a b", "usage"],
    ["nodes default", "not namespaced"],
    ["certificates", "ambiguous"],
    ["bogus", "unknown command"],
  ])("%j is an error", (input, msg) => {
    const c = parseCommand(input, reg);
    expect(c?.kind).toBe("error");
    expect(c && c.kind === "error" ? c.message : "").toContain(msg);
  });
});

describe("completions", () => {
  const ns = ["default", "kube-system", "team-a"];
  it("completes resource names, plurals first", () => {
    expect(completions("dep", reg, ns)[0]).toBe("deployments");
    expect(completions("po", reg, ns)[0]).toBe("pods");
    // Shortest first among the full names.
    expect(completions("se", reg, ns).slice(0, 4)).toEqual(["secrets", "services", "sessions", "settings"]);
    expect(completions("clu", reg, ns)[0]).toBe("cluster");
    expect(completions("cert", reg, ns)).toContain("certificates.cert-manager.io");
    expect(completions("logo", reg, ns)).toEqual(["logout", "logout-all"]);
  });
  it("does not suggest the exact text", () => {
    expect(completions("pods", reg, ns)).not.toContain("pods");
  });
  it("completes namespaces as the second word", () => {
    expect(completions("svc kube", reg, ns)).toEqual(["svc kube-system"]);
    expect(completions("ns te", reg, ns)).toEqual(["ns team-a"]);
    expect(completions("po a", reg, ns)).toEqual(["po all"]);
    expect(completions("nodes de", reg, ns)).toEqual([]); // cluster-scoped
  });
  it("is empty for empty input", () => {
    expect(completions("", reg, ns)).toEqual([]);
  });
});

describe(":theme", () => {
  it("parses with and without an argument", () => {
    expect(parseCommand("theme", reg)).toEqual({ kind: "theme" });
    expect(parseCommand("theme dracula", reg)).toEqual({ kind: "theme", id: "dracula" });
    expect(parseCommand("theme Gruvbox-Light", reg)).toEqual({ kind: "theme", id: "gruvbox-light" });
    expect(parseCommand("theme auto", reg)).toEqual({ kind: "theme", id: "auto" });
    expect(parseCommand("theme blue", reg)).toMatchObject({ kind: "error", message: expect.stringContaining('unknown theme "blue"') });
    expect(parseCommand("theme nord dracula", reg)?.kind).toBe("error");
  });
  it("accepts the old light and dark names", () => {
    expect(parseCommand("theme light", reg)).toEqual({ kind: "theme", id: "k9w-light" });
    expect(parseCommand("theme DARK", reg)).toEqual({ kind: "theme", id: "k9s" });
  });
  it("auto takes at most one dark and one light theme", () => {
    expect(parseCommand("theme auto nord", reg)).toEqual({ kind: "theme", id: "auto", auto: ["nord"] });
    expect(parseCommand("theme auto nord github-light", reg)).toEqual({ kind: "theme", id: "auto", auto: ["nord", "github-light"] });
    expect(parseCommand("theme auto nord dracula", reg)?.kind).toBe("error");
    expect(parseCommand("theme auto purple", reg)?.kind).toBe("error");
    expect(parseCommand("theme auto nord github-light k9s", reg)?.kind).toBe("error");
  });
  it("completes the command and theme names", () => {
    expect(completions("the", reg, [])).toContain("theme");
    expect(completions("theme ", reg, [])).toContain("theme catppuccin-latte");
    expect(completions("theme ", reg, [])).toContain("theme auto");
    expect(completions("theme gr", reg, [])).toEqual(["theme gruvbox-dark", "theme gruvbox-light"]);
    expect(completions("theme dracula", reg, [])).toEqual([]);
  });
});

describe(":pulses", () => {
  it("opens the dashboard by its three names, in the current namespace", () => {
    for (const w of ["pulses", "pulse", "pu", "PU"]) expect(parseCommand(w, reg)).toEqual({ kind: "pulses" });
  });
  it("takes a namespace or all", () => {
    expect(parseCommand("pulses all", reg)).toEqual({ kind: "pulses", ns: "" });
    expect(parseCommand("pu kube-system", reg)).toEqual({ kind: "pulses", ns: "kube-system" });
    expect(parseCommand("pulses Bad_Name", reg)).toMatchObject({ kind: "error", message: expect.stringContaining("invalid namespace") });
    expect(parseCommand("pulses a b", reg)).toMatchObject({ kind: "error", message: expect.stringContaining("usage") });
  });
  it("completes, the namespaces too", () => {
    expect(completions("pul", reg, [])).toEqual(expect.arrayContaining(["pulse", "pulses"]));
    expect(completions("pulses ku", reg, ["kube-system", "default"])).toEqual(["pulses kube-system"]);
  });
});

describe(":pf", () => {
  const on = { portForward: true };
  it("opens the port forward list by its names, when the server has forwarding on", () => {
    for (const w of ["pf", "PF", "portforwards", "portforward", ":pf"]) expect(parseCommand(w, reg, on)).toEqual({ kind: "portforwards" });
    expect(parseCommand("pf team-a", reg, on)).toMatchObject({ kind: "error", message: expect.stringContaining("usage") });
    expect(completions("portf", reg, [], on)).toContain("portforwards");
  });
  it("reports an actionable disabled message when it is off", () => {
    for (const w of ["pf", "portforwards"]) expect(parseCommand(w, reg)).toMatchObject({ kind: "error", message: expect.stringContaining("disabled") });
    expect(completions("portf", reg, [])).not.toContain("portforwards");
    expect(completions("p", reg, [])).not.toContain("pf");
  });
});

describe(":ctx", () => {
  it("opens the picker without an argument, and switches with one", () => {
    for (const w of ["ctx", "context", "contexts", "cluster"]) expect(parseCommand(w, reg)).toEqual({ kind: "ctx" });
    expect(parseCommand("ctx prod", reg)).toEqual({ kind: "ctx", id: "prod" });
    expect(parseCommand("context Prod", reg)).toEqual({ kind: "ctx", id: "prod" });
    expect(parseCommand("ctx default", reg)).toEqual({ kind: "ctx", id: "default" });
  });
  it("refuses a bad id and extra words", () => {
    expect(parseCommand("ctx a_b", reg)).toMatchObject({ kind: "error", message: expect.stringContaining("invalid cluster id") });
    expect(parseCommand("ctx a b", reg)).toMatchObject({ kind: "error", message: expect.stringContaining("usage") });
  });
  it("completes the cluster ids", () => {
    const o = { clusters: ["default", "prod", "staging"] };
    expect(completions("ctx ", reg, [], o)).toEqual(["ctx default", "ctx prod", "ctx staging"]);
    expect(completions("ctx pr", reg, [], o)).toEqual(["ctx prod"]);
    expect(completions("ctx", reg, [])).toEqual([]);
    expect(completions("co", reg, [])).toContain("context");
  });
});

describe(":rbac", () => {
  it.each([
    ["rbac", { kind: "rbac" }],
    [":rbac view", { kind: "rbac", name: "view" }],
    ["rbac system:aggregate-to-edit", { kind: "rbac", name: "system:aggregate-to-edit" }],
    ["rbac default/pod-reader", { kind: "rbac", ns: "default", name: "pod-reader" }],
  ])("%s", (input, want) => expect(parseCommand(input, reg)).toEqual(want));
  it.each(["rbac a b", "rbac default/", "rbac a/b/c", "rbac BAD_NS/role"])("%s is an error", (input) => expect(parseCommand(input, reg)?.kind).toBe("error"));
  it("completes", () => expect(completions("rb", reg, [])).toContain("rbac"));
});

describe("remaining commands and completions", () => {
  it("parses cani, overview, admin shortcuts, ai, passkeys, sessions, pf, and bad resource ns", () => {
    expect(parseCommand("cani get pods", reg)).toEqual({ kind: "cani", check: { verb: "get", resource: "pods" } });
    expect(parseCommand("cani delete", reg)?.kind).toBe("error");
    expect(parseCommand("overview", reg)).toEqual({ kind: "overview" });
    expect(parseCommand("ov extra", reg)?.kind).toBe("error");
    expect(parseCommand("aiadmin", reg)).toEqual({ kind: "admin", section: "ai" });
    expect(parseCommand("backup", reg)).toEqual({ kind: "admin", section: "backup" });
    expect(parseCommand("backups extra", reg)?.kind).toBe("error");
    expect(parseCommand("aikeys", reg, { ai: true })).toEqual({ kind: "aikeys" });
    expect(parseCommand("aikeys extra", reg, { ai: true })?.kind).toBe("error");
    expect(parseCommand("passwd", reg)).toEqual({ kind: "passwd" });
    expect(parseCommand("passkeys", reg)).toEqual({ kind: "passkeys" });
    expect(parseCommand("passkeys extra", reg)?.kind).toBe("error");
    expect(parseCommand("sessions", reg)).toEqual({ kind: "sessions" });
    expect(parseCommand("sessions extra", reg)?.kind).toBe("error");
    expect(parseCommand("ai", reg, { ai: true })).toEqual({ kind: "ai" });
    expect(parseCommand("assistant extra", reg, { ai: true })?.kind).toBe("error");
    expect(parseCommand("pf", reg, { portForward: true })).toEqual({ kind: "portforwards" });
    expect(parseCommand("pf extra", reg, { portForward: true })?.kind).toBe("error");
    expect(parseCommand("pods BAD_NS", reg)?.kind).toBe("error");
  });

  it("completes feature commands, clusters, and stops on extra spaces", () => {
    expect(completions("a", reg, [], { ai: true })).toContain("ai");
    expect(completions("p", reg, [], { portForward: true })).toContain("pf");
    expect(completions("ctx ", reg, [], { clusters: ["prod", "staging"] })).toEqual(["ctx prod", "ctx staging"]);
    expect(completions("ctx ", reg, [])).toEqual([]);
    expect(completions("xray pods default extra", reg, ["default"])).toEqual([]);
    expect(completions("pods default extra", reg, ["default"])).toEqual([]);
  });

  it("parses and completes :rightsizing when enabled", () => {
    const on = { rightSizing: true };
    expect(parseCommand("rightsizing", reg, on)).toEqual({ kind: "rightsizing" });
    expect(parseCommand("rsz all", reg, on)).toEqual({ kind: "rightsizing", ns: "" });
    expect(parseCommand("rightsizing prod", reg, on)).toEqual({ kind: "rightsizing", ns: "prod" });
    expect(parseCommand("rsz BAD_NS", reg, on)).toMatchObject({ kind: "error", message: expect.stringContaining("invalid namespace") });
    expect(parseCommand("rsz a b", reg, on)).toMatchObject({ kind: "error", message: "usage: :rightsizing [namespace | all]" });
    expect(parseCommand("rightsizing", reg)).toMatchObject({ kind: "error", message: expect.stringContaining("disabled") });
    expect(completions("ri", reg, [], on)).toContain("rightsizing");
  });
});
