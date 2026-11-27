// Read-only describe / YAML view: virtualized lines, hand-written YAML
// colouring, "/" search with highlight and n/N. No editor is loaded.

import { createEffect, createMemo, createSignal, For, on, onCleanup, onMount, Show, type JSX } from "solid-js";
import { errorText, getDescribe, getObjectYaml, objectPath } from "../api";
import { Banner, Frame } from "../components/Frame";
import type { Binding } from "../keys";
import type { ResourceInfo } from "../resources";
import { formatRoute, type Route } from "../router";
import { findMatches, nextMatch, segments, tokenizeYaml } from "../text/highlight";
import { ROW_H } from "../table/model";
import { useEnv, wireNs } from "./env";

const OVERSCAN = 20;

export function TextView(props: { route: Route; res: ResourceInfo; kind: "describe" | "yaml" }): JSX.Element {
  const env = useEnv();
  let el!: HTMLDivElement;
  const [lines, setLines] = createSignal<string[]>([]);
  const [masked, setMasked] = createSignal(false);
  const [loading, setLoading] = createSignal(true);
  const [err, setErr] = createSignal<string | null>(null);
  const [query, setQuery] = createSignal("");
  const [cur, setCur] = createSignal(-1);
  const [vp, setVp] = createSignal({ top: 0, height: 0 }, { equals: (a, b) => a.top === b.top && a.height === b.height });

  const ns = () => wireNs(props.route.ns);
  const scope = () => (ns() ? `${ns()}/${props.route.name}` : props.route.name!);

  createEffect(
    on(
      () => formatRoute(props.route),
      () => {
        let alive = true;
        onCleanup(() => (alive = false));
        setLoading(true);
        setErr(null);
        setLines([]);
        const p = objectPath(props.res, ns(), props.route.name!);
        const req = props.kind === "yaml" ? getObjectYaml(p).then((r) => ({ text: r.yaml, masked: !!r.masked })) : getDescribe(p).then((r) => ({ text: r.text, masked: false }));
        req
          .then((r) => {
            if (!alive) return;
            setLines((r.text ?? "").replace(/\n$/, "").split("\n"));
            setMasked(r.masked || (props.res.group === "" && props.res.resource === "secrets"));
          })
          .catch((e) => {
            if (!alive) return;
            setErr(errorText(e));
            env.flash(errorText(e), "err");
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
  const tokens = createMemo(() => lines().map((l) => (props.kind === "yaml" || props.kind === "describe" ? tokenizeYaml(l) : [{ text: l, cls: "" as const }])));

  const win = createMemo(() => {
    const { top, height } = vp();
    const first = Math.max(0, Math.floor(top / ROW_H) - OVERSCAN);
    const last = Math.min(lines().length, Math.ceil((top + height) / ROW_H) + OVERSCAN);
    return Array.from({ length: Math.max(0, last - first) }, (_, i) => first + i);
  });

  function measure() {
    setVp({ top: el.scrollTop, height: el.clientHeight });
  }
  onMount(() => {
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    measure();
    el.focus({ preventScroll: true });
    onCleanup(() => ro.disconnect());
  });

  function scrollTo(top: number) {
    el.scrollTop = Math.max(0, top);
    measure();
  }
  function showLine(i: number) {
    const top = i * ROW_H;
    if (top < el.scrollTop || top + ROW_H > el.scrollTop + el.clientHeight) scrollTo(top - el.clientHeight / 3);
  }
  function jump(dir: 1 | -1) {
    const ms = matches();
    if (ms.length === 0) {
      if (query()) env.flash(`no match for "${query()}"`, "warn");
      return;
    }
    const n = nextMatch(ms, cur(), dir);
    setCur(n);
    showLine(ms[n]!.line);
  }

  function setSearch(q: string) {
    setQuery(q);
    const ms = matches();
    if (ms.length === 0) {
      setCur(-1);
      return;
    }
    const topLine = Math.floor(el.scrollTop / ROW_H);
    const i = ms.findIndex((m) => m.line >= topLine);
    const n = i < 0 ? 0 : i;
    setCur(n);
    showLine(ms[n]!.line);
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
      case "searchNext":
        return jump(1);
      case "searchPrev":
        return jump(-1);
      case "escape":
        if (query()) return setSearch("");
        env.router.back();
        return;
    }
  }

  const title = props.kind === "yaml" ? "YAML" : "Describe";
  createEffect(() =>
    env.setView({ ctxs: ["global", "nav", "text"], helpTitle: title, act, filter: { value: query, set: setSearch, label: "Search" } }),
  );

  const countText = () => {
    if (!query()) return undefined;
    const n = matches().length;
    return n === 0 ? "0" : `${cur() + 1}/${n}`;
  };

  return (
    <Frame title={{ name: title, scope: scope(), filter: query() || undefined, count: countText() }}>
      <Show when={masked()}>
        <Banner level="warn">Secret values are hidden (shown as ********). Revealing them is not available.</Banner>
      </Show>
      <Show when={err()}>
        <Banner level="err">{err()}</Banner>
      </Show>
      <Show when={loading()}>
        <Banner level="info">Loading…</Banner>
      </Show>
      <div
        ref={el}
        class={`text-view text-${props.kind}`}
        tabindex="0"
        role="document"
        aria-label={`${title} of ${scope()}`}
        onScroll={measure}
      >
        <div class="text-body" style={{ height: `${lines().length * ROW_H}px` }}>
          <For each={win()}>
            {(i) => {
              const segs = () => {
                const hit = byLine().get(i);
                const curIdx = hit ? cur() - hit.first : -1;
                return segments(tokens()[i] ?? [], hit?.ranges ?? [], hit && curIdx >= 0 && curIdx < hit.ranges.length ? curIdx : -1);
              };
              return (
                <div class="tl" style={{ transform: `translateY(${i * ROW_H}px)` }}>
                  <For each={segs()}>{(s) => (s.cls ? <span class={s.cls}>{s.text}</span> : s.text)}</For>
                </div>
              );
            }}
          </For>
        </div>
      </div>
    </Frame>
  );
}
