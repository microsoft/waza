from pptx import Presentation
from pptx.util import Inches, Pt
from pptx.dml.color import RGBColor
from pptx.enum.shapes import MSO_SHAPE
from pptx.enum.text import PP_ALIGN, MSO_ANCHOR
import os
import zipfile

WAZA_VERSION = "v0.43.0"

BLUE = RGBColor(0x00, 0x70, 0xC0)
NAVY = RGBColor(0x0E, 0x28, 0x41)
GRAY = RGBColor(0x40, 0x40, 0x40)
LIGHT = RGBColor(0xD5, 0xE8, 0xF0)
AMBER_BG = RGBColor(0xFF, 0xF8, 0xE1)
AMBER = RGBColor(0xF9, 0xA8, 0x25)
WHITE = RGBColor(0xFF, 0xFF, 0xFF)
CODE_BG = RGBColor(0xF2, 0xF2, 0xF2)
GREEN = RGBColor(0x2E, 0x7D, 0x32)

prs = Presentation()
prs.slide_width = Inches(13.333)
prs.slide_height = Inches(7.5)
BLANK = prs.slide_layouts[6]
W = prs.slide_width


def text(slide, x, y, w, h, s, size=20, color=GRAY, bold=False, align=PP_ALIGN.LEFT, font="Calibri"):
    tb = slide.shapes.add_textbox(x, y, w, h)
    tf = tb.text_frame
    tf.word_wrap = True
    lines = s if isinstance(s, list) else [s]
    for i, line in enumerate(lines):
        p = tf.paragraphs[0] if i == 0 else tf.add_paragraph()
        r = p.add_run()
        r.text = line
        r.font.size = Pt(size)
        r.font.color.rgb = color
        r.font.bold = bold
        r.font.name = font
        p.alignment = align
        p.space_after = Pt(8)
    return tb


def box(slide, x, y, w, h, s, fill=LIGHT, color=NAVY, size=18, bold=False, shape=MSO_SHAPE.ROUNDED_RECTANGLE, line=None):
    sh = slide.shapes.add_shape(shape, x, y, w, h)
    sh.fill.solid()
    sh.fill.fore_color.rgb = fill
    if line:
        sh.line.color.rgb = line
        sh.line.width = Pt(2)
    else:
        sh.line.fill.background()
    sh.shadow.inherit = False
    tf = sh.text_frame
    tf.word_wrap = True
    tf.vertical_anchor = MSO_ANCHOR.MIDDLE
    for m in ("margin_left", "margin_right"):
        setattr(tf, m, Inches(0.1))
    lines = s if isinstance(s, list) else [s]
    for i, line_s in enumerate(lines):
        p = tf.paragraphs[0] if i == 0 else tf.add_paragraph()
        p.alignment = PP_ALIGN.CENTER
        r = p.add_run()
        r.text = line_s
        r.font.size = Pt(size if i == 0 else size - 4)
        r.font.bold = bold if i == 0 else False
        r.font.color.rgb = color
        r.font.name = "Calibri"
    return sh


def arrow(slide, x, y, w=Inches(0.5), h=Inches(0.4), down=False):
    sh = slide.shapes.add_shape(MSO_SHAPE.DOWN_ARROW if down else MSO_SHAPE.RIGHT_ARROW, x, y, w, h)
    sh.fill.solid()
    sh.fill.fore_color.rgb = BLUE
    sh.line.fill.background()
    sh.shadow.inherit = False
    return sh


def code(slide, x, y, w, lines, size=16):
    h = Inches(0.42 * len(lines) + 0.3)
    sh = slide.shapes.add_shape(MSO_SHAPE.RECTANGLE, x, y, w, h)
    sh.fill.solid()
    sh.fill.fore_color.rgb = CODE_BG
    sh.line.color.rgb = RGBColor(0xD9, 0xD9, 0xD9)
    sh.shadow.inherit = False
    tf = sh.text_frame
    tf.word_wrap = True
    tf.vertical_anchor = MSO_ANCHOR.MIDDLE
    tf.margin_left = Inches(0.2)
    for i, line_s in enumerate(lines):
        p = tf.paragraphs[0] if i == 0 else tf.add_paragraph()
        p.alignment = PP_ALIGN.LEFT
        r = p.add_run()
        r.text = line_s
        r.font.size = Pt(size)
        r.font.name = "Consolas"
        r.font.color.rgb = GREEN if line_s.startswith("#") else NAVY
    return sh


def callout(slide, x, y, w, h, s, size=16):
    sh = slide.shapes.add_shape(MSO_SHAPE.RECTANGLE, x, y, w, h)
    sh.fill.solid()
    sh.fill.fore_color.rgb = AMBER_BG
    sh.line.fill.background()
    sh.shadow.inherit = False
    bar = slide.shapes.add_shape(MSO_SHAPE.RECTANGLE, x, y, Inches(0.12), h)
    bar.fill.solid()
    bar.fill.fore_color.rgb = AMBER
    bar.line.fill.background()
    tf = sh.text_frame
    tf.word_wrap = True
    tf.vertical_anchor = MSO_ANCHOR.MIDDLE
    tf.margin_left = Inches(0.3)
    r = tf.paragraphs[0].add_run()
    r.text = s
    r.font.size = Pt(size)
    r.font.color.rgb = GRAY
    r.font.name = "Calibri"
    return sh


counter = {"n": 0}


