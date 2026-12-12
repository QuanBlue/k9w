// OCI image reference validation shared by DebugDialog (web/src/debug.ts) and
// Admin > Settings (web/src/adminSettings.ts). Kept tiny with no dependencies so
// neither caller pulls the other into its chunk or into the initial bundle.

const MAX_IMAGE_LEN = 255;
const DIGEST_RE = /^[a-z0-9]+(?:[+._-][a-z0-9]+)*:[A-Za-z0-9=_-]{32,}$/;
const TAG_RE = /^[a-zA-Z0-9_][a-zA-Z0-9._-]{0,127}$/;
const PATH_COMP_RE = /^[a-z0-9]+(?:(?:[._]|__|[-]+)[a-z0-9]+)*$/;
const DOMAIN_RE =
  /^(?:localhost(?::[0-9]{1,5})?|(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?)+)(?::[0-9]{1,5})?|\[[0-9a-fA-F:]+\](?::[0-9]{1,5})?|[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?:[0-9]{1,5})$/;

/** Validates an OCI image reference (no spaces, <= 255 chars, valid repo/tag/digest). Returns "" when valid. */
export function debugImageProblem(raw: string): string {
  const image = raw.trim();
  if (image === "") return "an image reference is required";
  if (/\s/.test(image)) return "cannot contain spaces";
  if (!/^[!-~]+$/.test(image)) return "only printable ASCII characters are allowed";
  if (image.length > MAX_IMAGE_LEN) return `at most ${MAX_IMAGE_LEN} characters`;

  let rest = image;
  const at = rest.indexOf("@");
  if (at >= 0) {
    if (!DIGEST_RE.test(rest.slice(at + 1))) return "invalid image digest";
    rest = rest.slice(0, at);
  }
  const lastSlash = rest.lastIndexOf("/");
  const colon = rest.lastIndexOf(":");
  if (colon > lastSlash) {
    if (!TAG_RE.test(rest.slice(colon + 1))) return "invalid image tag";
    rest = rest.slice(0, colon);
  }
  if (rest === "" || rest.startsWith("/") || rest.endsWith("/")) return "invalid image reference";

  const parts = rest.split("/");
  let start = 0;
  if (parts.length > 1 && (parts[0]!.includes(".") || parts[0]!.includes(":") || parts[0] === "localhost")) {
    if (!DOMAIN_RE.test(parts[0]!)) return "invalid image registry";
    start = 1;
  }
  if (start >= parts.length) return "invalid image reference";
  for (let i = start; i < parts.length; i++) {
    if (!PATH_COMP_RE.test(parts[i]!)) return "invalid image reference";
  }
  return "";
}
