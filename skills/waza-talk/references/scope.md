# Talk scope intake

Settle the scope before writing any slide, then show the slide plan and wait
for approval.

## Inputs

| Input | Choices | Default when the request is silent |
|---|---|---|
| Audience | newcomers, skill authors, maintainers, leadership | skill authors |
| Length | 5 min, 15-20 min, 45 min | 15-20 min |
| Goal | product story, technical walkthrough, release showcase, or a mix | release showcase if a version is named; else product story for 5 min, technical walkthrough otherwise |
| Bands | include or exclude from the catalog below | the goal's default set |
| Release | a version with a `## [x.y.z]` section in `CHANGELOG.md` | none; a release goal without one uses the newest dated entry |
| Fact sources | `README.md`, `site/` docs, `CHANGELOG.md`, saved `results.json` | the first three at the current `origin/main` commit; no measured numbers |

Ask once, in a single message, and only for inputs that the request leaves
open and whose default would change the plan, usually audience and length.
Never ask for something the repository answers. A request such as "5-minute
talk on graders only" already fixes length, goal and bands.

For a release, check its publication state with
`gh release view v<x.y.z> -R microsoft/waza`. Call a version released only if
it is published; otherwise label it unreleased.

## Length targets

| Length | Content slides | Bands | Steps per slide |
|---|---|---|---|
| 5 min | 5-7 | 1-2 | up to 3 |
| 15-20 min | 15-20 | 5-7 | up to 5 |
| 45 min | 30-40 | 7-10 | up to 6 |

The title and finale count as content slides; generated band headers do not.
With one band, skip its header.

## Band catalog

Each band is one slide `group` with a `bands` entry in `deck.js`. Reuse its
scenes before adding new ones.

| Group | Header id | Scenes | Fact sources |
|---|---|---|---|
| `why` | `why-evals` | `one-chat`, `targets` | README intro, `waza run --trials` |
| `author` | `author` | `scaffold`, `eval-yaml` | README Quick Start, `waza init`, `waza new skill`, `examples/code-explainer/eval.yaml` |
| `run` | `run` | `pipeline`, `executors` | README `waza run`, Fixture Isolation, `waza new eval` |
| `grade` | `grade` | `grader-kinds`, `grader` | README Available Grader Types, `site/` graders guide |
| `compare` | `compare-and-evidence` | `evidence`, `baseline`, `dashboard` | README `waza compare`, `waza run --baseline`, `waza serve` |
| `ci` | `ci-and-readiness` | `check`, `preflight`, `spec-verify`, `ci-gate` | README `waza check`, `waza preflight`, `waza spec verify`, exit codes |
| `release` | `release` | `release-<x-y-z>` | `CHANGELOG.md` `## [x.y.z]`, `gh release view` |

Title (`intro`) and finale (`finale`) groups have no header.

Default bands per goal:

- **Product story:** why, run, grade, compare.
- **Technical walkthrough:** why, author, run, grade, compare, ci; add release on request.
- **Release showcase:** release, plus the band that shows the changed behavior.
- **Mix:** the union of the named goals, trimmed to the length target.

## The slide plan

Show this before building:

```text
Talk: <title> · <audience> · <length> · <goal>
Facts: microsoft/waza @ <full commit SHA>; release <version> (published <date> | unreleased)
Bands, in order:
  intro (no header): title
  why "Why evals": one-chat, targets
  ...
  finale (no header): get-started
Count: <n> content slides + <m> band headers, about <minutes> minutes
Reused: <ids> · New: <ids> · Dropped: <ids>
Illustrative values: <slide ids>
```

Build only after approval. Record the approved plan in the change description
or the talk's design notes.
