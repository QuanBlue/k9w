import type { ConversationSummary } from "./wire";

/** What people should know of the lists: the limits of the server (convRetention, maxStoredPerUser in convstore.go). */
export const KEEP_NOTE = "Your 10 most recent conversations are kept (all clusters together), each for 7 days after its last use. /export saves one as a file.";

/**
 * The conversations newest first. `updated` has whole seconds only; those of the
 * same second keep the order of the server, which knows the exact times.
 */
export const newestFirst = (list: ConversationSummary[]): ConversationSummary[] => list.slice().sort((a, b) => b.updated.localeCompare(a.updated));
