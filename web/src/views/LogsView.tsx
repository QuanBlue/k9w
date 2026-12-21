// Logs view. A hand-written virtualized list instead of xterm.js: logs are
// plain lines, so a ring buffer + a window of DOM rows is lighter (no 90 KB
// chunk), filterable, and renders once per animation frame however fast
// lines arrive.

import { batch, createEffect, createMemo, createSignal, For, on, onCleanup, onMount, Show, type JSX, lazy, Suspense } from "solid-js";
import { errorText, getObjectJson, objectPath } from "../api";
import { classifyApiError, classifyWsError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { EdgeCues } from "../components/EdgeCues";
import { Banner, Frame } from "../components/Frame";
import { StaleBanner, ViewProblem, ViewWaiting } from "../components/ViewStatus";
import { streamErrorText } from "../ws/errors";
import { Picker, type PickItem } from "../components/Picker";
import "./terminals.css";
import { containerRefs, type PodLike } from "../containers";
import { filterError, highlightSpans, parseFilter, spanRuns } from "../filter";
import { withRetryCtx, type Binding, type Action, type KeyCtx } from "../keys";
import { downloadText, EXPORT_MAX_BYTES, fetchWholeLog, type ExportWindow } from "../logs/export";
import { headRoom, linesText, markLine, PRESETS, ruleLabel, rangeOf, saveName } from "../logs/actions";
import { LogBuffer, type LogLine } from "../logs/buffer";
import type { FeedSink, LogFeed } from "../logs/feed";
import { ALL_CONTAINERS, formatRoute, type Route } from "../router";
import { ROW_H } from "../table/model";
import { cuesFor, sameCues } from "../text/edges";
import { visible } from "../text/visible";
import { readWrap, writeWrap } from "../text/wrap";
import { onPrefsApplied } from "../prefsBus";
import type { LogsMsg } from "../ws/protocol";
import type { StreamHandle } from "../ws/client";
import { formatLogTimestamp, isUtcOverride, timezoneBadgeLabel, toggleUtcOverride } from "../timezone";
import { useSlowWait } from "../viewLoad";
import { useEnv, wireNs } from "./env";
import { count } from "../count";

// Loaded on first use: the form stays out of the initial bundle.
const LogExportForm = lazy(() => import("./LogRange").then((m) => ({ default: m.LogExportForm })));

/** k9s keeps 5,000 lines by default; so do we. */
export const LOG_CAP = 5000;
const OVERSCAN = 15;
const LH = ROW_H;

/** The range presets in the header, where k9s shows the namespace keys. */
const RANGE_HINTS = PRESETS.map((p, i) => ({ key: String(i), label: p.label, num: true, press: String(i) }));

type Phase = "resolving" | "pick" | "streaming" | "ended";

/** source: the aggregated logs of several pods, instead of the container the route names. */
export function LogsView(props: { route: Route; source?: LogFeed }): JSX.Element {
  const env = useEnv();
  const source = props.source;
  const [prefix, setPrefix] = createSignal(true);
  let el!: HTMLDivElement;
  let probe!: HTMLSpanElement;
  let winEl!: HTMLDivElement;
  // Widest line rendered so far: the body keeps that width, so the sideways range does
  // not shrink as lines leave the window.
  const [maxW, setMaxW] = createSignal(0);
  const buf = new LogBuffer(LOG_CAP);
  const [ver, setVer] = createSignal(0);
  const [phase, setPhase] = createSignal<Phase>("resolving");
  const [items, setItems] = createSignal<PickItem[]>([]);
  const [container, setContainer] = createSignal(props.route.container ?? "");
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const [retrySeq, setRetrySeq] = createSignal(0);
  const wait = useSlowWait(() => phase() === "resolving");
  const [autoscroll, setAutoscroll] = createSignal(true);
  const [pending, setPending] = createSignal(0);
  const [showTs, setShowTs] = createSignal(false);
  const [wrap, setWrap] = createSignal(readWrap());
  onCleanup(
    onPrefsApplied(() => {
      setWrap(readWrap());
      schedule();
    }),
  );
  const [preset, setPreset] = createSignal(0);
  const [colLock, setColLock] = createSignal(false);
  const [full, setFull] = createSignal(false);
  const [cut, setCut] = createSignal(false);
  const [filter, setFilterSig] = createSignal("");
  /** The filter whose matches are marked in the lines in view (none for an inverted filter). */
  const markFilter = createMemo(() => parseFilter(filter()));
  const lineText = (text: string | undefined) => {
    if (!text) return text;
    const f = markFilter();
    if (!f) return text;
    const spans = highlightSpans(text, f);
    return spans.length === 0 ? text : spanRuns(text, spans).map((r) => (r.hit ? <mark class="fh">{r.text}</mark> : r.text));
  };
  const [cpl, setCpl] = createSignal(200);
  const [hs, setHs] = createSignal({ left: 0, width: 0 }, { equals: (a, b) => a.left === b.left && a.width === b.width });
  const [cw, setCw] = createSignal(7.8);
  const [vp, setVp] = createSignal({ top: 0, height: 0 }, { equals: (a, b) => a.top === b.top && a.height === b.height });

  const ns = () => wireNs(props.route.ns);
  const pod = () => props.route.name!;
  const previous = () => !!props.route.previous;
  let handle: StreamHandle | undefined;
  let lastLineAt = 0;
  let raf = 0;
  let progTop = -1;
  let lastRev = -1;
  let lastWrap = wrap();
  let lastShowTs = false;

  function setFollow(on: boolean) {
    setAutoscroll(on);
    if (!on) {
      buf.setHold(true);
    } else {
      const flushed = buf.setHold(false);
      setPending(0);
      if (flushed > 0) schedule();
    }
  }

  /** Characters a line takes with what is shown before its text. */
  const displayTs = (raw: string) => (raw ? formatLogTimestamp(raw) : "");
  const lineChars = (l: Pick<LogLine, "ts" | "text" | "tag">, ts: boolean, tag: boolean) =>
    (tag && l.tag ? l.tag.text.length + 1 : 0) + (ts && l.ts ? displayTs(l.ts).length + 1 : 0) + visible(l.text).length;

  // ---- layout (heights per line in wrap mode) and the visible window ----
  const layout = createMemo(() => {
    ver();
    const n = buf.length;
    if (!wrap()) return { n, total: n * LH, prefix: null as Int32Array | null };
    const ts = showTs();
    const tag = prefix();
    const per = Math.max(20, cpl());
    const sums = new Int32Array(n + 1);
    for (let i = 0; i < n; i++) {
      sums[i + 1] = sums[i]! + Math.max(1, Math.ceil(lineChars(buf.at(i)!, ts, tag) / per));
    }
    return { n, total: sums[n]! * LH, prefix: sums };
  });

  const win = createMemo(() => {
    const L = layout();
    const { top, height } = vp();
    let first: number;
    let last: number;
    if (!L.prefix) {
      first = Math.max(0, Math.floor(top / LH) - OVERSCAN);
      last = Math.min(L.n, Math.ceil((top + height) / LH) + OVERSCAN);
    } else {
      const p = L.prefix;
      const find = (px: number) => {
        let lo = 0;
        let hi = L.n;
        while (lo < hi) {
          const mid = (lo + hi) >>> 1;
          if (p[mid + 1]! * LH <= px) lo = mid + 1;
          else hi = mid;
        }
        return lo;
      };
      first = Math.max(0, find(top) - OVERSCAN);
      last = Math.min(L.n, find(top + height) + 1 + OVERSCAN);
    }
    const seqs: number[] = [];
    const info = new Map<number, { rows: number; ts: string; text: string; info: boolean; tag: LogLine["tag"] }>();
    for (let i = first; i < last; i++) {
      const l = buf.at(i);
      if (!l) break;
      seqs.push(l.seq);
      info.set(l.seq, { rows: L.prefix ? L.prefix[i + 1]! - L.prefix[i]! : 1, ts: l.ts, text: visible(l.text), info: !!l.info, tag: l.tag });
    }
    return { top: (L.prefix ? L.prefix[first]! : first) * LH, seqs, info };
  });

  // « / » on the lines cut at the left or right edge (wrap off).
  const cues = createMemo(
    () => {
      if (wrap()) return [];
      const w = win();
      const ts = showTs();
      const tag = prefix();
      const boxes = w.seqs.map((seq, k) => ({ top: w.top + k * LH, height: LH, chars: lineChars(w.info.get(seq)!, ts, tag) }));
      const h = hs();
      return cuesFor(boxes, { top: vp().top, height: vp().height, left: h.left, width: h.width, cw: cw() });
    },
    [],
    { equals: sameCues },
  );

  function topOfIndex(i: number): number {
    const L = layout();
    return (L.prefix ? L.prefix[i]! : i) * LH;
  }

  function setScroll(top: number) {
    const t = Math.max(0, Math.round(top));
    progTop = t;
    el.scrollTop = t;
    setVp({ top: el.scrollTop, height: el.clientHeight });
  }

  /** Runs once per animation frame while lines arrive. */
  function frame() {
    raf = 0;
    setPending(buf.pendingTotal);
    if (!autoscroll() && !source && buf.revision === lastRev && lastWrap === wrap() && lastShowTs === showTs()) {
      return;
    }
    lastRev = buf.revision;
    lastWrap = wrap();
    lastShowTs = showTs();
    let anchor: { seq: number; delta: number } | null = null;
    if (!autoscroll()) {
      const w = win();
      const top = el.scrollTop;
      let y = w.top;
      for (const s of w.seqs) {
        const h = (w.info.get(s)?.rows ?? 1) * LH;
        if (y + h > top) {
          anchor = { seq: s, delta: top - y };
          break;
        }
        y += h;
      }
    }
    batch(() => {
      setVer((v) => v + 1);
      if (autoscroll()) {
        const total = layout().total;
        setVp({ top: Math.max(0, total - el.clientHeight), height: el.clientHeight });
      } else if (anchor) {
        const idx = buf.indexOfSeq(anchor.seq);
        if (idx >= 0) setVp({ top: Math.max(0, topOfIndex(idx) + anchor.delta), height: el.clientHeight });
      }
    });
    if (autoscroll() && !colLock() && el.scrollLeft !== 0) el.scrollLeft = 0;
    const want = vp().top;
    if (Math.abs(el.scrollTop - want) > 1) {
      progTop = want;
      el.scrollTop = want;
    }
    setHs({ left: el.scrollLeft, width: el.clientWidth });
    if (!wrap() && winEl && winEl.scrollWidth > maxW()) setMaxW(winEl.scrollWidth);
  }
  function schedule() {
    if (!raf) raf = requestAnimationFrame(frame);
  }
  onCleanup(() => cancelAnimationFrame(raf));

  function onWheel(e: WheelEvent) {
    if (wrap()) return;
    const dx = e.shiftKey && !e.deltaX ? e.deltaY : e.deltaX;
    if (!dx || (!e.shiftKey && Math.abs(e.deltaX) <= Math.abs(e.deltaY))) return;
    e.preventDefault();
    el.scrollLeft += dx;
    setHs({ left: el.scrollLeft, width: el.clientWidth });
  }

  function onScroll() {
    setHs({ left: el.scrollLeft, width: el.clientWidth });
    const top = el.scrollTop;
    if (progTop >= 0 && Math.abs(top - progTop) <= 1) {
      progTop = -1;
      return;
    }
    progTop = -1;
    const atBottom = top + el.clientHeight >= el.scrollHeight - LH;
    if (!atBottom && autoscroll()) setFollow(false);
    setVp({ top, height: el.clientHeight });
  }

  function measure() {
    const cw = probe.getBoundingClientRect().width / 50 || 7.8;
    setCw(cw);
    setCpl(Math.max(20, Math.floor((el.clientWidth - 16) / cw)));
    setVp({ top: el.scrollTop, height: el.clientHeight });
    setHs({ left: el.scrollLeft, width: el.clientWidth });
    schedule();
  }
  onMount(() => {
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    measure();
    onCleanup(() => ro.disconnect());
  });

  // ---- stream ----
  function baseMsg(): Omit<LogsMsg, "id"> {
    const m: Omit<LogsMsg, "id"> = {
      op: "logs",
      ns: ns(),
      pod: pod(),
      container: container(),
      follow: !previous(),
      previous: previous(),
      timestamps: true,
      ...rangeOf(PRESETS[preset()]!),
    };
    return m;
  }

  const sink: FeedSink = {
    buf,
    draw: () => schedule(),
    cut() {
      setCut(true);
      setPhase("ended");
    },
    error: (m) => env.flash(`logs: ${m}`, "err"),
  };
  /** What the feed says about itself, read again with every drawn frame. */
  const feed = createMemo(() => {
    ver();
    return source?.info();
  });

  function start() {
    handle?.close();
    buf.clear();
    setPending(0);
    setProblem(null);
    setCut(false);
    setPhase("streaming");
    if (source) {
      source.start(PRESETS[preset()]!, sink);
      schedule();
      return;
    }
    const head = !!PRESETS[preset()]!.head;
    let taken = 0;
    lastLineAt = Date.now();
    handle = env.ws.openStream(baseMsg(), {
      onFrame(f) {
        if (f.t === "log") {
          setProblem(null);
          lastLineAt = Date.now();
          if (!head) buf.push(f.lines);
          else {
            // head: the first LOG_CAP lines only, then the stream stops and says so.
            const n = headRoom(taken, LOG_CAP - 1, f.lines.length);
            buf.push(n < f.lines.length ? f.lines.slice(0, n) : f.lines);
            taken += n;
            if (n < f.lines.length) {
              handle?.close();
              buf.mark(`── head: first ${count(taken, "line")} shown, the rest is cut (press 0 to tail) ──`);
              setCut(true);
              setPhase("ended");
            }
          }
        } else if (f.t === "end") {
          buf.mark(previous() ? "── end of previous logs ──" : "── stream ended ──");
          setPhase("ended");
        } else if (f.t === "err") {
          const wsProb =
            f.reason === "disconnected"
              ? ({ kind: "unavailable", title: "connection lost" } as ViewProblemInfo)
              : classifyWsError(f);
          const msg = wsProb.kind === "timeout" || wsProb.kind === "unavailable" ? wsProb.title : streamErrorText(f.code, f.message);
          buf.mark(`── stream ended: ${msg} ──`);
          setProblem(wsProb.kind === "timeout" || wsProb.kind === "unavailable" ? wsProb : { kind: "error", title: msg });
          setPhase("ended");
          env.flash(`logs: ${msg}`, "err");
        }
        schedule();
      },
      onReconnect() {
        if (previous() || head) return null;
        buf.mark("── reconnected: lines written while offline may be repeated or missing ──");
        schedule();
        const since = Math.max(1, Math.ceil((Date.now() - lastLineAt) / 1000) + 1);
        const m = baseMsg();
        delete m.tailLines;
        m.sinceSeconds = since;
        return { ...m, id: "" };
      },
    });
    schedule();
  }
  onCleanup(() => handle?.close());

  function retry() {
    if (source || container()) start();
    else setRetrySeq((n) => n + 1);
  }

  createEffect(
    on(
      () => [formatRoute(props.route), retrySeq()] as const,
      () => {
        let alive = true;
        const ctrl = new AbortController();
        onCleanup(() => {
          alive = false;
          ctrl.abort();
        });
        setProblem(null);
        setContainer(props.route.container ?? "");
        if (source || props.route.container) {
          start();
          return;
        }
        setPhase("resolving");
        getObjectJson<PodLike>(objectPath({ group: "", version: "v1", resource: "pods" }, ns(), pod()), { signal: ctrl.signal })
          .then(({ object }) => {
            if (!alive) return;
            const refs = containerRefs(object);
            if (refs.length <= 1) {
              setContainer(refs[0]?.name ?? "");
              start();
              return;
            }
            const items: PickItem[] = refs.map((r) => ({ value: r.name, label: r.name, note: r.init ? "(init)" : r.ephemeral ? "(ephemeral)" : undefined }));
            // Last, so the numbers and Enter of the containers stay. Previous logs are one container's.
            if (!previous()) items.push({ value: ALL_CONTAINERS, label: "all containers", note: "(L)" });
            setItems(items);
            setPhase("pick");
          })
          .catch((e) => {
            if (!alive || isAbortError(e)) return;
            const p = classifyApiError(e);
            setProblem(p);
            setPhase("ended");
            env.flash(p.title, "err");
          });
      },
    ),
  );

  function scrollBy(d: number) {
    if (d < 0 && autoscroll()) setFollow(false);
    setScroll(el.scrollTop + d);
  }

  function act(b: Binding, e: KeyboardEvent) {
    const page = Math.max(LH, el.clientHeight - LH);
    switch (b.action) {
      case "down":
        return scrollBy(LH);
      case "up":
        return scrollBy(-LH);
      case "pageDown":
        return scrollBy(page);
      case "pageUp":
        return scrollBy(-page);
      case "top":
        setFollow(false);
        return setScroll(0);
      case "bottom":
        setFollow(true);
        return schedule();
      case "autoscroll":
        if (previous()) return;
        setFollow(!autoscroll());
        env.flash(`Autoscroll ${autoscroll() ? "on" : "off"}`);
        return schedule();
      case "timestamps":
        setShowTs(!showTs());
        return schedule();
      case "wrap": {
        const next = !wrap();
        setWrap(next);
        writeWrap(next);
        env.flash(`Wrap ${next ? "on" : "off"}`);
        return schedule();
      }
      case "prefix":
        setPrefix(!prefix());
        buf.setMatchTags(prefix());
        env.flash(`Prefix ${prefix() ? "on" : "off"}`);
        return schedule();
      case "left":
      case "right": {
        const cw = probe.getBoundingClientRect().width / 50 || 7.6;
        el.scrollLeft += (b.action === "left" ? -8 : 8) * cw;
        return setHs({ left: el.scrollLeft, width: el.clientWidth });
      }
      case "columnLock":
        setColLock(!colLock());
        return;
      case "fullScreen":
        return setFullScreen(!full());
      case "clear":
        buf.clear();
        setPending(0);
        return schedule();
      case "mark":
        buf.mark(markLine(new Date()));
        return schedule();
      case "copy": {
        // What is copied reads as what is shown (marked); a saved file (ctrl-s) holds the raw lines.
        const text = visible(linesText(buf, showTs(), prefix()));
        const n = buf.length;
        navigator.clipboard.writeText(text).then(
          () => env.flash(`copied ${n} line${n === 1 ? "" : "s"} to the clipboard`),
          (x) => env.flash(`copy failed: ${errorText(x)}`, "err"),
        );
        return;
      }
      case "save":
        return saveShown();
      case "saveAll":
        return saveAll();
      case "tail": {
        const i = Number(e.key);
        if (previous() || (i === preset() && phase() === "streaming")) return;
        setPreset(i);
        env.flash(`logs: ${PRESETS[i]!.says}`);
        if (phase() === "streaming" || phase() === "ended") start();
        return;
      }
      case "retry":
        return retry();
      case "escape":
        if (full()) return setFullScreen(false);
        if (filter()) return setLogFilter("");
        env.back();
        return;
    }
  }

  // The lines on the screen: the chosen range, filtered.
  function saveShown() {
    const name = saveName(source?.fileName ?? pod(), container(), new Date());
    downloadText(name, [linesText(buf, showTs(), prefix())]);
    env.flash(`saved ${count(buf.length, "line")} as ${name}`);
  }

  const [exportForm, setExportForm] = createSignal(false);
  function closeExportForm() {
    setExportForm(false);
    el?.focus({ preventScroll: true });
  }
  /** The times of the first and last line on the screen. */
  function shownSpan() {
    ver();
    const at = (from: number, step: number) => {
      for (let i = from; i >= 0 && i < buf.length; i += step) {
        const t = Date.parse(buf.at(i)!.ts);
        if (!Number.isNaN(t)) return t;
      }
      return NaN;
    };
    const span = { from: at(0, 1), to: at(buf.length - 1, -1) };
    return Number.isNaN(span.from) ? null : span;
  }

  // The whole log of this container, asked from the cluster again: the screen holds
  // only the chosen range. A second press cancels.
  const [exporting, setExporting] = createSignal<number | null>(null);
  let exportJob: { cancel(): void } | undefined;
  function stopExport() {
    exportJob?.cancel();
    exportJob = undefined;
    setExporting(null);
  }
  onCleanup(stopExport);
  /** The request for a read of the log apart from the one on screen. */
  function readMsg() {
    const msg = baseMsg();
    delete msg.tailLines;
    delete msg.sinceSeconds;
    msg.follow = false;
    return msg;
  }
  /** The whole log, or only the lines of a window of time. */
  function saveAll(window?: Omit<ExportWindow, "keepTs">) {
    if (source) return;
    if (exportJob) {
      stopExport();
      env.flash("log export cancelled");
      return;
    }
    const msg = readMsg();
    msg.timestamps = !!window || showTs();
    // The cluster cuts the start (a second to spare for its clock); the end is cut here.
    if (window) msg.sinceSeconds = Math.max(1, Math.ceil((Date.now() - window.from) / 1000) + 1);
    const name = saveName(pod(), container(), new Date());
    setExporting(0);
    env.flash(window ? "reading the log of that time…" : "reading the whole log…");
    exportJob = fetchWholeLog(env.ws, msg, {
      progress: setExporting,
      done(parts, lines, cut) {
        exportJob = undefined;
        setExporting(null);
        if (window && !lines) {
          env.flash("no lines logged in that time, nothing saved", "err");
          return;
        }
        downloadText(name, parts);
        if (cut) env.flash(`log over ${EXPORT_MAX_BYTES / 1024 / 1024} MB: saved the first ${count(lines, "line")} as ${name}`, "err");
        else env.flash(`saved ${count(lines, "line")} as ${name}`);
      },
      fail(message) {
        exportJob = undefined;
        setExporting(null);
        env.flash(`log export failed: ${message}`, "err");
      },
    }, EXPORT_MAX_BYTES, window && { ...window, keepTs: showTs() });
  }

  // The status line doubles as buttons: a click does what the key does.
  const toggles = createMemo(() => [
    ...(!previous() ? ([{ label: "Autoscroll", key: "s", action: "autoscroll", on: autoscroll }] as const) : []),
    { label: "ColumnLock", key: "L", action: "columnLock", on: colLock },
    { label: "FullScreen", key: "f", action: "fullScreen", on: full },
    { label: "Timestamps", key: "t", action: "timestamps", on: showTs },
    { label: "Wrap", key: "w", action: "wrap", on: wrap },
    ...(props.source ? ([{ label: "Prefix", key: "p", action: "prefix", on: prefix }] as const) : []),
  ]);

  function setFullScreen(on: boolean) {
    setFull(on);
    env.setFullScreen(on);
    queueMicrotask(measure);
  }
  onCleanup(() => env.setFullScreen(false));

  function setLogFilter(v: string) {
    setFilterSig(v);
    buf.setFilter(v);
    schedule();
  }

  const activeProblem = createMemo<ViewProblemInfo | null>(() => {
    if (problem()) return problem();
    const fp = feed()?.problem;
    return fp ? { kind: "error", title: fp } : null;
  });
  const hasLines = () => {
    ver();
    return buf.length > 0;
  };
  createEffect(() => {
    if (phase() === "pick") {
      env.setView({ ctxs: ["global"], helpTitle: "Logs", act: () => {} });
      return;
    }
    if (phase() === "resolving") {
      env.setView({
        ctxs: ["global", "ended"],
        helpTitle: "Logs",
        act(b) {
          if (b.action === "escape") env.back();
        },
      });
      return;
    }
    const base: KeyCtx[] = ["global", "nav", "logs", ...(source ? (["mlogs"] as const) : [])];
    env.setView({
      ctxs: withRetryCtx(base, !!activeProblem()),
      helpTitle: "Logs",
      act,
      numHints: previous() ? [] : RANGE_HINTS,
      hidden: [...(previous() ? (["autoscroll", "tail"] as Action[]) : []), ...(source ? (["saveAll"] as Action[]) : [])],
      filter: { value: filter, set: setLogFilter, label: "Filter" },
    });
  });
  createEffect(() => {
    if (phase() === "streaming" || phase() === "ended") queueMicrotask(() => el?.focus({ preventScroll: true }));
  });

  const scope = () => (source ? `${source.kind} ${source.scope}` : `${ns() ? ns() + "/" : ""}${pod()}${container() ? ":" + container() : ""}`);
  const range = () => (previous() ? "previous" : PRESETS[preset()]!.label + (cut() ? ", cut" : ""));
  const onOff = (b: boolean) => (b ? "On" : "Off");

  return (
    <Frame
      title={{
        name: "Logs",
        scope: source ? source.scope : `${ns() ? ns() + "/" : ""}${pod()}`,
        strong: (source ? source.kind : container()) || undefined,
        count: range(),
        extra: feed()?.extra || undefined,
        filter: filter() || undefined,
      }}
    >
      <div class="log-indicator" role="status" aria-live="off">
        <For each={toggles()}>
          {(t) => (
            <button
              type="button"
              class="log-toggle"
              tabindex="-1"
              title={`${t.label} (${t.key})`}
              aria-pressed={t.on()}
              // Keep the focus on the log, so the keys go on working after a click.
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => act({ action: t.action } as Binding, new KeyboardEvent("keydown"))}
            >
              {t.label}:<b classList={{ on: t.on() }}>{onOff(t.on())}</b>
            </button>
          )}
        </For>
        <Show when={showTs()}>
          <button
            type="button"
            class="log-toggle"
            tabindex="-1"
            title="Toggle log timestamps between configured timezone and UTC"
            aria-pressed={isUtcOverride()}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => {
              toggleUtcOverride();
              buf.reindex();
              schedule();
            }}
          >
            TZ:<b classList={{ on: !isUtcOverride() }}>{timezoneBadgeLabel()}</b>
          </button>
        </Show>
        <Show when={!autoscroll() && pending() > 0}>
          <button
            type="button"
            class="log-toggle"
            tabindex="-1"
            title="New lines arrived while Autoscroll is off — click or press G to jump to bottom"
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => act({ action: "bottom" } as Binding, new KeyboardEvent("keydown"))}
          >
            Paused:<b class="on">+{pending().toLocaleString()} new</b>
          </button>
        </Show>
        <button
          type="button"
          class="term-tool log-export"
          classList={{ "term-tool-on": exporting() !== null }}
          tabindex="-1"
          title={exporting() === null ? "Download the log as a .log file" : "Cancel the download (S)"}
          aria-label="Download log"
          aria-haspopup={source ? undefined : "dialog"}
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => {
            if (exporting() !== null) saveAll();
            else if (source) saveShown();
            else if (exportForm()) closeExportForm();
            else setExportForm(true);
          }}
        >
          <Show
            when={exporting() === null}
            fallback={`${(exporting()! / 1024 / 1024).toFixed(1)} MB, cancel`}
          >
            <svg class="term-ico" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M8 2.75V10.5" />
              <path d="M4.75 7.25L8 10.5L11.25 7.25" />
              <path d="M2.5 11.25V12.5A1 1 0 0 0 3.5 13.5H12.5A1 1 0 0 0 13.5 12.5V11.25" />
            </svg>
          </Show>
        </button>
        <Show when={exportForm()}>
          <Suspense>
            <LogExportForm
              ws={env.ws}
              msg={readMsg()}
              shown={shownSpan}
              onExport={(kind, window) => {
                closeExportForm();
                if (kind === "shown") saveShown();
                else saveAll(window);
              }}
              onClose={closeExportForm}
            />
          </Suspense>
        </Show>
      </div>
      <Show when={hasLines() && activeProblem()}>
        {(p) => (
          <StaleBanner
            retrying={!!p().retrying}
            message={p().detail ? `${p().title} (${p().detail})` : p().title}
            onRetry={retry}
            retryKey
          />
        )}
      </Show>
      <Show when={filterError(filter())}>
        <Banner level="err">{filterError(filter())}</Banner>
      </Show>
      <Show when={feed()?.notice}>
        <Banner level="info">{feed()?.notice}</Banner>
      </Show>
      <Show when={phase() === "pick"}>
        <Picker
          title={`Containers(${pod()})`}
          items={items()}
          onPick={(c) => env.router.navigate({ ...props.route, container: c }, { replace: true })}
          onCancel={() => env.back()}
        />
      </Show>
      <div class="scroll-wrap">
        <Show when={phase() === "resolving"}>
          <ViewWaiting class="view-wait-full" slow={wait.slow()} elapsed={wait.elapsed()} label="Reading pod…" skeleton />
        </Show>
        <Show when={!hasLines() && phase() !== "resolving" && phase() !== "pick" && activeProblem()}>
          {(p) => (
            <div class="empty empty-full text-error">
              <ViewProblem problem={p()} onRetry={retry} retryKey backHint />
            </div>
          )}
        </Show>
        <div
          ref={el}
          class="log-view"
          classList={{ wrap: wrap() }}
          tabindex="0"
          role="log"
          aria-label={`Logs of ${scope()}`}
          onScroll={onScroll}
          onWheel={onWheel}
        >
          <span ref={probe} class="probe" aria-hidden="true">
            {"M".repeat(50)}
          </span>
          <div class="log-body" style={{ height: `${layout().total}px` }}>
            <div ref={winEl} class="log-win" style={{ transform: `translateY(${win().top}px)`, "min-width": wrap() ? undefined : `max(100%, ${maxW()}px)` }}>
              <For each={win().seqs}>
                {(seq) => {
                  const l = () => win().info.get(seq);
                  // A UI separator is a full-width rule with its label centred; without wrap it sticks to the
                  // left edge at the frame's width, so the rule spans the visible frame at any horizontal scroll.
                  const rule = () => (l()?.info ? ruleLabel(l()!.text) : undefined);
                  return (
                    <Show
                      when={rule() === undefined}
                      fallback={
                        <div class="ll ll-info ll-rule" style={{ height: `${LH}px`, width: wrap() || !hs().width ? undefined : `${hs().width}px` }} title={l()!.text}>
                          <span>{rule()}</span>
                        </div>
                      }
                    >
                    <div class="ll" classList={{ "ll-info": !!l()?.info }} style={{ height: `${(l()?.rows ?? 1) * LH}px` }}>
                      <Show when={prefix() && l()?.tag}>
                        <span class={`ll-tag ll-tag-${l()!.tag!.colour}`}>{l()!.tag!.text} </span>
                      </Show>
                      <Show when={showTs() && l()?.ts}>
                        <span class="ll-ts" title={l()!.ts}>
                          {displayTs(l()!.ts)}{" "}
                        </span>
                      </Show>
                      {lineText(l()?.text)}
                    </div>
                    </Show>
                  );
                }}
              </For>
            </div>
          </div>
        </div>
        <EdgeCues cues={cues()} width={hs().width} />
      </div>
    </Frame>
  );
}
