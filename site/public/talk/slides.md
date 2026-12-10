# Cracktro slide list

The canonical slide list for the waza talk proof. Update these sections together with deck.js; keep every Id stable.
Authored with the waza-talk skill. After editing, regenerate captions.js with
`node .agents/skills/cracktro/scaffold.mjs --reading`.

### Evidence for agent skills {#title}

#### Summary

waza runs graded trials of agent skills and keeps the evidence, so changes are judged on results rather than impressions.

#### Keywords

waza, agent skills, evaluation, evals, graded trials, custom agents, prompts, agent workflows

#### Captions

- So what are we actually looking at today?
- How a skill gets tested like code: a run, a verdict and a record you can check later.

### One run, five hand-offs {#pipeline}

#### Summary

Each task moves from the eval spec into a fresh workspace, through the agent and the graders, into a saved results file.

#### Keywords

waza run, eval.yaml, fixtures, fixture isolation, workspace, executor, graders, results.json, pipeline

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

### A 0.90 score can still fail {#grader}

#### Notes

illustrative

#### Summary

Graders judge a trial independently; weights shape the composite score, but the task passes only when every grader passes.

#### Keywords

graders, text grader, code grader, behavior grader, weight, composite score, verdict, trial, pass, fail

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

### Compare runs, not impressions {#evidence}

#### Notes

illustrative

#### Summary

Comparing two saved results files shows per-task changes, and a missing score stays unavailable instead of counting as zero.

#### Keywords

waza compare, baseline, candidate, results.json, score delta, regression, missing score, unavailable, evidence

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
