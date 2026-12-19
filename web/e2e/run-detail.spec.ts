import { test, expect } from "@playwright/test";
import { mockAllAPIs } from "./helpers/api-mock";
import { RUN_DETAIL } from "./fixtures/mock-data";

test.describe("Run Detail", () => {
  test("clicking a table row navigates to /runs/:id", async ({ page }) => {
    await mockAllAPIs(page);
    await page.goto("/");

    // Wait for the table to render
    await expect(page.getByText("code-explainer")).toBeVisible();

    // Click the first run row
    await page.getByText("code-explainer").click();

    // Should navigate to hash route
    await expect(page).toHaveURL(/#\/runs\/run-001/);
  });

  test("run detail page shows task list", async ({ page }) => {
    await mockAllAPIs(page);
    await page.goto("/#/runs/run-001");

    // The detail page should show the spec name
    await expect(page.getByRole("heading", { name: "code-explainer" })).toBeVisible();

    // Should show all 4 tasks
    await expect(page.getByText("explain-fibonacci")).toBeVisible();
    await expect(page.getByText("explain-quicksort")).toBeVisible();
    await expect(page.getByText("explain-binary-search")).toBeVisible();
    await expect(page.getByText("explain-merge-sort")).toBeVisible();
  });

  test("run detail shows AI Credits stat and usage-by-model table", async ({
    page,
  }) => {
    await mockAllAPIs(page);
    await page.goto("/#/runs/run-001");

    await expect(
      page.getByRole("heading", { name: "code-explainer" }),
    ).toBeVisible();

    // RUN_DETAIL fixture: aiCredits = 2.5
    await expect(
      page.getByText("AI Credits", { exact: true }).first(),
    ).toBeVisible();
    await expect(page.getByText("2.50", { exact: true }).first()).toBeVisible();

    const usage = page.getByTestId("usage-by-model");
    await expect(usage).toBeVisible();
    await expect(usage.getByText("gpt-4o")).toBeVisible();
    await expect(usage.getByText("claude-sonnet-4")).toBeVisible();

    // gpt-4o row: 2.50 credits, 8.0K input, 2.5K cached input, 1.1K cache write, 4.4K output
    const gptRow = usage.locator("tr", { hasText: "gpt-4o" });
    await expect(gptRow).toContainText("2.50");
    await expect(gptRow).toContainText("8.0K");
    await expect(gptRow).toContainText("2.5K");
    await expect(gptRow).toContainText("1.1K");
    await expect(gptRow).toContainText("4.4K");

    // claude-sonnet-4 has no SDK-reported credits — must render as unavailable.
    const claudeRow = usage.locator("tr", { hasText: "claude-sonnet-4" });
    await expect(claudeRow).toContainText("—");
  });

  test("task expansion shows grader results", async ({ page }) => {
    await mockAllAPIs(page);
    await page.goto("/#/runs/run-001");

    // Wait for tasks to render
    await expect(page.getByText("explain-fibonacci")).toBeVisible();

    // Click to expand the first task
    await page.getByText("explain-fibonacci").click();

    // Should show grader result rows
    await expect(page.getByText("output-exists")).toBeVisible();
    await expect(page.getByText("mentions-recursion")).toBeVisible();
    // Grader type badges
    await expect(page.getByText("code").first()).toBeVisible();
    await expect(page.getByText("text").first()).toBeVisible();
  });

  test("prompts tab shows formatted prompts with copy action", async ({ page }) => {
    await mockAllAPIs(page);
    await page.goto("/#/runs/run-001");

    await page.getByRole("button", { name: "Prompts" }).click();

    await expect(page.getByText("Explain how the Fibonacci function")).toBeVisible();
    await expect(page.getByText("Raw resolved prompt sent to the agent · JSON")).toBeVisible();
    await expect(page.getByText('"task": "Explain the quicksort implementation"')).toBeVisible();
    await expect(page.getByRole("button", { name: "Copy" }).first()).toBeVisible();
    await expect(page.getByText("No resolved prompt is available for this task")).toBeVisible();
    await expect(page.getByText("No prompt was recorded for this task.")).toBeVisible();
  });

  test("prompts tab distinguishes intentionally empty prompt from legacy absent prompt", async ({ page }) => {
    await mockAllAPIs(page);
    const detailWithEmptyPrompt = {
      ...RUN_DETAIL,
      tasks: [
        {
          ...RUN_DETAIL.tasks[0],
          name: "empty-prompt-task",
          prompt: "",
        },
        {
          ...RUN_DETAIL.tasks[0],
          name: "legacy-absent-prompt-task",
          prompt: undefined,
        },
      ],
    };
    await page.route(/\/api\/runs\/run-001/, (route) =>
      route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify(detailWithEmptyPrompt),
      }),
    );

    await page.goto("/#/runs/run-001");
    await page.getByRole("button", { name: "Prompts" }).click();

    await expect(page.getByText("Raw resolved prompt sent to the agent · Empty")).toBeVisible();
    await expect(page.getByText("Empty prompt recorded for this task.")).toBeVisible();
    await expect(page.getByText("No resolved prompt is available for this task")).toBeVisible();
    await expect(page.getByText("No prompt was recorded for this task.")).toBeVisible();
  });

  test("prompts tab explains when clipboard access is unavailable", async ({ page }) => {
    await page.addInitScript(() => {
      Object.defineProperty(navigator, "clipboard", {
        configurable: true,
        value: undefined,
      });
    });
    await mockAllAPIs(page);
    await page.goto("/#/runs/run-001");

    await page.getByRole("button", { name: "Prompts" }).click();
    await page.getByRole("button", { name: "Copy" }).first().click();

    await expect(
      page.getByText("Copy failed: Clipboard access is unavailable. Copy the prompt manually."),
    ).toBeVisible();
  });

  test("back navigation returns to dashboard", async ({ page }) => {
    await mockAllAPIs(page);
    await page.goto("/#/runs/run-001");

    // Wait for detail page
    await expect(page.getByRole("heading", { name: "code-explainer" })).toBeVisible();

    // Click back link
    await page.getByText("Back to runs").click();

    // Should be back on dashboard
    await expect(page).toHaveURL(/#\//);
    await expect(page.getByText("Eval Runs")).toBeVisible();
  });

  test("invalid run ID shows error state", async ({ page }) => {
    await mockAllAPIs(page);
    await page.clock.install();
    await page.goto("/#/runs/nonexistent-run");

    // The API mock returns 404 for unknown IDs → fetchJSON throws → react-query catches it.
    // Its three retries back off for about 7 seconds, so advance the page clock between attempts.
    const error = page.getByText(/Failed to load run|API error/);
    await expect(async () => {
      await page.clock.fastForward(1_000);
      await expect(error).toBeVisible({ timeout: 100 });
    }).toPass({ intervals: [100], timeout: 15_000 });
    await expect(page.getByText("Retry")).toBeVisible();
  });
});