def slide(title, notes, section=None):
    s = prs.slides.add_slide(BLANK)
    counter["n"] += 1
    bar = s.shapes.add_shape(MSO_SHAPE.RECTANGLE, 0, 0, W, Inches(0.12))
    bar.fill.solid()
    bar.fill.fore_color.rgb = BLUE
    bar.line.fill.background()
    text(s, Inches(0.6), Inches(0.35), Inches(11.5), Inches(0.9), title, size=34, color=BLUE, bold=True)
    if section:
        text(s, Inches(9.3), Inches(6.95), Inches(3.5), Inches(0.4), section, size=11, color=GRAY, align=PP_ALIGN.RIGHT)
    text(s, Inches(0.6), Inches(6.95), Inches(1.5), Inches(0.4), str(counter["n"]), size=11, color=GRAY)
    s.notes_slide.notes_text_frame.text = notes
    return s


def bullets(s, items, x=Inches(0.8), y=Inches(1.5), w=Inches(11.5), size=24):
    return text(s, x, y, w, Inches(5), ["\u2022  " + i for i in items], size=size)


L, T = Inches(0.8), Inches(1.5)

# 1 Title
s = prs.slides.add_slide(BLANK)
counter["n"] += 1
bg = s.shapes.add_shape(MSO_SHAPE.RECTANGLE, 0, 0, W, prs.slide_height)
bg.fill.solid(); bg.fill.fore_color.rgb = NAVY; bg.line.fill.background()
text(s, Inches(0.9), Inches(2.2), Inches(11.5), Inches(1.4), "Waza, explained simply", size=54, color=WHITE, bold=True)
text(s, Inches(0.9), Inches(3.5), Inches(11.5), Inches(1), "A friendly tour for people who are brand new", size=28, color=LIGHT)
text(s, Inches(0.9), Inches(5.6), Inches(11.5), Inches(0.6),
     f"Matches Waza {WAZA_VERSION} — check yours with: waza --version", size=16, color=LIGHT)
s.notes_slide.notes_text_frame.text = (
    "Welcome. This deck explains Waza as if you were in fifth grade: plain words, one idea per slide, "
    f"and everyday comparisons. Every command here matches Waza {WAZA_VERSION}. "
    "If 'waza --version' shows a different version, compare the commands with that version's CHANGELOG entry. "
    "If a word is new, it is explained the first time it shows up, "
    "and there is a glossary at the end.")

# 2 What is Waza
s = slide("What is Waza?", (
    "Waza is a command-line tool (a program you type commands into) for testing AI helpers. "
    "Think of an AI helper as a student. Waza is the teacher who hands out a test, the referee who "
    "watches how the student plays, and the report card that shows the score. It works with skills, "
    "custom agents, prompts and whole agent workflows. The name 'waza' is the program you run: every "
    "command starts with the word waza."), "The project")
box(s, Inches(0.8), Inches(1.6), Inches(3.7), Inches(2.4), ["Teacher", "gives the AI a test"], size=28, bold=True)
box(s, Inches(4.8), Inches(1.6), Inches(3.7), Inches(2.4), ["Referee", "watches what the AI does"], size=28, bold=True)
box(s, Inches(8.8), Inches(1.6), Inches(3.7), Inches(2.4), ["Report card", "shows how well it did"], size=28, bold=True)
text(s, L, Inches(4.5), Inches(11.7), Inches(1.5),
     "Waza is a tool you type commands into. It tests AI helpers and tells you how well they did.", size=26, color=NAVY)

# 3 Why
s = slide("Why does Waza exist?", (
    "AI helpers can be taught new tricks called skills. But AI can give a different answer on a repeated try, and a "
    "small edit to a skill can quietly make it worse. Without tests, you only find out when a real person "
    "has a bad experience. Waza lets you practice first, like a practice test before the real test. "
    "You can run the same tests again after every change and see if the score went up or down. "
    "This is called regression testing: checking that something that used to work still works."), "The project")
bullets(s, [
    "AI helpers learn new tricks (skills)",
    "A small change can quietly make a trick worse",
    "Waza is a practice test you can repeat any time",
    "Same test before and after a change = you can see if it got better or worse",
], size=28)

# 4 Big picture
s = slide("The big picture", (
    "Here is the whole story in one picture. First you have something to test: a skill or a custom agent. "
    "Second, you write an eval: a list of test questions, called tasks. Third, Waza runs the AI on each task. "
    "Fourth, graders (the judges) check the AI's work and give scores. Fifth, Waza saves the results to a file "
    "and you can look at them in a web dashboard or use them in CI, which is a robot that runs your tests "
    "every time code changes."), "The project")
labels = [["1. Skill", "the AI's trick"], ["2. Eval", "the test"], ["3. Run", "AI tries it"],
          ["4. Graders", "the judges"], ["5. Results", "report card"]]
x = Inches(0.5)
for i, lb in enumerate(labels):
    box(s, x, Inches(2.3), Inches(2.0), Inches(1.8), lb, size=22, bold=True)
    if i < len(labels) - 1:
        arrow(s, x + Inches(2.05), Inches(3.0))
    x += Inches(2.6)
box(s, Inches(3.1), Inches(4.9), Inches(3.2), Inches(1.1), ["Dashboard", "waza serve"], fill=AMBER_BG, size=20, bold=True)
box(s, Inches(7.0), Inches(4.9), Inches(3.2), Inches(1.1), ["CI robot", "waza gate"], fill=AMBER_BG, size=20, bold=True)
text(s, L, Inches(6.2), Inches(11), Inches(0.6), "Look at the report card in a browser, or let a robot check it on every change.", size=18)

# 5 Key words 1
s = slide("Key words, part 1: who are we testing?", (
    "An agent is an AI helper that can do things, not just talk: read files, run commands, call tools. "
    "A skill is a set of instructions that teaches an agent a new trick. It lives in a file called SKILL.md. "
    "A custom agent is an agent with its own personality and rules, written in a file ending in .agent.md. "
    "For copilot-sdk runs, use config.agent_directories in the eval to tell Copilot where to find extra "
    "agent files. A task can inherit that list, replace it with its own agent_directories, or clear it "
    "with []. Relative paths start at the eval YAML folder. A scenario tests a whole workflow without SKILL.md."), "Key words")
