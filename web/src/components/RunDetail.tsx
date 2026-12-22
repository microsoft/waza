import { useState } from "react";
import {
  ArrowLeft,
  CheckCircle2,
  XCircle,
  AlertCircle,
  ChevronRight,
  ChevronDown,
  Download,
  Copy,
  Check,
} from "lucide-react";
import { useRunDetail } from "../hooks/useApi";
import type {
  TaskResult,
  GraderResult,
  ResponderInfo,
  ModelUsage,
  ConfidenceInterval,
  ReliabilitySummary,
} from "../api/client";
import {
  formatDuration,
  formatAICredits,
  formatNumber,
  formatPercent,
  formatRelativeTime,
  AI_CREDITS_TOOLTIP,
  AI_CREDITS_UNAVAILABLE_TOOLTIP,
} from "../lib/format";
import { InfoTooltip } from "./InfoTooltip";

/** Format a confidence interval as a percentage range string. */
function formatCIRange(lower: number, upper: number): string {
  const lo = (lower * 100).toFixed(1);
  const hi = (upper * 100).toFixed(1);
  return `[${lo}%, ${hi}%]`;
}
import { exportRunDetailToCSV } from "../lib/export";
import TrajectoryViewer from "./TrajectoryViewer";
import EvidenceView from "./EvidenceView";

/** Compute weighted score from grader results when not provided by backend. */
function computeWeightedScore(task: TaskResult): number | null {
  if (task.weightedScore != null) return task.weightedScore;
  const graders = task.graderResults;
  if (!graders || graders.length === 0) return null;
  const hasWeights = graders.some((g) => g.weight != null && g.weight !== 0);
  if (!hasWeights) return null;
  let totalWeight = 0;
  let weightedSum = 0;
  for (const g of graders) {
    const w = g.weight ?? 1;
    weightedSum += g.score * w;
    totalWeight += w;
  }
  return totalWeight > 0 ? weightedSum / totalWeight : null;
}

function OutcomeBadge({ outcome }: { outcome: string }) {
  if (outcome.startsWith("pass"))
    return (
      <span className="inline-flex items-center gap-1 rounded-full bg-green-500/10 px-2 py-0.5 text-xs font-medium text-green-500">
        <CheckCircle2 className="h-3 w-3" /> pass
      </span>
    );
  if (outcome.startsWith("fail"))
    return (
      <span className="inline-flex items-center gap-1 rounded-full bg-red-500/10 px-2 py-0.5 text-xs font-medium text-red-500">
        <XCircle className="h-3 w-3" /> fail
      </span>
    );
  return (
    <span className="inline-flex items-center gap-1 rounded-full bg-yellow-500/10 px-2 py-0.5 text-xs font-medium text-yellow-500">
      <AlertCircle className="h-3 w-3" /> error
    </span>
  );
}

function TypeBadge({ type }: { type: string }) {
  return (
    <span className="rounded bg-zinc-700 px-1.5 py-0.5 text-xs text-zinc-300">
      {type}
    </span>
  );
}

function ResponderBadge({ responder }: { responder?: ResponderInfo }) {
  if (!responder) return null;

  let className =
    "inline-flex items-center rounded-full px-2 py-0.5 text-xs font-medium";
  if (responder.outcome === "abstained" || responder.outcome === "error") {
    className += " bg-red-500/10 text-red-400";
  } else if (responder.outcome === "cap_exhausted") {
    className += " bg-yellow-500/10 text-yellow-400";
  } else {
    className += " bg-zinc-700 text-zinc-300";
  }

  const replyLabel = responder.followupsSent === 1 ? "reply" : "replies";
  const outcome = ["stopped", "abstained", "cap_exhausted", "error"].includes(responder.outcome) ? responder.outcome : "unknown";

  return (
    <span className={className} data-testid="responder-badge">
      Responder: {outcome} ({responder.followupsSent} {replyLabel})
    </span>
  );
}

function CIRange({ ci }: { ci: ConfidenceInterval }) {
  return (
    <span
      className="text-xs text-zinc-400"
      data-testid="ci-range"
      title={`${formatPercent(ci.confidenceLevel)} bootstrap weighted-score CI: ${formatCIRange(ci.lower, ci.upper)}`}
    >
      {formatCIRange(ci.lower, ci.upper)}
    </span>
  );
}

