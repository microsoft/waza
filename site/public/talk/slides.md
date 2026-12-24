# Cracktro slide list

The canonical slide list for the waza talk, a 15-20 minute technical walkthrough in seven bands. Update these sections
together with deck.js; keep every Id stable. Band headers are generated from `BANDS` in deck.js; they are listed here
with a Summary starting `Band header (<band>):`. Authored with the waza-talk skill. After editing, regenerate
captions.js with `node .agents/skills/cracktro/scaffold.mjs --reading`.

### Evidence for agent skills {#title}

#### Summary

waza runs graded trials of agent skills and keeps the evidence, so changes are judged on results rather than impressions.

#### Keywords

waza, agent skills, evaluation, evals, graded trials, custom agents, prompts, agent workflows

#### Captions

- So what are we actually looking at today?
- How a skill gets tested like code: a run, a verdict and a record you can check later.

### Why evals {#why-evals}

#### Summary

Band header (Why evals): why a single good chat is not evidence, and which kinds of agent work waza can evaluate.

#### Keywords

why evals, trials, flakiness, evaluation targets, skills, prompts, agent workflows, custom agents

#### Captions

- First part: why bother? It worked when I tried it.
- Once is a sample. This part shows what repeating it reveals, and what you can point waza at.

### One good chat is one sample {#one-chat}

#### Notes

illustrative

#### Summary

Running each task several times turns hidden flakiness into a visible pass rate; one successful run proves little.

#### Keywords

trials, trials_per_task, --trials, flakiness, pass rate, repeated runs, variance, show evidence

#### Captions

- The first attempt passed every task. Why not ship it?
- Run them again and two tasks start failing some of the time.
- So the pass rate is the real number?
- Yes, and these outcomes are made up to show the idea, not measured.

#### Steps

- Trial 1 passes all three tasks.
- Trial 2 fails the SQL join task.
- Trial 3 fails the async task.
- Pass rates appear: 3 of 3, 2 of 3 and 2 of 3.

#### Reading

deck

### Four things you can evaluate {#targets}

#### Summary

waza evaluates skills, prompts, agent workflows and custom agents with the same author, run, grade and compare loop.

#### Keywords

skills, SKILL.md, prompts, from-prompt, agent workflows, scenarios, custom agents, agent.md, show evidence

#### Captions

- Is this only for skills?
- No. A prompt, a whole workflow or a custom agent can be the thing under test.
- Does the process change between them?
- Only the starting command; the run, the grading and the comparison stay the same.

#### Steps

- Skills: a SKILL.md and its eval suite.
- Prompts: a recorded prompt becomes a task.
- Agent workflows: a scenario with no target skill.
- Custom agents: an agent definition and its tool policy.

#### Reading

deck

### Author {#author}

#### Summary

Band header (Author): scaffolding a project and a skill offline, and what an eval spec declares.

#### Keywords

author, scaffold, waza init, waza new skill, eval.yaml, spec, offline

#### Captions

- Where do I start writing one of these?
- With two commands and one file. Nothing here talks to a model yet.

### Scaffold offline, then fill in {#scaffold}

#### Summary

Project and skill scaffolding writes the folders, eval spec and CI workflow locally without calling a model.

#### Keywords

waza init, waza new skill, scaffold, project layout, evals, fixtures, CI workflow, offline, show evidence

#### Captions

- What do I actually get from the setup commands?
- A project layout with a CI workflow, then a skill with its own spec, tasks and fixtures.
- And it costs nothing to run?
- Right. Scaffolding never checks model access or starts an agent.

#### Steps

- waza init creates the project folders, a CI workflow and a README.
- waza new skill adds the skill file and its eval suite.
- Scaffolding is offline: no model access check and no agent.

#### Reading

deck

### eval.yaml names the target, trials and graders {#eval-yaml}

#### Summary

An eval spec declares the target skill, the run configuration, the graders applied to every task and where the tasks live.

#### Keywords

eval.yaml, skill, config, trials_per_task, executor, model, graders, tasks, glob, show evidence

