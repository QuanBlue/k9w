// The app shell once signed in: header, prompt, the active view, crumbs and
// flash line, help. Views register a ViewHandle that drives key dispatch.

import { createEffect, createMemo, createSignal, For, lazy, Match, on, onCleanup, onMount, Show, Suspense, Switch, untrack, type JSX } from "solid-js";
import { changePassword, errorText, getNamespaces, getResources, isAdmin, logout, logoutAll, type Me } from "./api";
import { ChangePasswordDialog } from "./components/AccountDialogs";
import { completions, parseCommand } from "./command";
import { Header, hintsFrom, type Hint, type Usage } from "./components/Header";
import { loadHistory, push, saveHistory } from "./components/pulse";
import { Help } from "./components/Help";
import { About } from "./components/About";
import { Banner, Frame } from "./components/Frame";
import { Prompt } from "./components/Prompt";
import { crumbsFor } from "./crumbs";
import { drillsToPods, enterAction } from "./drill";
import { favourites, useNamespace } from "./favs";
import { finishStepUp } from "./auth/stepup";
import { bindingFor, bindingsFor, isTypingTarget } from "./keys";
import { isHelmRes } from "./helm";
import { FALLBACK, Registry, type ResourceInfo } from "./resources";
import { ALL_NS, CLUSTER_NS, formatRoute, type Router } from "./router";
import { autoPair, describeTheme, setTheme } from "./theme";
import { themeById } from "./themes";
import { ThemePicker } from "./components/ThemePicker";
import { EnvCtx, type Env, type FlashLevel, type ViewHandle } from "./views/env";
import { LogsView } from "./views/LogsView";
import { ShellView } from "./views/ShellView";
import { ContainersList, ResourceList } from "./views/TableView";
import { EditView } from "./views/EditView";
import { HelmHistory } from "./views/HelmHistory";
import { AdminView } from "./views/AdminView";
import { adminRoute, adminSpec, type AdminSection } from "./admin";
import { TextView, type TextKind } from "./views/TextView";
import type { WsClient } from "./ws/client";

// The guide is text only a newcomer needs: its own chunk, fetched on first ":guide".
const Guide = lazy(() => import("./guide/Guide"));
const GUIDE_SEEN = "k9w.guide.seen";

type Flash = { text: string; level: FlashLevel };
/** How long a flash message stays; a bar under it counts down the same time. */
const FLASH_MS = 5_000;

type ViewSpec =
  | { kind: "loading" }
  | { kind: "error"; message: string }
  | { kind: "list"; res: ResourceInfo }
  | { kind: "drill"; res: ResourceInfo }
  | { kind: "containers" }
  | { kind: "text"; res: ResourceInfo; text: TextKind }
  | { kind: "edit"; res: ResourceInfo }
  | { kind: "helmhist"; res: ResourceInfo }
  | { kind: "admin"; section: AdminSection }
  | { kind: "logs" }
  | { kind: "shell" };

export interface AppProps {
  router: Router;
  ws: WsClient;
  me: Me;
  onLoggedOut: () => void;
}

