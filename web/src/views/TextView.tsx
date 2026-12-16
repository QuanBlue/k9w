// Read-only describe / YAML / decode view: virtualized lines, hand-written
// YAML colouring, "/" search with highlight and n/N, soft wrap (w) and sideways
// scroll (h/l) with edge markers. No editor is loaded.
// Decode (k9s "x") shows a Secret's values; they live only in this view.

import { trackViewLoading, useSlowWait } from "../viewLoad";
import { createEffect, createMemo, createSignal, For, on, onCleanup, onMount, Show, untrack, type JSX } from "solid-js";
import { ApiError, errorText, getDescribe, getHelmManifest, getHelmNotes, getHelmValues, getObjectYaml, objectPath, revealSecretJson } from "../api";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { withStepUp } from "../auth/stepup";
import { count } from "../count";
import { EdgeCues } from "../components/EdgeCues";
import { hideWhenIdle, REVEAL_SECONDS } from "../text/autohide";
import { Banner, Frame } from "../components/Frame";
import { StaleBanner, ViewProblem, ViewWaiting } from "../components/ViewStatus";
import { helmHidden, isHelmRes, valuesKey, valuesTitle } from "../helm";
import { withRetryCtx, type Binding, type KeyCtx } from "../keys";
import type { ResourceInfo } from "../resources";
import { formatRoute, type Route } from "../router";
import { cuesFor, sameCues } from "../text/edges";
import { findMatches, nextMatch, segments, tokenizeYaml } from "../text/highlight";
import { posOf, sliceLines } from "../text/select";
import { visible } from "../text/visible";
import { lineAt, prefixRows, readWrap, writeWrap } from "../text/wrap";
import { onPrefsApplied } from "../prefsBus";
import { ROW_H } from "../table/model";
import { armReveal, decodeSecret, disabledReason, hiddenActions, isSecretRes, isViewer, takeReveal, writeErrorText } from "../writes";
import { useEnv, wireNs } from "./env";
import { goneText, useGone } from "./gone";

const OVERSCAN = 20;

/** notes, manifest and values are the Helm release views (docs/api.md appendix E). */
export type TextKind = "describe" | "yaml" | "decode" | "notes" | "manifest" | "values";

