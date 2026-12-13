// Shared reactive state controller for ClusterAlertsPanel, created once per panel mount
// inside the panel's reactive owner so all drafts, effects, and polling stay coupled cleanly.

import { createEffect, createMemo, createSignal, onCleanup, onMount, type Accessor, type Setter } from "solid-js";
import { ApiError, errorText, getNamespaces } from "../../api";
import { withStepUp } from "../../auth/stepup";
import {
  DEFAULT_MAX_PER_HOUR,
  DEFAULT_REPEAT_HOURS,
  defaultRule,
  getClusterAlerts,
  KINDS,
  newClusterLinkCode,
  putClusterAlertToken,
  sendClusterAlertTest,
  testClusterAlertToken,
  testClusterMattermost,
  unlinkClusterGroup,
  type AlertSettings,
  type AlertsView,
  type DeliveryChannel,
  type Kind,
  type Rule,
} from "./api";
import {
  effectiveChannelType,
  effectiveDelivery,
  formatMattermostTestResult,
  inferredChannelType,
  normalizeMattermost,
  validateMattermostDraft,
  validateMattermostTest,
  type ChannelType,
  type MattermostFieldErrors,
  type MattermostTestState,
} from "./mattermost";
import { saveClusterAlerts, type AlertsPanelFlags } from "./save";
import {
  sameList,
  sameRule,
  SUPER_ADMIN_ONLY,
  visibleRows,
  type ClusterAlertsPanelProps,
  type RowId,
  type TokenTestState,
} from "./shared";

const REFRESH_MS = 10_000;

/** Bot token editing, testing, clearing, and direct replacement actions. */
function createTokenActions(
  props: ClusterAlertsPanelProps,
  flags: AlertsPanelFlags,
  view: Accessor<AlertsView | null>,
  canEditToken: () => boolean,
  draftToken: Accessor<string>,
  setDraftToken: Setter<string>,
  setClearToken: Setter<boolean>,
  editingToken: Accessor<boolean>,
  setEditingToken: Setter<boolean>,
  setTokenSaving: Setter<boolean>,
  tokenTest: Accessor<TokenTestState | null>,
  setTokenTest: Setter<TokenTestState | null>,
  setErr: Setter<string>,
  flash: (msg: string, level?: "info" | "warn" | "err") => void,
  focusList: () => void,
  load: (background?: boolean, keepErr?: boolean) => Promise<void>,
) {
  function toggleClearToken() {
    if (!canEditToken() || !view()?.tokenSet) return;
    setClearToken((c) => {
      const next = !c;
      if (next) {
        ++flags.tokenTestSeq;
        setDraftToken("");
        setEditingToken(false);
        setTokenTest(null);
      }
      return next;
    });
  }

  function startEditToken() {
    ++flags.tokenTestSeq;
    setClearToken(false);
    setDraftToken("");
    setTokenTest(null);
    setEditingToken(true);
    queueMicrotask(() => (document.getElementById("al-in-token") as HTMLInputElement | null)?.focus());
  }

  function cancelEditToken() {
    ++flags.tokenTestSeq;
    setDraftToken("");
    setTokenTest(null);
    setEditingToken(false);
    focusList();
  }

  function onTokenInput(value: string) {
    setClearToken(false);
    setDraftToken(value);
    ++flags.tokenTestSeq;
    setTokenTest(null);
  }

  async function runTokenTest() {
    const tok = draftToken().trim();
    const seq = ++flags.tokenTestSeq;
    setTokenTest({ state: "running" });
    try {
      const res = await testClusterAlertToken(props.cluster.id, tok);
      if (!flags.alive || seq !== flags.tokenTestSeq) return;
      if (res.ok) {
        if (tok === "") flags.storedTokenTested = true;
        const text = res.botName ? `ok · @${res.botName} (${res.ms} ms)` : `ok (${res.ms} ms)`;
        setTokenTest({ state: "ok", text });
      } else {
        const rawErr = res.error || "token test failed";
        const errMsg = rawErr.replace(/set it in Admin > Clusters \(Alerts\),?\s*(or\s+)?/i, "paste one above, or set it in ");
        setTokenTest({ state: "err", error: errMsg });
      }
    } catch (e) {
      if (!flags.alive || seq !== flags.tokenTestSeq) return;
      setTokenTest({ state: "err", error: errorText(e) });
    }
  }

  async function saveEditedToken() {
    const tok = draftToken().trim();
    setTokenSaving(true);
    setErr("");
    try {
      await withStepUp(() => putClusterAlertToken(props.cluster.id, tok));
      ++flags.tokenTestSeq;
      setDraftToken("");
      setTokenTest(null);
      setEditingToken(false);
      await load(false);
      props.onChanged?.();
      flash(`bot token saved for ${props.cluster.id}`);
      focusList();
    } catch (e) {
      const msg =
        props.embedded && e instanceof ApiError && e.code === "stepup_required"
          ? "cancelled: saving needs a two-factor verification"
          : errorText(e);
      setErr(msg);
      flash(msg, "err");
    } finally {
      setTokenSaving(false);
    }
  }

  function onTokenKeyDown(e: KeyboardEvent) {
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      focusList();
      return;
    }
    if (e.key === "Enter") {
      e.preventDefault();
      e.stopPropagation();
      if (view()?.tokenSet && editingToken()) {
        if (tokenTest()?.state === "ok") {
          void saveEditedToken();
        } else if (draftToken().trim() !== "") {
          void runTokenTest();
        } else {
          focusList();
        }
      } else {
        focusList();
      }
    }
  }

  return { toggleClearToken, startEditToken, cancelEditToken, onTokenInput, runTokenTest, saveEditedToken, onTokenKeyDown };
}

