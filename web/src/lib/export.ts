import type { RunSummary, RunDetail } from "../api/client";

type CSVCell = string | number;

function escapeCSV(value: CSVCell): string {
  if (typeof value === "number") return String(value);

  // Neutralize spreadsheet formula injection (including leading whitespace bypass)
  const FORMULA_RE = /^[\s]*[=+\-@]/;
  let safe = value;
  if (FORMULA_RE.test(safe)) {
    safe = "'" + safe;
  }
  if (safe.includes(",") || safe.includes('"') || safe.includes("\r") || safe.includes("\n")) {
    return `"${safe.replace(/"/g, '""')}"`;
  }
  return safe;
}

export function toCSV(headers: string[], rows: CSVCell[][]): string {
  const headerLine = headers.map(escapeCSV).join(",");
  const dataLines = rows.map((row) => row.map(escapeCSV).join(","));
  return [headerLine, ...dataLines].join("\n");
}

export function downloadText(content: string, filename: string, type: string) {
  const blob = new Blob([content], { type });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.click();
  URL.revokeObjectURL(url);
}

function downloadCSV(csv: string, filename: string) {
  downloadText(csv, filename, "text/csv;charset=utf-8;");
}

export function exportRunsToCSV(runs: RunSummary[]) {
  const headers = [
    "ID",
    "Spec",
    "Model",
    "Outcome",
    "Pass Count",
    "Task Count",
    "Pass Rate",
    "Tokens",
    "AI Credits",
    "Duration (s)",
    "Timestamp",
  ];
  const rows = runs.map((r) => [
    r.id,
    r.spec,
    r.model,
    r.outcome,
    String(r.passCount),
    String(r.taskCount),
    r.taskCount > 0 ? r.passCount / r.taskCount : 0,
    String(r.tokens),
    // Empty cell (not a placeholder glyph) so spreadsheets keep the column numeric.
    r.aiCredits != null ? String(r.aiCredits) : "",
    r.duration,
    r.timestamp,
  ]);
  downloadCSV(toCSV(headers, rows), "waza-runs.csv");
}

export function exportRunDetailToCSV(run: RunDetail) {
  const headers = [
    "Task",
    "Outcome",
    "Score",
    "Duration (s)",
    "Grader",
    "Grader Type",
    "Grader Passed",
    "Grader Score",
    "Grader Message",
  ];
  const rows: CSVCell[][] = [];
  for (const task of run.tasks) {
    if (task.graderResults.length === 0) {
      rows.push([
        task.name,
        task.outcome,
        task.score,
        task.duration,
        "",
        "",
        "",
        "",
        "",
      ]);
    } else {
      for (const g of task.graderResults) {
        rows.push([
          task.name,
          task.outcome,
          task.score,
          task.duration,
          g.name,
          g.type,
          g.passed ? "yes" : "no",
          g.score,
          g.message,
        ]);
      }
    }
  }
  const filename = `waza-run-${run.spec}-${run.id}.csv`;
  downloadCSV(toCSV(headers, rows), filename);
}