#### Captions

- What goes into the spec file itself?
- Four things: what you're testing, how to run it, how to judge it and which tasks to use.
- So reviewing this file reviews the test?
- Pretty much. Everything the run will do is declared right here.

#### Steps

- skill names the target whose instructions the agent receives.
- config sets trials per task, the executor and the model.
- graders score every task's trials independently.
- tasks points at the task files with a glob.

#### Reading

deck

### Run {#run}

#### Summary

Band header (Run): how a run moves each task through a fresh workspace, and choosing between the mock and real executors.

#### Keywords

run, waza run, pipeline, workspace, executor, mock, copilot-sdk, cost

#### Captions

- Okay, I have a spec. What happens when I press go?
- Each task takes the same path, and you choose who does the work: a stand-in or the real agent.

### One run, five hand-offs {#pipeline}

#### Summary

Each task moves from the eval spec into a fresh workspace, through the agent and the graders, into a saved results file.

#### Keywords

waza run, eval.yaml, fixtures, fixture isolation, workspace, executor, graders, results.json, pipeline, show evidence

#### Captions

- Where does a single task go once I start a run?
- It gets its own copy of the fixtures, the agent works there, and graders score what it left behind before everything is saved.
- So my original files never change?
- Right, though a copy is not a sandbox, which is why the source is one click away.

#### Steps

- The task moves into a fresh workspace copied from the fixtures.
- The agent runs the task inside that workspace.
- The graders score the output, transcript, session digest and workspace files.
- The results are saved to results.json.

#### Reading

deck

### Mock checks the harness, not the agent {#executors}

#### Summary

The mock agent makes no model calls, but hooks and graders still execute. A whole run is offline only with local-only hooks, graders and dependencies. Only the real executor measures agent behaviour.

#### Keywords

executor, mock, copilot-sdk, harbor, --engine, harness check, agent quality, model charges, cost, show evidence

#### Captions

- My mock run is all green. Is the skill good?
- That only shows the harness works. The mock never calls a model.
- Hooks and graders still execute; offline runs need local-only hooks, graders and dependencies.
- And the real executor?
- It runs the actual agent, which tells you about quality, and it can cost money.

#### Steps

- mock: no agent model calls, checks the harness only; offline needs local-only hooks, graders and dependencies.
- copilot-sdk: runs the real agent with your credential.
- Cost: the real executor may incur model charges.

#### Reading

deck

### Grade {#grade}

#### Summary

Band header (Grade): the families of grader kinds, and how independent grader verdicts combine into a task result.

#### Keywords

grade, graders, grader kinds, weights, composite score, verdict, pass, fail

#### Captions

- Who decides whether the agent did well?
- Graders, each asking a different question, and one rule for combining their answers.

### 13 grader kinds, four questions {#grader-kinds}

#### Summary

waza's grader kinds check what the agent said, what it left in the workspace, how it behaved and whether a skill triggered.

#### Keywords

grader kinds, text, json_schema, code, prompt, file, diff, program, behavior, action_sequence, tool_calls, tool_constraint, skill_invocation, trigger, show evidence

#### Captions

- Is grading just checking the final answer?
- That's one family. Others look at files it changed, how it got there and whether it activated at all.
- Should I use one of each?
- Mix them, because the answer alone can't show what the agent did to your repository.

#### Steps

- Output graders check what the agent said.
- Workspace graders check what it left behind.
- Behaviour graders check how it got there.
- The trigger grader checks whether it activated.

#### Reading

deck

### A 0.90 score can still fail {#grader}

#### Notes

illustrative

#### Summary

Graders judge a trial independently; weights shape the composite score, but the task passes only when every grader passes.

#### Keywords

graders, text grader, code grader, behavior grader, weight, composite score, verdict, trial, pass, fail, show evidence

#### Captions

- If most checks pass and the score is high, surely the task passed?
- Not here: one grader failed, and that alone fails the task, whatever the weighted average says.
- So the weights only move the score?
- Exactly, and these example numbers are illustrative, not from a real run.

