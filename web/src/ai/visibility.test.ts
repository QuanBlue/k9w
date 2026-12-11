import { describe, expect, it } from "vitest";
import { assistantOffered, assistantOn, hasProvider, noteMeAi, NO_PROVIDER } from "./visibility";

describe("assistantOffered", () => {
  it("needs the server on, this account allowed and a provider with a model", () => {
    expect(assistantOffered({ features: { ai: true }, ai: { enabled: true, configured: true } })).toBe(true);
    expect(assistantOffered({ features: { ai: true }, ai: { enabled: true, configured: false } })).toBe(false);
    expect(assistantOffered({ features: { ai: false }, ai: { enabled: true, configured: true } })).toBe(false);
    expect(assistantOffered({ features: { ai: true }, ai: { enabled: false, configured: true } })).toBe(false);
    expect(assistantOffered({ features: {}, ai: { enabled: true, configured: true } })).toBe(false);
    expect(assistantOffered({})).toBe(false);
  });
  it("leaves it to features.ai alone on an older server", () => {
    expect(assistantOffered({ features: { ai: true } })).toBe(true);
    expect(assistantOffered({ features: { ai: false } })).toBe(false);
  });
});

describe("the newest /api/me answer", () => {
  it("wins over the one the app started with, so a saved provider shows the button at once", () => {
    const start = { features: { ai: false }, ai: { enabled: true, configured: false } };
    expect(assistantOn(start)).toBe(false);
    noteMeAi({ features: { ai: true }, ai: { enabled: true, configured: true } });
    expect(assistantOn(start)).toBe(true);
    noteMeAi({ features: { ai: true }, ai: { enabled: true, configured: false } });
    expect(assistantOn(start)).toBe(false);
  });
  it("scopes the remembered answer per cluster so switching clusters honours the target cluster policy", () => {
    noteMeAi({ clusterId: "default", features: { ai: true }, ai: { enabled: true, configured: true } });
    expect(assistantOn({ clusterId: "default", features: { ai: false }, ai: { enabled: true, configured: false } })).toBe(true);
    expect(assistantOn({ clusterId: "prod", features: { ai: false }, ai: { enabled: true, configured: false } })).toBe(false);
    noteMeAi({ clusterId: "prod", features: { ai: false }, ai: { enabled: true, configured: false } });
    expect(assistantOn({ clusterId: "default", features: { ai: true }, ai: { enabled: true, configured: true } })).toBe(true);
  });
});

describe("hasProvider", () => {
  it("is true only with a model to pick", () => {
    expect(hasProvider({ models: [{}] })).toBe(true);
    expect(hasProvider({ models: [] })).toBe(false);
    expect(hasProvider(null)).toBe(false);
    expect(hasProvider(undefined)).toBe(false);
  });
  it("has the words the panel shows without a provider", () => {
    expect(NO_PROVIDER).toBe("No AI provider is set up yet. An admin adds one in Admin → AI.");
  });
});
