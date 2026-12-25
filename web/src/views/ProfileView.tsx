// :profile (:me) — the personal profile page: a sidebar of sections (Overview, Security,
// Chat apps, Preferences, AI when enabled for this account, Activity and Statistics) and the
// section on the right, inside the main frame. Any role (viewer included) may open every
// section; dev mode shows Preferences only with an explanatory note. Routes: /ns/_/k9w-profile/<section>.

import { createEffect, createMemo, createSignal, For, lazy, Match, onCleanup, onMount, Show, Suspense, Switch, type Component, type ComponentProps, type JSX } from "solid-js";
import { roleLabel } from "../access";
import { unsavedTitle } from "../adminSettings";
import { errorText, getTelegramPairing, listClusters, listSessions, type ClusterInfo, type Me, type SessionList, type TelegramPairingStatus } from "../api";
import { listPasskeys, type PasskeyList } from "../auth/webauthn";
import { loadBookmarks } from "../bookmarks";
import { DEFAULT_CLUSTER } from "../cluster";
import { statusLabel } from "../clusters";
import { Check } from "../components/Check";
import { chunkText, orElse, reloadPage } from "../components/ChunkFailed";
import { ClusterMark } from "../components/ClusterMark";
import { ConfirmDialog, LeaveDialog } from "../components/Dialogs";
import { Banner, Frame } from "../components/Frame";
import { SaveBar, type SaveBarChangedItem } from "../components/SaveBar";
import { Select } from "../components/Select";
import { SideConsole } from "../components/SideConsole";
import type { Binding } from "../keys";
import { flushPrefs, resetSyncedPrefs } from "../prefs";
import type { ProfileAiFormHandle } from "./ProfileAiPanel";
import { onPrefsApplied } from "../prefsBus";
import { clusterRoleText, profileRoute, sectionsFor, stepSection, type ProfileSection, type SecurityBlock } from "../profile";
import { buildSecurityChecklist, type ChecklistStatus } from "../profileChecklist";
import { LAST_VIEWED_VALUE, lastViewedStartPath, readStartPath, startPageOptions, writeStartPath } from "../startPage";
import type { Range } from "../stats/api";
import { visible } from "../text/visible";
import { readWrap, writeWrap } from "../text/wrap";
import { readVim, writeVim } from "../editor/vimPref";
import { describeTheme } from "../theme";
import { personalTimezone, profileTimezoneOptions, setPersonalTimezone, timezoneBadgeLabel } from "../timezone";
import { useEnv, type Env } from "./env";
import { ProfileGroup, ProfileRow } from "./ProfileParts";
import "./profile.css";

function lazyPanel<C extends Component<any>>(load: () => Promise<{ default: C }>, what: string): Component<ComponentProps<C>> {
  const Panel = lazy(
    orElse<ComponentProps<C>>(load, () => (
      <Banner level="err">
        {chunkText(what)}{" "}
        <button type="button" class="tool" onClick={reloadPage}>
          reload
        </button>
      </Banner>
    )),
  );
  return (props) => (
    <Suspense
      fallback={
        <p class="acct-hint" role="status">
          Loading…
        </p>
      }
    >
      <Panel {...props} />
    </Suspense>
  );
}

// Each panel is its own lazy chunk, fetched only when its section is opened.
const TotpPanel = lazyPanel(() => import("../auth/totp/TotpPanel"), "authenticator settings");
const PasskeysPanel = lazyPanel(() => import("../auth/passkeys/PasskeysPanel"), "the passkeys panel");
const SessionsPanel = lazyPanel(() => import("../auth/sessions/SessionsPanel"), "the sessions panel");
const TelegramPanel = lazyPanel(() => import("../auth/telegram/TelegramPanel"), "Chat apps pairing");
const ProfileAiPanel = lazyPanel(() => import("./ProfileAiPanel"), "AI preferences");
const ActivityPanel = lazyPanel(() => import("./ActivityPanel"), "your activity log");
const ProfileStatsPanel = lazyPanel(() => import("./ProfileStatsPanel"), "your activity statistics");

export interface FocusRequest {
  block: SecurityBlock;
  seq: number;
}

export interface ProfileViewProps {
  section: ProfileSection;
  /** Clusters from GET /api/clusters (App reads and polls them). */
  clusters?: () => readonly ClusterInfo[] | null;
  clustersError?: () => string | null;
  /** Target block inside Security when opened via :passkeys or :sessions. */
  focusTarget?: () => FocusRequest | undefined;
  /** Called after Profile > AI deleted saved conversations. */
  onConversationsDeleted?: () => void;
  /** Incremented when KeysDialog closes after a change so AI model availability refreshes. */
  aiKeysVersion?: () => number;
  onPassword: () => void;
  onTheme: () => void;
  onApiKeys: () => void;
}

