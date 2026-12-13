// Pure logic for the debug containers dialog (ADR 0027): command splitting,
// OCI image reference validation, pod container inspection, and DebugMsg building.
// Imported only by the lazy DebugDialog chunk, keeping it out of the initial bundle.

import type { DebugFeatures, DebugImage, DebugProfile } from "./api";
import type { PodLike } from "./containers";
import type { DebugCopyOpts, DebugMode } from "./ws/protocol";
import type { DebugLaunch } from "./writes";

/** Formats a debug allowlist entry for dropdown labels ("image — description", or just "image"). */
export function debugImageLabel(entry: DebugImage): string {
  const desc = entry.description.trim();
  return desc ? `${entry.image} — ${desc}` : entry.image;
}

/** Short dim help text explaining each debug mode and how it differs from the others. */
export const DEBUG_MODE_HELP: Readonly<Record<DebugMode, string>> = {
  ephemeral:
    "Adds a temporary container to the running pod, shares its network (and target container's processes), no restart; cannot be removed — stays in the pod until the pod is replaced.",
  copy: "Creates a separate copy of the pod with a debug container; the original keeps running; good for CrashLoopBackOff or changing the command/image; deleted when you exit.",
  node: "Creates a pod on the node with the host's namespaces and / at /host (admin only); run chroot /host for the node's own tools (systemctl, journalctl, crictl); deleted when you exit.",
};

/** Short dim help text for each kubectl debug security profile. */
export const DEBUG_PROFILE_HELP: Readonly<Record<DebugProfile, string>> = {
  general: "kubectl default profile for the chosen mode.",
  baseline: "No extra privileges or added capabilities (no host namespaces on nodes).",
  restricted: "Non-root, no capabilities, RuntimeDefault seccomp — for restricted namespaces.",
  netadmin: "Adds NET_ADMIN and NET_RAW for tcpdump, iptables, and network debugging.",
  sysadmin: "Privileged container with full access (enabled by admin).",
};

/** Short dim help text for the selected image from the admin allowlist. */
export function debugImageHelp(images: readonly DebugImage[], selected: string): string {
  const desc = images.find((e) => e.image === selected)?.description.trim();
  return desc ? `${desc} · images come from the admin list.` : "Images come from the admin list.";
}

/** Short dim help text for the ephemeral Target container selection. */
export function debugTargetHelp(target: string): string {
  return target
    ? `Shares ${target}'s process namespace so ps shows its processes and /proc/<pid>/root reaches its filesystem.`
    : "Shares only the pod network; no container's process namespace or /proc/<pid>/root is shared.";
}

export const DEBUG_COMMAND_HELP = "What runs in the debug container (sh by default; netshoot has bash/zsh).";

export const DEBUG_COPY_HELP = {
  shareProcesses: "Share one process namespace across containers in the copy pod so ps shows their processes.",
  stripLabels: "Remove pod labels so Services and ReplicaSets do not route traffic to or adopt the copy pod.",
  stripProbes: "Remove liveness, readiness, and startup probes so kubelet does not kill or restart the copy pod.",
  setImage: "Override a container's image in the copy pod from the admin list; leave as keep to use its current image.",
} as const;

export function debugReplaceContainerHelp(container: string): string {
  return container
    ? `Replaces ${container}'s entrypoint in the copy pod so it stays up or runs a diagnostic command.`
    : "Optionally replace one container's entrypoint (useful to stop a CrashLoopBackOff container from exiting).";
}

export function debugReplaceCommandHelp(container: string): string {
  return `Command run in ${container} instead of its original entrypoint (e.g. sleep infinity).`;
}

export function debugAttachHelp(attachTo: string): string {
  return attachTo === "debug"
    ? "Attach the terminal to the added debug container."
    : `Attach the terminal directly to ${attachTo} (no separate debug container is added).`;
}

export interface DebugTarget {
  kind: "pod" | "node";
  ns?: string;
  name: string;
  /** Pre-selected container when opened from ContainersList. */
  container?: string;
}

export interface PodContainerInfo {
  name: string;
  image: string;
  running: boolean;
}

