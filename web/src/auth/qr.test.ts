import jsQR from "jsqr";
import { describe, expect, it } from "vitest";
import { encodeQr, qrPath, type QrCode } from "./qr";

// Render to RGBA pixels and decode with an independent decoder (jsQR, dev only).
function decode(q: QrCode, scale = 4, quiet = 4): string | null {
  const n = (q.size + quiet * 2) * scale;
  const px = new Uint8ClampedArray(n * n * 4).fill(255);
  for (let y = 0; y < q.size; y++) {
    for (let x = 0; x < q.size; x++) {
      if (!q.modules[y]![x]) continue;
      for (let dy = 0; dy < scale; dy++) {
        for (let dx = 0; dx < scale; dx++) {
          const i = (((y + quiet) * scale + dy) * n + (x + quiet) * scale + dx) * 4;
          px[i] = px[i + 1] = px[i + 2] = 0;
        }
      }
    }
  }
  return jsQR(px, n, n, { inversionAttempts: "dontInvert" })?.data ?? null;
}

describe("QR encoder", () => {
  it.each([
    ["short", "k9w"],
    ["otpauth", "otpauth://totp/k9w:alice?secret=JBSWY3DPEHPK3PXP&issuer=k9w&algorithm=SHA1&digits=6&period=30"],
    ["v7+ (version info)", "otpauth://totp/k9w%3Aalice?secret=" + "A".repeat(140) + "&issuer=k9w"],
    ["v10+ (16-bit length)", "x".repeat(300)],
    ["utf-8", "otpauth://totp/k9w:jürgen?secret=ABC&issuer=wörk"],
  ])("%s round-trips through an independent decoder", (_n, text) => {
    const q = encodeQr(text);
    expect(q.size).toBe(q.version * 4 + 17);
    expect(decode(q)).toBe(text);
  });

  it("picks the smallest version and covers several masks", () => {
    expect(encodeQr("a").version).toBe(1);
    expect(encodeQr("x".repeat(300)).version).toBeGreaterThanOrEqual(10);
    const masks = new Set(["a", "bb", "ccc", "otpauth://x", "hello world", "k9w rocks", "1234567890"].map((t) => encodeQr(t).mask));
    expect(masks.size).toBeGreaterThan(1);
  });

  it("renders an SVG path", () => {
    expect(qrPath(encodeQr("a"))).toMatch(/^M\d+ \d+h1v1h-1z/);
  });

  it("handles version 32 alignment spacing and rejects text too long for version 40", () => {
    const q32 = encodeQr("a".repeat(1500));
    expect(q32.version).toBe(32);
    expect(q32.size).toBe(32 * 4 + 17);
    expect(() => encodeQr("a".repeat(3000))).toThrow("text too long for a QR code");
  });
});
