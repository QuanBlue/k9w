import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, type Features } from "./api";
import { bindingFor, bindingsFor, type KeyCtx } from "./keys";
import { armDebug, deniedActions, isViewer, armReveal, armShell, decodeSecret, disabledReason, hiddenActions, SHELL_ARM_MS, takeDebug, takeReveal, takeShell, writeCtxs, writeErrorText } from "./writes";

const ro: Features = { readOnly: true, exec: false, secretReveal: false, portForward: false };
const rw: Features = { ...ro, readOnly: false };
const all: Features = { ...rw, secretReveal: true };

const pods = { group: "", resource: "pods" };
const secrets = { group: "", resource: "secrets" };
const cms = { group: "", resource: "configmaps" };
const deploy = { group: "apps", resource: "deployments", scalable: true };
const ds = { group: "apps", resource: "daemonsets" };
const widgets = { group: "stable.example.com", resource: "widgets", scalable: true };

/** Header hint labels, as hintsFrom computes them (Header.tsx needs a DOM). */
const hintsFrom = (bs: ReturnType<typeof bindingsFor>, _l: object, hidden: readonly string[]) =>
  bs.filter((b) => b.hint && !hidden.includes(b.action)).map((b) => ({ label: b.help }));
const ev = (key: string, ctrl = false, target: unknown = null) => ({ key, ctrlKey: ctrl, metaKey: false, altKey: false, target: target as EventTarget | null });
const list = (r: Parameters<typeof writeCtxs>[0], extra: KeyCtx[] = []): KeyCtx[] => ["global", "nav", "table", "res", ...extra, ...writeCtxs(r)];

describe("write keys per resource", () => {
  it("k9s keys map to the write actions where they apply", () => {
    expect(bindingFor(ev("e"), list(cms))?.action).toBe("edit");
    expect(bindingFor(ev("d", true), list(cms))?.action).toBe("delete");
    expect(bindingFor(ev("k", true), list(cms))).toBeNull();
    expect(bindingFor(ev("k", true), list(pods, ["pod"]))?.action).toBe("kill");
    expect(bindingFor(ev("s"), list(pods, ["pod"]))?.action).toBe("shell");
    expect(bindingFor(ev("s"), list(deploy))?.action).toBe("scale");
    expect(bindingFor(ev("s"), list(widgets))?.action).toBe("scale");
    expect(bindingFor(ev("s"), list(ds))).toBeNull();
    expect(bindingFor(ev("r"), list(deploy))?.action).toBe("restart");
    expect(bindingFor(ev("r"), list(ds))?.action).toBe("restart");
    expect(bindingFor(ev("r"), list(cms))).toBeNull();
    expect(bindingFor(ev("R"), list(deploy))?.action).toBe("sortReady");
    expect(bindingFor(ev("x"), list(secrets))?.action).toBe("decode");
    expect(bindingFor(ev("x"), list(cms))).toBeNull();
  });
  it("no write key fires while typing in an input, the terminal or the editor", () => {
    const input = { tagName: "INPUT", type: "text" };
    const editor = { tagName: "DIV", isContentEditable: true };
    const term = { tagName: "TEXTAREA" };
    for (const t of [input, editor, term]) {
      for (const [k, c] of [["e", false], ["d", true], ["k", true], ["s", false], ["r", false], ["x", false], ["s", true]] as const) {
        expect(bindingFor(ev(k, c, t), [...list(pods, ["pod"]), "secret", "editor"]), `${k} in ${t.tagName}`).toBeNull();
      }
    }
  });
  it("the editor binds Ctrl-s and Esc outside CodeMirror", () => {
    expect(bindingFor(ev("s", true), ["global", "editor"])?.action).toBe("apply");
    expect(bindingFor(ev("Escape"), ["global", "editor"])?.action).toBe("escape");
  });
});

const D3 = ["cordon", "uncordon", "drain", "setImage", "trigger", "suspend", "undo", "rightsize"] as const;
const nodes = { group: "", resource: "nodes" };
const cronjobs = { group: "batch", resource: "cronjobs" };
const jobs = { group: "batch", resource: "jobs" };
const rs = { group: "apps", resource: "replicasets", scalable: true };

