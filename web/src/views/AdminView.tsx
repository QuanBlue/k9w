// :admin — the admin console (local mode) for members of k9w:super-admin: a sidebar of sections
// (Users, Audit log, Security, Server, AI, Alerts, Clusters, Statistics, Backup) and the section on the right, inside the main frame.
// A k9w cluster admin sees Users, Audit log, Clusters and Statistics, for its clusters; the server enforces that too.
// 1-9 jump to a section, Tab moves between the sidebar and the content, j/k move in the
// sidebar. The section registers its keys with the console (not with the app), which adds
// its own: the console is the one view the app knows. Routes: /ns/_/admin/<section>.

import { createEffect, createSignal, For, Match, onCleanup, onMount, Show, Switch, type JSX } from "solid-js";
import { adminRoute, sectionsFor, stepSection, type AdminSection } from "../admin";
import { adminDenied, isAdmin, isSuperAdmin } from "../api";
import type { AiKeep } from "../ai/admin/keep";
import { Banner, Frame } from "../components/Frame";
import type { Hint } from "../components/Header";
import type { Binding, KeyCtx } from "../keys";
import { AuditView } from "./AuditView";
import { ClustersView } from "./ClustersView";
import { EnvCtx, useEnv, type Env, type ViewHandle } from "./env";
import { StatsSection } from "./StatsView";
import { SecuritySection } from "./SecuritySection";
import { PendingBanner, SettingsOverlays, SettingsSection } from "./SettingsView";
import { createSettingsStore } from "./settingsStore";
import { UsersView } from "./UsersView";
import { Splitter } from "../components/Splitter";
import { lazyView } from "../components/Lazy";

// The AI section (providers, keys, limits) is its own chunk, fetched when an admin opens it.
const AdminAI = lazyView(() => import("../ai/admin/AdminAI"), "AI", "the AI section");

// The Backup section (export, import and restore) is its own chunk as well.
const BackupSection = lazyView(() => import("./backup/BackupSection"), "Backup", "the Backup section");

// The Alerts section (the Telegram group and the rules) too.
const AlertsSection = lazyView(() => import("./alerts/AlertsSection"), "Alerts", "the Alerts section");

export function AdminView(props: { section: AdminSection }): JSX.Element {
  const env = useEnv();
  return (
    <Show when={isAdmin(env.me)} fallback={<Denied />}>
      <Console section={() => props.section} />
    </Show>
  );
}

function Denied(): JSX.Element {
  const env = useEnv();
  env.setView({ ctxs: ["global", "ended"], helpTitle: "Admin", act: (b) => b.action === "escape" && env.back() });
  return (
    <Frame title={{ name: "Admin" }}>
      <Banner level="err">{adminDenied(env.me)}</Banner>
    </Frame>
  );
}

/** A section a k9w cluster admin does not have (an old link or a typed route). */
function Hidden(): JSX.Element {
  const env = useEnv();
  env.setView({ ctxs: ["global"], helpTitle: "Admin", act: () => {} });
  return (
    <Frame title={{ name: "Admin" }}>
      <Banner level="err">this section is for members of k9w:super-admin; a k9w cluster admin has Users, Clusters, Alerts, Statistics and Audit log</Banner>
    </Frame>
  );
}

type Focus = "side" | "content";

