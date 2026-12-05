import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, getMe, setCsrfToken, setSessionRotatedHandler } from "../api";
import {
  assertionJSON,
  attestationJSON,
  beginRegistration,
  createCredential,
  creationOptions,
  deletePasskey,
  finishRegistration,
  fromBase64url,
  getAssertion,
  labelProblem,
  listPasskeys,
  passkeyError,
  passkeyLogin,
  passkeyStepUp,
  renamePasskey,
  requestOptions,
  toBase64url,
} from "./webauthn";

const bytes = (...b: number[]) => new Uint8Array(b).buffer;
const list = (b: BufferSource | undefined) => [...new Uint8Array(b as ArrayBuffer | Uint8Array<ArrayBuffer>)];

describe("base64url", () => {
  it("round-trips every byte value without padding", () => {
    const all = new Uint8Array(256).map((_, i) => i);
    for (let n = 0; n < 8; n++) {
      const part = all.slice(250 - n);
      const s = toBase64url(part);
      expect(s).toMatch(/^[A-Za-z0-9_-]*$/);
      expect([...fromBase64url(s)]).toEqual([...part]);
    }
    expect(toBase64url(bytes(0xfb, 0xff))).toBe("-_8");
    expect([...fromBase64url("")]).toEqual([]);
  });

  it("refuses text that is not base64url", () => {
    for (const bad of ["a+b", "a/b", "ab==", "a b"]) expect(() => fromBase64url(bad)).toThrow();
  });
});

describe("options of the server", () => {
  it("turns the binary fields of creation options into bytes and keeps the rest", () => {
    const o = creationOptions({
      rp: { id: "localhost", name: "k9w" },
      challenge: "AQID",
      user: { id: "BAU", name: "alice", displayName: "alice" },
      pubKeyCredParams: [{ type: "public-key", alg: -7 }],
      excludeCredentials: [{ type: "public-key", id: "Bg", transports: ["internal"] }],
      attestation: "none",
      timeout: 120000,
    });
    expect(list(o.challenge)).toEqual([1, 2, 3]);
    expect(list(o.user.id)).toEqual([4, 5]);
    expect(o.user.name).toBe("alice");
    expect(list(o.excludeCredentials![0]!.id)).toEqual([6]);
    expect(o.excludeCredentials![0]!.transports).toEqual(["internal"]);
    expect([o.attestation, o.timeout, o.rp.id]).toEqual(["none", 120000, "localhost"]);
  });

  it("does the same for request options, with or without a list", () => {
    const o = requestOptions({ challenge: "AQ", rpId: "localhost", userVerification: "preferred", allowCredentials: [{ type: "public-key", id: "Ag" }] });
    expect(list(o.challenge)).toEqual([1]);
    expect(list(o.allowCredentials![0]!.id)).toEqual([2]);
    expect(requestOptions({ challenge: "AQ" }).allowCredentials).toEqual([]);
  });
});

/** What navigator.credentials answers with. */
const made = {
  id: "AQI",
  rawId: bytes(1, 2),
  type: "public-key",
  response: { clientDataJSON: bytes(3), attestationObject: bytes(4), getTransports: () => ["internal"] },
} as unknown as PublicKeyCredential;
const signed = (userHandle: ArrayBuffer | null) =>
  ({
    id: "AQI",
    rawId: bytes(1, 2),
    type: "public-key",
    response: { clientDataJSON: bytes(3), authenticatorData: bytes(5), signature: bytes(6), userHandle },
  }) as unknown as PublicKeyCredential;

describe("credentials for the server", () => {
  it("encodes a new credential", () => {
    expect(attestationJSON(made)).toEqual({
      id: "AQI",
      rawId: "AQI",
      type: "public-key",
      clientExtensionResults: {},
      response: { clientDataJSON: "Aw", attestationObject: "BA", transports: ["internal"] },
    });
    const noTransports = {
      ...made,
      response: { clientDataJSON: bytes(3), attestationObject: bytes(4) },
    } as unknown as PublicKeyCredential;
    expect((attestationJSON(noTransports).response as { transports: string[] }).transports).toEqual([]);
  });

  it("encodes an assertion, leaving out an empty user handle", () => {
    expect(assertionJSON(signed(bytes(7))).response).toEqual({ clientDataJSON: "Aw", authenticatorData: "BQ", signature: "Bg", userHandle: "Bw" });
    for (const none of [null, bytes()]) expect(JSON.stringify(assertionJSON(signed(none)))).not.toContain("userHandle");
  });
});

describe("what a failure says", () => {
  const dom = (name: string) => new DOMException("browser text", name);

  it("explains the browser's refusals", () => {
    expect(passkeyError(dom("NotAllowedError"), "get")).toMatch(/cancelled or timed out/);
    expect(passkeyError(dom("InvalidStateError"), "create")).toMatch(/already has a passkey/);
    expect(passkeyError(dom("SecurityError"), "get")).toMatch(/host name/);
    expect(passkeyError(dom("NotSupportedError"), "create")).toMatch(/cannot make/);
    expect(passkeyError(dom("AbortError"), "get")).toMatch(/cancelled/);
    expect(passkeyError(dom("UnknownError"), "get")).toBe("the passkey could not be used (UnknownError)");
    expect(passkeyError(new Error("plain failure"), "get")).toBe("plain failure");
    expect(passkeyError("raw string", "create")).toBe("raw string");
  });

  it("keeps the server's own text, and never talks about passwords for a refused passkey", () => {
    expect(passkeyError(new ApiError(401, "challenge_expired", "start again"), "get")).toBe("start again");
    expect(passkeyError(new ApiError(401, "passkey_cloned", "ask an admin"), "get")).toBe("ask an admin");
    expect(passkeyError(new ApiError(409, "last_factor", "keep one"), "get")).toBe("keep one");
    expect(passkeyError(new ApiError(401, "invalid_credentials", "x"), "get")).toBe("that passkey is not accepted");
    expect(passkeyError(new ApiError(401, "invalid_credentials", "x"), "create")).toMatch(/could not be verified/);
    expect(passkeyError(new ApiError(500, "internal", "boom"), "get")).toBe("500 boom");
  });
});