describe("node, image, CronJob and rollout keys", () => {
  const key = (k: string, r: Parameters<typeof writeCtxs>[0], extra: KeyCtx[] = []) => bindingFor(ev(k), list(r, extra))?.action;
  it("are the k9s keys, each only in its resource list", () => {
    expect([key("c", nodes), key("u", nodes), key("R", nodes)]).toEqual(["cordon", "uncordon", "drain"]);
    expect(key("r", nodes)).toBeUndefined();
    expect([key("t", cronjobs), key("s", cronjobs)]).toEqual(["trigger", "suspend"]);
    for (const r of [deploy, ds, rs, cronjobs]) expect(key("i", r), r.resource).toBe("setImage");
    expect(key("i", pods, ["pod"])).toBe("setImage");
    for (const r of [jobs, nodes, cms, widgets]) expect(key("i", r), r.resource).toBeUndefined();
    for (const k of ["c", "u", "t"]) expect(key(k, cms), k).toBeUndefined();
    // The keys other lists already use keep their meaning.
    expect(key("s", pods, ["pod"])).toBe("shell");
    expect(key("s", deploy)).toBe("scale");
    expect(key("r", deploy)).toBe("restart");
  });
  it("h opens the rollout history of Deployments, StatefulSets and DaemonSets; r there rolls back", () => {
    expect(key("h", deploy)).toBe("history");
    expect(key("h", ds)).toBe("history");
    for (const r of [rs, pods, cronjobs, nodes]) expect(key("h", r), r.resource).toBeUndefined();
    expect(bindingFor(ev("r"), ["global", "nav", "table", "rollouthist"])?.action).toBe("undo");
  });
  it("read-only hides the writes with a reason and keeps the history", () => {
    for (const a of D3) expect(disabledReason(a, deploy, ro), a).toMatch(/disabled on this server \(read-only\)/);
    for (const a of D3) expect(disabledReason(a, deploy, rw), a).toBeNull();
    expect(disabledReason("history", deploy, ro)).toBeNull();
    expect(hiddenActions(deploy, ro)).not.toContain("history");
    const labels = (r: Parameters<typeof writeCtxs>[0], f: Features) => hintsFrom(bindingsFor(list(r)), {}, hiddenActions(r, f)).map((h) => h.label);
    expect(labels(nodes, ro)).not.toEqual(expect.arrayContaining(["Drain"]));
    expect(labels(nodes, rw)).toEqual(expect.arrayContaining(["Cordon", "Uncordon", "Drain"]));
    expect(labels(cronjobs, rw)).toEqual(expect.arrayContaining(["Trigger", "Suspend / Resume", "Set image"]));
  });
});

