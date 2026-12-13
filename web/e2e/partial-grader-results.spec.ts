import { expect, test } from "@playwright/test";
import { mockAllAPIs } from "./helpers/api-mock";
import { RUN_DETAIL } from "./fixtures/mock-data";

test("shows completed graders before a grading error as unscored evidence", async ({ page }) => {
  await mockAllAPIs(page);
  await page.route(/\/api\/runs\/run-001$/, (route) => route.fulfill({ json: {
    ...RUN_DETAIL,
    tasks: [{
      ...RUN_DETAIL.tasks[0], name: "halted task", outcome: "error", score: 0, graderResults: [],
      partialGraderResults: [
        { name: "completed-pass", type: "text", passed: true, score: 1, weight: 1, message: "matched" },
        { name: "completed-fail", type: "text", passed: false, score: 0, weight: 1, message: "missing token" },
      ],
    }, {
      ...RUN_DETAIL.tasks[0], name: "legacy error", outcome: "error", score: 0, graderResults: [],
    }],
  } }));
  await page.goto("/#/runs/run-001");
  await page.getByRole("row").filter({ hasText: "halted task" }).click();
  await expect(page.getByTestId("partial-grader-notice")).toContainText("not scored");
  await expect(page.getByTestId("grader-details").filter({ hasText: "completed-pass" })).toContainText("matched");
  await expect(page.getByTestId("grader-details").filter({ hasText: "completed-fail" })).toContainText("missing token");
  await page.getByRole("row").filter({ hasText: "halted task" }).click();
  await page.getByRole("row").filter({ hasText: "legacy error" }).click();
  await expect(page.getByTestId("partial-grader-notice")).toHaveCount(0);
});