export type LinkCodeState = { code: string; expires: string; channel: "telegram" | "mattermost" };

/** Telegram group & Mattermost-compatible channel link code, unlink, and test message actions. */
function createGroupActions(
  props: ClusterAlertsPanelProps,
  view: Accessor<AlertsView | null>,
  mm: Accessor<ReturnType<typeof normalizeMattermost>>,
  setCode: Setter<LinkCodeState | null>,
  unlinking: Accessor<"telegram" | "mattermost" | null>,
  setUnlinking: Setter<"telegram" | "mattermost" | null>,
  setErr: Setter<string>,
  flash: (msg: string, level?: "info" | "warn" | "err") => void,
  load: (background?: boolean, keepErr?: boolean) => Promise<void>,
) {
  async function doLinkCode(channel: "telegram" | "mattermost" = "telegram") {
    const v = view();
    if (!v) return;
    if (!v.canManageBot) return flash(SUPER_ADMIN_ONLY, "warn");
    if (!v.enabled) return flash("turn alerts on and save first", "warn");
    if (channel === "telegram" && v.linkSource === "file") {
      return flash("Telegram group is set in the deployment (Helm)", "warn");
    }
    if (channel === "mattermost") {
      if (mm().channelSource === "file") return flash("Channel is set in the deployment (Helm)", "warn");
      if (!mm().configured) return flash("configure Mattermost-compatible API URL and token first", "warn");
    }
    try {
      const c = await withStepUp(() => newClusterLinkCode(props.cluster.id, channel === "mattermost" ? "mattermost" : undefined));
      setCode({ ...c, channel });
      await load(false);
      props.onChanged?.();
    } catch (e) {
      const msg = errorText(e);
      setErr(msg);
      flash(msg, "err");
    }
  }

  function askUnlink(channel: "telegram" | "mattermost" = "telegram") {
    const v = view();
    if (!v) return;
    if (!v.canManageBot) return flash(SUPER_ADMIN_ONLY, "warn");
    if (channel === "mattermost") {
      if (mm().channelSource === "file") return flash("Channel is set in the deployment (Helm)", "warn");
      if (!mm().channelId) return flash("no channel is linked", "warn");
      setUnlinking("mattermost");
      return;
    }
    if (v.linkSource === "file") return flash("Telegram group is set in the deployment (Helm)", "warn");
    if (!v.linked) return flash("no group is linked", "warn");
    setUnlinking("telegram");
  }

  async function doUnlink() {
    const ch = unlinking() ?? "telegram";
    setUnlinking(null);
    try {
      await withStepUp(() => unlinkClusterGroup(props.cluster.id, ch === "mattermost" ? "mattermost" : undefined));
      setCode(null);
      await load(false);
      props.onChanged?.();
      flash(ch === "mattermost" ? `unlinked Mattermost-compatible channel for ${props.cluster.id}` : `unlinked Telegram group for ${props.cluster.id}`);
    } catch (e) {
      const msg = errorText(e);
      setErr(msg);
      flash(msg, "err");
    }
  }

  async function doTest() {
    const v = view();
    if (!v) return;
    if (!v.enabled) return flash("alerts are off for this cluster", "warn");
    const del = effectiveDelivery(v.settings);
    const mmHasChannel = Boolean(v.mattermost?.configured && v.mattermost?.channelId);
    if (del === "telegram" && !v.linked) return flash("no group is linked", "warn");
    if (del === "mattermost" && !mmHasChannel) return flash("Mattermost-compatible channel is not configured", "warn");
    if ((del === "" || del === "both") && !v.linked && !mmHasChannel) {
      return flash(del === "" && !v.mattermost?.configured ? "no group is linked" : "no alert channel is configured", "warn");
    }
    try {
      await sendClusterAlertTest(props.cluster.id);
      await load(false);
      props.onChanged?.();
      flash(`test message sent for ${props.cluster.id}`);
    } catch (e) {
      const msg = errorText(e);
      setErr(msg);
      flash(msg, "err");
    }
  }

  return { doLinkCode, askUnlink, doUnlink, doTest };
}

