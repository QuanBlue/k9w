// Pure logic for the debug containers dialog (ADR 0027): command splitting,
// OCI image reference validation, pod container inspection, and DebugMsg building.
// Imported only by the lazy DebugDialog chunk, keeping it out of the initial bundle.

import type { DebugFeatures, DebugImage, DebugProfile } from "./api";
import type { PodLike } from "./containers";
import { debugImageProblem } from "./imageRef";
import type { DebugCopyOpts, DebugMode } from "./ws/protocol";
import type { DebugLaunch } from "./writes";

export { debugImageProblem };

/** Formats a debug allowlist entry for dropdown labels ("image — description", or just "image"). */
export function debugImageLabel(entry: DebugImage): string {
  const desc = entry.description.trim();
  return desc ? `${entry.image} — ${desc}` : entry.image;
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
  if (!f.features.customImages) {
    if (allowed.length === 0) return "no debug images are configured by the administrator";
    if (!allowed.includes(img)) return "choose an image from the allowlist";
  } else {
    const imgErr = debugImageProblem(img);
    if (imgErr) return `image: ${imgErr}`;
  }

  const cmd = splitCommand(f.command);
  if (cmd.error) return cmd.error;

  if (f.mode === "copy") {
    for (const [name, raw] of Object.entries(f.setImages)) {
      const v = raw.trim();
      if (!v) continue;
      if (!f.features.customImages) {
        if (!allowed.includes(v)) return `${name}: choose an image from the allowlist`;
      } else {
        const err = debugImageProblem(v);
        if (err) return `${name}: ${err}`;
      }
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
