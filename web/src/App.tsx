import { createEffect, createSignal, on, onCleanup, onMount, Show, untrack, type JSX } from "solid-js";
import { ApiError, getMe, getNamespaces, type Me } from "./api";
import { parseCommand } from "./command";
import { Header } from "./components/Header";
import { Help } from "./components/Help";
import { Prompt } from "./components/Prompt";
import { actionFor, type Action } from "./keys";
import { lookupResource } from "./resources";
import type { Router } from "./router";
import { createTableModel, type TableModel } from "./table/model";
import { VirtualTable } from "./table/VirtualTable";
import type { WsClient } from "./ws/client";

const MAIN_GRID = "main-grid";
const NS_GRID = "ns-grid";

type Flash = { text: string; level: "info" | "err" };

export function App(props: { router: Router; ws: WsClient }): JSX.Element {
  const { router, ws } = props;
  const route = router.route;
  const [me, setMe] = createSignal<Me | null>(null);
  const [meErr, setMeErr] = createSignal<string | null>(null);
  const [prompt, setPrompt] = createSignal<":" | "/" | null>(null);
  const [pickerOpen, setPickerOpen] = createSignal(false);
  const [helpOpen, setHelpOpen] = createSignal(false);
  const [flash, setFlashSig] = createSignal<Flash | null>(null);
  const main = createTableModel();
  const picker = createTableModel();
  const active = (): TableModel => (pickerOpen() ? picker : main);
  const info = () => lookupResource(route().resource);

  let flashTimer: ReturnType<typeof setTimeout> | undefined;
  function setFlash(f: Flash | null) {
    clearTimeout(flashTimer);
    setFlashSig(f);
    if (f) flashTimer = setTimeout(() => setFlashSig(null), 5000);
  }

  const focusGrid = () => queueMicrotask(() => document.getElementById(pickerOpen() ? NS_GRID : MAIN_GRID)?.focus());

  onMount(async () => {
    try {
      setMe(await getMe());
      ws.start();
    } catch (e) {
      const msg = e instanceof ApiError ? `${e.status || ""} ${e.message}`.trim() : "failed to load /api/me";
      setMeErr(msg);
    }
  });

  // One subscription for the current view; replaced when the route changes.
  createEffect(
    on([me, route], ([m, r]) => {
      if (!m) return;
      main.clear();
      const res = lookupResource(r.resource);
      if (!res) {
        main.apply({ id: "", t: "err", code: 404, message: `unknown resource "${r.resource}"` });
        return;
      }
      if (res.resource !== r.resource) {
        router.navigate({ ns: r.ns, resource: res.resource }, { replace: true });
        return;
      }
      onCleanup(ws.subscribe(res.gvr, r.ns, (f) => main.apply(f)));
    }),
  );

  async function openPicker() {
    picker.clear();
    setPickerOpen(true);
    focusGrid();
    try {
      const names = await getNamespaces();
      picker.apply({ id: "", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
      picker.apply({ id: "", t: "rows", rows: names.map((n) => ({ uid: n, ns: "", name: n, cells: [n] })) });
      const i = picker.keys().indexOf(route().ns);
      if (i >= 0) picker.moveTo(i);
    } catch (e) {
      picker.apply({ id: "", t: "err", code: e instanceof ApiError ? e.status : 0, message: (e as Error).message });
    }
  }

  function closePicker() {
    if (!pickerOpen()) return;
    setPickerOpen(false);
    focusGrid();
  }

  function switchNs(ns: string) {
    closePicker();
    router.navigate({ ns, resource: route().resource });
  }

  function runCommand(text: string) {
    const c = parseCommand(text);
    if (!c) return;
    switch (c.kind) {
      case "resource":
        closePicker();
        router.navigate({ ns: route().ns, resource: c.resource });
        break;
      case "ns":
        if (c.name) switchNs(c.name);
        else void openPicker();
        break;
      case "help":
        setHelpOpen(true);
        break;
      case "error":
        setFlash({ text: c.message, level: "err" });
        break;
    }
  }

  function closePrompt() {
    setPrompt(null);
    focusGrid();
  }

  function act(a: Action) {
    const m = active();
    switch (a) {
      case "down":
        return m.move(1);
      case "up":
        return m.move(-1);
      case "top":
        return m.moveTo(0);
      case "bottom":
        return m.moveTo(m.keys().length - 1);
      case "pageDown":
        return m.page(1);
      case "pageUp":
        return m.page(-1);
      case "filter":
      case "command":
        return setPrompt(a === "filter" ? "/" : ":");
      case "select": {
        const k = m.selectedKey();
        if (pickerOpen() && k !== undefined) switchNs(k);
        return; // drill-down arrives in M1
      }
      case "escape":
        if (m.filter()) m.setFilter("");
        else if (pickerOpen()) closePicker();
        else setFlash(null);
        return;
      case "wide":
        return m.setWide(!m.wide());
      case "help":
        return setHelpOpen(true);
    }
  }

  function onKeyDown(e: KeyboardEvent) {
    const a = actionFor(e);
    if (!a || prompt()) return;
    if (helpOpen()) {
      if (a === "escape" || a === "help") {
        e.preventDefault();
        setHelpOpen(false);
        focusGrid();
      }
      return;
    }
    e.preventDefault();
    act(a);
  }
  document.addEventListener("keydown", onKeyDown);
  onCleanup(() => document.removeEventListener("keydown", onKeyDown));

  const title = (m: TableModel) => {
    const shown = m.keys().length;
    const total = m.total();
    return shown === total ? `[${total}]` : `[${shown}/${total}]`;
  };

  return (
    <div class="app">
      <Header
        cluster={location.host}
        me={me()}
        ns={route().ns}
        resource={route().resource}
        conn={ws.state()}
        retryAt={ws.retryAt()}
      />
      <Show when={prompt()} keyed>
        {(kind) => (
          <Prompt
            kind={kind}
            initial={kind === "/" ? untrack(() => active().filter()) : ""}
            onInput={kind === "/" ? (v) => active().setFilter(v) : undefined}
            onSubmit={(v) => {
              closePrompt();
              if (kind === ":") runCommand(v);
            }}
            onCancel={() => {
              if (kind === "/") active().setFilter("");
              closePrompt();
            }}
          />
        )}
      </Show>
      <main class="frame">
        <div class="frame-title">
          <span class="t-name">{info()?.title ?? route().resource}</span>(<span class="t-ns">{route().ns}</span>)
          <span class="t-count">{title(main)}</span>
          <Show when={main.filter()}>
            <span class="t-filter"> &lt;/{main.filter()}&gt;</span>
          </Show>
        </div>
        <Show when={meErr()}>
          <div class="banner err" role="alert">
            Cannot reach the w9s API: {meErr()}
          </div>
        </Show>
        <Show when={main.error()}>
          {(err) => (
            <div class="banner err" role="alert">
              {err().code ? `${err().code}: ` : ""}
              {err().message} — use :pods to retry
            </div>
          )}
        </Show>
        <Show when={main.loading() && !meErr() && !main.error()}>
          <div class="banner info" role="status">
            Loading… {main.total() > 0 ? `${main.total()} rows` : ""}
          </div>
        </Show>
        <VirtualTable model={main} id={MAIN_GRID} label={`${info()?.title ?? route().resource} in ${route().ns}`} />
      </main>
      <footer class="footer">
        <span class="crumb">{route().ns}</span>
        <span class="crumb crumb-active">{route().resource}</span>
        <Show when={flash()}>
          {(f) => (
            <span class={`flash flash-${f().level}`} role={f().level === "err" ? "alert" : "status"}>
              {f().text}
            </span>
          )}
        </Show>
        <Show when={ws.lastError()}>
          <span class="flash flash-err">{ws.lastError()}</span>
        </Show>
      </footer>
      <Show when={pickerOpen()}>
        <div class="overlay" role="dialog" aria-modal="true" aria-labelledby="ns-title">
          <div class="dialog dialog-ns">
            <div class="dialog-title" id="ns-title">
              Namespaces <span class="t-count">{title(picker)}</span>
              <Show when={picker.filter()}>
                <span class="t-filter"> &lt;/{picker.filter()}&gt;</span>
              </Show>
            </div>
            <Show when={picker.error()}>
              {(err) => (
                <div class="banner err" role="alert">
                  {err().message}
                </div>
              )}
            </Show>
            <VirtualTable model={picker} id={NS_GRID} label="Namespaces" onActivate={switchNs} />
            <div class="dialog-foot">&lt;Enter&gt; switch · &lt;/&gt; filter · &lt;Esc&gt; close</div>
          </div>
        </div>
      </Show>
      <Show when={helpOpen()}>
        <Help
          onClose={() => {
            setHelpOpen(false);
            focusGrid();
          }}
        />
      </Show>
    </div>
  );
}