export function App(props: AppProps): JSX.Element {
  const { router, ws } = props;
  const route = router.route;
  const [reg, setReg] = createSignal<Registry | null>(null);
  const [view, setView] = createSignal<ViewHandle | null>(null);
  const [prompt, setPrompt] = createSignal<":" | "/" | null>(null);
  const [helpOpen, setHelpOpen] = createSignal(false);
  const [guideOpen, setGuideOpen] = createSignal(false);
  const [aboutOpen, setAboutOpen] = createSignal(false);
  const [pwOpen, setPwOpen] = createSignal(false);
  const [themeOpen, setThemeOpen] = createSignal(false);
  const [fullScreen, setFullScreen] = createSignal(false);
  const [usage, setUsage] = createSignal<Usage>({ cpu: null, mem: null });
  // Header CPU/MEM; the client re-sends the request after a reconnect.
  const [usageHistory, setUsageHistory] = createSignal<Usage[]>(loadHistory<Usage>());
  const stopStats = ws.stats((f) => {
    const u = f.t === "stats" ? { cpu: f.cpu, mem: f.mem } : { cpu: null, mem: null };
    setUsage(u);
    setUsageHistory((h) => push(h, u));
    saveHistory(usageHistory());
  });
  onCleanup(stopStats);
  const [flash, setFlashSig] = createSignal<Flash | null>(null);
  const [nsNames, setNsNames] = createSignal<string[]>([]);
  const [lastNs, setLastNs] = createSignal(route().ns === CLUSTER_NS ? "default" : route().ns);
  const cursors = new Map<string, { ns: string; name: string }>();

  let flashTimer: ReturnType<typeof setTimeout> | undefined;
  function setFlash(text: string, level: FlashLevel = "info") {
    clearTimeout(flashTimer);
    setFlashSig({ text, level });
    flashTimer = setTimeout(() => setFlashSig(null), FLASH_MS);
  }
  onCleanup(() => clearTimeout(flashTimer));

  onMount(async () => {
    ws.start();
    try {
      setReg(new Registry(await getResources()));
    } catch (e) {
      setReg(new Registry(FALLBACK));
      setFlash(`API discovery failed, only pods and namespaces are available: ${errorText(e)}`, "err");
    }
    // A first visit gets one pointer to the guide.
    try {
      if (!flash() && !localStorage.getItem(GUIDE_SEEN)) {
        setFlash("new to k9w? :guide opens the user guide, ? the keys of this view");
        localStorage.setItem(GUIDE_SEEN, "1");
      }
    } catch {
      // no storage: no hint
    }
  });

  createEffect(
    on(route, (r) => {
      if (r.ns !== CLUSTER_NS) setLastNs(r.ns);
      if (r.ns !== CLUSTER_NS && r.ns !== ALL_NS) useNamespace(r.ns);
    }),
  );

  // Canonicalise the URL against discovery and pick the view.
  const spec = createMemo<ViewSpec>(() => {
    const rg = reg();
    const r = route();
    if (!rg) return { kind: "loading" };
    // The admin console is not a Kubernetes resource: /ns/_/admin/<section> (/ns/_/users is its old address).
    const adm = adminSpec(r);
    if (adm?.kind === "redirect") {
      queueMicrotask(() => router.navigate(adm.route, { replace: true }));
      return { kind: "loading" };
    }
    if (adm?.kind === "error") return adm;
    if (adm) return adm;
    const hit = rg.byUrlName(r.resource) ?? (() => {
      const x = rg.resolve(r.resource);
      return x && "ok" in x ? x.ok : undefined;
    })();
    if (!hit) return { kind: "error", message: `unknown resource "${r.resource}"; try :pods or check :help` };
    const fixNs = hit.namespaced ? (r.ns === CLUSTER_NS ? untrack(lastNs) : r.ns) : CLUSTER_NS;
    if (hit.urlName !== r.resource || fixNs !== r.ns) {
      if (r.name !== undefined && hit.namespaced && r.ns === CLUSTER_NS) {
        return { kind: "error", message: `${hit.resource} are namespaced: the URL needs a namespace instead of "_"` };
      }
      queueMicrotask(() => router.navigate({ ...r, ns: fixNs, resource: hit.urlName }, { replace: true }));
      return { kind: "loading" };
    }
    if (r.name === undefined) return { kind: "list", res: hit };
    if (hit.namespaced && r.ns === ALL_NS) return { kind: "error", message: "an object view needs a namespace, not _all" };
    const isPod = hit.group === "" && hit.resource === "pods";
    const v = r.view;
    if (isHelmRes(hit)) {
      // A release: describe is its notes, yaml its manifest (k9s), plus history and values.
      switch (v) {
        case undefined:
          queueMicrotask(() => router.navigate({ ...r, view: "history" }, { replace: true }));
          return { kind: "loading" };
        case "describe":
          return { kind: "text", res: hit, text: "notes" };
        case "yaml":
          return { kind: "text", res: hit, text: "manifest" };
        case "values":
          return { kind: "text", res: hit, text: "values" };
        case "history":
          return { kind: "helmhist", res: hit };
        default:
          return { kind: "error", message: `"${v}" is not available for Helm releases` };
      }
    }
    if (!v) {
      const a = enterAction(hit);
      queueMicrotask(() => router.navigate({ ...r, view: a === "containers" ? "containers" : a === "pods" ? "pods" : "describe" }, { replace: true }));
      return { kind: "loading" };
    }
    switch (v) {
      case "describe":
      case "yaml":
        return { kind: "text", res: hit, text: v };
      case "pods":
        return drillsToPods(hit) ? { kind: "drill", res: hit } : { kind: "error", message: `${hit.resource} do not drill down to pods` };
      case "containers":
        return isPod ? { kind: "containers" } : { kind: "error", message: "containers exist only for pods" };
      case "logs":
        return isPod ? { kind: "logs" } : { kind: "error", message: "logs exist only for pods" };
      case "shell":
        return isPod ? { kind: "shell" } : { kind: "error", message: "a shell exists only for pods" };
      case "edit":
        return { kind: "edit", res: hit };
      case "history":
      case "values":
        return { kind: "error", message: `${v} exists only for Helm releases (:helm)` };
      case "decode":
        return hit.group === "" && hit.resource === "secrets" ? { kind: "text", res: hit, text: "decode" } : { kind: "error", message: "decode exists only for Secrets" };
    }
  });

  const env: Env = {
    ws,
    get reg() {
      return reg() ?? new Registry(FALLBACK);
    },
    router,
    me: props.me,
    currentNs: lastNs,
    flash: setFlash,
    back,
    setView,
    setFullScreen,
    rememberCursor: (path, ns, name) => cursors.set(path, { ns, name }),
    recallCursor: (path) => cursors.get(path),
  };

  /** Esc at the top of the stack (a view opened with :, 0-9 or a link) has nowhere to go. */
  function back() {
    if (router.back()) return;
    setFlash("top level: Esc has nothing to go back to. Open a view with :<resource>, or use the browser Back button", "warn");
  }

  async function doLogout(all: boolean) {
    if (props.me.mode !== "local") {
      setFlash("dev mode has no login, so there is nothing to sign out of", "warn");
      return;
    }
    try {
      await (all ? logoutAll() : logout());
    } catch (e) {
      setFlash(`sign out failed: ${errorText(e)}`, "err");
      return;
    }
    props.onLoggedOut();
  }

  function switchNs(ns: string) {
    const r = route();
    const rg = reg();
    const cur = rg?.byUrlName(r.resource);
    const target = cur && cur.namespaced && r.name === undefined ? cur.urlName : "pods";
    router.navigate({ ns: ns === "" ? ALL_NS : ns, resource: target });
  }

  function runCommand(text: string) {
    const rg = reg();
    if (!rg) return;
    const c = parseCommand(text, rg);
    if (!c) return;
    switch (c.kind) {
      case "resource": {
        const ns = !c.res.namespaced ? CLUSTER_NS : c.ns !== undefined ? (c.ns === "" ? ALL_NS : c.ns) : lastNs();
        router.navigate({ ns, resource: c.res.urlName });
        return;
      }
      case "ns":
        if (c.name !== undefined) switchNs(c.name);
        else router.navigate({ ns: CLUSTER_NS, resource: rg.byGroupResource("", "namespaces")?.urlName ?? "namespaces" });
        return;
      case "help":
        setHelpOpen(true);
        return;
      case "about":
        setAboutOpen(true);
        return;
      case "guide":
        setGuideOpen(true);
        return;
      case "admin":
        if (!isAdmin(props.me)) {
          setFlash(props.me.mode === "local" ? "the admin console is for members of k9w:admin" : "dev mode has no accounts, audit log or settings to manage", "warn");
          return;
        }
        // Inside the console a section change replaces the entry, so Esc still leaves the console.
        router.navigate(adminRoute(c.section), route().resource === "admin" ? { replace: true } : { child: true });
        return;
      case "passwd":
        if (props.me.mode !== "local") {
          setFlash("dev mode has no login, so there is no password to change", "warn");
          return;
        }
        setPwOpen(true);
        return;
      case "quit":
        setFlash("k9w runs in a browser tab: close the tab to quit (use :logout to sign out)", "warn");
        return;
      case "logout":
        void doLogout(c.all);
        return;
      case "theme": {
        if (!c.id) return void setThemeOpen(true);
        const pair = { ...autoPair() };
        for (const a of c.auto ?? []) pair[themeById(a)!.scheme] = a;
        setTheme(c.id, pair);
        setFlash(`theme: ${describeTheme()}`);
        return;
      }
      case "error":
        setFlash(c.message, "err");
        return;
    }
  }

  function focusView() {
    queueMicrotask(() => {
      const el = document.querySelector<HTMLElement>("#main-grid, #settings-list, .text-view, .log-view, .picker-list, .editor-host .cm-content");
      el?.focus({ preventScroll: true });
    });
  }

  /** Counts opened prompts, so a close scheduled for one never closes the next. */
  let promptGen = 0;
  function openPrompt(kind: ":" | "/") {
    if (kind === ":") getNamespaces().then(setNsNames, () => {});
    promptGen++;
    setPrompt(kind);
  }

  function closePrompt(cancel: boolean) {
    const kind = prompt();
    if (!kind) return;
    if (cancel && kind === "/") view()?.filter?.set("");
    setPrompt(null);
  }

  // Closing the prompt moves the frame up; on a mouse click, wait for the button to be
  // released so the click lands on what was under the pointer when it was pressed.
  let pointerHeld = false;
  const onPointer = (e: PointerEvent) => (pointerHeld = e.type === "pointerdown");
  window.addEventListener("pointerdown", onPointer, true);
  window.addEventListener("pointerup", onPointer, true);
  onCleanup(() => {
    window.removeEventListener("pointerdown", onPointer, true);
    window.removeEventListener("pointerup", onPointer, true);
  });
  function leavePrompt() {
    // The input also blurs as it is removed on Enter; by the time this runs, ":" may
    // already have opened the next prompt, which must stay open.
    const gen = promptGen;
    const close = () => setTimeout(() => gen === promptGen && closePrompt(false));
    if (pointerHeld) window.addEventListener("pointerup", close, { once: true });
    else close();
  }

  function onKeyDown(e: KeyboardEvent) {
    if (e.defaultPrevented) return;
    // The step-up form handles its own keys; Esc from anywhere else in the page cancels it.
    if (document.querySelector("[data-stepup]")) {
      if (e.key === "Escape") {
        e.preventDefault();
        finishStepUp(false);
      }
      return;
    }
    if (document.querySelector("[data-modal]")) return; // a confirmation dialog handles its own keys
    if (themeOpen()) return; // the picker handles its own keys
    if (guideOpen()) return; // so does the guide
    if (prompt()) {
      // Normally the prompt's input has focus and handles keys. If focus is elsewhere, Esc closes it.
      if (e.key === "Escape" && !isTypingTarget(e.target)) {
        e.preventDefault();
        closePrompt(true);
        focusView();
      }
      return;
    }
    const v = view();
    if (helpOpen()) {
      if (e.key === "Escape" || e.key === "?" || e.key === "q") {
        e.preventDefault();
        setHelpOpen(false);
        focusView();
      } else if (e.key === "g" && !e.ctrlKey && !e.metaKey && !e.altKey) {
        e.preventDefault();
        setHelpOpen(false);
        setGuideOpen(true);
      }
      return;
    }
    if (!v) return;
    const b = bindingFor(e, v.ctxs);
    if (!b) return;
    e.preventDefault();
    if (b.action === "command") return openPrompt(":");
    if (b.action === "help") return setHelpOpen(true);
    if (b.action === "filter" && v.filter) return openPrompt("/");
    v.act(b, e);
  }
  document.addEventListener("keydown", onKeyDown);
  onCleanup(() => document.removeEventListener("keydown", onKeyDown));

  /**
   * A click on a key hint or toolbar button: the same key, sent through the same
   * path as the keyboard, so mouse and keys can never do different things.
   */
  function press(key: string) {
    const ctrl = key.startsWith("C-");
    const shift = key.startsWith("C-S-");
    const k = ctrl ? key.slice(shift ? 4 : 2) : key;
    document.dispatchEvent(new KeyboardEvent("keydown", { key: k, ctrlKey: ctrl, shiftKey: shift || (k.length === 1 && k !== k.toLowerCase()), bubbles: true, cancelable: true }));
  }

  const ctxs = () => view()?.ctxs ?? [];
  const nsHints = createMemo<Hint[]>(() => {
    if (!ctxs().includes("nsKeys")) return [];
    const cur = route().ns;
    return favourites().map((ns, i) => ({ key: String(i), label: ns === "" ? "all" : ns, num: true, press: String(i), active: (ns === "" ? ALL_NS : ns) === cur }));
  });
  const hints = createMemo(() => hintsFrom(bindingsFor(ctxs()), view()?.labels, view()?.hidden));

  const connText = () => {
    const s = ws.state();
    if (s === "open") return "";
    if (s === "connecting") return "connecting…";
    return "offline, reconnecting…";
  };

  return (
    <EnvCtx.Provider value={env}>
      <div class="app" classList={{ full: fullScreen() }}>
        <Header me={props.me} usage={usage()} usageHistory={usageHistory()} nsHints={view()?.numHints ?? nsHints()} hints={hints()} onLogout={() => void doLogout(false)} onPress={press} />
        <Show when={prompt()} keyed>
          {(kind) => (
            <Prompt
              kind={kind}
              label={kind === "/" ? view()?.filter?.label : undefined}
              initial={kind === "/" ? (untrack(() => view()?.filter?.value()) ?? "") : ""}
              suggest={kind === ":" ? (v) => (reg() ? completions(v, reg()!, nsNames()) : []) : undefined}
              onInput={kind === "/" ? (v) => view()?.filter?.set(v) : undefined}
              onSubmit={(v) => {
                setPrompt(null);
                focusView();
                if (kind === ":") runCommand(v);
              }}
              onCancel={() => {
                closePrompt(true);
                focusView();
              }}
              onLeave={leavePrompt}
            />
          )}
        </Show>
        {/* The admin console keeps its sidebar and focus when its section changes. */}
        <Show when={spec().kind === "admin" ? "admin" : formatRoute(route()) + "|" + spec().kind} keyed>
          {(_key) => (
            <Switch>
              <Match when={spec().kind === "loading"}>
                <Frame title={{ name: "k9w" }}>
                  <Banner level="info">Loading resources…</Banner>
                </Frame>
              </Match>
              <Match when={spec().kind === "error" && (spec() as { message: string }).message}>
                {(msg) => <ErrorView message={msg()} setView={setView} back={back} />}
              </Match>
              <Match when={spec().kind === "list" && (spec() as { res: ResourceInfo }).res}>
                {(res) => <ResourceList route={untrack(route)} res={res()} />}
              </Match>
              <Match when={spec().kind === "drill" && (spec() as { res: ResourceInfo }).res}>
                {(res) => <ResourceList route={untrack(route)} res={res()} />}
              </Match>
              <Match when={spec().kind === "containers"}>
                <ContainersList route={untrack(route)} />
              </Match>
              <Match when={spec().kind === "text" && (spec() as { res: ResourceInfo; text: TextKind })}>
                {(s) => <TextView route={untrack(route)} res={s().res} kind={s().text} />}
              </Match>
              <Match when={spec().kind === "edit" && (spec() as { res: ResourceInfo }).res}>
                {(res) => <EditView route={untrack(route)} res={res()} />}
              </Match>
              <Match when={spec().kind === "admin" && (spec() as { section: AdminSection })}>{(s) => <AdminView section={s().section} />}</Match>
              <Match when={spec().kind === "helmhist"}>
                <HelmHistory route={untrack(route)} />
              </Match>
              <Match when={spec().kind === "logs"}>
                <LogsView route={untrack(route)} />
              </Match>
              <Match when={spec().kind === "shell"}>
                <ShellView route={untrack(route)} />
              </Match>
            </Switch>
          )}
        </Show>
        <footer class="footer">
          <nav class="crumbs" aria-label="Breadcrumbs">
            <For each={crumbsFor(router.loc())}>
              {(c, i) => (
                <button
                  type="button"
                  class="crumb"
                  classList={{ "crumb-active": i() === crumbsFor(router.loc()).length - 1 }}
                  aria-current={i() === crumbsFor(router.loc()).length - 1 ? "page" : undefined}
                  tabindex="-1"
                  onClick={() => c.at >= 0 && router.popTo(c.at)}
                >
                  &lt;{c.label}&gt;
                </button>
              )}
            </For>
          </nav>
          <div class="footer-row">
            <Toolbar
              canFilter={!!view()?.filter}
              onPress={press}
              onTheme={() => setThemeOpen(true)}
              onGuide={() => setGuideOpen(true)}
              onAbout={() => setAboutOpen(true)}
              onAdmin={isAdmin(props.me) ? () => runCommand("admin") : undefined}
            />
            <Show when={props.me.mode === "local"}>
              <button
                type="button"
                class="tool tool-logout"
                tabindex="-1"
                title={`Sign out ${props.me.username} (:logout)`}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => void doLogout(false)}
              >
                Logout {props.me.username}
              </button>
            </Show>
          </div>
          <div class="status-line">
            {/* Keyed: a new message re-creates the bar, so its countdown starts again. */}
            <Show when={flash()} keyed fallback={<span class="flash" />}>
              {(f) => (
                <span class={`flash flash-${f.level}`} role={f.level === "err" ? "alert" : "status"}>
                  <span class="flash-body">
                    {f.text}
                    <i class="flash-timer" style={{ "animation-duration": `${FLASH_MS}ms` }} aria-hidden="true" />
                  </span>
                </span>
              )}
            </Show>
            <Show when={ws.lastError()}>
              <span class="flash flash-err">{ws.lastError()}</span>
            </Show>
            <span class={`conn conn-${ws.state()}`} role="status" aria-live="polite">
              {connText()}
            </span>
          </div>
        </footer>
        <Show when={pwOpen()}>
          <ChangePasswordDialog
            onCancel={() => setPwOpen(false)}
            onSubmit={async (cur, next) => {
              try {
                await changePassword(cur, next);
              } catch (e) {
                return errorText(e) === "invalid username or password" ? "the current password is not right" : errorText(e);
              }
              setPwOpen(false);
              props.onLoggedOut();
              return null;
            }}
          />
        </Show>
        <Show when={themeOpen()}>
          <ThemePicker
            onClose={(kept) => {
              setThemeOpen(false);
              if (kept) setFlash(`theme: ${describeTheme()}`);
              // Back to the terminal when a shell is open, else to the view.
              const term = document.querySelector<HTMLElement>(".term-host .xterm-helper-textarea");
              if (term) queueMicrotask(() => term.focus());
              else focusView();
            }}
          />
        </Show>
        <Show when={helpOpen()}>
          <Help
            title={view()?.helpTitle ?? ""}
            bindings={bindingsFor(ctxs())}
            labels={view()?.labels}
            hidden={view()?.hidden}
            onGuide={() => {
              setHelpOpen(false);
              setGuideOpen(true);
            }}
            onClose={() => {
              setHelpOpen(false);
              focusView();
            }}
          />
        </Show>
        <Show when={aboutOpen()}>
          <About
            me={props.me}
            onFlash={(t) => setFlash(t)}
            onClose={() => {
              setAboutOpen(false);
              focusView();
            }}
          />
        </Show>
        <Show when={guideOpen()}>
          <Suspense>
            <Guide
              onHelp={() => {
                setGuideOpen(false);
                setHelpOpen(true);
              }}
              onClose={() => {
                setGuideOpen(false);
                // Back to the terminal when a shell is open, else to the view.
                const term = document.querySelector<HTMLElement>(".term-host .xterm-helper-textarea");
                if (term) queueMicrotask(() => term.focus());
                else focusView();
              }}
            />
          </Suspense>
        </Show>
      </div>
    </EnvCtx.Provider>
  );
}

