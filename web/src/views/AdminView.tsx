// :admin — the admin console (local mode) for members of k9w:super-admin: a sidebar of sections
// (Users, Audit log, Security, Server, AI, Alerts, Clusters, Statistics, Backup) and the section on the right, inside the main frame.
// A k9w cluster admin sees Users, Audit log, Clusters and Statistics, for its clusters; the server enforces that too.
// 1-9 jump to a section, Tab moves between the sidebar and the content, j/k move in the
// sidebar. The section registers its keys with the console (not with the app), which adds
// its own: the console is the one view the app knows. Routes: /ns/_/admin/<section>.

import { createEffect, Match, on, onCleanup, Show, Switch, type JSX } from "solid-js";
import { adminRoute, sectionsFor, stepSection, type AdminSection } from "../admin";
import { adminDenied, isAdmin, isSuperAdmin } from "../api";
import type { AiKeep } from "../ai/admin/keep";
import { Banner, Frame } from "../components/Frame";
import { SideConsole } from "../components/SideConsole";
import { AuditView } from "./AuditView";
import { ClustersView } from "./ClustersView";
import { useEnv } from "./env";
import { StatsSection } from "./StatsView";
import { SecuritySection } from "./SecuritySection";
import { PendingBanner, SettingsOverlays, SettingsSection } from "./SettingsView";
import { createSettingsStore } from "./settingsStore";
import { UsersView } from "./UsersView";
import { lazyView } from "../components/Lazy";

// The AI section (providers, keys, limits) is its own chunk, fetched when an admin opens it.
const AdminAI = lazyView(() => import("../ai/admin/AdminAI"), "AI", "the AI section");

// The Backup section (export, import and restore) is its own chunk as well.
const BackupSection = lazyView(() => import("./backup/BackupSection"), "Backup", "the Backup section");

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
  env.setView({ ctxs: ["global", "ended"], helpTitle: "Admin", act: (b, e) => b.action === "escape" && e.key !== "Enter" && env.back() });
  return (
    <Frame title={{ name: "Admin" }}>
      <Banner level="err">this section is for members of k9w:super-admin; a k9w cluster admin has Users, Clusters, Statistics and Audit log</Banner>
    </Frame>
  );
}

function Console(props: { section: () => AdminSection }): JSX.Element {
  const env = useEnv();
  const section = props.section;
  const superAdmin = isSuperAdmin(env.me);
  const SECTIONS = sectionsFor(superAdmin);
  const shown = () => SECTIONS.some((s) => s.id === section());
  const store = createSettingsStore(env);
  // The AI section keeps its edits while the admin looks at another section.
  const aiKeep: AiKeep = {};
  onCleanup(() => aiKeep.dispose?.());
  // Re-read Security on entry because another Admin section can enable the scan.
  createEffect(on(section, (active, previous) => {
    if (superAdmin && (previous === undefined || active === "security")) void store.reload();
  }));

  return (
    <SideConsole
      title="Admin"
      ariaLabel="Admin sections"
      sideId="admin-side"
      storeKey="k9w.adminSideWidth"
      sections={() => SECTIONS}
      section={section}
      routeOf={adminRoute}
      step={(from, delta, list) => stepSection(from, delta, list as typeof SECTIONS)}
      sectionAction="adminSection"
      focusAction="adminFocus"
      ctx="admin"
      sideCtx="adminSide"
      contentSelector="#main-grid, #settings-list, #aiadmin-list, #stats-root, #backup-root"
      onExtraAct={(b) => {
        if (b.action !== "adminConfirm") return false;
        if (store.state()?.pending) void store.confirm();
        else if (store.readOnly()) env.flash("the settings come from the Helm chart: nothing to confirm", "warn");
        else env.flash("nothing is waiting for a confirmation", "warn");
        return true;
      }}
      beforeMain={<PendingBanner store={store} />}
      afterMain={<SettingsOverlays store={store} />}
    >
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
        <Match when={section() === "backup"}>
          <BackupSection />
        </Match>
        <Match when={section() === "ai"}>
          <AdminAI keep={aiKeep} settingsStore={store} />
        </Match>
      </Switch>
    </SideConsole>
  );
}
