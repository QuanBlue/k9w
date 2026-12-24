// Edge inputs of the small pure parsers and formatters: what each answers for input that is
// odd, unknown or unavailable.

import { afterEach, describe, expect, it, vi } from "vitest";
import { activityObject, activityWhat, filterActivity, isOtherActor } from "./activity";
import { debugImageListProblem, parseDebugImages } from "./adminSettings";
import type { AuditEvent } from "./api";
import { debugFormError, debugImageHelp, splitCommand } from "./debug";
import { debugImageDescriptionProblem, debugImageProblem, normalizeImageRef } from "./imageRef";
import { altKeyName, keyName } from "./keys";
import { downloadText, inWindow, probeLogTime } from "./logs/export";
import { Tally } from "./pulses";
import { describeStartPath, isValidStartPath, readStartPath, writeStartPath } from "./startPage";
import { parseFrame } from "./ws/protocol";
import { debugCleanupText, debugErrorText, mapNodeDebugError, shellErrorText, streamErrorText } from "./ws/errors";

afterEach(() => vi.unstubAllGlobals());

const ev = (over: Partial<AuditEvent>): AuditEvent => ({ action: "x", outcome: "success", user: "amy", ...over }) as AuditEvent;

describe("image references", () => {
  it.each([
    ["ünicode", "only printable ASCII"],
    ["a,b", "invalid image reference"],
    ["a@sha256:x@y", "invalid image digest"],
    [":1", "invalid image reference"],
    ["a//b", "invalid image reference"],
    ["bad_.reg.io/x", "invalid image registry"],
    ["reg.io:0/x", "invalid image registry"],
    ["reg.io:70000/x", "invalid image registry"],
    ["[::1]:99999/x", "invalid image registry"],
    ["reg.io:123456/x", "invalid image registry"],
  ])("refuses %s", (ref, why) => {
    expect(debugImageProblem(ref)).toContain(why);
  });

  it("writes Docker Hub shorthands in full and keeps other registries", () => {
    expect(normalizeImageRef("nginx")).toBe("docker.io/library/nginx:latest");
    expect(normalizeImageRef("index.docker.io/org/app:1")).toBe("docker.io/org/app:1");
    expect(normalizeImageRef("registry-1.docker.io/redis")).toBe("docker.io/library/redis:latest");
    expect(normalizeImageRef("[::1]:5000/x")).toBe("[::1]:5000/x:latest");
    expect(normalizeImageRef("[::1]/x")).toBe("[::1]/x:latest");
    expect(normalizeImageRef("x@sha256:" + "a".repeat(64))).toBe("docker.io/library/x@sha256:" + "a".repeat(64));
    expect(normalizeImageRef("BAD")).toBe("");
    expect(debugImageDescriptionProblem("x".repeat(81))).toContain("80");
    expect(debugImageDescriptionProblem("tab\there")).toContain("printable");
  });

  it("reads the setting as a JSON list or a comma list, and names what is wrong", () => {
    expect(parseDebugImages(" ")).toEqual([]);
    expect(parseDebugImages("a, b,")).toEqual([
      { image: "a", description: "" },
      { image: "b", description: "" },
    ]);
    expect(parseDebugImages('["a",{"image":1}]')).toEqual([
      { image: "a", description: "" },
      { image: "", description: "" },
    ]);
    expect(debugImageListProblem('{"a"')).not.toBe("");
    expect(debugImageListProblem("[1]")).toContain("object or string");
    expect(debugImageListProblem('[{"image":')).toContain("invalid debug images JSON");
    expect(debugImageListProblem('[{"image":"a","description":"\\t\\u0001x"}]')).toContain("row 1 description");
    expect(debugImageListProblem("a,docker.io/library/a")).toContain("duplicate");
  });
});