export default function ProfileView(props: ProfileViewProps): JSX.Element {
  const env = useEnv();
  const local = () => env.me.mode === "local";
  const aiOn = () => !!env.me.features?.ai;
  const sections = () => sectionsFor({ local: local(), ai: aiOn() });
  const effectiveSection = (): ProfileSection => (local() ? props.section : "preferences");
  const shown = () => sections().some((s) => s.id === effectiveSection());

  // In dev mode, canonicalise any other section address to Preferences.
  createEffect(() => {
    if (!local() && props.section !== "preferences") {
      queueMicrotask(() => env.router.navigate(profileRoute("preferences"), { replace: true }));
    }
  });

  // Track which focusTarget sequence number has been consumed so switching away and back
  // does not re-trigger an older :passkeys / :sessions / checklist jump.
  let consumedExtSeq = 0;
  let localSeq = 0;
  let consumedLocalSeq = 0;
  const [localTarget, setLocalTarget] = createSignal<FocusRequest | undefined>(undefined);

  const combinedFocusTarget = createMemo<FocusRequest | undefined>(() => {
    const ext = props.focusTarget?.();
    const loc = localTarget();
    if (loc && loc.seq > consumedLocalSeq) return { block: loc.block, seq: 1_000_000 + loc.seq };
    if (ext && ext.seq > consumedExtSeq) return ext;
    return undefined;
  });

  function markTargetConsumed(seq: number) {
    if (seq >= 1_000_000) {
      const s = seq - 1_000_000;
      if (s > consumedLocalSeq) consumedLocalSeq = s;
    } else if (seq > consumedExtSeq) {
      consumedExtSeq = seq;
    }
  }

  function takeFocusTarget(): FocusRequest | undefined {
    const t = combinedFocusTarget();
    if (!t) return undefined;
    markTargetConsumed(t.seq);
    return t;
  }

  function jumpTo(section: ProfileSection, block?: SecurityBlock) {
    if (section === "security" && block) {
      localSeq++;
      setLocalTarget({ block, seq: localSeq });
    }
    env.router.navigate(profileRoute(section), { replace: true });
  }

  return (
    <SideConsole
      title="Profile"
      ariaLabel="Profile sections"
      sideId="profile-side"
      storeKey="k9w.adminSideWidth"
      sections={sections}
      section={effectiveSection}
      routeOf={profileRoute}
      step={(from, delta, list) => stepSection(from, delta, list as ReturnType<typeof sections>)}
      sectionAction="profileSection"
      focusAction="profileFocus"
      ctx="profile"
      sideCtx="profileSide"
      contentSelector="#profile-content"
    >
      <Switch>
        <Match when={!shown()}>
          <Hidden />
        </Match>
        <Match when={effectiveSection() === "overview"}>
          <OverviewSection clusters={props.clusters} clustersError={props.clustersError} onJump={jumpTo} />
        </Match>
        <Match when={effectiveSection() === "security"}>
          <SecuritySection focusTarget={combinedFocusTarget} takeInitialTarget={takeFocusTarget} markConsumed={markTargetConsumed} onPassword={props.onPassword} />
        </Match>
        <Match when={effectiveSection() === "telegram"}>
          <TelegramSection />
        </Match>
        <Match when={effectiveSection() === "preferences"}>
          <PreferencesSection onTheme={props.onTheme} />
        </Match>
        <Match when={effectiveSection() === "ai"}>
          <AiSection onApiKeys={props.onApiKeys} keysVersion={props.aiKeysVersion} onConversationsDeleted={props.onConversationsDeleted} />
        </Match>
        <Match when={effectiveSection() === "activity"}>
          <ActivitySection />
        </Match>
        <Match when={effectiveSection() === "stats"}>
          <StatisticsSection />
        </Match>
      </Switch>
    </SideConsole>
  );
}

function makeScrollAct(env: Env, getRoot: () => HTMLElement | undefined) {
  return (b: Binding) => {
    const root = getRoot();
    switch (b.action) {
      case "escape":
        return env.back();
      case "down":
        return void root?.scrollBy?.({ top: 48 });
      case "up":
        return void root?.scrollBy?.({ top: -48 });
      case "pageDown":
        return void root?.scrollBy?.({ top: root.clientHeight * 0.9 });
      case "pageUp":
        return void root?.scrollBy?.({ top: -root.clientHeight * 0.9 });
      case "top":
        return void root?.scrollTo?.({ top: 0 });
      case "bottom":
        return void root?.scrollTo?.({ top: root.scrollHeight });
    }
  };
}

function focusIfFree(el: HTMLElement | undefined) {
  queueMicrotask(() => {
    if (!document.querySelector("[data-modal]") && !document.activeElement?.closest?.(".admin-side")) {
      el?.focus?.({ preventScroll: true });
    }
  });
}

function Hidden(): JSX.Element {
  const env = useEnv();
  env.setView({ ctxs: ["global"], helpTitle: "Profile", act: (b) => b.action === "escape" && env.back() });
  return (
    <Frame title={{ name: "Profile" }}>
      <Banner level="err">The AI assistant is not enabled for this account.</Banner>
    </Frame>
  );
}

function roleForCluster(c: ClusterInfo, me: Me): string {
  const curId = me.clusterId ?? DEFAULT_CLUSTER;
  if (c.id === curId && me.access?.nsRoles && Object.keys(me.access.nsRoles).length > 0) {
    const lbl = roleLabel(me);
    if (lbl) return lbl;
  }
  return clusterRoleText(c);
}

function checklistBadgeLabel(status: ChecklistStatus): string {
  switch (status) {
    case "ok":
      return "OK";
    case "warn":
      return "Attention";
    case "tip":
      return "Suggestion";
    case "info":
      return "Info";
  }
}