rows = [("Agent", "An AI helper that can do things (read files, run tools)"),
        ("Skill", "Instructions that teach an agent a new trick (SKILL.md)"),
        ("Custom agent", "An agent with its own rules (.agent.md file)"),
        ("Scenario", "A test of a whole workflow, no SKILL.md needed")]
y = Inches(1.6)
for k, v in rows:
    box(s, L, y, Inches(3), Inches(1.0), k, size=24, bold=True)
    text(s, Inches(4.1), y + Inches(0.2), Inches(8.5), Inches(0.8), v, size=24)
    y += Inches(1.25)

# 6 Key words 2
s = slide("Key words, part 2: the test", (
    "An eval is the whole test, written in a file usually named eval.yaml. YAML is just a simple text format "
    "for settings. A task is one question on the test. A fixture is a practice file the AI gets to work on, "
    "like a worksheet. Waza copies fixtures into a fresh folder for every task, so the originals never change. "
    "A trial is one try. If you set three trials, the AI answers the same question three times, because repeated "
    "answers may differ."), "Key words")
rows = [("Eval", "The whole test (eval.yaml)"),
        ("Task", "One question on the test"),
        ("Fixture", "A practice file the AI works on, like a worksheet"),
        ("Trial", "One try. More tries = a fairer score")]
y = Inches(1.6)
for k, v in rows:
    box(s, L, y, Inches(3), Inches(1.0), k, size=24, bold=True)
    text(s, Inches(4.1), y + Inches(0.2), Inches(8.5), Inches(0.8), v, size=24)
    y += Inches(1.25)

# 7 Key words 3
s = slide("Key words, part 3: scoring", (
    "A grader is a judge that checks one thing, like 'did the answer mention recursion?' Waza has 13 kinds. "
    "The executor is the engine that runs the AI. 'mock' is a pretend engine: it does not call a real AI, "
    "so it is fast and free, but it only proves your test setup works. 'copilot-sdk' runs the real GitHub "
    "Copilot agent. Results are saved in a JSON file (a common data file format), often called results.json."), "Key words")
rows = [("Grader", "A judge that checks one thing"),
        ("Executor", "The engine: mock (pretend) or copilot-sdk (real AI)"),
        ("Results", "The saved report card (a .json file)"),
        ("Model", "Which AI brain to use, e.g. a Claude or GPT model")]
y = Inches(1.6)
for k, v in rows:
    box(s, L, y, Inches(3), Inches(1.0), k, size=24, bold=True)
    text(s, Inches(4.1), y + Inches(0.2), Inches(8.5), Inches(0.8), v, size=24)
    y += Inches(1.25)

# 8 Tour map
s = slide("The feature tour: 10 stops", (
    "Waza has grown a lot, so we will visit it in groups. Each stop has: what it does, why you would care, "
    "and a tiny example command. You do not need all of these on day one. Stops 1 to 5 are the everyday "
    "basics. Stops 6 to 10 are for sharing, trust and advanced setups."), "Feature tour")
stops = ["1 Install", "2 Start a project", "3 Is my skill ready?", "4 Run tests", "5 Graders",
         "6 Pretend helpers", "7 Safety checks", "8 See results", "9 CI & comparing", "10 Share & advanced"]
for i, st in enumerate(stops):
    r, c = divmod(i, 5)
    box(s, Inches(0.6 + c * 2.5), Inches(1.8 + r * 2.2), Inches(2.3), Inches(1.7), st,
        fill=LIGHT if r == 0 else AMBER_BG, size=22, bold=True)
text(s, L, Inches(6.2), Inches(11), Inches(0.6), "Blue = everyday basics.  Yellow = when you're ready for more.", size=18)

# 9 Install
s = slide("Stop 1: Install Waza", (
    "Pick one way. On Mac, Linux or Git Bash use the install.sh script. On Windows PowerShell use install.ps1. "
    "Both download a published Waza release and check it is not damaged (a checksum check). "
    "Waza also comes as an extension for the Azure Developer CLI (azd), so you can type 'azd waza'. "
    "The extension has its own version number, so check 'azd waza --version'. "
    "The 'waza update' command installs an offered update. Waza tells you when an update is available; "
    "turn that off with --no-update-check."), "Feature tour")
code(s, L, T, Inches(11.7), [
    "# Mac / Linux / Git Bash",
    "curl -fsSL https://raw.githubusercontent.com/microsoft/waza/main/install.sh | bash",
    "# Windows PowerShell",
    "irm https://raw.githubusercontent.com/microsoft/waza/main/install.ps1 | iex",
    "# As an azd extension",
    "azd ext install microsoft.azd.waza",
    "# Install an offered update",
    "waza update",
], size=16)

# 10 Start a project
s = slide("Stop 2: Start a project", (
    "'waza init' makes a project folder with two rooms: skills/ for the AI's tricks and evals/ for the tests. "
    "'waza new skill' creates a skill and a starter test. 'waza new eval' writes a starter test from an "
    "existing SKILL.md. Use --scenario to test a workflow without any skill, with templates for a repository, "
    "a CLI or an MCP server. 'waza new task from-prompt' records a prompt and turns it into a task file. "
    "('generate' is another name for 'new'.)"), "Feature tour")
bullets(s, ["Make the folders", "Make a skill + starter test", "Make a test from a SKILL.md",
            "Test a workflow without a skill"], y=T, w=Inches(5), size=22)
code(s, Inches(5.8), T, Inches(7), [
    "waza init my-project --no-skill",
    "waza new skill my-skill",
    "waza new eval my-skill",
    "waza new eval my-flow --scenario --template cli",
    'waza new task from-prompt "..." tasks/t1.yaml',
], size=16)

