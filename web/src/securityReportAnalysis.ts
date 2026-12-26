// A report requests only representative IDs. The server supplies the context and instructions.
import { ApiError, request } from "./api";
import { reportProblems, type SecurityReport } from "./security";
import { ndjson } from "./workload";

export const MAX_ANALYSIS_PROBLEMS = 8;
const STOPPED_STREAM = "The connection ended before this analysis was received.";
const OVER_LIMIT = `The export analyses the first ${MAX_ANALYSIS_PROBLEMS} problems, worst first.`;

export interface AnalysisResult {
  text?: string;
  code?: string;
  note?: string;
  samples?: number;
  total?: number;
}

export interface ReportAnalysis {
  model?: string;
  summary: AnalysisResult;
  problems: ReadonlyMap<string, AnalysisResult>;
}

type AnalysisLine =
  | { type: "start"; model: string }
  | ({ type: "problem"; id: string } & AnalysisResult)
  | ({ type: "summary" } & AnalysisResult)
  | { type: "done" };

export async function analyzeSecurityReport(
  report: SecurityReport,
  signal: AbortSignal,
  onProgress: (completed: number, total: number) => void,
): Promise<ReportAnalysis> {
  const ids = reportProblems(report).map((group) => group[0]!.id);
  const requested = ids.slice(0, MAX_ANALYSIS_PROBLEMS);
  const expected = new Set(requested);
  const problems = new Map<string, AnalysisResult>();
  let model: string | undefined;
  let summary: AnalysisResult | undefined;
  let missing = STOPPED_STREAM;
  onProgress(0, expected.size);

  if (requested.length) {
    try {
      const res = await request<Response>("/api/security/analysis", {
        method: "POST", body: { findingIds: requested }, signal, raw: true,
      });
      if (!res.body) throw new Error(STOPPED_STREAM);
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buffer = "";
      try {
        stream: for (;;) {
          const chunk = await reader.read();
          if (chunk.done) break;
          const next = ndjson<AnalysisLine>(buffer + decoder.decode(chunk.value, { stream: true }));
          buffer = next.rest;
          for (const line of next.lines) {
            if (line.type === "start") model = line.model;
            if (line.type === "problem" && expected.has(line.id) && !problems.has(line.id)) {
              problems.set(line.id, line);
              onProgress(problems.size, expected.size);
            }
            if (line.type === "summary") summary = line;
            if (line.type === "done") break stream;
          }
        }
      } finally {
        await reader.cancel().catch(() => {});
        reader.releaseLock();
      }
    } catch (e) {
      signal.throwIfAborted();
      if (e instanceof ApiError) missing = e.message;
    }
  }
  signal.throwIfAborted();
  for (const id of ids) {
    if (!problems.has(id)) problems.set(id, { note: expected.has(id) ? missing : OVER_LIMIT });
  }
  return { model, problems, summary: summary ?? { note: requested.length ? missing : "There are no current problems to analyze." } };
}
