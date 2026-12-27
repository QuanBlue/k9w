// The app shell once signed in: header, prompt, the active view, crumbs and
// flash line, help. Views register a ViewHandle that drives key dispatch.

import { CLUSTERS_CHANGED } from "./clusters";
import { createComputed, createEffect, createMemo, createSignal, ErrorBoundary, For, Match, on, onCleanup, onMount, Show, Switch, untrack, type JSX } from "solid-js";
import { ApiError, canReadSecurity, changePassword, errorText, featuresFor, featuresOf, getCanI, getNamespaces, getResources, adminDenied, isAdmin, isSecurityAdmin, isSuperAdmin, listClusters, logout, logoutAll, recentFailuresText, takeRecentFailures, type ClusterInfo, type Me } from "./api";
import { isAbortError } from "./apiProblem";
import { DEFAULT_CLUSTER } from "./cluster";
import { lazyDialog, lazyOverlay, lazyView } from "./components/Lazy";
import { CANI_RES, checkTarget, type CanIArgs } from "./cani";
import { BOOKMARKS_RES, completions, parseCommand } from "./command";
import { Header, hintsFrom, type Hint, type Usage } from "./components/Header";
import { convLinkError, linkedConv, setLinkedConv } from "./ai/convLink";
import { Message } from "./components/Message";
import { fromServer, loadHistory, push, saveHistory } from "./components/pulse";
import { Banner, Frame } from "./components/Frame";
import { createDiag, scopeOf } from "./diag";
import { prefillAssistant } from "./ai/prefill";
import { Prompt } from "./components/Prompt";
import { crumbsFor } from "./crumbs";
import { aggregatesLogs, drillsToPods, enterAction } from "./drill";
import { trafficable, xrayable } from "./nav";
import { favourites, setNamespaceLimit, setRecentCluster, useNamespace } from "./favs";
import { restrictedNamespaces } from "./access";
import { wireNs } from "./views/env";
import { finishStepUp } from "./auth/stepup";
import { enterView, stepFromView } from "./panes";
import { bindingFor, bindingsFor, isTypingTarget, type KeyCtx } from "./keys";
import { ContextMenuHost, installNativeGuard, openContextMenu, setRowMenuSource, type CtxItem } from "./components/ContextMenu";
import { rowMenuItems } from "./components/ctxmenu";
import { isHelmRes } from "./helm";
import { pressKey } from "./pressKey";
import { FALLBACK, Registry, type ResourceInfo } from "./resources";
import { ALL_CONTAINERS, ALL_NS, CLUSTER_NS, formatRoute, withoutListState, type Route, type Router } from "./router";
import { parseTableFilter } from "./filter";
import { autoPair, describeTheme, setTheme } from "./theme";
import { themeById } from "./themes";
import { EnvCtx, type Env, type FlashLevel, type ViewHandle } from "./views/env";
import { LogsView } from "./views/LogsView";
import { ShellView } from "./views/ShellView";
import { DEFAULT_FILE_MAX_BYTES, DEFAULT_MAX_SESSIONS, terminals } from "./term/sessions";
import { ContainersList, ResourceList } from "./views/TableView";
import { LoadSpinner, PendingView } from "./components/LoadSpinner";
import { isPageHidden, onVisibilityChange, restoreScrolls, retainable, RETAIN_MAX_MS, snapshotScreen, viewsLoading, viewsSlow } from "./viewLoad";
import { isRoleRes, RBAC_GROUP } from "./rbac";
import { assistantOn } from "./ai/visibility";
import { prefChanged } from "./prefsBus";
import { ALERTS_RES, OVERVIEW_BLOCKS, OVERVIEW_RES, PULSES_RES, SECURITY_RES, TERMINALS_RES, TRAFFIC_RES, XRAY_RES } from "./names";
import { deniedActions, isHistoryRes, isRestartable } from "./writes";
import { forgetLinks, PF_RES } from "./portforward";
import { RIGHTSIZING_RES } from "./rightsizing";
import { updateAvailable, UPDATE_TEXT } from "./version";
import { adminRoute, adminSpec, type AdminSection } from "./admin";
import { PROFILE_RES, profileRoute, profileSpec, type ProfileSection, type SecurityBlock } from "./profile";
import { noteLastViewedRoute } from "./startPage";
import { Splitter } from "./components/Splitter";
import { TextView, type TextKind } from "./views/TextView";
import type { WsClient } from "./ws/client";
import type { ViewContext } from "./ai/wire";
import { visible } from "./text/visible";
import { ExportJobHost } from "./securityExportJob";

// Rarely used views and dialogs are chunks of their own (components/Lazy.tsx), so that the
// first paint of a table never waits for them and they cost nothing until they are opened.
const Help = lazyDialog(
  () => import("./components/Help").then((m) => ({ default: m.Help })),
  "the help",
  (p) => p.onClose(),
  true, // "g", "?", "q" and Esc of the help are handled below, also while it loads
);
const EditView = lazyView(() => import("./views/EditView").then((m) => ({ default: m.EditView })), "Edit", "the YAML editor");
const AdminView = lazyView(() => import("./views/AdminView").then((m) => ({ default: m.AdminView })), "Admin", "the admin console");
const ProfileView = lazyView(() => import("./views/ProfileView"), "Profile", "the profile page");
const PulsesView = lazyView(() => import("./views/PulsesView").then((m) => ({ default: m.PulsesView })), "Pulses", "the Pulses dashboard");
const HelmHistory = lazyView(() => import("./views/HelmHistory").then((m) => ({ default: m.HelmHistory })), "History", "the Helm release history");
const XRayView = lazyView(() => import("./views/XRayView").then((m) => ({ default: m.XRayView })), "XRay", "the xray view");
// The cluster overview, the page k9w opens on, is a chunk too: the table chunk stays the first paint of a list.
const OverviewView = lazyView(() => import("./views/OverviewView"), "Overview", "the cluster overview");
const RulesView = lazyView(() => import("./views/RulesView").then((m) => ({ default: m.RulesView })), "Rules", "the rules view");
const ThemePicker = lazyDialog(
  () => import("./components/ThemePicker").then((m) => ({ default: m.ThemePicker })),
  "the theme picker",
  (p) => p.onClose(false),
);
const ClusterPicker = lazyDialog(
  () => import("./components/ClusterPicker").then((m) => ({ default: m.ClusterPicker })),
  "the cluster picker",
  (p) => p.onClose(),
);
const NsPicker = lazyDialog(
  () => import("./components/NsPicker").then((m) => ({ default: m.NsPicker })),
  "the namespace picker",
  (p) => p.onClose(),
);
const ChangePasswordDialog = lazyDialog(
  () => import("./components/ChangePasswordDialog").then((m) => ({ default: m.ChangePasswordDialog })),
  "the password dialog",
  (p) => p.onCancel(),
);
const About = lazyDialog(
  () => import("./components/About").then((m) => ({ default: m.About })),
  "the About dialog",
  (p) => p.onClose(),
);
const DiagPanel = lazyDialog(
  () => import("./components/DiagPanel").then((m) => ({ default: m.DiagPanel })),
  "the diagnostic panel",
  (p) => p.onClose(),
);

// The guide is text only a newcomer needs: its own chunk, fetched on first ":guide".
const Guide = lazyDialog(
  () => import("./guide/Guide"),
  "the user guide",
  (p) => p.onClose(),
);
const GUIDE_SEEN = "k9w.guide.seen";
// The assistant (panel and :ai view) is one chunk, fetched the first time it opens.
const AiHost = lazyOverlay(
  () => import("./ai/Host"),
  (p) => p.onClose(),
  () => (
    <div class="ai-dock ai-dock-panel" role="status">
      Loading the assistant…
    </div>
  ),
);
// The rollout history of a workload (h on its list) is a chunk of its own.
const RolloutHistory = lazyView(() => import("./views/RolloutHistory"), "Rollout history", "the rollout history");
// So is the change history of an object (shift-h).
const ChangeHistory = lazyView(() => import("./views/ChangeHistory"), "Change history", "the change history");
// "My API keys" (:aikeys) is another chunk: most people never open it.
const KeysDialog = lazyDialog(
  () => import("./ai/keys/KeysDialog"),
  "the API key dialog",
  (p) => p.onClose(false),
);
const CanIView = lazyView(() => import("./views/CanIView"), "CanI", "the can-i view");
// So is the list of port forwards (:pf), which only some servers offer.
const RightSizingView = lazyView(() => import("./views/RightSizingView"), "Right-sizing", "the right-sizing suggestions");
const TrafficView = lazyView(() => import("./views/TrafficView"), "Traffic", "the traffic map");
const SecurityView = lazyView(() => import("./views/SecurityView"), "Security", "the security check");
const TerminalsView = lazyView(() => import("./views/TerminalsView").then((m) => ({ default: m.TerminalsView })), "Terminals", "the terminal area");
const PortForwardsView = lazyView(() => import("./views/PortForwardsView"), "PortForwards", "the list of port forwards");
// The alerts of the cluster (:alerts) with the silence dialog are a chunk of their own.
const AlertsView = lazyView(() => import("./views/AlertsView"), "Alerts", "the alerts");
type AiMode = "off" | "panel" | "full";
// The aggregated logs of a workload's pods are their own chunk.
const MultiLogsView = lazyView(() => import("./views/MultiLogsView"), "Logs", "the logs of all pods");
// Bookmarks (the :bm list and the name dialog of shift-b) are one chunk.
const BookmarksView = lazyView(() => import("./views/BookmarksView"), "Bookmarks", "the bookmarks");
const BookmarkDialog = lazyDialog(
  () => import("./views/BookmarksView").then((m) => ({ default: m.BookmarkDialog })),
  "the bookmarks",
  (p) => p.onDone(),
);
/** Views that get the "a" key: lists, describe/YAML and logs; not account administration or profile. */
const canAssist = (ctxs: readonly KeyCtx[]) => (ctxs.includes("table") || ctxs.includes("text") || ctxs.includes("logs")) && !ctxs.includes("users") && !ctxs.includes("admin") && !ctxs.includes("profile") && !ctxs.includes("alertsview") && !ctxs.includes("securityview");

