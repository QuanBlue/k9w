// Pure logic for the debug containers dialog (ADR 0027): command splitting,
// OCI image reference validation, pod container inspection, and DebugMsg building.
// Imported only by the lazy DebugDialog chunk, keeping it out of the initial bundle.

import type { DebugFeatures, DebugProfile } from "./api";
import type { PodLike } from "./containers";
import type { DebugCopyOpts, DebugMode } from "./ws/protocol";
import type { DebugLaunch } from "./writes";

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

const MAX_IMAGE_LEN = 255;
const DIGEST_RE = /^[a-z0-9]+(?:[+._-][a-z0-9]+)*:[a-fA-F0-9]{32,}$/;
const TAG_RE = /^[a-zA-Z0-9_][a-zA-Z0-9._-]{0,127}$/;
const PATH_COMP_RE = /^[a-z0-9]+(?:(?:[._]|__|[-]+)[a-z0-9]+)*$/;
const DOMAIN_RE =
  /^(?:localhost(?::[0-9]{1,5})?|(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?)+)(?::[0-9]{1,5})?|\[[0-9a-fA-F:]+\](?::[0-9]{1,5})?|[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?:[0-9]{1,5})$/;

/** Validates an OCI image reference (no spaces, <= 255 chars, valid repo/tag/digest). Returns "" when valid. */
export function debugImageProblem(raw: string): string {
  const image = raw.trim();
  if (image === "") return "an image is required";
  if (/\s/.test(image)) return "an image cannot contain spaces";
  if (!/^[!-~]+$/.test(image)) return "only printable ASCII characters are allowed";
  if (image.length > MAX_IMAGE_LEN) return `at most ${MAX_IMAGE_LEN} characters`;

  let rest = image;
  const at = rest.indexOf("@");
  if (at >= 0) {
    const digest = rest.slice(at + 1);
    if (!DIGEST_RE.test(digest)) return "invalid image digest";
    rest = rest.slice(0, at);
  }
  const lastSlash = rest.lastIndexOf("/");
  const colon = rest.lastIndexOf(":");
  if (colon > lastSlash) {
    const tag = rest.slice(colon + 1);
    if (!TAG_RE.test(tag)) return "invalid image tag";
    rest = rest.slice(0, colon);
  }
  if (rest === "" || rest.startsWith("/") || rest.endsWith("/")) return "invalid image reference";

  const parts = rest.split("/");
  let start = 0;
  if (parts.length > 1 && (parts[0]!.includes(".") || parts[0]!.includes(":") || parts[0] === "localhost")) {
    if (!DOMAIN_RE.test(parts[0]!)) return "invalid image registry";
    start = 1;
  }
  if (start >= parts.length) return "invalid image reference";
  for (let i = start; i < parts.length; i++) {
    if (!PATH_COMP_RE.test(parts[i]!)) return "invalid image reference";
  }
  return "";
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

  const img = f.image.trim();
  if (!f.features.customImages) {
    if (f.features.images.length === 0) return "no debug images are configured by the administrator";
    if (!f.features.images.includes(img)) return "choose an image from the allowlist";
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
        if (!f.features.images.includes(v)) return `${name}: choose an image from the allowlist`;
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