export function TextView(props: { route: Route; res: ResourceInfo; kind: TextKind }): JSX.Element {
  const env = useEnv();
  let el!: HTMLDivElement;
  const [lines, setLines] = createSignal<string[]>([]);
  const [masked, setMasked] = createSignal(false);
  const [loading, setLoading] = createSignal(true);
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const err = () => problem()?.title ?? null;
  const isWaiting = () => loading() && !problem();
  trackViewLoading(isWaiting);
  const wait = useSlowWait(isWaiting);
  const [query, setQuery] = createSignal("");
  const [cur, setCur] = createSignal(-1);
  const [vp, setVp] = createSignal({ top: 0, height: 0 }, { equals: (a, b) => a.top === b.top && a.height === b.height });
  const [wrap, setWrapSig] = createSignal(readWrap());
  // The account's choice arrived after sign-in.
  onCleanup(onPrefsApplied(() => setWrapSig(readWrap())));
  const [cpl, setCpl] = createSignal(200); // characters per row, for wrap
  const [hs, setHs] = createSignal({ left: 0, width: 0, cw: 7.6 }, { equals: (a, b) => a.left === b.left && a.width === b.width && a.cw === b.cw });
  let probe!: HTMLSpanElement;

  const ns = () => wireNs(props.route.ns);
  const scope = () => (ns() ? `${ns()}/${props.route.name}` : props.route.name!);
  const secret = isSecretRes(props.res);
  const objPath = () => objectPath(props.res, ns(), props.route.name!);
  const decode = props.kind === "decode";
  const helm = isHelmRes(props.res);
  const hvalues = props.kind === "values";
  /** Secret values or Helm values in clear: held by this view only. */
  const sensitive = decode || hvalues;
  const [all, setAll] = createSignal(false);
  const [shownRev, setShownRev] = createSignal<number | undefined>(undefined);
  const off = decode
    ? secret
      ? disabledReason("decode", props.res, env.me.features)
      : "decode applies to Secrets only"
    : hvalues
      ? disabledReason("values", props.res, env.me.features)
      : null;
  // A view of values opened without the key for this object (deep link, reload, Enter) asks first.
  const [ask, setAsk] = createSignal(sensitive && !off && !takeReveal(hvalues ? valuesKey(props.route.ns, props.route.name!) : objPath()));
  const [run, setRun] = createSignal(0);
  /** The values were dropped by the idle timer: the ask banner says so. */
  const [hidden, setHidden] = createSignal(false);
  createEffect(() => {
    if (!sensitive || ask() || lines().length === 0) return;
    onCleanup(
      hideWhenIdle(() => {
        setHidden(true);
        setAsk(true);
        setLines([]);
      }),
    );
  });
  const gone = useGone(env, props.res, ns(), props.route.name!, !helm && !off);

  createEffect(
    on(
      () => [formatRoute(props.route), run()] as const,
      ([, runVal], prev) => {
        let alive = true;
        const ctrl = new AbortController();
        const sameRoute = prev && prev[0] === formatRoute(props.route);
        onCleanup(() => {
          alive = false;
          ctrl.abort();
          if (sensitive) setLines([]); // drop the values
        });
        setProblem(null);
        // Keep previously loaded lines on in-place reload/retry so stale data stays visible until new text arrives.
        if (!sameRoute || sensitive) setLines([]);
        if (off || untrack(ask)) {
          setLoading(false);
          if (off) setProblem({ kind: "error", title: off });
          return;
        }
        setLoading(true);
        const p = helm ? "" : objPath();
        const hrev = props.route.revision;
        type Res = { text: string; masked: boolean; rev?: number };
        let req: Promise<Res>;
        switch (props.kind) {
          case "notes":
            req = getHelmNotes(ns(), props.route.name!, hrev, { signal: ctrl.signal }).then((r) => ({ text: r.text || "This release has no notes.", masked: false, rev: r.revision }));
            break;
          case "manifest":
            req = getHelmManifest(ns(), props.route.name!, hrev, { signal: ctrl.signal }).then((r) => ({ text: r.yaml, masked: r.masked, rev: r.revision }));
            break;
          case "values":
            req = withStepUp(() => getHelmValues(ns(), props.route.name!, { rev: hrev, all: all(), signal: ctrl.signal }), `reveal Helm values of ${scope()}`).then((r) => ({ text: r.yaml, masked: false, rev: r.revision }));
            break;
          case "yaml":
            req = getObjectYaml(p, { signal: ctrl.signal }).then((r) => ({ text: r.yaml, masked: !!r.masked }));
            break;
          case "decode":
            req = withStepUp(() => revealSecretJson<Parameters<typeof decodeSecret>[0]>(p, { signal: ctrl.signal }), `decode Secret ${scope()}`).then((r) => ({ text: decodeSecret(r.object), masked: false }));
            break;
          default:
            req = getDescribe(p, { signal: ctrl.signal }).then((r) => ({ text: r.text, masked: false }));
        }
        void runVal;
        req
          .then((r) => {
            if (!alive) return;
            setLines(visible(r.text ?? "").replace(/\n$/, "").split("\n"));
            setMasked(!sensitive && (r.masked || secret));
            setShownRev(r.rev);
            setProblem(null);
          })
          .catch((e) => {
            if (!alive || isAbortError(e)) return;
            if (sensitive && e instanceof ApiError && e.status === 401 && e.code === "stepup_required") {
              setAsk(true);
              env.flash(writeErrorText("reveal", e), "warn");
              return;
            }
            const prob = classifyApiError(e);
            const finalProb: ViewProblemInfo =
              sensitive && prob.kind === "error" ? { kind: "error", title: writeErrorText("reveal", e) } : prob;
            setProblem(finalProb);
            env.flash(finalProb.title, "err");
          })
          .finally(() => alive && setLoading(false));
      },
    ),
  );

  const matches = createMemo(() => findMatches(lines(), query()));
  const byLine = createMemo(() => {
    const map = new Map<number, { ranges: [number, number][]; first: number }>();
    matches().forEach((m, i) => {
      let e = map.get(m.line);
      if (!e) map.set(m.line, (e = { ranges: [], first: i }));
      e.ranges.push([m.start, m.end]);
    });
    return map;
  });
  // Decoded Secret data is YAML too (k9s colours it like the YAML view); only Helm notes are plain text.
  const plain = props.kind === "notes";
  const tokens = createMemo(() => lines().map((l) => (plain ? [{ text: l, cls: "" as const }] : tokenizeYaml(l))));

  const maxCols = createMemo(() => lines().reduce((m, l) => Math.max(m, l.length), 0));
  /** Wrap off and the longest line is wider than the view: h/l scroll sideways. */
  const wide = () => !wrap() && maxCols() * hs().cw > hs().width;

  // Rows above each line when wrapping (null: one row per line).
  const prefix = createMemo(() => (wrap() ? prefixRows(lines(), cpl()) : null));
  const topOf = (i: number) => (prefix()?.[i] ?? i) * ROW_H;
  const lineOfTop = (px: number) => {
    const p = prefix();
    const row = Math.floor(px / ROW_H);
    return p ? lineAt(p, row) : Math.min(row, Math.max(0, lines().length - 1));
  };
  const rowsOfLine = (i: number) => {
    const p = prefix();
    return p ? p[i + 1]! - p[i]! : 1;
  };

  const win = createMemo(() => {
    const { top, height } = vp();
    const n = lines().length;
    const first = Math.max(0, lineOfTop(top) - OVERSCAN);
    const last = Math.min(n, lineOfTop(top + height) + 1 + OVERSCAN);
    return Array.from({ length: Math.max(0, last - first) }, (_, i) => first + i);
  });

  const charW = () => probe.getBoundingClientRect().width / 50 || 7.6;
  function measure() {
    const cw = charW();
    setCpl(Math.max(20, Math.floor(el.clientWidth / cw)));
    setVp({ top: el.scrollTop, height: el.clientHeight });
    setHs({ left: el.scrollLeft, width: el.clientWidth, cw });
  }
  // « / » on the lines cut at the left or right edge (wrap off).
  const cues = createMemo(
    () => {
      if (wrap()) return [];
      const { top, height } = vp();
      const h = hs();
      const ls = lines();
      const out = [];
      for (let i = lineOfTop(top); i < ls.length && i * ROW_H < top + height; i++) out.push({ top: i * ROW_H, height: ROW_H, chars: ls[i]!.length });
      return cuesFor(out, { top, height, left: h.left, width: h.width, cw: h.cw });
    },
    [],
    { equals: sameCues },
  );
  onMount(() => {
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    measure();
    el.focus({ preventScroll: true });
    onCleanup(() => ro.disconnect());
  });

  function setWrap(on: boolean) {
    // Keep the top line in place across the switch.
    const line = lineOfTop(el.scrollTop);
    setWrapSig(on);
    writeWrap(on);
    if (on) el.scrollLeft = 0;
    scrollTo(topOf(line));
    env.flash(`Wrap ${on ? "on" : "off"}`);
  }

  /** Copy gives the selected characters of the source lines: no markup, one newline per line break. */
  function onCopy(e: ClipboardEvent) {
    const sel = document.getSelection();
    if (!sel || sel.isCollapsed || sel.rangeCount === 0 || !e.clipboardData) return;
    const r = sel.getRangeAt(0);
    const a = posOf(r.startContainer, r.startOffset, el);
    const b = posOf(r.endContainer, r.endOffset, el);
    if (!a || !b) return;
    e.clipboardData.setData("text/plain", sliceLines(lines(), a, b));
    e.preventDefault();
  }

  function onWheel(e: WheelEvent) {
    if (wrap()) return;
    const dx = e.shiftKey && !e.deltaX ? e.deltaY : e.deltaX;
    if (!dx || (!e.shiftKey && Math.abs(e.deltaX) <= Math.abs(e.deltaY))) return;
    e.preventDefault();
    el.scrollLeft += dx;
    measure();
  }

  function scrollTo(top: number) {
    el.scrollTop = Math.max(0, top);
    measure();
  }
  function showLine(i: number, col = 0) {
    const top = topOf(i);
    if (top < el.scrollTop || top + ROW_H > el.scrollTop + el.clientHeight) scrollTo(top - el.clientHeight / 3);
    if (!wrap()) {
      // A hit beyond the right edge: bring it into view too.
      const x = col * charW();
      if (x < el.scrollLeft || x > el.scrollLeft + el.clientWidth - 8 * charW()) el.scrollLeft = Math.max(0, x - el.clientWidth / 3);
    }
  }
  function jump(dir: 1 | -1) {
    const ms = matches();
    if (ms.length === 0) {
      if (query()) env.flash(`no match for "${query()}"`, "warn");
      return;
    }
    const n = nextMatch(ms, cur(), dir);
    setCur(n);
    showLine(ms[n]!.line, ms[n]!.start);
  }

  function setSearch(q: string) {
    setQuery(q);
    const ms = matches();
    if (ms.length === 0) {
      setCur(-1);
      return;
    }
    const topLine = lineOfTop(el.scrollTop);
    const i = ms.findIndex((m) => m.line >= topLine);
    const n = i < 0 ? 0 : i;
    setCur(n);
    showLine(ms[n]!.line, ms[n]!.start);
  }

  function act(b: Binding) {
    const page = Math.max(ROW_H, el.clientHeight - ROW_H);
    switch (b.action) {
      case "down":
        return scrollTo(el.scrollTop + ROW_H);
      case "up":
        return scrollTo(el.scrollTop - ROW_H);
      case "top":
        return scrollTo(0);
      case "bottom":
        return scrollTo(el.scrollHeight);
      case "pageDown":
        return scrollTo(el.scrollTop + page);
      case "pageUp":
        return scrollTo(el.scrollTop - page);
      case "left":
      case "right":
        el.scrollLeft += (b.action === "left" ? -8 : 8) * charW();
        return measure();
      case "wrap":
        return setWrap(!wrap());
      case "copy": {
        if (sensitive) return env.flash("copy is disabled on revealed values", "warn");
        const ls = lines();
        if (ls.length === 0) return;
        navigator.clipboard.writeText(ls.join("\n")).then(
          () => env.flash(`copied ${count(ls.length, "line")} to the clipboard`),
          (x) => env.flash(`copy failed: ${errorText(x)}`, "err"),
        );
        return;
      }
      case "save": {
        if (sensitive) return env.flash("save is disabled on revealed values", "warn");
        const ls = lines();
        if (ls.length === 0) return;
        const base = scope().replace(/[^a-zA-Z0-9._-]+/g, "-").replace(/^-+|-+$/g, "") || "object";
        const ext = props.kind === "yaml" || props.kind === "manifest" ? "yaml" : "txt";
        const name = `${base}-${props.kind}.${ext}`;
        const url = URL.createObjectURL(new Blob([ls.join("\n") + "\n"], { type: "text/plain" }));
        const a = document.createElement("a");
        a.href = url;
        a.download = name;
        a.click();
        setTimeout(() => URL.revokeObjectURL(url), 10_000);
        env.flash(`saved ${count(ls.length, "line")} as ${name}`);
        return;
      }
      case "searchNext":
        return jump(1);
      case "searchPrev":
        return jump(-1);
      case "retry":
        if (!off && !ask()) setRun((n) => n + 1);
        return;
      case "escape":
        if (query()) return setSearch("");
        env.back();
        return;
      case "reveal":
        if (ask()) {
          setHidden(false);
          setAsk(false);
          setRun((n) => n + 1);
        }
        return;
      case "values":
        // Toggle between the user-supplied values and all values (k9s: v again).
        if (!hvalues || ask()) return;
        setAll(!all());
        setRun((n) => n + 1);
        env.flash(all() ? "all values (chart defaults and your values)" : "user-supplied values");
        return;
      case "edit":
      case "decode": {
        const off = disabledReason(b.action, props.res, env.me.features);
        if (off) return env.flash(off, "err");
        if (secret) armReveal(objPath());
        env.router.navigate({ ...props.route, view: b.action }, { child: true });
        return;
      }
    }
  }

  const title = () => {
    switch (props.kind) {
      case "yaml":
        return "YAML";
      case "decode":
        return "Decode";
      case "notes":
        return "Notes";
      case "manifest":
        return "Manifest";
      case "values":
        return valuesTitle(all());
      default:
        return "Describe";
    }
  };
  const canRetry = () => !off && !ask() && !!problem();
  const ctxs = (): KeyCtx[] => {
    let base: KeyCtx[];
    if (hvalues) base = ask() ? ["global", "nav", "text", "reveal"] : ["global", "nav", "text", "hvalues"];
    else if (decode) base = ask() ? ["global", "nav", "text", "reveal"] : ["global", "nav", "text"];
    else if (helm) base = ["global", "nav", "text"];
    else base = secret ? ["global", "nav", "text", "edit", "secret"] : ["global", "nav", "text", "edit"];
    return withRetryCtx(base, canRetry());
  };
  createEffect(() => {
    const baseHidden = helm ? helmHidden(env.me.features) : hiddenActions(props.res, env.me.features);
    env.setView({
      ctxs: ctxs(),
      helpTitle: title(),
      act,
      filter: { value: query, set: setSearch, label: "Search" },
      hidden: sensitive ? [...baseHidden, "copy", "save"] : baseHidden,
    });
  });

  const countText = () => {
    if (!query()) return undefined;
    const n = matches().length;
    return n === 0 ? "0" : `${cur() + 1}/${n}`;
  };

  return (
    <Frame title={{ name: title(), scope: scope(), filter: query() || undefined, count: countText(), extra: gone() ? "[deleted]" : helm && shownRev() ? "<revision:" + shownRev() + ">" : undefined }}>
      {/* Hidden on an error: there is nothing to wrap or search. Each entry is a button that presses its key. */}
      <Show when={!err()}>
        <div class="text-indicator" role="status" aria-live="off">
          <Show when={sensitive && !ask()}>
            <span>Hidden after {REVEAL_SECONDS}s idle</span>
          </Show>
          <Show when={hvalues && !ask()}>
            <Key k="v">
              <kbd>&lt;v&gt;</kbd> All values:<b classList={{ on: all() }}>{all() ? "On" : "Off"}</b>
            </Key>
          </Show>
          <Show when={!decode && !helm && !hiddenActions(props.res, env.me.features).includes("edit") && !isViewer(env.me.access, ns())}>
            <Key k="e">
              <kbd>&lt;e&gt;</kbd> Edit
            </Key>
          </Show>
          <Show when={!sensitive && lines().length > 0}>
            <Key k="c">
              <kbd>&lt;c&gt;</kbd> Copy
            </Key>
            <Key k="s" ctrl>
              <kbd>&lt;ctrl-s&gt;</kbd> Save
            </Key>
          </Show>
          <Key k="w">
            <kbd>&lt;w&gt;</kbd> Wrap:<b classList={{ on: wrap() }}>{wrap() ? "On" : "Off"}</b>
          </Key>
          <Show when={wide()}>
            <span>
              <kbd>&lt;h&gt;/&lt;l&gt;</kbd> Scroll ◀▶
            </span>
          </Show>
          <Key k="/">
            <kbd>&lt;/&gt;</kbd> Search
          </Key>
        </div>
      </Show>
      <Show when={gone()}>{(g) => <Banner level="warn">{goneText(g(), scope())} The text below is the last one read.</Banner>}</Show>
      <Show when={masked()}>
        <Banner level="warn">
          {helm ? (
            "Secret values in this manifest are hidden (shown as ********)."
          ) : (
            <>
              Secret values are hidden (shown as ********).{" "}
              {env.me.features.secretReveal ? "Press x to decode them or e to edit them (both reveal the values)." : "Revealing them is disabled on this server."}
            </>
          )}
        </Banner>
      </Show>
      <Show when={ask()}>
        <Banner level="warn">
          {hidden()
            ? `The values were hidden after ${REVEAL_SECONDS} seconds without input, or when the tab was hidden. Press <enter> to show them again, or <esc> to go back.`
            : hvalues
            ? "The values of release " + scope() + " are shown in clear: they are treated like Secrets. Press <enter> to reveal them, or <esc> to go back."
            : "Decoding shows the values of Secret " + scope() + " in clear. Press <enter> to reveal them, or <esc> to go back."}
        </Banner>
      </Show>
      <Show when={hvalues && !ask() && !err() && !loading()}>
        <Banner level="warn">{hvalues ? "Values in clear. They are not stored; leaving this view drops them." : "Secret values in clear. They are not stored; leaving this view drops them."}</Banner>
      </Show>
      <Show when={lines().length > 0 && problem()}>
        {(p) => (
          <StaleBanner
            retrying={false}
            message={p().detail ? `${p().title} (${p().detail})` : p().title}
            onRetry={!off ? () => setRun((n) => n + 1) : undefined}
            retryKey={canRetry()}
          />
        )}
      </Show>
      <div class="scroll-wrap">
        <Show when={lines().length === 0 && problem()}>
          {(p) => (
            <div class="empty empty-full text-error">
              <ViewProblem problem={p()} onRetry={!off ? () => setRun((n) => n + 1) : undefined} retryKey={canRetry()} backHint />
            </div>
          )}
        </Show>
        <Show when={loading() && lines().length === 0 && !problem() && !ask()}>
          <ViewWaiting class="view-wait-full" slow={wait.slow()} elapsed={wait.elapsed()} skeleton />
        </Show>
        <div
          ref={el}
          class={`text-view text-${props.kind}`}
          classList={{ wrap: wrap() }}
          tabindex="0"
          role="document"
          aria-label={title() + " of " + scope()}
          onScroll={measure}
          onCopy={onCopy}
          onWheel={onWheel}
        >
          <span ref={probe} class="probe" aria-hidden="true">
            {"M".repeat(50)}
          </span>
          {/* Lines are blocks in normal flow inside one moved window, so a drag past the end of
              a line or below the text extends the selection to the nearest line end. */}
          <div class="text-body" style={{ height: `${topOf(lines().length)}px`, width: wrap() ? undefined : `${Math.ceil(maxCols() * hs().cw) + 8}px` }}>
            <div class="text-win" style={{ transform: `translateY(${topOf(win()[0] ?? 0)}px)` }}>
              <For each={win()}>
                {(i) => {
                  const segs = () => {
                    const hit = byLine().get(i);
                    const curIdx = hit ? cur() - hit.first : -1;
                    return segments(tokens()[i] ?? [], hit?.ranges ?? [], hit && curIdx >= 0 && curIdx < hit.ranges.length ? curIdx : -1);
                  };
                  return (
                    <div class="tl" data-i={i} style={wrap() ? { height: `${rowsOfLine(i) * ROW_H}px` } : undefined}>
                      <For each={segs()}>{(s) => (s.cls ? <span class={s.cls}>{s.text}</span> : s.text)}</For>
                    </div>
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

/** An indicator entry that presses its key when clicked, through the same keydown path as the keyboard. */
function Key(props: { k: string; ctrl?: boolean; children: JSX.Element }): JSX.Element {
  return (
    <button
      type="button"
      class="ind-key"
      tabindex="-1"
      onMouseDown={(e) => e.preventDefault()}
      onClick={() => document.dispatchEvent(new KeyboardEvent("keydown", { key: props.k, ctrlKey: !!props.ctrl, bubbles: true, cancelable: true }))}
    >
      {props.children}
    </button>
  );
}
