import { describe, expect, it } from "vitest";
import type { SessionList, TelegramPairingStatus } from "./api";
import type { PasskeyList } from "./auth/webauthn";
import { buildSecurityChecklist } from "./profileChecklist";

const makeFactors = (over: Partial<PasskeyList> = {}): PasskeyList => ({
  available: true,
  reason: "",
  rpId: "k9w.local",
  max: 10,
  totp: true,
  recoveryCodes: 8,
  credentials: [{ id: "k1", label: "Laptop", usable: true }],
  ...over,
});

const makeSessions = (count: number): SessionList => ({
  idleSeconds: 1800,
  sessions: Array.from({ length: count }, (_, i) => ({
    id: `s${i}`,
    current: i === 0,
    createdAt: "2026-06-01T10:00:00Z",
    lastSeenAt: "2026-06-01T10:05:00Z",
    expiresAt: "2026-06-01T18:00:00Z",
    address: `10.0.0.${i + 1}`,
    agent: "Firefox",
  })),
});

const makeTelegram = (over: Partial<TelegramPairingStatus> = {}): TelegramPairingStatus => ({
  available: true,
  paired: true,
  totpEnabled: true,
  bots: ["k9w_bot"],
  pairing: { username: "alice", tgUserId: 123, tgName: "Alice", tgUsername: "alice_tg", pairedAt: "2026-06-01T10:00:00Z" },
  ...over,
});

describe("buildSecurityChecklist", () => {
  it("marks everything ok when account has 2 factors, >=3 recovery codes, healthy passkeys, Telegram paired and 1 session", () => {
    const items = buildSecurityChecklist({
      factors: makeFactors(),
      sessions: makeSessions(1),
      telegram: makeTelegram(),
    });
    expect(items.map((i) => [i.id, i.status])).toEqual([
      ["factors", "ok"],
      ["recovery", "ok"],
      ["passkeys", "ok"],
      ["telegram", "ok"],
      ["sessions", "ok"],
    ]);
    for (const item of items) {
      expect(item.section).toBeTruthy();
      expect(item.actionLabel).toBeTruthy();
    }
  });

  it("counts two usable non-suspect passkeys (without TOTP) as at least two factors, and excludes suspect/unusable passkeys", () => {
    const twoKeys = buildSecurityChecklist({
      factors: makeFactors({
        totp: false,
        credentials: [
          { id: "k1", label: "Key 1", usable: true },
          { id: "k2", label: "Key 2", usable: true },
        ],
      }),
    });
    expect(twoKeys.find((i) => i.id === "factors")?.status).toBe("ok");

    // TOTP + suspect passkey = only 1 usable factor, plus passkey health warning
    const suspectKey = buildSecurityChecklist({
      factors: makeFactors({
        totp: true,
        credentials: [{ id: "k1", label: "Copied Key", usable: true, suspect: true }],
      }),
    });
    expect(suspectKey.find((i) => i.id === "factors")).toMatchObject({ status: "warn", section: "security", block: "passkeys" });
    expect(suspectKey.find((i) => i.id === "passkeys")).toMatchObject({ status: "warn", section: "security", block: "passkeys" });
    expect(suspectKey.find((i) => i.id === "passkeys")?.detail).toContain("possibly copied");

    // Unusable at this address (wrong rpId) also does not count and warns
    const wrongAddr = buildSecurityChecklist({
      factors: makeFactors({
        totp: false,
        credentials: [
          { id: "k1", label: "Here", usable: true },
          { id: "k2", label: "Other Host", usable: false },
        ],
      }),
    });
    expect(wrongAddr.find((i) => i.id === "factors")).toMatchObject({ status: "warn", section: "security", block: "authenticator" });
    expect(wrongAddr.find((i) => i.id === "passkeys")).toMatchObject({ status: "warn", section: "security", block: "passkeys" });
    expect(wrongAddr.find((i) => i.id === "passkeys")?.detail).toContain("another address");
  });

  it("warns when fewer than 3 recovery codes remain and links to recovery block", () => {
    const low = buildSecurityChecklist({ factors: makeFactors({ recoveryCodes: 2 }) });
    expect(low.find((i) => i.id === "recovery")).toMatchObject({ status: "warn", section: "security", block: "recovery" });

    const zero = buildSecurityChecklist({ factors: makeFactors({ recoveryCodes: 0 }) });
    expect(zero.find((i) => i.id === "recovery")).toMatchObject({ status: "warn", title: "No recovery codes left" });

    const three = buildSecurityChecklist({ factors: makeFactors({ recoveryCodes: 3 }) });
    expect(three.find((i) => i.id === "recovery")?.status).toBe("ok");
  });

  it("treats unpaired Telegram as a suggestion (not warning), and omits Telegram when unavailable", () => {
    const unpaired = buildSecurityChecklist({
      telegram: makeTelegram({ paired: false, pairing: undefined }),
    });
    expect(unpaired).toHaveLength(1);
    expect(unpaired[0]).toMatchObject({ id: "telegram", status: "tip", section: "telegram" });
    expect(unpaired[0]!.status).not.toBe("warn");

    const unavailable = buildSecurityChecklist({
      telegram: makeTelegram({ available: false, paired: false }),
    });
    expect(unavailable.find((i) => i.id === "telegram")).toBeUndefined();

    const mmOnly = buildSecurityChecklist({
      telegram: makeTelegram({
        paired: false,
        pairing: undefined,
        mattermost: { paired: true, username: "alice_mm", pairedAt: "2026-06-01T10:00:00Z" },
      }),
    });
    expect(mmOnly[0]).toMatchObject({ id: "telegram", status: "ok", title: "Chat app paired", section: "telegram" });
    expect(mmOnly[0]!.detail).toContain("@alice_mm");

    const bothPaired = buildSecurityChecklist({
      telegram: makeTelegram({
        mattermost: { paired: true, username: "alice_mm", pairedAt: "2026-06-01T10:00:00Z" },
      }),
    });
    expect(bothPaired[0]).toMatchObject({ id: "telegram", status: "ok", title: "Telegram paired" });
    expect(bothPaired[0]!.detail).toContain("@alice_mm");
  });

  it("treats more than one open session as information (not warning) and links to sessions block", () => {
    const multi = buildSecurityChecklist({ sessions: makeSessions(3) });
    expect(multi).toHaveLength(1);
    expect(multi[0]).toMatchObject({
      id: "sessions",
      status: "info",
      title: "3 active sessions",
      section: "security",
      block: "sessions",
    });
    expect(multi[0]!.status).not.toBe("warn");
  });
});

