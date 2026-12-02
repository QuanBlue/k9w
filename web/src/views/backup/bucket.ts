// The state of the "Object storage" panel of the Backup section: the bucket's status, the list of
// its backups with a cursor, and the manual run that is being watched. No view code: the section
// and the panel use it; tests drive it with fake timers.

import { batch, createSignal } from "solid-js";
import { errorText } from "../../api";
import { withStepUp } from "../../auth/stepup";
import { getBucketObjects, getBucketStatus, refusalText, runBucketBackup, runProgress, type BucketObject, type BucketRun, type BucketStatus } from "./api";

/** How often the status is read while the page is idle, and while a run is going on. */
export const IDLE_MS = 30_000;
export const BUSY_MS = 2_000;
/** A manual run waits up to 10 minutes for the server's backup slot (docs/api.md J.3), then runs. */
export const RUN_GIVE_UP_MS = 12 * 60_000;

/** The manual run of this page: asked, then queued or uploading, then done. */
export type RunView =
  | { p: "starting" }
  | { p: "refused"; message: string }
  | { p: "waiting" | "running"; id: string; since: number; started: string }
  | { p: "done"; run: BucketRun }
  /** Another run finished after this one was accepted and this one is not running: it ended, its own result was overwritten. */
  | { p: "finished"; id: string }
  /** The result never showed in the status: the run may still be going, the status keeps updating. */
  | { p: "lost"; id: string; started: string };

/** A restore needs an object that is a backup file. */
export const restorable = (o: BucketObject | undefined): o is BucketObject => !!o && o.key.endsWith(".k9wb");

export interface BucketModel {
  status(): BucketStatus | null;
  /** Why the status cannot be read (the rest of the section still works). */
  error(): string;
  objects(): BucketObject[];
  /** Why the list cannot be read. */
  listError(): string;
  loading(): boolean;
  cursor(): number;
  selected(): BucketObject | undefined;
  run(): RunView | null;
  /** A run goes on: the manual one of this page, or one the status shows. */
  busy(): boolean;
  load(background?: boolean): Promise<void>;
  runNow(): Promise<void>;
  move(delta: number): void;
  moveTo(i: number): void;
  setCursor(i: number): void;
  /** No reads while a dialog is open (a restore signs everyone out: nothing to read after it). */
  pause(on: boolean): void;
  dispose(): void;
}

export function createBucketModel(now: () => number = Date.now): BucketModel {
  const [status, setStatus] = createSignal<BucketStatus | null>(null);
  const [error, setError] = createSignal("");
  const [objects, setObjects] = createSignal<BucketObject[]>([]);
  const [listError, setListError] = createSignal("");
  const [loading, setLoading] = createSignal(true);
  const [cursor, setCur] = createSignal(0);
  const [run, setRun] = createSignal<RunView | null>(null);
  let timer: ReturnType<typeof setTimeout> | undefined;
  let alive = true;
  let paused = false;
  let latest = 0;
  let latestList = 0;
  /** The run whose result the list was last read for. */
  let listedFor = "";

  const selected = () => objects()[cursor()];
  const busy = () => {
    const r = run();
    return r?.p === "starting" || r?.p === "waiting" || r?.p === "running" || !!status()?.running;
  };

  function schedule() {
    clearTimeout(timer);
    if (!alive || paused) return;
    timer = setTimeout(() => void load(true), busy() ? BUSY_MS : IDLE_MS);
  }

  async function readObjects(background: boolean) {
    const mine = ++latestList;
    try {
      const l = await getBucketObjects({ background });
      // A slow read must not replace the answer of a newer one (a refresh asked for meanwhile).
      if (!alive || mine !== latestList) return;
      const keep = selected()?.key;
      batch(() => {
        setObjects(l.objects);
        setListError("");
        const i = keep ? l.objects.findIndex((o) => o.key === keep) : -1;
        setCur(i >= 0 ? i : Math.min(cursor(), Math.max(0, l.objects.length - 1)));
      });
    } catch (e) {
      if (alive && mine === latestList) setListError(errorText(e));
    }
  }

  /** Where the manual run is, from a status that was just read. */
  function follow(st: BucketStatus) {
    const r = run();
    if (!r || (r.p !== "waiting" && r.p !== "running" && r.p !== "lost")) return;
    const { id, started } = r;
    switch (runProgress(st, id)) {
      case "ok":
      case "failed":
        setRun({ p: "done", run: st.last! });
        break;
      case "running":
        if (r.p !== "running") setRun({ p: "running", id, since: r.p === "waiting" ? r.since : now(), started });
        break;
      default:
        // No claim of this run and no result of it, but a later run has finished: this one is over
        // (another run's result replaced its own between two reads).
        if (!st.running && st.last && Date.parse(st.last.finished) > Date.parse(started)) setRun({ p: "finished", id });
        else if (r.p === "waiting" && now() - r.since > RUN_GIVE_UP_MS) setRun({ p: "lost", id, started });
    }
  }

  async function load(background = false): Promise<void> {
    if (!alive) return;
    const mine = ++latest;
    let st: BucketStatus;
    try {
      st = await getBucketStatus({ background });
    } catch (e) {
      if (!alive || mine !== latest) return;
      batch(() => {
        setError(errorText(e));
        setLoading(false);
      });
      return schedule();
    }
    if (!alive || mine !== latest) return;
    batch(() => {
      setStatus(st);
      setError("");
      setLoading(false);
      if (!st.enabled) {
        setObjects([]);
        setListError("");
      }
      follow(st);
    });
    // The list is read the first time, on a refresh asked for, and when a run ended.
    const done = st.last?.id ?? "";
    if (st.enabled && (!background || done !== listedFor)) {
      listedFor = done;
      await readObjects(background);
    }
    schedule();
  }

  async function runNow(): Promise<void> {
    if (!status()?.enabled || busy()) return;
    setRun({ p: "starting" });
    try {
      const r = await withStepUp(runBucketBackup);
      if (!alive) return;
      setRun({ p: "waiting", id: r.id, since: now(), started: r.started });
    } catch (e) {
      if (!alive) return;
      setRun({ p: "refused", message: refusalText(e, errorText(e)) });
      return;
    }
    await load(true);
  }

  function moveTo(i: number) {
    const n = objects().length;
    if (n) setCur(Math.max(0, Math.min(n - 1, i)));
  }

  return {
    status,
    error,
    objects,
    listError,
    loading,
    cursor,
    selected,
    run,
    busy,
    load,
    runNow,
    move: (d) => moveTo(cursor() + d),
    moveTo,
    setCursor: moveTo,
    pause(on) {
      paused = on;
      if (on) clearTimeout(timer);
      else schedule();
    },
    dispose() {
      alive = false;
      clearTimeout(timer);
    },
  };
}