describe("debug dialog helpers", () => {
  const form = {
    target: { kind: "pod", ns: "d", name: "p" },
    features: { enabled: true, node: false, images: [{ image: "busybox", description: " shell " }], profiles: ["general"] },
    mode: "copy",
    image: "busybox",
    profile: "general",
    command: "sh",
    targetContainer: "",
    shareProcesses: true,
    stripLabels: true,
    stripProbes: true,
    setImages: {},
    replaceContainer: "",
    replaceCommand: "",
    attachTo: "debug",
  } as const;
  const problem = (over: object) => debugFormError({ ...form, ...over } as never);

  it("says why the form cannot start", () => {
    expect(problem({ features: { ...form.features, profiles: [] } })).toContain("no debug profiles");
    expect(problem({ profile: "sysadmin" })).toContain("not allowed");
    expect(problem({ image: "other" })).toContain("allowlist");
    expect(problem({ command: "a 'b" })).toContain("unclosed quote");
    expect(problem({ setImages: { app: " " } })).toBe("");
    expect(problem({ setImages: { app: "other" } })).toBe("app: choose an image from the allowlist");
    expect(problem({ replaceContainer: "app", replaceCommand: "'x" })).toContain("replace command: unclosed");
    expect(problem({ replaceContainer: "app", replaceCommand: " " })).toBe("replace command cannot be empty");
  });

  it("keeps backslash escapes in and outside quotes", () => {
    expect(splitCommand('echo a\\ b "c\\$d \\x" \\')).toEqual({ args: ["echo", "a b", "c$d \\x", "\\"] });
    expect(debugImageHelp(form.features.images, "busybox")).toContain("shell ·");
    expect(debugImageHelp(form.features.images, "nope")).toBe("Images come from the admin list.");
  });
});

describe("stream and debug error words", () => {
  it("keeps the number for refusals only", () => {
    expect(streamErrorText(403, "exec failed: no")).toBe("refused by Kubernetes (403): no");
    expect(streamErrorText(500, "")).toBe("error 500");
    expect(streamErrorText(0, "")).toBe("unknown error");
    expect(shellErrorText(400, "container not found")).toBe("cannot open a shell: the container is not running");
  });

  it("names the namespace and the fix for node debug refusals", () => {
    expect(mapNodeDebugError("")).toBe("");
    expect(mapNodeDebugError({ reason: "pod_security" })).toContain('namespace "default". Fix:');
    const already = "see pod-security.kubernetes.io/enforce=privileged";
    expect(mapNodeDebugError({ reason: "pod_security", message: already })).toBe(already);
    expect(mapNodeDebugError({ message: 'namespaces "dbg" not found' })).toContain('"dbg" does not exist');
    expect(mapNodeDebugError({ message: 'namespace "q" is gone', code: 404 })).toContain("kubectl create namespace q");
    const done = "run kubectl create namespace x";
    expect(mapNodeDebugError({ reason: "namespace_not_found", message: done })).toBe(done);
    expect(mapNodeDebugError("plain words")).toBe("plain words");
    expect(mapNodeDebugError({ code: 500 })).toBe("debug session ended: error 500");
  });

  it("answers every reason with and without a server message", () => {
    for (const reason of ["feature_disabled", "session_invalid", "image_not_allowed", "profile_not_allowed", "role_required", "namespace_protected", "pod_security", "namespace_not_found", "too_many_shells", "pull_failed", "start_timeout", "rbac", "access_removed", "max_lifetime", "access_unverified"]) {
      expect(debugErrorText(0, "", reason), reason).not.toBe("");
      expect(debugErrorText(0, "because", reason), reason).toContain("because");
    }
    expect(debugErrorText(0, "401\ndetail", "pull_failed")).toBe("401\nfailed to pull debug image: detail");
    expect(debugErrorText(0, "violates PodSecurity")).toContain("Pod Security Admission");
    expect(debugErrorText(404, "namespace missing")).toContain("does not exist");
    expect(debugCleanupText("kept")).toContain("TTL");
    expect(debugCleanupText("failed")).toContain("Failed to delete");
    expect(debugCleanupText(undefined)).toBe("");
  });
});

