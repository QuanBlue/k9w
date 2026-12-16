// The "Scheduled backups" and "Bucket backups" sections of Admin > Backup (docs/api.md, Appendix J):
// status rows, run now (n), refresh (r), navigable bucket backup rows (Enter restores), and the
// dialogs of a restore from one of them: the age key, then (in BackupSection) the preview and the
// typed confirmation, then BucketRestoreDialog. The key is sent for the preview and again for the
// restore; this page keeps it only while those dialogs are open.

import { createEffect, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ApiError, errorText, holdSessionLoss } from "../../api";
import { withStepUp } from "../../auth/stepup";
import { withBase } from "../../base";
import { Modal } from "../../components/Dialogs";
import { Banner } from "../../components/Frame";
import { Hints } from "../../components/MenuBox";
import { humanDuration } from "../../table/age";
import { formatLocaleDateTime } from "../../timezone";
import type { CustomRow, CustomSection } from "../SettingsView";
import {
  bucketFailure,
  bucketURL,
  identityKeys,
  identityText,
  keyName,
  partsText,
  previewBucket,
  refusalText,
  restoreBucket,
  sizeText,
  waitForServer,
  type BucketFailure,
  type BucketObject,
  type BucketPreviewAnswer,
  type BucketRestored,
  type BucketRun,
} from "./api";
import { restorable, type BucketModel, type RunView } from "./bucket";

/** Focuses el after the focus restore of a dialog this one replaces (a microtask of its cleanup). */
export function focusSoon(el: { focus(o?: FocusOptions): void } | undefined) {
  setTimeout(() => el?.focus({ preventScroll: true }), 0);
}

const when = (iso?: string) => (iso ? formatLocaleDateTime(iso) : "-");

/** "3h" for a time that is past, "in 5h" for one to come. */
export function relative(iso: string | undefined, now: number = Date.now()): string {
  const t = iso ? Date.parse(iso) : NaN;
  if (Number.isNaN(t)) return "";
  const s = Math.round((t - now) / 1000);
  return s >= 0 ? `in ${humanDuration(s)}` : `${humanDuration(-s)} ago`;
}

/** A public key, shortened to its start and end. */
export const shortKey = (k: string) => (k.length > 24 ? `${k.slice(0, 12)}…${k.slice(-6)}` : k);

const credentialsText = (c?: string) => (c === "files" ? "an access key from a mounted Secret" : c === "web identity" ? "a web identity token (IRSA)" : (c ?? "-"));

/** One line for a finished run. */
export function runText(r: BucketRun): string {
  const who = r.trigger === "manual" ? `run now${r.by ? ` on ${r.by}` : ""}` : `scheduled${r.by ? ` on ${r.by}` : ""}`;
  if (r.ok) return `${when(r.finished)}, ${who}: uploaded ${r.key ?? ""}${r.bytes ? ` (${sizeText(r.bytes)})` : ""}${r.deleted ? `, ${r.deleted} old removed` : ""}`;
  return `${when(r.finished)}, ${who}: failed: ${r.error ?? "unknown error"}`;
}

/** Rewrites server notices that point to Admin > Backup when already shown on this page. */
export function fitBackupMessage(msg: string): string {
  return msg
    .replace(/\bin Admin > Backup \(local mode\)/g, "in Object storage below (local mode)")
    .replace(/\bin Admin > Backup\b/g, "in Object storage below");
}