describe("passkey wording for more than one", () => {
  it("counts the flagged and the foreign passkeys in the plural", () => {
    const bad = (id: string, over: Record<string, unknown>) => ({ id, label: id, usable: true, ...over });
    const items = buildSecurityChecklist({
      factors: makeFactors({ credentials: [bad("a", { suspect: true }), bad("b", { suspect: true }), bad("c", { usable: false }), bad("d", { usable: false }), bad("e", {}), bad("f", {})] }),
    });
    const passkeys = items.find((i) => i.id === "passkeys")!;
    expect(passkeys.detail).toContain("2 passkeys are flagged as possibly copied — remove and replace them");
    expect(passkeys.detail).toContain("2 passkeys were registered for another address");
    expect(items.find((i) => i.id === "factors")!.detail).toContain("2 passkeys ready at this address.");
  });

  it("names a chat account that sends no user name", () => {
    const one = buildSecurityChecklist({ telegram: { available: true, paired: true, pairing: { tgName: "Alice" }, mattermost: { paired: true } } as unknown as TelegramPairingStatus });
    expect(one.find((i) => i.id === "telegram")!.detail).toBe("Paired with Alice and Mattermost-compatible.");
    const anon = buildSecurityChecklist({ telegram: { available: true, paired: true, mattermost: { paired: false } } as unknown as TelegramPairingStatus });
    expect(anon.find((i) => i.id === "telegram")!.detail).toBe("Paired with your personal Telegram account.");
    const mm = buildSecurityChecklist({ telegram: { available: true, paired: false, mattermost: { paired: true } } as unknown as TelegramPairingStatus });
    expect(mm.find((i) => i.id === "telegram")!.detail).toContain("your Mattermost-compatible account");
  });
});