function PassRateInterval({ ci }: { ci?: ConfidenceInterval }) {
  if (!ci) return <span className="text-xs text-zinc-500">Not assessed</span>;
  return (
    <div className="text-xs text-zinc-400" data-testid="pass-rate-ci">
      <div className="text-zinc-300">{(ci.mean * 100).toFixed(1)}%</div>
      <div title="Wilson interval on binary pass/fail outcomes, not weighted scores">
        {formatPercent(ci.confidenceLevel)} Wilson CI: {formatCIRange(ci.lower, ci.upper)}
      </div>
    </div>
  );
}

function ReliabilityCard({ statistics, passed, total }: {
  statistics?: ReliabilitySummary;
  passed: number;
  total: number;
}) {
  return (
    <section className="rounded-lg border border-zinc-700 bg-zinc-800 p-4" data-testid="reliability-summary">
      <h2 className="font-medium text-zinc-100">Recorded reliability</h2>
      <div className="mt-3 grid gap-4 sm:grid-cols-3">
        <div data-testid="suite-success-rate-ci">
          <h3 className="text-sm text-zinc-300">Suite success-rate interval</h3>
          <PassRateInterval ci={statistics?.successRateCI} />
          {statistics?.successRateCI && (
            <p className="mt-1 text-xs text-zinc-500">{passed}/{total} tasks passed (each task is one sample)</p>
          )}
        </div>
        <PassCurve
          testId="pass-hat-k"
          title="pass^k (all k trials pass)"
          symbol="^"
          curve={statistics?.passHatK}
        />
        <PassCurve
          testId="pass-at-k"
          title="pass@k (at least one of k trials passes)"
          symbol="@"
          curve={statistics?.passAtK}
        />
      </div>
      <p className="mt-3 text-xs text-zinc-500">
        Stored estimates averaged over tasks, not guarantees. Missing statistics are not reconstructed from scores or outcomes. These are not significance tests between runs.
      </p>
    </section>
  );
}

function PassCurve({ testId, title, symbol, curve }: {
  testId: string;
  title: string;
  symbol: "^" | "@";
  curve?: unknown;
}) {
  const absent = curve === undefined || (Array.isArray(curve) && curve.length === 0);
  const valid = Array.isArray(curve) &&
    curve.every((value) => typeof value === "number" && Number.isFinite(value) && value >= 0 && value <= 1);
  return (
    <div data-testid={testId}>
      <h3 className="text-sm text-zinc-300">{title}</h3>
      {absent ? <p className="text-xs text-zinc-500">Not assessed</p>
        : !valid ? <p className="text-xs text-zinc-500">Withheld: invalid recorded pass{symbol}k estimates</p>
        : (
        <ul className="mt-1 flex flex-wrap gap-x-4 gap-y-1 text-xs text-zinc-300">
          {(curve as number[]).map((value, index) => (
            <li key={index}>pass{symbol}{index + 1}: {(value * 100).toFixed(1)}%</li>
          ))}
        </ul>
      )}
    </div>
  );
}

function GraderRow({ grader }: { grader: GraderResult }) {
  return (
    <tr className="border-b border-zinc-700/30">
      <td colSpan={6} className="py-2 pl-12 pr-4" data-testid="grader-details">
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-zinc-400">
          <span className="text-zinc-300">{grader.name}</span>
          <TypeBadge type={grader.type} />
          {grader.passed ? (
            <CheckCircle2 className="h-4 w-4 text-green-500" />
          ) : (
            <XCircle className="h-4 w-4 text-red-500" />
          )}
          <span>Score: {formatPercent(grader.score)}</span>
          <span>Weight: {grader.weight != null ? `×${grader.weight}` : "—"}</span>
          <span>Message: {grader.message}</span>
        </div>
      </td>
    </tr>
  );
}

function formatPrompt(prompt: string): { text: string; format: string } {
  const trimmed = prompt.trim();
  if (trimmed.startsWith("{") || trimmed.startsWith("[")) {
    try {
      return { text: JSON.stringify(JSON.parse(prompt), null, 2), format: "JSON" };
    } catch {
      return { text: prompt, format: "Plain text" };
    }
  }
  return { text: prompt, format: "Plain text" };
}