/** What the page says about its own manual run. */
export function RunNote(props: { run: RunView }): JSX.Element {
  const r = () => props.run;
  return (
    <div data-bucket-run={r().p}>
      {(() => {
        const v = r();
        switch (v.p) {
          case "starting":
            return <Banner level="info">Starting the backup…</Banner>;
          case "refused":
            return <Banner level="err">The backup did not start: {fitBackupMessage(v.message)}</Banner>;
          case "waiting":
            return <Banner level="info">Backup queued: it waits for this server's backup slot, then uploads. The status below follows it.</Banner>;
          case "running":
            return <Banner level="info">Backup running…</Banner>;
          case "finished":
            return <Banner level="info">The backup finished; see the list for its result.</Banner>;
          case "lost":
            return <Banner level="warn">No result yet: the backup may still be waiting or uploading. The status below keeps updating.</Banner>;
          case "done":
            return <Banner level={v.run.ok ? "info" : "err"}>{v.run.ok ? `Backup done: ${v.run.key ?? ""} (${sizeText(v.run.bytes ?? 0)}).` : `The backup failed: ${fitBackupMessage(v.run.error ?? "unknown error")}`}</Banner>;
        }
      })()}
    </div>
  );
}

/** Builds the SettingsView sections for scheduled object-storage backups and the backups in the bucket. */
export function bucketSections(opts: {
  m: BucketModel;
  now: number;
  locked?: boolean;
  inCluster?: boolean;
  onRun: () => void;
  onRefresh: () => void;
  onRestore: (o: BucketObject) => void;
  onConfigure?: () => void;
}): CustomSection[] {
  const { m, now, locked, inCluster } = opts;
  const st = m.status();
  const objName = (o: BucketObject) => (st?.prefix && o.key.startsWith(st.prefix) ? o.key.slice(st.prefix.length) : o.key);

  const statusRows: CustomRow[] = [];
  if (st && !st.enabled) {
    statusRows.push({
      id: "bk-bucket-off",
      name: "Scheduled backups",
      badge: <span class="set-src bk-src-off">off</span>,
      help: (
        <span data-bucket-off>
          Scheduled backups to object storage are <b>not configured</b>.{" "}
          <Show
            when={inCluster}
            fallback={
              <Show when={!locked} fallback={<>Only members of k9w:super-admin can set them.</>}>
                Press <b>c</b> to jump to Object storage below (endpoint, bucket, access key, the age public keys to encrypt to), test with <b>t</b>, and save with <b>s</b>. Flags and environment variables (<code>--backup-s3-bucket</code> and its companions) work too.
              </Show>
            }
          >
            Turn them on with <code>backup.objectStorage.enabled</code> in the Helm values (endpoint, bucket, the age public keys to encrypt to, and a credentials Secret or an IRSA role);{" "}
            <Show when={!locked}>
              <b>c</b> jumps to the settings and Helm values snippet below.
            </Show>
          </Show>{" "}
          <a href="https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#scheduled-backups-to-object-storage" target="_blank" rel="noreferrer">
            Object storage backup docs
          </a>
          <Show when={!locked && opts.onConfigure}>
            {" "}
            <button type="button" class="btn banner-jump" onClick={() => opts.onConfigure!()}>
              Configure Object storage
            </button>
          </Show>
        </span>
      ),
      actions: [
        { icon: "↻", label: "Refresh bucket status", title: "Read the status and the list again (r)", act: "refresh", onClick: opts.onRefresh },
      ],
      onActivate: !locked && opts.onConfigure ? opts.onConfigure : undefined,
    });
  } else if (st?.enabled) {
    statusRows.push(
      {
        id: "bk-bucket-state",
        name: "Scheduled backups",
        badge: <span class="set-src bk-src-on">on</span>,
        help: (
          <span data-bucket-storage>
            {st.endpoint} · bucket <b>{st.bucket}</b> · prefix <code>{st.prefix || "(none)"}</code>
          </span>
        ),
        meta: (
          <>
            credentials: {credentialsText(st.credentials)} · {st.conversations ? "with" : "without"} the stored AI conversations · encrypted to {st.recipients?.length ?? 0} age public key
            {st.recipients?.length === 1 ? "" : "s"}:{" "}
            <For each={st.recipients ?? []}>
              {(k, i) => (
                <>
                  {i() ? ", " : ""}
                  <code title={k}>{shortKey(k)}</code>
                </>
              )}
            </For>
          </>
        ),
        control: (
          <span class="set-value" data-bucket-state>
            on
            <Show when={st.running}>
              {(c) => (
                <>
                  {" "}
                  · <b>running</b> ({c().trigger === "manual" ? "run now" : "scheduled"}
                  {c().by ? `, on ${c().by}` : ""}, since {when(c().at)})
                </>
              )}
            </Show>
          </span>
        ),
        actions: [
          { icon: "▶", label: "Run backup now", title: "Make a backup now and upload it (n)", act: "run", disabled: m.busy(), onClick: opts.onRun },
          { icon: "↻", label: "Refresh bucket status", title: "Read the status and the list again (r)", act: "refresh", onClick: opts.onRefresh },
        ],
        onActivate: () => {
          if (!m.busy()) opts.onRun();
        },
      },
      {
        id: "bk-bucket-schedule",
        name: "Schedule & last run",
        help: (
          <span data-bucket-last classList={{ "bk-bad": st.last?.ok === false }}>
            {st.last ? runText(st.last) : "none yet"}
          </span>
        ),
        meta: (
          <Show when={st.lastOK && st.last?.id !== st.lastOK?.id}>
            <span data-bucket-lastok>last success: {runText(st.lastOK!)}</span>
          </Show>
        ),
        note: (
          <Show when={st.lastOK?.pruneError}>
            <span class="set-problem" role="alert">
              old backups were not removed: {st.lastOK!.pruneError}
            </span>
          </Show>
        ),
        control: (
          <span class="set-value" data-bucket-schedule>
            <code>{st.schedule}</code> UTC · next {when(st.nextRun)} ({relative(st.nextRun, now)}) · keeps the newest {st.keep}
          </span>
        ),
      },
    );
  }

  const sections: CustomSection[] = [
    {
      id: "scheduled-backups",
      title: "Scheduled backups",
      data: { "data-bucket": "" },
      before: (
        <>
          <Show when={m.error()}>
            <Banner level="err">{fitBackupMessage(m.error())}</Banner>
          </Show>
          <Show when={!st && !m.error()}>
            <Banner level="info">Loading…</Banner>
          </Show>
          <Show when={st?.enabled && st.warning}>
            <Banner level="warn">
              <span data-bucket-warning>{fitBackupMessage(st!.warning!)}</span>
            </Banner>
          </Show>
          <Show when={st?.enabled && m.run()}>{(r) => <RunNote run={r()} />}</Show>
        </>
      ),
      rows: statusRows,
    },
  ];

  if (st?.enabled) {
    const objs = m.objects();
    const objRows: CustomRow[] = objs.map((o, idx) => {
      const canRestore = !locked && restorable(o);
      return {
        id: `bk-obj-${idx}`,
        name: objName(o),
        badge: (
          <>
            <span class="set-src">{o.kind}</span>
            <Show when={o.version}>
              <span class="set-src">{o.version}</span>
            </Show>
          </>
        ),
        meta: `${when(o.lastModified)} (${relative(o.lastModified, now)}) · ${sizeText(o.size)}`,
        data: { "data-key": o.key, "data-kind": o.kind, "data-bucket-obj": "" },
        actions: [
          {
            icon: "↑",
            label: `Restore ${objName(o)}`,
            title: locked ? "Only members of k9w:super-admin can restore a backup." : restorable(o) ? "Restore from this backup (Enter)" : "Not a .k9wb backup file",
            act: "restore",
            disabled: !canRestore,
            onClick: () => opts.onRestore(o),
          },
        ],
        onActivate: () => opts.onRestore(o),
      };
    });
    sections.push({
      id: "bucket-backups",
      title: "Backups in bucket",
      data: { "data-bucket-objects": "" },
      before: (
        <Show when={m.listError()}>
          <Banner level="err">{m.listError()}</Banner>
        </Show>
      ),
      rows: objRows,
      after: (
        <Show when={!objs.length && !m.listError() && !m.loading()}>
          <p class="bk-note bk-empty-indent" data-bucket-empty>
            No backup in {bucketURL(st)} yet: <b>n</b> makes one now, else the next one is made {when(st.nextRun)}.
          </p>
        </Show>
      ),
    });
  }

  return sections;
}