/** Splits a shell-style command string into argv tokens, supporting single/double quotes and backslash escapes. */
export function splitCommand(raw: string): { args: string[]; error?: string } {
  const args: string[] = [];
  let cur = "";
  let inToken = false;
  let quote: "'" | '"' | null = null;

  for (let i = 0; i < raw.length; i++) {
    const ch = raw[i]!;
    if (quote === "'") {
      if (ch === "'") quote = null;
      else cur += ch;
      continue;
    }
    if (quote === '"') {
      if (ch === '"') {
        quote = null;
      } else if (ch === "\\" && i + 1 < raw.length && (raw[i + 1] === '"' || raw[i + 1] === "\\" || raw[i + 1] === "$")) {
        cur += raw[++i]!;
      } else {
        cur += ch;
      }
      continue;
    }
    if (/\s/.test(ch)) {
      if (inToken) {
        args.push(cur);
        cur = "";
        inToken = false;
      }
      continue;
    }
    inToken = true;
    if (ch === "'" || ch === '"') {
      quote = ch;
    } else if (ch === "\\" && i + 1 < raw.length) {
      cur += raw[++i]!;
    } else {
      cur += ch;
    }
  }
  if (quote !== null) return { args: [], error: "unclosed quote in command" };
  if (inToken) args.push(cur);
  return { args };
}

/** Regular containers of a pod with their current images and running state. */
export function podContainers(pod: PodLike | null | undefined): PodContainerInfo[] {
  const statuses = pod?.status?.containerStatuses ?? [];
  return (pod?.spec?.containers ?? []).map((c) => ({
    name: c.name,
    image: c.image ?? "",
    running: !!statuses.find((s) => s.name === c.name)?.state?.running,
  }));
}

/** Default Target container for ephemeral mode: preferred container if present, else first running container, else "" ("(none)"). */
export function defaultTargetContainer(pod: PodLike | null | undefined, preferred?: string): string {
  const list = podContainers(pod);
  if (preferred && list.some((c) => c.name === preferred)) return preferred;
  return list.find((c) => c.running)?.name ?? "";
}

export interface DebugFormState {
  target: DebugTarget;
  features: DebugFeatures;
  mode: DebugMode;
  image: string;
  profile: DebugProfile;
  targetContainer: string;
  command: string;
  shareProcesses: boolean;
  stripLabels: boolean;
  stripProbes: boolean;
  setImages: Record<string, string>;
  replaceContainer: string;
  replaceCommand: string;
  attachTo: "debug" | string;
}

/** First validation error for the dialog form, or "" when ready to launch. */
export function debugFormError(f: DebugFormState): string {
  if (f.features.profiles.length === 0) return "no debug profiles are available";
  if (!f.features.profiles.includes(f.profile)) return `profile "${f.profile}" is not allowed`;

  const allowed = f.features.images.map((x) => x.image);
  const img = f.image.trim();
  if (allowed.length === 0) return "no debug images are configured by the administrator";
  if (!allowed.includes(img)) return "choose an image from the allowlist";

  const cmd = splitCommand(f.command);
  if (cmd.error) return cmd.error;

  if (f.mode === "copy") {
    for (const [name, raw] of Object.entries(f.setImages)) {
      const v = raw.trim();
      if (!v) continue;
      if (!allowed.includes(v)) return `${name}: choose an image from the allowlist`;
    }
    if (f.replaceContainer) {
      const rep = splitCommand(f.replaceCommand);
      if (rep.error) return `replace command: ${rep.error}`;
      if (rep.args.length === 0) return "replace command cannot be empty";
    }
  }
  return "";
}

/** Builds the DebugMsg payload (without id/cols/rows) matching the ADR 0027 contract. */
export function buildDebugMsg(f: DebugFormState): DebugLaunch {
  const cmd = splitCommand(f.command).args;
  const msg: DebugLaunch = {
    op: "debug",
    mode: f.target.kind === "node" ? "node" : f.mode,
    image: f.image.trim(),
    profile: f.profile,
  };
  if (msg.mode === "node") {
    msg.node = f.target.name;
  } else {
    msg.ns = f.target.ns ?? "";
    msg.pod = f.target.name;
  }
  if (msg.mode === "ephemeral" && f.targetContainer) {
    msg.target = f.targetContainer;
  }
  if (cmd.length > 0) {
    msg.command = cmd;
  }
  if (msg.mode === "copy") {
    const copy: DebugCopyOpts = {
      shareProcesses: f.shareProcesses,
      stripLabels: f.stripLabels,
      stripProbes: f.stripProbes,
    };
    const overrides: Record<string, string> = {};
    for (const [k, v] of Object.entries(f.setImages)) {
      const trimmed = v.trim();
      if (trimmed) overrides[k] = trimmed;
    }
    if (Object.keys(overrides).length > 0) copy.setImage = overrides;
    if (f.replaceContainer) {
      const repArgs = splitCommand(f.replaceCommand).args;
      if (repArgs.length > 0) copy.replaceCommand = { container: f.replaceContainer, command: repArgs };
      copy.attachTo = f.attachTo === f.replaceContainer ? f.replaceContainer : "debug";
    } else {
      copy.attachTo = "debug";
    }
    msg.copy = copy;
  }
  return msg;
}
