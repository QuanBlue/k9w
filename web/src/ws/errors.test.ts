import { describe, expect, it } from "vitest";
import { debugCleanupText, debugErrorText, mapNodeDebugError, shellErrorText, streamErrorText } from "./errors";

describe("stream errors", () => {
  it("drops the status number and keeps the reason", () => {
    expect(streamErrorText(400, 'container "a" in pod "b" is waiting to start: ContainerCreating')).toBe('container "a" in pod "b" is waiting to start: ContainerCreating');
    expect(streamErrorText(403, 'pods "b" is forbidden')).toBe('refused by Kubernetes (403): pods "b" is forbidden');
    expect(streamErrorText(502, "")).toBe("error 502");
    expect(streamErrorText(0, "")).toBe("unknown error");
  });
  it("says a container is not running in plain words", () => {
    expect(shellErrorText(502, 'exec failed: unable to upgrade connection: container not found ("main")')).toBe("cannot open a shell: the container is not running");
    expect(shellErrorText(400, "cannot exec into a container in a completed pod; current phase is Succeeded")).toBe("cannot open a shell: the container is not running");
    expect(shellErrorText(502, "exec failed: boom")).toBe("session ended: boom");
  });
});

describe("debug errors and cleanup messages", () => {
  it.each([
    ["feature_disabled", "", "feature-debug"],
    ["feature_disabled", "", "Admin > Server > Debug"],
    ["feature_disabled", "debug containers are disabled on this server (enable feature-debug in Admin > Server > Debug)", "feature-debug"],
    ["stepup_required", "", "two-factor"],
    ["session_invalid", "", "session"],
    ["image_not_allowed", "", "not allowed"],
    ["image_not_allowed", "alpine:latest is not in allowlist", "alpine:latest is not in allowlist"],
    ["profile_not_allowed", "", "profile"],
    ["profile_not_allowed", "sysadmin disabled", "sysadmin disabled"],
    ["role_required", "", "admin"],
    ["namespace_protected", "", "protected"],
    ["too_many_shells", "", "too many"],
    ["pull_failed", "", "pull"],
    ["pull_failed", "ErrImagePull", "ErrImagePull"],
    ["start_timeout", "", "in time"],
    ["start_timeout", "timed out after 2m", "timed out after 2m"],
    ["rbac", "", "RBAC"],
    ["rbac", "pods/ephemeralcontainers is forbidden", "pods/ephemeralcontainers is forbidden"],
    ["disconnected", "", "connection to the server was lost"],
    ["idle_timeout", "", "idle timeout"],
    ["access_removed", "role removed", "role removed"],
    ["access_removed", "", "access was removed"],
    ["max_lifetime", "max lifetime reached", "max lifetime reached"],
    ["max_lifetime", "", "maximum session lifetime"],
    ["access_unverified", "", "access could not be verified"],
    ["pod_security", "", "Pod Security"],
    ["namespace_not_found", "", "does not exist"],
    [undefined, "unexpected boom", "unexpected boom"],
  ] as const)("explains reason %s", (reason, msg, want) => {
    expect(debugErrorText(403, msg, reason)).toContain(want);
  });

  it("maps Pod Security and missing namespace errors with namespace name and fix", () => {
    const psaReason = debugErrorText(403, "", "pod_security", "ops-debug");
    expect(psaReason).toContain("ops-debug");
    expect(psaReason).toContain("pod-security.kubernetes.io/enforce=privileged");
    expect(psaReason).toContain("Admin > Clusters > Edit > Debug");

    const psaRaw = mapNodeDebugError('pods "k9w-node-1" is forbidden: violates PodSecurity "restricted:latest": privileged', "ops-debug");
    expect(psaRaw).toContain("ops-debug");
    expect(psaRaw).toContain("Pod Security");
    expect(psaRaw).toContain("kubectl label namespace ops-debug pod-security.kubernetes.io/enforce=privileged");

    const missingReason = debugErrorText(404, "", "namespace_not_found", "missing-ns");
    expect(missingReason).toContain("missing-ns");
    expect(missingReason).toContain("kubectl create namespace missing-ns");

    const missingRaw = mapNodeDebugError('namespaces "missing-ns" not found', "missing-ns");
    expect(missingRaw).toContain("missing-ns");
    expect(missingRaw).toContain("kubectl create namespace missing-ns");

    // Non-PSA/non-missing errors pass through unchanged
    expect(mapNodeDebugError("some other error", "default")).toBe("some other error");
    expect(mapNodeDebugError("", "default")).toBe("");
  });

  it("formats cleanup states including ephemeral persistence note", () => {
    expect(debugCleanupText("deleted")).toContain("deleted");
    expect(debugCleanupText("kept")).toContain("kept");
    expect(debugCleanupText("failed")).toContain("Failed to delete");
    expect(debugCleanupText("ephemeral").toLowerCase()).toContain("the ephemeral container stays in the pod until the pod is replaced");
    expect(debugCleanupText(undefined)).toBe("");
  });
});

describe("a node debug error without a code", () => {
  it("keeps the server's message", () => {
    expect(mapNodeDebugError({ message: "image pull failed" })).toContain("image pull failed");
  });
});
