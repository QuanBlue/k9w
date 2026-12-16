// Explicit "Override in console" step for settings whose value comes from Helm (or, outside a
// cluster, from a config file, a flag or the environment) but that the console may override.
//
// While the value comes from that baseline the fields render read-only (values stay visible
// and copyable) and an <Override in console> button sits next to the SourceBadge. Pressing it
// unlocks the fields and shows a warning: after Save, future helm upgrade changes to the Helm key
// no longer apply until Reset to Helm. Discard (or closing without saving) locks the fields again.
// Once an override is saved the source is no longer the baseline, so the lock is gone and the
// screen shows the existing `override` badge and Reset button.
//
// Locked values (🔒 Helm, readOnly) are not this: they cannot be changed in the console at all.

import { createComputed, createSignal, on, Show, type Accessor, type JSX } from "solid-js";

/** Lock state of one overridable value (or one section of values sharing a source). */
export interface OverrideLock {
  /** The value comes from the baseline and the admin has not pressed Override: fields are read-only. */
  locked: Accessor<boolean>;
  /** The value comes from the baseline and the admin pressed Override: fields edit, the warning shows. */
  unlocked: Accessor<boolean>;
  unlock(): void;
  relock(): void;
}

/**
 * Creates the lock of one value. `fromBaseline` is true while the effective value comes from Helm
 * (or the file, flag or environment outside a cluster) and the console could override it. When the
 * value stops coming from the baseline (an override was saved) the lock resets, so a later Reset to
 * Helm starts locked again.
 */
export function createOverrideLock(fromBaseline: Accessor<boolean>): OverrideLock {
  const [open, setOpen] = createSignal(false);
  createComputed(
    on(
      fromBaseline,
      (b) => {
        if (!b) setOpen(false);
      },
      { defer: true },
    ),
  );
  return {
    locked: () => fromBaseline() && !open(),
    unlocked: () => fromBaseline() && open(),
    unlock: () => setOpen(true),
    relock: () => setOpen(false),
  };
}

/** Per-key locks for lists of rows (Admin > Server / Security settings). */
export interface OverrideLocks {
  isOpen(key: string): boolean;
  /** True when the row's value comes from the baseline and the row is not unlocked. */
  locked(key: string, fromBaseline: boolean): boolean;
  unlock(key: string): void;
  relock(key: string): void;
  relockAll(): void;
}

export function createOverrideLocks(): OverrideLocks {
  const [open, setOpen] = createSignal<Readonly<Record<string, true>>>({});
  return {
    isOpen: (key) => !!open()[key],
    locked: (key, fromBaseline) => fromBaseline && !open()[key],
    unlock: (key) => setOpen((p) => ({ ...p, [key]: true })),
    relock: (key) =>
      setOpen((p) => {
        if (!p[key]) return p;
        const next = { ...p };
        delete next[key];
        return next;
      }),
    relockAll: () => setOpen({}),
  };
}

/** What the warning and the button say about the baseline. */
export interface OverrideSubject {
  /** True when k9w runs in a cluster (Helm); false for the local program (file, flag, environment). */
  inCluster?: boolean;
  /** Exact Helm values key, e.g. "metrics.clusters.prod". */
  helmKey?: string;
  /** Name of the value when no Helm key is known (e.g. the setting key "feature-debug"). */
  subject?: string;
  /** Local (non-cluster) origin, e.g. "--metrics-config" or "the --rightsizing flag" (default: "the config file"). */
  localSource?: string;
  /** Where the override applies, e.g. "this cluster" (default: nothing). */
  scope?: string;
  /** Local wording of the way back (default "Reset to file"). */
  localReset?: string;
  /** Kubernetes Secret where the console override is stored (in a cluster). */
  secretName?: string;
}

const helmTarget = (o: OverrideSubject): string => o.helmKey || (o.subject ? `the Helm value of ${o.subject}` : "these Helm values");

/** The warning as one sentence (for flash messages and titles). */
export function overrideWarnText(o: OverrideSubject): string {
  const scope = o.scope ? ` to ${o.scope}` : "";
  if (o.inCluster) {
    const where = o.secretName ? ` (stored in Secret ${o.secretName})` : "";
    return `Console override${where}: after Save, future helm upgrade changes to ${helmTarget(o)} will not apply${scope} until you Reset to Helm.`;
  }
  return `Web override: after Save, future changes to ${o.localSource || "the config file"} will not apply${scope} until you ${o.localReset || "Reset to file"}.`;
}