# 11 Readiness
s = slide("Stop 3: Is my skill ready?", (
    "Before testing, you can check the skill itself, like proofreading homework. "
    "'waza check' says if a skill is ready to submit. Add --strict to fail if any checked skill breaks the "
    "Agent Skills rules; Waza still reports on all the checked skills. 'waza dev' helps improve the skill's description "
    "(its frontmatter, the short header at the top of SKILL.md) step by step. 'waza quality' asks an AI judge "
    "to rate the writing. 'waza tokens' counts tokens: small word pieces AI reads. Fewer tokens means cheaper "
    "and faster. 'waza suggest' proposes test files (experimental). 'waza spec verify' and 'waza coverage' "
    "show which parts of the skill have tests."), "Feature tour")
rows = [("waza check my-skill --strict", "Fail if the skill breaks the rules"),
        ("waza dev my-skill", "Coach me to improve it"),
        ("waza quality skills/my-skill", "AI judge rates the writing"),
        ("waza tokens count", "How long is it for the AI?"),
        ("waza suggest skills/my-skill", "Suggest some tests"),
        ("waza coverage", "Which skills have tests?")]
y = T
for k, v in rows:
    code(s, L, y, Inches(6.3), [k], size=16)
    text(s, Inches(7.4), y + Inches(0.12), Inches(5.5), Inches(0.6), v, size=22)
    y += Inches(0.85)

# 12 Run
s = slide("Stop 4a: Run the test", (
    "'waza run' gives the test to the AI and grades it. You can point it at a skill name or an eval.yaml file. "
    "With executor: mock it is a quick, free rehearsal. With copilot-sdk it uses a real AI, which needs you to "
    "sign in and may cost usage. Run 'waza models' after signing in to list the model IDs that account can use, "
    "then pick one from that list. No particular model ID is guaranteed. --model can be repeated to compare "
    "the listed models. --trials sets how many tries. "
    "--parallel runs tasks at the same time. --cache reuses earlier answers when nothing changed. "
    "--output saves the report card. --interpret prints a plain-language summary. Cached task progress shows "
    "the saved pass or fail. 'waza run --discover --strict' fails if any discovered skill has no eval. This "
    "is different from 'waza check --strict', which checks the skill itself. In a hand-written eval, set "
    "config.trials_per_task and config.timeout_seconds; both are required."), "Feature tour")
code(s, L, T, Inches(11.7), [
    "waza run my-skill",
    "waza run evals/my-skill/eval.yaml --output results.json",
    "waza models",
    "waza run eval.yaml --model <available-model-id>",
    "waza run eval.yaml --trials 3 --parallel --cache",
    "waza run --discover --strict",
], size=17)
callout(s, L, Inches(4.6), Inches(11.7), Inches(1.0),
        "Mock = dress rehearsal. It proves your test works, not that the AI is good.", size=20)

# 12b Reliability
s = slide("Stop 4b: What do more tries tell us?", (
    "Look for Any-pass: in the console after a repeated-trial run. Pass@k asks whether at least one of "
    "k tries passes. Pass^k asks whether all k tries pass. These are estimates from the recorded trials, "
    "not guarantees about the next run. The dashboard's Recorded reliability card and Lab inspector show "
    "both where they are available. Older results without pass@k show Not assessed for that metric. "
    "The --baseline option pairs the same task and trial with and without the skill and shows changes in "
    "quality and comparable measures like time or tokens. Measurements that are missing are unavailable, "
    "not zero. None of these new summaries changes the pass/fail verdict."), "Feature tour")
box(s, L, T, Inches(5.6), Inches(1.6), ["Pass@k: any pass", "Did at least one of k tries pass?"], size=24, bold=True)
box(s, Inches(6.9), T, Inches(5.6), Inches(1.6), ["Pass^k: all pass", "Did all k tries pass?"], size=24, bold=True)
code(s, L, Inches(3.5), Inches(11.7), ["waza run eval.yaml --trials 3 --baseline"], size=18)
callout(s, L, Inches(4.7), Inches(11.7), Inches(1.0),
        "Compare the same tries with and without the skill. Does it help?", size=20)

# 13 Graders
s = slide("Stop 5: Graders are the judges", (
    "Each grader checks one kind of thing. text looks for words or patterns. file checks that a file exists "
    "and has the right content. diff compares files with a saved good copy. code runs a small Python or "
    "JavaScript check. program runs any program and uses its exit code. behavior checks limits like time and "
    "tokens. tool_calls, tool_constraint and action_sequence check which tools the AI used and in what order. "
    "skill_invocation checks which skills were called. trigger checks the skill wakes up for the right prompts. "
    "json_schema checks structured output. prompt uses another AI as a judge with a rubric (a scoring guide), "
    "with built-ins like groundedness and helpfulness. 'waza grade' re-grades saved results without rerunning "
    "the agent, but an AI judge can still make model calls. An evidence judge can use "
    "evidence_context.truncate_tool_results: true to shorten large tool results to fit the evidence bundle. "
    "The saved bundle marks where a result was cut short. Leave it off if the judge needs the full result."), "Feature tour")
groups = [("Words", "text"), ("Files", "file, diff"), ("Code checks", "code, program"),
          ("Behavior", "behavior"), ("Tools used", "tool_calls, tool_constraint, action_sequence"),
          ("Skills used", "skill_invocation, trigger"), ("Shape of answer", "json_schema"),
          ("AI judge", "prompt (rubrics)")]
for i, (k, v) in enumerate(groups):
    r, c = divmod(i, 4)
    box(s, Inches(0.6 + c * 3.1), Inches(1.6 + r * 2.0), Inches(2.9), Inches(1.7), [k, v], size=22, bold=True)