// ---- the restore from the bucket ----

/** The error text of the key dialog. */
const identityError = (e: unknown) => refusalText(e, errorText(e));

/** A refusal to wait out: the next try may go through (another backup step runs, or the limit of 5 previews a minute). */
const transient = (e: unknown) => e instanceof ApiError && e.status === 429;

/** Asks the age key of the backup, and has the server check the object with it (the preview). */
export function IdentityDialog(props: { obj: BucketObject; onCancel: () => void; onPreview: (a: BucketPreviewAnswer, identity: string) => void }): JSX.Element {
  let input!: HTMLTextAreaElement;
  const [err, setErr] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  let alive = true;
  onMount(() => focusSoon(input));
  onCleanup(() => {
    alive = false;
    if (input) input.value = "";
  });
  // While the server downloads and checks the object the dialog stays: closing it would not stop the check.
  const cancel = () => (busy() ? setErr("the backup is being downloaded and checked; wait for the preview, then cancel it there") : props.onCancel());
  async function submit(e: Event) {
    e.preventDefault();
    if (busy()) return;
    const keys = identityKeys(input.value);
    if (!keys.length) {
      setErr("no age secret key found: paste the AGE-SECRET-KEY-1… line, or the whole identity file");
      return input.focus();
    }
    const identity = identityText(keys);
    setBusy(true);
    setErr("");
    try {
      const a = await withStepUp(() => previewBucket(props.obj.key, identity));
      if (!alive) return;
      input.value = "";
      props.onPreview(a, identity);
    } catch (e2) {
      setErr(identityError(e2));
      if (!transient(e2)) input.value = "";
      input.focus();
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal title="Restore from the bucket" onCancel={cancel} foot={<Hints items={[["tab", "next"], ["enter", "check"], ["esc", "cancel"]]} />}>
      <form class="auth-form acct-form bk-form" onSubmit={submit}>
        <p class="bk-note" data-bucket-pick>
          <b>{keyName(props.obj.key)}</b> · {sizeText(props.obj.size)} · {when(props.obj.lastModified)}
          {props.obj.version ? ` · k9w ${props.obj.version}` : ""}
        </p>
        <label for="bk-identity">Age secret key of the backup</label>
        {/* A masked textarea, not a password input: a browser offers to save a password field in a form, and this key opens every backup. */}
        <textarea
          ref={input}
          id="bk-identity"
          class="bk-secret"
          rows={3}
          autocomplete="off"
          spellcheck={false}
          autocapitalize="off"
          data-1p-ignore
          data-lpignore="true"
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey && !e.ctrlKey && !e.metaKey && !e.altKey) void submit(e);
          }}
        />
        <p class="acct-hint">
          The key that goes with one of the public keys the backups are encrypted to: the <code>AGE-SECRET-KEY-1…</code> line, or paste the whole identity file. The server downloads the backup from the bucket, decrypts it with the key and shows what a restore would change; nothing is written yet. The key is used for this check and for the restore, never stored or logged; this page forgets it when
          the dialogs close.
        </p>
        <div class="auth-err" role="alert">
          {err()}
        </div>
        <div class="row">
          <button type="submit" class="btn" disabled={busy()}>
            &lt;{busy() ? "Checking…" : "Check"}&gt;
          </button>
          <button type="button" class="btn btn-dim" disabled={busy()} onClick={cancel}>
            &lt;Cancel&gt;
          </button>
        </div>
      </form>
    </Modal>
  );
}

