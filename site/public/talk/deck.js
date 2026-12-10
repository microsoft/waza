// waza talk: a three-scene proof (pipeline, grader, evidence) for the cracktro runtime (runtime.js).
// Authored with the waza-talk skill (skills/waza-talk). Edit this file and slides.md together; keep slide ids stable.
// Facts come from microsoft/waza at FACTS_SHA. Every example value is labelled illustrative on the stage and in the
// reading view; none of it is a measured benchmark.
(() => {
  const FACTS_SHA = "4a671c675db6a047a36e34450cc59e44e6756899";
  const blob = (path, first, last) =>
    `https://github.com/microsoft/waza/blob/${FACTS_SHA}/${path}?plain=1#L${first}-L${last}`;

  // ---------- styles ----------
  // Prefix: wz-. Blue marks a pass, orange a failure; each also carries an icon and a word, never colour alone.
  const css = `
    .wz { --ac: #79c0ff; --pass: #79c0ff; --fail: #ffa657; --line: #30363d; --panel: #151b23; --muted: #9198a1;
      color: #e6edf3; font: 400 30px/1.4 var(--sans); box-sizing: border-box; padding: 96px 140px 140px;
      display: grid; grid-template-rows: auto 1fr auto; gap: 36px; }
    .wz *, .wz *::before, .wz *::after { box-sizing: border-box; }
    .wz .cr-head h2 { margin: 0; font: 700 76px/1.05 var(--display); color: #f0f6fc; }
    .wz .cr-head .kicker { color: var(--ac); }
    .wz .cr-lede { margin: 12px 0 0; color: #c9d1d9; font-size: 30px; max-width: 1500px; }
    .wz code, .wz .mono { font-family: var(--mono); }
    .wz-foot { display: flex; gap: 24px; align-items: center; justify-content: space-between; min-height: 64px; }
    .wz-cmd { margin: 0; padding: 14px 24px; border-radius: 14px; border: 1px solid var(--line); background: #0d1117;
      font: 400 26px/1.4 var(--mono); color: #c9d1d9; white-space: nowrap; }
    .wz-cmd b { color: var(--ac); font-weight: 500; }
    .wz-tag { display: inline-flex; align-items: center; gap: 10px; padding: 6px 16px; border-radius: 999px;
      border: 2px dashed var(--fail); color: var(--fail); font: 600 22px/1.3 var(--mono); letter-spacing: .06em; text-transform: uppercase; }
    .wz-src { color: var(--muted); font: 400 21px/1.4 var(--mono); }

    /* title */
    .wz-title { display: grid; grid-template-rows: none; place-content: center; justify-items: start; gap: 30px; padding: 0 220px 80px; }
    .wz-title .kicker { color: var(--ac); font: 500 26px/1.3 var(--mono); letter-spacing: .1em; text-transform: uppercase; }
    .wz-title h1 { margin: 0; font: 800 118px/1.04 var(--display); color: #f0f6fc; max-width: 1400px; }
    .wz-title p { margin: 0; max-width: 1280px; color: #c9d1d9; font-size: 36px; }
    .wz-title p.wz-src { margin-top: 24px; color: var(--muted); font: 400 22px/1.4 var(--mono); }
    .wz-title .wz-legend { display: flex; gap: 22px; align-items: center; color: var(--muted); font-size: 26px; }

    /* scene 1: pipeline */
    .wz-pipe svg { display: block; width: 100%; height: auto; overflow: visible; }
    .wz-pipe .stage rect { fill: var(--panel); stroke: var(--line); stroke-width: 2; transition: stroke .45s, fill .45s; }
    .wz-pipe .stage .t { fill: #f0f6fc; font: 700 30px var(--display); }
    .wz-pipe .stage .s { fill: var(--muted); font: 400 21px var(--mono); }
    .wz-pipe .stage.on rect { stroke: var(--ac); fill: #0f2236; }
    .wz-pipe .wire { stroke: #3d444d; stroke-width: 3; fill: none; transition: stroke .45s; }
    .wz-pipe .wire.on { stroke: var(--ac); }
    .wz-pipe .packet { fill: var(--ac); transition: transform .8s cubic-bezier(.4,0,.2,1); }
    .wz-pipe .packet-t { fill: #0d1117; font: 700 18px var(--mono); transition: transform .8s cubic-bezier(.4,0,.2,1); }
    .wz-why { margin: 0; min-height: 88px; color: #c9d1d9; font-size: 30px; display: flex; gap: 20px; align-items: center; }
    .wz-why b { color: #f0f6fc; }

    /* scene 2: grader */
    .wz-grade { display: grid; grid-template-columns: 420px 1fr 380px; gap: 44px; align-items: center; }
    .wz-trial { padding: 26px 28px; border-radius: 20px; border: 1px solid var(--line); background: var(--panel); display: grid; gap: 14px; }
    .wz-trial h3 { margin: 0; font: 700 32px/1.2 var(--display); color: #f0f6fc; }
    .wz-trial li { color: #c9d1d9; font-size: 25px; }
    .wz-trial ul { margin: 0; padding-left: 28px; display: grid; gap: 6px; }
    .wz-rows { display: grid; gap: 18px; }
    .wz-row { display: grid; grid-template-columns: 1fr 120px 120px 170px; gap: 18px; align-items: center; padding: 18px 24px;
      border-radius: 16px; border: 1px solid var(--line); background: #0d1117; transition: border-color .45s; }
    .wz-row .k { font: 600 28px/1.2 var(--mono); color: #f0f6fc; }
    .wz-row .c { display: block; font: 400 20px/1.3 var(--mono); color: var(--muted); }
    .wz-row .w, .wz-row .sc { font: 500 26px/1 var(--mono); color: #c9d1d9; text-align: right; }
    .wz-row .v { justify-self: end; display: inline-flex; gap: 10px; align-items: center; padding: 6px 16px; border-radius: 999px;
      font: 700 24px/1.2 var(--mono); letter-spacing: .04em; text-transform: uppercase; opacity: 0; transition: opacity .4s; }
    .wz-row .v.pass { color: var(--pass); border: 2px solid var(--pass); }
    .wz-row .v.fail { color: var(--fail); border: 2px solid var(--fail); }
    .wz-row.cr-reveal-current, .wz-row.cr-reveal-previous { border-color: #3d444d; }
    .wz-row.cr-reveal-current .v, .wz-row.cr-reveal-previous .v { opacity: 1; }
    .wz-row.cr-reveal-item.cr-reveal-future { opacity: 1; transform: none; }
    .wz-grade[data-step="5"] .wz-row.failed { border-color: var(--fail); }
    .wz-verdict { display: grid; gap: 18px; justify-items: center; text-align: center; }
    .wz-meter { width: 340px; height: 340px; }
    .wz-meter .track { fill: none; stroke: #21262d; stroke-width: 26; }
    .wz-meter .fill { fill: none; stroke: var(--pass); stroke-width: 26; stroke-linecap: round; stroke-dasharray: 1; stroke-dashoffset: 1;
      transition: stroke-dashoffset 1.2s cubic-bezier(.4,0,.2,1); transform: rotate(-90deg); transform-origin: 170px 170px; }
    .wz-grade:is([data-step="4"], [data-step="5"]) .wz-meter .fill { stroke-dashoffset: .1; }
    .wz-meter .num { fill: #f0f6fc; font: 700 76px var(--display); text-anchor: middle; }
    .wz-meter .lbl { fill: var(--muted); font: 400 22px var(--mono); text-anchor: middle; }
    .wz-meter .num, .wz-meter .lbl { opacity: 0; transition: opacity .5s .7s; }
    .wz-grade:is([data-step="4"], [data-step="5"]) .wz-meter :is(.num, .lbl) { opacity: 1; }
    .wz-gate { padding: 12px 22px; border-radius: 14px; border: 3px solid var(--fail); color: var(--fail);
      font: 700 28px/1.25 var(--mono); }
    .wz-gate small { display: block; margin-top: 4px; color: #c9d1d9; font: 400 21px/1.35 var(--sans); }
    .wz-formula { color: var(--muted); font: 400 21px/1.4 var(--mono); }
    .wz-verdict .cr-reveal-item.cr-reveal-future { opacity: 0; }

    /* scene 3: evidence */
    .wz-cmp { display: grid; grid-template-columns: minmax(0, 1fr) 420px; gap: 56px; align-items: center; }
    .wz-cmp svg { display: block; width: 100%; height: auto; overflow: visible; }
    .wz-cmp .axis { stroke: #3d444d; stroke-width: 2; }
    .wz-cmp .tk { fill: #f0f6fc; font: 600 26px var(--mono); }
    .wz-cmp .gl { fill: var(--muted); font: 400 20px var(--mono); }
    .wz-cmp .bar { transform-box: fill-box; transform-origin: left center; transform: scaleX(0); transition: transform .9s cubic-bezier(.4,0,.2,1); }
    .wz-cmp .base { fill: #6e7681; }
    .wz-cmp .cand { fill: var(--ac); }
    .wz-cmp[data-step]:not([data-step="0"]) .bar.base { transform: scaleX(1); }
    .wz-cmp:is([data-step="2"], [data-step="3"], [data-step="4"]) .bar.cand { transform: scaleX(1); }
    .wz-cmp .val { fill: #c9d1d9; font: 500 22px var(--mono); opacity: 0; transition: opacity .4s .6s; }
    .wz-cmp[data-step]:not([data-step="0"]) .val.base { opacity: 1; }
    .wz-cmp:is([data-step="2"], [data-step="3"], [data-step="4"]) .val.cand { opacity: 1; }
    .wz-cmp .delta { fill: var(--ac); font: 700 26px var(--mono); opacity: 0; transition: opacity .4s; }
    .wz-cmp:is([data-step="3"], [data-step="4"]) .delta { opacity: 1; }
    .wz-cmp .na rect { fill: none; stroke: var(--fail); stroke-width: 3; stroke-dasharray: 10 8; opacity: 0; transition: opacity .4s; }
    .wz-cmp .na text { fill: var(--fail); font: 600 22px var(--mono); opacity: 0; transition: opacity .4s; }
    .wz-cmp:is([data-step="2"], [data-step="3"], [data-step="4"]) .na :is(rect, text) { opacity: 1; }
    .wz-cmp[data-step="4"] .na rect { stroke-width: 5; }
    .wz-key { display: grid; gap: 20px; }
    .wz-key p { margin: 0; color: #c9d1d9; font-size: 27px; }
    .wz-key .sw { display: inline-block; width: 28px; height: 18px; border-radius: 4px; margin-right: 12px; vertical-align: middle; }

    @media (prefers-reduced-motion: reduce) {
      .wz-pipe :is(.packet, .packet-t, .wire, .stage rect), .wz-row, .wz-row .v, .wz-meter :is(.fill, .num, .lbl),
        .wz-cmp :is(.bar, .val, .delta, .na rect, .na text) { transition: none; }
    }
  `;

  // ---------- sound: starts muted; M turns it on (the choice is remembered) ----------
  const sound = window.CracktroDeck.synth({
    muted: true,
    whoosh: false,
    music: {
      intro: [{ voice: "pad", note: [48, 55, 62], dur: 2.4, vol: 0.02 }],
      proof: [{ voice: "bell", note: [72, 79], every: 0.14, vol: 0.025 }],
    },
    sounds: {
      hop: { events: [{ voice: "click", hz: 2200, vol: 0.025 }], gap: 0.1 },
      pass: [{ voice: "bell", note: 84, vol: 0.04 }],
      fail: [{ voice: "tone", note: 50, dur: 0.45, vol: 0.04, cutoff: 900 }],
    },
  });

  // ---------- band themes: quiet charcoal, slow dots, one accent ----------
  const theme = accent => ({
    base: [13, 17, 23],
    pal: ["#121a24", "#101722", "#141c27", "#0f151e"],
    grid: [121, 192, 255, 0.02, 0.04],
    pattern: "dots",
    ang: 0,
    cell: 36,
    glow: 0.35,
    drift: 0.2,
    accent,
    prog: [0],
  });
  const BLUE = ["#79c0ff", "#4493f8", "#cae8ff", "#0d419d"];
  const THEMES = { intro: { ...theme(BLUE), music: "intro" }, proof: { ...theme(BLUE), music: "proof" } };

  // Steps with sound cues: `cue(step, total, dir)` runs only on forward steps.
  const stepped = (reveal, el, n, cue) => {
    let prev = 0;
    const r = reveal(el, n, {
      onStep: step => {
        if (step > prev && cue) cue(step);
        prev = step;
      },
    });
    return {
      enter: dir => r.enter(dir),
      onNext: () => r.onNext(),
      onPrev: () => r.onPrev(),
      steps: () => r.steps(),
    };
  };

  const evidence = cfg => window.CracktroDeck.evidence(cfg);
  const illustrative = h => h("span", { class: "wz-tag" }, "Illustrative values · not measured");

  // ---------- title ----------
  const titleSlide = ({ h }) => ({
    id: "title",
    group: "intro",
    notes:
      "What: waza evaluates agent skills the way tests evaluate code.\nWhy: The next three scenes show what happens in one run, how one trial is judged, and what evidence a comparison leaves.\nWhen: Open here, then step through the three scenes.",
    el: h(
      "section",
      { class: "slide wz wz-title" },
      h("p", { class: "kicker" }, "An interactive tour"),
      h("h1", {}, "Evidence for agent skills"),
      h("p", {}, "waza runs graded trials of skills, prompts, agent workflows and custom agents, then lets you inspect the evidence."),
      h("p", { class: "wz-legend" }, illustrative(h), "marks example values, never a benchmark."),
      h("p", { class: "wz-src" }, `Facts: microsoft/waza @ ${FACTS_SHA.slice(0, 7)} · Engine: githubnext/cracktro v0.2.0`)
    ),
  });

  // ---------- scene 1: the evaluation pipeline ----------
  const STAGES = [
    ["eval.yaml", "tasks + graders", "The eval spec names the tasks, the graders and how many trials to run."],
    ["Workspace", "fresh fixture copy", "Each task gets a fresh copied workspace; the original fixtures are not modified."],
    ["Agent", "executes the task", "The executor runs the agent on the task prompt inside that workspace."],
    ["Graders", "score the outcome", "Graders read the output, transcript, session digest and workspace files."],
    ["results.json", "saved evidence", "Scores, verdicts and run details are saved for grading, comparison and the dashboard."],
  ];
  const pipelineSlide = ({ h, s, reveal }) => {
    const X = [130, 475, 820, 1165, 1510];
    const svg = h(
      "svg",
      {
        viewBox: "0 0 1640 300",
        role: "img",
        "aria-label":
          "Five stages in a row: eval.yaml, a fresh workspace, the agent, the graders, and results.json. A task token moves from each stage to the next.",
      },
      X.slice(1).map((x, i) => s("path", { class: "wire", "data-i": String(i + 1), d: `M${X[i] + 140} 150H${x - 140}` })),
      STAGES.map(([t, sub], i) =>
        s(
          "g",
          { class: "stage", "data-i": String(i) },
          s("rect", { x: X[i] - 140, y: 70, width: 280, height: 160, rx: 22 }),
          s("text", { class: "t", x: X[i], y: 145, "text-anchor": "middle" }, t),
          s("text", { class: "s", x: X[i], y: 185, "text-anchor": "middle" }, sub)
        )
      ),
      s("circle", { class: "packet", cx: X[0], cy: 40, r: 24 }),
      s("text", { class: "packet-t", x: X[0], y: 46, "text-anchor": "middle" }, "task")
    );
    const why = h("p", { class: "wz-why", "aria-live": "off" });
    const workspaceEvidence = evidence({
      kind: "markdown",
      title: "Fixture isolation",
      file: "README.md",
      lines: [
        "### Fixture Isolation",
        "",
        "Each task uses a fresh copied workspace; original fixtures are not modified.",
        "This is not host filesystem/network sandboxing. Final-file checks cannot prove",
        "the absence of transient edits or external side effects.",
      ],
      first: 307,
      mark: [309, 310],
      note: "The workspace stage copies fixtures per task; it is not a sandbox.",
      href: blob("README.md", 307, 311),
    });
    const el = h(
      "section",
      { class: "slide wz wz-pipe" },
      h("header", { class: "cr-head" },
        h("p", { class: "kicker" }, "Scene 1 · the evaluation pipeline"),
        h("h2", {}, "One run, five hand-offs")),
      h("div", {}, svg, why),
      h("div", { class: "wz-foot" },
        h("p", { class: "wz-cmd" }, h("b", {}, "waza run"), " eval.yaml --output results.json"),
        workspaceEvidence)
    );
    const show = step => {
      el.querySelectorAll(".stage").forEach(g => g.classList.toggle("on", Number(g.dataset.i) <= step));
      el.querySelectorAll(".wire").forEach(w => w.classList.toggle("on", Number(w.dataset.i) <= step));
      const dx = X[step] - X[0];
      el.querySelector(".packet").style.transform = `translateX(${dx}px)`;
      el.querySelector(".packet-t").style.transform = `translateX(${dx}px)`;
      why.replaceChildren(h("b", {}, STAGES[step][0]), STAGES[step][2]);
    };
    let prev = 0;
    const r = reveal(el, 4, {
      onStep: step => {
        show(step);
        if (step > prev) sound.hop();
        prev = step;
      },
    });
    return {
      id: "pipeline",
      group: "proof",
      notes:
        "What: One waza run moves each task through five hand-offs.\nWhy: Each stage leaves something checkable; isolation is a fresh copy, not a sandbox (see the evidence button).\nWhen: Press right four times; the token moves one stage per press.",
      reading: {
        summary: "A waza run moves each task from the eval spec into a fresh workspace, through the agent and the graders, into saved results.",
        blocks: [{ type: "table", caption: "Pipeline stages", columns: ["Stage", "What happens"], rows: STAGES.map(([t, , d]) => [t, d]) }],
      },
      el,
      enter: dir => r.enter(dir),
      onNext: () => r.onNext(),
      onPrev: () => r.onPrev(),
      steps: () => r.steps(),
    };
  };

  // ---------- scene 2: one trial, three graders ----------
  // Illustrative: weights 3/1/1 and scores 1.0/0.5/1.0 give (3 + 0.5 + 1) / 5 = 0.90, yet the task fails.
  const GRADERS = [
    ["text", "regex_match: deployed", 3, 1.0, true],
    ["code", "1 of 2 assertions hold", 1, 0.5, false],
    ["behavior", "max_tool_calls: 20", 1, 1.0, true],
  ];
  const composite = GRADERS.reduce((sum, [, , w, sc]) => sum + w * sc, 0) / GRADERS.reduce((sum, [, , w]) => sum + w, 0);
  const graderSlide = ({ h, s, reveal }) => {
    const rows = GRADERS.map(([kind, check, weight, score, passed], i) =>
      h(
        "div",
        { class: `wz-row${passed ? "" : " failed"}`, "data-step": String(i + 1) },
        h("span", {}, h("span", { class: "k" }, kind), h("span", { class: "c" }, check)),
        h("span", { class: "w" }, `×${weight}`),
        h("span", { class: "sc" }, score.toFixed(2)),
        h("span", { class: `v ${passed ? "pass" : "fail"}` }, passed ? "✓ pass" : "✕ fail")
      )
    );
    const meter = h(
      "svg",
      { class: "wz-meter", viewBox: "0 0 340 340", role: "img", "aria-label": `Composite score ${composite.toFixed(2)} of 1.00` },
      s("circle", { class: "track", cx: 170, cy: 170, r: 140 }),
      s("circle", { class: "fill", cx: 170, cy: 170, r: 140, pathLength: 1 }),
      s("text", { class: "num", x: 170, y: 190 }, composite.toFixed(2)),
      s("text", { class: "lbl", x: 170, y: 232 }, "composite score")
    );
    const gate = h("div", { class: "wz-gate", "data-step": "5" }, "✕ Task failed", h("small", {}, "A task passes only when every grader passes."));
    const rule = evidence({
      kind: "markdown",
      title: "Weighted scoring",
      file: "site/src/content/docs/guides/graders.mdx",
      lines: [
        "**Formula:** `(score₁ × weight₁ + score₂ × weight₂ + …) / (weight₁ + weight₂ + …)`",
        "",
        "With the config above and scores of `1.0`, `0.0`, and `1.0`, the composite score is `(1.0×3 + 0.0×0.5 + 1.0×1) / (3+0.5+1) = 0.89`.",
        "",
        '<Aside type="tip" title="When to use weights">',
        "  Weight critical checks (correctness, security) higher and cosmetic checks",
        "  (style, formatting) lower. A task still passes only when **all** graders pass",
        "  — weights affect the composite score, not the pass/fail verdict.",
      ],
      first: 1473,
      mark: [1473, 1479, 1480],
      note: "Weights move the composite score; only every grader passing makes the task pass.",
      href: blob("site/src/content/docs/guides/graders.mdx", 1473, 1480),
    });
    const el = h(
      "section",
      { class: "slide wz wz-g" },
      h("header", { class: "cr-head" },
        h("p", { class: "kicker" }, "Scene 2 · one trial, three graders"),
        h("h2", {}, "A 0.90 score can still fail")),
      h(
        "div",
        { class: "wz-grade" },
        h("div", { class: "wz-trial" },
          h("h3", {}, "Trial 1 of 3"),
          h("ul", {}, h("li", {}, "output text"), h("li", {}, "transcript"), h("li", {}, "session digest"), h("li", {}, "workspace files"))),
        h("div", { class: "wz-rows" }, rows),
        h("div", { class: "wz-verdict" }, meter,
          h("span", { class: "wz-formula", "data-step": "4" }, "(1.0×3 + 0.5×1 + 1.0×1) / 5 = 0.90"),
          gate)
      ),
      h("div", { class: "wz-foot" },
        illustrative(h),
        rule)
    );
    const body = el.querySelector(".wz-grade");
    const r = stepped(reveal, body, 5, step => {
      if (step <= GRADERS.length) sound[GRADERS[step - 1][4] ? "pass" : "fail"]();
      else if (step === 5) sound.fail();
    });
    return {
      id: "grader",
      group: "proof",
      notes:
        "What: One illustrative trial judged by three graders.\nWhy: Weights change the composite score, not the verdict; a single failing grader fails the task.\nWhen: Reveal each verdict, then the composite, then the gate. Say the values are illustrative.",
      reading: {
        summary: "Each grader scores one trial independently; the weighted composite can be high while the task still fails.",
        blocks: [
          {
            type: "table",
            caption: "Illustrative grader results for one trial",
            columns: ["Grader", "Check", "Weight", "Score", "Verdict"],
            rows: GRADERS.map(([k, c, w, sc, p]) => [k, c, w, sc.toFixed(2), p ? "pass" : "fail"]),
          },
          { type: "text", text: `Composite (illustrative): (1.0×3 + 0.5×1 + 1.0×1) / 5 = ${composite.toFixed(2)}. Task verdict: failed, because the code grader failed.` },
        ],
      },
      el,
      ...r,
    };
  };

  // ---------- scene 3: evidence and comparison ----------
  // Illustrative per-task scores for two saved results files; null means the candidate has no score.
  const TASKS = [
    ["deploy-app", 0.67, 1.0],
    ["explain-diff", 1.0, 1.0],
    ["fix-flaky-test", 0.33, null],
  ];
  const evidenceSlide = ({ h, s, reveal }) => {
    const X0 = 300, W = 680, ROW = 150, Y0 = 40;
    const fmt = v => v.toFixed(2);
    const chart = h(
      "svg",
      {
        viewBox: "0 0 1240 500",
        role: "img",
        "aria-label":
          "Illustrative per-task scores. deploy-app rises from 0.67 to 1.00. explain-diff stays at 1.00. fix-flaky-test has a baseline of 0.33 and no candidate score, shown as unavailable rather than zero.",
      },
      s("line", { class: "axis", x1: X0, y1: 20, x2: X0, y2: Y0 + TASKS.length * ROW - 20 }),
      TASKS.map(([task, base, cand], i) => {
        const y = Y0 + i * ROW;
        const parts = [
          s("text", { class: "tk", x: X0 - 24, y: y + 56, "text-anchor": "end" }, task),
          s("rect", { class: "bar base", x: X0, y: y + 10, width: W * base, height: 40, rx: 6 }),
          s("text", { class: "val base", x: X0 + W * base + 14, y: y + 40 }, `baseline ${fmt(base)}`),
        ];
        if (cand === null) {
          parts.push(
            s("g", { class: "na" },
              s("rect", { x: X0, y: y + 60, width: W, height: 40, rx: 6 }),
              s("text", { x: X0 + 20, y: y + 89 }, "candidate: unavailable, not 0"))
          );
        } else {
          const d = cand - base;
          parts.push(
            s("rect", { class: "bar cand", x: X0, y: y + 60, width: W * cand, height: 40, rx: 6 }),
            s("text", { class: "val cand", x: X0 + W * cand + 14, y: y + 90 }, `candidate ${fmt(cand)}`),
            s("text", { class: "delta", x: X0 - 24, y: y + 96, "text-anchor": "end" }, d === 0 ? "±0.00" : `+${fmt(d)}`)
          );
        }
        return s("g", {}, parts);
      })
    );
    const compareSrc = evidence({
      kind: "markdown",
      title: "waza compare",
      file: "README.md",
      lines: [
        "### `waza compare <file1> <file2> [files...]`",
        "",
        "Compare results from multiple evaluation runs side by side — per-task score deltas, pass rate differences, and aggregate statistics.",
      ],
      first: 1132,
      mark: [1134],
      note: "Comparison reads saved results files, task by task.",
      href: blob("README.md", 1132, 1134),
    });
    const missingSrc = evidence({
      kind: "markdown",
      title: "Missing scores",
      file: "README.md",
      lines: [
        "Refreshes update mounted evidence after same-ID regrading and preserve cached",
        "results on failure. Missing/null weighted scores are unavailable, not zero.",
      ],
      first: 1763,
      mark: [1764],
      note: "The dashboard shows a missing score as unavailable rather than counting it as zero.",
      href: blob("README.md", 1763, 1764),
    });
    const el = h(
      "section",
      { class: "slide wz" },
      h("header", { class: "cr-head" },
        h("p", { class: "kicker" }, "Scene 3 · evidence and comparison"),
        h("h2", {}, "Compare runs, not impressions")),
      h(
        "div",
        { class: "wz-cmp" },
        chart,
        h("div", { class: "wz-key" },
          h("p", {}, h("i", { class: "sw", style: "background:#6e7681" }), "baseline.json"),
          h("p", {}, h("i", { class: "sw", style: "background:#79c0ff" }), "candidate.json"),
          h("p", {}, h("i", { class: "sw", style: "border:3px dashed #ffa657" }), "no score recorded"),
          h("p", { class: "wz-src" }, "A missing score is not a zero: it stays visible as unavailable."),
          h("p", {}, compareSrc, " ", missingSrc))
      ),
      h("div", { class: "wz-foot" },
        h("p", { class: "wz-cmd" }, h("b", {}, "waza compare"), " baseline.json candidate.json"),
        illustrative(h))
    );
    const body = el.querySelector(".wz-cmp");
    const r = stepped(reveal, body, 4, step => (step === 4 ? sound.fail() : sound.hop()));
    return {
      id: "evidence",
      group: "proof",
      notes:
        "What: Two saved results files compared task by task, with illustrative values.\nWhy: Deltas come from recorded evidence, and a missing score stays unavailable instead of becoming zero.\nWhen: Baseline, candidate, deltas, then the unavailable task. Real talks use real results files.",
      reading: {
        summary: "waza compare reads saved results files task by task; a missing candidate score stays unavailable instead of counting as zero.",
        blocks: [
          {
            type: "table",
            caption: "Illustrative per-task scores (not measured)",
            columns: ["Task", "Baseline", "Candidate", "Delta"],
            rows: TASKS.map(([t, b, c]) => [t, fmt(b), c === null ? "unavailable" : fmt(c), c === null ? "unavailable" : (c - b === 0 ? "0.00" : `+${fmt(c - b)}`)]),
          },
          { type: "code", text: "waza compare baseline.json candidate.json" },
        ],
      },
      el,
      ...r,
    };
  };

  window.CracktroDeck.create({
    width: 1920,
    height: 1080,
    scheme: "dark",
    css,
    themes: THEMES,
    sound,
    last: null,
    type: {
      sans: '"Mona Sans", -apple-system, "Segoe UI", sans-serif',
      mono: '"Monaspace Neon", ui-monospace, Menlo, monospace',
      faces: [
        { family: "Mona Sans", src: 'url("fonts/MonaSansVF.woff2") format("woff2")', weight: "200 900", stretch: "100% 125%", display: "block" },
        { family: "Monaspace Neon", src: 'url("fonts/MonaspaceNeonVF.woff") format("woff")', weight: "200 800", display: "block" },
      ],
    },
    captions: window.CracktroCaptions,
    voice: window.CracktroVoice,
    slides: services => [titleSlide(services), pipelineSlide(services), graderSlide(services), evidenceSlide(services)],
  });
})();
