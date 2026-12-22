// Shared reactive state controller for ClusterAlertsPanel, created once per panel mount
// inside the panel's reactive owner so all drafts, effects, and polling stay coupled cleanly.

import { suppressFocusTip } from "../../components/InfoTip";
import { createEffect, createMemo, createSignal, onCleanup, onMount } from "solid-js";
import { errorText, getNamespaces } from "../../api";
import { withStepUp } from "../../auth/stepup";
import {
  clearShadowedAlertChannel,
  DEFAULT_MAX_PER_HOUR,
  DEFAULT_REPEAT_HOURS,
  defaultRule,
  getClusterAlerts,
  getTelegramChats,
  kindsForCluster,
  newClusterLinkCode,
  sendClusterAlertTest,
  testClusterAlertToken,
  testClusterMattermost,
  unlinkClusterGroup,
  type AlertChannelView,
  type AlertSettings,
  type AlertsView,
  type Kind,
  type Rule,
  type TelegramChatsView,
} from "./api";
import {
  channelsDirty as areChannelsDirty,
  channelViewsToDrafts,
  effectiveSavedChannels,
  formatMattermostTestResult,
  isChannelFileManaged,
  newChannelDraft,
  validateChannelDraft,
  validateMattermostDraft,
  validateMattermostTest,
  validateSendOnlyChatId,
  validateTelegramChatId,
  type ChannelDraft,
  type ChannelType,
  type MattermostFieldErrors,
  type MattermostTestState,
} from "./mattermost";
import { createRoutingStore } from "./routingStore";
import { saveClusterAlerts, type AlertsPanelFlags } from "./save";
import {
  fitTokenError,
  hasDefaultDisplayName,
  sameList,
  sameRule,
  SUPER_ADMIN_ONLY,
  visibleRows,
  type ClusterAlertsPanelProps,
  type RowId,
  type TokenTestState,
} from "./shared";

/** A section of the panel: one entry of the sub-sidebar when it is a tab of Admin > Clusters > Edit. */
export type AlertSectionId = "alerts" | "sources" | "channels" | `channel:${string}` | "rules" | "limits" | "routing" | "assistant" | "silences" | "history" | "log";
export interface AlertSection {
  id: AlertSectionId;
  label: string;
  sub?: boolean;
  dirty?: boolean;
  err?: boolean;
}

/** The section a row is drawn in. */
export function sectionOfRow(id: RowId): AlertSectionId {
  if (id === "enabled") return "alerts";
  if (id.startsWith("channel:")) return id as AlertSectionId;
  if (id.startsWith("rule:")) return "rules";
  if (id === "repeatHours" || id === "maxPerHour" || id === "sendResolved") return "limits";
  return "assistant";
}

const REFRESH_MS = 10_000;
/** Background view refreshes ask for the groups a bot sees at most this often (the server caches Telegram's answers for a minute). */
const TG_CHATS_REFRESH_MS = 60_000;

export type LinkCodeState = {
  code: string;
  expires: string;
  channel: ChannelType;
  channelId?: string;
};

export type UnlinkState = {
  channel: ChannelType;
  channelId?: string;
  label: string;
};

function singleChannelChanged(d: ChannelDraft, s?: AlertChannelView): boolean {
  if (!s) return true;
  if (d.type !== s.type || d.enabled !== s.enabled) return true;
  if (d.name.trim() !== (s.name ?? "").trim()) return true;
  if (d.clearToken || d.token.trim() !== "") return true;
  if (d.type === "telegram") {
    return d.chatId.trim() !== (s.chatId ?? "").trim() || d.receive !== (s.receive !== false);
  }
  if (d.type === "mattermost") {
    return (
      d.apiUrl.trim() !== (s.apiUrl ?? "").trim() ||
      d.wsUrl.trim() !== (s.wsUrl ?? "").trim() ||
      d.channelId.trim() !== (s.channelId ?? "").trim()
    );
  }
  return false;
}