function PromptCard({ task }: { task: TaskResult }) {
  const [copied, setCopied] = useState(false);
  const [copyError, setCopyError] = useState<string | null>(null);
  const hasRecordedPrompt = task.prompt != null;
  const prompt = task.prompt ?? "";
  const formatted = formatPrompt(prompt);

  async function copyPrompt() {
    setCopyError(null);
    if (!navigator.clipboard?.writeText) {
      setCopyError("Clipboard access is unavailable. Copy the prompt manually.");
      return;
    }
    try {
      await navigator.clipboard.writeText(prompt);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      setCopyError("Clipboard access was denied. Copy the prompt manually.");
    }
  }

  return (
    <div className="rounded-lg border border-zinc-700 bg-zinc-800">
      <div className="flex flex-wrap items-center gap-3 border-b border-zinc-700 px-4 py-3">
        <div>
          <h2 className="font-medium text-zinc-100">{task.name}</h2>
          <p className="mt-0.5 text-xs text-zinc-500">
            {!hasRecordedPrompt
              ? "No resolved prompt is available for this task"
              : prompt
                ? `Raw resolved prompt sent to the agent · ${formatted.format}`
                : "Raw resolved prompt sent to the agent · Empty"}
          </p>
        </div>
        {prompt && (
          <button
            onClick={() => void copyPrompt()}
            className="ml-auto inline-flex items-center gap-1.5 rounded bg-zinc-700 px-3 py-1.5 text-sm text-zinc-100 transition-colors hover:bg-zinc-600"
          >
            {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
            {copied ? "Copied" : "Copy"}
          </button>
        )}
      </div>
      {!hasRecordedPrompt ? (
        <div className="p-4 text-sm text-zinc-500">
          No prompt was recorded for this task. Re-run the eval with a newer waza version to capture it.
        </div>
      ) : prompt ? (
        <pre className="max-h-96 overflow-auto whitespace-pre-wrap break-words p-4 text-sm leading-6 text-zinc-200">
          <code>{formatted.text}</code>
        </pre>
      ) : (
        <div className="p-4 text-sm text-zinc-500">
          Empty prompt recorded for this task.
        </div>
      )}
      {copyError && (
        <div className="border-t border-red-500/30 bg-red-500/10 px-4 py-2 text-sm text-red-400">
          Copy failed: {copyError}
        </div>
      )}
    </div>
  );
}

function PromptsTab({ tasks }: { tasks: TaskResult[] }) {
  return (
    <div className="space-y-4">
      <p className="text-sm text-zinc-400">
        Review the raw task prompts captured in the result artifact.
      </p>
      {tasks.map((task) => (
        <PromptCard key={task.name} task={task} />
      ))}
      {tasks.length === 0 && (
        <p className="text-sm text-zinc-500">No tasks available.</p>
      )}
    </div>
  );
}

function infrastructureMessage(diagnostic: { code: string; limit?: number }): string {
  const reasons: Record<string, string> = {
    workspace_capture_file_count: "Workspace capture exceeded the file count limit",
    workspace_capture_entry_count: "Workspace capture exceeded the traversal entry limit",
    workspace_capture_file_bytes: "Workspace capture exceeded the per-file byte limit",
    workspace_capture_total_bytes: "Workspace capture exceeded the total byte limit",
  };
  const reason = Object.prototype.hasOwnProperty.call(reasons, diagnostic.code) ? reasons[diagnostic.code] : undefined;
  if (!reason) return "An infrastructure error occurred.";
  const limit = diagnostic.limit;
  return Number.isSafeInteger(limit) && limit! > 0 && limit! <= 2 ** 40
    ? `${reason} (${limit}).`
    : `${reason}.`;
}

function TaskRow({ task }: { task: TaskResult }) {
  const [expanded, setExpanded] = useState(false);
  const ws = computeWeightedScore(task);

  return (
    <>
      <tr
        className="cursor-pointer border-b border-zinc-700/50 hover:bg-zinc-700/50"
        onClick={() => setExpanded(!expanded)}
      >
        <td className="px-4 py-3">
          <span className="flex items-center gap-2">
            {expanded ? (
              <ChevronDown className="h-4 w-4 text-zinc-500" />
            ) : (
              <ChevronRight className="h-4 w-4 text-zinc-500" />
            )}
            <span className="font-medium text-zinc-100">{task.name}</span>
            <ResponderBadge responder={task.responder} />
          </span>
        </td>
        <td className="px-4 py-3">
          <OutcomeBadge outcome={task.outcome} />
        </td>
        <td className="px-4 py-3 text-zinc-300">
          {formatPercent(task.score)}
        </td>
        <td className="px-4 py-3 text-zinc-300">
          <span className="flex items-center gap-1.5">
            {ws != null ? formatPercent(ws) : "—"}
          </span>
          {task.bootstrapCI && (
            <CIRange ci={task.bootstrapCI} />
          )}
        </td>
        <td className="px-4 py-3" data-testid="task-pass-rate">
          <PassRateInterval ci={task.passRateCI} />
          {task.trials && (
            <p className="mt-1 text-xs text-zinc-500">{task.trials.passed}/{task.trials.total} trials passed</p>
          )}
        </td>
        <td className="px-4 py-3 text-zinc-300">
          {formatDuration(task.duration)}
        </td>
      </tr>
      {expanded && task.infrastructureRuns?.map((run, index) => run.diagnostic && (
        <tr key={index} className="border-b border-zinc-700/50">
          <td colSpan={6} className="px-8 py-3 text-sm text-red-300">
            Trial {run.runNumber}{run.attempts != null && run.attempts > 0 ? `, attempt ${run.attempts}` : ""}: {infrastructureMessage(run.diagnostic)}
            {run.diagnostic.additional_failure === true && " Another infrastructure failure occurred."}
          </td>
        </tr>
      ))}
      {expanded && !task.infrastructureRuns?.some((run) => run.diagnostic) && task.outcome === "error" && (
        <tr className="border-b border-zinc-700/50">
          <td colSpan={6} className="px-8 py-3 text-sm text-red-300">An infrastructure error occurred.</td>
        </tr>
      )}
      {expanded &&
        task.graderResults.map((g) => (
          <GraderRow key={g.name} grader={g} />
        ))}
      {expanded && task.partialGraderResults && task.partialGraderResults.length > 0 && (
        <>
          <tr className="border-b border-zinc-700/30">
            <td colSpan={6} className="py-2 pl-12 pr-4 text-xs text-amber-300" data-testid="partial-grader-notice">
              Grading stopped on an error. These graders completed first; their results are incomplete evidence and are not scored.
            </td>
          </tr>
          {task.partialGraderResults.map((g) => (
            <GraderRow key={`partial-${g.name}`} grader={g} />
          ))}
        </>
      )}
    </>
  );
}

function DetailSkeleton() {
  return (
    <div className="space-y-6">
      <div className="h-5 w-24 rounded bg-zinc-700" />
      <div className="h-8 w-64 rounded bg-zinc-700" />
      <div className="flex gap-4">
        {Array.from({ length: 4 }).map((_, i) => (
          <div key={i} className="h-16 w-32 rounded-lg bg-zinc-800 border border-zinc-700" />
        ))}
      </div>
      <div className="h-48 rounded-lg bg-zinc-800 border border-zinc-700" />
    </div>
  );
}

export default function RunDetail({ id }: { id: string }) {
  const { data, isLoading, isError, error, refetch } = useRunDetail(id);
  const [activeTab, setActiveTab] = useState<"tasks" | "prompts" | "trajectory" | "evidence">("tasks");
  const [trajectoryTask, setTrajectoryTask] = useState<TaskResult | null>(null);

  if (isLoading) return <DetailSkeleton />;

  if (isError) {
    return (
      <div className="space-y-4">
        <a href="#/" className="text-sm text-blue-500">
          <ArrowLeft className="mr-1 inline h-4 w-4" />
          Back to runs
        </a>
        <div className="rounded-lg border border-red-500/30 bg-red-500/10 p-6 text-center">
          <p className="text-red-400">
            {error instanceof Error ? error.message : "Failed to load run"}
          </p>
          <button
            onClick={() => void refetch()}
            className="mt-3 rounded bg-zinc-700 px-4 py-2 text-sm text-zinc-100"
          >
            Retry
          </button>
        </div>
      </div>
    );
  }

  if (!data) return null;

  const passRate =
    data.taskCount > 0 ? data.passCount / data.taskCount : 0;

  return (
    <div className="space-y-6">
      <a href="#/" className="inline-flex items-center gap-1 text-sm text-blue-500">
        <ArrowLeft className="h-4 w-4" />
        Back to runs
      </a>

      <div className="rounded border border-zinc-700 p-3 text-sm text-zinc-400" data-testid="assurance-not-assessed">
        Grader assurance: not assessed for this historical run. Native passes, cached
        results and a judge model do not establish reviewed reference agreement.
        {" "}<a href="#/assurance" className="text-blue-400">Inspect a separate supplied assurance report</a>;
        reports are not automatically associated with this run.
      </div>

      <div className="flex flex-wrap items-center gap-3">
        <h1 className="text-2xl font-semibold text-zinc-100">{data.spec}</h1>
        <OutcomeBadge outcome={data.outcome} />
        <span className="text-sm text-zinc-400">{data.model}</span>
        {data.judgeModel && (
          <span className="inline-flex items-center gap-1 rounded-full bg-purple-500/10 px-2 py-0.5 text-xs font-medium text-purple-400" data-testid="judge-model-badge">
            Judge: {data.judgeModel}
          </span>
        )}
        <span className="text-sm text-zinc-500">
          {formatRelativeTime(data.timestamp)}
        </span>
        <button
          onClick={() => exportRunDetailToCSV(data)}
          className="ml-auto inline-flex items-center gap-1.5 rounded bg-zinc-700 px-3 py-1.5 text-sm text-zinc-100 hover:bg-zinc-600 transition-colors"
        >
          <Download className="h-3.5 w-3.5" />
          Export CSV
        </button>
      </div>

      <div className="grid grid-cols-2 gap-4 sm:grid-cols-4">
        <StatCard label="Pass Rate" value={formatPercent(passRate)} />
        <StatCard label="Tokens" value={formatNumber(data.tokens)} />
        <StatCard
          label="AI Credits"
          value={formatAICredits(data.aiCredits)}
          labelExtra={
            <InfoTooltip
              text={
                data.aiCredits == null
                  ? AI_CREDITS_UNAVAILABLE_TOOLTIP
                  : AI_CREDITS_TOOLTIP
              }
            />
          }
        />
        <StatCard label="Duration" value={formatDuration(data.duration)} />
      </div>

      <UsageByModel models={data.modelUsage} />

      <ReliabilityCard statistics={data.statistics} passed={data.passCount} total={data.taskCount} />

      <div className="flex gap-1 border-b border-zinc-700">
        <button
          onClick={() => setActiveTab("evidence")}
          className={`px-4 py-2 text-sm font-medium transition-colors ${activeTab === "evidence" ? "border-b-2 border-blue-500 text-zinc-100" : "text-zinc-400 hover:text-zinc-200"}`}
        >
          Evidence
        </button>
        <button
          onClick={() => { setActiveTab("tasks"); setTrajectoryTask(null); }}
          className={`px-4 py-2 text-sm font-medium transition-colors ${
            activeTab === "tasks"
              ? "border-b-2 border-blue-500 text-zinc-100"
              : "text-zinc-400 hover:text-zinc-200"
          }`}
        >
          Tasks
        </button>
        <button
          onClick={() => { setActiveTab("prompts"); setTrajectoryTask(null); }}
          className={`px-4 py-2 text-sm font-medium transition-colors ${
            activeTab === "prompts"
              ? "border-b-2 border-blue-500 text-zinc-100"
              : "text-zinc-400 hover:text-zinc-200"
          }`}
        >
          Prompts
        </button>
        <button
          onClick={() => setActiveTab("trajectory")}
          className={`px-4 py-2 text-sm font-medium transition-colors ${
            activeTab === "trajectory"
              ? "border-b-2 border-blue-500 text-zinc-100"
              : "text-zinc-400 hover:text-zinc-200"
          }`}
        >
          Trajectory
        </button>
      </div>

      {activeTab === "tasks" && (
      <div className="overflow-x-auto rounded-lg border border-zinc-700 bg-zinc-800">
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b border-zinc-700">
              <th className="px-4 py-3 text-xs font-medium text-zinc-400 uppercase">
                Task
              </th>
              <th className="px-4 py-3 text-xs font-medium text-zinc-400 uppercase">
                Outcome
              </th>
              <th className="px-4 py-3 text-xs font-medium text-zinc-400 uppercase">
                Score
              </th>
              <th className="px-4 py-3 text-xs font-medium text-zinc-400 uppercase">
                W. Score
              </th>
              <th className="px-4 py-3 text-xs font-medium text-zinc-400 uppercase">
                Trial Pass Rate
              </th>
              <th className="px-4 py-3 text-xs font-medium text-zinc-400 uppercase">
                Duration
              </th>
            </tr>
          </thead>
          <tbody>
            {data.tasks.map((task) => (
              <TaskRow key={task.name} task={task} />
            ))}
          </tbody>
        </table>
        {data.tasks.length === 0 && (
          <div className="p-8 text-center text-zinc-500">No tasks found.</div>
        )}
      </div>
      )}

      {activeTab === "prompts" && <PromptsTab tasks={data.tasks} />}
      {activeTab === "evidence" && <EvidenceView tasks={data.tasks} regradeUsage={data.regradeUsage} />}

      {activeTab === "trajectory" && (
        <div className="space-y-4">
          {!trajectoryTask ? (
            <div className="space-y-2">
              <p className="text-sm text-zinc-400">Select a task to view its trajectory:</p>
              {data.tasks.map((task) => (
                <button
                  key={task.name}
                  onClick={() => setTrajectoryTask(task)}
                  className="flex w-full items-center justify-between rounded-lg border border-zinc-700 bg-zinc-800 px-4 py-3 text-left hover:bg-zinc-700/50 transition-colors"
                >
                  <span className="font-medium text-zinc-100">{task.name}</span>
                  <OutcomeBadge outcome={task.outcome} />
                </button>
              ))}
              {data.tasks.length === 0 && (
                <p className="text-sm text-zinc-500">No tasks available.</p>
              )}
            </div>
          ) : (
            <div className="space-y-3">
              <button
                onClick={() => setTrajectoryTask(null)}
                className="inline-flex items-center gap-1 text-sm text-blue-500 hover:text-blue-400"
              >
                <ArrowLeft className="h-3.5 w-3.5" />
                Back to task list
              </button>
              <TrajectoryViewer task={trajectoryTask} />
            </div>
          )}
        </div>
      )}
    </div>
  );
}

/** UsageByModel renders the per-model AI-credit and token breakdown for a run. */
function UsageByModel({ models }: { models?: ModelUsage[] }) {
  return (
    <div
      data-testid="usage-by-model"
      className="rounded-lg border border-zinc-700 bg-zinc-800 p-4"
    >
      <h2 className="inline-flex items-center gap-1 text-sm font-semibold text-zinc-100">
        Usage by model
        <InfoTooltip text={AI_CREDITS_TOOLTIP} />
      </h2>
      {!models || models.length === 0 ? (
        <p className="mt-2 text-sm text-zinc-500">
          Per-model usage unavailable for this run.
        </p>
      ) : (
        <table className="mt-3 w-full text-left text-sm">
          <thead>
            <tr className="text-xs uppercase text-zinc-400">
              <th className="py-1 pr-4 font-medium">Model</th>
              <th className="py-1 pr-4 font-medium">AI Credits</th>
              <th className="py-1 pr-4 font-medium">Input</th>
              <th className="py-1 pr-4 font-medium">Cached Input</th>
              <th className="py-1 pr-4 font-medium">Cache Write</th>
              <th className="py-1 font-medium">Output</th>
            </tr>
          </thead>
          <tbody>
            {models.map((m) => (
              <tr key={m.model} className="border-t border-zinc-700">
                <td className="py-1.5 pr-4 text-zinc-100">{m.model}</td>
                <td
                  className="py-1.5 pr-4 text-zinc-300"
                  title={
                    m.aiCredits == null
                      ? AI_CREDITS_UNAVAILABLE_TOOLTIP
                      : AI_CREDITS_TOOLTIP
                  }
                >
                  {formatAICredits(m.aiCredits)}
                </td>
                <td className="py-1.5 pr-4 text-zinc-300">
                  {formatNumber(m.inputTokens)}
                </td>
                <td className="py-1.5 pr-4 text-zinc-300">
                  {formatNumber(m.cacheReadTokens)}
                </td>
                <td className="py-1.5 pr-4 text-zinc-300">
                  {formatNumber(m.cacheWriteTokens)}
                </td>
                <td className="py-1.5 text-zinc-300">
                  {formatNumber(m.outputTokens)}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}

function StatCard({
  label,
  value,
  labelExtra,
}: {
  label: string;
  value: string;
  labelExtra?: React.ReactNode;
}) {
  return (
    <div className="rounded-lg border border-zinc-700 bg-zinc-800 p-3">
      <p className="inline-flex items-center gap-1 text-xs text-zinc-400">
        {label}
        {labelExtra}
      </p>
      <p className="mt-1 text-lg font-semibold text-zinc-100">{value}</p>
    </div>
  );
}
