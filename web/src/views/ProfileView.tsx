// :profile (:me) — the personal profile page: a sidebar of sections (Overview, Security,
// Telegram, Preferences, and AI when enabled for this account) and the section on the right,
// inside the main frame. Any role (viewer included) may open every section; dev mode shows
// Preferences only with an explanatory note. Routes: /ns/_/k9w-profile/<section>.

import { createEffect, createSignal, For, lazy, Match, onCleanup, onMount, Show, Suspense, Switch, type Component, type ComponentProps, type JSX } from "solid-js";
import { roleLabel } from "../access";
import { errorText, listClusters, type ClusterInfo, type Me } from "../api";
import { DEFAULT_CLUSTER } from "../cluster";
import { statusLabel } from "../clusters";
import { Check } from "../components/Check";
import { chunkText, orElse, reloadPage } from "../components/ChunkFailed";
import { ClusterMark } from "../components/ClusterMark";
import { Banner, Frame } from "../components/Frame";
import { SideConsole } from "../components/SideConsole";
import type { Binding } from "../keys";
import { onPrefsApplied } from "../prefsBus";
import { clusterRoleText, profileRoute, sectionsFor, stepSection, type ProfileSection, type SecurityBlock } from "../profile";
import { visible } from "../text/visible";
import { readWrap, writeWrap } from "../text/wrap";
import { describeTheme } from "../theme";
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
const PasskeysPanel = lazyPanel(() => import("../auth/passkeys/PasskeysPanel"), "the passkeys panel");
const SessionsPanel = lazyPanel(() => import("../auth/sessions/SessionsPanel"), "the sessions panel");
const TelegramPanel = lazyPanel(() => import("../auth/telegram/TelegramPanel"), "Telegram pairing");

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
  // does not re-trigger an older :passkeys / :sessions jump.
  let consumedSeq = 0;
  function takeFocusTarget(): FocusRequest | undefined {
    const t = props.focusTarget?.();
    if (!t || t.seq <= consumedSeq) return undefined;
    consumedSeq = t.seq;
    return t;
  }
  function markTargetConsumed(seq: number) {
    if (seq > consumedSeq) consumedSeq = seq;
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
          <OverviewSection clusters={props.clusters} clustersError={props.clustersError} />
        </Match>
        <Match when={effectiveSection() === "security"}>
          <SecuritySection focusTarget={props.focusTarget} takeInitialTarget={takeFocusTarget} markConsumed={markTargetConsumed} onPassword={props.onPassword} />
        </Match>
        <Match when={effectiveSection() === "telegram"}>
          <TelegramSection />
        </Match>
        <Match when={effectiveSection() === "preferences"}>
          <PreferencesSection onTheme={props.onTheme} />
        </Match>
        <Match when={effectiveSection() === "ai"}>
          <AiSection onApiKeys={props.onApiKeys} />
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

function OverviewSection(props: { clusters?: () => readonly ClusterInfo[] | null; clustersError?: () => string | null }): JSX.Element {
  const env = useEnv();
  let root!: HTMLDivElement;
  const [ownClusters, setOwnClusters] = createSignal<ClusterInfo[] | null>(null);
  const [ownErr, setOwnErr] = createSignal<string | null>(null);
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
  });

  const clusters = () => (props.clusters ? props.clusters() : ownClusters());
  const clustersErr = () => (props.clustersError ? props.clustersError() : ownErr());
  const curId = () => env.me.clusterId ?? DEFAULT_CLUSTER;

  createEffect(() => env.setView({ ctxs: ["global", "nav"], helpTitle: "Overview", act: makeScrollAct(env, () => root) }));

  return (
    <Frame title={{ name: "Overview" }}>
      <div id="profile-content" ref={root} class="prof-body" tabindex="0" role="region" aria-label="Overview">
        <ProfileGroup id="profile-account" title="Account">
          <dl class="prof-dl">
            <dt>Username:</dt>
            <dd>{env.me.username || "—"}</dd>
            <dt>Groups:</dt>
            <dd>{env.me.groups.length > 0 ? env.me.groups.join(", ") : "none"}</dd>
          </dl>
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

function SecuritySection(props: {
  focusTarget?: () => FocusRequest | undefined;
  takeInitialTarget: () => FocusRequest | undefined;
  markConsumed: (seq: number) => void;
  onPassword: () => void;
}): JSX.Element {
  const env = useEnv();
  let root!: HTMLDivElement;
  let pwBtn!: HTMLButtonElement;
  let focusPasskeys: (() => void) | undefined;
  let focusSessions: (() => void) | undefined;
  let reloadSessions: (() => void) | undefined;

  const initial = props.takeInitialTarget();
  let lastSeq = initial?.seq ?? 0;
  let pendingBlock: SecurityBlock | undefined = initial?.block;
  const [block, setBlock] = createSignal(initial?.block === "passkeys" ? 1 : initial?.block === "sessions" ? 2 : 0);

  function focusBlock(i: number) {
    setBlock(i);
    queueMicrotask(() => {
      if (document.querySelector("[data-modal]")) return;
      if (i === 0) {
        pwBtn?.scrollIntoView?.({ block: "nearest" });
        pwBtn?.focus?.({ preventScroll: true });
      } else if (i === 1) {
        focusPasskeys?.();
      } else if (i === 2) {
        focusSessions?.();
      }
    });
  }

  onMount(() => {
    if (!initial) focusIfFree(root);
  });

  // Handle a new :passkeys / :sessions jump while Security is already mounted.
  createEffect(() => {
    const t = props.focusTarget?.();
    if (!t || t.seq <= lastSeq) return;
    lastSeq = t.seq;
    props.markConsumed(t.seq);
    setBlock(t.block === "passkeys" ? 1 : 2);
    const fn = t.block === "passkeys" ? focusPasskeys : focusSessions;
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
      panes: { count: 3, current: block, go: focusBlock },
    }),
  );

  return (
    <Frame title={{ name: "Security" }}>
      <div id="profile-content" ref={root} class="prof-body" tabindex="0" role="region" aria-label="Security">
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
        <ProfileGroup id="profile-sec-passkeys" title="Passkeys" onFocusIn={() => setBlock(1)}>
          <PasskeysPanel
            autoFocus={initial?.block === "passkeys"}
            focusRef={(fn) => {
              focusPasskeys = fn;
              if (pendingBlock === "passkeys") {
                pendingBlock = undefined;
                queueMicrotask(() => queueMicrotask(() => fn()));
              }
            }}
            onFlash={(m) => env.flash(m)}
            onChanged={() => reloadSessions?.()}
          />
        </ProfileGroup>
        <ProfileGroup id="profile-sec-sessions" title="Sessions" onFocusIn={() => setBlock(2)}>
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
  createEffect(() => env.setView({ ctxs: ["global", "nav"], helpTitle: "Telegram", act: makeScrollAct(env, () => root) }));

  return (
    <Frame title={{ name: "Telegram" }}>
      <div id="profile-content" ref={root} class="prof-body" tabindex="0" role="region" aria-label="Telegram">
        <TelegramPanel autoFocus onFlash={(m) => env.flash(m)} />
      </div>
    </Frame>
  );
}

function PreferencesSection(props: { onTheme: () => void }): JSX.Element {
  const env = useEnv();
  let root!: HTMLDivElement;
  let themeBtn!: HTMLButtonElement;
  let wrapInput: HTMLInputElement | undefined;
  const [wrap, setWrap] = createSignal(readWrap());
  const [prefIdx, setPrefIdx] = createSignal(0);

  onMount(() => {
    focusIfFree(root);
    onCleanup(onPrefsApplied(() => setWrap(readWrap())));
  });

  function toggleWrap(next: boolean) {
    setWrap(next);
    writeWrap(next);
  }

  function focusPref(i: number) {
    setPrefIdx(i);
    queueMicrotask(() => {
      if (document.querySelector("[data-modal]")) return;
      if (i === 0) themeBtn?.focus?.({ preventScroll: true });
      else wrapInput?.focus?.({ preventScroll: true });
    });
  }

  createEffect(() =>
    env.setView({
      ctxs: ["global", "nav"],
      helpTitle: "Preferences",
      act: makeScrollAct(env, () => root),
      panes: { count: 2, current: prefIdx, go: focusPref },
    }),
  );

  return (
    <Frame title={{ name: "Preferences" }}>
      <div id="profile-content" ref={root} class="prof-body" tabindex="0" role="region" aria-label="Preferences">
        <Show when={env.me.mode !== "local"}>
          <p class="set-note prof-dev-note" role="note">
            Dev mode has no accounts or sign-in: only browser preferences are available here.
          </p>
        </Show>
        <ProfileGroup id="profile-prefs-display" title="Display">
          <ProfileRow
            id="profile-pref-theme"
            name="Theme"
            help="Colour scheme for k9w. Changes apply immediately."
            meta={<span class="prof-val">{describeTheme()}</span>}
            onFocusIn={() => setPrefIdx(0)}
            control={
              <button ref={themeBtn} type="button" class="btn" onClick={() => props.onTheme()}>
                &lt;Change theme&gt;
              </button>
            }
          />
          <ProfileRow
            id="profile-pref-wrap"
            name="Wrap long lines"
            help="Soft-wrap long lines in Describe, YAML and Logs views."
            onFocusIn={() => setPrefIdx(1)}
            control={
              <Check
                id="profile-wrap"
                class="set-bool"
                checked={wrap()}
                enterToggles
                inputRef={(el) => (wrapInput = el)}
                aria-labelledby="profile-pref-wrap-name"
                onChange={toggleWrap}
              />
            }
          />
        </ProfileGroup>
      </div>
    </Frame>
  );
}

function AiSection(props: { onApiKeys: () => void }): JSX.Element {
  const env = useEnv();
  let root!: HTMLDivElement;
  let keysBtn!: HTMLButtonElement;

  onMount(() => focusIfFree(root));
  createEffect(() =>
    env.setView({
      ctxs: ["global", "nav"],
      helpTitle: "AI",
      act: makeScrollAct(env, () => root),
      panes: { count: 1, current: () => 0, go: () => queueMicrotask(() => keysBtn?.focus?.({ preventScroll: true })) },
    }),
  );

  return (
    <Frame title={{ name: "AI" }}>
      <div id="profile-content" ref={root} class="prof-body" tabindex="0" role="region" aria-label="AI">
        <ProfileGroup id="profile-ai-keys-group" title="API keys">
          <ProfileRow
            id="profile-ai-keys"
            name="Personal API keys"
            help="Use your own provider API keys for assistant questions instead of the shared key. Keys are stored encrypted on the server and never shown again."
            control={
              <button ref={keysBtn} type="button" class="btn" onClick={() => props.onApiKeys()}>
                &lt;Manage API keys&gt;
              </button>
            }
          />
        </ProfileGroup>
      </div>
    </Frame>
  );
}
