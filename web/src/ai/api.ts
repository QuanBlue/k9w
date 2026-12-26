// REST calls of the assistant (docs/plans/ai-assistant.md 2.5). The write calls that carry
// out a proposal are in propose.ts; these only read configuration and conversations.

import { ApiError, request } from "../api";
import type { AiInfo, ConversationSummary, Snapshot } from "./wire";

/** The models this account may pick; null when the server says this account may not use the assistant. */
export async function getAiInfo(signal?: AbortSignal): Promise<AiInfo | null> {
  try {
    const i = await request<AiInfo>("/api/ai/config", { signal });
    return { models: i.models ?? [], readOnly: !!i.readOnly, toolCallsPerTurn: i.toolCallsPerTurn ?? 0, userKeys: !!i.userKeys, questionLog: i.questionLog ?? "off" };
  } catch (e) {
    if (e instanceof ApiError && e.status === 403 && e.code === "feature_disabled") return null;
    throw e;
  }
}

export const listConversations = () => request<{ conversations: ConversationSummary[] }>("/api/ai/conversations");

const convPath = (id: string) => `/api/ai/conversations/${encodeURIComponent(id)}`;

export const getConversation = (id: string) => request<Snapshot>(convPath(id));
export const deleteConversation = (id: string) => request<object>(convPath(id), { method: "DELETE" });
/** Sets the title of one conversation; the answer is its new summary. */
export const renameConversation = (id: string, title: string) => request<ConversationSummary>(convPath(id), { method: "PATCH", body: { title } });