function OverviewSection(props: {
  clusters?: () => readonly ClusterInfo[] | null;
  clustersError?: () => string | null;
  onJump: (section: ProfileSection, block?: SecurityBlock) => void;
}): JSX.Element {
  const env = useEnv();
  let root!: HTMLDivElement;
  const checkBtns: (HTMLButtonElement | undefined)[] = [];
  const [ownClusters, setOwnClusters] = createSignal<ClusterInfo[] | null>(null);
  const [ownErr, setOwnErr] = createSignal<string | null>(null);
  const [factors, setFactors] = createSignal<PasskeyList | null>(null);
  const [sessions, setSessions] = createSignal<SessionList | null>(null);
  const [telegram, setTelegram] = createSignal<TelegramPairingStatus | null>(null);
  const [checkLoading, setCheckLoading] = createSignal(true);
  const [checkIdx, setCheckIdx] = createSignal(0);
  let alive = true;
  onCleanup(() => (alive = false));

  onMount(() => {
    focusIfFree(root);
    if (!props.clusters) {
      void listClusters().then(
        (r) => alive && setOwnClusters(r.clusters),
        (e) => alive && setOwnErr(errorText(e)),
      );
    }
    void Promise.allSettled([
      listPasskeys(),
      listSessions({ background: true }),
      getTelegramPairing({ background: true }),
    ]).then(([fRes, sRes, tRes]) => {
      if (!alive) return;
      if (fRes.status === "fulfilled" && fRes.value && Array.isArray(fRes.value.credentials)) {
        setFactors(fRes.value);
      }
      if (sRes.status === "fulfilled" && sRes.value && Array.isArray(sRes.value.sessions)) {
        setSessions(sRes.value);
      }
      if (tRes.status === "fulfilled" && tRes.value && typeof tRes.value.available === "boolean") {
        setTelegram(tRes.value);
      }
      setCheckLoading(false);
    });
  });

  const clusters = () => (props.clusters ? props.clusters() : ownClusters());
  const clustersErr = () => (props.clustersError ? props.clustersError() : ownErr());
  const curId = () => env.me.clusterId ?? DEFAULT_CLUSTER;
  const checklist = createMemo(() => buildSecurityChecklist({ factors: factors(), sessions: sessions(), telegram: telegram() }));

  createEffect(() => {
    const n = checklist().length;
    env.setView({
      ctxs: ["global", "nav"],
      helpTitle: "Overview",
      act: makeScrollAct(env, () => root),
      panes:
        n > 0
          ? {
              count: n,
              current: () => Math.min(checkIdx(), n - 1),
              go: (i) => {
                setCheckIdx(i);
                queueMicrotask(() => {
                  if (document.querySelector("[data-modal]")) return;
                  const btn = checkBtns[i];
                  btn?.scrollIntoView?.({ block: "nearest" });
                  btn?.focus?.({ preventScroll: true });
                });
              },
            }
          : undefined,
    });
  });

  return (
    <Frame title={{ name: "Overview" }}>
      <div id="profile-content" ref={root} class="set-list prof-body" tabindex="0" role="region" aria-label="Overview">
        <ProfileGroup id="profile-account" title="Account">
          <dl class="prof-dl">
            <dt>Username:</dt>
            <dd>{env.me.username || "—"}</dd>
            <dt>Groups:</dt>
            <dd>{env.me.groups.length > 0 ? env.me.groups.join(", ") : "none"}</dd>
            <Show when={sessions()}>
              {(s) => (
                <>
                  <dt>Active sessions:</dt>
                  <dd>{s().sessions.length}</dd>
                </>
              )}
            </Show>
          </dl>
        </ProfileGroup>
        <ProfileGroup id="profile-checklist" title="Security checklist">
          <Show when={checkLoading() && checklist().length === 0}>
            <p class="acct-hint" role="status">
              Loading…
            </p>
          </Show>
          <Show when={!checkLoading() && checklist().length === 0}>
            <p class="acct-hint">Could not load account security status.</p>
          </Show>
          <Show when={checklist().length > 0}>
            <div class="prof-check-list" role="list" aria-label="Security checklist">
              <For each={checklist()}>
                {(item, i) => (
                  <div class="prof-row prof-check-row" role="listitem" data-check-id={item.id} data-check-status={item.status}>
                    <div class="prof-row-info">
                      <div class="prof-check-head">
                        <span class={`prof-check-badge prof-check-${item.status}`}>{checklistBadgeLabel(item.status)}</span>
                        <span class="set-name">{item.title}</span>
                      </div>
                      <div class="set-help">{item.detail}</div>
                    </div>
                    <div class="prof-row-ctrl">
                      <button
                        ref={(el) => (checkBtns[i()] = el)}
                        type="button"
                        class="btn"
                        onFocus={() => setCheckIdx(i())}
                        onClick={() => props.onJump(item.section, item.block)}
                      >
                        &lt;{item.actionLabel}&gt;
                      </button>
                    </div>
                  </div>
                )}
              </For>
            </div>
          </Show>
        </ProfileGroup>
        <ProfileGroup id="profile-clusters" title="Clusters">
          <Show when={clustersErr()}>
            <Banner level="err">Cannot load clusters: {clustersErr()}</Banner>
          </Show>
          <Show when={clusters() === null && !clustersErr()}>
            <p class="acct-hint" role="status">
              Loading…
            </p>
          </Show>
          <Show when={clusters() !== null && clusters()!.length === 0}>
            <p class="acct-hint">No clusters available.</p>
          </Show>
          <Show when={clusters() && clusters()!.length > 0}>
            <table class="prof-clusters" aria-label="Cluster roles">
              <thead>
                <tr>
                  <th scope="col">CLUSTER</th>
                  <th scope="col">STATUS</th>
                  <th scope="col">ROLE</th>
                </tr>
              </thead>
              <tbody>
                <For each={clusters()!}>
                  {(c) => (
                    <tr>
                      <td>
                        <Show when={c.label || c.color}>
                          <ClusterMark cluster={c} />{" "}
                        </Show>
                        {visible(c.displayName)}
                        <Show when={c.id === curId()}>
                          <span class="prof-cl-cur"> (current)</span>
                        </Show>
                      </td>
                      <td class={`cl-${c.status === "ok" ? "ok" : c.status === "unreachable" ? "bad" : "dim"}`}>{statusLabel(c.status)}</td>
                      <td>{roleForCluster(c, env.me)}</td>
                    </tr>
                  )}
                </For>
              </tbody>
            </table>
          </Show>
        </ProfileGroup>
      </div>
    </Frame>
  );
}

