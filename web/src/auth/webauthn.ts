// Passkeys in the browser: the conversion between the server's JSON (base64url) and
// navigator.credentials, what a failure says, and the calls of docs/api.md B.10. Imported
// only when a passkey is used, so the first page stays small.

import { ApiError, errorText, keepRecentFailures, request, rotateSession } from "../api";

export function toBase64url(buf: ArrayBuffer | Uint8Array): string {
  let s = "";
  for (const b of new Uint8Array(buf)) s += String.fromCharCode(b);
  return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export function fromBase64url(s: string): Uint8Array<ArrayBuffer> {
  if (!/^[A-Za-z0-9_-]*$/.test(s)) throw new Error("not base64url");
  const bin = atob(s.replace(/-/g, "+").replace(/_/g, "/"));
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

export interface DescriptorJSON {
  type: "public-key";
  id: string;
  transports?: AuthenticatorTransport[];
}

export interface CreationOptionsJSON extends Omit<PublicKeyCredentialCreationOptions, "challenge" | "user" | "excludeCredentials"> {
  challenge: string;
  user: { id: string; name: string; displayName: string };
  excludeCredentials?: DescriptorJSON[];
}

export interface RequestOptionsJSON extends Omit<PublicKeyCredentialRequestOptions, "challenge" | "allowCredentials"> {
  challenge: string;
  allowCredentials?: DescriptorJSON[];
}

const descriptors = (list: DescriptorJSON[] | undefined): PublicKeyCredentialDescriptor[] => (list ?? []).map((d) => ({ ...d, id: fromBase64url(d.id) }));

export function creationOptions(o: CreationOptionsJSON): PublicKeyCredentialCreationOptions {
  return { ...o, challenge: fromBase64url(o.challenge), user: { ...o.user, id: fromBase64url(o.user.id) }, excludeCredentials: descriptors(o.excludeCredentials) };
}

export function requestOptions(o: RequestOptionsJSON): PublicKeyCredentialRequestOptions {
  return { ...o, challenge: fromBase64url(o.challenge), allowCredentials: descriptors(o.allowCredentials) };
}

/** What the server reads of a credential. k9w asks for no extensions, so none are sent back. */
function envelope(c: PublicKeyCredential, response: object) {
  return { id: c.id, rawId: toBase64url(c.rawId), type: c.type, clientExtensionResults: {}, response };
}

export function attestationJSON(c: PublicKeyCredential) {
  const r = c.response as AuthenticatorAttestationResponse;
  return envelope(c, { clientDataJSON: toBase64url(r.clientDataJSON), attestationObject: toBase64url(r.attestationObject), transports: r.getTransports?.() ?? [] });
}

export function assertionJSON(c: PublicKeyCredential) {
  const r = c.response as AuthenticatorAssertionResponse;
  return envelope(c, {
    clientDataJSON: toBase64url(r.clientDataJSON),
    authenticatorData: toBase64url(r.authenticatorData),
    signature: toBase64url(r.signature),
    userHandle: r.userHandle?.byteLength ? toBase64url(r.userHandle) : undefined,
  });
}

/** Browsers offer passkeys only in a secure context (HTTPS or localhost). */
export const passkeysSupported = (): boolean => typeof PublicKeyCredential === "function" && !!navigator.credentials;

function supported(): void {
  if (!passkeysSupported()) throw new ApiError(0, "passkeys_unsupported", "this browser cannot use passkeys here: they need HTTPS or localhost, and a current browser");
}

/** Asks the browser for a new passkey. */
export async function createCredential(o: CreationOptionsJSON, signal?: AbortSignal) {
  supported();
  const c = await navigator.credentials.create({ publicKey: creationOptions(o), signal });
  if (!c) throw new DOMException("no credential", "NotAllowedError");
  return attestationJSON(c as PublicKeyCredential);
}

/** Asks the browser to sign with a passkey. */
export async function getAssertion(o: RequestOptionsJSON, signal?: AbortSignal) {
  supported();
  const c = await navigator.credentials.get({ publicKey: requestOptions(o), signal });
  if (!c) throw new DOMException("no credential", "NotAllowedError");
  return assertionJSON(c as PublicKeyCredential);
}

const BROWSER_ERRORS: Record<string, string> = {
  // Cancel, the time limit, no matching key and a missing click all look like this.
  NotAllowedError: "the passkey request was cancelled or timed out; try again",
  AbortError: "the passkey request was cancelled",
  InvalidStateError: "this device or security key already has a passkey for this account",
  SecurityError: "the browser refused passkeys for this address: open k9w at the host name of its external URL",
  NotSupportedError: "this device or security key cannot make the kind of passkey k9w asks for",
};

/** What a failed passkey step says to the person. */
export function passkeyError(e: unknown, ceremony: "create" | "get"): string {
  if (e instanceof ApiError) {
    if (e.code === "invalid_credentials") return ceremony === "create" ? "the passkey could not be verified; try again" : "that passkey is not accepted";
    // The server's text already says what to do.
    if (/^(challenge_expired|passkey_|no_passkey|too_many_passkeys|last_factor|webauthn_unavailable|invalid_label|already_enrolled)/.test(e.code)) return e.message;
    return errorText(e);
  }
  const name = e instanceof Error || e instanceof DOMException ? e.name : "";
  return BROWSER_ERRORS[name] ?? (name && name !== "Error" ? `the passkey could not be used (${name})` : errorText(e));
}

// ---- the API ----

const BASE = "/api/auth/webauthn";
const post = <T>(path: string, body: unknown) => request<T>(`${BASE}/${path}`, { method: "POST", body, auth: true });

/** The second step of a sign-in. */
export async function passkeyLogin(signal?: AbortSignal): Promise<void> {
  const o = await post<{ publicKey: RequestOptionsJSON }>("login/begin", {});
  const credential = await getAssertion(o.publicKey, signal);
  keepRecentFailures(await post<object>("login/finish", { credential }));
}

/** A step-up: the server answers with a new session, as for a code. */
export async function passkeyStepUp(signal?: AbortSignal): Promise<void> {
  const o = await post<{ publicKey: RequestOptionsJSON }>("stepup/begin", {});
  const credential = await getAssertion(o.publicKey, signal);
  await rotateSession(`${BASE}/stepup/finish`, { credential });
}

export const beginRegistration = () => post<{ publicKey: CreationOptionsJSON; passwordRequired?: boolean }>("register/begin", {});

/** recoveryCodes come with the first second factor of an account. */
export const finishRegistration = (label: string, credential: object, password?: string) =>
  post<{ id: string; recoveryCodes?: string[] }>("register/finish", { label, credential, password }).then(keepRecentFailures);

export interface Passkey {
  id: string;
  label: string;
  createdAt?: string;
  lastUsedAt?: string;
  transports?: string[];
  aaguid?: string;
  /** It works at this server's address. */
  usable: boolean;
  /** Disabled: its counter went backwards, it may have been copied. */
  suspect?: boolean;
  /** Never verified its user: it signs in but cannot confirm actions. */
  unverified?: boolean;
}

export interface PasskeyList {
  available: boolean;
  reason: string;
  rpId: string;
  max: number;
  totp: boolean;
  recoveryCodes: number;
  credentials: Passkey[];
}

export const listPasskeys = () => request<PasskeyList>(`${BASE}/credentials`);
export const renamePasskey = (id: string, label: string) => post<object>("credentials/rename", { id, label });
/** Deleting ends the account's other sessions and gives this one a new cookie. */
export const deletePasskey = (id: string) => rotateSession(`${BASE}/credentials/delete`, { id });

export const MAX_LABEL = 64;

/** Why a passkey name is not accepted, or "". The server applies the same rule. */
export function labelProblem(v: string): string {
  const s = v.trim();
  if (s === "") return "give the passkey a name";
  if ([...s].length > MAX_LABEL) return `at most ${MAX_LABEL} characters`;
  // Control and invisible formatting characters.
  if (/[\p{C}\p{Zl}\p{Zp}]/u.test(s)) return "the name holds characters that cannot be shown";
  return "";
}
