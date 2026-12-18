// Building a silence for Alertmanager API v2 from the form (duration presets or a custom end,
// matchers, comment) and from an alert's labels.

import type { PostableSilence, V2Silence } from "./amApi";
import { formatMatcher, fromV2Matcher, matchersError, toV2Matcher, type Matcher } from "./matchers";

export const DURATIONS: readonly { value: string; label: string; ms: number }[] = [
  { value: "1h", label: "1 hour", ms: 3_600_000 },
  { value: "2h", label: "2 hours", ms: 7_200_000 },
  { value: "4h", label: "4 hours", ms: 14_400_000 },
  { value: "8h", label: "8 hours", ms: 28_800_000 },
  { value: "1d", label: "1 day", ms: 86_400_000 },
  { value: "3d", label: "3 days", ms: 259_200_000 },
  { value: "7d", label: "7 days", ms: 604_800_000 },
];

export const CUSTOM_DURATION = "custom";

export interface SilenceDraft {
  matchers: Matcher[];
  /** A preset value of DURATIONS, or "custom" with `end`. */
  duration: string;
  /** The custom end as a datetime-local value (local time). */
  end: string;
  comment: string;
  /** Pinned `namespace` equality: always part of the silence (an editor may only silence their namespaces). */
  pinNamespace?: string;
}

export type BuiltSilence = { ok: true; body: PostableSilence } | { ok: false; error: string };

/** The `datetime-local` value of a date, in local time. */
export function localInput(d: Date): string {
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`;
}

/** The matchers of a silence with the pinned namespace in front (and no other namespace matcher). */
export function withPinnedNamespace(matchers: Matcher[], ns?: string): Matcher[] {
  if (!ns) return matchers;
  return [{ name: "namespace", op: "=", value: ns }, ...matchers.filter((m) => m.name !== "namespace")];
}

/** The body of POST /silences, or why it cannot be made. `by` is only a hint: the server sets createdBy. */
export function buildSilence(d: SilenceDraft, now: Date, by = "console"): BuiltSilence {
  const matchers = withPinnedNamespace(d.matchers.filter((m) => m.name.trim() !== "" || m.value !== ""), d.pinNamespace);
  if (matchers.length === 0) return { ok: false, error: "A silence needs at least one matcher." };
  const bad = matchersError(matchers);
  if (bad) return { ok: false, error: bad };
  if (!matchers.some((m) => (m.op === "=" && m.value !== "") || (m.op === "=~" && m.value !== ""))) {
    return { ok: false, error: "At least one matcher must be = or =~ with a value, so that the silence cannot match every alert." };
  }
  const comment = d.comment.trim();
  if (!comment) return { ok: false, error: "Say why: a silence needs a comment." };
  let end: Date;
  if (d.duration === CUSTOM_DURATION) {
    end = new Date(d.end);
    if (!d.end || Number.isNaN(end.getTime())) return { ok: false, error: "Choose when the silence ends." };
    if (end.getTime() <= now.getTime()) return { ok: false, error: "The end of a silence must be in the future." };
  } else {
    const p = DURATIONS.find((x) => x.value === d.duration);
    if (!p) return { ok: false, error: "Choose how long the silence lasts." };
    end = new Date(now.getTime() + p.ms);
  }
  return {
    ok: true,
    body: { matchers: matchers.map(toV2Matcher), startsAt: now.toISOString(), endsAt: end.toISOString(), createdBy: by, comment },
  };
}

/** Labels that describe the object, tried in order, for the line of an alert. */
export const OBJECT_LABELS = ["pod", "deployment", "statefulset", "daemonset", "job", "cronjob", "node", "persistentvolumeclaim", "service", "horizontalpodautoscaler", "secret", "container"] as const;

/** Matchers that pick exactly the alert: its labels as equalities, alertname and namespace first, k9w's own marker last. */
export function matchersForAlert(labels: Record<string, string>): Matcher[] {
  const first = ["alertname", "namespace"];
  const keys = [...first.filter((k) => k in labels), ...Object.keys(labels).filter((k) => !first.includes(k)).sort()];
  return keys.map((k) => ({ name: k, op: "=" as const, value: labels[k] ?? "" }));
}

/** The matchers of a silence as text, e.g. `alertname="K9wCrashLoop", namespace="web"`. */
export const silenceMatchersText = (s: V2Silence): string => s.matchers.map((m) => formatMatcher(fromV2Matcher(m))).join(", ");