function blockIndex(b: SecurityBlock | undefined): number {
  switch (b) {
    case "authenticator":
      return 1;
    case "recovery":
      return 2;
    case "passkeys":
      return 3;
    case "sessions":
      return 4;
    default:
      return 0;
  }
}

function SecuritySection(props: {
  focusTarget?: () => FocusRequest | undefined;
  takeInitialTarget: () => FocusRequest | undefined;
  markConsumed: (seq: number) => void;
  onPassword: () => void;
}): JSX.Element {
  const env = useEnv();
  let root!: HTMLDivElement;
  let pwBtn!: HTMLButtonElement;
  let focusAuth: (() => void) | undefined;
  let focusRecovery: (() => void) | undefined;
  let focusPasskeys: (() => void) | undefined;
  let focusSessions: (() => void) | undefined;
  let reloadPasskeys: (() => void) | undefined;
  let reloadSessions: (() => void) | undefined;
  const [factors, setFactors] = createSignal<PasskeyList | undefined>(undefined);
  const [factorsErr, setFactorsErr] = createSignal("");

  const initial = props.takeInitialTarget();
  let lastSeq = initial?.seq ?? 0;
  let pendingBlock: SecurityBlock | undefined = initial?.block;
  const [block, setBlock] = createSignal(blockIndex(initial?.block));

  function focusFor(b: SecurityBlock): (() => void) | undefined {
    switch (b) {
      case "authenticator":
        return focusAuth;
      case "recovery":
        return focusRecovery;
      case "passkeys":
        return focusPasskeys;
      case "sessions":
        return focusSessions;
    }
  }

  function focusBlock(i: number) {
    setBlock(i);
    queueMicrotask(() => {
      if (document.querySelector("[data-modal]")) return;
      if (i === 0) {
        pwBtn?.scrollIntoView?.({ block: "nearest" });
        pwBtn?.focus?.({ preventScroll: true });
      } else if (i === 1) {
        focusAuth?.();
      } else if (i === 2) {
        focusRecovery?.();
      } else if (i === 3) {
        focusPasskeys?.();
      } else if (i === 4) {
        focusSessions?.();
      }
    });
  }

  onMount(() => {
    if (!initial) focusIfFree(root);
  });

  // Handle a new :passkeys / :sessions / checklist jump while Security is already mounted.
  createEffect(() => {
    const t = props.focusTarget?.();
    if (!t || t.seq <= lastSeq) return;
    lastSeq = t.seq;
    props.markConsumed(t.seq);
    setBlock(blockIndex(t.block));
    const fn = focusFor(t.block);
    if (fn) {
      pendingBlock = undefined;
      // Double microtask runs after App's prompt onSubmit focusView().
      queueMicrotask(() => queueMicrotask(() => fn()));
    } else {
      pendingBlock = t.block;
    }
  });

  createEffect(() =>
    env.setView({
      ctxs: ["global", "nav"],
      helpTitle: "Security",
      act: makeScrollAct(env, () => root),
      panes: { count: 5, current: block, go: focusBlock },
    }),
  );

  return (
    <Frame title={{ name: "Security" }}>
      <div id="profile-content" ref={root} class="set-list prof-body" tabindex="0" role="region" aria-label="Security">
        <ProfileGroup id="profile-sec-password" title="Password" onFocusIn={() => setBlock(0)}>
          <ProfileRow
            id="profile-password-row"
            name="Account password"
            help="Changing your password signs you out of every session, including this one."
            control={
              <button ref={pwBtn} type="button" class="btn" onClick={() => props.onPassword()}>
                &lt;Change password&gt;
              </button>
            }
          />
        </ProfileGroup>
        <TotpPanel
          data={factors}
          error={factorsErr}
          onFlash={(m, lvl) => env.flash(m, lvl)}
          onFocusBlock={(b) => setBlock(blockIndex(b))}
          focusAuthRef={(fn) => {
            focusAuth = fn;
            if (pendingBlock === "authenticator") {
              pendingBlock = undefined;
              queueMicrotask(() => queueMicrotask(() => fn()));
            }
          }}
          focusRecoveryRef={(fn) => {
            focusRecovery = fn;
            if (pendingBlock === "recovery") {
              pendingBlock = undefined;
              queueMicrotask(() => queueMicrotask(() => fn()));
            }
          }}
          onChanged={({ sessionsEnded }) => {
            reloadPasskeys?.();
            if (sessionsEnded) reloadSessions?.();
          }}
        />
        <ProfileGroup id="profile-sec-passkeys" title="Passkeys" onFocusIn={() => setBlock(3)}>
          <PasskeysPanel
            autoFocus={initial?.block === "passkeys"}
            onData={setFactors}
            onLoadError={setFactorsErr}
            focusRef={(fn) => {
              focusPasskeys = fn;
              if (pendingBlock === "passkeys") {
                pendingBlock = undefined;
                queueMicrotask(() => queueMicrotask(() => fn()));
              }
            }}
            reloadRef={(fn) => {
              reloadPasskeys = fn;
            }}
            onFlash={(m, lvl) => env.flash(m, lvl)}
            onChanged={() => reloadSessions?.()}
          />
        </ProfileGroup>
        <ProfileGroup id="profile-sec-sessions" title="Sessions" onFocusIn={() => setBlock(4)}>
          <SessionsPanel
            autoFocus={initial?.block === "sessions"}
            focusRef={(fn) => {
              focusSessions = fn;
              if (pendingBlock === "sessions") {
                pendingBlock = undefined;
                queueMicrotask(() => queueMicrotask(() => fn()));
              }
            }}
            reloadRef={(fn) => {
              reloadSessions = fn;
            }}
            onFlash={(m, lvl) => env.flash(m, lvl)}
          />
        </ProfileGroup>
      </div>
    </Frame>
  );
}