text(s, L, Inches(5.8), Inches(11.7), Inches(0.9),
     "Re-grade saved results without rerunning the agent:  waza grade eval.yaml --results results.json", size=18)

# 14 Mocks
s = slide("Stop 6: Pretend helpers (mocks)", (
    "Sometimes the AI needs to talk to other services, like GitHub or Azure. In tests you do not want the real "
    "thing: it could cost money or change real data. A mock is a stand-in, like a crash-test dummy. "
    "mcp_mocks pretend to be MCP servers (MCP is a standard way for AI to use tools). command_mocks pretend to be "
    "command-line programs like az, gh or kubectl. A responder is an AI that plays the user and answers the "
    "agent's follow-up questions. Native question callbacks give scripted answers when the agent asks a question. "
    "Mocks prove your test handles answers correctly, not that the real service works."), "Feature tour")
items = [("mcp_mocks", "Pretend tool servers"), ("command_mocks", "Pretend az, gh, kubectl"),
         ("responder", "An AI that plays the user"), ("user_input_responses", "Scripted answers to questions")]
for i, (k, v) in enumerate(items):
    box(s, Inches(0.6 + i * 3.1), Inches(1.8), Inches(2.9), Inches(2.0), [k, v], size=22, bold=True)
callout(s, L, Inches(4.4), Inches(11.7), Inches(1.0),
        "Like a crash-test dummy: safe, repeatable, and nothing real gets hurt.", size=20)

# 15 Safety
s = slide("Stop 7: Safety checks", (
    "'waza preflight' looks over your test before anything runs, like checking your backpack before school. "
    "It never starts an AI. 'waza adversarial' runs built-in 'trick question' packs, like prompt injection "
    "(sneaky instructions hidden in input), to see how a skill copes. Its model resolution is provider-aware: "
    "--model, then the project defaults.model, then hosted Copilot's auto; an unconfigured custom provider stays "
    "model-unset. Fixture isolation means each task gets a "
    "fresh copy of the practice files. 'waza isolation preflight' checks what kind of sandbox your computer can "
    "really promise. If your usual temp folder is not writable, choose a parent with --workspace-root "
    "or WAZA_WORKSPACE_ROOT for run (including trigger suites), adversarial, or optimize run. "
    "Custom roots are not supported by run with --engine harbor or --runner-compat. "
    "'waza run eval.yaml --snapshot snapshots' saves snapshots for offline replay. Replay --bisect compares the "
    "ordered tool names and arguments, not every part of the two snapshots. Preflight shows "
    "Executor: unavailable if it cannot determine which engine would run the test."), "Feature tour")
rows = [("waza preflight eval.yaml", "Check the test before running"),
        ("waza adversarial --skill my-skill", "Try trick questions"),
        ("waza isolation preflight", "What sandbox can I promise?"),
        ("waza replay snapshot.json", "Re-check a saved run offline"),
        ("waza run eval.yaml --workspace-root scratch", "Choose where task folders go")]
y = T
for k, v in rows:
    code(s, L, y, Inches(6.5), [k], size=16)
    text(s, Inches(7.6), y + Inches(0.12), Inches(5.3), Inches(0.6), v, size=22)
    y += Inches(0.92)

# 16 Results
s = slide("Stop 8: See the results", (
    "'waza serve' starts a dashboard at localhost:3000 and opens your browser. Reload to see new results "
    "from the same folder without restarting the ordinary dashboard. If a rescan fails, Waza logs a "
    "warning and keeps showing the last results it could read. Compare Runs matches tasks by ID so "
    "two tasks with the same name can still be compared separately. "
    "--lab opens the experimental Lab view with real results, including a conversation viewer and a "
    "trajectory (step-by-step) view. 'waza results list' shows saved runs and 'waza results compare' compares two. "
    "'waza session list' and 'waza session view' show detailed session logs when you ran with --session-log. "
    "Results can also be stored in Azure cloud storage if configured in .waza.yaml."), "Feature tour")
code(s, L, T, Inches(6.2), [
    "waza serve",
    "waza serve --lab",
    "waza results list",
    "waza results compare <run-id-1> <run-id-2>",
    "waza session list",
], size=18)
box(s, Inches(7.4), T, Inches(5.2), Inches(3.4), ["Dashboard", "Your report cards as charts in the browser", "http://localhost:3000"],
    fill=AMBER_BG, size=28, bold=True)
callout(s, L, Inches(5.3), Inches(11.7), Inches(0.8),
        "Reload the ordinary dashboard to see newly saved runs.", size=20)

# 17 Comparing & CI
s = slide("Stop 9: Compare and protect (CI)", (
    "CI stands for continuous integration: a robot that runs your tests every time someone changes code. "
    "'waza gate' compares results with a saved baseline. A task that used to pass can slip even when the "
    "overall score stays the same. --on-task-regression and --on-incomparable each take allow, warn, or fail. "
    "Task regressions are reported by default without failing the gate; settings such as a different model "
    "or trial count warn by default. --require-complete rejects operational errors, incomplete candidate "
    "runs, or missing trial coverage separately from quality. 'waza compare' puts result files side by side. "
    "'waza run --reporter junit:results.xml' saves a test suite for each finished eval and model outcome. "
    "Upgrading changes JUnit testcase names once, so CI may start fresh test history. "
    "'waza run eval.yaml --format github-comment' prints a pull request summary."), "Feature tour")
code(s, L, T, Inches(11.7), [
    "waza gate --baseline baseline.json --current results.json --require-complete",
    "waza compare old.json new.json",
    "waza run eval.yaml --reporter junit:results.xml",
], size=16)
callout(s, L, Inches(4.2), Inches(11.7), Inches(1.0),
        "A task can stop passing even when the overall score stays the same.", size=20)

