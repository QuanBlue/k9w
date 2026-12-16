// REST calls of the AI admin page and of the personal keys (phase 6 contract). Writes go
// through withStepUp like the settings writes: a 401 stepup_required asks for an
// second factor once and repeats the call. Keys travel only in the body of PUT.

import { request } from "../api";
import { withStepUp } from "../auth/stepup";
import { normalizeView, type AdminAIView, type AIConfigDoc, type CheckResult, type DraftCheckResult, type MetricsCheckResult } from "./admin/form";

const prov = (id: string) => `/api/admin/ai/providers/${encodeURIComponent(id)}`;

export const getAdminAi = async (o: { background?: boolean } = {}): Promise<AdminAIView> => normalizeView(await request<Partial<AdminAIView>>("/api/admin/ai", o));
export const putAiConfig = async (doc: AIConfigDoc): Promise<AdminAIView> =>
  normalizeView(await withStepUp(() => request<Partial<AdminAIView>>("/api/admin/ai/config", { method: "PUT", body: doc })));
export const deleteAiConfig = async (resetKeys = false): Promise<AdminAIView> =>
  normalizeView(
    await withStepUp(() =>
      request<Partial<AdminAIView>>(resetKeys ? "/api/admin/ai/config?resetKeys=true" : "/api/admin/ai/config", { method: "DELETE" }),
    ),
  );
export const putSharedKey = (provider: string, key: string) => withStepUp(() => request<object>(`${prov(provider)}/key`, { method: "PUT", body: { key } }));
export const deleteSharedKey = (provider: string) => withStepUp(() => request<object>(`${prov(provider)}/key`, { method: "DELETE" }));
/** CSRF, no step-up. */
// The probes use a stored key unless one is typed in the request: then the server asks for the step-up too.
export const checkModel = (provider: string, model: string) => withStepUp(() => request<CheckResult>(`${prov(provider)}/check`, { method: "POST", body: { model } }));

// ---- the Prometheus ----

/** The Prometheus as typed, to test; the secret goes in this one request only. */
export interface MetricsCheckRequest {
  url: string;
  authType: string;
  username: string;
  caPEM: string;
  insecureSkipTLSVerify: boolean;
  timeout: string;
  secret?: string;
}

export const putMetricsSecret = (secret: string) => withStepUp(() => request<object>("/api/admin/ai/metrics/secret", { method: "PUT", body: { secret } }));
export const deleteMetricsSecret = () => withStepUp(() => request<object>("/api/admin/ai/metrics/secret", { method: "DELETE" }));
/** CSRF; the step-up is asked only when the stored secret would be sent. */
export const checkMetrics = (req: MetricsCheckRequest) => withStepUp(() => request<MetricsCheckResult>("/api/admin/ai/metrics/check", { method: "POST", body: req }));

// ---- personal keys ----

export interface UserKeyProvider {
  id: string;
  label: string;
  type: string;
  allowUserKeys: boolean;
  hasOwnKey: boolean;
  hasSharedKey: boolean;
  /** A key is stored but was entered for another endpoint than the provider has now: not used until entered again. */
  ownKeyStale?: boolean;
  sharedKeyStale?: boolean;
}

const ukey = (provider: string) => `/api/ai/keys/${encodeURIComponent(provider)}`;

export const getUserKeys = async (): Promise<UserKeyProvider[]> => (await request<{ providers?: UserKeyProvider[] }>("/api/ai/keys")).providers ?? [];
export const putUserKey = (provider: string, key: string) => withStepUp(() => request<object>(ukey(provider), { method: "PUT", body: { key } }));
export const deleteUserKey = (provider: string) => withStepUp(() => request<object>(ukey(provider), { method: "DELETE" }));

// ---- model lists ----

export interface ListedModel {
  id: string;
  label?: string;
}
export interface ModelsRequest {
  type: string;
  baseURL: string;
  allowInsecure: boolean;
  /** A key typed and not saved yet; sent for the listing only. */
  apiKey?: string;
  /** The saved provider whose shared key may be used when apiKey is missing. */
  providerId?: string;
}
/** CSRF, no step-up: it changes nothing stored, and it runs while the person types. */
export const listModels = async (req: ModelsRequest): Promise<ListedModel[]> => (await withStepUp(() => request<{ models?: ListedModel[] }>("/api/admin/ai/models", { method: "POST", body: req, background: true }))).models ?? [];

/** What check-draft takes: the provider as typed, plus the model to ask. */
export interface DraftCheckRequest extends ModelsRequest {
  model: string;
  effort?: string;
  maxTokens?: number;
}
/** CSRF, no step-up: the live check of one model of a provider that may not be saved yet. */
export const checkDraft = (req: DraftCheckRequest) => withStepUp(() => request<DraftCheckResult>("/api/admin/ai/check-draft", { method: "POST", body: req }));

/** One account's stored conversations: how many and how big, never what they say (ADR 0014). */
export interface StoredConversations {
  user: string;
  count: number;
  bytes: number;
}
/** "secret", "file", "memory" (dev mode), or "off" (the assistant is off). */
export interface StoredConversationsView {
  store: string;
  users: StoredConversations[];
}
export const getStoredConversations = async (): Promise<StoredConversationsView> => {
  const v = await request<Partial<StoredConversationsView>>("/api/admin/ai/conversations", { background: true });
  return { store: v.store ?? "off", users: v.users ?? [] };
};
export const deleteStoredConversations = (user: string) =>
  withStepUp(() => request<object>(`/api/admin/ai/conversations/${encodeURIComponent(user)}`, { method: "DELETE" }));
