// Save flow for ClusterAlertsPanel: auto-tests draft or stored bot token, then applies
// token, enabled switch, and alert settings under a single 2FA step-up.

import type { Accessor, Setter } from "solid-js";
import { ApiError, errorText } from "../../api";
import { withStepUp } from "../../auth/stepup";
import {
  deleteClusterAlertToken,
  deleteClusterMattermost,
  putClusterAlertSettings,
  putClusterAlertToken,
  putClusterMattermost,
  setClusterAlertsEnabled,
  testClusterAlertToken,
  type AlertSettings,
  type AlertSettingsPatch,
  type AlertsView,
} from "./api";
import { effectiveDelivery, firstMattermostError, validateMattermostDraft } from "./mattermost";
import { fitTokenError, type ClusterAlertsPanelProps, type TokenTestState } from "./shared";

export interface AlertsPanelFlags {
  alive: boolean;
  tokenTestSeq: number;
  mmTestSeq: number;
  storedTokenTested: boolean;
}

export interface AlertsSaveCtx {
  props: ClusterAlertsPanelProps;
  flags: AlertsPanelFlags;
  view: Accessor<AlertsView | null>;
  saving: Accessor<boolean>;
  setSaving: Setter<boolean>;
  tokenSaving: Accessor<boolean>;
  setErr: Setter<string>;
  changeCount: Accessor<number>;
  draftToken: Accessor<string>;
  setDraftToken: Setter<string>;
  clearToken: Accessor<boolean>;
  setClearToken: Setter<boolean>;
  setEditingToken: Setter<boolean>;
  tokenTest: Accessor<TokenTestState | null>;
  setTokenTest: Setter<TokenTestState | null>;
  draftEnabled: Accessor<boolean | null>;
  setDraftEnabled: Setter<boolean | null>;
  setDraftSettings: Setter<AlertSettings | null>;
  setEditingRuleNs: Setter<Record<string, boolean>>;
  canManageBot: () => boolean;
  canEditToken: () => boolean;
  canEditMmConfig: () => boolean;
  canEditMmToken: () => boolean;
  hasMmToken: () => boolean;
  mmApiUrlVal: () => string;
  mmWsUrlVal: () => string;
  mmChannelIdVal: () => string;
  draftMmToken: Accessor<string>;
  mmRemoving: Accessor<boolean>;
  setMmShowErrors: Setter<boolean>;
  clearMmDrafts: () => void;
  enabledVal: () => boolean;
  settings: () => AlertSettings | null;
  enabledDirty: () => boolean;
  tokenDirty: () => boolean;
  mmDirty: () => boolean;
  deliveryDirty: () => boolean;
  settingsDirty: () => boolean;
  flash: (msg: string, level?: "info" | "warn" | "err") => void;
  load: (background?: boolean, keepErr?: boolean) => Promise<void>;
}