# 18 Sharing
s = slide("Stop 10a: Share and reuse", (
    "A registry is a shared shelf of ready-made graders and test pieces. In v0.43.0, 'waza registry search' "
    "only shows built-in placeholder entries that are not published yet, so it is a preview of the idea. "
    "'waza registry add' puts a reference in your eval. 'waza get' downloads remote grader references and pins them in "
    "waza.lock so everyone uses the same version. Harbor is an optional, container-based test runner for "
    "single-turn tasks. 'waza export harbor' packs an eval, 'waza run eval.yaml --engine harbor' automates a Harbor job "
    "and imports its results, and 'waza results import harbor' brings a saved Harbor job back into Waza. Harbor "
    "needs its own CLI, a sandbox such as Docker, agent credentials when required, and a separate static Linux "
    "Waza verifier from the same revision as the host CLI. Build it as waza-linux with CGO_ENABLED=0, GOOS=linux, "
    "a supported GOARCH, and -tags copilot_no_inprocess; see the Harbor integration guide for shell-specific steps. "
    "Use this verifier on Linux too unless the host CLI is already static. Missing Harbor evidence is unsupported, "
    "not an invented pass. 'waza migrate' checks an old file against the supported schema and reports whether "
    "it needs a migration."), "Feature tour")
rows = [("waza registry search <query>", "Preview: placeholder entries"),
        ("waza registry add <ref>", "Add one to your test"),
        ("waza get", "Download and pin (waza.lock)"),
        ("waza export harbor eval.yaml --out <dataset> --verifier-binary waza-linux", "Pack; separate static Linux verifier"),
        ("waza run eval.yaml --engine harbor --verifier-binary waza-linux", "Run; verifier matches host revision"),
        ("waza results import harbor <job> --dataset <dataset>", "Import Harbor job evidence"),
        ("waza migrate <file>", "Check the schema and migrate when supported")]
y = T
for k, v in rows:
    code(s, L, y, Inches(6.8), [k], size=14)
    text(s, Inches(7.8), y + Inches(0.12), Inches(4.8), Inches(0.6), v, size=20)
    y += Inches(0.72)

# 19 Trust judges
s = slide("Stop 10b: Can we trust the judges?", (
    "Judges can make mistakes too. 'waza assure' tests the graders themselves with answer keys only the "
    "evaluator can see, completely offline. You must pass those answer keys with --references, a JSON file "
    "of reference labels. Calibrating an AI judge ('waza assure calibrate') can cost money, so "
    "it only runs when you add --accept-paid-calls. An important rule in Waza: if evidence is missing, the "
    "answer is 'unknown', never zero and never a pass. A mock pass is not a real-world pass."), "Feature tour")
bullets(s, [
    "waza assure eval.yaml --references refs.json  \u2192  tests the judges",
    "Paid AI calls only when you say so (--accept-paid-calls)",
    "Missing evidence = \u201cunknown\u201d, not zero, not pass",
    "Mock pass \u2260 real-world pass",
], size=26)

# 20 Advanced runner
s = slide("Stop 10c: Advanced, for big teams", (
    "You can skip this on day one. 'waza runner' is a strict contract for running exactly one piece of work "
    "(a work unit) and getting one clear answer, so other systems can run Waza safely. Its subcommands include "
    "capabilities, negotiate, validate, run, submit, lineage, checkpoint (save and resume), provenance (signed "
    "proof of what ran), telemetry, inventory and budgets. 'waza artifact' publishes results that can never be "
    "changed, and 'waza aggregate' combines them. 'waza optimize' (preview) lets an outside optimizer try to "
    "improve a skill. Think of it like a shipping system: every box is labeled, sealed and tracked."), "Feature tour")
items = [("waza runner", "Run one sealed box of work"), ("waza artifact", "Publish results that can't change"),
         ("waza aggregate", "Combine many results"), ("waza optimize", "Auto-improve (preview)")]
for i, (k, v) in enumerate(items):
    box(s, Inches(0.6 + i * 3.1), Inches(1.8), Inches(2.9), Inches(2.0), [k, v], size=22, bold=True)
callout(s, L, Inches(4.4), Inches(11.7), Inches(1.0),
        "Like a shipping system: every box is labeled, sealed and tracked.", size=20)

# 21 Talking to other tools
s = slide("Waza talks to other tools", (
    "Waza can be driven by other programs, not just by you typing. When you run 'waza serve' in a terminal it "
    "also starts an MCP server on standard input and output, so an AI assistant can call Waza tools such as "
    "waza_eval_list, waza_eval_run, waza_run_status and waza_skill_check. 'waza serve --tcp :9000' starts a "
    "JSON-RPC server for editors and IDEs (JSON-RPC is a simple way for programs to send commands to each "
    "other); it listens only on your own computer unless you add --tcp-allow-remote. And the azd extension "
    "lets Azure Developer CLI users type 'azd waza'."), "How it fits")
box(s, Inches(5.0), Inches(2.6), Inches(3.3), Inches(1.6), "Waza", fill=BLUE, color=WHITE, size=36, bold=True)
box(s, Inches(0.6), Inches(1.6), Inches(3.4), Inches(1.4), ["AI assistant", "via MCP tools"], size=22, bold=True)
box(s, Inches(0.6), Inches(3.9), Inches(3.4), Inches(1.4), ["You", "typing waza ..."], size=22, bold=True)
box(s, Inches(9.3), Inches(1.6), Inches(3.4), Inches(1.4), ["Editor / IDE", "JSON-RPC --tcp"], size=22, bold=True)
box(s, Inches(9.3), Inches(3.9), Inches(3.4), Inches(1.4), ["azd", "azd waza ..."], size=22, bold=True)
arrow(s, Inches(4.2), Inches(3.2)); s.shapes[-1]; la = arrow(s, Inches(8.5), Inches(3.2)); la.rotation = 180