describe("activity words", () => {
  it("names unknown, moved and file events", () => {
    expect(activityWhat(ev({ action: "" }))).toBe("Unknown event");
    expect(activityWhat(ev({ action: "some_new_thing" }))).toBe("some new thing");
    expect(activityWhat(ev({ action: "totp_enroll", detail: "step=replaced" }))).toBe("Authenticator app moved");
    expect(activityWhat(ev({ action: "totp_enroll" }))).toBe("Authenticator app set up");
    expect(activityWhat(ev({ action: "terminal_file", detail: "dir=down" }))).toBe("Downloaded a file from a terminal");
    expect(activityWhat(ev({ action: "terminal_file" }))).toBe("Terminal file transfer");
    expect(activityWhat(ev({ action: "login" }), { has2FA: false })).toBe("Signed in");
    expect(activityWhat(ev({ action: "login", outcome: "denied" }))).toBe("Sign-in (password)");
    expect(activityWhat(ev({ action: "recovery_code", outcome: "denied" }))).toBe("Recovery code sign-in");
    expect(activityWhat(ev({ action: "webauthn_login", outcome: "denied" }))).toBe("Passkey sign-in");
    expect(activityWhat(ev({ action: "totp_verify", outcome: "denied" }))).toBe("Authenticator check");
  });

  it("names the target as precisely as the event allows", () => {
    expect(activityObject(ev({ resource: "pods", namespace: "n", name: "p" }))).toBe("pods n/p");
    expect(activityObject(ev({ resource: "pods", namespace: "n" }))).toBe("pods (n)");
    expect(activityObject(ev({ resource: "auth", name: "amy" }))).toBe("amy");
    expect(activityObject(ev({ resource: "nodes" }))).toBe("nodes");
    expect(activityObject(ev({}))).toBe("—");
    expect(isOtherActor(ev({}), "")).toBe(false);
    expect(filterActivity([ev({})], "all")).toHaveLength(1);
  });
});

describe("start page", () => {
  it("refuses paths that are not routes of the app", () => {
    for (const bad of [5, "", "/x/y", "/ns", "/ns/", "/ns/a/%zz", "/ns/a/%2e%2e", "/ns/a/b%2Fc", "/ns/a//b"]) expect(isValidStartPath(bad), String(bad)).toBe(false);
    vi.stubGlobal("TextEncoder", undefined);
    expect(isValidStartPath("/ns/default/pods")).toBe(true);
  });

  it("copes with storage that is missing or refuses", () => {
    const broken = {
      getItem: () => {
        throw new Error("denied");
      },
      setItem: () => {
        throw new Error("denied");
      },
      removeItem: () => {
        throw new Error("denied");
      },
    };
    expect(readStartPath(broken)).toBe("");
    expect(readStartPath(null)).toBe("");
    expect(writeStartPath("/ns/default/pods", broken)).toBe(true);
    expect(writeStartPath("", broken)).toBe(true);
    expect(writeStartPath("/nope", broken)).toBe(false);
    vi.stubGlobal("localStorage", undefined);
    expect(readStartPath()).toBe("");
    Object.defineProperty(globalThis, "localStorage", {
      configurable: true,
      get() {
        throw new Error("blocked");
      },
    });
    expect(readStartPath()).toBe("");
    Reflect.deleteProperty(globalThis, "localStorage");
  });

  it("describes a route it cannot read by its path", () => {
    expect(describeStartPath("/nope")).toBe("/nope");
    expect(describeStartPath("")).toBe("Overview");
    expect(describeStartPath("/c/two/ns/_all/pulses")).toBe("Pulses (all namespaces, @two)");
    expect(describeStartPath("/c/two/ns/web/pods")).toContain("@two");
  });
});

describe("key names", () => {
  const key = (over: object) => ({ key: "x", ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, ...over }) as never;

  it("falls back to the physical key for Ctrl chords under other layouts", () => {
    expect(keyName(key({ ctrlKey: true, key: "Process", code: "KeyF" }))).toBe("C-f");
    expect(keyName(key({ ctrlKey: true, key: "Process", code: "Space" }))).toBe("C- ");
    expect(keyName(key({ ctrlKey: true, key: "Process", code: "Backslash" }))).toBe("C-\\");
    expect(keyName(key({ ctrlKey: true, key: "Process", code: "F1" }))).toBeNull();
    expect(keyName(key({ ctrlKey: true, key: "Process" }))).toBeNull();
  });

  it("names Alt chords by the physical key, else by the letter typed", () => {
    const alt = (over: object) => altKeyName(key({ altKey: true, ...over }));
    expect(alt({ code: "Tab" })).toBe("A-Tab");
    expect(alt({ key: "Q" })).toBe("A-q");
    expect(alt({ key: "ArrowLeft" })).toBe("A-ArrowLeft");
    expect(alt({ key: "Shift", code: "ShiftLeft" })).toBeNull();
    expect(alt({ ctrlKey: true })).toBeNull();
  });
});