describe("passkey names", () => {
  it("follows the server's rule", () => {
    expect(labelProblem("My laptop (2) – Müller 🔑")).toBe("");
    expect(labelProblem("   ")).toMatch(/name/);
    expect(labelProblem("x".repeat(64))).toBe("");
    expect(labelProblem("x".repeat(65))).toMatch(/64/);
    for (const bad of ["a\nb", "a\u0000", "a\u202eb", "a\u2028b"]) expect(labelProblem(bad)).toMatch(/cannot be shown/);
  });
});

describe("the calls", () => {
  afterEach(() => {
    setCsrfToken("");
    setSessionRotatedHandler(undefined);
    vi.unstubAllGlobals();
  });

  /** A server with one session, and a browser that signs whatever it is asked. */
  function fake() {
    const calls: { path: string; token?: string; body: unknown }[] = [];
    let token = "t1";
    vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
      calls.push({ path, token: (init.headers as Record<string, string>)["X-CSRF-Token"], body: init.body ? JSON.parse(init.body as string) : undefined });
      const json = (o: unknown) => new Response(JSON.stringify(o), { status: 200 });
      if (path === "/api/me") return json({ username: "alice", csrfToken: token });
      if (path === "/api/auth/webauthn/stepup/finish" || path === "/api/auth/webauthn/credentials/delete") token += "+";
      if (path.endsWith("/begin")) return json({ publicKey: { challenge: "AQ" } });
      return json({});
    });
    const get = vi.fn(async () => signed(null));
    vi.stubGlobal("PublicKeyCredential", function () {});
    vi.stubGlobal("navigator", { credentials: { get } });
    return { calls, get };
  }

  it("signs in: begin, the browser, finish", async () => {
    const s = fake();
    await passkeyLogin();
    expect(s.calls.map((c) => c.path)).toEqual(["/api/auth/webauthn/login/begin", "/api/auth/webauthn/login/finish"]);
    expect(s.calls[1]!.body).toEqual({ credential: JSON.parse(JSON.stringify(assertionJSON(signed(null)))) });
    expect(s.get).toHaveBeenCalledOnce();
  });

  it("takes over the new session after a step-up and a delete, before other requests go out", async () => {
    const s = fake();
    await getMe();
    const rotated = vi.fn();
    setSessionRotatedHandler(rotated);
    await passkeyStepUp();
    await deletePasskey("abc");
    expect(rotated).toHaveBeenCalledTimes(2);
    expect(s.calls.map((c) => [c.path.replace("/api/auth/webauthn/", ""), c.token])).toEqual([
      ["/api/me", undefined],
      ["stepup/begin", "t1"],
      ["stepup/finish", "t1"],
      ["/api/me", undefined],
      ["credentials/delete", "t1+"],
      ["/api/me", undefined],
    ]);
    expect(s.calls[4]!.body).toEqual({ id: "abc" });
  });

  it("says so when the browser has no passkeys", async () => {
    fake();
    vi.stubGlobal("PublicKeyCredential", undefined);
    await expect(passkeyLogin()).rejects.toMatchObject({ code: "passkeys_unsupported" });
  });

  it("creates a credential and rejects null answers from navigator.credentials", async () => {
    const create = vi.fn(async () => made);
    const get = vi.fn(async () => null);
    vi.stubGlobal("PublicKeyCredential", function () {});
    vi.stubGlobal("navigator", { credentials: { create, get } });
    const att = await createCredential({
      rp: { id: "localhost", name: "k9w" },
      challenge: "AQ",
      user: { id: "Ag", name: "alice", displayName: "alice" },
      pubKeyCredParams: [{ type: "public-key", alg: -7 }],
    });
    expect(att.id).toBe("AQI");
    expect(create).toHaveBeenCalledOnce();

    create.mockResolvedValueOnce(null as any);
    await expect(
      createCredential({
        rp: { id: "localhost", name: "k9w" },
        challenge: "AQ",
        user: { id: "Ag", name: "alice", displayName: "alice" },
        pubKeyCredParams: [{ type: "public-key", alg: -7 }],
      }),
    ).rejects.toMatchObject({ name: "NotAllowedError" });

    await expect(getAssertion({ challenge: "AQ" })).rejects.toMatchObject({ name: "NotAllowedError" });
  });

  it("calls registration, list, and rename endpoints", async () => {
    const s = fake();
    await getMe();
    await beginRegistration();
    await finishRegistration("Laptop", { id: "AQI" }, "secret-pass");
    await listPasskeys();
    await renamePasskey("id-1", "New name");
    expect(s.calls.map((c) => c.path)).toEqual([
      "/api/me",
      "/api/auth/webauthn/register/begin",
      "/api/auth/webauthn/register/finish",
      "/api/auth/webauthn/credentials",
      "/api/auth/webauthn/credentials/rename",
    ]);
    expect(s.calls[2]!.body).toEqual({ label: "Laptop", credential: { id: "AQI" }, password: "secret-pass" });
    expect(s.calls[4]!.body).toEqual({ id: "id-1", label: "New name" });
  });
});