/** Buttons for the keys everyone needs, for people who do not know them yet. */
function Toolbar(props: { canFilter: boolean; onPress: (key: string) => void; onTheme: () => void; onGuide: () => void; onAbout: () => void; onAdmin?: () => void }): JSX.Element {
  const items: { label: string; title: string; run: () => void; on?: () => boolean }[] = [
    { label: "← Back", title: "Back (Esc)", run: () => props.onPress("Escape") },
    { label: ": Command", title: "Open a view, e.g. pods, deploy, svc (:)", run: () => props.onPress(":") },
    { label: "/ Filter", title: "Filter the rows (/)", run: () => props.onPress("/"), on: () => props.canFilter },
    { label: "? Help", title: "All keys of this view (?)", run: () => props.onPress("?") },
    { label: "Guide", title: "User guide: how to use k9w (:guide)", run: () => props.onGuide() },
    { label: "About", title: "About k9w: version, license, repository (:about)", run: () => props.onAbout() },
    { label: "Theme", title: "Pick a colour theme (:theme)", run: () => props.onTheme() },
    ...(props.onAdmin ? [{ label: "Admin", title: "Admin console: users, audit log, security and server settings (:admin)", run: props.onAdmin }] : []),
  ];
  return (
    <nav class="toolbar" aria-label="Toolbar">
      <For each={items}>
        {(it) => (
          <button
            type="button"
            class="tool"
            tabindex="-1"
            title={it.title}
            disabled={it.on ? !it.on() : false}
            // Keep the focus on the view, so the keyboard goes on working after a click.
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => it.run()}
          >
            {it.label}
          </button>
        )}
      </For>
    </nav>
  );
}

function ErrorView(props: { message: string; setView: (v: ViewHandle | null) => void; back: () => void }): JSX.Element {
  props.setView({
    ctxs: ["global", "ended"],
    helpTitle: "Error",
    act: (b) => b.action === "escape" && props.back(),
  });
  return (
    <Frame title={{ name: "Error" }}>
      <Banner level="err">{props.message}</Banner>
    </Frame>
  );
}
