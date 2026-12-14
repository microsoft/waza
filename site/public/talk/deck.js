// waza talk: a 15-20 minute technical walkthrough in seven bands, for the cracktro runtime (runtime.js).
// Authored with the waza-talk skill (skills/waza-talk); scope and slide plan in docs/plans/2026-12-10-waza-talk-design.md.
// Edit this file and slides.md together; keep slide ids stable. Facts come from microsoft/waza at FACTS_SHA and every
// evidence excerpt links to those exact lines (check with `node .agents/skills/cracktro/refresh/evidence.mjs`).
// Every example value is labelled illustrative on the stage and in the reading view; none of it is a measured benchmark.
(() => {
  const FACTS_SHA = "4a671c675db6a047a36e34450cc59e44e6756899";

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
    .wz-foot .wz-ev { display: flex; gap: 16px; align-items: center; }
    .wz-cmd { margin: 0; padding: 14px 24px; border-radius: 14px; border: 1px solid var(--line); background: #0d1117;
      font: 400 26px/1.4 var(--mono); color: #c9d1d9; white-space: nowrap; }
    .wz-cmd b { color: var(--ac); font-weight: 500; }
    .wz-map .wz-cmd { white-space: normal; }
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

    /* shared: cards revealed one per step */
    .wz-cards { display: grid; grid-template-columns: repeat(var(--cols, 4), minmax(0, 1fr)); gap: 28px; align-content: center; }
    .wz-card { padding: 28px 30px; border-radius: 20px; border: 1px solid var(--line); background: var(--panel);
      display: grid; gap: 14px; align-content: start; transition: border-color .45s; }
    .wz-card h3 { margin: 0; font: 700 34px/1.15 var(--display); color: #f0f6fc; }
    .wz-card p { margin: 0; color: #c9d1d9; font-size: 25px; }
    .wz-card code { color: var(--ac); font-size: 22px; overflow-wrap: anywhere; }
    .wz-card .n { color: var(--ac); font: 600 22px/1 var(--mono); }
    .wz-card.cr-reveal-current { border-color: var(--ac); }
    .wz-card.warn { border-color: #3d2a1a; }
    .wz-card.warn.cr-reveal-current, .wz-card.warn.cr-reveal-previous { border-color: var(--fail); }
    .wz-card.warn :is(h3, .n) { color: var(--fail); }
    .wz-list { margin: 0; padding: 0; list-style: none; display: grid; gap: 10px; }
    .wz-list li { color: #c9d1d9; font-size: 24px; padding-left: 30px; position: relative; }
    .wz-list li::before { content: "›"; position: absolute; left: 6px; color: var(--ac); }
    .wz-list.no li::before { content: "✕"; color: var(--fail); left: 2px; font-size: 20px; }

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

    /* why: trial matrix */
    .wz-matrix { display: grid; grid-template-columns: minmax(0, 1fr) repeat(3, 170px) 200px; gap: 18px 22px; align-items: center; align-content: center; }
    .wz-matrix .hd { color: var(--muted); font: 500 22px/1.2 var(--mono); text-align: center; }
    .wz-matrix .hd:first-child { text-align: left; }
    .wz-matrix .tk { font: 600 27px/1.2 var(--mono); color: #f0f6fc; }
    .wz-cell { text-align: center; padding: 16px 0; border-radius: 14px; border: 2px solid var(--pass); color: var(--pass);
      font: 700 24px/1 var(--mono); text-transform: uppercase; }
    .wz-cell.fail { border-color: var(--fail); color: var(--fail); }
    .wz-rate { text-align: right; font: 700 32px/1 var(--mono); color: #f0f6fc; }
    .wz-rate.short { color: var(--fail); }

    /* author: commands beside the files they create */
    .wz-split { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 56px; align-items: center; }
    .wz-steps { display: grid; gap: 22px; }
    .wz-steps .wz-cmd { white-space: normal; transition: border-color .45s; }
    .wz-steps .wz-cmd small { display: block; margin-top: 6px; color: var(--muted); font: 400 21px/1.35 var(--sans); }
    .wz-steps .cr-reveal-current { border-color: var(--ac); }
    .wz-tree, .wz-code { margin: 0; padding: 26px 30px; border-radius: 18px; border: 1px solid var(--line); background: #0d1117;
      font: 400 24px/1.55 var(--mono); color: #c9d1d9; white-space: pre; }
    .wz-tree span, .wz-code span { display: block; transition: color .45s, background-color .45s; border-radius: 6px; }
    .wz-tree .cr-reveal-current, .wz-code .cr-reveal-lit { color: #f0f6fc; background: #0f2236; }
    .wz-code .cm { color: var(--muted); }
    .wz-notes { display: grid; gap: 18px; }
    .wz-notes p { margin: 0; padding: 18px 22px; border-left: 4px solid var(--ac); background: var(--panel); border-radius: 0 14px 14px 0;
      color: #c9d1d9; font-size: 26px; }
    .wz-notes p b { color: #f0f6fc; }

    /* compare: baseline lanes */
    .wz-lanes svg { display: block; width: 100%; height: auto; overflow: visible; }
    .wz-lanes .box rect { fill: var(--panel); stroke: var(--line); stroke-width: 2; }
    .wz-lanes .box text { fill: #f0f6fc; font: 600 28px var(--mono); }
    .wz-lanes .box .s { fill: var(--muted); font: 400 20px var(--mono); }
    .wz-lanes .path { fill: none; stroke: var(--ac); stroke-width: 4; stroke-dasharray: 1; stroke-dashoffset: 1;
      transition: stroke-dashoffset .9s cubic-bezier(.4,0,.2,1); }
    .wz-lanes .path.base { stroke: #6e7681; }
    .wz-lanes .lane { opacity: .16; transition: opacity .45s; }
    .wz-lanes[data-step]:not([data-step="0"]) .lane.l1, .wz-lanes:is([data-step="2"], [data-step="3"]) .lane.l2,
      .wz-lanes[data-step="3"] .lane.l3 { opacity: 1; }
    .wz-lanes[data-step]:not([data-step="0"]) .path.p1, .wz-lanes:is([data-step="2"], [data-step="3"]) .path.p2,
      .wz-lanes[data-step="3"] .path.p3 { stroke-dashoffset: 0; }

    /* compare: dashboard screenshot */
    .wz-shot { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 56px; align-items: center; }
    .wz-shot img { display: block; height: 600px; width: auto; border-radius: 14px; border: 1px solid var(--line); }

    /* ci: exit codes and requirement mapping */
    .wz-exit { display: grid; gap: 18px; align-content: center; }
    .wz-exit .wz-row { grid-template-columns: 110px 300px 1fr; }
    .wz-exit .code { font: 700 52px/1 var(--display); color: var(--pass); text-align: center; }
    .wz-exit .fail .code, .wz-exit .fail .k { color: var(--fail); }
    .wz-exit .wz-row .c { font-size: 23px; color: #c9d1d9; }
    .wz-exit .wz-row.cr-reveal-current { border-color: var(--ac); }
    .wz-exit .wz-row.fail.cr-reveal-current { border-color: var(--fail); }
    .wz-map svg { display: block; width: 100%; height: auto; overflow: visible; }
    .wz-map .req rect, .wz-map .task rect { fill: var(--panel); stroke: var(--line); stroke-width: 2; }
    .wz-map text { fill: #f0f6fc; font: 600 26px var(--mono); }
    .wz-map .s { fill: var(--muted); font: 400 20px var(--mono); }
    .wz-map .link { fill: none; stroke: var(--ac); stroke-width: 4; stroke-dasharray: 1; stroke-dashoffset: 1;
      transition: stroke-dashoffset .8s cubic-bezier(.4,0,.2,1); }
    .wz-map .gap rect { fill: none; stroke: var(--fail); stroke-dasharray: 10 8; opacity: 0; transition: opacity .4s; }
    .wz-map .gap text { fill: var(--fail); opacity: 0; transition: opacity .4s; }
    .wz-map[data-step]:not([data-step="0"]) .link.k1, .wz-map:is([data-step="2"], [data-step="3"]) .link.k2 { stroke-dashoffset: 0; }
    .wz-map:is([data-step="3"]) .gap :is(rect, text) { opacity: 1; }
    .wz-map[data-step="3"] .req.uncovered rect { stroke: var(--fail); stroke-width: 4; }

    /* release */
    .wz-rel { display: grid; grid-template-columns: minmax(0, 1fr) 560px; gap: 56px; align-items: center; }
    .wz-cases { display: grid; gap: 16px; }
    .wz-cases .wz-row { grid-template-columns: minmax(0, 1fr) 210px; }
    .wz-cases .wz-row .v { opacity: 1; }
    .wz-cases .wz-row.cr-reveal-current { border-color: var(--ac); }
    .wz-cases .wz-row.warned.cr-reveal-current { border-color: var(--fail); }

    /* Workaround for a cracktro v0.2.0 band-header defect: the kicker overlaps the title while it rises.
       Remove once the upstream fix ships in a pinned release. */
    .bh .bh-head h2 { margin-top: 44px; line-height: 1.08; }

    @media (prefers-reduced-motion: reduce) {
      .wz-pipe :is(.packet, .packet-t, .wire, .stage rect), .wz-row, .wz-row .v, .wz-meter :is(.fill, .num, .lbl),
        .wz-cmp :is(.bar, .val, .delta, .na rect, .na text), .wz-card, .wz-steps .wz-cmd, .wz-tree span, .wz-code span,
        .wz-lanes :is(.path, .lane), .wz-map :is(.link, .gap rect, .gap text) { transition: none; }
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
  const quiet = { ...theme(BLUE), music: "intro" };
  const proof = { ...theme(BLUE), music: "proof" };
  const THEMES = { intro: quiet, why: proof, author: proof, run: proof, grade: proof, compare: proof, ci: proof, release: proof, finale: quiet };

  // ---------- bands: [title, subtitle, header slide id] ----------
  const BANDS = {
    why: ["Why evals", "One good chat is a sample, not evidence", "why-evals"],
    author: ["Author", "Scaffold the skill and its eval spec offline", "author"],
    run: ["Run", "Trials run in fresh workspaces with a chosen executor", "run"],
    grade: ["Grade", "Independent graders reach one verdict", "grade"],
    compare: ["Compare", "Judge changes on saved results", "compare-and-evidence"],
    ci: ["CI gates", "Static checks and exit codes gate a change", "ci-and-readiness"],
    release: ["Release", "What the latest published release changed", "release"],
  };

  // Steps with sound cues: `cue(step)` runs only on forward steps.
  const stepped = (reveal, el, n, cue = () => sound.hop()) => {
    let prev = 0;
    const r = reveal(el, n, {
      onStep: step => {
        if (step > prev && cue) cue(step);
        prev = step;
      },
    });
    return {
      stepNav: true,
      enter: dir => r.enter(dir),
      onNext: () => r.onNext(),
      onPrev: () => r.onPrev(),
      steps: () => r.steps(),
    };
  };

  const illustrative = h => h("span", { class: "wz-tag" }, "Illustrative values · not measured");
  const head = (h, kicker, title, lede) =>
    h("header", { class: "cr-head" }, h("p", { class: "kicker" }, kicker), h("h2", {}, title), lede ? h("p", { class: "cr-lede" }, lede) : null);
  const cmd = (h, verb, rest) => h("p", { class: "wz-cmd" }, h("b", {}, verb), rest);
  const foot = (h, ...parts) => h("div", { class: "wz-foot" }, ...parts);
  const evs = (h, ...buttons) => h("span", { class: "wz-ev" }, ...buttons);
  const card = (h, step, title, text, extra, cls = "") =>
    h("div", { class: `wz-card ${cls}`.trim(), "data-step": String(step) }, h("span", { class: "n" }, String(step).padStart(2, "0")), h("h3", {}, title), h("p", {}, text), extra || null);

  // ---------- title ----------
  const titleSlide = ({ h }) => ({
    id: "title",
    group: "intro",
    notes:
      "What: waza evaluates agent skills the way tests evaluate code.\nWhy: This tour walks the whole loop in seven parts: why evals, authoring, running, grading, comparing, CI readiness and the latest release.\nWhen: Open here; each part starts with a map slide.",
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

  // ---------- why: one good chat is one sample ----------
  // Illustrative: three trials of three real example task ids; the outcomes are invented to show variance.
  const TRIALS = [
    ["explain-python-recursion", [true, true, true]],
    ["explain-sql-join", [true, false, true]],
    ["explain-js-async", [true, true, false]],
  ];
  const oneChatSlide = ({ h, reveal }) => {
    const passes = t => t.filter(Boolean).length;
    const grid = h(
      "div",
      { class: "wz-matrix", role: "group", "aria-label": "Illustrative pass and fail outcomes for three tasks over three trials" },
      h("span", { class: "hd" }, "task"),
      [1, 2, 3].map(t => h("span", { class: "hd", "data-step": String(t) }, `trial ${t}`)),
      h("span", { class: "hd", "data-step": "4" }, "pass rate"),
      TRIALS.map(([task, runs]) => [
        h("span", { class: "tk" }, task),
        runs.map((ok, t) => h("span", { class: `wz-cell${ok ? "" : " fail"}`, "data-step": String(t + 1) }, ok ? "✓ pass" : "✕ fail")),
        h("span", { class: `wz-rate${passes(runs) < 3 ? " short" : ""}`, "data-step": "4" }, `${passes(runs)}/3`),
      ])
    );
    const el = h(
      "section",
      { class: "slide wz" },
      head(h, "Why evals · trials", "One good chat is one sample", "The first trial alone looks perfect. Repeating each task shows how often it really passes."),
      grid,
      foot(
        h,
        cmd(h, "waza run", " eval.yaml --trials 3"),
        illustrative(h),
        window.CracktroDeck.evidence({
          kind: "markdown",
          title: "Repeated trials",
          file: "README.md",
          first: 1011,
          lines: [
            "| `--parallel` | | Run tasks concurrently |",
            "| `--workers <n>` | | Concurrent workers (default: auto, requires `--parallel`) |",
            "| `--trials <n>` | | Run each task `n` times to detect flakiness (omit to use `config.trials_per_task`; if provided, `n` must be >= 1) |",
          ],
          mark: [1013],
          note: "Each task can run several times, so a flaky pass shows up as a pass rate.",
          href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L1011-L1013",
        })
      )
    );
    const body = el.querySelector(".wz-matrix");
    return {
      id: "one-chat",
      group: "why",
      notes:
        "What: Three example tasks, three trials each, with illustrative outcomes.\nWhy: Trial 1 alone passes everything; only repeated trials reveal a 2 of 3 pass rate.\nWhen: Reveal one trial column per step, then the pass rates. Say the outcomes are illustrative.",
      reading: {
        summary: "A single successful run is one sample; repeating each task several times turns flakiness into a visible pass rate.",
        blocks: [
          {
            type: "table",
            caption: "Illustrative trial outcomes (not measured)",
            columns: ["Task", "Trial 1", "Trial 2", "Trial 3", "Pass rate"],
            rows: TRIALS.map(([task, runs]) => [task, ...runs.map(ok => (ok ? "pass" : "fail")), `${passes(runs)}/3`]),
          },
          { type: "code", text: "waza run eval.yaml --trials 3" },
        ],
      },
      el,
      ...stepped(reveal, body, 4, step => (step === 2 || step === 3 ? sound.fail() : sound.hop())),
    };
  };

  // ---------- why: four kinds of target ----------
  const TARGETS = [
    ["Skills", "A SKILL.md and its eval suite.", "waza new skill my-skill"],
    ["Prompts", "Record a prompt's observed behaviour as a task.", 'waza new task from-prompt "<prompt>" <task.yaml>'],
    ["Agent workflows", "A scenario with no target skill.", "waza new eval <name> --scenario"],
    ["Custom agents", "An agent definition and its tool policy.", "<name>.agent.md"],
  ];
  const targetsSlide = ({ h, reveal }) => {
    const el = h(
      "section",
      { class: "slide wz" },
      head(h, "Why evals · targets", "Four things you can evaluate"),
      h("div", { class: "wz-cards" }, TARGETS.map(([t, d, c], i) => card(h, i + 1, t, d, h("code", {}, c)))),
      foot(
        h,
        h("p", { class: "wz-src" }, "Same loop for each: author, run, grade, compare."),
        evs(
          h,
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "What waza evaluates",
            file: "README.md",
            first: 1,
            lines: [
              "# Waza",
              "",
              "A Go CLI for evaluating skills, prompts, agent workflows, and custom agents — author repository, CLI, and MCP scenarios, run graded trials, and inspect the evidence.",
            ],
            mark: [3],
            note: "The four target kinds come straight from the project description.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L1-L3",
          }),
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "Tasks from prompts",
            file: "README.md",
            first: 973,
            lines: [
              "### `waza new task from-prompt <prompt> <task-path>`",
              "",
              "Run a prompt through Copilot and generate a task YAML with inferred validators based on observed behavior (response text, tool usage, and invoked skills).",
            ],
            mark: [975],
            note: "A prompt becomes a task by recording what the agent actually did.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L973-L975",
          })
        )
      )
    );
    const body = el.querySelector(".wz-cards");
    return {
      id: "targets",
      group: "why",
      notes:
        "What: waza evaluates skills, prompts, agent workflows and custom agents.\nWhy: The rest of the talk applies to all four; only the authoring entry point differs.\nWhen: One card per step. Note that from-prompt runs the prompt through Copilot.",
      reading: {
        summary: "waza evaluates skills, prompts, agent workflows and custom agents with the same author, run, grade and compare loop.",
        blocks: [{ type: "table", caption: "Evaluation targets", columns: ["Target", "What it is", "Entry point"], rows: TARGETS }],
      },
      el,
      ...stepped(reveal, body, 4),
    };
  };

  // ---------- author: scaffold ----------
  const TREE = [
    [1, "my-project/"],
    [1, "├── skills/"],
    [1, "├── evals/"],
    [1, "├── .github/workflows/eval.yml"],
    [1, "├── .gitignore"],
    [1, "└── README.md"],
    [2, "skills/my-skill/SKILL.md"],
    [2, "evals/my-skill/"],
    [2, "├── eval.yaml"],
    [2, "├── tasks/*.yaml"],
    [2, "└── fixtures/"],
  ];
  const scaffoldSlide = ({ h, reveal }) => {
    const el = h(
      "section",
      { class: "slide wz" },
      head(h, "Author · scaffold", "Scaffold offline, then fill in"),
      h(
        "div",
        { class: "wz-split" },
        h(
          "div",
          { class: "wz-steps" },
          h("p", { class: "wz-cmd", "data-step": "1" }, h("b", {}, "waza init"), " my-project --no-skill",
            h("small", {}, "Project layout plus a CI workflow for offline preflight on PRs.")),
          h("p", { class: "wz-cmd", "data-step": "2" }, h("b", {}, "waza new skill"), " my-skill --output-dir my-project",
            h("small", {}, "A skill and its eval suite: spec, tasks and fixtures.")),
          h("p", { class: "wz-cmd", "data-step": "3" }, h("b", {}, "Offline"),
            h("small", {}, "Scaffolding does not check model access or start an agent."))
        ),
        h("pre", { class: "wz-tree", "aria-label": "Files created by waza init and waza new skill" },
          TREE.map(([step, line]) => h("span", { "data-step": String(step) }, line)))
      ),
      foot(
        h,
        h("p", { class: "wz-src" }, "Commands and files as documented; no output is shown."),
        evs(
          h,
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "waza init",
            file: "README.md",
            first: 826,
            lines: [
              "Creates:",
              "- `skills/` — Skill definitions directory",
              "- `evals/` — Evaluation suites directory",
              "- `.github/workflows/eval.yml` — CI/CD pipeline for offline preflight on PRs",
              "- `.gitignore` — Waza-specific exclusions",
              "- `README.md` — Getting started guide for your project",
            ],
            mark: [829],
            note: "init creates the project layout and an offline preflight workflow.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L826-L831",
          }),
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "waza new skill",
            file: "README.md",
            first: 858,
            lines: [
              "*Project mode* (detects `skills/` directory):",
              "```",
              "project/",
              "├── skills/{skill-name}/SKILL.md",
              "└── evals/{skill-name}/",
              "    ├── eval.yaml                 # or files.evalFile",
              "    ├── tasks/*.yaml              # or files.taskGlob / files.taskFileSuffix",
              "    └── fixtures/",
              "```",
            ],
            mark: [861, 862],
            note: "In a project, new skill writes the skill and a matching eval suite.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L858-L866",
          }),
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "Scaffolding is offline",
            file: "README.md",
            first: 299,
            lines: [
              "Scaffolding is offline: it does not check model access or start an agent. From",
              "v0.42.3, fresh project defaults use the Copilot SDK's `auto` routing alias;",
              "eval scaffolds use the configured project default. v0.42.2 and earlier",
              "scaffolded `claude-sonnet-4.6`. `auto` requests dynamic selection, not a fixed",
            ],
            mark: [299],
            note: "Creating files never calls a model.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L299-L302",
          })
        )
      )
    );
    const body = el.querySelector(".wz-split");
    return {
      id: "scaffold",
      group: "author",
      notes:
        "What: Two commands lay out a project and a first skill with its eval suite.\nWhy: Authoring starts offline, so nothing is spent before the spec exists.\nWhen: Step through init, new skill, then the offline note.",
      reading: {
        summary: "waza init lays out a project with an offline preflight workflow, and waza new skill adds a skill with its eval spec, tasks and fixtures, without calling a model.",
        blocks: [
          { type: "code", text: "waza init my-project --no-skill\nwaza new skill my-skill --output-dir my-project" },
          { type: "code", text: TREE.map(([, line]) => line).join("\n") },
          { type: "text", text: "Scaffolding is offline: it does not check model access or start an agent." },
        ],
      },
      el,
      ...stepped(reveal, body, 3),
    };
  };

  // ---------- author: eval.yaml ----------
  // Lines from examples/code-explainer/eval.yaml at FACTS_SHA; data-lit marks the lines each step explains.
  const YAML = [
    ["1", "skill: code-explainer"],
    ["", ""],
    ["2", "config:"],
    ["2", "  trials_per_task: 3"],
    ["2", "  executor: mock"],
    ["2", "  model: auto"],
    ["", ""],
    ["3", "graders:"],
    ["3", "  - type: code"],
    ["3", "    name: has_explanation"],
    ["3", "  - type: text"],
    ["3", "    name: no_errors"],
    ["", ""],
    ["4", "tasks:"],
    ["4", '  - "tasks/*.yaml"'],
  ];
  const YAML_NOTES = [
    ["skill", "names the target whose SKILL.md is injected into the agent's context."],
    ["config", "sets trials per task, the executor and the model; mock replaces the agent."],
    ["graders", "apply to every task and score each trial independently."],
    ["tasks", "is a glob, so each task lives in its own file."],
  ];
  const evalYamlSlide = ({ h, reveal }) => {
    const el = h(
      "section",
      { class: "slide wz" },
      head(h, "Author · the spec", "eval.yaml names the target, trials and graders"),
      h(
        "div",
        { class: "wz-split" },
        h("pre", { class: "wz-code", "aria-label": "Abridged eval.yaml from the code-explainer example" },
          YAML.map(([lit, line]) => h("span", lit ? { "data-lit": lit } : {}, line || " "))),
        h("div", { class: "wz-notes" },
          YAML_NOTES.map(([k, d], i) => h("p", { "data-step": String(i + 1) }, h("b", {}, k), " ", d)))
      ),
      foot(
        h,
        h("p", { class: "wz-src" }, "Abridged from examples/code-explainer/eval.yaml; comments and metrics omitted."),
        evs(
          h,
          window.CracktroDeck.evidence({
            kind: "yaml",
            title: "Example config",
            file: "examples/code-explainer/eval.yaml",
            first: 15,
            lines: [
              "config:",
              "  # Number of times to run each task (for consistency measurement)",
              "  trials_per_task: 3",
              "  # Maximum time for skill to respond",
              "  timeout_seconds: 300",
              "  # Run tasks sequentially for deterministic results",
              "  parallel: false",
              "  # Use mock executor for fast testing (switch to copilot-sdk for real tests)",
              "  executor: mock",
            ],
            mark: [17, 23],
            note: "Trials and the executor are spec settings, not command-line habits.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/examples/code-explainer/eval.yaml?plain=1#L15-L23",
          }),
          window.CracktroDeck.evidence({
            kind: "yaml",
            title: "Example graders",
            file: "examples/code-explainer/eval.yaml",
            first: 45,
            lines: [
              "graders:",
              "  # Check that we got meaningful output",
              "  - type: code",
              "    name: has_explanation",
              "    config:",
              "      assertions:",
              '        - "len(output) > 10"',
              "",
            ],
            mark: [47, 48],
            note: "Global graders run against every task in the suite.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/examples/code-explainer/eval.yaml?plain=1#L45-L52",
          })
        )
      )
    );
    const body = el.querySelector(".wz-split");
    return {
      id: "eval-yaml",
      group: "author",
      notes:
        "What: The four parts of an eval spec, from the shipped code-explainer example.\nWhy: Everything a run does is declared here, so a review of this file is a review of the test.\nWhen: One part per step; the matching lines light up.",
      reading: {
        summary: "An eval spec names the target skill, the run configuration, the graders applied to every task and the task files.",
        blocks: [
          { type: "code", text: YAML.map(([, line]) => line).join("\n") },
          { type: "table", caption: "Parts of eval.yaml", columns: ["Key", "Role"], rows: YAML_NOTES },
        ],
      },
      el,
      ...stepped(reveal, body, 4),
    };
  };

  // ---------- run: the evaluation pipeline ----------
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
    const el = h(
      "section",
      { class: "slide wz wz-pipe" },
      head(h, "Run · the evaluation pipeline", "One run, five hand-offs"),
      h("div", {}, svg, why),
      foot(
        h,
        cmd(h, "waza run", " eval.yaml --output results.json"),
        window.CracktroDeck.evidence({
          kind: "markdown",
          title: "Fixture isolation",
          file: "README.md",
          first: 307,
          lines: [
            "### Fixture Isolation",
            "",
            "Each task uses a fresh copied workspace; original fixtures are not modified.",
            "This is not host filesystem/network sandboxing. Final-file checks cannot prove",
            "the absence of transient edits or external side effects.",
          ],
          mark: [309, 310],
          note: "The workspace stage copies fixtures per task; it is not a sandbox.",
          href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L307-L311",
        })
      )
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
      group: "run",
      notes:
        "What: One waza run moves each task through five hand-offs.\nWhy: Each stage leaves something checkable; isolation is a fresh copy, not a sandbox (see the evidence button).\nWhen: Press right four times; the token moves one stage per press.",
      reading: {
        summary: "A waza run moves each task from the eval spec into a fresh workspace, through the agent and the graders, into saved results.",
        blocks: [{ type: "table", caption: "Pipeline stages", columns: ["Stage", "What happens"], rows: STAGES.map(([t, , d]) => [t, d]) }],
      },
      el,
      stepNav: true,
      enter: dir => r.enter(dir),
      onNext: () => r.onNext(),
      onPrev: () => r.onPrev(),
      steps: () => r.steps(),
    };
  };

  // ---------- run: executors ----------
  const executorsSlide = ({ h, reveal }) => {
    const el = h(
      "section",
      { class: "slide wz" },
      head(h, "Run · executors", "Mock checks the harness, not the agent"),
      h(
        "div",
        { class: "wz-cards", style: "--cols: 3" },
        card(h, 1, "mock", "No agent model calls. Checks the harness; hooks and graders still run.",
          h("ul", { class: "wz-list" }, h("li", {}, "offline needs local-only dependencies"), h("li", {}, "not agent quality"))),
        card(h, 2, "copilot-sdk", "Runs the real agent with your Copilot credential.",
          h("ul", { class: "wz-list" }, h("li", {}, "measures agent behaviour"), h("li", {}, "used by scenario templates"))),
        card(h, 3, "Cost", "Running with the real executor may incur model charges. Start with mock; go live deliberately.", null, "warn")
      ),
      foot(
        h,
        cmd(h, "waza run", " eval.yaml --engine mock"),
        evs(
          h,
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "Mock versus real",
            file: "README.md",
            first: 906,
            lines: [
              "For a workflow with no target skill, use `waza new eval <name> --scenario`.",
              "`--template repository|cli|mcp` selects sanitized repository, installed Git CLI,",
              "or harness-only mocked MCP examples. These templates explicitly use the real",
              "`copilot-sdk` executor; setting `config.executor: mock` checks the harness only,",
              "not agent quality. Running with the real executor may incur model charges.",
            ],
            mark: [909, 910],
            note: "Mock checks the harness only; the real executor may cost money.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L906-L910",
          }),
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "--engine",
            file: "README.md",
            first: 1003,
            lines: [
              "|------|-------|-------------|",
              "| `--context-dir <dir>` | | Fixture directory (default: `./fixtures` relative to spec) |",
              "| `--engine <name>` | | Override executor: `copilot-sdk`, `mock`, or `harbor` |",
            ],
            mark: [1005],
            note: "The executor can be overridden per run.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L1003-L1005",
          })
        )
      )
    );
    const body = el.querySelector(".wz-cards");
    return {
      id: "executors",
      group: "run",
      notes:
        "What: The mock executor checks the harness; copilot-sdk runs the real agent.\nWhy: A green mock run is not evidence of agent quality, and a live run may incur model charges.\nWhen: Mock, then copilot-sdk, then the cost warning. This talk never runs a paid evaluation.",
      reading: {
        summary: "Mock replaces the agent, not hooks or graders. A whole run is offline only with local-only hooks, graders and dependencies; the real executor may incur model charges.",
        blocks: [
          {
            type: "table",
            caption: "Executors",
            columns: ["Executor", "What it proves", "Cost"],
            rows: [
              ["mock", "The spec, graders and paths work; not agent quality", "No agent model calls; hooks and graders may cost"],
              ["copilot-sdk", "How the real agent behaves on the tasks", "May incur model charges"],
            ],
          },
          { type: "code", text: "waza run eval.yaml --engine mock" },
        ],
      },
      el,
      ...stepped(reveal, body, 3, step => (step === 3 ? sound.fail() : sound.hop())),
    };
  };

  // ---------- grade: grader kinds ----------
  // The four families are this talk's grouping of the 13 documented kinds, not a waza concept.
  const FAMILIES = [
    ["Output", "What the agent said", ["text", "json_schema", "code", "prompt"]],
    ["Workspace", "What it left behind", ["file", "diff", "program"]],
    ["Behaviour", "How it got there", ["behavior", "action_sequence", "tool_calls", "tool_constraint", "skill_invocation"]],
    ["Triggering", "Whether it activated", ["trigger"]],
  ];
  const graderKindsSlide = ({ h, reveal }) => {
    const el = h(
      "section",
      { class: "slide wz" },
      head(h, "Grade · grader kinds", "13 grader kinds, four questions"),
      h("div", { class: "wz-cards" },
        FAMILIES.map(([t, q, kinds], i) => card(h, i + 1, t, q, h("ul", { class: "wz-list" }, kinds.map(k => h("li", {}, h("code", {}, k))))))),
      foot(
        h,
        h("p", { class: "wz-src" }, "Grouped for this talk; regex and keyword checks belong to text."),
        window.CracktroDeck.evidence({
          kind: "markdown",
          title: "Grader kinds",
          file: "README.md",
          first: 2999,
          lines: [
            "### Available Grader Types",
            "",
            "Waza supports 13 native grader kinds. `trigger_tests` is suite configuration,",
            "not a grader kind; regex/keyword checks belong to `text`.",
          ],
          mark: [3001, 3002],
          note: "Thirteen native kinds; trigger tests are configuration, not a grader.",
          href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L2999-L3002",
        })
      )
    );
    const body = el.querySelector(".wz-cards");
    return {
      id: "grader-kinds",
      group: "grade",
      notes:
        "What: The 13 native grader kinds, grouped by the question each answers.\nWhy: Good evals mix families: output alone misses what the agent did to the workspace or how it got there.\nWhen: One family per step. The grouping is ours; the kinds are from the README.",
      reading: {
        summary: "waza has 13 native grader kinds that check the output, the workspace, the agent's behaviour and whether a skill triggered.",
        blocks: [{ type: "table", caption: "Grader kinds by the question they answer", columns: ["Family", "Question", "Kinds"], rows: FAMILIES.map(([t, q, k]) => [t, q, k.join(", ")]) }],
      },
      el,
      ...stepped(reveal, body, 4),
    };
  };

  // ---------- grade: one trial, three graders ----------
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
    const el = h(
      "section",
      { class: "slide wz wz-g" },
      head(h, "Grade · one trial, three graders", "A 0.90 score can still fail"),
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
      foot(
        h,
        illustrative(h),
        window.CracktroDeck.evidence({
          kind: "markdown",
          title: "Weighted scoring",
          file: "site/src/content/docs/guides/graders.mdx",
          first: 1473,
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
          mark: [1473, 1479, 1480],
          note: "Weights move the composite score; only every grader passing makes the task pass.",
          href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/site/src/content/docs/guides/graders.mdx?plain=1#L1473-L1480",
        })
      )
    );
    const body = el.querySelector(".wz-grade");
    const r = stepped(reveal, body, 5, step => {
      if (step <= GRADERS.length) sound[GRADERS[step - 1][4] ? "pass" : "fail"]();
      else if (step === 5) sound.fail();
    });
    return {
      id: "grader",
      group: "grade",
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

  // ---------- compare: evidence and comparison ----------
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
    const el = h(
      "section",
      { class: "slide wz" },
      head(h, "Compare · evidence", "Compare runs, not impressions"),
      h(
        "div",
        { class: "wz-cmp" },
        chart,
        h("div", { class: "wz-key" },
          h("p", {}, h("i", { class: "sw", style: "background:#6e7681" }), "baseline.json"),
          h("p", {}, h("i", { class: "sw", style: "background:#79c0ff" }), "candidate.json"),
          h("p", {}, h("i", { class: "sw", style: "border:3px dashed #ffa657" }), "no score recorded"),
          h("p", { class: "wz-src" }, "A missing score is not a zero: it stays visible as unavailable."),
          h("p", {},
            window.CracktroDeck.evidence({
              kind: "markdown",
              title: "waza compare",
              file: "README.md",
              first: 1132,
              lines: [
                "### `waza compare <file1> <file2> [files...]`",
                "",
                "Compare results from multiple evaluation runs side by side — per-task score deltas, pass rate differences, and aggregate statistics.",
              ],
              mark: [1134],
              note: "Comparison reads saved results files, task by task.",
              href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L1132-L1134",
            }),
            " ",
            window.CracktroDeck.evidence({
              kind: "markdown",
              title: "Missing scores",
              file: "README.md",
              first: 1763,
              lines: [
                "Refreshes update mounted evidence after same-ID regrading and preserve cached",
                "results on failure. Missing/null weighted scores are unavailable, not zero.",
                "Singleton suites keep the candidate picker; closed streams require manual reconnect.",
              ],
              mark: [1764],
              note: "The dashboard shows a missing score as unavailable rather than counting it as zero.",
              href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L1763-L1765",
            })))
      ),
      foot(h, cmd(h, "waza compare", " baseline.json candidate.json"), illustrative(h))
    );
    const body = el.querySelector(".wz-cmp");
    const r = stepped(reveal, body, 4, step => (step === 4 ? sound.fail() : sound.hop()));
    return {
      id: "evidence",
      group: "compare",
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

  // ---------- compare: baseline mode ----------
  const baselineSlide = ({ h, s, reveal }) => {
    const box = (x, y, w, t, sub) =>
      s("g", { class: "box" },
        s("rect", { x, y, width: w, height: 120, rx: 20 }),
        s("text", { x: x + w / 2, y: y + 58, "text-anchor": "middle" }, t),
        s("text", { class: "s", x: x + w / 2, y: y + 92, "text-anchor": "middle" }, sub));
    const svg = h(
      "svg",
      {
        viewBox: "0 0 1640 460",
        role: "img",
        "aria-label": "Each task runs twice: once without the skill as the baseline and once with the skill. The two results meet in an improvement score.",
      },
      box(40, 170, 300, "task", "same prompt"),
      s("g", { class: "lane l1" },
        s("path", { class: "path base p1", pathLength: 1, d: "M340 210C440 210 440 70 560 70H600" }),
        box(600, 10, 400, "without skill", "baseline run")),
      s("g", { class: "lane l2" },
        s("path", { class: "path p2", pathLength: 1, d: "M340 250C440 250 440 390 560 390H600" }),
        box(600, 330, 400, "with skill", "normal run")),
      s("g", { class: "lane l3" },
        s("path", { class: "path p3", pathLength: 1, d: "M1000 70C1120 70 1120 230 1240 230" }),
        s("path", { class: "path p3", pathLength: 1, d: "M1000 390C1120 390 1120 230 1240 230" }),
        box(1240, 170, 380, "improvement", "per-task score"))
    );
    const el = h(
      "section",
      { class: "slide wz wz-lanes" },
      head(h, "Compare · baseline", "Does the skill help? Run it both ways"),
      h("div", {}, svg),
      foot(
        h,
        cmd(h, "waza run", " eval.yaml --baseline"),
        window.CracktroDeck.evidence({
          kind: "markdown",
          title: "--baseline",
          file: "README.md",
          first: 1018,
          lines: [
            "| `--cache-dir <dir>` | | Cache directory (default: `.waza-cache`) |",
            "| `--reporter <spec>` | | Output reporters: `json` (default), `junit:<path>` (repeatable) |",
            "| `--baseline` | | A/B testing mode — runs each task twice (without skill = baseline, with skill = normal) and computes improvement scores |",
          ],
          mark: [1020],
          note: "Baseline mode runs every task with and without the skill.",
          href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L1018-L1020",
        })
      )
    );
    return {
      id: "baseline",
      group: "compare",
      notes:
        "What: Baseline mode runs each task without the skill and with it, then scores the improvement.\nWhy: It answers whether the skill helps at all, not just whether the agent passes.\nWhen: Baseline lane, skill lane, then the improvement. Baseline doubles the runs, so mind live cost.",
      reading: {
        summary: "Baseline mode runs each task without and with the skill and computes an improvement score, showing whether the skill helps.",
        blocks: [
          {
            type: "table",
            caption: "Baseline mode",
            columns: ["Run", "Skill", "Role"],
            rows: [
              ["baseline", "without", "reference"],
              ["normal", "with", "candidate"],
            ],
          },
          { type: "code", text: "waza run eval.yaml --baseline" },
        ],
      },
      el,
      ...stepped(reveal, el, 3),
    };
  };

  // ---------- compare: dashboard ----------
  const dashboardSlide = ({ h, reveal }) => {
    const el = h(
      "section",
      { class: "slide wz" },
      head(h, "Compare · dashboard", "The dashboard reads saved results"),
      h(
        "div",
        { class: "wz-shot" },
        h("img", {
          src: "assets/dashboard-compare.png",
          width: 1280,
          height: 1050,
          alt: "The waza dashboard Compare view showing two runs side by side with per-task score differences, rendered from documentation fixture data.",
        }),
        h(
          "div",
          { class: "wz-notes" },
          h("p", { "data-step": "1" }, h("b", {}, "waza serve"), " scans a results directory for .json result files."),
          h("p", { "data-step": "2" }, h("b", {}, "Compare"), " shows two runs side by side, task by task."),
          h("p", { "data-step": "3" }, h("b", {}, "Fixture data."), " This screenshot comes from the documentation fixtures, not a measured run.")
        )
      ),
      foot(
        h,
        cmd(h, "waza serve", " --results-dir ./results"),
        illustrative(h),
        evs(
          h,
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "waza serve",
            file: "README.md",
            first: 1683,
            lines: [
              "### `waza serve`",
              "",
              "Start the waza dashboard server to visualize evaluation results. The HTTP server opens in your browser automatically and scans the specified directory for `.json` result files.",
            ],
            mark: [1685],
            note: "The dashboard reads result files; it does not run evaluations.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L1683-L1685",
          }),
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "serve flags",
            file: "README.md",
            first: 1703,
            lines: [
              "| Flag | Default | Description |",
              "|------|---------|-------------|",
              "| `--port <port>` | `3000` | HTTP server port |",
              "| `--no-browser` | `false` | Don't auto-open the browser |",
              "| `--lab` | `false` | Open the experimental real-results dashboard; keep the classic dashboard at `/#/` |",
              "| `--results-dir <dir>` | `.` | Directory to scan for result files |",
            ],
            mark: [1708],
            note: "Point the dashboard at the directory holding your results.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L1703-L1708",
          })
        )
      )
    );
    return {
      id: "dashboard",
      group: "compare",
      notes:
        "What: The dashboard's Compare view over saved results.\nWhy: Reviewers can inspect runs task by task without rerunning anything.\nWhen: Name the command, the view, then say plainly that this screenshot uses documentation fixture data.",
      reading: {
        summary: "waza serve opens a dashboard over saved result files, including a Compare view of two runs task by task.",
        blocks: [
          { type: "code", text: "waza serve --results-dir ./results" },
          { type: "text", text: "The screenshot on this slide is rendered from documentation fixture data, not a measured run." },
        ],
      },
      el,
      ...stepped(reveal, el.querySelector(".wz-notes"), 3),
    };
  };

  // ---------- ci: waza check ----------
  const CHECKS = [
    ["Compliance", "Frontmatter adherence score"],
    ["Token budget", "SKILL.md within the configured limit"],
    ["Evaluation suite", "An eval.yaml is present"],
    ["Spec compliance", "Fields, naming and compatibility per agentskills.io"],
    ["Advisory", "Quality and maintainability signals"],
  ];
  const checkSlide = ({ h, reveal }) => {
    const el = h(
      "section",
      { class: "slide wz" },
      head(h, "CI gates · check", "waza check: five readiness checks"),
      h("div", { class: "wz-cards", style: "--cols: 5" }, CHECKS.map(([t, d], i) => card(h, i + 1, t, d))),
      foot(
        h,
        cmd(h, "waza check", " skills/my-skill"),
        window.CracktroDeck.evidence({
          kind: "markdown",
          title: "waza check",
          file: "README.md",
          first: 1460,
          lines: [
            "Check if a skill is ready for submission with a comprehensive readiness report.",
            "",
            "Performs five types of checks:",
            "1. **Compliance scoring** — Validates frontmatter adherence (Low/Medium/Medium-High/High)",
            "2. **Token budget** — Checks if SKILL.md is within token limits (configurable in `.waza.yaml` `tokens.limits`)",
            "3. **Evaluation suite** — Checks for the presence of eval.yaml",
            "4. **Spec compliance** — Validates the skill against the agentskills.io spec (frontmatter structure, required fields, naming rules, directory match, description length, compatibility, license, and version)",
            "5. **Advisory checks** — Detects quality and maintainability issues (reference module count, complexity classification, negative delta risk patterns, procedural content, and over-specificity)",
          ],
          mark: [1462],
          note: "Readiness is five static checks, with next steps in plain language.",
          href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L1460-L1467",
        })
      )
    );
    return {
      id: "check",
      group: "ci",
      notes:
        "What: waza check runs five static readiness checks on a skill.\nWhy: It catches spec, budget and missing-eval problems before anyone runs an agent.\nWhen: One check per step.",
      reading: {
        summary: "waza check reports whether a skill is ready: compliance, token budget, an eval suite, spec compliance and advisory checks.",
        blocks: [{ type: "table", caption: "Readiness checks", columns: ["Check", "What it looks at"], rows: CHECKS }],
      },
      el,
      ...stepped(reveal, el.querySelector(".wz-cards"), 5),
    };
  };

  // ---------- ci: preflight ----------
  const preflightSlide = ({ h, reveal }) => {
    const el = h(
      "section",
      { class: "slide wz" },
      head(h, "CI gates · preflight", "Preflight checks setup without running it"),
      h(
        "div",
        { class: "wz-cards", style: "--cols: 3" },
        card(h, 1, "Checks", "Static inspection of the eval setup.",
          h("ul", { class: "wz-list" }, h("li", {}, "schemas and task IDs"), h("li", {}, "resources and instructions"), h("li", {}, "grader configuration"), h("li", {}, "executor capabilities"))),
        card(h, 2, "Never", "No execution of any kind.",
          h("ul", { class: "wz-list no" }, h("li", {}, "no engine or graders"), h("li", {}, "no subprocesses or servers"), h("li", {}, "no network or services"))),
        card(h, 3, "--strict", "Invalid setup exits 1. Unresolved prerequisites warn and exit 0, or exit 1 with --strict.", null, "warn")
      ),
      foot(
        h,
        cmd(h, "waza preflight", " eval.yaml --strict"),
        evs(
          h,
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "What preflight checks",
            file: "README.md",
            first: 706,
            lines: [
              "Checks schemas, discovered task IDs, local resources/instructions, grader",
              "configuration and locks/cache, mock matchers, descriptive requirement references,",
              "and static executor capabilities. It does not initialize an engine, execute",
              "graders/hooks, launch subprocesses or mock/live servers, fetch dependencies, or",
              "contact services (including update checks). Credentials and external resulting",
              "state remain unresolved.",
            ],
            mark: [708, 709, 710],
            note: "Preflight is static: it never starts an engine, a grader or a service.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L706-L711",
          }),
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "Strict exit policy",
            file: "README.md",
            first: 761,
            lines: [
              "`verified` means a static check, **not a satisfied requirement or proven",
              "enforcement**. Invalid configuration exits 1; unresolved/unsupported prerequisites",
              "warn and exit 0 unless `--strict` selects exit 1. Existing `run`, `grade`, `check`,",
            ],
            mark: [762, 763],
            note: "--strict turns unresolved prerequisites into a failing exit.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L761-L763",
          })
        )
      )
    );
    return {
      id: "preflight",
      group: "ci",
      notes:
        "What: Preflight checks an eval's setup offline and agent-free.\nWhy: It is the cheap gate before a paid run, and the generated CI workflow runs it on pull requests.\nWhen: What it checks, what it never does, then the strict exit policy. 'Verified' means statically checked, not proven.",
      reading: {
        summary: "waza preflight statically checks an eval's setup without running an engine, graders, subprocesses or services; --strict fails on unresolved prerequisites.",
        blocks: [
          {
            type: "table",
            caption: "Preflight exit policy",
            columns: ["Finding", "Default", "With --strict"],
            rows: [
              ["Invalid configuration", "exit 1", "exit 1"],
              ["Unresolved or unsupported prerequisite", "warn, exit 0", "exit 1"],
            ],
          },
          { type: "code", text: "waza preflight eval.yaml --strict" },
        ],
      },
      el,
      ...stepped(reveal, el.querySelector(".wz-cards"), 3, step => (step === 3 ? sound.fail() : sound.hop())),
    };
  };

  // ---------- ci: spec verify ----------
  // Illustrative mapping: the requirement IDs follow the documented format; the texts and task names are examples.
  const REQS = [
    ["req-use-001", "explain code", "explain-python-recursion", 1],
    ["req-use-002", "explain a SQL join", "explain-sql-join", 2],
    ["req-dont-001", "don't write new code", null, 3],
  ];
  const specVerifySlide = ({ h, s, reveal }) => {
    const svg = h(
      "svg",
      {
        viewBox: "0 0 1640 470",
        role: "img",
        "aria-label": "Illustrative mapping: req-use-001 and req-use-002 each link to a task; req-dont-001 has no matching task and is flagged as uncovered.",
      },
      REQS.map(([id, text, task, k], i) => {
        const y = 20 + i * 150;
        return s("g", {},
          s("g", { class: `req${task ? "" : " uncovered"}` },
            s("rect", { x: 20, y, width: 560, height: 120, rx: 18 }),
            s("text", { x: 50, y: y + 54 }, id),
            s("text", { class: "s", x: 50, y: y + 90 }, text)),
          task
            ? [
                s("path", { class: `link k${k}`, pathLength: 1, d: `M580 ${y + 60}H1020` }),
                s("g", { class: "task" },
                  s("rect", { x: 1020, y, width: 600, height: 120, rx: 18 }),
                  s("text", { x: 1050, y: y + 54 }, task),
                  s("text", { class: "s", x: 1050, y: y + 90 }, "task covers it")),
              ]
            : s("g", { class: "gap" },
                s("rect", { x: 1020, y, width: 600, height: 120, rx: 18 }),
                s("text", { x: 1050, y: y + 72 }, "✕ uncovered: no task"))
        );
      })
    );
    const el = h(
      "section",
      { class: "slide wz wz-map" },
      head(h, "CI gates · spec verify", "Every promise in SKILL.md needs a task"),
      h("div", {}, svg),
      foot(
        h,
        cmd(h, "waza spec verify", " skills/my-skill evals/my-skill/eval.yaml --fail --format github-actions"),
        illustrative(h),
        evs(
          h,
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "waza spec verify",
            file: "README.md",
            first: 1318,
            lines: [
              "### `waza spec verify [skill-path] [eval.yaml]`",
              "",
              "Verify that an eval suite exercises the promises made in `SKILL.md`. The command deterministically parses the description, `USE FOR` triggers, `DO NOT USE FOR` triggers, and parameter blocks into requirement IDs such as `req-use-001` and `req-dont-001`, then maps each requirement to matching task IDs.",
            ],
            mark: [1320],
            note: "Requirements are parsed from SKILL.md and mapped to task IDs deterministically.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L1318-L1320",
          }),
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "--fail",
            file: "README.md",
            first: 1326,
            lines: [
              "| `--format <fmt>` | Output format: `human`, `json`, or `github-actions` |",
              "| `--warn` | Report uncovered requirements and exit 0 (default); set false to suppress GitHub Actions warning annotations |",
              "| `--fail` | Exit 1 when uncovered requirements are greater than or equal to `--threshold` |",
            ],
            mark: [1328],
            note: "With --fail, uncovered requirements fail the check.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L1326-L1328",
          })
        )
      )
    );
    return {
      id: "spec-verify",
      group: "ci",
      notes:
        "What: spec verify maps each promise in SKILL.md to the tasks that exercise it.\nWhy: An uncovered promise is untested behaviour; with --fail it blocks the change.\nWhen: Two covered requirements, then the uncovered one. The requirement texts and task names are illustrative.",
      reading: {
        summary: "waza spec verify parses the promises in SKILL.md into requirement IDs and maps each to tasks; uncovered requirements can fail CI.",
        blocks: [
          {
            type: "table",
            caption: "Illustrative requirement coverage",
            columns: ["Requirement", "Promise", "Covering task"],
            rows: REQS.map(([id, text, task]) => [id, text, task || "uncovered"]),
          },
          { type: "code", text: "waza spec verify skills/my-skill evals/my-skill/eval.yaml --fail --format github-actions" },
        ],
      },
      el,
      ...stepped(reveal, el, 3, step => (step === 3 ? sound.fail() : sound.hop())),
    };
  };

  // ---------- ci: exit codes ----------
  const EXITS = [
    ["0", "Success", "All tests passed", false],
    ["1", "Test failure", "One or more tests failed validation", true],
    ["2", "Configuration or runtime error", "Invalid spec, missing files, or operational execution/grader error", true],
  ];
  const ciGateSlide = ({ h, reveal }) => {
    const el = h(
      "section",
      { class: "slide wz" },
      head(h, "CI gates · gate", "Exit codes make a run a CI gate"),
      h("div", { class: "wz-exit" },
        EXITS.map(([code, name, d, bad], i) =>
          h("div", { class: `wz-row${bad ? " fail" : ""}`, "data-step": String(i + 1) },
            h("span", { class: "code" }, code), h("span", { class: "k" }, name), h("span", { class: "c" }, d)))),
      foot(
        h,
        cmd(h, "waza run", " eval.yaml --reporter junit:results.xml"),
        window.CracktroDeck.evidence({
          kind: "markdown",
          title: "Exit codes",
          file: "README.md",
          first: 1087,
          lines: [
            "The `run` command uses exit codes to enable CI/CD integration:",
            "",
            "| Exit Code | Condition | Description |",
            "|-----------|-----------|-------------|",
            "| `0` | Success | All tests passed |",
            "| `1` | Test failure | One or more tests failed validation |",
            "| `2` | Configuration or runtime error | Invalid spec, missing files, or operational execution/grader error |",
          ],
          mark: [1091, 1092, 1093],
          note: "A failing test and a broken setup exit differently.",
          href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L1087-L1093",
        })
      )
    );
    return {
      id: "ci-gate",
      group: "ci",
      notes:
        "What: waza run exits 0, 1 or 2.\nWhy: CI can tell a failing test from a broken setup, and JUnit output lands in the usual test views.\nWhen: One exit code per step.",
      reading: {
        summary: "waza run exits 0 when all tests pass, 1 when a test fails and 2 for configuration or runtime errors, so CI can gate on it.",
        blocks: [
          { type: "table", caption: "waza run exit codes", columns: ["Exit code", "Condition", "Description"], rows: EXITS.map(([c, n, d]) => [c, n, d]) },
          { type: "code", text: "waza run eval.yaml --reporter junit:results.xml" },
        ],
      },
      el,
      ...stepped(reveal, el.querySelector(".wz-exit"), 3, step => (step === 1 ? sound.pass() : sound.fail())),
    };
  };

  // ---------- release: v0.42.5 ----------
  const CASES = [
    ["compatibility omitted", "✓ pass", false],
    ['compatibility: "Requires git"', "✓ pass", false],
    ['compatibility: ""', "! warning", true],
    ["null, mapping, sequence, number or boolean", "! warning", true],
  ];
  const releaseSlide = ({ h, reveal }) => {
    const el = h(
      "section",
      { class: "slide wz" },
      head(h, "Release · v0.42.5", "waza check now validates compatibility", "A patch release: the optional compatibility field must be a string of 1-500 Unicode code points."),
      h(
        "div",
        { class: "wz-rel" },
        h("div", { class: "wz-cases" },
          CASES.map(([value, verdict, warned], i) =>
            h("div", { class: `wz-row${warned ? " warned" : ""}`, "data-step": String(i + 1) },
              h("span", { class: "k" }, value),
              h("span", { class: `v ${warned ? "fail" : "pass"}` }, verdict)))),
        h("div", { class: "wz-notes" },
          h("p", { "data-step": "4" }, h("b", {}, "Advisory."), " A warning marks the skill not readiness-compliant; the command still exits successfully."),
          h("p", { "data-step": "5" }, h("b", {}, "Nothing else moved."), " No schema version, telemetry counter, usage-accounting contract or web behavior changed."))
      ),
      foot(
        h,
        h("p", { class: "wz-src" }, "CHANGELOG [0.42.5] at the facts commit · tag v0.42.5"),
        evs(
          h,
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "CHANGELOG 0.42.5",
            file: "CHANGELOG.md",
            first: 28,
            lines: [
              "### Fixed",
              "",
              "- `waza check` now validates the optional skill `compatibility` field against",
              "  the Agent Skills specification: when present, it must be a string containing",
              "  1-500 decoded, untrimmed Unicode code points. Invalid values produce the",
              "  existing advisory warning and readiness behavior rather than a command exit",
              "  failure (#1252).",
            ],
            mark: [30, 31, 32],
            note: "The release's one fix, in its own words.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/CHANGELOG.md?plain=1#L28-L34",
          }),
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "Which values warn",
            file: "README.md",
            first: 1469,
            lines: [
              "The optional [`compatibility` field](https://agentskills.io/specification#compatibility-field)",
              "must be a YAML string containing 1-500 decoded, untrimmed Unicode code points.",
              "Omitting the field passes; an empty string, `null`, or a mapping, sequence, number,",
              "or boolean produces an advisory spec warning. The check command still exits",
              "successfully for that warning, but the affected skill is not readiness-compliant.",
            ],
            mark: [1471, 1472, 1473],
            note: "Omitted passes; empty or non-string values warn without failing the command.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L1469-L1473",
          }),
          window.CracktroDeck.evidence({
            kind: "markdown",
            title: "No contract changes",
            file: "CHANGELOG.md",
            first: 36,
            lines: [
              "### Compatibility",
              "",
              "- No schema version, telemetry counter, usage-accounting contract or web",
              "  behavior changed.",
            ],
            mark: [38, 39],
            note: "The patch changes no schema, telemetry, usage or web contract.",
            href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/CHANGELOG.md?plain=1#L36-L39",
          })
        )
      )
    );
    return {
      id: "release-0-42-5",
      group: "release",
      notes:
        "What: v0.42.5, a patch release: waza check validates the optional compatibility field.\nWhy: Malformed metadata now surfaces as an advisory warning instead of passing silently, and no contract changed.\nWhen: Two passing values, two warning cases, the advisory rule, then what did not change. 'Requires git' is an example value.",
      reading: {
        summary: "In v0.42.5, waza check validates the optional compatibility field: a 1-500 code point string passes, and empty or non-string values give an advisory warning.",
        blocks: [
          { type: "table", caption: "compatibility values and waza check results", columns: ["Value", "Result"], rows: CASES.map(([v, r]) => [v, r.replace(/^[✓!] /, "")]) },
          { type: "text", text: "A warning does not fail the command, but the skill is not readiness-compliant. No schema version, telemetry counter, usage-accounting contract or web behavior changed." },
        ],
      },
      el,
      ...stepped(reveal, el.querySelector(".wz-rel"), 5, step => (step === 3 || step === 4 ? sound.fail() : sound.hop())),
    };
  };

  // ---------- finale ----------
  const START = [
    ["waza init", " my-project --no-skill && cd my-project", "Lay out the project, then enter it."],
    ["waza new skill", " my-skill", "Write the suite; set config.executor: mock in evals/my-skill/eval.yaml."],
    ["waza run", " evals/my-skill/eval.yaml --engine mock", "Check the harness; keep hooks, graders and dependencies local-only."],
    ["waza preflight", " evals/my-skill/eval.yaml --strict", "Gate the setup before any paid run."],
  ];
  const getStartedSlide = ({ h, reveal }) => {
    const el = h(
      "section",
      { class: "slide wz" },
      head(h, "Get started", "Start offline, then go live deliberately"),
      h(
        "div",
        { class: "wz-steps" },
        START.map(([verb, rest, d], i) => h("p", { class: "wz-cmd", "data-step": String(i + 1) }, h("b", {}, verb), rest, h("small", {}, d)))
      ),
      foot(
        h,
        h("p", { class: "wz-src" }, "Docs: microsoft.github.io/waza"),
        window.CracktroDeck.evidence({
          kind: "markdown",
          title: "Learning path",
          file: "README.md",
          first: 13,
          lines: [
            "**Choose your path:** [Concepts and learning order](site/src/content/docs/concepts.mdx)",
            "→ [offline harness Quick Start](site/src/content/docs/quick-start.mdx)",
            "→ [authenticated workflow evaluation](site/src/content/docs/getting-started.mdx)",
            "→ [CI regression gates](site/src/content/docs/guides/ci-cd.mdx).",
            "Mock success checks the harness, not agent quality or live service safety.",
          ],
          mark: [14, 17],
          note: "Mock success checks the harness; offline runs require local-only hooks, graders and dependencies.",
          href: "https://github.com/microsoft/waza/blob/4a671c675db6a047a36e34450cc59e44e6756899/README.md?plain=1#L13-L17",
        })
      )
    );
    return {
      id: "get-started",
      group: "finale",
      notes:
        "What: Four commands from an empty folder to a gated eval.\nWhy: The mock agent makes no model calls. A whole run is offline only with local-only hooks, graders and dependencies.\nWhen: One command per step, then point to the docs.",
      reading: {
        summary: "Start with offline scaffolding, a mock run and strict preflight, then move to live agent runs deliberately.",
        blocks: [
          { type: "code", text: START.slice(0, 2).map(([verb, rest]) => verb + rest).join("\n") },
          { type: "text", text: "Before running either check, set config.executor: mock in evals/my-skill/eval.yaml. The --engine mock flag affects only that run; it does not change the saved executor used by strict preflight." },
          { type: "text", text: "The mocked agent makes no model calls, but hooks and graders still execute. A whole run is offline only when its hooks, graders and dependencies are local-only." },
          { type: "code", text: START.slice(2).map(([verb, rest]) => verb + rest).join("\n") },
        ],
      },
      el,
      ...stepped(reveal, el.querySelector(".wz-steps"), 4),
    };
  };

  window.CracktroDeck.create({
    width: 1920,
    height: 1080,
    scheme: "dark",
    css,
    themes: THEMES,
    bands: BANDS,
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
    slides: services => [
      titleSlide(services),
      oneChatSlide(services),
      targetsSlide(services),
      scaffoldSlide(services),
      evalYamlSlide(services),
      pipelineSlide(services),
      executorsSlide(services),
      graderKindsSlide(services),
      graderSlide(services),
      evidenceSlide(services),
      baselineSlide(services),
      dashboardSlide(services),
      checkSlide(services),
      preflightSlide(services),
      specVerifySlide(services),
      ciGateSlide(services),
      releaseSlide(services),
      getStartedSlide(services),
    ],
  });
})();