describe("server flags", () => {
  it("read-only refuses every write with a reason and hides the hints", () => {
    for (const a of ["edit", "delete", "kill", "scale", "restart", "apply"] as const) expect(disabledReason(a, deploy, ro)).toMatch(/disabled on this server \(read-only\)/);
    expect(disabledReason("edit", cms, ro)).toBe("editing is disabled on this server (read-only)");
    expect(hiddenActions(deploy, ro)).toEqual(["edit", "delete", "kill", "scale", "restart", "decode", "apply", "reveal", ...D3]);
    const hints = hintsFrom(bindingsFor(list(deploy)), {}, hiddenActions(deploy, ro)).map((h) => h.label);
    expect(hints).not.toContain("Scale");
    expect(hints).not.toContain("Delete");
    expect(hints).toContain("Describe");
  });
  it("write on: everything but Secret values", () => {
    expect(hiddenActions(deploy, rw)).toEqual(["decode", "reveal"]);
    expect(disabledReason("edit", secrets, rw)).toMatch(/revealing Secrets is disabled/);
    expect(hiddenActions(secrets, rw)).toEqual(["edit", "decode", "apply", "reveal"]);
    expect(hintsFrom(bindingsFor(list(deploy)), {}, hiddenActions(deploy, rw)).map((h) => h.label)).toEqual(
      expect.arrayContaining(["Delete", "Edit", "Restart", "Scale"]),
    );
  });
  it("write and reveal on: nothing hidden", () => {
    expect(hiddenActions(secrets, all)).toEqual([]);
    expect(disabledReason("decode", secrets, { ...ro, secretReveal: true })).toBeNull();
  });
  it("gates debug and nodeDebug on exec and debug flags", () => {
    const dbg = { enabled: true, node: true, images: [{ image: "busybox:1.36", description: "basic shell tools" }], profiles: ["general" as const] };
    expect(disabledReason("debug", pods, { ...all, exec: false, debug: dbg })).toContain("feature-exec");
    const dbgOff = disabledReason("debug", pods, { ...all, exec: true, debug: { ...dbg, enabled: false } });
    expect(dbgOff).toContain("feature-debug");
    expect(dbgOff).toContain("Admin > Server > Debug");
    expect(dbgOff).toContain("Admin > Clusters > Edit > Debug");
    expect(disabledReason("debug", pods, { ...all, exec: true, debug: dbg })).toBeNull();
    expect(hiddenActions(pods, { ...all, exec: true })).toContain("debug");
    expect(hiddenActions(pods, { ...all, exec: true, debug: dbg })).not.toContain("debug");

    expect(disabledReason("nodeDebug", nodes, { ...all, exec: false, debug: dbg })).toContain("feature-exec");
    const nodeMasterOff = disabledReason("nodeDebug", nodes, { ...all, exec: true, debug: { ...dbg, enabled: false } });
    expect(nodeMasterOff).toContain("feature-debug");
    expect(nodeMasterOff).toContain("Admin > Server > Debug");
    expect(nodeMasterOff).toContain("Admin > Clusters > Edit > Debug");
    const nodeOff = disabledReason("nodeDebug", nodes, { ...all, exec: true, debug: { ...dbg, node: false } });
    expect(nodeOff).toContain("Admin > Clusters > Edit > Debug");
    expect(disabledReason("nodeDebug", nodes, { ...all, exec: true, debug: dbg })).toBeNull();
    expect(hiddenActions(nodes, { ...all, exec: true, debug: { ...dbg, node: false } })).toContain("nodeDebug");
    expect(hiddenActions(nodes, { ...all, exec: true, debug: dbg })).not.toContain("nodeDebug");
  });
});

describe("error texts", () => {
  it("names RBAC refusals, step-up cancels and disabled features", () => {
    expect(writeErrorText("delete", new ApiError(403, "forbidden", 'pods "x" is forbidden'))).toBe('delete refused by Kubernetes (403): pods "x" is forbidden');
    expect(writeErrorText("scale", new ApiError(401, "stepup_required", "verify"))).toMatch(/cancelled: it needs a recent two-factor verification/);
    expect(writeErrorText("apply", new ApiError(403, "feature_disabled", "editing is disabled on this server (read-only)"))).toBe(
      "editing is disabled on this server (read-only)",
    );
    expect(writeErrorText("apply", new ApiError(400, "mismatch", "name"))).toBe("apply failed: 400 name");
    expect(writeErrorText("delete", new ApiError(504, "outcome_unknown", "check the object"))).toBe("delete: outcome unknown, check the object");
  });
});

describe("reveal needs an explicit key per Secret", () => {
  it("arms one path once", () => {
    expect(takeReveal("p")).toBe(false);
    armReveal("p");
    expect(takeReveal("q")).toBe(false);
    armReveal("p");
    expect(takeReveal("p")).toBe(true);
    expect(takeReveal("p")).toBe(false);
  });
});

describe("decode", () => {
  const b64 = (s: string) => btoa(String.fromCharCode(...new TextEncoder().encode(s)));
  it("decodes values as YAML, sorted, multi-line as blocks", () => {
    const text = decodeSecret({ data: { user: b64("admin"), password: b64("p@ss: w0rd"), "ca.crt": b64("line1\nline2\n"), empty: "", uni: b64("日本") } });
    expect(text).toBe('ca.crt: |\n  line1\n  line2\nempty: ""\npassword: "p@ss: w0rd"\nuni: 日本\nuser: admin\n');
  });
  it("marks binary and invalid values instead of printing garbage", () => {
    expect(decodeSecret({ data: { bin: btoa("\xff\xfe\x00"), bad: "!!" } })).toBe("bad: <not valid base64>\nbin: <binary, 3 bytes>\n");
    expect(decodeSecret({})).toBe("# this Secret has no data\n");
  });
});