type Phase = { p: "running" } | { p: "refused"; message: string; retry: boolean } | { p: "done"; r: BucketRestored } | { p: "failed"; f: BucketFailure } | { p: "unknown" };

/** The answer was lost on the way (no connection, a proxy that gave up): the restore may have run. */
const lost = (e: unknown) => e instanceof ApiError && (e.status === 0 || e.status === 504 || (e.status === 502 && e.code === "502"));

/** Runs the restore from the bucket and shows its result. As with a restore of a file, the end of the
 * session (everyone is signed out) is held until the admin leaves: the result is on this page. */
export function BucketRestoreDialog(props: { objKey: string; identity: string; token: string; sha256: string; word: string; onClose: () => void }): JSX.Element {
  const [phase, setPhase] = createSignal<Phase>({ p: "running" });
  const [ready, setReady] = createSignal(false);
  const [note, setNote] = createSignal("");
  const release = holdSessionLoss();
  let alive = true;
  const unloadGuard = (e: BeforeUnloadEvent) => {
    e.preventDefault();
    e.returnValue = true;
  };
  const guard = (on: boolean) => {
    if (typeof window === "undefined" || !window.addEventListener) return;
    if (on) window.addEventListener("beforeunload", unloadGuard);
    else window.removeEventListener("beforeunload", unloadGuard);
  };
  onCleanup(() => {
    alive = false;
    guard(false);
    release();
  });
  let main: HTMLButtonElement | undefined;

  async function start() {
    setPhase({ p: "running" });
    setNote("");
    guard(true);
    try {
      const r = await withStepUp(() => restoreBucket(props.objKey, props.identity, props.token, props.sha256, props.word));
      guard(false);
      if (!alive) return;
      setPhase({ p: "done", r });
      void waitForServer(() => alive).then(() => alive && setReady(true));
    } catch (e) {
      guard(false);
      if (!alive) return;
      const f = bucketFailure(e);
      if (f) return setPhase({ p: "failed", f });
      if (lost(e)) return setPhase({ p: "unknown" });
      setPhase({ p: "refused", message: refusalText(e, errorText(e)), retry: transient(e) || (e instanceof ApiError && e.code === "stepup_required") });
    }
  }
  onMount(() => void start());

  // The result's main button takes the focus, again when it is enabled (the server is back).
  createEffect(() => {
    ready();
    if (phase().p !== "running") focusSoon(main);
  });

  const signedOut = () => {
    const p = phase();
    return p.p === "done" || p.p === "unknown" || (p.p === "failed" && p.f.written.length > 0);
  };
  function signIn() {
    release();
    window.location.replace(withBase("/"));
  }
  const cancel = () => {
    if (phase().p === "running") return setNote("the restore is running; its result shows here");
    if (signedOut()) return signIn();
    props.onClose();
  };

  return (
    <Modal title="Restore from the bucket" onCancel={cancel} danger={phase().p !== "done"} foot={<Hints items={[["←/→", "move"], ["enter", "choose"]]} />}>
      <div class="bk-body" data-restore-phase={phase().p}>
        {(() => {
          const p = phase();
          switch (p.p) {
            case "running":
              return (
                <p role="status">
                  Restoring: the server downloads the backup again, locks the state, uploads the safety backup to the bucket, then writes every part. About 15 seconds; do not close this page.
                </p>
              );
            case "refused":
              return (
                <>
                  <p class="bk-bad" role="alert">
                    The restore did not start: {p.message}
                  </p>
                  <p>Nothing was written.</p>
                  <div class="row">
                    <Show when={p.retry}>
                      <button ref={(el) => (main = el)} type="button" class="btn" onClick={() => void start()}>
                        &lt;Try again&gt;
                      </button>
                    </Show>
                    <button ref={(el) => void (p.retry || (main = el))} type="button" class={p.retry ? "btn btn-dim" : "btn"} onClick={() => props.onClose()}>
                      &lt;Close&gt;
                    </button>
                  </div>
                </>
              );
            case "unknown":
              return (
                <>
                  <p class="bk-bad" role="alert">
                    The connection ended before the result came: the restore may have finished or stopped part way. A restore that has started runs to its end. Sign in again and look at the audit log (backup_restore) and at the safety backups in the bucket.
                  </p>
                  <div class="row">
                    <button ref={main} type="button" class="btn" onClick={signIn} data-signin>
                      &lt;Sign in&gt;
                    </button>
                  </div>
                </>
              );
            case "failed":
              return <Failed f={p.f} main={(el) => (main = el)} onClose={props.onClose} signIn={signIn} />;
            case "done":
              return (
                <>
                  <p role="status">
                    <b>Restored</b>: {partsText(p.r.written)}.
                  </p>
                  <Show when={p.r.skipped?.length}>
                    <ul class="bk-list">
                      <For each={p.r.skipped}>{(s) => <li>not restored: {s}</li>}</For>
                    </ul>
                  </Show>
                  <Show when={!p.r.lockReleased}>
                    <p>
                      The lock could not be removed; it expires within 10 minutes (<code>k9w restore --unlock</code> removes it now).
                    </p>
                  </Show>
                  <p>
                    <b>Everyone is signed out</b>, you too: sign in again with an account of the backup.
                  </p>
                  <Safety safety={p.r.safety} sha={p.r.safetySHA256} note={p.r.safetyNote} />
                  <div class="row">
                    <button ref={main} type="button" class="btn" onClick={signIn} disabled={!ready()} data-signin>
                      &lt;{ready() ? "Sign in" : "Waiting for the server…"}&gt;
                    </button>
                  </div>
                </>
              );
          }
        })()}
        <Show when={phase().p === "running" && note()}>
          <p class="acct-hint">{note()}</p>
        </Show>
      </div>
    </Modal>
  );
}