/** Verifies bot token when required, then persists all dirty alert fields in one step-up. */
export async function saveClusterAlerts(ctx: AlertsSaveCtx): Promise<string | null> {
  const v = ctx.view();
  if (!v || ctx.saving() || ctx.tokenSaving()) return null;
  if (ctx.changeCount() === 0) {
    if (!ctx.props.embedded) ctx.flash("nothing to save", "warn");
    return null;
  }
  const mmReady = ctx.mmDirty() && (ctx.mmRemoving() ? ctx.canEditMmToken() : ctx.canEditMmConfig());
  if (mmReady && !ctx.mmRemoving()) {
    const mmErr = firstMattermostError(
      validateMattermostDraft(
        {
          apiUrl: ctx.mmApiUrlVal(),
          wsUrl: ctx.mmWsUrlVal(),
          channelId: ctx.mmChannelIdVal(),
          token: ctx.canEditMmToken() ? ctx.draftMmToken() : "",
        },
        ctx.hasMmToken(),
      ),
    );
    if (mmErr) {
      ctx.setMmShowErrors(true);
      const msg = `Mattermost-compatible: ${mmErr}`;
      if (!ctx.props.embedded) {
        ctx.setErr(msg);
        ctx.flash(msg, "err");
      }
      return msg;
    }
  }

  const tok = ctx.draftToken().trim();
  const hasDraftToken = ctx.canEditToken() && !ctx.clearToken() && tok !== "";
  const needsTelegram = effectiveDelivery(ctx.settings()) !== "mattermost";
  const checkStoredToken =
    needsTelegram &&
    ctx.canManageBot() &&
    !ctx.clearToken() &&
    tok === "" &&
    v.tokenSet &&
    ((ctx.enabledDirty() && ctx.draftEnabled() === true) || (ctx.enabledVal() && ctx.settingsDirty() && !ctx.flags.storedTokenTested));

  ctx.setSaving(true);
  ctx.setErr("");

  // Test bot token connection automatically before saving changes.
  if (hasDraftToken && ctx.tokenTest()?.state !== "ok") {
    const seq = ++ctx.flags.tokenTestSeq;
    ctx.setTokenTest({ state: "running" });
    try {
      const res = await testClusterAlertToken(ctx.props.cluster.id, tok);
      if (!ctx.flags.alive) return null;
      if (!res.ok) {
        const detail = fitTokenError(res.error || "token test failed");
        const msg = `bot token test failed: ${detail}`;
        if (seq === ctx.flags.tokenTestSeq) ctx.setTokenTest({ state: "err", error: detail });
        if (!ctx.props.embedded) {
          ctx.setErr(msg);
          ctx.flash(msg, "err");
        }
        ctx.setSaving(false);
        return msg;
      }
      if (seq === ctx.flags.tokenTestSeq) {
        const text = res.botName ? `ok · @${res.botName} (${res.ms} ms)` : `ok (${res.ms} ms)`;
        ctx.setTokenTest({ state: "ok", text });
      }
    } catch (e) {
      const detail = errorText(e);
      const msg = `bot token test failed: ${detail}`;
      if (seq === ctx.flags.tokenTestSeq) ctx.setTokenTest({ state: "err", error: detail });
      if (!ctx.props.embedded) {
        ctx.setErr(msg);
        ctx.flash(msg, "err");
      }
      ctx.setSaving(false);
      return msg;
    }
  } else if (checkStoredToken) {
    try {
      const res = await testClusterAlertToken(ctx.props.cluster.id, "");
      if (!ctx.flags.alive) return null;
      if (!res.ok) {
        const msg = `bot token test failed: ${fitTokenError(res.error || "token test failed")}`;
        if (!ctx.props.embedded) {
          ctx.setErr(msg);
          ctx.flash(msg, "err");
        }
        ctx.setSaving(false);
        return msg;
      }
      ctx.flags.storedTokenTested = true;
    } catch (e) {
      const msg = `bot token test failed: ${errorText(e)}`;
      if (!ctx.props.embedded) {
        ctx.setErr(msg);
        ctx.flash(msg, "err");
      }
      ctx.setSaving(false);
      return msg;
    }
  }

  const tokenReady = ctx.tokenDirty() && ctx.canEditToken();
  let changedAnything = false;
  try {
    await withStepUp(async () => {
      if (tokenReady) {
        if (ctx.clearToken()) {
          await deleteClusterAlertToken(ctx.props.cluster.id);
          ctx.setClearToken(false);
        } else {
          await putClusterAlertToken(ctx.props.cluster.id, tok);
          ++ctx.flags.tokenTestSeq;
          ctx.setDraftToken("");
          ctx.setTokenTest(null);
          ctx.setEditingToken(false);
        }
        changedAnything = true;
      }
      if (mmReady) {
        if (ctx.mmRemoving()) {
          await deleteClusterMattermost(ctx.props.cluster.id);
        } else {
          await putClusterMattermost(ctx.props.cluster.id, {
            apiUrl: ctx.mmApiUrlVal().trim(),
            wsUrl: ctx.mmWsUrlVal().trim(),
            channelId: ctx.mmChannelIdVal().trim(),
            token: ctx.canEditMmToken() ? ctx.draftMmToken().trim() : "",
          });
        }
        ctx.clearMmDrafts();
        changedAnything = true;
      }
      if (ctx.enabledDirty()) {
        await setClusterAlertsEnabled(ctx.props.cluster.id, ctx.draftEnabled()!);
        ctx.setDraftEnabled(null);
        changedAnything = true;
      }
      if (ctx.settingsDirty()) {
        const s = ctx.settings()!;
        const patch: AlertSettingsPatch = {
          rules: s.rules,
          repeatHours: s.repeatHours,
          maxPerHour: s.maxPerHour,
        };
        if (v.canManageBot) {
          if (ctx.deliveryDirty()) patch.delivery = effectiveDelivery(s);
          patch.chat = s.chat;
          patch.privateSecrets = Boolean(s.privateSecrets);
          patch.secretsInChat = Boolean(s.secretsInChat);
          patch.identity = s.identity;
          patch.model = s.model;
        }
        await putClusterAlertSettings(ctx.props.cluster.id, patch);
        ctx.setDraftSettings(null);
        ctx.setEditingRuleNs({});
        changedAnything = true;
      }
    });
    await ctx.load(false);
    ctx.props.onChanged?.();
    if (!ctx.props.embedded) ctx.flash(`alert settings saved for ${ctx.props.cluster.id}`);
    return null;
  } catch (e) {
    const mmTokenRejected =
      e instanceof ApiError &&
      (e.code === "token_from_file" || e.code === "config_from_file" || e.code === "token_unavailable" || e.status === 409 || e.status === 501);
    const msg =
      ctx.props.embedded && e instanceof ApiError && e.code === "stepup_required"
        ? "cancelled: saving needs a two-factor verification"
        : errorText(e);
    if (!ctx.props.embedded) {
      ctx.setErr(msg);
      ctx.flash(msg, "err");
    }
    if (changedAnything || mmTokenRejected) {
      if (mmTokenRejected) ctx.clearMmDrafts();
      await ctx.load(false, true);
      ctx.props.onChanged?.();
    }
    return msg;
  } finally {
    ctx.setSaving(false);
  }
}
