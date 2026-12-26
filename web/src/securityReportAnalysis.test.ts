import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, request } from "./api";
import { reportProblems } from "./security";
import { analyzeSecurityReport, MAX_ANALYSIS_PROBLEMS } from "./securityReportAnalysis";
import { FAKE_REPORT } from "./test/securityReport";

vi.mock("./api", async (original) => ({ ...(await original<typeof import("./api")>()), request: vi.fn() }));
const send = vi.mocked(request);
beforeEach(() => {
  send.mockReset();
});

describe("security report analysis", () => {
  it("sends only one ID per problem in worst-first order and preserves partial output", async () => {
    const first = reportProblems(FAKE_REPORT)[0]![0]!.id;
    const second = reportProblems(FAKE_REPORT)[1]![0]!.id;
    const enc = new TextEncoder();
    send.mockResolvedValue(new Response(new ReadableStream({
      start(stream) {
        const line = JSON.stringify({ type: "problem", id: first, text: "Review management access." });
        stream.enqueue(enc.encode('{"type":"start","model":"Example"}\n' + line.slice(0, 12)));
        stream.enqueue(enc.encode(line.slice(12) + "\n"));
        stream.enqueue(enc.encode(JSON.stringify({ type: "problem", id: second, code: "timeout", note: "The analysis took too long." }) + "\n"));
        stream.close();
      },
    })));
    const signal = new AbortController().signal;
    const progress = vi.fn();
    const result = await analyzeSecurityReport(FAKE_REPORT, signal, progress);
    expect(send).toHaveBeenCalledExactlyOnceWith("/api/security/analysis", {
      method: "POST", body: { findingIds: reportProblems(FAKE_REPORT).map((group) => group[0]!.id) }, signal, raw: true,
    });
    expect(result.model).toBe("Example");
    expect(result.problems.get(first)?.text).toBe("Review management access.");
    expect(result.problems.get(second)?.note).toContain("took too long");
    expect(result.summary.note).toContain("connection ended");
    expect(progress.mock.calls).toEqual([[0, 5], [1, 5], [2, 5]]);
    expect(result.problems.size).toBe(5);
  });

  it("reports permission denial and names the limit for skipped problems", async () => {
    const report = structuredClone(FAKE_REPORT);
    for (let i = 0; i < MAX_ANALYSIS_PROBLEMS; ++i) {
      report.findings.push({ ...report.findings[0]!, id: `low-${i}`, title: `Low problem ${i}`, severity: "low" });
    }
    send.mockRejectedValue(new ApiError(403, "forbidden", "The assistant is disabled."));
    const result = await analyzeSecurityReport(report, new AbortController().signal, vi.fn());
    const ids = reportProblems(report).map((group) => group[0]!.id);
    expect(send.mock.calls[0]![1]?.body).toEqual({ findingIds: ids.slice(0, MAX_ANALYSIS_PROBLEMS) });
    for (const id of ids.slice(0, MAX_ANALYSIS_PROBLEMS)) {
      expect(result.problems.get(id)?.note).toBe("The assistant is disabled.");
    }
    for (const id of ids.slice(MAX_ANALYSIS_PROBLEMS)) {
      expect(result.problems.get(id)?.note).toContain("first 8 problems");
    }
    expect(result.summary.note).toBe("The assistant is disabled.");
  });

  it("propagates abort during a stream", async () => {
    const controller = new AbortController();
    send.mockImplementation(async (_url, options) => new Response(new ReadableStream({
      start(stream) {
        options?.signal?.addEventListener("abort", () => stream.error(controller.signal.reason));
      },
    })));
    const pending = analyzeSecurityReport(FAKE_REPORT, controller.signal, vi.fn());
    await Promise.resolve();
    controller.abort();
    await expect(pending).rejects.toMatchObject({ name: "AbortError" });
  });
});