#### Steps

- The text grader passes with a score of 1.00 at weight 3.
- The code grader fails with a score of 0.50 at weight 1.
- The behavior grader passes with a score of 1.00 at weight 1.
- The composite score fills to 0.90.
- The task is marked failed because the code grader failed.

#### Reading

deck

### Compare {#compare-and-evidence}

#### Summary

Band header (Compare): comparing saved results, measuring a skill against a no-skill baseline and reviewing runs in the dashboard.

#### Keywords

compare, evidence, results.json, baseline, improvement, dashboard, waza serve

#### Captions

- How do I prove a change made things better?
- Put the saved results side by side, rather than trusting a run you happened to watch.

### Compare runs, not impressions {#evidence}

#### Notes

illustrative

#### Summary

Comparing two saved results files shows per-task changes, and a missing score stays unavailable instead of counting as zero.

#### Keywords

waza compare, baseline, candidate, results.json, score delta, regression, missing score, unavailable, evidence, show evidence

#### Captions

- How do I know my change actually helped?
- Compare the saved results from before and after, task by task, instead of trusting one good chat.
- And if a run produced no score at all?
- Then the dashboard shows it as unavailable, not as a zero, so a gap never looks like a measured failure.

#### Steps

- Baseline scores appear for each task.
- Candidate scores appear; one task has no candidate score and is marked unavailable.
- Score deltas appear beside each task with both scores.
- The unavailable task is highlighted as missing evidence rather than a zero.

#### Reading

deck

### Does the skill help? Run it both ways {#baseline}

#### Summary

Baseline mode runs every task without and with the skill and computes an improvement score, showing whether the skill helps at all.

#### Keywords

--baseline, A/B testing, without skill, with skill, improvement score, waza run, show evidence

#### Captions

- The agent passes with my skill. Would it pass without it?
- That's the question baseline mode asks, by running every task both ways.
- Then it scores the difference?
- Per task, as an improvement score. It doubles the runs, so watch the cost on live executors.

#### Steps

- Each task runs once without the skill as the baseline.
- The same task runs again with the skill.
- The two runs combine into a per-task improvement score.

#### Reading

deck

### The dashboard reads saved results {#dashboard}

#### Notes

illustrative

#### Summary

The waza dashboard reads saved result files and compares runs task by task without rerunning anything.

#### Keywords

waza serve, dashboard, compare view, results directory, --results-dir, result files, show evidence

#### Captions

- Do reviewers have to read raw files?
- No, the dashboard scans a results folder and lays the runs out side by side.
- Are those real numbers on screen?
- No, that screenshot uses the documentation's sample data, not a measured run.

#### Steps

- waza serve scans a results directory for result files.
- The Compare view shows two runs side by side.
- The screenshot uses documentation fixture data, not a measured run.

#### Reading

deck

### CI gates {#ci-and-readiness}

#### Summary

Band header (CI gates): static readiness and setup checks, requirement coverage and exit codes that gate a change.

#### Keywords

CI, readiness, waza check, preflight, strict, spec verify, exit codes, gate

#### Captions

- How does this fit into pull requests?
- Several checks run without any agent, and the run itself exits in a way CI understands.

### waza check: five readiness checks {#check}

#### Summary

waza check reports whether a skill is ready for submission through compliance, token budget, eval suite, spec and advisory checks.

#### Keywords

waza check, readiness, compliance, token budget, evaluation suite, spec compliance, advisory checks, show evidence

#### Captions

- Before anyone runs it, is my skill even well formed?
- The readiness check looks at five things, from metadata to size to whether tests exist.
- And it tells me what to fix?
- Yes, in plain language, with next steps.

#### Steps

- Compliance scores frontmatter adherence.
- Token budget checks SKILL.md against the configured limit.
- Evaluation suite checks that an eval spec exists.
- Spec compliance validates fields, naming and compatibility.
- Advisory checks flag quality and maintainability issues.

#### Reading

deck

### Preflight checks setup without running it {#preflight}

#### Summary

