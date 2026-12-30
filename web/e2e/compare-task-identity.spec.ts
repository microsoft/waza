import { expect, test, type Page } from "@playwright/test";
import { RUN_DETAIL, RUN_DETAIL_B } from "./fixtures/mock-data";
import { mockAllAPIs } from "./helpers/api-mock";

function task(id: string | undefined, name: string, score: number, toolName: string) {
  return {
    ...RUN_DETAIL.tasks[0], id, name, score,
    transcript: [{ type: "ToolExecutionStart", toolName }],
  };
}

async function compare(page: Page, a: ReturnType<typeof task>[], b: ReturnType<typeof task>[]) {
  await mockAllAPIs(page);
  await page.route("**/api/runs/run-001", route => route.fulfill({ json: { ...RUN_DETAIL, tasks: a } }));
  await page.route("**/api/runs/run-002", route => route.fulfill({ json: { ...RUN_DETAIL_B, tasks: b } }));
  await page.goto("/#/compare");
  await page.locator("select").nth(0).selectOption("run-001");
  await page.locator("select").nth(1).selectOption("run-002");
  await expect(page.getByText("Per-Task Comparison")).toBeVisible();
  return page.locator("tbody tr");
}

test("same display name does not drop tasks or open a different trajectory", async ({ page }) => {
  const rows = await compare(page, [
    task("alpha", "Solve", 0.1, "read_alpha_a"), task("beta", "Solve", 0.2, "read_beta_a"),
  ], [
    task("beta", "Solve", 0.8, "read_beta_b"), task("alpha", "Solve", 0.9, "read_alpha_b"),
  ]);
  await expect(rows).toHaveCount(2);
  for (const [id, before, after] of [["alpha", "10%", "90%"], ["beta", "20%", "80%"]]) {
    const row = rows.filter({ hasText: id });
    await expect(row.locator("td").nth(3)).toHaveText(before);
    await expect(row.locator("td").nth(4)).toHaveText(after);
    await row.click();
    const other = id === "alpha" ? "beta" : "alpha";
    for (const side of ["a", "b"]) {
      await expect(page.getByText(`read_${id}_${side}`, { exact: true })).toBeVisible();
      await expect(page.getByText(`read_${other}_${side}`, { exact: true })).toHaveCount(0);
    }
  }
});

test("match renamed tasks by ID, never match different IDs by name", async ({ page }) => {
  const rows = await compare(page, [
    task("stays", "Old label", 0.2, "kept"), task("removed", "Reused label", 0, "old"),
  ], [
    task("stays", "New label", 1, "kept"), task("added", "Reused label", 1, "new"),
  ]);
  await expect(rows).toHaveCount(3);
  const renamed = rows.filter({ hasText: "Old label" });
  await expect(renamed).toContainText("New label");
  await expect(renamed.locator("td").nth(4)).toHaveText("100%");
  await expect(rows.filter({ hasText: "removed" }).locator("td").nth(4)).toHaveText("—");
  await expect(rows.filter({ hasText: "added" }).locator("td").nth(3)).toHaveText("—");
});

test("legacy names match only when unambiguous", async ({ page }) => {
  const rows = await compare(page, [
    task(undefined, "Unique", 0.3, "legacy"), task(undefined, "Ambiguous", 0, "first"),
    task(undefined, "Ambiguous", 1, "second"),
  ], [
    task("now-has-id", "Unique", 0.4, "legacy"), task(undefined, "Ambiguous", 0.5, "unknown"),
  ]);
  await expect(rows).toHaveCount(4);
  await expect(rows.filter({ hasText: "Unique" }).locator("td").nth(4)).toHaveText("40%");
  await expect(rows.filter({ hasText: "Ambiguous" })).toHaveCount(3);
});
