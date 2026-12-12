// OCI image reference validation and normalisation shared by DebugDialog (web/src/debug.ts)
// and Admin > Settings (web/src/adminSettings.ts). Kept tiny with no dependencies so
// neither caller pulls the other into its chunk or into the initial bundle.

export const MAX_DEBUG_IMAGES = 32;
export const MAX_DEBUG_IMAGE_DESC_LEN = 80;

const MAX_IMAGE_LEN = 255;
const DIGEST_RE = /^[a-z0-9]+(?:[+._-][a-z0-9]+)*:[A-Za-z0-9=_-]{32,}$/;
const TAG_RE = /^[a-zA-Z0-9_][a-zA-Z0-9._-]{0,127}$/;
const PATH_COMP_RE = /^[a-z0-9]+(?:(?:[._]|__|[-]+)[a-z0-9]+)*$/;
const DOMAIN_RE =
  /^(?:localhost(?::[0-9]{1,5})?|(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?)+)(?::[0-9]{1,5})?|\[[0-9a-fA-F:]+\](?::[0-9]{1,5})?|[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?:[0-9]{1,5})$/i;
// Matches Go's unicode.IsPrint: letters, marks, numbers, punctuation, symbols, and ASCII space.
const PRINTABLE_DESC_RE = /^[\p{L}\p{M}\p{N}\p{P}\p{S} ]*$/u;

interface ParsedImageRef {
  domain: string;
  repo: string;
  tag: string;
  digest: string;
}

function validPort(port: string): boolean {
  if (!/^[0-9]{1,5}$/.test(port)) return false;
  const n = Number(port);
  return n >= 1 && n <= 65535;
}

function parseImageRef(raw: string): { parsed?: ParsedImageRef; problem: string } {
  const image = raw.trim();
  if (image === "") return { problem: "an image reference is required" };
  if (/\s/.test(image)) return { problem: "cannot contain spaces" };
  if (!/^[!-~]+$/.test(image)) return { problem: "only printable ASCII characters are allowed" };
  if (image.includes(",")) return { problem: "invalid image reference" };
  if (image.length > MAX_IMAGE_LEN) return { problem: `at most ${MAX_IMAGE_LEN} characters` };

  let rest = image;
  let digest = "";
  const at = rest.indexOf("@");
  if (at >= 0) {
    digest = rest.slice(at + 1);
    if (digest.includes("@") || !DIGEST_RE.test(digest)) return { problem: "invalid image digest" };
    rest = rest.slice(0, at);
  }
  let tag = "";
  const lastSlash = rest.lastIndexOf("/");
  const colon = rest.lastIndexOf(":");
  if (colon > lastSlash) {
    tag = rest.slice(colon + 1);
    if (!TAG_RE.test(tag)) return { problem: "invalid image tag" };
    rest = rest.slice(0, colon);
  }
  if (rest === "" || rest.startsWith("/") || rest.endsWith("/") || rest.includes("//")) return { problem: "invalid image reference" };

  const parts = rest.split("/");
  let domain = "";
  let start = 0;
  if (parts.length > 1 && (parts[0]!.includes(".") || parts[0]!.includes(":") || parts[0]!.toLowerCase() === "localhost")) {
    const first = parts[0]!;
    if (!DOMAIN_RE.test(first)) return { problem: "invalid image registry" };
    const portColon = first.startsWith("[") ? first.indexOf("]:") + 1 : first.indexOf(":");
    if (portColon > 0 && !validPort(first.slice(portColon + 1))) return { problem: "invalid image registry" };
    domain = first;
    start = 1;
  }
  if (start >= parts.length) return { problem: "invalid image reference" };
  for (let i = start; i < parts.length; i++) {
    if (!PATH_COMP_RE.test(parts[i]!)) return { problem: "invalid image reference" };
  }
  return { parsed: { domain, repo: parts.slice(start).join("/"), tag, digest }, problem: "" };
}

/** Validates an OCI image reference (no spaces, <= 255 chars, valid repo/tag/digest). Returns "" when valid. */
export function debugImageProblem(raw: string): string {
  return parseImageRef(raw).problem;
}

/** Canonical form matching server config.NormalizeImageRef so Docker Hub shorthands compare equal. Returns "" if invalid. */
export function normalizeImageRef(raw: string): string {
  const { parsed } = parseImageRef(raw);
  if (!parsed) return "";
  let domain = parsed.domain.toLowerCase();
  if (domain === "" || domain === "index.docker.io" || domain === "registry-1.docker.io") {
    domain = "docker.io";
  }
  let repo = parsed.repo;
  if (domain === "docker.io" && !repo.includes("/")) {
    repo = `library/${repo}`;
  }
  const tag = parsed.tag === "" && parsed.digest === "" ? "latest" : parsed.tag;
  let out = `${domain}/${repo}`;
  if (tag !== "") out += `:${tag}`;
  if (parsed.digest !== "") out += `@${parsed.digest}`;
  return out;
}

/** Validates an optional debug image description (<= 80 printable characters). Returns "" when valid. */
export function debugImageDescriptionProblem(raw: string): string {
  const desc = raw.trim();
  if (Array.from(desc).length > MAX_DEBUG_IMAGE_DESC_LEN) {
    return `at most ${MAX_DEBUG_IMAGE_DESC_LEN} characters`;
  }
  if (!PRINTABLE_DESC_RE.test(desc)) {
    return "only printable characters are allowed";
  }
  return "";
}