/** The hover text of the button. */
export function overrideButtonTip(o: OverrideSubject & { keyHint?: string }): string {
  const from = o.inCluster ? `Helm (${helmTarget(o)})` : o.localSource || "the config file";
  const key = o.keyHint ? ` (${o.keyHint})` : "";
  return `The value comes from ${from}. Unlock the fields to edit here: Save then creates a console override${key}`;
}

/** Hint flashed when someone tries to edit a locked value from the keyboard. */
export function overrideLockedHint(o: OverrideSubject & { keyHint?: string }): string {
  const from = o.inCluster ? `Helm (${helmTarget(o)})` : o.localSource || "the config file";
  const how = o.keyHint ? `press ${o.keyHint} or <Override in console>` : "press <Override in console>";
  return `${o.subject ?? "this value"} comes from ${from}: ${how} to edit it here`;
}

export interface OverrideButtonProps extends OverrideSubject {
  onUnlock: () => void;
  id?: string;
  disabled?: boolean;
  /** Keyboard key that does the same, shown in the title (e.g. "o"). */
  keyHint?: string;
  /** -1 keeps the button out of the Tab order (rows driven by a list cursor). */
  tabIndex?: number;
  /** Keep the focus where it is on mouse down (rows driven by a list cursor). */
  keepFocus?: boolean;
  class?: string;
  data?: Readonly<Record<string, string | undefined>>;
}

/** The `<Override in console>` button, drawn next to the SourceBadge while the value is locked. */
export function OverrideButton(props: OverrideButtonProps): JSX.Element {
  return (
    <button
      type="button"
      id={props.id}
      class={props.class ? `btn btn-dim ovr-unlock ${props.class}` : "btn btn-dim ovr-unlock"}
      data-override-unlock=""
      disabled={props.disabled}
      tabindex={props.tabIndex}
      title={overrideButtonTip(props)}
      onMouseDown={(e) => {
        if (props.keepFocus) e.preventDefault();
      }}
      onClick={(e) => {
        e.stopPropagation?.();
        props.onUnlock();
      }}
      {...props.data}
    >
      &lt;Override in console&gt;
    </button>
  );
}

export interface OverrideNoticeProps extends OverrideSubject {
  /** One more sentence after the warning (e.g. what a partial override keeps following). */
  note?: string;
  /** Locks again (and drops the edits of this value); omitted: no Cancel button. */
  onCancel?: () => void;
  /** Wrapper class (default "cl-warn"; settings rows use "set-help set-note-warn"). */
  class?: string;
  tabIndex?: number;
  keepFocus?: boolean;
  data?: Readonly<Record<string, string | undefined>>;
}

/** The warning shown while the fields are unlocked and the value still comes from the baseline. */
export function OverrideNotice(props: OverrideNoticeProps): JSX.Element {
  const scope = () => (props.scope ? ` to ${props.scope}` : "");
  return (
    <div class={props.class ?? "cl-warn"} role="note" data-override-notice="" {...props.data}>
      <Show
        when={props.inCluster}
        fallback={
          <>
            Web override: after Save, future changes to {props.localSource || "the config file"} will not apply{scope()} until you {props.localReset || "Reset to file"}.
          </>
        }
      >
        Console override{props.secretName ? ` (stored in Secret ${props.secretName})` : ""}: after Save, future <code>helm upgrade</code> changes to <code>{helmTarget(props)}</code> will not apply
        {scope()} until you Reset to Helm.
      </Show>
      <Show when={props.note}>{` ${props.note}`}</Show>
      <Show when={props.onCancel}>
        {" "}
        <button
          type="button"
          class="btn btn-dim ovr-cancel"
          data-override-cancel=""
          tabindex={props.tabIndex}
          title={props.inCluster ? "Keep the Helm value: lock the fields again and drop their edits" : "Keep the current value: lock the fields again and drop their edits"}
          onMouseDown={(e) => {
            if (props.keepFocus) e.preventDefault();
          }}
          onClick={(e) => {
            e.stopPropagation?.();
            props.onCancel!();
          }}
        >
          &lt;Cancel&gt;
        </button>
      </Show>
    </div>
  );
}