export function createAlertsPanelStore(props: ClusterAlertsPanelProps) {
  const [view, setView] = createSignal<AlertsView | null>(null);
  const [err, setErr] = createSignal("");
  const [draftEnabled, setDraftEnabled] = createSignal<boolean | null>(null);
  const [draftToken, setDraftToken] = createSignal("");
  const [clearToken, setClearToken] = createSignal(false);
  const [editingToken, setEditingToken] = createSignal(false);
  const [tokenSaving, setTokenSaving] = createSignal(false);
  const [tokenTest, setTokenTest] = createSignal<TokenTestState | null>(null);
  const [draftMmApiUrl, setDraftMmApiUrl] = createSignal<string | null>(null);
  const [draftMmWsUrl, setDraftMmWsUrl] = createSignal<string | null>(null);
  const [draftMmChannelId, setDraftMmChannelId] = createSignal<string | null>(null);
  const [draftMmToken, setDraftMmToken] = createSignal("");
  const [mmEditingToken, setMmEditingToken] = createSignal(false);
  const [mmRemoving, setMmRemoving] = createSignal(false);
  const [mmTest, setMmTest] = createSignal<MattermostTestState | null>(null);
  const [mmShowErrors, setMmShowErrors] = createSignal(false);
  const [draftSettings, setDraftSettings] = createSignal<AlertSettings | null>(null);
  const [editingRuleNs, setEditingRuleNs] = createSignal<Record<string, boolean>>({});
  const [code, setCode] = createSignal<LinkCodeState | null>(null);
  const [unlinking, setUnlinking] = createSignal<"telegram" | "mattermost" | null>(null);
  const [showKeys, setShowKeys] = createSignal(false);
  const [saving, setSaving] = createSignal(false);
  const [selId, setSelId] = createSignal<RowId>("enabled");
  const [clusterNamespaces, setClusterNamespaces] = createSignal<string[]>([]);

  let listEl: HTMLDivElement | undefined;
  const flags: AlertsPanelFlags = { alive: true, tokenTestSeq: 0, mmTestSeq: 0, storedTokenTested: false };

  const flash = (msg: string, level: "info" | "warn" | "err" = "info") => props.onFlash?.(msg, level);
  const focusList = () => queueMicrotask(() => listEl?.focus({ preventScroll: true }));

  async function load(background = false, keepErr = false) {
    try {
      const v = await getClusterAlerts(props.cluster.id, { background });
      if (!flags.alive) return;
      const prev = view();
      if (!v.tokenSet || prev?.tokenSource !== v.tokenSource) flags.storedTokenTested = false;
      setView(v);
      if (!keepErr) setErr("");
      if (v.linked && (!prev || !prev.linked || prev.linkedAt !== v.linkedAt)) setCode(null);
      const mmCh = v.mattermost?.channelId ?? "";
      const prevMmCh = prev?.mattermost?.channelId ?? "";
      if (mmCh && (!prev || prevMmCh !== mmCh || prev.mattermost?.linkedAt !== v.mattermost?.linkedAt)) setCode(null);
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
  const canEditToken = () => canManageBot() && view()?.tokenStorable === true;
  const tgLinkFromFile = () => view()?.linkSource === "file";
  const mm = createMemo(() => normalizeMattermost(view()?.mattermost, view()?.tokenStorable ?? false));
  const mmConfigFromFile = () => mm().configSource === "file";
  const mmChannelFromFile = () => mm().channelSource === "file";
  const canEditMmToken = () => canManageBot() && mm().storable;
  const canEditMmConfig = () => canManageBot() && !mmConfigFromFile() && (mm().storable || mm().source === "file");
  const canLinkMmChannel = () => canManageBot() && Boolean(view()?.enabled) && mm().configured && !mmChannelFromFile();
  const canUnlinkMmChannel = () => canManageBot() && Boolean(mm().channelId) && !mmChannelFromFile();
  const hasMmToken = () => mm().configured || mm().source === "file";
  const mmApiUrlVal = () => draftMmApiUrl() ?? mm().apiUrl;
  const mmWsUrlVal = () => draftMmWsUrl() ?? mm().wsUrl;
  const mmChannelIdVal = () => draftMmChannelId() ?? mm().channelId;
  const enabledVal = () => draftEnabled() ?? view()?.enabled ?? false;
  const settings = (): AlertSettings | null => draftSettings() ?? view()?.settings ?? null;
  const deliveryVal = (): DeliveryChannel => effectiveDelivery(settings());
  const channelTypeVal = (): ChannelType => {
    const v = view();
    return v ? effectiveChannelType(v, settings()) : "telegram";
  };
  const rows = createMemo(() => visibleRows(enabledVal(), channelTypeVal()));
  const activeRowId = createMemo((): RowId => {
    const list = rows();
    const cur = selId();
    return list.includes(cur) ? cur : list[0]!;
  });
  const sel = () => rows().indexOf(activeRowId());
  const isSel = (id: RowId) => activeRowId() === id;
  const setSelRow = (id: RowId) => setSelId(id);
  const setChannelType = (next: ChannelType) => {
    const v = view();
    if (!v || !v.canManageBot) return;
    const base = effectiveDelivery(v.settings);
    const inf = inferredChannelType(v);
    editSettings((st) => {
      st.delivery = base === "" && next === inf ? "" : next;
    });
  };
  const canSendTest = () => {
    const v = view();
    if (!v || !v.enabled) return false;
    const del = effectiveDelivery(v.settings);
    const mmOk = Boolean(v.mattermost?.configured && v.mattermost?.channelId);
    if (del === "telegram") return v.linked;
    if (del === "mattermost") return mmOk;
    return v.linked || mmOk;
  };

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
  const tokenDirty = () => clearToken() || draftToken().trim() !== "";
  const mmApiUrlDirty = () => !mmRemoving() && draftMmApiUrl() !== null && draftMmApiUrl()!.trim() !== mm().apiUrl;
  const mmWsUrlDirty = () => !mmRemoving() && draftMmWsUrl() !== null && draftMmWsUrl()!.trim() !== mm().wsUrl;
  const mmChannelIdDirty = () => !mmRemoving() && draftMmChannelId() !== null && draftMmChannelId()!.trim() !== mm().channelId;
  const mmTokenDirty = () => mmRemoving() || draftMmToken().trim() !== "";
  const mmDirty = () => mmRemoving() || mmApiUrlDirty() || mmWsUrlDirty() || mmChannelIdDirty() || draftMmToken().trim() !== "";
  const mmErrors = createMemo<MattermostFieldErrors>(() => {
    if (mmRemoving() || (!mmDirty() && !mmShowErrors())) return {};
    const all = validateMattermostDraft(
      {
        apiUrl: mmApiUrlVal(),
        wsUrl: mmWsUrlVal(),
        channelId: mmChannelIdVal(),
        token: draftMmToken(),
      },
      hasMmToken(),
    );
    if (mmShowErrors()) return all;
    return {
      ...(mmApiUrlDirty() && all.apiUrl ? { apiUrl: all.apiUrl } : {}),
      ...(mmWsUrlDirty() && all.wsUrl ? { wsUrl: all.wsUrl } : {}),
      ...(mmChannelIdDirty() && all.channelId ? { channelId: all.channelId } : {}),
    };
  });
  const deliveryDirty = () => {
    const v = view();
    const s = settings();
    return v !== null && s !== null && effectiveDelivery(s) !== effectiveDelivery(v.settings);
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
    deliveryDirty() || KINDS.some(ruleDirty) || repeatDirty() || maxDirty() || chatDirty() || privateSecretsDirty() || secretsInChatDirty() || roleDirty() || nsDirty() || modelDirty();

  const changeCount = createMemo(() => {
    let n = 0;
    if (enabledDirty()) n++;
    if (tokenDirty()) n++;
    if (mmApiUrlDirty()) n++;
    if (mmWsUrlDirty()) n++;
    if (mmChannelIdDirty()) n++;
    if (mmTokenDirty()) n++;
    if (deliveryDirty()) n++;
    for (const k of KINDS) if (ruleDirty(k)) n++;
    if (repeatDirty()) n++;
    if (maxDirty()) n++;
    if (chatDirty()) n++;
    if (privateSecretsDirty()) n++;
    if (secretsInChatDirty()) n++;
    if (roleDirty()) n++;
    if (nsDirty()) n++;
    if (modelDirty()) n++;
    return n;
  });

  createEffect(() => props.onDirtyChange?.(changeCount() > 0));
  createEffect(() => {
    const dn = view()?.displayName;
    if (dn) props.onDisplayName?.(dn);
  });

  function clearMmDrafts() {
    ++flags.mmTestSeq;
    setDraftMmApiUrl(null);
    setDraftMmWsUrl(null);
    setDraftMmChannelId(null);
    setDraftMmToken("");
    setMmEditingToken(false);
    setMmRemoving(false);
    setMmTest(null);
    setMmShowErrors(false);
  }

  function clearDrafts() {
    ++flags.tokenTestSeq;
    setDraftEnabled(null);
    setDraftToken("");
    setClearToken(false);
    setEditingToken(false);
    setTokenTest(null);
    clearMmDrafts();
    setDraftSettings(null);
    setEditingRuleNs({});
  }

  function onMmApiUrlInput(value: string) {
    setMmRemoving(false);
    setDraftMmApiUrl(value);
    ++flags.mmTestSeq;
    setMmTest(null);
  }

  function onMmWsUrlInput(value: string) {
    setMmRemoving(false);
    setDraftMmWsUrl(value);
    ++flags.mmTestSeq;
    setMmTest(null);
  }

  function onMmChannelIdInput(value: string) {
    setMmRemoving(false);
    setDraftMmChannelId(value);
    ++flags.mmTestSeq;
    setMmTest(null);
  }

  function onMmTokenInput(value: string) {
    setMmRemoving(false);
    setDraftMmToken(value);
    ++flags.mmTestSeq;
    setMmTest(null);
  }

  function startReplaceMmToken() {
    ++flags.mmTestSeq;
    setMmRemoving(false);
    setDraftMmToken("");
    setMmTest(null);
    setMmEditingToken(true);
    queueMicrotask(() => (document.getElementById("al-in-mm-token") as HTMLInputElement | null)?.focus());
  }

  function cancelReplaceMmToken() {
    ++flags.mmTestSeq;
    setDraftMmToken("");
    setMmTest(null);
    setMmEditingToken(false);
    focusList();
  }

  function toggleRemoveMm() {
    if (!canEditMmToken() || !mm().configured) return;
    setMmRemoving((r) => {
      const next = !r;
      if (next) {
        ++flags.mmTestSeq;
        setDraftMmApiUrl(null);
        setDraftMmWsUrl(null);
        setDraftMmChannelId(null);
        setDraftMmToken("");
        setMmEditingToken(false);
        setMmTest(null);
        setMmShowErrors(false);
      }
      return next;
    });
  }

  async function runMmTest() {
    if (mmConfigFromFile()) {
      const seq = ++flags.mmTestSeq;
      setMmTest({ state: "running" });
      try {
        const res = await testClusterMattermost(props.cluster.id, {});
        if (!flags.alive || seq !== flags.mmTestSeq) return;
        setMmTest(formatMattermostTestResult(res));
      } catch (e) {
        if (!flags.alive || seq !== flags.mmTestSeq) return;
        setMmTest({ state: "err", error: errorText(e) });
      }
      return;
    }
    const apiUrl = mmApiUrlVal().trim();
    const wsUrl = mmWsUrlVal().trim();
    const channelId = mmChannelIdVal().trim();
    const token = canEditMmToken() ? draftMmToken().trim() : "";
    const existingToken = hasMmToken() && !mmRemoving();
    const bad = validateMattermostTest({ apiUrl, wsUrl, channelId, token }, existingToken);
    if (bad) {
      setMmShowErrors(true);
      setMmTest({ state: "err", error: bad });
      return;
    }
    const seq = ++flags.mmTestSeq;
    setMmTest({ state: "running" });
    try {
      const res = await testClusterMattermost(props.cluster.id, {
        apiUrl,
        ...(wsUrl ? { wsUrl } : {}),
        ...(channelId ? { channelId } : {}),
        ...(token ? { token } : {}),
      });
      if (!flags.alive || seq !== flags.mmTestSeq) return;
      setMmTest(formatMattermostTestResult(res));
    } catch (e) {
      if (!flags.alive || seq !== flags.mmTestSeq) return;
      setMmTest({ state: "err", error: errorText(e) });
    }
  }

  function discardAll() {
    if (changeCount() === 0) return flash("no changes to discard", "warn");
    clearDrafts();
    flash("changes discarded");
  }

  const save = () =>
    saveClusterAlerts({
      props,
      flags,
      view,
      saving,
      setSaving,
      tokenSaving,
      setErr,
      changeCount,
      draftToken,
      setDraftToken,
      clearToken,
      setClearToken,
      setEditingToken,
      tokenTest,
      setTokenTest,
      draftEnabled,
      setDraftEnabled,
      setDraftSettings,
      setEditingRuleNs,
      canManageBot,
      canEditToken,
      canEditMmConfig,
      canEditMmToken,
      hasMmToken,
      mmApiUrlVal,
      mmWsUrlVal,
      mmChannelIdVal,
      draftMmToken,
      mmRemoving,
      setMmShowErrors,
      clearMmDrafts,
      enabledVal,
      settings,
      enabledDirty,
      tokenDirty,
      mmDirty,
      deliveryDirty,
      settingsDirty,
      flash,
      load,
    });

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
    if (id === "token") {
      ++flags.tokenTestSeq;
      setDraftToken("");
      setClearToken(false);
      setEditingToken(false);
      setTokenTest(null);
      return;
    }
    if (id === "mmApiUrl") return setDraftMmApiUrl(null);
    if (id === "mmWsUrl") return setDraftMmWsUrl(null);
    if (id === "mmChannelId") return setDraftMmChannelId(null);
    if (id === "mmToken") {
      ++flags.mmTestSeq;
      setDraftMmToken("");
      setMmRemoving(false);
      setMmEditingToken(false);
      setMmTest(null);
      return;
    }
    if (id === "delivery") return editSettings((s) => void (s.delivery = v.settings.delivery));
    if (id.startsWith("rule:")) {
      const k = id.slice(5) as Kind;
      return editSettings((s) => void (s.rules[k] = structuredClone(v.settings.rules[k])));
    }
    if (id === "repeatHours") return editSettings((s) => void (s.repeatHours = v.settings.repeatHours));
    if (id === "maxPerHour") return editSettings((s) => void (s.maxPerHour = v.settings.maxPerHour));
    if (id === "chat") return editSettings((s) => void (s.chat = v.settings.chat));
    if (id === "privateSecrets") return editSettings((s) => void (s.privateSecrets = Boolean(v.settings.privateSecrets)));
    if (id === "secretsInChat") return editSettings((s) => void (s.secretsInChat = Boolean(v.settings.secretsInChat)));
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
      return editSettings((s) => void (s.rules[k] = defaultRule(k)));
    }
    if (id === "repeatHours") return editSettings((s) => void (s.repeatHours = DEFAULT_REPEAT_HOURS));
    if (id === "maxPerHour") return editSettings((s) => void (s.maxPerHour = DEFAULT_MAX_PER_HOUR));
    if (!canManageBot()) return;
    if (id === "delivery") return editSettings((s) => void (s.delivery = ""));
    if (id === "chat") return editSettings((s) => void (s.chat = true));
    if (id === "privateSecrets") return editSettings((s) => void (s.privateSecrets = false));
    if (id === "secretsInChat") return editSettings((s) => void (s.secretsInChat = false));
    if (id === "role") return editSettings((s) => void (s.identity.role = "viewer"));
    if (id === "namespaces") return editSettings((s) => void (s.identity.namespaces = []));
    if (id === "model") return editSettings((s) => void (s.model = ""));
  }

  const tokenActs = createTokenActions(
    props,
    flags,
    view,
    canEditToken,
    draftToken,
    setDraftToken,
    setClearToken,
    editingToken,
    setEditingToken,
    setTokenSaving,
    tokenTest,
    setTokenTest,
    setErr,
    flash,
    focusList,
    load,
  );
  const groupActs = createGroupActions(props, view, mm, setCode, unlinking, setUnlinking, setErr, flash, load);

  const rowClick = (id: RowId) => (e: MouseEvent) => {
    setSelId(id);
    if (!(e.target as HTMLElement).closest?.("input, button, [data-menu], [data-popup], .k-cmb")) focusList();
  };

  const inputBlurKeys = (e: KeyboardEvent) => {
    if (e.key === "Enter" || e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      focusList();
    }
  };

  return {
    ...tokenActs,
    ...groupActs,
    view,
    err,
    setDraftEnabled,
    draftToken,
    clearToken,
    editingToken,
    tokenSaving,
    tokenTest,
    editingRuleNs,
    setEditingRuleNs,
    code,
    unlinking,
    setUnlinking,
    showKeys,
    setShowKeys,
    saving,
    sel,
    visibleRows: rows,
    activeRowId,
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
    canEditToken,
    tgLinkFromFile,
    mm,
    mmConfigFromFile,
    mmChannelFromFile,
    canEditMmConfig,
    canEditMmToken,
    canLinkMmChannel,
    canUnlinkMmChannel,
    canSendTest,
    mmApiUrlVal,
    mmWsUrlVal,
    mmChannelIdVal,
    draftMmToken,
    mmEditingToken,
    mmRemoving,
    mmTest,
    mmErrors,
    mmApiUrlDirty,
    mmWsUrlDirty,
    mmChannelIdDirty,
    mmTokenDirty,
    mmDirty,
    onMmApiUrlInput,
    onMmWsUrlInput,
    onMmChannelIdInput,
    onMmTokenInput,
    startReplaceMmToken,
    cancelReplaceMmToken,
    toggleRemoveMm,
    runMmTest,
    deliveryVal,
    channelTypeVal,
    setChannelType,
    deliveryDirty,
    enabledVal,
    settings,
    editSettings,
    editRule,
    enabledDirty,
    tokenDirty,
    ruleDirty,
    repeatDirty,
    maxDirty,
    chatDirty,
    privateSecretsDirty,
    secretsInChatDirty,
    roleDirty,
    nsDirty,
    modelDirty,
    changeCount,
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