export function createAlertsPanelStore(props: ClusterAlertsPanelProps) {
  const [view, setView] = createSignal<AlertsView | null>(null);
  const [err, setErr] = createSignal("");
  const [draftEnabled, setDraftEnabled] = createSignal<boolean | null>(null);
  const [draftChannels, setDraftChannels] = createSignal<ChannelDraft[] | null>(null);
  const [chEditingToken, setChEditingToken] = createSignal<Record<string, boolean>>({});
  const [chTokenTest, setChTokenTest] = createSignal<Record<string, TokenTestState | undefined>>({});
  const [chMmTest, setChMmTest] = createSignal<Record<string, MattermostTestState | undefined>>({});
  const [chShowErrors, setChShowErrors] = createSignal<Record<string, boolean>>({});
  const [tokenSaving] = createSignal(false);
  const [draftSettings, setDraftSettings] = createSignal<AlertSettings | null>(null);
  const [editingRuleNs, setEditingRuleNs] = createSignal<Record<string, boolean>>({});
  const [code, setCode] = createSignal<LinkCodeState | null>(null);
  const [unlinking, setUnlinking] = createSignal<UnlinkState | null>(null);
  const [showKeys, setShowKeys] = createSignal(false);
  const [saving, setSaving] = createSignal(false);
  const [selId, setSelId] = createSignal<RowId>("enabled");
  const [clusterNamespaces, setClusterNamespaces] = createSignal<string[]>([]);
  /** Per saved Telegram channel ID: the groups its bot sees and its status there (super-admin only). */
  const [tgChats, setTgChats] = createSignal<Record<string, TelegramChatsView | undefined>>({});
  let tgChatsAt = 0;

  let listEl: HTMLDivElement | undefined;
  const flags: AlertsPanelFlags = { alive: true, tokenTestSeq: {}, mmTestSeq: {}, storedTokenTested: false };

  const flash = (msg: string, level: "info" | "ok" | "warn" | "err" = "info") => props.onFlash?.(msg, level);
  /** The routing configuration (Alertmanager YAML and receiver bindings): its draft is saved with the rest. */
  const routing = createRoutingStore(() => props.cluster.id, flash);
  onCleanup(() => routing.dispose());
  const focusList = () => queueMicrotask(() => listEl?.focus({ preventScroll: true }));

  /** Groups each saved Telegram channel's bot sees (super-admin only; others never ask). A failed read leaves that channel unknown. */
  async function loadTgChats(v: AlertsView, background: boolean) {
    if (!v.canManageBot) {
      setTgChats({});
      return;
    }
    const now = Date.now();
    if (background && now - tgChatsAt < TG_CHATS_REFRESH_MS) return;
    tgChatsAt = now;
    const ids = effectiveSavedChannels(v)
      .filter((c) => c.type === "telegram" && c.tokenSet && c.id)
      .map((c) => c.id);
    const next: Record<string, TelegramChatsView | undefined> = {};
    await Promise.all(
      ids.map(async (id) => {
        try {
          next[id] = await getTelegramChats(props.cluster.id, id, { background });
        } catch {
          // unknown: the checklist shows "?" for this channel
        }
      }),
    );
    if (flags.alive) setTgChats(next);
  }

  async function load(background = false, keepErr = false) {
    try {
      const v = await getClusterAlerts(props.cluster.id, { background });
      if (!flags.alive) return;
      const prev = view();
      if (!v.tokenSet || prev?.tokenSource !== v.tokenSource) flags.storedTokenTested = false;
      setView(v);
      void loadTgChats(v, background);
      if (!keepErr) setErr("");
      // Clear active link code when the targeted channel just completed linking.
      const activeCode = code();
      if (activeCode) {
        const list = effectiveSavedChannels(v);
        const target = activeCode.channelId ? list.find((c) => c.id === activeCode.channelId) : list[0];
        const prevList = prev ? effectiveSavedChannels(prev) : [];
        const prevTarget = activeCode.channelId ? prevList.find((c) => c.id === activeCode.channelId) : prevList[0];
        if (target?.type === "telegram" && target.linked && (!prevTarget?.linked || prevTarget.linkedAt !== target.linkedAt)) {
          setCode(null);
        } else if (
          target?.type === "mattermost" &&
          target.channelId &&
          (!prevTarget?.channelId || prevTarget.channelId !== target.channelId || prevTarget.linkedAt !== target.linkedAt)
        ) {
          setCode(null);
        }
      }
    } catch (e) {
      if (!flags.alive) return;
      setErr(errorText(e));
    }
  }

  createEffect(() => {
    const cid = props.cluster.id;
    getNamespaces({ cluster: cid, background: true }).then(
      (ns) => {
        if (flags.alive && props.cluster.id === cid) setClusterNamespaces(ns);
      },
      () => {
        if (flags.alive && props.cluster.id === cid) setClusterNamespaces([]);
      },
    );
  });

  onMount(() => {
    void load(false);
    if (!props.embedded || !document.activeElement?.closest('[role="tab"]')) focusList();
  });
  const timer = setInterval(() => void load(true), REFRESH_MS);
  onCleanup(() => {
    flags.alive = false;
    clearInterval(timer);
  });

  const canManageBot = () => view()?.canManageBot === true;
  const savedChannels = createMemo((): AlertChannelView[] => effectiveSavedChannels(view()));
  const savedById = createMemo(() => new Map(savedChannels().map((c) => [c.id, c])));
  const channels = createMemo((): ChannelDraft[] => draftChannels() ?? channelViewsToDrafts(view()));
  const savedChannelFor = (d: ChannelDraft): AlertChannelView | undefined => (d.id ? savedById().get(d.id) : undefined);

  const enabledVal = () => draftEnabled() ?? view()?.enabled ?? false;
  /** Helm turns the alerts on (alerts.enabled / --alerts, primary cluster): the switch is shown, not changed here. Off is the chart default, not a Helm choice. */
  const enabledHelmSet = () => !!view()?.deploymentEnabled;
  /** Helm turns the resolved messages on (alerts.sendResolved / --alerts-send-resolved) for every cluster. */
  const resolvedHelmSet = () => !!view()?.deploymentSendResolved;
  const defaultNameWarn = createMemo(() => {
    if (!enabledVal()) return false;
    const v = view();
    const dn = props.cluster.label || (props.cluster.displayName !== undefined ? props.cluster.displayName : v?.displayName);
    return hasDefaultDisplayName(props.cluster.id || v?.cluster || "", dn);
  });
  const settings = (): AlertSettings | null => draftSettings() ?? view()?.settings ?? null;
  const isPrimary = () => Boolean(view()?.primary ?? props.cluster.primary);
  const visibleKinds = createMemo(() => kindsForCluster(isPrimary()));


  const editSettings = (fn: (s: AlertSettings) => void) => {
    const next = structuredClone(settings()!);
    fn(next);
    setDraftSettings(next);
  };
  const editRule = (k: Kind, patch: Partial<Rule>) => editSettings((s) => void (s.rules[k] = { ...s.rules[k], ...patch }));

  const enabledDirty = () => {
    const v = view();
    return v !== null && draftEnabled() !== null && draftEnabled() !== v.enabled;
  };
  const channelsDirty = () => {
    const d = draftChannels();
    return d !== null && areChannelsDirty(d, savedChannels());
  };
  const channelDirtyCount = () => {
    const d = draftChannels();
    const s = savedChannels();
    if (!d || !areChannelsDirty(d, s)) return 0;
    const byID = savedById();
    const presentIDs = new Set(d.filter((c) => c.id).map((c) => c.id));
    let n = 0;
    for (const c of d) {
      if (!c.id || singleChannelChanged(c, byID.get(c.id))) n++;
    }
    for (const old of s) {
      if (!presentIDs.has(old.id)) n++;
    }
    return n || 1;
  };
  const isChannelDirty = (d: ChannelDraft) => {
    if (!d.id) return true;
    return singleChannelChanged(d, savedById().get(d.id));
  };
  const ruleDirty = (k: Kind) => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && !sameRule(s.rules[k], v.settings.rules[k], k);
  };
  const repeatDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && s.repeatHours !== v.settings.repeatHours;
  };
  const maxDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && s.maxPerHour !== v.settings.maxPerHour;
  };
  const resolvedDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && Boolean(s.sendResolved) !== Boolean(v.settings.sendResolved);
  };
  const chatDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && s.chat !== v.settings.chat;
  };
  const privateSecretsDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && Boolean(s.privateSecrets) !== Boolean(v.settings.privateSecrets);
  };
  const secretsInChatDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && Boolean(s.secretsInChat) !== Boolean(v.settings.secretsInChat);
  };
  const mmSecretsInChatDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && Boolean(s.mmSecretsInChat) !== Boolean(v.settings.mmSecretsInChat);
  };
  const roleDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && s.identity.role !== v.settings.identity.role;
  };
  const nsDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && !sameList(s.identity.namespaces, v.settings.identity.namespaces);
  };
  const modelDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && s.model !== v.settings.model;
  };
  const settingsDirty = () =>
    visibleKinds().some(ruleDirty) || repeatDirty() || maxDirty() || resolvedDirty() || chatDirty() || privateSecretsDirty() || secretsInChatDirty() || mmSecretsInChatDirty() || roleDirty() || nsDirty() || modelDirty();

  const channelHasErr = (d: ChannelDraft) => Object.keys(channelErrors(d)).length > 0;
  const sections = createMemo((): AlertSection[] => {
    const out: AlertSection[] = [{ id: "alerts", label: "Alerts", dirty: enabledDirty() }];
    const on = enabledVal();
    if (on && canManageBot()) out.push({ id: "sources", label: "Sources" });
    if (on) {
      const chs = channels();
      out.push({ id: "channels", label: `Channels (${chs.length})`, dirty: channelsDirty(), err: chs.some(channelHasErr) });
      for (const c of chs) {
        const name = c.name.trim() || (c.type === "mattermost" ? "Mattermost-compatible" : "Telegram");
        out.push({ id: `channel:${c.key}`, label: name, sub: true, dirty: isChannelDirty(c), err: channelHasErr(c) });
      }
      out.push(
        { id: "rules", label: "Rules", dirty: visibleKinds().some(ruleDirty) },
        { id: "limits", label: "Limits", dirty: repeatDirty() || maxDirty() || resolvedDirty() },
        { id: "routing", label: "Routing", dirty: routing.dirty() },
        { id: "assistant", label: "Assistant in the group", dirty: chatDirty() || privateSecretsDirty() || secretsInChatDirty() || mmSecretsInChatDirty() || roleDirty() || nsDirty() || modelDirty() },
      );
    }
    const muted = view()?.muted?.length ?? 0;
    if (on || muted > 0) out.push({ id: "silences", label: "Silences" });
    if (on) out.push({ id: "history", label: "History" }, { id: "log", label: `Delivery log (${view()?.deliveries.length ?? 0})` });
    return out;
  });
  const setSection = (id: AlertSectionId) => {
    setSectionSel(id);
    const first = rows()[0];
    if (first) setSelId(first);
  };

  const allRows = createMemo(() => visibleRows(enabledVal(), channels().map((c) => c.key), isPrimary()));
  // Embedded in Admin > Clusters > Edit the panel shows one section at a time (sub-sidebar);
  // the j/k cursor then moves over that section's rows only.
  const [sectionSel, setSectionSel] = createSignal<AlertSectionId>("alerts");
  const section = (): AlertSectionId => {
    const cur = sectionSel();
    return sections().some((x) => x.id === cur) ? cur : "alerts";
  };
  const rows = createMemo((): RowId[] => {
    const list = allRows();
    if (!props.embedded) return list;
    const sec = section();
    if (sec === "channels") return list.filter((r) => r.startsWith("channel:"));
    return list.filter((r) => sectionOfRow(r) === sec);
  });
  const activeRowId = createMemo((): RowId => {
    const list = rows();
    const cur = selId();
    return list.includes(cur) ? cur : (list[0] ?? "enabled");
  });
  const sel = () => rows().indexOf(activeRowId());
  const isSel = (id: RowId) => activeRowId() === id;
  const setSelRow = (id: RowId) => setSelId(id);

  /** Changes of the alerts settings and channels, without the routing draft (saved on its own). */
  const alertsChangeCount = createMemo(() => {
    let n = 0;
    if (enabledDirty()) n++;
    n += channelDirtyCount();
    for (const k of visibleKinds()) if (ruleDirty(k)) n++;
    if (repeatDirty()) n++;
    if (maxDirty()) n++;
    if (resolvedDirty()) n++;
    if (chatDirty()) n++;
    if (privateSecretsDirty()) n++;
    if (secretsInChatDirty()) n++;
    if (mmSecretsInChatDirty()) n++;
    if (roleDirty()) n++;
    if (nsDirty()) n++;
    if (modelDirty()) n++;
    return n;
  });
  const changeCount = () => alertsChangeCount() + (routing.dirty() ? 1 : 0);

  createEffect(() => props.onDirtyChange?.(changeCount() > 0));
  createEffect(() => {
    const dn = view()?.displayName;
    if (dn) props.onDisplayName?.(dn);
  });

  const setChannelTokenTest = (key: string, val: TokenTestState | null) =>
    setChTokenTest((prev) => ({ ...prev, [key]: val ?? undefined }));
  const setChannelMmTest = (key: string, val: MattermostTestState | null) =>
    setChMmTest((prev) => ({ ...prev, [key]: val ?? undefined }));
  const setChannelShowErrors = (key: string, show: boolean) =>
    setChShowErrors((prev) => ({ ...prev, [key]: show }));

  function clearChannelDraftStates() {
    for (const k of Object.keys(flags.tokenTestSeq)) flags.tokenTestSeq[k] = (flags.tokenTestSeq[k] ?? 0) + 1;
    for (const k of Object.keys(flags.mmTestSeq)) flags.mmTestSeq[k] = (flags.mmTestSeq[k] ?? 0) + 1;
    setChEditingToken({});
    setChTokenTest({});
    setChMmTest({});
    setChShowErrors({});
  }

  function clearDrafts() {
    setDraftEnabled(null);
    setDraftChannels(null);
    clearChannelDraftStates();
    setDraftSettings(null);
    setEditingRuleNs({});
    routing.discard();
  }

  function updateChannel(key: string, patch: Partial<ChannelDraft>) {
    const list = channels();
    setDraftChannels(list.map((c) => (c.key === key ? { ...c, ...patch } : c)));
  }

  function addChannel(type: ChannelType = "telegram") {
    if (!canManageBot()) return flash(SUPER_ADMIN_ONLY, "warn");
    const next = newChannelDraft(type);
    setDraftChannels([...channels(), next]);
    if (props.embedded) setSectionSel(`channel:${next.key}`);
    setSelId(`channel:${next.key}`);
    queueMicrotask(() => {
      if (typeof document !== "undefined" && typeof document.getElementById === "function") {
        const el = document.getElementById(`al-ch-name-${next.key}`) as HTMLInputElement | null;
        // Focus from <Add channel>, not from the keyboard: keep the Name tip closed.
        suppressFocusTip(() => el?.focus());
      }
    });
  }

  function removeChannel(key: string) {
    if (!canManageBot()) return flash(SUPER_ADMIN_ONLY, "warn");
    const target = channels().find((c) => c.key === key);
    if (!target) return;
    if (isChannelFileManaged(savedChannelFor(target))) {
      return flash("Configured from deployment file; change or remove it there", "warn");
    }
    setDraftChannels(channels().filter((c) => c.key !== key));
  }

  function setChannelTypeForRow(key: string, type: ChannelType) {
    if (!canManageBot()) return flash(SUPER_ADMIN_ONLY, "warn");
    const target = channels().find((c) => c.key === key);
    if (!target) return;
    if (isChannelFileManaged(savedChannelFor(target))) {
      return flash("Configured from deployment file; change or remove it there", "warn");
    }
    flags.tokenTestSeq[key] = (flags.tokenTestSeq[key] ?? 0) + 1;
    flags.mmTestSeq[key] = (flags.mmTestSeq[key] ?? 0) + 1;
    setChannelTokenTest(key, null);
    setChannelMmTest(key, null);
    setChannelShowErrors(key, false);
    setChEditingToken((prev) => ({ ...prev, [key]: false }));
    updateChannel(key, { type, token: "", clearToken: false });
  }

  function toggleChannelEnabled(key: string) {
    if (!canManageBot()) return flash(SUPER_ADMIN_ONLY, "warn");
    const target = channels().find((c) => c.key === key);
    if (!target) return;
    updateChannel(key, { enabled: !target.enabled });
  }

  /** Telegram "Receive messages" switch; off makes the channel send-only (needs a Chat ID). */
  function toggleChannelReceive(key: string) {
    if (!canManageBot()) return flash(SUPER_ADMIN_ONLY, "warn");
    const target = channels().find((c) => c.key === key);
    if (!target || target.type !== "telegram") return;
    if (savedChannelFor(target)?.receiveSource === "file") {
      return flash("Configured from deployment file; change it there", "warn");
    }
    updateChannel(key, { receive: !target.receive });
  }

  function onChannelTokenInput(key: string, value: string) {
    flags.tokenTestSeq[key] = (flags.tokenTestSeq[key] ?? 0) + 1;
    flags.mmTestSeq[key] = (flags.mmTestSeq[key] ?? 0) + 1;
    setChannelTokenTest(key, null);
    setChannelMmTest(key, null);
    updateChannel(key, { token: value, clearToken: false });
  }

  function canClearChannelToken(target: ReturnType<typeof channels>[number] | undefined): boolean {
    if (!target || !canManageBot() || target.type !== "telegram") return false;
    const saved = savedChannelFor(target);
    return Boolean(saved && saved.tokenSet && saved.storable && saved.tokenSource !== "file");
  }

  function toggleClearChannelToken(key: string) {
    const target = channels().find((c) => c.key === key);
    if (!canClearChannelToken(target)) return;
    const nextClear = !target!.clearToken;
    flags.tokenTestSeq[key] = (flags.tokenTestSeq[key] ?? 0) + 1;
    setChannelTokenTest(key, null);
    setChEditingToken((prev) => ({ ...prev, [key]: false }));
    updateChannel(key, { clearToken: nextClear, token: nextClear ? "" : target!.token });
  }

  function startEditChannelToken(key: string) {
    flags.tokenTestSeq[key] = (flags.tokenTestSeq[key] ?? 0) + 1;
    flags.mmTestSeq[key] = (flags.mmTestSeq[key] ?? 0) + 1;
    setChannelTokenTest(key, null);
    setChannelMmTest(key, null);
    setChEditingToken((prev) => ({ ...prev, [key]: true }));
    updateChannel(key, { token: "", clearToken: false });
    queueMicrotask(() => {
      if (typeof document !== "undefined" && typeof document.getElementById === "function") {
        const el = (document.getElementById(`al-ch-tok-${key}`) ?? document.getElementById(`al-ch-mm-tok-${key}`)) as HTMLInputElement | null;
        suppressFocusTip(() => el?.focus());
      }
    });
  }

  function cancelEditChannelToken(key: string) {
    flags.tokenTestSeq[key] = (flags.tokenTestSeq[key] ?? 0) + 1;
    flags.mmTestSeq[key] = (flags.mmTestSeq[key] ?? 0) + 1;
    setChannelTokenTest(key, null);
    setChannelMmTest(key, null);
    setChEditingToken((prev) => ({ ...prev, [key]: false }));
    updateChannel(key, { token: "" });
    focusList();
  }

  function channelErrors(d: ChannelDraft): MattermostFieldErrors {
    const saved = savedChannelFor(d);
    const showAll = Boolean(chShowErrors()[d.key]);
    if (d.type === "telegram") {
      if (saved?.linkSource === "file") return {};
      const chatDirty = saved ? d.chatId.trim() !== (saved.chatId ?? "").trim() : d.chatId.trim() !== "";
      const receiveDirty = d.receive !== (saved ? saved.receive !== false : true);
      if (!showAll && !chatDirty && !receiveDirty) return {};
      const chatErr = validateTelegramChatId(d.chatId) ?? validateSendOnlyChatId(d);
      return chatErr ? { chatId: chatErr } : {};
    }
    if (d.type !== "mattermost") return {};
    const fileCfg = saved?.configSource === "file" || saved?.source === "file";
    const apiDirty = saved ? d.apiUrl.trim() !== (saved.apiUrl ?? "").trim() : d.apiUrl.trim() !== "";
    const wsDirty = saved ? d.wsUrl.trim() !== (saved.wsUrl ?? "").trim() : d.wsUrl.trim() !== "";
    const chDirty = saved ? d.channelId.trim() !== (saved.channelId ?? "").trim() : d.channelId.trim() !== "";
    const tokDirty = d.token.trim() !== "" || d.clearToken;
    if (!showAll && !apiDirty && !wsDirty && !chDirty && !tokDirty) return {};
    const all = validateMattermostDraft(
      {
        apiUrl: fileCfg ? saved?.apiUrl || "https://example.invalid" : d.apiUrl,
        wsUrl: d.wsUrl,
        channelId: d.channelId,
        token: d.token,
      },
      Boolean(saved?.tokenSet) && !d.clearToken,
    );
    if (showAll) {
      return fileCfg ? { ...(all.channelId ? { channelId: all.channelId } : {}), ...(all.token ? { token: all.token } : {}) } : all;
    }
    return {
      ...(!fileCfg && apiDirty && all.apiUrl ? { apiUrl: all.apiUrl } : {}),
      ...(!fileCfg && wsDirty && all.wsUrl ? { wsUrl: all.wsUrl } : {}),
      ...(chDirty && all.channelId ? { channelId: all.channelId } : {}),
    };
  }

  async function runChannelTokenTest(key: string) {
    const target = channels().find((c) => c.key === key);
    if (!target || target.type !== "telegram") return;
    const tok = target.token.trim();
    const seq = (flags.tokenTestSeq[key] = (flags.tokenTestSeq[key] ?? 0) + 1);
    setChannelTokenTest(key, { state: "running" });
    try {
      const res = await testClusterAlertToken(props.cluster.id, tok, target.id || undefined);
      if (!flags.alive || seq !== flags.tokenTestSeq[key]) return;
      if (res.ok) {
        if (tok === "") flags.storedTokenTested = true;
        const text = res.botName ? `ok · @${res.botName} (${res.ms} ms)` : `ok (${res.ms} ms)`;
        setChannelTokenTest(key, { state: "ok", text });
      } else {
        setChannelTokenTest(key, { state: "err", error: fitTokenError(res.error || "token test failed") });
      }
    } catch (e) {
      if (!flags.alive || seq !== flags.tokenTestSeq[key]) return;
      setChannelTokenTest(key, { state: "err", error: errorText(e) });
    }
  }

  async function runChannelMmTest(key: string) {
    const target = channels().find((c) => c.key === key);
    if (!target || target.type !== "mattermost") return;
    const saved = savedChannelFor(target);
    const fileCfg = saved?.configSource === "file" || saved?.source === "file";
    if (fileCfg) {
      const seq = (flags.mmTestSeq[key] = (flags.mmTestSeq[key] ?? 0) + 1);
      setChannelMmTest(key, { state: "running" });
      try {
        const res = await testClusterMattermost(props.cluster.id, { ...(target.id ? { alertChannelId: target.id } : {}) });
        if (!flags.alive || seq !== flags.mmTestSeq[key]) return;
        setChannelMmTest(key, formatMattermostTestResult(res));
      } catch (e) {
        if (!flags.alive || seq !== flags.mmTestSeq[key]) return;
        setChannelMmTest(key, { state: "err", error: errorText(e) });
      }
      return;
    }

    const apiUrl = target.apiUrl.trim();
    const wsUrl = target.wsUrl.trim();
    const channelId = target.channelId.trim();
    const token = canManageBot() && (saved ? saved.storable : view()?.tokenStorable) ? target.token.trim() : "";
    const hasExistingToken = Boolean(saved?.tokenSet) && !target.clearToken;
    const bad = validateMattermostTest({ apiUrl, wsUrl, channelId, token }, hasExistingToken);
    if (bad) {
      setChannelShowErrors(key, true);
      setChannelMmTest(key, { state: "err", error: bad });
      return;
    }
    const seq = (flags.mmTestSeq[key] = (flags.mmTestSeq[key] ?? 0) + 1);
    setChannelMmTest(key, { state: "running" });
    try {
      const res = await testClusterMattermost(props.cluster.id, {
        apiUrl,
        ...(wsUrl ? { wsUrl } : {}),
        ...(channelId ? { channelId } : {}),
        ...(token ? { token } : {}),
        ...(target.id ? { alertChannelId: target.id } : {}),
      });
      if (!flags.alive || seq !== flags.mmTestSeq[key]) return;
      setChannelMmTest(key, formatMattermostTestResult(res));
    } catch (e) {
      if (!flags.alive || seq !== flags.mmTestSeq[key]) return;
      setChannelMmTest(key, { state: "err", error: errorText(e) });
    }
  }

  async function doLinkCode(channel: ChannelType = "telegram", channelId?: string) {
    const v = view();
    if (!v) return;
    if (!v.canManageBot) return flash(SUPER_ADMIN_ONLY, "warn");
    if (!v.enabled) return flash("turn alerts on and save first", "warn");
    const saved = channelId ? savedById().get(channelId) : undefined;
    if (channel === "telegram") {
      if ((saved?.linkSource ?? v.linkSource) === "file") {
        return flash("Telegram group is set in the deployment (Helm)", "warn");
      }
      const draft = channelId ? channels().find((c) => c.id === channelId) : undefined;
      if (saved?.receive === false || draft?.receive === false) {
        return flash("send-only channel (Receive messages off): set its Chat ID instead", "warn");
      }
    } else {
      if (saved?.channelSource === "file") return flash("Channel is set in the deployment (Helm)", "warn");
      if (!saved?.configured) return flash("save Mattermost-compatible API URL and token first", "warn");
    }
    try {
      const c = await withStepUp(() => newClusterLinkCode(props.cluster.id, channel, channelId));
      setCode({ ...c, channel, channelId });
      await load(false);
      props.onChanged?.();
    } catch (e) {
      const msg = errorText(e);
      setErr(msg);
      flash(msg, "err");
    }
  }

  function askUnlink(channel: ChannelType = "telegram", channelId?: string, label?: string) {
    const v = view();
    if (!v) return;
    if (!v.canManageBot) return flash(SUPER_ADMIN_ONLY, "warn");
    const saved = channelId ? savedById().get(channelId) : undefined;
    if (channel === "mattermost") {
      if (saved?.channelSource === "file") return flash("Channel is set in the deployment (Helm)", "warn");
      if (!saved?.channelId) return flash("no channel is linked", "warn");
      setUnlinking({ channel: "mattermost", channelId, label: label || saved.name || `#${saved.channelName || saved.channelId}` });
      return;
    }
    if ((saved?.linkSource ?? v.linkSource) === "file") return flash("Telegram group is set in the deployment (Helm)", "warn");
    if (!(saved?.linked ?? v.linked)) return flash("no group is linked", "warn");
    setUnlinking({ channel: "telegram", channelId, label: label || saved?.name || saved?.chatTitle || "Telegram group" });
  }

  async function doUnlink() {
    const u = unlinking();
    if (!u) return;
    setUnlinking(null);
    try {
      await withStepUp(() => unlinkClusterGroup(props.cluster.id, u.channel, u.channelId));
      setCode(null);
      await load(false);
      const curDrafts = draftChannels();
      if (curDrafts) {
        setDraftChannels(
          curDrafts.map((c) => {
            if (u.channelId ? c.id !== u.channelId : c.type !== u.channel) return c;
            return u.channel === "mattermost" ? { ...c, channelId: "" } : { ...c, chatId: "" };
          }),
        );
      }
      props.onChanged?.();
      flash(
        u.channel === "mattermost"
          ? `unlinked Mattermost-compatible channel for ${props.cluster.id}`
          : `unlinked Telegram group for ${props.cluster.id}`,
      );
    } catch (e) {
      const msg = errorText(e);
      setErr(msg);
      flash(msg, "err");
    }
  }

  const isSavedChannelReady = (c: AlertChannelView) =>
    c.enabled && (c.type === "telegram" ? Boolean(c.linked && c.tokenSet) : Boolean(c.configured && c.channelId));

  const canSendTest = (channelId?: string) => {
    const v = view();
    if (!v || !v.enabled) return false;
    const list = savedChannels();
    if (channelId) {
      const c = list.find((x) => x.id === channelId);
      return c ? isSavedChannelReady(c) : false;
    }
    return list.some(isSavedChannelReady);
  };

  async function doTest(channelId?: string) {
    const v = view();
    if (!v) return;
    if (!v.enabled) return flash("alerts are off for this cluster", "warn");
    if (!canSendTest(channelId)) {
      return flash(channelId ? "channel is disabled or not ready" : "no enabled channel is linked/ready", "warn");
    }
    try {
      await sendClusterAlertTest(props.cluster.id, channelId);
      await load(false);
      props.onChanged?.();
      flash(`test message sent for ${props.cluster.id}`, "ok");
    } catch (e) {
      const msg = errorText(e);
      setErr(msg);
      flash(msg, "err");
    }
  }

  function discardAll() {
    if (changeCount() === 0) {
      return flash("no changes to discard", "warn");
    }
    clearDrafts();
    flash("changes discarded");
  }

  const save = async (): Promise<string | null> => {
    // Settings and channels first (a new channel gets its id there), then the routing that may name it.
    let res: string | null = null;
    if (alertsChangeCount() > 0 || changeCount() === 0) res = await saveAlerts();
    if (!res && routing.dirty()) {
      res = await routing.save();
      if (res) {
        if (props.embedded) setSection("routing");
        else flash(res, "err");
      } else {
        flash("routing configuration saved", "ok");
      }
    }
    return res;
  };

  const saveAlerts = async () => {
    const res = await saveClusterAlerts({
      props,
      flags,
      view,
      saving,
      setSaving,
      tokenSaving,
      setErr,
      changeCount: alertsChangeCount,
      canManageBot,
      channels,
      savedChannels,
      setDraftChannels,
      chTokenTest,
      setChannelTokenTest,
      setChannelShowErrors,
      clearChannelDraftStates,
      draftEnabled,
      setDraftEnabled,
      setDraftSettings,
      setEditingRuleNs,
      enabledVal,
      settings,
      enabledDirty,
      channelsDirty,
      settingsDirty,
      flash,
      load,
    });
    // A failed Save never hides an error in a section that is not shown.
    if (props.embedded) {
      const bad = sections().find((x) => x.err);
      if (bad) setSection(bad.id);
    }
    return res;
  };

  props.ref?.({
    isDirty: () => changeCount() > 0,
    save,
    discard: clearDrafts,
    focus: focusList,
  });

  function undoRow(id: RowId) {
    const v = view();
    if (!v) return;
    if (id === "enabled") return setDraftEnabled(null);
    if (id.startsWith("channel:")) {
      const key = id.slice(8);
      const saved = savedChannels().find((c) => c.id === key);
      if (!saved) {
        setDraftChannels(channels().filter((c) => c.key !== key));
      } else {
        const restored: ChannelDraft = {
          key: saved.id,
          id: saved.id,
          name: saved.name ?? "",
          type: saved.type,
          enabled: saved.enabled,
          token: "",
          clearToken: false,
          chatId: saved.chatId ?? "",
          receive: saved.receive !== false,
          apiUrl: saved.apiUrl ?? "",
          wsUrl: saved.wsUrl ?? "",
          channelId: saved.channelId ?? "",
        };
        setDraftChannels(channels().map((c) => (c.key === key ? restored : c)));
      }
      setChannelTokenTest(key, null);
      setChannelMmTest(key, null);
      setChannelShowErrors(key, false);
      setChEditingToken((prev) => ({ ...prev, [key]: false }));
      return;
    }
    if (id.startsWith("rule:")) {
      const k = id.slice(5) as Kind;
      return editSettings((s) => void (s.rules[k] = structuredClone(v.settings.rules[k])));
    }
    if (id === "repeatHours") return editSettings((s) => void (s.repeatHours = v.settings.repeatHours));
    if (id === "maxPerHour") return editSettings((s) => void (s.maxPerHour = v.settings.maxPerHour));
    if (id === "sendResolved") return editSettings((s) => void (s.sendResolved = Boolean(v.settings.sendResolved)));
    if (id === "chat") return editSettings((s) => void (s.chat = v.settings.chat));
    if (id === "privateSecrets") return editSettings((s) => void (s.privateSecrets = Boolean(v.settings.privateSecrets)));
    if (id === "secretsInChat") return editSettings((s) => void (s.secretsInChat = Boolean(v.settings.secretsInChat)));
    if (id === "mmSecretsInChat") return editSettings((s) => void (s.mmSecretsInChat = Boolean(v.settings.mmSecretsInChat)));
    if (id === "role") return editSettings((s) => void (s.identity.role = v.settings.identity.role));
    if (id === "namespaces") return editSettings((s) => void (s.identity.namespaces = [...v.settings.identity.namespaces]));
    if (id === "model") return editSettings((s) => void (s.model = v.settings.model));
  }

  function resetRowToDefault(id: RowId) {
    const v = view();
    if (!v) return;
    if (id === "enabled") return setDraftEnabled(v.deploymentEnabled);
    if (id.startsWith("rule:")) {
      const k = id.slice(5) as Kind;
      return editSettings((s) => void (s.rules[k] = defaultRule(k, v.forecastMetricsConfigured)));
    }
    if (id === "repeatHours") return editSettings((s) => void (s.repeatHours = DEFAULT_REPEAT_HOURS));
    if (id === "maxPerHour") return editSettings((s) => void (s.maxPerHour = DEFAULT_MAX_PER_HOUR));
    if (id === "sendResolved") return editSettings((s) => void (s.sendResolved = resolvedHelmSet()));
    if (!canManageBot()) return;
    if (id === "chat") return editSettings((s) => void (s.chat = true));
    if (id === "privateSecrets") return editSettings((s) => void (s.privateSecrets = false));
    if (id === "secretsInChat") return editSettings((s) => void (s.secretsInChat = false));
    if (id === "mmSecretsInChat") return editSettings((s) => void (s.mmSecretsInChat = false));
    if (id === "role") return editSettings((s) => void (s.identity.role = "viewer"));
    if (id === "namespaces") return editSettings((s) => void (s.identity.namespaces = []));
    if (id === "model") return editSettings((s) => void (s.model = ""));
  }

  const rowClick = (id: RowId) => (e: MouseEvent) => {
    setSelId(id);
    if (!(e.target as HTMLElement).closest?.("input, button, select, [data-menu], [data-popup], .k-cmb")) focusList();
  };

  const inputBlurKeys = (e: KeyboardEvent) => {
    if (e.key === "Enter" || e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      focusList();
    }
  };

  async function clearShadowedChannel(channelId: string) {
    if (!canManageBot() || saving()) return;
    setSaving(true);
    try {
      const next = await withStepUp(() => clearShadowedAlertChannel(props.cluster.id, channelId));
      if (!flags.alive) return;
      setView(next);
      flash("cleared shadowed console alert fields", "ok");
    } catch (e) {
      flash(`clear shadowed fields: ${e instanceof Error ? e.message : String(e)}`, "err");
    } finally {
      if (flags.alive) setSaving(false);
    }
  }

  return {
    view,
    tgChats,
    err,
    enabledHelmSet,
    resolvedHelmSet,
    setDraftEnabled,
    channels,
    savedChannels,
    savedChannelFor,
    clearShadowedChannel,
    addChannel,
    removeChannel,
    updateChannel,
    setChannelTypeForRow,
    toggleChannelEnabled,
    toggleChannelReceive,
    onChannelTokenInput,
    canClearChannelToken,
    toggleClearChannelToken,
    startEditChannelToken,
    cancelEditChannelToken,
    runChannelTokenTest,
    runChannelMmTest,
    chEditingToken,
    chTokenTest,
    chMmTest,
    chShowErrors,
    channelErrors,
    isChannelDirty,
    channelsDirty,
    validateChannelDraft,
    doLinkCode,
    askUnlink,
    doUnlink,
    doTest,
    tokenSaving,
    editingRuleNs,
    setEditingRuleNs,
    code,
    unlinking,
    setUnlinking,
    showKeys,
    setShowKeys,
    saving,
    sel,
    visibleKinds,
    visibleRows: rows,
    activeRowId,
    sections,
    section,
    setSection,
    isSel,
    setSelRow,
    clusterNamespaces,
    setListEl: (el: HTMLDivElement | undefined) => {
      listEl = el;
    },
    flash,
    focusList,
    load,
    canManageBot,
    canSendTest,
    enabledVal,
    defaultNameWarn,
    settings,
    editSettings,
    editRule,
    enabledDirty,
    ruleDirty,
    repeatDirty,
    maxDirty,
    resolvedDirty,
    chatDirty,
    privateSecretsDirty,
    secretsInChatDirty,
    mmSecretsInChatDirty,
    roleDirty,
    nsDirty,
    modelDirty,
    changeCount,
    routing,
    discardAll,
    save,
    undoRow,
    resetRowToDefault,
    rowClick,
    inputBlurKeys,
    getOnOpenSetting: () => props.onOpenSetting,
  };
}

export type AlertsPanelStore = ReturnType<typeof createAlertsPanelStore>;