function TelegramSection(): JSX.Element {
  const env = useEnv();
  let root!: HTMLDivElement;

  onMount(() => focusIfFree(root));
  createEffect(() => env.setView({ ctxs: ["global", "nav"], helpTitle: "Chat apps", act: makeScrollAct(env, () => root) }));

  return (
    <Frame title={{ name: "Chat apps" }}>
      <div id="profile-content" ref={root} class="set-list prof-body" tabindex="0" role="region" aria-label="Chat apps">
        <TelegramPanel autoFocus onFlash={(m, lvl) => env.flash(m, lvl)} />
      </div>
    </Frame>
  );
}

function PreferencesSection(props: { onTheme: () => void }): JSX.Element {
  const env = useEnv();
  let root!: HTMLDivElement;
  let themeBtn!: HTMLButtonElement;
  let tzBtn: HTMLButtonElement | undefined;
  let startBtn: HTMLButtonElement | undefined;
  let wrapInput: HTMLInputElement | undefined;
  let vimInput: HTMLInputElement | undefined;
  let resetBtn!: HTMLButtonElement;
  const [savedTz, setSavedTz] = createSignal(personalTimezone());
  const [draftTz, setDraftTz] = createSignal(savedTz());
  const [savedStart, setSavedStart] = createSignal(readStartPath());
  const [draftStart, setDraftStart] = createSignal(savedStart());
  const [savedWrap, setSavedWrap] = createSignal(readWrap());
  const [draftWrap, setDraftWrap] = createSignal(savedWrap());
  const [savedVim, setSavedVim] = createSignal(readVim());
  const [draftVim, setDraftVim] = createSignal(savedVim());
  const [bookmarks, setBookmarks] = createSignal(loadBookmarks());
  const [confirmReset, setConfirmReset] = createSignal(false);
  const [leave, setLeave] = createSignal<{ go: () => void } | null>(null);
  const [prefIdx, setPrefIdx] = createSignal(0);

  const changes = createMemo<SaveBarChangedItem[]>(() => {
    const out: SaveBarChangedItem[] = [];
    if (draftTz() !== savedTz()) {
      out.push({
        id: "timezone",
        label: "Display timezone",
        onJump: () => focusPref(1),
      });
    }
    if (draftStart() !== savedStart()) {
      out.push({
        id: "start",
        label: "Start page",
        onJump: () => focusPref(2),
      });
    }
    if (draftWrap() !== savedWrap()) {
      out.push({
        id: "wrap",
        label: "Wrap long lines",
        onJump: () => focusPref(3),
      });
    }
    if (draftVim() !== savedVim()) {
      out.push({
        id: "vim",
        label: "Vim keybindings",
        onJump: () => focusPref(4),
      });
    }
    return out;
  });

  onMount(() => {
    focusIfFree(root);
    onCleanup(
      onPrefsApplied(() => {
        const nextTz = personalTimezone();
        const nextStart = readStartPath();
        const nextWrap = readWrap();
        const nextVim = readVim();
        if (draftTz() === savedTz()) setDraftTz(nextTz);
        if (draftStart() === savedStart()) setDraftStart(nextStart);
        if (draftWrap() === savedWrap()) setDraftWrap(nextWrap);
        if (draftVim() === savedVim()) setDraftVim(nextVim);
        setSavedTz(nextTz);
        setSavedStart(nextStart);
        setSavedWrap(nextWrap);
        setSavedVim(nextVim);
      }),
    );
    const offGuard = env.router?.setGuard?.((_to, go) => {
      if (changes().length === 0) return true;
      setLeave({ go });
      return false;
    });
    const unload = (e: BeforeUnloadEvent) => {
      if (changes().length === 0) return;
      e.preventDefault();
      e.returnValue = "";
    };
    if (typeof window !== "undefined") window.addEventListener("beforeunload", unload);
    onCleanup(() => {
      offGuard?.();
      if (typeof window !== "undefined") window.removeEventListener("beforeunload", unload);
    });
  });

  const tzOptions = createMemo(() => profileTimezoneOptions(draftTz()));
  const startOptions = createMemo(() => startPageOptions(draftStart(), bookmarks(), lastViewedStartPath()));

  function pickTimezone(v: string) {
    setDraftTz(v);
  }

  function pickStartPage(v: string) {
    const next = v === LAST_VIEWED_VALUE ? (lastViewedStartPath() ?? "") : v;
    setDraftStart(next);
  }

  function toggleWrap(next: boolean) {
    setDraftWrap(next);
  }

  function toggleVim(next: boolean) {
    setDraftVim(next);
  }

  function save(after?: () => void) {
    if (changes().length === 0) {
      env.flash("no changes to save", "warn");
      return;
    }
    if (draftTz() !== savedTz()) {
      setPersonalTimezone(draftTz());
      const cur = personalTimezone();
      setSavedTz(cur);
      setDraftTz(cur);
    }
    if (draftStart() !== savedStart()) {
      writeStartPath(draftStart());
      const cur = readStartPath();
      setSavedStart(cur);
      setDraftStart(cur);
      setBookmarks(loadBookmarks());
    }
    if (draftWrap() !== savedWrap()) {
      writeWrap(draftWrap());
      const cur = readWrap();
      setSavedWrap(cur);
      setDraftWrap(cur);
    }
    if (draftVim() !== savedVim()) {
      writeVim(draftVim());
      const cur = readVim();
      setSavedVim(cur);
      setDraftVim(cur);
    }
    void flushPrefs();
    env.flash("preferences saved", "ok");
    after?.();
  }

  function discard() {
    if (changes().length === 0) {
      env.flash("no edits to discard", "warn");
      return;
    }
    setDraftTz(savedTz());
    setDraftStart(savedStart());
    setDraftWrap(savedWrap());
    setDraftVim(savedVim());
    env.flash("edits discarded");
  }

  function confirmResetDefaults() {
    setConfirmReset(false);
    resetSyncedPrefs();
    setSavedTz(personalTimezone());
    setDraftTz(personalTimezone());
    setSavedStart(readStartPath());
    setDraftStart(readStartPath());
    setSavedWrap(readWrap());
    setDraftWrap(readWrap());
    setSavedVim(readVim());
    setDraftVim(readVim());
    env.flash("preferences reset to defaults");
  }

  function focusPref(i: number) {
    setPrefIdx(i);
    queueMicrotask(() => {
      if (document.querySelector("[data-modal]")) return;
      const target = i === 0 ? themeBtn : i === 1 ? tzBtn : i === 2 ? startBtn : i === 3 ? wrapInput : i === 4 ? vimInput : resetBtn;
      target?.scrollIntoView?.({ block: "nearest" });
      target?.focus?.({ preventScroll: true });
    });
  }

  const scrollAct = makeScrollAct(env, () => root);
  createEffect(() =>
    env.setView({
      ctxs: ["global", "nav", "profilePrefs"],
      helpTitle: "Preferences",
      act(b) {
        if (b.action === "settingSave") return save();
        if (b.action === "settingDiscard") return discard();
        return scrollAct(b);
      },
      panes: { count: 6, current: prefIdx, go: focusPref },
    }),
  );

  const count = () => changes().length;

  return (
    <Frame title={{ name: "Preferences", count: count() > 0 ? `${count()} edited` : undefined }}>
      <div class="set-wrap">
      <div id="profile-content" ref={root} class="set-list prof-body" tabindex="0" role="region" aria-label="Preferences">
        <Show when={env.me.mode !== "local"}>
          <p class="set-note prof-dev-note" role="note">
            Dev mode has no accounts or sign-in: only browser preferences are available here.
          </p>
        </Show>
        <ProfileGroup id="profile-prefs-display" title="Display">
          <ProfileRow
            id="profile-pref-theme"
            name="Theme"
            controlId="profile-theme-btn"
            help="Colour scheme for k9w. Changes apply immediately."
            meta={<span class="prof-val">{describeTheme()}</span>}
            onFocusIn={() => setPrefIdx(0)}
            control={
              <button ref={themeBtn} id="profile-theme-btn" type="button" class="btn" aria-describedby="profile-pref-theme-help" onClick={() => props.onTheme()}>
                &lt;Change theme&gt;
              </button>
            }
          />
          <ProfileRow
            id="profile-pref-timezone"
            name="Display timezone"
            controlId="profile-timezone"
            help="Timezone used for timestamps in k9w. Server schedules, alerts and backups keep the server timezone."
            meta={<span class="prof-val">Active: {timezoneBadgeLabel()}</span>}
            onFocusIn={() => setPrefIdx(1)}
            control={
              <Select
                id="profile-timezone"
                class="prof-select"
                aria-labelledby="profile-pref-timezone-name"
                aria-describedby="profile-pref-timezone-help"
                buttonRef={(el) => (tzBtn = el)}
                value={draftTz()}
                options={tzOptions()}
                onChange={pickTimezone}
                onKeyDown={(e) => {
                  if (e.key === "Escape") {
                    e.stopPropagation();
                    root?.focus?.({ preventScroll: true });
                  }
                }}
              />
            }
          />
          <ProfileRow
            id="profile-pref-start"
            name="Start page"
            controlId="profile-start"
            help="Page opened when you visit the root address of k9w. Deep links and bookmarks always open their own page."
            meta={
              <Show when={draftStart()}>
                <span class="prof-val">{draftStart()}</span>
              </Show>
            }
            onFocusIn={() => setPrefIdx(2)}
            control={
              <Select
                id="profile-start"
                class="prof-select"
                aria-labelledby="profile-pref-start-name"
                aria-describedby="profile-pref-start-help"
                buttonRef={(el) => (startBtn = el)}
                value={draftStart()}
                options={startOptions()}
                onChange={pickStartPage}
                onKeyDown={(e) => {
                  if (e.key === "Escape") {
                    e.stopPropagation();
                    root?.focus?.({ preventScroll: true });
                  }
                }}
              />
            }
          />
          <ProfileRow
            id="profile-pref-wrap"
            name="Wrap long lines"
            controlId="profile-wrap"
            help="Wrap long lines in describe, YAML and logs."
            onFocusIn={() => setPrefIdx(3)}
            control={
              <Check
                id="profile-wrap"
                class="set-bool"
                checked={draftWrap()}
                enterToggles
                inputRef={(el) => (wrapInput = el)}
                aria-labelledby="profile-pref-wrap-name"
                aria-describedby="profile-pref-wrap-help"
                onChange={toggleWrap}
              />
            }
          />
          <ProfileRow
            id="profile-pref-vim"
            name="Vim keybindings"
            controlId="profile-vim"
            help="Use Vim keybindings in the YAML editor (e). Turn off for standard editing with Esc to go back."
            onFocusIn={() => setPrefIdx(4)}
            control={
              <Check
                id="profile-vim"
                class="set-bool"
                checked={draftVim()}
                enterToggles
                inputRef={(el) => (vimInput = el)}
                aria-labelledby="profile-pref-vim-name"
                aria-describedby="profile-pref-vim-help"
                onChange={toggleVim}
              />
            }
          />
        </ProfileGroup>
        <ProfileGroup id="profile-prefs-reset" title="Reset">
          <ProfileRow
            id="profile-pref-reset"
            name="Reset to defaults"
            controlId="profile-reset-btn"
            help="Clear your theme, timezone, start page, line wrap, Vim keybindings, panel widths, default AI model and answer language back to their defaults."
            onFocusIn={() => setPrefIdx(5)}
            control={
              <button ref={resetBtn} id="profile-reset-btn" type="button" class="btn btn-danger" aria-describedby="profile-pref-reset-help" onClick={() => setConfirmReset(true)}>
                &lt;Reset to defaults&gt;
              </button>
            }
          />
        </ProfileGroup>
      </div>
      <SaveBar
        status={count() === 0 ? "no changes" : `${count()} ${count() === 1 ? "change" : "changes"}`}
        changedItems={changes()}
        canSave={count() > 0}
        canDiscard={count() > 0}
        onSave={() => save()}
        onDiscard={() => discard()}
      />
      </div>
      <Show when={leave()} keyed>
        {(l) => (
          <LeaveDialog
            title={unsavedTitle("Preferences", count())}
            message={`Leaving drops what you changed here: ${changes().map((c) => c.label).join(", ")}.`}
            onSave={() => {
              setLeave(null);
              save(l.go);
            }}
            onDiscard={() => {
              setLeave(null);
              discard();
              l.go();
            }}
            onCancel={() => setLeave(null)}
          />
        )}
      </Show>
      <Show when={confirmReset()}>
        <ConfirmDialog
          title="Reset preferences to defaults"
          message={
            <p>
              Reset your theme, display timezone, start page, line wrap, panel widths, default AI model and answer language back to their defaults?
            </p>
          }
          confirmLabel="Reset"
          danger
          onCancel={() => setConfirmReset(false)}
          onConfirm={confirmResetDefaults}
        />
      </Show>
    </Frame>
  );
}

