const vm = require("node:vm");
const fs = require("node:fs");
const process = require("node:process");

// NOTE: if you're editing this file do NOT print to stdout - we parse that in the caller to determine
// what's failed.

const inputData = fs.readFileSync(0, "utf-8");
const data = (JSON.parse(inputData));

// stderr isn't captured by the caller, so you can use this to do some print debugging.
// process.stderr.write(`Received data: ${inputData}\n`);

if (data.debug) {
  process.stderr.write(inputData);
}

const toolEvidenceUnavailable = Boolean(data.tool_evidence_unavailable);

const evalContext = {
  output: data.output,
  outcome: data.outcome,
  transcript: data.transcript,
  // null when tool_evidence_unavailable is true so tool_calls.length === 0 cannot vacuously pass.
  tool_calls: toolEvidenceUnavailable ? null : data.tool_calls,
  tool_events: toolEvidenceUnavailable ? null : (data.tool_events || []),
  tool_evidence_unavailable: toolEvidenceUnavailable,
  command_invocations: data.command_invocations || [],
  // null means native user input was not enabled, not that nothing was asked.
  user_input_requests: data.user_input_requests ?? null,
  // null means host lifecycle evidence is unavailable, not that nothing ran.
  host_lifecycle: data.host_lifecycle ?? null,
  errors: data.transcript.filter(
    (t) =>
      (t.type && t.type.includes("error")) ||
      (t.content && String(t.content).includes("error"))
  ),
  duration_ms: data.duration_ms || 0,

  // Expose safe builtins
  Array,
  Object,
  String,
  Number,
  Boolean,
  Math,
  JSON,
  RegExp,
  parseInt,
  parseFloat,
  isNaN,
  isFinite,
  undefined,
  NaN,
  Infinity,
  True: true,
  False: false,
};

vm.createContext(evalContext);

const assertions = data.assertions || [];
const results = [];
const evaluationErrors = {};

for (const [index, assertion] of assertions.entries()) {
  try {
    const result = vm.runInContext(assertion, evalContext, { timeout: 5000 });
    results.push(!!result ? "" : "fail");
  } catch (err) {
    const message = String(err);
    results.push(message);
    evaluationErrors[index] = message;
  }
}

process.stdout.write(JSON.stringify({ results, evaluation_errors: evaluationErrors }));
