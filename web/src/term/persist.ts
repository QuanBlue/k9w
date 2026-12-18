import type { DebugCopyOpts, DebugProfile } from "../ws/protocol";

export type TermMode = "shell" | "ephemeral" | "copy" | "node";

/** What a terminal tab is opened on. */
export interface TermTarget {
  cluster: string;
  mode: TermMode;
  ns?: string;
  pod?: string;
  /** shell: the container to exec in. */
  container?: string;
  node?: string;
  /** debug: the image and Pod Security profile of the debug container. */
  image?: string;
  profile?: DebugProfile;
  /** ephemeral: the container whose namespaces the debug container shares. */
  target?: string;
  command?: string[];
  copy?: DebugCopyOpts;
}

export function storeKey(username: string, base = ""): string {
  return `k9w.terminals${base}:${username}`;
}