function AiSection(props: { onApiKeys: () => void; keysVersion?: () => number; onConversationsDeleted?: () => void }): JSX.Element {
  const env = useEnv();
  let root!: HTMLDivElement;
  let focusAi: ((i: number) => void) | undefined;
  const [form, setForm] = createSignal<ProfileAiFormHandle | undefined>(undefined);
  const [leave, setLeave] = createSignal<{ go: () => void } | null>(null);
  const [aiIdx, setAiIdx] = createSignal(0);
  const [paneCount, setPaneCount] = createSignal(3);

  const changes = () => form()?.changes() ?? [];
  const count = () => changes().length;

  onMount(() => {
    focusIfFree(root);
    const offGuard = env.router?.setGuard?.((_to, go) => {
      if (count() === 0) return true;
      setLeave({ go });
      return false;
    });
    const unload = (e: BeforeUnloadEvent) => {
      if (count() === 0) return;
      e.preventDefault();
      e.returnValue = "";
    };
    if (typeof window !== "undefined") window.addEventListener("beforeunload", unload);
    onCleanup(() => {
      offGuard?.();
      if (typeof window !== "undefined") window.removeEventListener("beforeunload", unload);
    });
  });

  const scrollAct = makeScrollAct(env, () => root);
  createEffect(() => {
    const n = paneCount();
    env.setView({
      ctxs: ["global", "nav", "profilePrefs"],
      helpTitle: "AI",
      act(b) {
        if (b.action === "settingSave") return void form()?.save();
        if (b.action === "settingDiscard") return void form()?.discard();
        return scrollAct(b);
      },
      panes: {
        count: n,
        current: () => Math.min(aiIdx(), n - 1),
        go: (i) => {
          setAiIdx(i);
          queueMicrotask(() => focusAi?.(i));
        },
      },
    });
  });

  return (
    <Frame title={{ name: "AI", count: count() > 0 ? `${count()} edited` : undefined }}>
      <div class="set-wrap">
      <div id="profile-content" ref={root} class="set-list prof-body" tabindex="0" role="region" aria-label="AI">
        <ProfileAiPanel
          onApiKeys={props.onApiKeys}
          onFlash={(m, lvl) => (lvl ? env.flash(m, lvl) : env.flash(m))}
          keysVersion={props.keysVersion}
          onConversationsDeleted={props.onConversationsDeleted}
          onFocusIndex={setAiIdx}
          onFocusCount={setPaneCount}
          focusRef={(fn) => (focusAi = fn)}
          formRef={(h) => setForm(h)}
        />
      </div>
      <SaveBar
        status={count() === 0 ? "no changes" : `${count()} ${count() === 1 ? "change" : "changes"}`}
        changedItems={changes()}
        canSave={count() > 0}
        canDiscard={count() > 0}
        onSave={() => form()?.save()}
        onDiscard={() => form()?.discard()}
      />
      </div>
      <Show when={leave()} keyed>
        {(l) => (
          <LeaveDialog
            title={unsavedTitle("AI", count())}
            message={`Leaving drops what you changed here: ${changes().map((c) => c.label).join(", ")}.`}
            onSave={() => {
              setLeave(null);
              form()?.save(l.go);
            }}
            onDiscard={() => {
              setLeave(null);
              form()?.discard();
              l.go();
            }}
            onCancel={() => setLeave(null)}
          />
        )}
      </Show>
    </Frame>
  );
}