# 22 Telemetry
s = slide("Privacy and telemetry", (
    "Telemetry means the tool sends a small, allowlisted bundle of usage information from released builds so "
    "the team can see which features are used. CI is never collected. For model use, Waza records presence "
    "only from a live Copilot SDK assistant-usage event. The model category is an approved public ID, other for "
    "an unrecognized or custom ID, or unknown when no ID is available; the role is actor, judge, responder, "
    "or other. Raw custom IDs, prompts, model outputs, source code, command values, paths and raw tool "
    "arguments or results are not sent. 'waza telemetry status' says whether collection is on and why. "
    "Some known failures report a short error code rather than error text. Unsent events can be kept in "
    "a small local queue for up to seven days and retried only by a run allowed to collect. "
    "'waza telemetry disable' clears the queue and install ID and persists the opt-out; 'waza telemetry enable' removes "
    "only that persistent choice, so other opt-outs still win. --no-telemetry turns collection off for one "
    "command. Separately, 'waza run --otel-exporter' can send your own OpenTelemetry traces; prompts and tool "
    "content remain hidden unless you explicitly add --otel-include-payloads. In v0.43.0, update existing "
    "trace queries to use waza.prompt, waza.completion, waza.tool.arguments, waza.tool.result, and "
    "gen_ai.usage.cache_read.input_tokens. Find turns by the waza.turn span name, not "
    "gen_ai.operation.name=chat. See microsoft.github.io/waza/guides/otel/ for the migration table."), "Feature tour")
code(s, L, T, Inches(11.7), [
    "waza telemetry status",
    "waza telemetry disable   # persistently opt out",
    "waza telemetry enable    # remove only that persistent opt-out",
    "waza run eval.yaml --no-telemetry",
], size=18)
callout(s, L, Inches(4.0), Inches(11.7), Inches(1.2),
        "Observed model category: approved public ID / other / unknown, with an actor, judge, responder or other role. "
        "Product model telemetry never sends prompts, model output or raw tool content.", size=18)

# 23 How it fits together
s = slide("How all the pieces fit together", (
    "Here is the everyday loop. You write or change a skill. You check it is ready. You write or update the eval. "
    "Preflight checks the test. Run executes it and graders score it. You look at results on the dashboard. "
    "In CI, gate protects the main branch. Then you improve the skill and go around again. "
    "Every trip around the loop makes the skill a little better, and the tests make sure it never quietly slips back."), "How it fits")
loop = [("Write skill", "new / dev"), ("Check it", "check / tokens"), ("Write test", "new eval"),
        ("Pre-check", "preflight"), ("Run + grade", "run"), ("Look", "serve"), ("Protect", "gate")]
for i, (k, v) in enumerate(loop):
    box(s, Inches(0.35 + i * 1.85), Inches(2.4), Inches(1.6), Inches(1.7), [k, v], size=18, bold=True)
    if i < len(loop) - 1:
        arrow(s, Inches(0.35 + i * 1.85 + 1.6), Inches(3.05), w=Inches(0.25), h=Inches(0.35))
box(s, Inches(2.5), Inches(4.7), Inches(8.3), Inches(1.0), "\u21BA  Improve the skill and go around again", fill=AMBER_BG, size=24, bold=True)

# 24 First 10 minutes
s = slide("Your first 10 minutes", (
    "Try this on your own computer. 1) Install Waza. 2) Make a project without the interactive prompt. "
    "3) Make a skill. 4) Open evals/my-skill/eval.yaml and set config.executor to mock, so nothing costs money. "
    "5) Run it. 6) Check the skill. 7) Open the dashboard. When it all works, switch the executor to copilot-sdk "
    "for a real AI run; that needs you to be signed in and may use paid model usage."), "Getting started")
code(s, L, T, Inches(11.7), [
    "# 1-2  Install, then make a project",
    "waza init my-project --no-skill",
    "cd my-project",
    "# 3  Make a skill (then set config.executor: mock in its eval.yaml)",
    "waza new skill my-skill",
    "# 4-6  Rehearse, check, and look",
    "waza run my-skill",
    "waza check my-skill",
    "waza serve",
], size=17)

# 25 Golden rules
s = slide("Five golden rules", (
    "These rules come straight from how Waza is designed. One: start with mock to test your test, then use a "
    "real model. Two: a mock pass is not proof the AI is good. Three: missing evidence means unknown, not zero. "
    "Four: original fixture files are never changed, each task gets a fresh copy, but that is not a full "
    "security sandbox. Five: paid AI calls happen only when you clearly ask for them."), "Getting started")
rules = ["Rehearse with mock first, then go real",
         "A mock pass is not a quality pass",
         "Missing evidence = unknown, never zero",
         "Each task gets a fresh copy of its files",
         "Paid AI calls only when you ask"]
for i, r_ in enumerate(rules):
    box(s, L, Inches(1.5 + i * 1.0), Inches(0.8), Inches(0.8), str(i + 1), fill=BLUE, color=WHITE, size=26, bold=True,
        shape=MSO_SHAPE.OVAL)
    text(s, Inches(1.9), Inches(1.6 + i * 1.0), Inches(10.5), Inches(0.7), r_, size=26, color=NAVY)

# 26 Help
s = slide("When a command fails", (
    "Many failures now tell you where the problem is and give one short hint. A setup problem can be a "
    "misspelled option or an invalid .waza.yaml. Fix an invalid config instead of expecting Waza to use "
    "defaults. An outside service such as GitHub Copilot can also fail. Some failures may be Waza bugs. "
    "A test that runs and fails its checks is different from a broken command. For scripts, "
    "WAZA_ERROR_FORMAT=json asks for a JSON error on standard error with a code, fault, hint and exit code. "
    "The exit codes have not changed for the new error format. Find the code and suggested action at "
    "microsoft.github.io/waza/reference/errors/."), "Getting started")