Preflight checks an eval's setup statically without running an engine, graders, subprocesses or services, and strict mode fails on unresolved prerequisites.

#### Keywords

waza preflight, offline, agent-free, static check, strict, exit policy, unresolved prerequisites, show evidence

#### Captions

- Can I catch a broken spec before paying for a run?
- That's preflight. It inspects everything statically and never starts an engine or calls a service.
- What makes it fail?
- Invalid setup always does; strict mode also fails on anything it couldn't resolve.

#### Steps

- Preflight checks schemas, task IDs, resources, grader configuration and executor capabilities.
- It never starts an engine, graders, subprocesses, servers or network calls.
- Invalid setup exits 1; with strict mode, unresolved prerequisites exit 1 too.

#### Reading

deck

### Every promise in SKILL.md needs a task {#spec-verify}

#### Notes

illustrative

#### Summary

Spec verification turns the promises in SKILL.md into requirement IDs and maps each one to tasks, so uncovered behaviour can fail CI.

#### Keywords

waza spec verify, requirements, req-use, req-dont, coverage, uncovered, --fail, github-actions, show evidence

#### Captions

- My skill description makes promises. Are they all tested?
- Spec verify lists each promise and looks for a task that exercises it.
- And when one has no task?
- It's flagged, and with the fail option the check stops the change. These examples are illustrative.

#### Steps

- req-use-001 maps to a covering task.
- req-use-002 maps to a covering task.
- req-dont-001 has no task and is flagged as uncovered.

#### Reading

deck

### Exit codes make a run a CI gate {#ci-gate}

#### Summary

A waza run exits 0 on success, 1 on a test failure and 2 on a configuration or runtime error, so CI can gate on the result.

#### Keywords

exit codes, CI/CD, gate, test failure, configuration error, runtime error, junit, reporter, show evidence

#### Captions

- How does a pipeline know the eval failed?
- Through the exit code, and it separates a failing test from a broken setup.
- Can I see the tests in my usual CI view?
- Yes, the JUnit reporter writes results your CI already understands.

#### Steps

- Exit 0: all tests passed.
- Exit 1: one or more tests failed validation.
- Exit 2: a configuration or runtime error.

#### Reading

deck

### Release {#release}

#### Summary

Band header (Release): what one published waza release changed, quoted from its changelog entry.

#### Keywords

release, changelog, patch release, waza check, compatibility

#### Captions

- What did one release change?
- A small patch, read straight from the changelog rather than from memory.

### waza check now validates compatibility {#release-0-42-5}

#### Summary

waza check validates the optional compatibility field: a string of 1-500 code points passes, while empty or non-string values give an advisory warning.

#### Keywords

v0.42.5, patch release, waza check, compatibility field, Agent Skills specification, advisory warning, readiness, show evidence

#### Captions

- What did the patch actually fix?
- The readiness check now validates the optional compatibility field instead of letting bad values slide.
- Will a bad value break my build?
- No, it's an advisory warning, though the skill stops counting as ready. No schema, telemetry or web behaviour changed.

#### Steps

- An omitted compatibility field passes.
- A short string value passes.
- An empty string produces a warning.
- Null or non-string values produce a warning that does not fail the command.
- No schema, telemetry, usage-accounting or web behaviour changed.

#### Reading

deck

### Start offline, then go live deliberately {#get-started}

#### Summary

Start with offline scaffolding, a mock run and strict preflight, then move to live agent runs deliberately.

#### Keywords

get started, waza init, waza new skill, mock run, preflight, strict, documentation, show evidence

#### Captions

- Where should I begin tomorrow?
- Scaffold, check the harness with mock, then run strict preflight.
- The mock agent makes no model calls; offline runs need local-only hooks, graders and dependencies.
- And the real agent?
- Once the harness is proven, switch executors deliberately, knowing it may cost money.

#### Steps

- waza init lays out the project.
- waza new skill writes the skill and its eval suite.
- A mock run checks the harness; offline requires local-only hooks, graders and dependencies.
- Strict preflight gates the setup before any paid run.

#### Reading

deck