function ActivitySection(): JSX.Element {
  const env = useEnv();
  let root!: HTMLDivElement;
  let focusAct: ((i: number) => void) | undefined;
  const [actIdx, setActIdx] = createSignal(0);
  const [paneCount, setPaneCount] = createSignal(1);

  onMount(() => focusIfFree(root));
  createEffect(() => {
    const count = paneCount();
    env.setView({
      ctxs: ["global", "nav"],
      helpTitle: "Activity",
      act: makeScrollAct(env, () => root),
      panes: {
        count,
        current: () => Math.min(actIdx(), count - 1),
        go: (i) => {
          setActIdx(i);
          queueMicrotask(() => focusAct?.(i));
        },
      },
    });
  });

  return (
    <Frame title={{ name: "Activity" }}>
      <div id="profile-content" ref={root} class="set-list prof-body" tabindex="0" role="region" aria-label="Activity">
        <ActivityPanel
          username={env.me.username}
          reads={env.me.auditReads}
          onFlash={(m, lvl) => (lvl ? env.flash(m, lvl) : env.flash(m))}
          onFocusIndex={setActIdx}
          onPaneCount={setPaneCount}
          focusRef={(fn) => (focusAct = fn)}
        />
      </div>
    </Frame>
  );
}

function StatisticsSection(): JSX.Element {
  const env = useEnv();
  const [range, setRange] = createSignal<Range>("7d");
  let refresh: (() => void) | undefined;
  let getRoot: (() => HTMLElement | undefined) | undefined;

  createEffect(() =>
    env.setView({
      ctxs: ["global", "nav", "stats"],
      helpTitle: "Statistics",
      act(b) {
        switch (b.action) {
          case "statsDay":
            return setRange("24h");
          case "statsWeek":
            return setRange("7d");
          case "statsMonth":
            return setRange("30d");
          case "statsRefresh":
            return refresh?.();
          default:
            return makeScrollAct(env, () => getRoot?.())(b);
        }
      },
    }),
  );

  return (
    <Frame title={{ name: "Statistics", scope: range() }} class="st-frame">
      <ProfileStatsPanel
        range={range}
        onRange={setRange}
        onOpenPreferences={() => env.router.navigate(profileRoute("preferences"))}
        refreshRef={(fn) => (refresh = fn)}
        rootRef={(fn) => (getRoot = fn)}
      />
    </Frame>
  );
}