describe("armShell", () => {
  afterEach(() => vi.useRealTimers());

  it("is used once, for the route it was armed for", () => {
    armShell("/shell/a");
    expect(takeShell("/shell/b")).toBe(false);
    armShell("/shell/a");
    expect(takeShell("/shell/a")).toBe(true);
    expect(takeShell("/shell/a")).toBe(false);
  });

  it("expires when no shell view consumed it", () => {
    vi.useFakeTimers();
    armShell("/shell/a");
    vi.advanceTimersByTime(SHELL_ARM_MS + 1);
    expect(takeShell("/shell/a")).toBe(false);
  });

  it("still holds just before it expires", () => {
    vi.useFakeTimers();
    armShell("/shell/a");
    vi.advanceTimersByTime(SHELL_ARM_MS - 1);
    expect(takeShell("/shell/a")).toBe(true);
  });
});

describe("armDebug", () => {
  afterEach(() => vi.useRealTimers());

  it("is consumed once for the matching route and expires like armShell", () => {
    vi.useFakeTimers();
    const spec = { op: "debug" as const, mode: "ephemeral" as const, ns: "default", pod: "web-0", image: "busybox:1.36", profile: "general" as const };
    armDebug("/ns/default/pods/web-0/debug", spec);
    expect(takeDebug("/ns/default/pods/other/debug")).toBeNull();
    armDebug("/ns/default/pods/web-0/debug", spec);
    expect(takeDebug("/ns/default/pods/web-0/debug")).toEqual(spec);
    expect(takeDebug("/ns/default/pods/web-0/debug")).toBeNull();

    armDebug("/ns/default/pods/web-0/debug", spec);
    vi.advanceTimersByTime(SHELL_ARM_MS + 1);
    expect(takeDebug("/ns/default/pods/web-0/debug")).toBeNull();
  });
});

describe("deniedActions", () => {
  const access = (role: "viewer" | "editor" | "admin" | "cluster-admin", all = true, nsRoles?: Record<string, "viewer" | "editor">) => ({ role, all, namespaces: [], nsRoles });
  it("hides writes, shells, and debug from a viewer; hides nodeDebug from non-cluster-admins", () => {
    for (const a of ["edit", "delete", "kill", "shell", "portForward", "scale", "debug", "nodeDebug"]) expect(deniedActions(access("viewer"), "")).toContain(a);
    expect(deniedActions(access("editor"), "a")).toEqual(["nodeDebug"]);
    expect(deniedActions(access("admin", false), "a")).toEqual(["nodeDebug"]);
    expect(deniedActions(access("admin", true), "a")).toEqual([]);
    expect(deniedActions(access("cluster-admin", true), "a")).toEqual([]);
    expect(deniedActions(undefined, "a")).toEqual([]);
  });
  it("follows the role of a namespace", () => {
    const x = access("editor", false, { a: "viewer", b: "editor" });
    expect(isViewer(x, "a")).toBe(true);
    expect(isViewer(x, "b")).toBe(false);
    expect(isViewer(x, "")).toBe(false);
  });
});

describe("decodeSecret edge cases", () => {
  it("gates Helm values behind secretReveal", () => {
    const helm = { group: "", resource: "helm" };
    expect(disabledReason("values", helm, { readOnly: false, secretReveal: false, portForward: true, exec: true })).toContain("Helm values");
    expect(disabledReason("values", helm, { readOnly: false, secretReveal: true, portForward: true, exec: true })).toBeNull();
  });
  it("quotes special keys, uses strip chomp without trailing newline, and tolerates missing values", () => {
    const out = decodeSecret({
      data: {
        "spaced key": btoa("hello"),
        multi: btoa("line1\nline2"),
        missing: undefined as unknown as string,
      },
    });
    expect(out).toBe('missing: ""\nmulti: |-\n  line1\n  line2\n"spaced key": hello\n');
  });
});
