import { describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import { MIN_PASSWORD } from "./password";
import { finishStepUp, requestStepUp, stepUpPending, withStepUp } from "./stepup";

describe("password policy", () => {
  it("requires at least 12 characters", () => {
    expect(MIN_PASSWORD).toBe(12);
  });
});

describe("stepup", () => {
  it("resolves concurrent waiters together and clears pending", async () => {
    expect(stepUpPending()).toBe(false);
    const p1 = requestStepUp();
    const p2 = requestStepUp();
    expect(stepUpPending()).toBe(true);
    finishStepUp(true);
    expect(stepUpPending()).toBe(false);
    expect(await Promise.all([p1, p2])).toEqual([true, true]);

    const p3 = requestStepUp();
    expect(stepUpPending()).toBe(true);
    finishStepUp(false);
    expect(stepUpPending()).toBe(false);
    expect(await p3).toBe(false);
  });

  it("withStepUp returns directly on success", async () => {
    const fn = vi.fn(async () => "ok");
    await expect(withStepUp(fn)).resolves.toBe("ok");
    expect(fn).toHaveBeenCalledTimes(1);
    expect(stepUpPending()).toBe(false);
  });

  it("withStepUp retries once after 401 stepup_required when confirmed", async () => {
    let calls = 0;
    const fn = vi.fn(async () => {
      calls++;
      if (calls === 1) throw new ApiError(401, "stepup_required", "verify");
      return "done";
    });
    const run = withStepUp(fn);
    await Promise.resolve();
    expect(stepUpPending()).toBe(true);
    finishStepUp(true);
    await expect(run).resolves.toBe("done");
    expect(fn).toHaveBeenCalledTimes(2);
  });

  it("withStepUp rethrows when step-up is cancelled", async () => {
    const err = new ApiError(401, "stepup_required", "verify");
    const fn = vi.fn(async () => {
      throw err;
    });
    const run = withStepUp(fn);
    await Promise.resolve();
    expect(stepUpPending()).toBe(true);
    finishStepUp(false);
    await expect(run).rejects.toBe(err);
    expect(fn).toHaveBeenCalledTimes(1);
  });

  it("withStepUp rethrows other errors without asking for step-up", async () => {
    const otherApi = new ApiError(401, "unauthenticated", "nope");
    await expect(
      withStepUp(async () => {
        throw otherApi;
      }),
    ).rejects.toBe(otherApi);
    expect(stepUpPending()).toBe(false);

    const boom = new Error("boom");
    await expect(
      withStepUp(async () => {
        throw boom;
      }),
    ).rejects.toBe(boom);
    expect(stepUpPending()).toBe(false);
  });
});