for i, (label, detail) in enumerate([
    ("Your setup", "Check the command or settings"),
    ("Outside service", "Check the service Waza names"),
    ("Possible Waza bug", "Look up the hint or report it"),
]):
    box(s, Inches(0.8 + i * 4.0), Inches(1.8), Inches(3.7), Inches(2.1),
        [label, detail], size=24, bold=True)
callout(s, L, Inches(4.7), Inches(11.7), Inches(1.0),
        "Read the hint first. A broken command is not a failing test.", size=20)

s = slide("Where to get help", (
    "The documentation site is microsoft.github.io/waza. It has a concepts page, a quick start, guides and a full "
    "CLI reference, plus llms.txt and llms-full.txt for AI agents. In the repository, "
    "docs/GETTING-STARTED.md is a complete walkthrough and docs/GRADERS.md explains every judge. The examples/ "
    "folder has ready-to-read samples such as code-explainer, scenarios, custom-agent and ci. Every command "
    "explains itself with --help. Questions and bugs go to GitHub issues on microsoft/waza."), "Getting started")
rows = [("Docs site", "microsoft.github.io/waza"),
        ("AI agents", "microsoft.github.io/waza/llms.txt"),
        ("Walkthrough", "docs/GETTING-STARTED.md"),
        ("All judges", "docs/GRADERS.md"),
        ("Real samples", "examples/ (code-explainer, scenarios, ci ...)"),
        ("Any command", "waza <command> --help"),
        ("Questions", "github.com/microsoft/waza/issues")]
y = T
for k, v in rows:
    box(s, L, y, Inches(3), Inches(0.7), k, size=20, bold=True)
    text(s, Inches(4.1), y + Inches(0.08), Inches(8.5), Inches(0.6), v, size=22)
    y += Inches(0.72)

# 27 Recap
s = slide("Recap: Waza in one slide", (
    "If you remember one thing: Waza is a practice test and report card for AI helpers. You write tasks, Waza runs "
    "the AI, graders score the work, and you look at the results or let CI guard them. Start with mock, read the "
    "dashboard, and grow into the advanced features when you need them."), "Recap")
box(s, Inches(1.5), Inches(1.7), Inches(10.3), Inches(1.4),
    "Waza = a practice test + referee + report card for AI helpers", fill=BLUE, color=WHITE, size=30, bold=True)
bullets(s, ["Write tasks (eval.yaml)  \u2192  waza run  \u2192  graders score it",
            "See it: waza serve      Guard it: waza gate",
            "Start with mock, then go real",
            "Advanced stuff (runner, assure, artifact) can wait"], y=Inches(3.5), size=26)


# 28-29 Glossary
def glossary(title, entries, notes):
    s = slide(title, notes, "Glossary")
    half = (len(entries) + 1) // 2
    for col, chunk in enumerate((entries[:half], entries[half:])):
        y = Inches(1.4)
        for k, v in chunk:
            text(s, Inches(0.6 + col * 6.3), y, Inches(1.9), Inches(0.6), k, size=17, color=BLUE, bold=True)
            text(s, Inches(2.5 + col * 6.3), y, Inches(4.2), Inches(0.7), v, size=16)
            y += Inches(0.68)


glossary("Glossary (A to G)", [
    ("Agent", "AI helper that can take actions"),
    ("azd", "Azure Developer CLI; Waza is an extension"),
    ("Baseline", "An earlier result used for comparison"),
    ("CI", "Robot that runs tests on every change"),
    ("CLI", "A program you use by typing commands"),
    ("Custom agent", "Agent defined in a .agent.md file"),
    ("Dashboard", "Web page showing results (waza serve)"),
    ("Eval", "The whole test, usually eval.yaml"),
    ("Executor", "Engine that runs the AI: mock or copilot-sdk"),
    ("Fixture", "Practice file copied fresh for each task"),
    ("Frontmatter", "Short header at the top of SKILL.md"),
    ("Gate", "CI check for regressions or incomplete runs"),
], "Quick definitions for words used in this deck, A to G (Gate).")

glossary("Glossary (G to Z)", [
    ("Grader", "A judge that checks one thing"),
    ("JSON / YAML", "Simple text formats for data and settings"),
    ("MCP", "Standard way for AI to use tools"),
    ("Mock", "A pretend stand-in, like a crash-test dummy"),
    ("Model", "The AI brain, e.g. a GPT or Claude model"),
    ("Preflight", "Checking a test before it runs"),
    ("Registry", "Shared shelf of reusable graders"),
    ("Responder", "An AI that plays the user"),
    ("Rubric", "Scoring guide for an AI judge"),
    ("Skill", "Instructions that teach an agent a trick"),
    ("Task", "One question on the test"),
    ("Token", "A small word piece that AI reads"),
    ("Trial", "One try at a task"),
], "Quick definitions for words used in this deck, G to Z.")


def canonicalize(path):
    """Rewrite the zip with fixed metadata, so the same generator always yields the same bytes."""
    with zipfile.ZipFile(path) as source:
        entries = [(info.filename, source.read(info)) for info in source.infolist()]
    with zipfile.ZipFile(path, "w") as target:
        for name, data in entries:
            if not name.isascii():
                raise ValueError(f"non-ASCII part name {name!r}")
            info = zipfile.ZipInfo(name, date_time=(1980, 1, 1, 0, 0, 0))
            info.compress_type = zipfile.ZIP_STORED
            info.create_system = 3
            info.external_attr = 0o100644 << 16
            info.internal_attr = 0
            target.writestr(info, data)


out = os.path.join(os.path.dirname(os.path.abspath(__file__)), "waza-explained-simply.pptx")
prs.save(out)
canonicalize(out)
print(out, len(prs.slides))
