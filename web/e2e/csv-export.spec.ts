import { readFile } from "node:fs/promises";
import { test, expect, type Page } from "@playwright/test";
import { toCSV } from "../src/lib/export";
import { RUNS, RUN_DETAIL } from "./fixtures/mock-data";
import { mockAllAPIs } from "./helpers/api-mock";
import { parseCSV } from "./helpers/csv";

async function downloadCSV(page: Page) {
  const downloadEvent = page.waitForEvent("download");
  await page.getByRole("button", { name: "Export CSV" }).click();
  const download = await downloadEvent;
  return {
    filename: download.suggestedFilename(),
    rows: parseCSV(await readFile(await download.path(), "utf8")),
  };
}

test("runs CSV keeps exact durations and pass-rate fractions", async ({ page }) => {
  await mockAllAPIs(page);
  await page.route(/\/api\/runs(\?|$)/, (route) =>
    route.fulfill({ json: [
      { ...RUNS[0], passCount: 1, taskCount: 3, duration: 0.027 },
      { ...RUNS[1], duration: 23.491 },
      { ...RUNS[2], passCount: 0, taskCount: 0, duration: 0 },
    ] }),
  );
  await page.goto("/");
  const firstRow = page.getByRole("row").filter({ hasText: "code-explainer" });
  await expect(firstRow.getByText("33%", { exact: true })).toBeVisible();
  await expect(firstRow.getByText("<1s", { exact: true })).toBeVisible();

  const { filename, rows: [header, ...rows] } = await downloadCSV(page);
  expect(filename).toBe("waza-runs.csv");
  expect(header).toEqual([
    "ID", "Spec", "Model", "Outcome", "Pass Count", "Task Count", "Pass Rate",
    "Tokens", "AI Credits", "Duration (s)", "Timestamp",
  ]);
  expect(rows).toHaveLength(3);
  expect(Object.fromEntries(rows.map((row) => [row[0], [row[6], row[9]]]))).toEqual({
    "run-001": ["0.3333333333333333", "0.027"],
    "run-002": ["0.4", "23.491"],
    "run-003": ["0", "0"],
  });
});

test("detail CSV keeps task and grader values and names each run distinctly", async ({ page }) => {
  await mockAllAPIs(page);
  const ids = ["run-1797733673315816200", "run-1797733673315816201"];
  for (const id of ids) {
    await page.route(`**/api/runs/${id}`, (route) =>
      route.fulfill({ json: {
        ...RUN_DETAIL,
        id,
        tasks: [
          {
            ...RUN_DETAIL.tasks[0],
            score: 0.335,
            duration: 0.007,
            graderResults: [
              { name: "rubric", type: "code", passed: true, score: 0.456, message: "partial" },
              { name: "exact-match", type: "text", passed: false, score: 0, message: "no match" },
            ],
          },
          { ...RUN_DETAIL.tasks[1], score: 0.125, duration: 0.03, graderResults: [] },
        ],
      } }),
    );
    await page.goto(`/#/runs/${id}`);
    const task = page.getByRole("row").filter({ hasText: "explain-fibonacci" });
    await expect(task.getByText("34%", { exact: true })).toBeVisible();
    await expect(task.getByText("<1s", { exact: true })).toBeVisible();

    const { filename, rows } = await downloadCSV(page);
    expect.soft(filename).toBe(`waza-run-code-explainer-${id}.csv`);
    expect.soft(rows).toEqual([
      ["Task", "Outcome", "Score", "Duration (s)", "Grader", "Grader Type", "Grader Passed", "Grader Score", "Grader Message"],
      ["explain-fibonacci", "pass", "0.335", "0.007", "rubric", "code", "yes", "0.456", "partial"],
      ["explain-fibonacci", "pass", "0.335", "0.007", "exact-match", "text", "no", "0", "no match"],
      ["explain-quicksort", "pass", "0.125", "0.03", "", "", "", "", ""],
    ]);
  }
});

test("CSV serializes typed numbers without treating numeric text as trusted", () => {
  expect(toCSV(["Number", "Text"], [[-0.007, "-0.007"]])).toBe(
    "Number,Text\n-0.007,'-0.007",
  );
});

test("shared CSV encoder quotes CR, LF and CRLF without creating formula rows", () => {
  for (const separator of ["\r", "\n", "\r\n"]) {
    const output = `hello${separator}=1+1`;
    const csv = toCSV(["ID", "Output"], [["attempt-1", output], ["attempt-2", "hello"]]);
    expect(csv).toBe(`ID,Output\nattempt-1,"${output}"\nattempt-2,hello`);
    expect(parseCSV(csv)).toEqual([
      ["ID", "Output"], ["attempt-1", output], ["attempt-2", "hello"],
    ]);
    const unquoted = csv.replace(`"${output}"`, output);
    expect(parseCSV(unquoted)).toEqual([
      ["ID", "Output"], ["attempt-1", "hello"], ["=1+1"], ["attempt-2", "hello"],
    ]);
  }
});

test("CSV reader recognizes all record separators but preserves quoted newlines", () => {
  expect(parseCSV('ID,Output\rfirst,"a\rb"\nsecond,"a\nb"\r\nthird,"a\r\nb"')).toEqual([
    ["ID", "Output"], ["first", "a\rb"], ["second", "a\nb"], ["third", "a\r\nb"],
  ]);
  expect(() => parseCSV('ID,Output\nfirst,"hello\r=1+1')).toThrow("CSV has an unterminated quoted field.");
});

test("CSV formula defenses still apply to leading whitespace and all formula prefixes", () => {
  for (const formula of ["=1+1", "+1+1", "-1+1", "@SUM(1)", " \t=1+1", "\r=1+1", "\n=1+1", "\r\n=1+1"]) {
    const csv = toCSV(["Output"], [[formula]]);
    expect(parseCSV(csv)).toEqual([["Output"], [`'${formula}`]]);
    if (/[\r\n]/.test(formula)) expect(csv).toBe(`Output\n"'${formula}"`);
    else expect(csv).toBe(`Output\n'${formula}`);
  }
});

test("CSV legacy exact bytes, quotes, precision and empty cells remain unchanged", () => {
  const csv = toCSV(["ID", "Output", "Usage"], [
    ["plain", "hello", "9007199254740993"],
    ["commas", "hello,world", "0"],
    ["quotes", 'say "hello"', "0.123456789"],
    ["empty", "", ""],
    ["negative", "-0", ""],
  ]);
  expect(csv).toBe(
    'ID,Output,Usage\nplain,hello,9007199254740993\ncommas,"hello,world",0\nquotes,"say ""hello""",0.123456789\nempty,,\nnegative,\'-0,',
  );
  expect(parseCSV(csv)).toEqual([
    ["ID", "Output", "Usage"],
    ["plain", "hello", "9007199254740993"],
    ["commas", "hello,world", "0"],
    ["quotes", 'say "hello"', "0.123456789"],
    ["empty", "", ""],
    ["negative", "'-0", ""],
  ]);
});
