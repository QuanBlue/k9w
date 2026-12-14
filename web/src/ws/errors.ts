// The words for a logs, shell or debug stream the cluster refused or broke: no bare
// HTTP status numbers, and plain words for the common case.

import type { DebugCleanup } from "./protocol";

const NOT_RUNNING = /container not found|completed pod|container is not running|current phase is/i;

/** The message of an err frame, readable. 403 keeps its number: it names a permission. */
export function streamErrorText(code: number, message: string): string {
  const msg = message.replace(/^exec failed: /, "");
  if (code === 403) return `refused by Kubernetes (403): ${msg}`;
  return msg || (code ? `error ${code}` : "unknown error");
}

/** Why a shell ended with an err frame. */
export function shellErrorText(code: number, message: string): string {
  if (NOT_RUNNING.test(message)) return "cannot open a shell: the container is not running";
  return `session ended: ${streamErrorText(code, message)}`;
}

const NS_NOT_FOUND = /namespaces?\s+"[^"]+"\s+not\s+found/i;

/** Maps a node-debug API/WebSocket error (especially Pod Security Admission or missing namespace) to a clear message naming the namespace and fix. */
export function mapNodeDebugError(
  err: { code?: number; message?: string; reason?: string } | string,
  nodeNamespace?: string,
): string {
  const obj = typeof err === "string" ? { message: err } : err;
  const msg = (obj.message ?? "").trim();
  const reason = obj.reason;
  if (!msg && !reason && !obj.code) return "";
  const quotedNs = /namespace\s+"([^"]+)"|namespaces\s+"([^"]+)"/i.exec(msg);
  const ns = nodeNamespace?.trim() || quotedNs?.[1] || quotedNs?.[2] || "default";

  if (reason === "pod_security" || /violates\s+podsecurity|podsecurity/i.test(msg)) {
    if (msg.includes("pod-security.kubernetes.io/enforce=privileged")) return msg;
    const detail = msg ? ` (${msg})` : "";
    return `Pod Security Admission refused the node debug pod in namespace "${ns}"${detail}. Fix: pick a privileged namespace in Admin > Clusters > Edit > Debug, or run: kubectl label namespace ${ns} pod-security.kubernetes.io/enforce=privileged --overwrite`;
  }
  if (reason === "namespace_not_found" || NS_NOT_FOUND.test(msg) || (obj.code === 404 && /namespace/i.test(msg))) {
    if (msg.includes("kubectl create namespace")) return msg;
    return `Node debug namespace "${ns}" does not exist on this cluster. Fix: create it (kubectl create namespace ${ns}) or choose an existing namespace in Admin > Clusters > Edit > Debug.`;
  }
  if (typeof err === "string") return msg;
  return debugErrorText(obj.code ?? 0, msg, reason, ns);
}

/** User-facing text for every debug stream refusal or error reason (ADR 0027). */
export function debugErrorText(code: number, message: string, reason?: string, nodeNamespace?: string): string {
  const msg = message.trim();
  const ns = nodeNamespace?.trim() || "default";
  switch (reason) {
    case "feature_disabled":
      return msg || "debug containers are disabled on this server or cluster (enable feature-debug in Admin > Server > Debug and Debug in Admin > Clusters > Edit > Debug)";
    case "stepup_required":
      return "debug session needs a recent two-factor verification (step-up cancelled)";
    case "session_invalid":
      return msg || "your session is no longer valid; sign in again";
    case "image_not_allowed":
      return msg ? `debug image not allowed: ${msg}` : "this debug image is not allowed by the server";
    case "profile_not_allowed":
      return msg ? `debug profile not allowed: ${msg}` : "this debug profile is not allowed by the server";
    case "role_required":
      return msg || "node debug requires an administrator or cluster-admin role";
    case "namespace_protected":
      return msg || "this namespace is protected: only k9w:super-admin may debug here";
    case "pod_security":
      return msg || `Pod Security Admission refused the debug pod in namespace "${ns}". Fix: pick a privileged namespace in Admin > Clusters > Edit > Debug, or label "${ns}" with pod-security.kubernetes.io/enforce=privileged.`;
    case "namespace_not_found":
      return msg || `Node debug namespace "${ns}" does not exist on this cluster. Fix: create it (kubectl create namespace ${ns}) or choose an existing namespace in Admin > Clusters > Edit > Debug.`;
    case "too_many_shells":
      return msg || "too many shell or debug sessions are open; close one first";
    case "pull_failed": {
      if (!msg) return "failed to pull the debug image";
      // The server puts its reading of the cause (401, 404, unreachable) on the first line.
      const nl = msg.indexOf("\n");
      if (nl > 0) return `${msg.slice(0, nl)}\nfailed to pull debug image: ${msg.slice(nl + 1)}`;
      return `failed to pull debug image: ${msg}`;
    }
    case "start_timeout":
      return msg ? `debug container did not start in time: ${msg}` : "debug container did not start in time";
    case "rbac":
      return msg ? `refused by Kubernetes RBAC: ${msg}` : "refused by Kubernetes RBAC: your account lacks permission to debug this target";
    case "disconnected":
      return "debug session ended: connection to the server was lost";
    case "idle_timeout":
      return "debug session closed by the server: no input for too long (idle timeout)";
    case "access_removed":
      return msg ? `debug session closed: ${msg}` : "debug session closed: your access was removed";
    case "max_lifetime":
      return msg || "debug session closed: maximum session lifetime reached";
    case "access_unverified":
      return msg || "debug session closed: access could not be verified";
    default:
      if (/violates\s+podsecurity|podsecurity/i.test(msg)) {
        return mapNodeDebugError({ code, message: msg, reason: "pod_security" }, nodeNamespace);
      }
      if (NS_NOT_FOUND.test(msg) || (code === 404 && /namespace/i.test(msg))) {
        return mapNodeDebugError({ code, message: msg, reason: "namespace_not_found" }, nodeNamespace);
      }
      return `debug session ended: ${streamErrorText(code, message)}`;
  }
}

/** Human-readable explanation of what happened to the debug container or pod when the session ended. */
export function debugCleanupText(cleanup: DebugCleanup | undefined): string {
  switch (cleanup) {
    case "deleted":
      return "Debug pod deleted.";
    case "kept":
      return "Debug pod kept in the cluster until its TTL expires.";
    case "failed":
      return "Failed to delete the debug pod; it will stop when its TTL expires.";
    case "ephemeral":
      return "The ephemeral container stays in the pod until the pod is replaced.";
    default:
      return "";
  }
}
