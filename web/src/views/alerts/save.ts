// Save flow for ClusterAlertsPanel: validates channel drafts, auto-tests new/stored
// Telegram bot tokens, then applies channels, enabled switch, and alert settings under
// a single 2FA step-up.

import type { Accessor, Setter } from "solid-js";
import { ApiError, errorText } from "../../api";
import { withStepUp } from "../../auth/stepup";
import {
  kindsForCluster,
  putClusterAlertChannels,
  putClusterAlertSettings,
  ruleThresholdError,
  setClusterAlertsEnabled,
  testClusterAlertToken,
  type AlertChannelView,
  type AlertSettings,
  type AlertSettingsPatch,
  type AlertsView,
} from "./api";
import { channelDraftToInput, validateChannelDraft, type ChannelDraft } from "./mattermost";
import { fitTokenError, sameRule, type ClusterAlertsPanelProps, type TokenTestState } from "./shared";

export interface AlertsPanelFlags {
  alive: boolean;
  tokenTestSeq: Record<string, number>;
  mmTestSeq: Record<string, number>;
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
  canManageBot: () => boolean;
  channels: () => ChannelDraft[];
  savedChannels: () => AlertChannelView[];
  setDraftChannels: Setter<ChannelDraft[] | null>;
  chTokenTest: Accessor<Record<string, TokenTestState | undefined>>;
  setChannelTokenTest: (key: string, val: TokenTestState | null) => void;
  setChannelShowErrors: (key: string, show: boolean) => void;
  clearChannelDraftStates: () => void;
  draftEnabled: Accessor<boolean | null>;
  setDraftEnabled: Setter<boolean | null>;
  setDraftSettings: Setter<AlertSettings | null>;
  setEditingRuleNs: Setter<Record<string, boolean>>;
  enabledVal: () => boolean;
  settings: () => AlertSettings | null;
  enabledDirty: () => boolean;
  channelsDirty: () => boolean;
  settingsDirty: () => boolean;
  flash: (msg: string, level?: "info" | "ok" | "warn" | "err") => void;
  load: (background?: boolean, keepErr?: boolean) => Promise<void>;
}

