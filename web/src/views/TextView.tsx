// Read-only describe / YAML / decode view: virtualized lines, hand-written
// YAML colouring, "/" search with highlight and n/N. No editor is loaded.
// Decode (k9s "x") shows a Secret's values; they live only in this view.

import { createEffect, createMemo, createSignal, For, on, onCleanup, onMount, Show, untrack, type JSX } from "solid-js";
import { errorText, getDescribe, getObjectYaml, objectPath, revealSecretJson } from "../api";
import { withStepUp } from "../auth/stepup";
import { Banner, Frame } from "../components/Frame";
import type { Binding, KeyCtx } from "../keys";
import type { ResourceInfo } from "../resources";
import { formatRoute, type Route } from "../router";
import { findMatches, nextMatch, segments, tokenizeYaml } from "../text/highlight";
import { ROW_H } from "../table/model";
import { armReveal, decodeSecret, disabledReason, hiddenActions, isSecretRes, takeReveal, writeErrorText } from "../writes";
import { useEnv, wireNs } from "./env";

const OVERSCAN = 20;

export type TextKind = "describe" | "yaml" | "decode";

export function TextView(props: { route: Route; res: ResourceInfo; kind: TextKind }): JSX.Element {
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
  const secret = isSecretRes(props.res);
  const objPath = () => objectPath(props.res, ns(), props.route.name!);
  const decode = props.kind === "decode";
  const decodeOff = decode ? (secret ? disabledReason("decode", props.res, env.me.features) : "decode applies to Secrets only") : null;
  // A decode view opened without the key for this Secret (deep link, reload) asks first.
  const [ask, setAsk] = createSignal(decode && !decodeOff && !takeReveal(objPath()));
  const [run, setRun] = createSignal(0);

  createEffect(
    on(
      () => [formatRoute(props.route), run()] as const,
      () => {
        let alive = true;
        onCleanup(() => {
          alive = false;
          if (decode) setLines([]); // drop the values
        });
        setErr(null);
        setLines([]);
        if (decodeOff || untrack(ask)) {
          setLoading(false);
          if (decodeOff) setErr(decodeOff);
          return;
        }
        setLoading(true);
        const p = objPath();
        const req =
          props.kind === "yaml"
            ? getObjectYaml(p).then((r) => ({ text: r.yaml, masked: !!r.masked }))
            : decode
              ? withStepUp(() => revealSecretJson<Parameters<typeof decodeSecret>[0]>(p)).then((r) => ({ text: decodeSecret(r.object), masked: false }))
              : getDescribe(p).then((r) => ({ text: r.text, masked: false }));
        req
          .then((r) => {
            if (!alive) return;
            setLines((r.text ?? "").replace(/\n$/, "").split("\n"));
            setMasked(!decode && (r.masked || secret));
          })
          .catch((e) => {
            if (!alive) return;
            const msg = decode ? writeErrorText("reveal", e) : errorText(e);
            setErr(msg);
            env.flash(msg, "err");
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
        env.back();
        return;
      case "reveal":
        if (ask()) {
          setAsk(false);
          setRun((n) => n + 1);
        }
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

  const title = props.kind === "yaml" ? "YAML" : decode ? "Decode" : "Describe";
  const ctxs = (): KeyCtx[] => {
    if (decode) return ask() ? ["global", "nav", "text", "reveal"] : ["global", "nav", "text"];
    return secret ? ["global", "nav", "text", "edit", "secret"] : ["global", "nav", "text", "edit"];
  };
  createEffect(() =>
    env.setView({
      ctxs: ctxs(),
      helpTitle: title,
      act,
      filter: { value: query, set: setSearch, label: "Search" },
      hidden: hiddenActions(props.res, env.me.features),
    }),
  );

  const countText = () => {
    if (!query()) return undefined;
    const n = matches().length;
    return n === 0 ? "0" : `${cur() + 1}/${n}`;
  };

  return (
    <Frame title={{ name: title, scope: scope(), filter: query() || undefined, count: countText() }}>
      <Show when={masked()}>
        <Banner level="warn">
          Secret values are hidden (shown as ********).{" "}
          {env.me.features.secretReveal ? "Press x to decode them or e to edit them (both reveal the values)." : "Revealing them is disabled on this server."}
        </Banner>
      </Show>
      <Show when={ask()}>
        <Banner level="warn">Decoding shows the values of Secret {scope()} in clear. Press &lt;enter&gt; to reveal them, or &lt;esc&gt; to go back.</Banner>
      </Show>
      <Show when={decode && !ask() && !err() && !loading()}>
        <Banner level="warn">Secret values in clear. They are not stored; leaving this view drops them.</Banner>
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