describe("log export", () => {
  it("saves text under the given name and frees the URL", () => {
    vi.useFakeTimers();
    const a = { href: "", download: "", click: vi.fn(), remove: vi.fn() };
    vi.stubGlobal("document", { createElement: () => a, body: { append: vi.fn(), appendChild: vi.fn() } });
    const create = vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:2");
    const revoke = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
    downloadText("pod.log", ["a\n"]);
    expect(a.download).toBe("pod.log");
    expect(a.click).toHaveBeenCalled();
    vi.runAllTimers();
    expect(revoke).toHaveBeenCalledWith("blob:2");
    create.mockRestore();
    revoke.mockRestore();
    vi.useRealTimers();
  });

  it("leaves out lines without a time when a window starts later than the epoch", () => {
    expect(inWindow(["no stamp"], { from: 1, to: 2, keepTs: false })).toEqual({ lines: [], past: false });
  });

  it("answers the probe once: the first stamp, or nothing, or why it failed", () => {
    const run = (frames: object[]) => {
      let send!: (f: object) => void;
      const close = vi.fn();
      const done = vi.fn();
      const fail = vi.fn();
      const probe = probeLogTime({ openStream: (_m, h) => ((send = h.onFrame as never), { close } as never) }, {} as never, done, fail);
      for (const f of frames) send(f);
      probe.cancel();
      return { done, fail };
    };
    const empty = { t: "log", lines: [] };
    expect(run([empty, { t: "log", lines: ["not a time"] }, { t: "end" }]).done.mock.calls).toEqual([[null]]);
    expect(run([{ t: "log", lines: ["2026-01-01T00:00:00Z hi"] }]).done).toHaveBeenCalledWith(Date.parse("2026-01-01T00:00:00Z"));
    expect(run([{ t: "err", code: 0, message: "x", reason: "disconnected" }]).fail).toHaveBeenCalledWith("connection lost");
    expect(run([{ t: "err", code: 500, message: "boom" }]).fail).toHaveBeenCalledWith("boom");
    expect(run([{ t: "other" }]).done).not.toHaveBeenCalled();
  });
});

describe("server frames and tallies", () => {
  it("turns text codes of err and stale frames into numbers and reasons", () => {
    const frame = (o: object) => parseFrame(JSON.stringify({ id: "1", ...o })) as never as Record<string, unknown>;
    expect(frame({ t: "err", code: "apiserver_timeout", message: 4 })).toMatchObject({ code: 504, reason: "apiserver_timeout", message: "" });
    expect(frame({ t: "err", code: "apiserver_unavailable" })).toMatchObject({ code: 503 });
    expect(frame({ t: "err", code: "418" })).toMatchObject({ code: 418 });
    expect(frame({ t: "err", code: "weird", group: "g", namespace: "n", role: "r" })).toMatchObject({ code: 0, reason: "weird", group: "g", namespace: "n", role: "r" });
    expect(frame({ t: "stale", code: "apiserver_timeout" })).toMatchObject({ code: 504 });
    expect(frame({ t: "stale", code: "apiserver_unavailable" })).toMatchObject({ code: 503 });
    expect(frame({ t: "stale", code: "other" })).toMatchObject({ code: 0, reason: "other" });
  });

  it("ignores rows before the columns are known, and applies diffs without lists", () => {
    const t = new Tally("pods" as never);
    t.apply({ id: "1", t: "rows", rows: [{ uid: "a", ns: "", name: "a", cells: ["Running"] }] });
    expect(t.ok + t.bad).toBe(0);
    t.apply({ id: "1", t: "diff" } as never);
    expect(t.status).toBe("ok");
    t.apply({ id: "1", t: "err", code: 503, message: "down", reason: "apiserver_unavailable" });
    expect(t.stale).toMatchObject({ reason: "apiserver_unavailable" });
  });
});