/** Verifies bot tokens when required, validates channel drafts, and persists all dirty alert fields in one step-up. */
export async function saveClusterAlerts(ctx: AlertsSaveCtx): Promise<string | null> {
  const v = ctx.view();
  if (!v || ctx.saving() || ctx.tokenSaving()) return null;
  if (ctx.changeCount() === 0) {
    if (!ctx.props.embedded) ctx.flash("nothing to save", "warn");
    return null;
  }

  if (ctx.settingsDirty()) {
    const rules = ctx.settings()!.rules;
    for (const kind of kindsForCluster(Boolean(v.primary))) {
      const msg = ruleThresholdError(kind, rules[kind]?.threshold);
      if (msg) {
        if (!ctx.props.embedded) ctx.flash(msg, "err");
        return msg;
      }
    }
  }

  const drafts = ctx.channels();
  const saved = ctx.savedChannels();
  const savedByID = new Map(saved.map((c) => [c.id, c]));

  if (ctx.channelsDirty() && ctx.canManageBot()) {
    for (const d of drafts) {
      const existing = d.id ? savedByID.get(d.id) : undefined;
      const errMsg = validateChannelDraft(d, existing);
      if (errMsg) {
        ctx.setChannelShowErrors(d.key, true);
        const prefix = d.name.trim() || (d.type === "mattermost" ? "Mattermost-compatible" : "Telegram");
        const msg = `${prefix}: ${errMsg}`;
        if (!ctx.props.embedded) {
          ctx.setErr(msg);
          ctx.flash(msg, "err");
        }
        return msg;
      }
    }
  }

  ctx.setSaving(true);
  ctx.setErr("");

  // Auto-test new/modified Telegram bot tokens before opening step-up.
  if (ctx.canManageBot()) {
    for (const d of drafts) {
      if (d.type !== "telegram" || d.clearToken) continue;
      const tok = d.token.trim();
      const existing = d.id ? savedByID.get(d.id) : undefined;
      const fileManagedTok = existing?.tokenSource === "file";
      if (fileManagedTok || !tok) continue;
      if (ctx.chTokenTest()[d.key]?.state === "ok") continue;

      const seq = (ctx.flags.tokenTestSeq[d.key] = (ctx.flags.tokenTestSeq[d.key] ?? 0) + 1);
      ctx.setChannelTokenTest(d.key, { state: "running" });
      try {
        const res = await testClusterAlertToken(ctx.props.cluster.id, tok, d.id || undefined);
        if (!ctx.flags.alive) return null;
        if (!res.ok) {
          const detail = fitTokenError(res.error || "token test failed");
          const msg = `bot token test failed: ${detail}`;
          if (seq === ctx.flags.tokenTestSeq[d.key]) ctx.setChannelTokenTest(d.key, { state: "err", error: detail });
          if (!ctx.props.embedded) {
            ctx.setErr(msg);
            ctx.flash(msg, "err");
          }
          ctx.setSaving(false);
          return msg;
        }
        if (seq === ctx.flags.tokenTestSeq[d.key]) {
          const text = res.botName ? `ok · @${res.botName} (${res.ms} ms)` : `ok (${res.ms} ms)`;
          ctx.setChannelTokenTest(d.key, { state: "ok", text });
        }
      } catch (e) {
        const detail = errorText(e);
        const msg = `bot token test failed: ${detail}`;
        if (seq === ctx.flags.tokenTestSeq[d.key]) ctx.setChannelTokenTest(d.key, { state: "err", error: detail });
        if (!ctx.props.embedded) {
          ctx.setErr(msg);
          ctx.flash(msg, "err");
        }
        ctx.setSaving(false);
        return msg;
      }
    }

    // When enabling alerts or changing settings with an existing enabled TG channel, verify stored token once.
    const primaryTG = drafts.find((d) => {
      if (d.type !== "telegram" || !d.enabled || d.clearToken || d.token.trim() !== "") return false;
      const existing = d.id ? savedByID.get(d.id) : undefined;
      return Boolean(existing?.tokenSet);
    });
    const shouldCheckStored =
      primaryTG &&
      ((ctx.enabledDirty() && ctx.draftEnabled() === true) || (ctx.enabledVal() && ctx.settingsDirty() && !ctx.flags.storedTokenTested));
    if (shouldCheckStored && primaryTG) {
      try {
        const res = await testClusterAlertToken(ctx.props.cluster.id, "", primaryTG.id || undefined);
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
  }

  let changedAnything = false;
  try {
    await withStepUp(async () => {
      if (ctx.channelsDirty() && ctx.canManageBot()) {
        await putClusterAlertChannels(
          ctx.props.cluster.id,
          drafts.map((d) => channelDraftToInput(d, d.id ? savedByID.get(d.id) : undefined)),
        );
        ctx.setDraftChannels(null);
        ctx.clearChannelDraftStates();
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
          rules: Object.fromEntries(
            kindsForCluster(Boolean(v.primary))
              .filter((k) => !sameRule(s.rules[k], v.settings.rules[k], k))
              .map((k) => [k, s.rules[k]]),
          ),
          repeatHours: s.repeatHours,
          maxPerHour: s.maxPerHour,
          sendResolved: Boolean(s.sendResolved),
        };
        if (v.canManageBot) {
          patch.chat = s.chat;
          patch.privateSecrets = Boolean(s.privateSecrets);
          patch.secretsInChat = Boolean(s.secretsInChat);
          patch.mmSecretsInChat = Boolean(s.mmSecretsInChat);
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
    if (!ctx.props.embedded) ctx.flash(`alert settings saved for ${ctx.props.cluster.id}`, "ok");
    return null;
  } catch (e) {
    const tokenRejected =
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
    if (changedAnything || tokenRejected) {
      await ctx.load(false, true);
      ctx.props.onChanged?.();
    }
    return msg;
  } finally {
    ctx.setSaving(false);
  }
}