function Safety(props: { safety?: string; sha?: string; note?: string }): JSX.Element {
  return (
    <Show when={props.safety}>
      <p class="bk-note">
        Safety backup of the state before the restore: <b data-safety-file>{keyName(props.safety!)}</b> in the bucket (<span class="bk-mono">{props.safety}</span>), encrypted to the key that opened the backup and the configured recipients. Delete it once the restore is confirmed good.
      </p>
      <Show when={props.sha}>
        <p class="bk-note bk-mono">sha256 {props.sha}</p>
      </Show>
      <Show when={props.note}>
        <p class="acct-hint" data-safety-note>
          {props.note}
        </p>
      </Show>
    </Show>
  );
}

function Failed(props: { f: BucketFailure; main: (el: HTMLButtonElement) => void; onClose: () => void; signIn: () => void }): JSX.Element {
  const f = () => props.f;
  const wrote = () => f().written.length > 0;
  return (
    <>
      <div role="alert">
        <p class="bk-bad">
          The restore failed{f().part ? ` writing ${f().part}` : ""}: {f().message}
        </p>
        <Show when={wrote()} fallback={<p>Nothing was written; the state is as it was{f().lockReleased ? "" : " (the lock expires within 10 minutes)"}.</p>}>
          <p>
            <b>Written: {partsText(f().written)}.</b> The state is mixed and the lock stays until it expires (10 minutes), so the servers keep answering "restore in progress".
          </p>
          <Show when={f().safety}>
            <p>
              Roll back with the safety backup and the key that opened the backup (or a configured one): <code>k9w restore --from {f().safety} --identity FILE</code>, then <code>k9w restore --unlock</code> if the lock is still held.
            </p>
          </Show>
        </Show>
      </div>
      <Safety safety={f().safety} sha={f().safetySHA256} note={f().safetyNote} />
      <div class="row">
        <Show
          when={wrote()}
          fallback={
            <button ref={props.main} type="button" class="btn" onClick={() => props.onClose()}>
              &lt;Close&gt;
            </button>
          }
        >
          <button ref={props.main} type="button" class="btn" onClick={props.signIn} data-signin>
            &lt;Sign in&gt;
          </button>
        </Show>
      </div>
    </>
  );
}