type Flash = { text: string; level: FlashLevel };
/** How long a flash message stays; a bar under it counts down the same time. */
const FLASH_MS = 5_000;
/** Warnings and errors say more, and matter more: they stay longer. */
const FLASH_ALERT_MS = 10_000;
const flashMs = (l: FlashLevel) => (l === "info" || l === "ok" ? FLASH_MS : FLASH_ALERT_MS);

type ViewSpec =
  | { kind: "loading" }
  | { kind: "error"; message: string }
  | { kind: "list"; res: ResourceInfo }
  | { kind: "drill"; res: ResourceInfo }
  | { kind: "containers" }
  | { kind: "text"; res: ResourceInfo; text: TextKind }
  | { kind: "edit"; res: ResourceInfo }
  | { kind: "helmhist"; res: ResourceInfo }
  | { kind: "rollout"; res: ResourceInfo }
  | { kind: "changes"; res: ResourceInfo }
  | { kind: "rules"; res: ResourceInfo }
  | { kind: "xray"; res: ResourceInfo }
  | { kind: "admin"; section: AdminSection }
  | { kind: "profile"; section: ProfileSection }
  | { kind: "pulses" }
  | { kind: "overview" }
  | { kind: "bookmarks" }
  | { kind: "terminals" }
  | { kind: "portforwards" }
  | { kind: "alerts" }
  | { kind: "rightsizing" }
  | { kind: "traffic" }
  | { kind: "trafficFocus"; res: ResourceInfo }
  | { kind: "security" }
  | { kind: "cani" }
  | { kind: "logs" }
  | { kind: "multilogs"; res: ResourceInfo }
  | { kind: "shell" };

export interface AppProps {
  router: Router;
  ws: WsClient;
  me: Me;
  onLoggedOut: () => void;
  /** A background call was answered 403 forbidden: the account's groups left the allowlist (the denied screen). */
  onDenied?: (e: ApiError) => void;
}

