// The words for a logs or shell stream the cluster refused or broke: no bare
// HTTP status numbers, and plain words for the common case.

const NOT_RUNNING = /container not found|completed pod|container is not running|current phase is/i;

/** The message of an err frame, readable. 403 keeps its number: it names a permission. */
export function streamErrorText(code: number, message: string): string {
  const msg = message.replace(/^exec failed: /, "");
  if (code === 403) return `refused by Kubernetes (403): ${msg}`;
  return msg || (code ? `error ${code}` : "unknown error");
}

/** Why a shell ended with an err frame. */
export function shellErrorText(code: number, message: string): string {
  if (NOT_RUNNING.test(message)) return "cannot open a shell: the container is not running";
  return `session ended: ${streamErrorText(code, message)}`;
}
