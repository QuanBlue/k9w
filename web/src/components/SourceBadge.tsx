// Unified configuration-source badge across admin and cluster-edit screens.
// Five canonical states:
//   - locked:   managed by Helm / CLI flag / env, not editable in the UI
//   - helm:     set by Helm / config file / flag / env: shown disabled, the console cannot change it
//   - override: console value shadowing a Helm / file / flag / env / built-in default
//   - console:  created in the k9w console with no Helm baseline
//   - default:  built-in k9w default

import { Show, type JSX } from "solid-js";
import type { SettingSource } from "../api";
import { InfoTip } from "./InfoTip";

export type SourceBadgeState = "locked" | "helm" | "override" | "console" | "default";
export type LocalSourceKind = "file" | "flag" | "env";

export interface SourceBadgeProps {
  state: SourceBadgeState;
  /** True when k9w is running in a Kubernetes cluster (Helm deployment). */
  inCluster?: boolean;
  /** Origin label used in local (non-cluster) mode for "locked" and "helm" states. */
  localKind?: LocalSourceKind;
  /** Exact Helm values key (e.g. "ai.config", "alerts.mattermostCompatible.clusters.default.apiUrl"). */
  helmKey?: string;
  /** Kubernetes Secret where console overrides are stored (e.g. "k9w-settings", "k9w-ai", "k9w-clusters", "k9w-alerts"). */
  secretName?: string;
  /** Optional Helm/file baseline value shown in tooltip (and optional inline subtext) for "override". */
  baselineValue?: string;
  /** Show compact `Helm: <val>` / `file: <val>` subtext next to the badge when state === "override". */
  showBaseline?: boolean;
  /** Custom badge label override. */
  label?: string;
  /** Custom hover tooltip override. */
  tip?: string;
  /** Render an ⓘ hover tip alongside the badge (default true). */
  showTip?: boolean;
  /** Extra CSS class on the outer wrapper. */
  class?: string;
  /** Optional data-* attributes applied to the badge span. */
  data?: Readonly<Record<string, string | undefined>>;
}

/** Maps a SettingInfo source + readOnly flag to the canonical SourceBadge state. */
export function settingSourceBadge(
  source: SettingSource | "deployment" | undefined,
  opts: { readOnly?: boolean; inCluster?: boolean } = {},
): { state: SourceBadgeState; localKind?: LocalSourceKind } {
  const inCluster = !!opts.inCluster;
  const ro = !!opts.readOnly;
  if (ro) {
    if (inCluster) return { state: "locked" };
    if (source === "env") return { state: "locked", localKind: "env" };
    if (source === "flag") return { state: "locked", localKind: "flag" };
    if (source === "helm" || source === "deployment") return { state: "locked", localKind: "file" };
    return { state: "default" };
  }
  switch (source) {
    case "web":
      return { state: "override" };
    case "helm":
    case "deployment":
      return { state: "helm", localKind: "file" };
    case "flag":
      return { state: "helm", localKind: "flag" };
    case "env":
      return { state: "helm", localKind: "env" };
    default:
      return { state: "default" };
  }
}

export function sourceBadgeLabel(props: Pick<SourceBadgeProps, "state" | "inCluster" | "localKind" | "label">): string {
  if (props.label) return props.label;
  const kind = props.localKind ?? "file";
  switch (props.state) {
    case "locked":
      return props.inCluster ? "🔒 Helm" : `🔒 ${kind}`;
    case "helm":
      return props.inCluster ? "Helm" : kind;
    case "override":
      return props.inCluster ? "override" : "web";
    case "console":
      return "console";
    case "default":
      return "default";
  }
}

export function sourceBadgeClass(props: Pick<SourceBadgeProps, "state" | "inCluster" | "localKind">): string {
  switch (props.state) {
    case "locked":
      return props.inCluster
        ? "set-src set-src-helm set-src-locked"
        : `set-src ${props.localKind === "env" ? "set-src-env" : "set-src-flag"} set-src-locked`;
    case "helm":
      return props.inCluster
        ? "set-src set-src-helm"
        : `set-src ${props.localKind === "env" ? "set-src-env" : "set-src-flag"}`;
    case "override":
      return "set-src set-src-web";
    case "console":
      return "set-src set-src-console";
    case "default":
      return "set-src";
  }
}

export function sourceBadgeTip(
  props: Pick<SourceBadgeProps, "state" | "inCluster" | "localKind" | "helmKey" | "secretName" | "baselineValue" | "tip">,
): string {
  if (props.tip) return props.tip;
  const kind = props.localKind ?? "file";
  const inCluster = !!props.inCluster;
  const key = props.helmKey?.trim();
  const secret = props.secretName?.trim();
  const base = props.baselineValue?.trim();
  switch (props.state) {
    case "locked":
      if (inCluster) {
        return key
          ? `Managed by Helm (${key}). Change with helm upgrade --set ${key}=…`
          : "Managed by Helm chart values. Change with helm upgrade.";
      }
      if (kind === "env") return "Locked by an environment variable. Update the environment and restart k9w to change it.";
      if (kind === "file") return "Managed by a configuration file. Update the file to change it.";
      return "Locked by a command-line flag. Update the flag and restart k9w to change it.";
    case "helm":
      if (inCluster) {
        return key
          ? `Set by Helm (${key}): the console cannot change it. Change with helm upgrade --set ${key}=…`
          : "Set by Helm chart values: the console cannot change it. Change with helm upgrade.";
      }
      if (kind === "env") return "Set by an environment variable: the console cannot change it. Update the environment and restart k9w.";
      if (kind === "flag") return "Set by a command-line flag: the console cannot change it. Update the flag and restart k9w.";
      return "Set by the configuration file: the console cannot change it. Update the file.";
    case "override":
      if (inCluster) {
        const where = secret ? ` in Secret ${secret}` : "";
        const shadows = base ? ` (shadows Helm: ${base})` : "";
        return `Console override${where}${shadows}. Future helm upgrades will not change this until reset.`;
      }
      return `Console override saved locally${base ? ` (shadows ${kind}: ${base})` : ""}. Removing it reverts to the ${kind} or built-in default.`;
    case "console":
      return inCluster && secret
        ? `Created in the k9w console (stored in Secret ${secret}).`
        : "Created in the k9w console.";
    case "default":
      return "Built-in k9w default.";
  }
}

export function SourceBadge(props: SourceBadgeProps): JSX.Element {
  const label = () => sourceBadgeLabel(props);
  const cls = () => sourceBadgeClass(props);
  const tip = () => sourceBadgeTip(props);
  const showTip = () => props.showTip !== false;
  const baseLabel = () => (props.inCluster ? "Helm" : (props.localKind ?? "file"));

  return (
    <span class={props.class ? `src-badge ${props.class}` : "src-badge"}>
      <span class={cls()} data-source-state={props.state} title={tip()} {...props.data}>
        {label()}
      </span>
      <Show when={props.showBaseline && props.state === "override" && props.baselineValue}>
        <span class="src-badge-base">
          {baseLabel()}: {props.baselineValue}
        </span>
      </Show>
      <Show when={showTip()}>
        <InfoTip label={`Source info: ${label()}`} text={tip()} />
      </Show>
    </span>
  );
}