export function App(props: AppProps): JSX.Element {
  const { router, ws } = props;
  const route = router.route;
  const fallbackReg = new Registry(FALLBACK);
  const [reg, setReg] = createSignal<Registry | null>(null);
  const appCtrl = new AbortController();
  onCleanup(() => appCtrl.abort());
  const [view, setView] = createSignal<ViewHandle | null>(null);
  const [prompt, setPrompt] = createSignal<":" | "/" | null>(null);
  const [helpOpen, setHelpOpen] = createSignal(false);
  const [guideOpen, setGuideOpen] = createSignal(false);
  /** Set when the key help led to the guide: the view whose section it opens. */
  const [guideFrom, setGuideFrom] = createSignal<{ title: string; ctxs: readonly string[] }>();
  function helpToGuide() {
    setGuideFrom({ title: active()?.helpTitle ?? "", ctxs: ctxs() });
    setHelpOpen(false);
    setGuideOpen(true);
  }
  const [aboutOpen, setAboutOpen] = createSignal(false);
  const [pwOpen, setPwOpen] = createSignal(false);
  const [keysOpen, setKeysOpen] = createSignal(false);
  const [aiKeysSeq, setAiKeysSeq] = createSignal(0);
  const [profileTarget, setProfileTarget] = createSignal<{ block: SecurityBlock; seq: number } | undefined>(undefined);
  let profileTargetSeq = 0;
  const [themeOpen, setThemeOpen] = createSignal(false);
  const [diagOpen, setDiagOpen] = createSignal(false);
  // The view being bookmarked (shift-b), as it was when the key was pressed.
  const [bookmarking, setBookmarking] = createSignal<Route | null>(null);
  // The clusters the user may use (GET /api/clusters): the header's status and the :ctx picker.
  const [clusters, setClusters] = createSignal<ClusterInfo[] | null>(null);
  const [clustersErr, setClustersErr] = createSignal<string | null>(null);
  const [ctxOpen, setCtxOpen] = createSignal(false);
  const [nsOpen, setNsOpen] = createSignal(false);
  const [nsPickerNames, setNsPickerNames] = createSignal<readonly string[] | null | undefined>(undefined);
  const [fullScreen, setFullScreen] = createSignal(false);
  // The assistant: closed, docked next to the view, or the whole page.
  const [aiMode, setAiMode] = createSignal<AiMode>("off");
  const [aiFocused, setAiFocused] = createSignal(false);
  let aiLoaded = false;
  // Offered when the server has it on, the account may use it and a provider with a model is
  // set up. The newest /api/me answer counts: a provider saved in Admin → AI shows the button
  // at once (see visibility.ts).
  const aiOn = () => assistantOn(props.me);
  const forwardsOn = () => featuresOf(props.me).portForward;
  const rightSizingOn = () => featuresOf(props.me).rightsizing === true;
  const trafficMapOn = () => featuresOf(props.me).trafficmap === true;
  const securityOn = () => canReadSecurity(props.me);
  const [usage, setUsage] = createSignal<Usage>({ cpu: null, mem: null });
  // Header CPU/MEM; the client re-sends the request after a reconnect.
  const [usageHistory, setUsageHistory] = createSignal<Usage[]>(loadHistory<Usage>());
  const stopStats = ws.stats((f) => {
    const u = f.t === "stats" ? { cpu: f.cpu, mem: f.mem } : { cpu: null, mem: null };
    setUsage(u);
    const past = f.t === "stats" ? f.history : undefined;
    setUsageHistory((h) => (past ? fromServer(past, push(h, u)) : push(h, u)));
    saveHistory(usageHistory());
  });
  onCleanup(stopStats);
  // Signing out or switching clusters ends this cluster's conversation in the tab.
  const myCluster = props.me.clusterId ?? DEFAULT_CLUSTER;
  onCleanup(() => {
    if (aiLoaded) void import("./ai/store").then((m) => m.disposeAiStore(myCluster));
  });
  // The cluster diagnostic of the header, read for the namespace the view is scoped to.
  const diag = createDiag(
    () => scopeOf(route().ns),
    () => route().cluster,
  );
  const openDiag = () => {
    setDiagOpen(true);
    diag.refresh();
  };
  const [flash, setFlashSig] = createSignal<Flash | null>(null);
  const [nsNames, setNsNames] = createSignal<string[]>([]);
  const [lastNs, setLastNs] = createSignal(route().ns === CLUSTER_NS ? "default" : route().ns);
  const cursors = new Map<string, { ns: string; name: string }>();
  // A user whose roles are all namespace-scoped sees (and is sent to) its namespaces only. The
  // server and the cluster refuse the others whatever the page does.
  // Only the places the app itself sends a user to ("default", all namespaces) are moved to an allowed
  // namespace, once; a namespace the user types is tried, and the cluster's refusal is shown.
  let landed = false;
  createComputed(() => {
    const lim = restrictedNamespaces(props.me.access);
    setNamespaceLimit(lim);
    if (!lim) return;
    if (!lim.includes(untrack(lastNs))) setLastNs(lim[0]!);
    if (landed) return;
    landed = true;
    const r = route();
    if ((r.ns === ALL_NS || r.ns === "default") && !lim.includes(r.ns)) router.navigate({ ...r, ns: lim[0]!, name: undefined }, { replace: true });
  });

  let flashTimer: ReturnType<typeof setTimeout> | undefined;
  let flashAt = 0;
  function setFlash(text: string, level: FlashLevel = "info") {
    clearTimeout(flashTimer);
    flashAt = Date.now();
    setFlashSig({ text, level });
    flashTimer = setTimeout(() => setFlashSig(null), flashMs(level));
  }
  onCleanup(() => clearTimeout(flashTimer));
  // Click a toast to keep the full message open until Esc or another click.
  const [flashOpen, setFlashOpen] = createSignal<Flash | null>(null);
  function openFlash(f: Flash) {
    if (flash() === f) dismissFlash();
    setFlashOpen(f);
  }
  function dismissFlash() {
    clearTimeout(flashTimer);
    setFlashSig(null);
  }
  createEffect(() => {
    if (!flashOpen()) return;
    const esc = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      e.preventDefault();
      e.stopImmediatePropagation();
      setFlashOpen(null);
    };
    document.addEventListener("keydown", esc, true);
    onCleanup(() => document.removeEventListener("keydown", esc, true));
  });

  /** Reads the clusters again; the server answers from its cached health check, so this is cheap. */
  async function loadClusters(background = true): Promise<ClusterInfo[] | null> {
    try {
      const r = await listClusters({ background, signal: appCtrl.signal });
      setClusters(r.clusters);
      setClustersErr(null);
      return r.clusters;
    } catch (e) {
      if (isAbortError(e)) return null;
      // The first call after the groups changed is answered 403 and the session ends: say so, as /api/me does.
      if (e instanceof ApiError && e.status === 403 && e.code === "forbidden") props.onDenied?.(e);
      setClustersErr(errorText(e));
      return null;
    }
  }
  const clusterTimer = setInterval(() => {
    if (!isPageHidden()) void loadClusters();
  }, 30_000);
  onCleanup(() => clearInterval(clusterTimer));
  const offAppVisible = onVisibilityChange(() => {
    if (!isPageHidden()) void loadClusters();
  });
  onCleanup(offAppVisible);
  // An administrator changed a cluster in Admin > Clusters: show the new label, colour or name now.
  const onClustersChanged = () => void loadClusters(false);
  window.addEventListener(CLUSTERS_CHANGED, onClustersChanged);
  onCleanup(() => window.removeEventListener(CLUSTERS_CHANGED, onClustersChanged));
  // The server checks a cluster as soon as it starts; until that first answer the status is
  // "unknown". Ask again soon (not after 30 s) so the header leaves "checking…" quickly.
  let recheck: ReturnType<typeof setTimeout> | undefined;
  let rechecks = 0;
  createEffect(() => {
    const list = clusters();
    if (!list || !list.some((c) => c.status === "unknown") || rechecks >= 10) return;
    clearTimeout(recheck);
    recheck = setTimeout(() => {
      rechecks++;
      if (!isPageHidden()) void loadClusters();
    }, 1500);
  });
  onCleanup(() => clearTimeout(recheck));
  /** The cluster this page shows. */
  const clusterNow = () => props.me.clusterId ?? DEFAULT_CLUSTER;
  createComputed(() => setRecentCluster(clusterNow()));
  const clusterInfo = () => clusters()?.find((c) => c.id === clusterNow());
  // While it is unreachable, ask every few seconds, so the header recovers when it does.
  createEffect(() => {
    const status = clusterInfo()?.status;
    if (!status || status === "ok" || status === "unknown") return;
    const t = setInterval(() => {
      if (!isPageHidden()) void loadClusters();
    }, 5_000);
    onCleanup(() => clearInterval(t));
  });

  /** Switches cluster: the URL changes, and the host rebuilds the app on the new one. */
  function switchCluster(id: string) {
    if (id === clusterNow()) {
      setCtxOpen(false);
      setFlash(`already on cluster ${id}`);
      return;
    }
    setCtxOpen(false);
    router.navigate({ cluster: id, ns: CLUSTER_NS, resource: OVERVIEW_RES });
  }

  onMount(async () => {
    void loadClusters(false);
    ws.start();
    // Said before the first-visit hint, which keeps quiet while there is a message.
    const unknown = router.takeUnknownPath();
    if (unknown) setFlash(`k9w has no page "${visible(unknown).slice(0, 80)}": showing the overview`, "warn");
    try {
      setReg(new Registry(await getResources({ signal: appCtrl.signal })));
    } catch (e) {
      if (isAbortError(e)) return;
      setReg(fallbackReg);
      setFlash(`API discovery failed, only pods and namespaces are available: ${errorText(e)}`, "err");
    }
    // Failed sign-ins since the last one: the owner should know.
    const recent = takeRecentFailures();
    if (recent) setFlash(recentFailuresText(recent), "warn");
    // A first visit gets one pointer to the guide.
    try {
      if (!flash() && !localStorage.getItem(GUIDE_SEEN)) {
        setFlash("new to k9w? :guide opens the user guide, ? the keys of this view");
        localStorage.setItem(GUIDE_SEEN, "1");
        prefChanged();
      }
    } catch {
      // no storage: no hint
    }
  });

  // A namespace is looked up before it joins the quick keys, so a typo in an address does not, and its
  // empty lists can say that it is not there. When the list cannot be read, nothing is claimed.
  const [missingNs, setMissingNs] = createSignal<string | undefined>();
  let appAlive = true;
  onCleanup(() => {
    appAlive = false;
  });
  let known: Promise<readonly string[] | null> | undefined;
  // A namespace-scoped user gets its own namespaces only: that list cannot say what exists.
  const readNamespaces = () =>
    (known = restrictedNamespaces(props.me.access)
      ? Promise.resolve(null)
      : getNamespaces({ background: true, signal: appCtrl.signal }).catch(() => null));
  async function noteNamespace(ns: string) {
    let list = await (known ?? readNamespaces());
    if (!appAlive) return;
    // Made since the list was read.
    if (list && !list.includes(ns)) {
      list = await readNamespaces();
      if (!appAlive) return;
    }
    const absent = !!list && !list.includes(ns);
    if (untrack(route).ns === ns) setMissingNs(absent ? ns : undefined);
    if (!absent) useNamespace(ns);
  }
  createEffect(
    on(route, (r) => {
      noteLastViewedRoute(r);
      if (r.ns !== CLUSTER_NS) setLastNs(r.ns);
      if (r.ns !== untrack(missingNs)) setMissingNs(undefined);
      if (r.ns !== CLUSTER_NS && r.ns !== ALL_NS) void noteNamespace(r.ns);
    }),
  );

  // Canonicalise the URL against discovery and pick the view.
  // Non-Kubernetes views (admin, profile, bookmarks, overview, pulses, can-i, right-sizing,
  // port forwards) never wait for API discovery so a slow API server cannot freeze them.
  const spec = createMemo<ViewSpec>(() => {
    const r = route();
    // The admin console is not a Kubernetes resource: /ns/_/admin/<section> (/ns/_/users is its old address).
    const adm = adminSpec(r);
    if (adm?.kind === "redirect") {
      queueMicrotask(() => router.navigate(adm.route, { replace: true }));
      return { kind: "loading" };
    }
    if (adm?.kind === "error") return adm;
    if (adm) return adm;
    // The personal profile page is not a Kubernetes resource: /ns/_/k9w-profile/<section>.
    const prof = profileSpec(r, props.me.mode === "local" ? "overview" : "preferences");
    if (prof?.kind === "redirect") {
      queueMicrotask(() => router.navigate(prof.route, { replace: true }));
      return { kind: "loading" };
    }
    if (prof?.kind === "error") return prof;
    if (prof) return prof;
    // Neither are the bookmarks: /ns/_/k9w-bookmarks.
    if (r.resource === BOOKMARKS_RES) {
      return r.name === undefined ? { kind: "bookmarks" } : { kind: "error", message: "bookmarks have no object views; open them with :bm" };
    }
    // Nor is the terminal area: /ns/_/k9w-terminals (its tabs belong to no cluster).
    if (r.resource === TERMINALS_RES) {
      if (r.name !== undefined) return { kind: "error", message: "the terminals have no object views; open them with :term" };
      if (r.ns !== CLUSTER_NS) {
        queueMicrotask(() => router.navigate({ ...r, ns: CLUSTER_NS, filter: undefined, sort: undefined }, { replace: true }));
        return { kind: "loading" };
      }
      return { kind: "terminals" };
    }
    // Nor is the cluster overview: /ns/_/overview.
    if (r.resource === OVERVIEW_RES) {
      // /ns/_/overview/<block>: the detail of one block of it.
      if (r.name !== undefined && (r.view !== undefined || !OVERVIEW_BLOCKS.includes(r.name)))
        return { kind: "error", message: "the overview has no object views; open it with :overview" };
      if (r.ns !== CLUSTER_NS) {
        queueMicrotask(() => router.navigate({ ...r, ns: CLUSTER_NS, filter: undefined, sort: undefined }, { replace: true }));
        return { kind: "loading" };
      }
      return { kind: "overview" };
    }
    // The Pulses dashboard is not a Kubernetes resource either: /ns/<namespace>/pulses.
    if (r.resource === PULSES_RES) {
      if (r.name !== undefined) return { kind: "error", message: "Pulses has no object views; open it with :pulses" };
      if (r.ns === CLUSTER_NS) {
        queueMicrotask(() => router.navigate({ ...r, ns: untrack(lastNs) }, { replace: true }));
        return { kind: "loading" };
      }
      return { kind: "pulses" };
    }
    // Nor is can-i: /ns/<namespace>/can-i[/<account>].
    if (r.resource === CANI_RES) {
      if (r.view) return { kind: "error", message: "can-i has no object views; open it with :can-i" };
      if (r.ns === CLUSTER_NS || r.ns === ALL_NS) {
        const ns = untrack(lastNs);
        queueMicrotask(() => router.navigate({ ...r, ns: ns === ALL_NS ? "default" : ns }, { replace: true }));
        return { kind: "loading" };
      }
      return { kind: "cani" };
    }
    // Nor is right-sizing: /ns/<namespace>/rightsizing.
    if (r.resource === RIGHTSIZING_RES) {
      if (!rightSizingOn()) return { kind: "error", message: "right-sizing is disabled; enable it in Admin › Clusters → Right-sizing" };
      if (r.name !== undefined) return { kind: "error", message: "right-sizing has no object views; open it with :rightsizing" };
      if (r.ns === CLUSTER_NS) {
        queueMicrotask(() => router.navigate({ ...r, ns: untrack(lastNs) }, { replace: true }));
        return { kind: "loading" };
      }
      return { kind: "rightsizing" };
    }
    // Nor is the traffic map: /ns/<namespace>/traffic.
    if (r.resource === TRAFFIC_RES) {
      if (!trafficMapOn()) return { kind: "error", message: "traffic map is disabled; enable it in Admin > Clusters > Edit > General" };
      if (r.name !== undefined) return { kind: "error", message: "traffic map has no object views; open it with :traffic" };
      if (r.ns === CLUSTER_NS) {
        queueMicrotask(() => router.navigate({ ...r, ns: untrack(lastNs) }, { replace: true }));
        return { kind: "loading" };
      }
      return { kind: "traffic" };
    }
    // Nor is the security check: /ns/_/security.
    if (r.resource === SECURITY_RES) {
      if (featuresOf(props.me).security !== true) return { kind: "error", message: "security check is disabled; enable it in Admin > Clusters > Edit > General" };
      if (!isSecurityAdmin(props.me)) return { kind: "error", message: "security check is for members of k9w:super-admin and k9w cluster admins of this cluster" };
      if (r.name !== undefined) return { kind: "error", message: "security check has no object views; open it with :security" };
      if (r.ns !== CLUSTER_NS) {
        queueMicrotask(() => router.navigate({ ...r, ns: CLUSTER_NS, filter: undefined, sort: undefined }, { replace: true }));
        return { kind: "loading" };
      }
      return { kind: "security" };
    }
    // Nor are the alerts of the cluster: /ns/_/k9w-alerts.
    if (r.resource === ALERTS_RES) {
      if (r.name !== undefined) return { kind: "error", message: "the alerts have no object views; open them with :alerts" };
      if (r.ns !== CLUSTER_NS) {
        queueMicrotask(() => router.navigate({ ...r, ns: CLUSTER_NS, filter: undefined, sort: undefined }, { replace: true }));
        return { kind: "loading" };
      }
      return { kind: "alerts" };
    }
    // Nor are the person's port forwards: /ns/_/portforwards.
    if (r.resource === PF_RES) {
      if (!forwardsOn()) return { kind: "error", message: "port forwarding is disabled; enable feature-portforward in Admin › Server" };
      return r.name === undefined ? { kind: "portforwards" } : { kind: "error", message: "port forwards have no object views; open the list with :pf" };
    }
    const rg = reg();
    if (!rg) return { kind: "loading" };
    // Nor is the xray of a whole resource: /ns/<namespace>/k9w-xray/<resource>.
    if (r.resource === XRAY_RES) {
      const res = r.name === undefined || r.view ? undefined : rg.byUrlName(r.name);
      if (!res || !xrayable(res) || r.ns === CLUSTER_NS) return { kind: "error", message: "open an xray with :xray <resource> [namespace]" };
      return { kind: "xray", res };
    }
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
      queueMicrotask(() => router.navigate({ ...r, view: a === "containers" || a === "pods" || a === "rules" || a === "jobs" ? a : "describe" }, { replace: true }));
      return { kind: "loading" };
    }
    switch (v) {
      case "describe":
      case "yaml":
        return { kind: "text", res: hit, text: v };
      case "pods":
        return drillsToPods(hit) ? { kind: "drill", res: hit } : { kind: "error", message: `${hit.resource} do not drill down to pods` };
      case "jobs":
        return enterAction(hit) === "jobs" ? { kind: "drill", res: hit } : { kind: "error", message: `${hit.resource} have no jobs` };
      case "xray":
        return xrayable(hit) ? { kind: "xray", res: hit } : { kind: "error", message: `no xray for ${hit.resource}` };
      case "traffic":
        if (!trafficMapOn()) return { kind: "error", message: "traffic map is disabled; enable it in Admin > Clusters > Edit > General" };
        return trafficable(hit)
          ? { kind: "trafficFocus", res: hit }
          : { kind: "error", message: `no traffic map focus for ${hit.resource}: Services, Deployments, StatefulSets and DaemonSets have one` };
      case "containers":
        return isPod ? { kind: "containers" } : { kind: "error", message: "containers exist only for pods" };
      case "logs":
        if (isPod) return r.container === ALL_CONTAINERS ? { kind: "multilogs", res: hit } : { kind: "logs" };
        return aggregatesLogs(hit) ? { kind: "multilogs", res: hit } : { kind: "error", message: "logs exist only for pods, workloads and services" };
      case "shell":
        return isPod ? { kind: "shell" } : { kind: "error", message: "a shell exists only for pods" };
      case "debug":
        return isPod || (hit.group === "" && hit.resource === "nodes") ? { kind: "shell" } : { kind: "error", message: "debug exists only for pods and nodes" };
      case "edit":
        return { kind: "edit", res: hit };
      case "rules":
        return isRoleRes(hit) ? { kind: "rules", res: hit } : { kind: "error", message: "rules exist only for Roles and ClusterRoles (:rbac)" };
      case "history":
        return isRestartable(hit) ? { kind: "rollout", res: hit } : { kind: "error", message: "history exists for Deployments, StatefulSets, DaemonSets and Helm releases (:helm)" };
      case "changes":
        return isHistoryRes(hit) ? { kind: "changes", res: hit } : { kind: "error", message: `no change history is recorded for ${hit.resource}` };
      case "values":
        return { kind: "error", message: "values exists only for Helm releases (:helm)" };
      case "decode":
        return hit.group === "" && hit.resource === "secrets" ? { kind: "text", res: hit, text: "decode" } : { kind: "error", message: "decode exists only for Secrets" };
    }
  });

  // The terminal tabs live outside this app (a cluster switch rebuilds it): they report here, and
  // take the account's limits and the node debug namespaces of the clusters from here.
  createEffect(() => {
    const t = props.me.terminal;
    terminals().configure({
      username: props.me.username,
      maxSessions: t?.maxSessions ?? DEFAULT_MAX_SESSIONS,
      fileMaxBytes: t?.fileMaxBytes ?? DEFAULT_FILE_MAX_BYTES,
      flash: setFlash,
      nodeNamespace: (c) => (featuresFor(c) ?? (c === myCluster ? props.me.features : undefined))?.debug?.nodeNamespace,
    });
  });

  const env: Env = {
    ws,
    get reg() {
      return reg() ?? new Registry(FALLBACK);
    },
    router,
    // The features follow the newest /api/me (a settings change restarts the server with others).
    get me() {
      const f = featuresFor(props.me.clusterId ?? DEFAULT_CLUSTER);
      return f && f !== props.me.features ? { ...props.me, features: f } : props.me;
    },
    currentNs: lastNs,
    flash: setFlash,
    back,
    setView,
    setFullScreen,
    rememberCursor: (path, ns, name) => cursors.set(path, { ns, name }),
    recallCursor: (path) => cursors.get(path),
    usageHistory,
    missingNs,
    openNsPicker,
    askAi: (text) => {
      if (!aiOn()) return setFlash("the assistant is off for this account on this cluster", "warn");
      prefillAssistant(text);
      if (aiMode() === "off") openAi("panel");
      else focusAi();
    },
    askFinding: (id, ref) => {
      if (!aiOn()) return setFlash("the assistant is off for this account on this cluster", "warn");
      if (aiMode() === "off") openAi("panel");
      void import("./ai/store")
        .then(async ({ aiStore }) => {
          await aiStore(ws).load();
          if (!aiStore(ws).askFinding(id, ref)) setFlash("the assistant is still answering; ask again when it is done", "warn");
        })
        .catch((e: unknown) => setFlash(`cannot ask the assistant: ${errorText(e)}`, "err"));
    },
  };

  let nsPickerCtrl: AbortController | undefined;
  onCleanup(() => nsPickerCtrl?.abort());
  function openNsPicker() {
    setNsOpen(true);
    const lim = restrictedNamespaces(props.me.access);
    if (lim) {
      setNsPickerNames(lim);
      return;
    }
    nsPickerCtrl?.abort();
    const ctrl = new AbortController();
    nsPickerCtrl = ctrl;
    void getNamespaces({ signal: ctrl.signal }).then(
      (n) => {
        if (ctrl.signal.aborted) return;
        setNsNames([...n]);
        setNsPickerNames(n);
      },
      (e) => {
        if (!ctrl.signal.aborted && !isAbortError(e)) setNsPickerNames(null);
      },
    );
  }

  /** Esc at the top of the stack (a view opened with :, 0-9 or a link) has nowhere to go. */
  function back() {
    if (router.back()) return;
    const r = route();
    // Deep-linked URLs start with an empty stack; step up the route hierarchy instead of dead-ending.
    if (r.view !== undefined && r.name !== undefined && r.resource !== "admin" && r.resource !== PROFILE_RES && r.resource !== OVERVIEW_RES) {
      router.navigate(r.view !== "describe" ? { cluster: r.cluster, ns: r.ns, resource: r.resource, name: r.name } : { cluster: r.cluster, ns: r.ns, resource: r.resource });
      return;
    }
    if (r.name !== undefined && r.resource !== "admin" && r.resource !== PROFILE_RES) {
      router.navigate({ cluster: r.cluster, ns: r.ns, resource: r.resource });
      return;
    }
    setFlash("top level: Esc has nothing to go back to. Open a view with :<resource>, or use the browser Back button", "warn");
  }

  // ---- the assistant ----

  /** What the keys act on: the assistant while it has the keyboard, else the view. */
  const aiView: Omit<ViewHandle, "act"> & { act?: ViewHandle["act"] } = { ctxs: ["global", "nav", "ai"], helpTitle: "Assistant" };
  const active = (): (Omit<ViewHandle, "act"> & { act?: ViewHandle["act"] }) | null => (aiMode() === "full" || (aiMode() === "panel" && aiFocused()) ? aiView : view());

  function openAi(mode: "panel" | "full") {
    aiLoaded = true;
    setAiMode(mode);
  }
  // A link to a conversation (a change proposed in Telegram): show it, whatever was open before.
  createEffect(() => {
    const id = linkedConv();
    if (!id) return;
    setLinkedConv("");
    untrack(() => {
      if (!aiOn()) return setFlash("the link opens a conversation with the assistant, which is off for this account on this cluster", "warn");
      if (aiMode() === "off") openAi("panel");
      void import("./ai/store")
        .then(async ({ aiStore }) => {
          await aiStore(ws).load();
          await aiStore(ws).open(id);
        })
        .catch((e: unknown) => setFlash(convLinkError(e), "err"));
    });
  });
  function closeAi() {
    setAiMode("off");
    setAiFocused(false);
    focusView();
  }
  function focusAi() {
    document.querySelector<HTMLElement>(".ai-input, .ai-root")?.focus({ preventScroll: true });
  }
  /** The "a" key from a view: open the panel, or move the keyboard into it. */
  function assistKey() {
    if (aiMode() === "off") openAi("panel");
    else focusAi();
  }
  // A jump from the full-screen view needs the view to be visible: dock the panel.
  createEffect(on(route, () => aiMode() === "full" && setAiMode("panel"), { defer: true }));
  // A status line message belongs to the view it was said in: another view drops it, unless it
  // was said just now (a write that goes back as it reports).
  const viewKey = createMemo(() => [route().ns, route().resource, route().name, route().view].join("/"));

  // A view that is loading (a list after ":pods", a namespace switch) does not blank the screen: the
  // screen it replaces stays as a still copy, which cannot take a key or a click, so nothing acts on
  // a stale row. The new view is mounted under it and takes the keys at once. The copy goes when the
  // views report no load in progress (or after RETAIN_MAX_MS).
  let slotEl!: HTMLDivElement;
  const [kept, setKept] = createSignal<ReturnType<typeof snapshotScreen>>(null);
  const screenKey = () => (spec().kind === "admin" ? "admin" : spec().kind === "profile" ? "profile" : formatRoute(withoutListState(route())) + "|" + spec().kind);
  let prevKind: string | undefined = untrack(() => spec().kind);
  let prevView: string | undefined = untrack(() => route().view);
  createComputed(
    on(
      screenKey,
      () => {
        const was = prevKind;
        const wasView = prevView;
        prevKind = untrack(() => spec().kind);
        prevView = untrack(() => route().view);
        // Before the view is replaced: its DOM is still in the page. A copy already kept (the load goes on) stays.
        if (untrack(kept) || !retainable(was, wasView) || !slotEl) return;
        setKept(snapshotScreen(slotEl, (el) => el.classList.contains("view-retained") || el.classList.contains("view-spin")));
      },
      { defer: true },
    ),
  );
  createEffect(() => {
    screenKey();
    if (viewsLoading() === 0 || viewsSlow() > 0) setKept(null);
  });
  createEffect(() => {
    if (!kept()) return;
    const t = setTimeout(() => setKept(null), RETAIN_MAX_MS);
    onCleanup(() => clearTimeout(t));
  });
  createEffect(
    on(
      viewKey,
      () => {
        if (Date.now() - flashAt <= 500) return;
        clearTimeout(flashTimer);
        setFlashSig(null);
      },
      { defer: true },
    ),
  );

  /** What the context chip sends: where the person is, and the row under the cursor. */
  const aiContext = createMemo<ViewContext | null>(() => {
    const r = route();
    const res = reg()?.byUrlName(r.resource);
    if (!res) return null;
    const sel = r.name === undefined ? view()?.selection?.() : undefined;
    const ns = r.ns === CLUSTER_NS ? "" : r.ns === ALL_NS ? (sel?.ns ?? "") : r.ns;
    return { namespace: ns, gvr: res.gvr, name: r.name ?? sel?.name ?? "", view: r.view ?? "table" };
  });

  function doLogout(all: boolean) {
    if (props.me.mode !== "local") {
      setFlash("dev mode has no login, so there is nothing to sign out of", "warn");
      return;
    }
    // A view with unsaved edits asks first.
    router.leave(() => void signOut(all));
  }

  async function signOut(all: boolean) {
    try {
      await (all ? logoutAll() : logout());
    } catch (e) {
      setFlash(`sign out failed: ${errorText(e)}`, "err");
      return;
    }
    forgetLinks();
    terminals().closeAll();
    props.onLoggedOut();
  }

  /** ":can-i": the rules view, or the answer to one question in the status line. */
  async function canI(c: CanIArgs, rg: NonNullable<ReturnType<typeof reg>>) {
    const current = lastNs() === ALL_NS ? "default" : lastNs();
    if (!c.check) {
      router.navigate({ ns: c.ns ?? current, resource: CANI_RES, ...(c.as ? { name: c.as } : {}) });
      return;
    }
    const target = checkTarget(c.check.resource, (n) => {
      const x = rg.resolve(n);
      return x && "ok" in x ? x.ok : undefined;
    });
    const ns = c.ns ?? current;
    const what = `${c.as ?? "you"}: ${c.check.verb} ${c.check.resource}${c.check.name ? ` ${c.check.name}` : ""} ${ns ? `in ${ns}` : "in all namespaces"}`;
    try {
      const a = await getCanI({ namespace: ns, verb: c.check.verb, ...target, name: c.check.name, user: c.as });
      setFlash(`${a.allowed ? "yes" : "no"} - ${what}${a.reason ? ` (${a.reason})` : ""}`, a.allowed ? undefined : "warn");
    } catch (e) {
      setFlash(`cannot check ${what}: ${errorText(e)}`, "err");
    }
  }

  function switchNs(ns: string) {
    const r = route();
    if (r.resource === CANI_RES) {
      if (ns === "") return setFlash("rules are listed for one namespace", "warn");
      router.navigate({ ns, resource: CANI_RES, ...(r.name ? { name: r.name } : {}) });
      return;
    }
    const rg = reg();
    const cur = rg?.byUrlName(r.resource);
    const target = r.resource === PULSES_RES || r.resource === RIGHTSIZING_RES || r.resource === TRAFFIC_RES ? r.resource : cur && cur.namespaced && r.name === undefined ? cur.urlName : "pods";
    // The xray of a whole resource stays one, in the new namespace.
    if (r.resource === XRAY_RES) return router.navigate({ ns: ns === "" ? ALL_NS : ns, resource: XRAY_RES, name: r.name });
    router.navigate({ ns: ns === "" ? ALL_NS : ns, resource: target });
  }

  function runCommand(text: string) {
    const rg = reg() ?? fallbackReg;
    const c = parseCommand(text, rg, { ai: aiOn(), portForward: forwardsOn(), rightSizing: rightSizingOn(), trafficMap: trafficMapOn(), security: securityOn() });
    if (!c) return;
    switch (c.kind) {
      case "ai":
        assistKey();
        return;
      case "resource": {
        const ns = !c.res.namespaced ? CLUSTER_NS : c.ns !== undefined ? (c.ns === "" ? ALL_NS : c.ns) : lastNs();
        router.navigate({ ns, resource: c.res.urlName });
        return;
      }
      case "ns":
        if (c.name !== undefined) switchNs(c.name);
        else router.navigate({ ns: CLUSTER_NS, resource: rg.byGroupResource("", "namespaces")?.urlName ?? "namespaces" });
        return;
      case "ctx":
        if (!c.id) {
          setCtxOpen(true);
          void loadClusters(false);
          return;
        }
        void (async () => {
          const list = (await loadClusters(false)) ?? clusters() ?? [];
          const id = c.id!;
          const byName = list.filter((x) => x.displayName.toLowerCase() === id);
          const found = list.find((x) => x.id === id) ?? (byName.length === 1 ? byName[0] : undefined);
          if (!found) return setFlash(`unknown cluster "${id}": :ctx lists the clusters you may use`, "err");
          switchCluster(found.id);
        })();
        return;
      case "rbac": {
        const list = c.name === undefined || c.ns === undefined ? rg.byGroupResource(RBAC_GROUP, "clusterroles") : rg.byGroupResource(RBAC_GROUP, "roles");
        if (!list) return setFlash("this cluster does not serve RBAC roles", "err");
        const clusterScoped = c.ns === undefined;
        const listNs = clusterScoped ? CLUSTER_NS : c.ns!;
        router.navigate({ ns: listNs, resource: list.urlName });
        if (c.name === undefined) return;
        // The role's rules go on top of its list, so Esc returns to the list.
        const at = route();
        if (at.resource === list.urlName && at.ns === listNs) router.navigate({ ns: listNs, resource: list.urlName, name: c.name, view: "rules" }, { child: true });
        return;
      }
      case "help":
        setHelpOpen(true);
        return;
      case "bookmarks":
        router.navigate({ ns: CLUSTER_NS, resource: BOOKMARKS_RES });
        return;
      case "overview":
        router.navigate({ ns: CLUSTER_NS, resource: OVERVIEW_RES });
        return;
      case "terminals":
        // On top of the view it was opened from, so Esc goes back there (the terminals keep running).
        if (route().resource !== TERMINALS_RES) router.navigate({ ns: CLUSTER_NS, resource: TERMINALS_RES }, { child: true });
        return;
      case "xray": {
        const ns = c.ns === undefined ? lastNs() : c.ns === "" ? ALL_NS : c.ns;
        if (!c.res.namespaced) return;
        router.navigate({ ns, resource: XRAY_RES, name: c.res.urlName });
        return;
      }
      case "pulses":
        router.navigate({ ns: c.ns === undefined ? lastNs() : c.ns === "" ? ALL_NS : c.ns, resource: PULSES_RES });
        return;
      case "cani":
        void canI(c, rg);
        return;
      case "rightsizing":
        // Right-sizing is a cluster-wide report: all namespaces unless one is named.
        router.navigate({ ns: c.ns === undefined || c.ns === "" ? ALL_NS : c.ns, resource: RIGHTSIZING_RES });
        return;
      case "traffic":
        // Who calls whom is a question about the whole cluster: all namespaces unless one is named.
        router.navigate({ ns: c.ns === undefined || c.ns === "" ? ALL_NS : c.ns, resource: TRAFFIC_RES });
        return;
      case "security":
        router.navigate({ ns: CLUSTER_NS, resource: SECURITY_RES });
        return;
      case "portforwards":
        router.navigate({ ns: CLUSTER_NS, resource: PF_RES });
        return;
      case "alerts":
        router.navigate({ ns: CLUSTER_NS, resource: ALERTS_RES });
        return;
      case "about":
        setAboutOpen(true);
        return;
      case "guide":
        setGuideOpen(true);
        return;
      case "admin":
        if (!isAdmin(props.me)) {
          setFlash(adminDenied(props.me), "warn");
          return;
        }
        // Inside the console a section change replaces the entry, so Esc still leaves the console.
        router.navigate(adminRoute(c.section), route().resource === "admin" ? { replace: true } : { child: true });
        return;
      case "profile":
        openProfile(props.me.mode === "local" ? c.section : "preferences", props.me.mode === "local" ? c.block : undefined);
        return;
      case "aikeys":
        if (props.me.mode !== "local") {
          setFlash("dev mode has no accounts, so there are no personal API keys", "warn");
          return;
        }
        setKeysOpen(true);
        return;
      case "passwd":
        if (props.me.mode !== "local") {
          setFlash("dev mode has no login, so there is no password to change", "warn");
          return;
        }
        setPwOpen(true);
        return;
      case "passkeys":
        if (props.me.mode !== "local") {
          setFlash("dev mode has no login, so there are no passkeys", "warn");
          return;
        }
        openProfile("security", "passkeys");
        return;
      case "sessions":
        if (props.me.mode !== "local") {
          setFlash("dev mode has no login, so there are no sessions", "warn");
          return;
        }
        openProfile("security", "sessions");
        return;
      case "telegram":
        if (props.me.mode !== "local") {
          setFlash("dev mode has no login, so chat pairing is unavailable", "warn");
          return;
        }
        openProfile("telegram");
        return;
      case "activity":
        if (props.me.mode !== "local") {
          setFlash("dev mode has no login, so there is no account activity log", "warn");
          return;
        }
        openProfile("activity");
        return;
      case "quit":
        setFlash("k9w runs in a browser tab: close the tab to quit (use :logout to sign out)", "warn");
        return;
      case "logout":
        doLogout(c.all);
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

  function openProfile(section: ProfileSection, block?: SecurityBlock) {
    if (block) setProfileTarget({ block, seq: ++profileTargetSeq });
    router.navigate(profileRoute(section), route().resource === PROFILE_RES ? { replace: true } : { child: true });
  }

  function focusView() {
    queueMicrotask(() => {
      const el = document.querySelector<HTMLElement>("#main-grid, #settings-list, #profile-content, .text-view, .log-view, .picker-list, .editor-host .cm-content");
      el?.focus({ preventScroll: true });
    });
  }

  /** Counts opened prompts, so a close scheduled for one never closes the next. */
  let promptGen = 0;
  function openPrompt(kind: ":" | "/") {
    if (kind === ":") getNamespaces({ background: true, signal: appCtrl.signal }).then(setNsNames, () => {});
    promptGen++;
    setPrompt(kind);
  }

  function closePrompt(cancel: boolean) {
    const kind = prompt();
    if (!kind) return;
    if (kind === "/") {
      if (cancel) view()?.filter?.set("");
      commitFilter();
    }
    setPrompt(null);
  }

  /** The filter in the prompt is final. A list without label filters drops one and says so. */
  function commitFilter() {
    const v = view();
    const f = v?.filter;
    if (!v || !f) return;
    const kind = parseTableFilter(f.value())?.kind;
    if (!f.labels && v.ctxs.includes("table") && (kind === "label" || kind === "label-error")) {
      f.set("");
      setFlash("label filters (-l) work on lists of Kubernetes resources only", "warn");
    }
    f.commit?.(f.value());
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
    if (document.querySelector("[data-ctxmenu]")) return; // so does the right-click menu
    if (document.querySelector("[data-modal]")) return; // a confirmation dialog handles its own keys
    if (document.querySelector("[data-popup]")) return; // so does an open dropdown (components/Select.tsx)
    if (themeOpen() || ctxOpen()) return; // the pickers handle their own keys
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
    const v = active();
    if (helpOpen()) {
      if (e.key === "Escape" || e.key === "?" || e.key === "q") {
        e.preventDefault();
        setHelpOpen(false);
        focusView();
      } else if (e.key === "g" && !e.ctrlKey && !e.metaKey && !e.altKey) {
        e.preventDefault();
        helpToGuide();
      }
      return;
    }
    if (document.querySelector("[data-menu]")) return; // open menus own their own keys (placed after helpOpen, which uses MenuBox too)
    // Tab cycles the panes of the view and the assistant (panes.ts).
    if (e.key === "Tab" && !e.ctrlKey && !e.altKey && !e.metaKey && aiMode() === "panel" && v && v !== aiView && v.panes) {
      const to = stepFromView(v.panes.current(), v.panes.count, e.shiftKey ? -1 : 1);
      e.preventDefault();
      if (to === "assistant") (document.querySelector<HTMLElement>(".ai-input") ?? document.querySelector<HTMLElement>(".ai-root"))?.focus({ preventScroll: true });
      else v.panes.go(to);
      return;
    }
    // Global keys (":", "?", "!") keep working even while a view or discovery is still loading.
    const b = bindingFor(e, v ? ctxs() : ["global"]);
    if (!b) return;
    // The assistant reads its own keys (they mean other things while its input has focus).
    if (b.ctx === "ai" || (v === aiView && b.ctx === "nav")) return;
    e.preventDefault();
    if (b.action === "ai") return assistKey();
    if (b.action === "command") return openPrompt(":");
    if (b.action === "help") return setHelpOpen(true);
    if (b.action === "diag") return openDiag();
    if (b.action === "bookmark") return setBookmarking(route());
    if (b.action === "filter" && v?.filter) return openPrompt("/");
    v?.act?.(b, e);
  }
  document.addEventListener("keydown", onKeyDown);
  onCleanup(() => document.removeEventListener("keydown", onKeyDown));

  /**
   * A click on a key hint or toolbar button: the same key, sent through the same
   * path as the keyboard, so mouse and keys can never do different things.
   */
  const press = pressKey;

  const ctxs = (): readonly KeyCtx[] => {
    const v = active();
    const base = v?.ctxs ?? [];
    return v === view() && aiOn() && canAssist(base) ? [...base, "assist"] : base;
  };
  const nsHints = createMemo<Hint[]>(() => {
    if (!ctxs().includes("nsKeys")) return [];
    const cur = route().ns;
    return favourites().map((ns, i) => ({ key: String(i), label: ns === "" ? "all" : ns, num: true, press: String(i), active: (ns === "" ? ALL_NS : ns) === cur }));
  });
  const denied = createMemo(() => deniedActions(props.me.access, wireNs(route().ns)));
  const hints = createMemo(() => hintsFrom(bindingsFor(ctxs()), active()?.labels, [...(active()?.hidden ?? []), ...denied()]));

  // Right click: the browser's menu stays off the app (except on fields, editors, the terminal and
  // selected text), and a row of a list opens the actions its view offers. They come from the same
  // bindings, labels and hidden/denied lists as the header hints; a choice presses the key, so it
  // goes the way a typed key or a click on a hint goes (onKeyDown).
  onCleanup(installNativeGuard());
  const DANGER_ACTIONS = new Set(["delete", "kill", "clusterDelete", "userDelete", "groupDelete", "bookmarkDelete"]);
  setRowMenuSource((at) => {
    const v = view();
    if (!v) return;
    const own = v.rowMenu?.();
    const acts = rowMenuItems(bindingsFor(v.ctxs), { ...v.labels, ...own?.labels }, [...(v.hidden ?? []), ...(own?.hidden ?? []), ...denied()], v.infos);
    const disabledSet = new Set<string>(own?.disabled ?? []);
    const sel = v.selection?.();
    const normal = acts.filter((a) => !DANGER_ACTIONS.has(a.action));
    const danger = acts.filter((a) => DANGER_ACTIONS.has(a.action));
    const runKey = (key: string) => () => {
      // The keys go to the view only while the table has the focus (not the assistant).
      document.getElementById("main-grid")?.focus({ preventScroll: true });
      setTimeout(() => press(key));
    };
    const toItem = (a: (typeof acts)[number], divider = false): CtxItem => ({
      label: a.label,
      key: a.key,
      ...(a.alsoKeys?.length ? { alsoKeys: a.alsoKeys } : {}),
      ...(a.info ? { info: a.info } : {}),
      danger: DANGER_ACTIONS.has(a.action),
      ...(disabledSet.has(a.action) ? { disabled: true } : {}),
      ...(divider ? { divider: true } : {}),
      run: runKey(a.press),
    });
    const items: CtxItem[] = [
      ...normal.map((a) => toItem(a)),
      ...danger.map((a, i) => toItem(a, i === 0 && normal.length > 0)),
      ...(own?.extra ?? []).map((ex) => ({
        label: ex.label,
        ...(ex.key ? { key: ex.key } : {}),
        ...(ex.divider ? { divider: true } : {}),
        run: runKey(ex.press),
      })),
    ];
    openContextMenu({
      x: at.x,
      y: at.y,
      title: own?.title ?? sel?.name ?? v.helpTitle,
      items,
    });
  });
  onCleanup(() => setRowMenuSource(undefined));

  const connText = () => {
    const s = ws.state();
    if (s === "open") return "";
    if (s === "connecting") return "connecting…";
    return "offline, reconnecting…";
  };

  const allCrumbs = createMemo(() => crumbsFor(router.loc()));
  let crumbsEl: HTMLElement | undefined;
  const [crumbSkip, setCrumbSkip] = createSignal(0);
  let crumbWidths: number[] = [];
  function fitCrumbs() {
    const el = crumbsEl;
    if (!el || crumbWidths.length === 0) {
      setCrumbSkip(0);
      return;
    }
    const row = el.parentElement;
    // .crumbs is flex: 0 1 auto; max-width: 40%, so el.clientWidth shrinks to its content and cannot
    // be used as the available budget. Compute the budget from .footer-row so short crumbs never
    // collapse on subpixel gap differences and collapsed crumbs expand again when widened.
    let avail = el.clientWidth;
    if (row && row.clientWidth > 0) {
      const maxByPct = row.clientWidth * 0.4;
      const toolbar = row.querySelector<HTMLElement>(".toolbar");
      const rowGap = typeof getComputedStyle === "function" ? parseFloat(getComputedStyle(row).columnGap) || 12 : 12;
      const maxByRow = toolbar ? Math.max(0, row.clientWidth - toolbar.getBoundingClientRect().width - rowGap * 2) : row.clientWidth;
      avail = Math.min(maxByPct, maxByRow);
    }
    if (avail <= 0) {
      setCrumbSkip(0);
      return;
    }
    const gap = typeof getComputedStyle === "function" ? parseFloat(getComputedStyle(el).columnGap) || 8 : 8;
    const total = crumbWidths.reduce((a, w) => a + w, 0) + gap * Math.max(0, crumbWidths.length - 1);
    if (total <= avail + 0.5) {
      setCrumbSkip(0);
      return;
    }
    let used = 32 + gap;
    let keep = 0;
    for (let i = crumbWidths.length - 1; i >= 0; i--) {
      const w = crumbWidths[i]! + (keep > 0 ? gap : 0);
      if (keep > 0 && used + w > avail) break;
      used += w;
      keep++;
    }
    setCrumbSkip(Math.max(0, crumbWidths.length - keep));
  }
  createEffect(() => {
    allCrumbs();
    setCrumbSkip(0);
    queueMicrotask(() => {
      const el = crumbsEl;
      if (!el || typeof el.querySelectorAll !== "function") return;
      crumbWidths = [...el.querySelectorAll<HTMLElement>(".crumb:not(.crumb-more)")].map(
        (c) => c.getBoundingClientRect().width || c.offsetWidth,
      );
      fitCrumbs();
    });
  });
  onMount(() => {
    const target = crumbsEl?.parentElement ?? crumbsEl;
    if (!target || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(fitCrumbs);
    ro.observe(target);
    onCleanup(() => ro.disconnect());
  });
  const visibleCrumbs = createMemo(() => allCrumbs().slice(crumbSkip()));

  return (
    <EnvCtx.Provider value={env}>
      <div class="app" classList={{ full: fullScreen() }}>
        {/* The first Tab stop: past the header, to the table or text of the view. */}
        <button
          type="button"
          class="skip-link"
          on:keydown={(e: KeyboardEvent) => {
            if (e.key !== "Enter" && e.key !== " ") return;
            e.preventDefault();
            e.stopPropagation();
            focusView();
          }}
          onClick={focusView}
        >
          Skip to the view
        </button>
        <Header me={env.me} cluster={clusterInfo()} apiSlow={viewsSlow() > 0} onCluster={() => runCommand("ctx")} onOverview={() => runCommand("overview")} usage={usage()} usageHistory={usageHistory()} diag={diag.report()} diagFailed={diag.failed()} onDiag={openDiag} nsHints={active()?.numHints ?? nsHints()} hints={hints()} onLogout={() => doLogout(false)} onProfile={() => runCommand("profile")} terminals={terminals().tabs().length} onTerminals={() => runCommand("term")} onPress={(k) => { if (prompt()) closePrompt(prompt() === ":"); press(k); }} />
        <Show when={prompt()} keyed>
          {(kind) => (
            <Prompt
              kind={kind}
              label={kind === "/" ? view()?.filter?.label : undefined}
              initial={kind === "/" ? (untrack(() => view()?.filter?.value()) ?? "") : ""}
              suggest={kind === ":" ? (v) => completions(v, reg() ?? fallbackReg, nsNames(), { ai: aiOn(), portForward: forwardsOn(), rightSizing: rightSizingOn(), trafficMap: trafficMapOn(), security: securityOn(), clusters: (clusters() ?? []).map((c) => c.id) }) : undefined}
              onInput={kind === "/" ? (v) => view()?.filter?.set(v) : undefined}
              onSubmit={(v) => {
                setPrompt(null);
                focusView();
                if (kind === ":") runCommand(v);
                else commitFilter();
              }}
              onCancel={() => {
                closePrompt(true);
                focusView();
              }}
              onLeave={leavePrompt}
            />
          )}
        </Show>
        <div class="split" classList={{ "split-panel": aiMode() === "panel" }}>
        <div ref={slotEl} class="view-slot" classList={{ "view-hidden": aiMode() === "full" }}>
        {/* The admin console and profile page keep their sidebar and focus when their section changes. */}
        {/* The filter and order of a list live in the address too, and do not rebuild it. */}
        <Show when={spec().kind === "admin" ? "admin" : spec().kind === "profile" ? "profile" : formatRoute(withoutListState(route())) + "|" + spec().kind} keyed>
          {(_key) => (
            <Switch>
              <Match when={spec().kind === "loading"}>
                <Frame title={{ name: "k9w" }}>
                  <PendingView />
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
              <Match when={spec().kind === "profile" && (spec() as { section: ProfileSection })}>
                {(s) => (
                  <ProfileView
                    section={s().section}
                    clusters={clusters}
                    clustersError={clustersErr}
                    focusTarget={profileTarget}
                    aiKeysVersion={aiKeysSeq}
                    onConversationsDeleted={() => {
                      if (aiLoaded) void import("./ai/store").then((m) => m.aiStore(ws).newConversation());
                    }}
                    onPassword={() => setPwOpen(true)}
                    onTheme={() => setThemeOpen(true)}
                    onApiKeys={() => setKeysOpen(true)}
                  />
                )}
              </Match>
              {/* Keyed by the namespace: choosing another one in the view starts the dashboard afresh. */}
              <Match when={spec().kind === "pulses" && route().ns} keyed>
                {(_ns) => <PulsesView route={untrack(route)} />}
              </Match>
              <Match when={spec().kind === "overview"}>
                <OverviewView route={route()} cluster={clusterInfo()} />
              </Match>
              <Match when={spec().kind === "bookmarks"}>
                <BookmarksView />
              </Match>
              <Match when={spec().kind === "terminals"}>
                <TerminalsView />
              </Match>
              <Match when={spec().kind === "helmhist"}>
                <HelmHistory route={untrack(route)} />
              </Match>
              <Match when={spec().kind === "rollout" && (spec() as { res: ResourceInfo }).res}>
                {(res) => (
                  <RolloutHistory route={untrack(route)} res={res()} />
                )}
              </Match>
              <Match when={spec().kind === "changes" && (spec() as { res: ResourceInfo }).res}>
                {(res) => <ChangeHistory route={untrack(route)} res={res()} />}
              </Match>
              <Match when={spec().kind === "xray" && (spec() as { res: ResourceInfo }).res}>
                {(res) => <XRayView route={untrack(route)} res={res()} />}
              </Match>
              <Match when={spec().kind === "rules" && (spec() as { res: ResourceInfo }).res}>
                {(res) => <RulesView route={untrack(route)} res={res()} />}
              </Match>
              <Match when={spec().kind === "cani"}>
                <CanIView route={untrack(route)} />
              </Match>
              <Match when={spec().kind === "rightsizing" && route().ns} keyed>
                {(_ns) => <RightSizingView route={untrack(route)} />}
              </Match>
              <Match when={spec().kind === "traffic" && route().ns} keyed>
                {(_ns) => <TrafficView route={untrack(route)} />}
              </Match>
              <Match when={spec().kind === "trafficFocus" && (spec() as { res: ResourceInfo }).res}>
                {(res) => <TrafficView route={untrack(route)} focusRes={res()} />}
              </Match>
              <Match when={spec().kind === "security"}>
                <SecurityView />
              </Match>
              <Match when={spec().kind === "portforwards"}>
                <PortForwardsView />
              </Match>
              <Match when={spec().kind === "alerts"}>
                <AlertsView />
              </Match>
              <Match when={spec().kind === "logs"}>
                <LogsView route={untrack(route)} />
              </Match>
              <Match when={spec().kind === "multilogs" && (spec() as { res: ResourceInfo }).res}>
                {(res) => (
                  <MultiLogsView route={untrack(route)} res={res()} />
                )}
              </Match>
              <Match when={spec().kind === "shell"}>
                <ShellView route={untrack(route)} />
              </Match>
            </Switch>
          )}
        </Show>
        {/* The screen this one replaced stays as a still picture (dimmed after a moment) until the data is there. */}
        <Show when={kept()}>
          {(k) => (
            <div
              class="view-retained"
              aria-hidden="true"
              ref={(el) => {
                for (const n of k().nodes) el.appendChild(n);
                restoreScrolls(k().nodes, k().scrolls);
              }}
            />
          )}
        </Show>
        <Show when={viewsLoading() > 0 && !!kept()}>
          <LoadSpinner />
        </Show>
        </div>
        <Show when={aiMode() !== "off" && aiOn()}>
          <Show when={aiMode() === "panel"}>
            <Splitter storeKey="k9w.aiDockWidth" edge="end" cssVar="--ai-w" minSized={30} minOther={30} label="Assistant width" />
          </Show>
          <ErrorBoundary
            fallback={(err, reset) => (
              <div class="ai-dock ai-dock-panel" role="alert">
                Cannot load the assistant ({errorText(err)}): k9w may have been updated.{" "}
                <button type="button" class="link" onClick={() => window.location.reload()}>
                  reload
                </button>{" "}
                <button type="button" class="link" onClick={reset}>
                  retry
                </button>{" "}
                <button type="button" class="link" onClick={closeAi}>
                  close
                </button>
              </div>
            )}
          >
          <AiHost
            ws={ws}
            mode={aiMode() as "panel" | "full"}
            context={aiContext}
            reg={reg}
            open={(r: Route) => router.navigate(r, { child: true })}
            onClose={closeAi}
            onToggleSize={() => setAiMode((m) => (m === "full" ? "panel" : "full"))}
            onFocusView={(dir) => {
              setAiFocused(false);
              const p = view()?.panes;
              if (p) p.go(enterView(p.count, dir));
              else focusView();
            }}
            onFocusChange={setAiFocused}
            onKeys={props.me.mode === "local" ? () => setKeysOpen(true) : undefined}
            onAdminAI={isSuperAdmin(props.me) ? () => router.navigate(adminRoute("ai")) : undefined}
            namespaces={nsNames}
            ns={() => (route().ns === ALL_NS || route().ns === CLUSTER_NS ? "" : route().ns)}
          />
          </ErrorBoundary>
        </Show>
        </div>
        {/* One row: where you are (crumbs) on the left, the status (messages, connection) in the
            middle, what you can do (key buttons) on the right. Logout is in the header, by the user
            name, away from the buttons pressed all the time. */}
        <footer class="footer">
          <div class="footer-row">
          <nav ref={crumbsEl} class="crumbs" aria-label="Breadcrumbs">
            <Show when={crumbSkip() > 0}>
              <button
                type="button"
                class="crumb crumb-more"
                tabindex="-1"
                aria-label="Earlier breadcrumbs"
                title={allCrumbs()
                  .slice(0, crumbSkip())
                  .map((c) => c.label)
                  .join(" › ")}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => {
                  const prev = allCrumbs()[crumbSkip() - 1];
                  if (prev && prev.at >= 0) router.popTo(prev.at);
                  else router.popTo(0);
                }}
              >
                …
              </button>
            </Show>
            <For each={visibleCrumbs()}>
              {(c, i) => {
                const absIdx = () => crumbSkip() + i();
                const isLast = () => absIdx() === allCrumbs().length - 1;
                return (
                  <button
                    type="button"
                    class="crumb"
                    classList={{ "crumb-active": isLast() }}
                    aria-current={isLast() ? "page" : undefined}
                    title={c.label}
                    tabindex="-1"
                    onClick={() => {
                      if (c.at >= 0) return router.popTo(c.at);
                      if (isLast()) return;
                      const r = route();
                      if (r.resource === "admin") router.navigate(adminRoute("users"));
                      else if (r.resource === PROFILE_RES) router.navigate(profileRoute(props.me.mode === "local" ? "overview" : "preferences"));
                      else if (absIdx() === 0 && r.name !== undefined && r.view !== undefined) router.navigate({ cluster: r.cluster, ns: r.ns, resource: r.resource, name: r.name });
                      else if (r.name !== undefined) router.navigate({ cluster: r.cluster, ns: r.ns, resource: r.resource });
                    }}
                  >
                    &lt;{c.label}&gt;
                  </button>
                );
              }}
            </For>
          </nav>
          <div class="status-line">
            <span class={`conn conn-${ws.state()}`} role="status" aria-live="polite">
              {connText()}
            </span>
            <ExportJobHost />
          </div>
            <Toolbar
              canFilter={!!view()?.filter}
              onPress={press}
              onHelp={() => setHelpOpen((x) => !x)}
              onBookmarks={() => runCommand("bm")}
              onTheme={() => setThemeOpen(true)}
              onGuide={() => setGuideOpen(true)}
              onAbout={() => setAboutOpen(true)}
              onProfile={() => runCommand("profile")}
              onSecurity={securityOn() ? () => runCommand("security") : undefined}
              onAdmin={isAdmin(props.me) ? () => runCommand("admin") : undefined}
              onAi={aiOn() ? () => (aiMode() === "off" ? openAi("panel") : closeAi()) : undefined}
            />
          </div>
          <div class="toast-stack">
            {/* Keyed: a new message re-creates the bar, so its countdown starts again. */}
            <Show when={flash()} keyed fallback={<span class="flash" />}>
              {(f) => (
                <span
                  class={`flash flash-${f.level}`}
                  role={f.level === "err" ? "alert" : "status"}
                  title={`${f.text}
(click to keep it open)`}
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={() => openFlash(f)}
                >
                  <span class="flash-body">
                    <Message text={f.text} />
                    <button
                      type="button"
                      class="flash-dismiss"
                      tabindex="-1"
                      aria-label="Dismiss message"
                      title="Dismiss"
                      onMouseDown={(e) => e.preventDefault()}
                      onClick={(e) => {
                        e?.stopPropagation?.();
                        dismissFlash();
                      }}
                    >
                      ×
                    </button>
                    <i class="flash-timer" style={{ "animation-duration": `${flashMs(f.level)}ms` }} aria-hidden="true" />
                  </span>
                </span>
              )}
            </Show>
            <Show when={ws.lastError()}>
              {(err) => (
                <span class="flash flash-err" role="alert" title={err()} onMouseDown={(e) => e.preventDefault()} onClick={() => openFlash({ text: err(), level: "err" })}>
                  <span class="flash-body">
                    <Message text={err()} />
                  </span>
                </span>
              )}
            </Show>
            <Show when={updateAvailable()}>
              <button type="button" class="update-note" role="status" tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={() => window.location.reload()} title={UPDATE_TEXT}>
                ↻ k9w was updated: click or Ctrl+Shift+R to reload
              </button>
            </Show>
          </div>
          <Show when={flashOpen()}>
            {(f) => (
              <div class={`flash-full flash-${f().level}`} role="dialog" aria-label="Message" onMouseDown={(e) => e.preventDefault()} onClick={() => setFlashOpen(null)}>
                <span class="flash-full-text"><Message text={f().text} /></span>
                <span class="flash-full-hint">Esc or click to close</span>
              </div>
            )}
          </Show>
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
        <Show when={bookmarking()} keyed>
          {(r) => (
            <BookmarkDialog
              route={r}
              onDone={(message) => {
                setBookmarking(null);
                if (message) setFlash(message);
                focusView();
              }}
            />
          )}
        </Show>
        <Show when={keysOpen()}>
          <KeysDialog
            onFlash={setFlash}
            onClose={(changed) => {
              setKeysOpen(false);
              if (changed) setAiKeysSeq((n) => n + 1);
              // A key can make a model usable (or not): the model list reads it again.
              if (changed && aiLoaded) void import("./ai/store").then((m) => m.refreshAiInfo());
            }}
          />
        </Show>
        <Show when={themeOpen()}>
          <ThemePicker
            onClose={(kept) => {
              setThemeOpen(false);
              if (kept) setFlash(`theme: ${describeTheme()}`);
              // Back to the terminal when a shell is open, else to the view.
              // (The terminal of the focused pane; the parked ones of other tabs are not in a pane.)
              const term = document.querySelector<HTMLElement>(".term-pane-wrap-focus .xterm-helper-textarea") ?? document.querySelector<HTMLElement>(".term-slot .xterm-helper-textarea");
              if (term) queueMicrotask(() => term.focus());
              else focusView();
            }}
          />
        </Show>
        <ContextMenuHost />
        <Show when={ctxOpen()}>
          <ClusterPicker
            clusters={clusters()}
            error={clustersErr()}
            current={clusterNow()}
            onPick={switchCluster}
            onClose={() => {
              setCtxOpen(false);
              focusView();
            }}
          />
        </Show>
        <Show when={nsOpen()}>
          <NsPicker
            names={nsPickerNames()}
            favs={favourites()}
            all={restrictedNamespaces(props.me.access) === null && route().resource !== CANI_RES}
            current={route().ns === ALL_NS || route().ns === CLUSTER_NS ? "" : route().ns}
            onPick={(ns) => {
              setNsOpen(false);
              switchNs(ns);
              focusView();
            }}
            onClose={() => {
              nsPickerCtrl?.abort();
              setNsOpen(false);
              focusView();
            }}
          />
        </Show>
        <Show when={helpOpen()}>
          <Help
            title={active()?.helpTitle ?? ""}
            bindings={bindingsFor(ctxs())}
            labels={active()?.labels}
            hidden={active()?.hidden}
            denied={denied()}
            commands={{ ai: aiOn(), portForward: forwardsOn(), rightSizing: rightSizingOn(), trafficMap: trafficMapOn(), security: securityOn(), admin: isAdmin(props.me) }}
            onGuide={helpToGuide}
            onClose={() => {
              setHelpOpen(false);
              focusView();
            }}
          />
        </Show>
        <Show when={diagOpen()}>
          <DiagPanel
            report={diag.report()}
            failed={diag.failed()}
            reg={reg() ?? new Registry(FALLBACK)}
            aiOn={aiOn()}
            onClose={() => {
              setDiagOpen(false);
              focusView();
            }}
            onOpenRoute={(r) => {
              setDiagOpen(false);
              router.navigate(r, { child: true });
            }}
            onRefresh={diag.refresh}
            onAsk={(text) => {
              setDiagOpen(false);
              prefillAssistant(text);
              if (aiMode() === "off") openAi("panel");
              else focusAi();
            }}
          />
        </Show>
        <Show when={aboutOpen()}>
          <About
            me={env.me}
            cluster={clusterInfo()}
            onFlash={(t) => setFlash(t)}
            onClose={() => {
              setAboutOpen(false);
              focusView();
            }}
          />
        </Show>
        <Show when={guideOpen()}>
          <Guide
            me={env.me}
            from={guideFrom()}
            onHelp={() => {
              setGuideFrom(undefined);
              setGuideOpen(false);
              setHelpOpen(true);
            }}
            onClose={() => {
              setGuideFrom(undefined);
              setGuideOpen(false);
              // Back to the terminal when a shell is open, else to the view.
              // (The terminal of the focused pane; the parked ones of other tabs are not in a pane.)
              const term = document.querySelector<HTMLElement>(".term-pane-wrap-focus .xterm-helper-textarea") ?? document.querySelector<HTMLElement>(".term-slot .xterm-helper-textarea");
              if (term) queueMicrotask(() => term.focus());
              else focusView();
            }}
          />
        </Show>
      </div>
    </EnvCtx.Provider>
  );
}

/** Buttons for the keys everyone needs, for people who do not know them yet. */
function Toolbar(props: { canFilter: boolean; onPress: (key: string) => void; onHelp: () => void; onBookmarks: () => void; onTheme: () => void; onGuide: () => void; onAbout: () => void; onProfile: () => void; onSecurity?: () => void; onAdmin?: () => void; onAi?: () => void }): JSX.Element {
  // A function: the Assistant button goes away when the server says this account may not use it.
  const items = (): { label: string; title: string; run: () => void; on?: () => boolean }[] => [
    { label: "← Back", title: "Back (Esc)", run: () => props.onPress("Escape") },
    { label: ": Command", title: "Open a view, e.g. pods, deploy, svc (:)", run: () => props.onPress(":") },
    { label: "/ Filter", title: "Filter the rows (/)", run: () => props.onPress("/"), on: () => props.canFilter },
    { label: "★ Bookmarks", title: "Saved views and filters (:bm; shift-b bookmarks a list)", run: () => props.onBookmarks() },
    { label: "? Help", title: "All keys of this view (?)", run: () => props.onHelp() },
    { label: "Guide", title: "User guide: how to use k9w (:guide)", run: () => props.onGuide() },
    { label: "About", title: "About k9w: version, license, repository (:about)", run: () => props.onAbout() },
    { label: "Theme", title: "Pick a colour theme (:theme)", run: () => props.onTheme() },
    { label: "Profile", title: "Personal profile: security, Telegram, preferences (:profile)", run: () => props.onProfile() },
    ...(props.onSecurity ? [{ label: "Security", title: "Security check of this cluster (:security)", run: props.onSecurity }] : []),
    ...(props.onAdmin ? [{ label: "Admin", title: "Admin console: users, audit log, security and server settings (:admin)", run: props.onAdmin }] : []),
    ...(props.onAi ? [{ label: "Assistant", title: "Ask the AI assistant about this cluster (a or :ai; z in it for full screen)", run: props.onAi }] : []),
  ];
  return (
    <nav
      class="toolbar"
      aria-label="Toolbar"
      // A narrow window scrolls the buttons sideways; a plain mouse wheel does it too.
      onWheel={(e) => {
        e.currentTarget.scrollLeft += e.deltaY;
      }}
    >
      <For each={items()}>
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