function Console(props: { section: () => AdminSection }): JSX.Element {
  const env = useEnv();
  const section = props.section;
  const superAdmin = isSuperAdmin(env.me);
  const SECTIONS = sectionsFor(superAdmin);
  const shown = () => SECTIONS.some((s) => s.id === section());
  const [focus, setFocus] = createSignal<Focus>("content");
  const [child, setChild] = createSignal<ViewHandle | null>(null);
  const store = createSettingsStore(env);
  // The AI section keeps its edits while the admin looks at another section.
  const aiKeep: AiKeep = {};
  onCleanup(() => aiKeep.dispose?.());
  let side!: HTMLUListElement;
  // The sections talk to this env: the same, but their view handle comes here.
  const inner = Object.create(env, { setView: { value: (h: ViewHandle | null) => setChild(h) } }) as Env;
  // The settings are a super-admin's: a cluster admin would only be refused them.
  onMount(() => superAdmin && void store.reload());

  // Not while a dialog is open (the "unsaved changes" one a section change asks): it has the keys.
  const focusSide = () => queueMicrotask(() => !document.querySelector("[data-modal]") && side?.focus({ preventScroll: true }));
  const focusContent = () => queueMicrotask(() => document.querySelector<HTMLElement>("#main-grid, #settings-list, #aiadmin-list, #stats-root, #backup-root, #alerts-root")?.focus({ preventScroll: true }));

  function go(id: AdminSection) {
    if (id !== section()) env.router.navigate(adminRoute(id), { replace: true });
    // The section takes the focus when it opens; from the sidebar it stays in the sidebar.
    if (focus() === "side") focusSide();
  }

  function act(b: Binding, e: KeyboardEvent) {
    switch (b.action) {
      case "adminSection": {
        const s = SECTIONS[Number(e.key) - 1];
        if (s) go(s.id);
        return;
      }
      case "adminFocus":
        return focus() === "side" ? focusContent() : focusSide();
      case "adminConfirm":
        if (store.state()?.pending) void store.confirm();
        else if (store.readOnly()) env.flash("the settings come from the Helm chart: nothing to confirm", "warn");
        else env.flash("nothing is waiting for a confirmation", "warn");
        return;
    }
    if (focus() !== "side") return child()?.act(b, e);
    switch (b.action) {
      case "down":
        return go(stepSection(section(), 1, SECTIONS));
      case "up":
        return go(stepSection(section(), -1, SECTIONS));
      case "pageDown":
      case "bottom":
        return go(SECTIONS[SECTIONS.length - 1]!.id);
      case "pageUp":
      case "top":
        return go(SECTIONS[0]!.id);
      case "select":
        return focusContent();
      case "escape":
        return env.back();
    }
  }

  const numHints = (): Hint[] => SECTIONS.map((s, i) => ({ key: String(i + 1), label: s.title, num: true, press: String(i + 1), active: s.id === section() }));

  createEffect(() => {
    const c = child();
    const onSide = focus() === "side";
    const ctxs: KeyCtx[] = onSide ? ["global", "nav", "admin", "adminSide"] : [...(c?.ctxs ?? ["global"]), "admin"];
    env.setView({
      ctxs,
      labels: onSide ? { select: "Open" } : c?.labels,
      infos: onSide ? undefined : c?.infos,
      helpTitle: onSide ? "Admin" : (c?.helpTitle ?? "Admin"),
      act,
      filter: onSide ? undefined : c?.filter,
      numHints: numHints(),
      hidden: onSide ? undefined : c?.hidden,
      panes: { count: 2, current: () => (focus() === "side" ? 0 : 1), go: (i) => (i === 0 ? focusSide() : focusContent()) },
    });
  });

  return (
    <div
      class="admin"
      onFocusIn={(e) => setFocus((e.target as HTMLElement).closest(".admin-side") ? "side" : "content")}
    >
      <aside class="frame admin-side" aria-label="Admin sections">
        <div class="side-title" aria-hidden="true">
          <span class="t-name">Admin</span>
        </div>
        <ul id="admin-side" ref={side} class="side-list" tabindex="0" role="listbox" aria-label="Admin sections" aria-activedescendant={`side-${section()}`}>
          <For each={SECTIONS}>
            {(s, i) => (
              <li id={`side-${s.id}`} role="option" aria-selected={s.id === section()} class="side-item" classList={{ active: s.id === section() }} onClick={() => go(s.id)}>
                <span class="side-mark" aria-hidden="true">
                  ▶
                </span>
                <span class="side-num">{i() + 1}</span>
                <span class="side-name">{s.title}</span>
                <span class="side-mark" aria-hidden="true">
                  ◀
                </span>
              </li>
            )}
          </For>
        </ul>
        <p class="side-hint">
          <b>&lt;tab&gt;</b> ⇄ content
        </p>
      </aside>
      <Splitter storeKey="k9w.adminSideWidth" edge="start" cssVar="--side-w" minSized={22} minOther={30} label="Sidebar width" />
      <div class="admin-main">
        <PendingBanner store={store} />
        <EnvCtx.Provider value={inner}>
          <Switch>
            <Match when={!shown()}>
              <Hidden />
            </Match>
            <Match when={section() === "users"}>
              <UsersView />
            </Match>
            <Match when={section() === "audit"}>
              <AuditView />
            </Match>
            <Match when={section() === "security"}>
              <SecuritySection store={store} />
            </Match>
            <Match when={section() === "server"}>
              <SettingsSection store={store} section="server" />
            </Match>
            <Match when={section() === "clusters"}>
              <ClustersView store={store} />
            </Match>
            <Match when={section() === "stats"}>
              <StatsSection />
            </Match>
            <Match when={section() === "alerts"}>
              <AlertsSection />
            </Match>
            <Match when={section() === "backup"}>
              <BackupSection />
            </Match>
            <Match when={section() === "ai"}>
              <AdminAI keep={aiKeep} />
            </Match>
          </Switch>
        </EnvCtx.Provider>
      </div>
      <SettingsOverlays store={store} />
    </div>
  );
}
