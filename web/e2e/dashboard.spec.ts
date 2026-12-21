import { test, expect } from "@playwright/test";
import { mockAllAPIs, mockEmptyAPIs } from "./helpers/api-mock";

test.describe("Dashboard", () => {
  test("page loads and shows waza branding in nav", async ({ page }) => {
    await mockAllAPIs(page);
    await page.goto("/");

    const header = page.locator("header");
    await expect(header.getByText("waza")).toBeVisible();
    await expect(header.getByText("eval dashboard")).toBeVisible();
  });

  test("6 KPI cards render with data", async ({ page }) => {
    await mockAllAPIs(page);
    await page.goto("/");

    // KPI cards are inside the grid before the table — scope to span labels
    // These label texts only appear in the KPI card <span> elements
    const cards = page.locator("div.grid").first();
    await expect(cards.getByText("Total Runs")).toBeVisible();
    await expect(cards.getByText("Total Tasks")).toBeVisible();
    await expect(cards.getByText("Pass Rate")).toBeVisible();
    await expect(cards.getByText("Avg Tokens")).toBeVisible();
    await expect(cards.getByText("Avg AI Credits")).toBeVisible();
    await expect(cards.getByText(/Cost/)).toHaveCount(0);
    await expect(cards.getByText("Avg Duration")).toBeVisible();
  });

  test("KPI card values are properly formatted", async ({ page }) => {
    await mockAllAPIs(page);
    await page.goto("/");

    // Scope to the KPI grid to avoid matching table content
    const cards = page.locator("div.grid").first();

    // totalRuns: 12
    await expect(cards.getByText("12")).toBeVisible();
    // totalTasks: 48
    await expect(cards.getByText("48")).toBeVisible();
    // passRate: 85 → "85%"
    await expect(cards.getByText("85%")).toBeVisible();
    // avgTokens: 15230 → "15.2K"
    await expect(cards.getByText("15.2K")).toBeVisible();
    // avgAICredits: 3.25 → "3.25" (scoped to the Avg AI Credits card).
    const avgCreditsCard = cards
      .locator("div")
      .filter({ hasText: /^Avg AI Credits$/ })
      .locator("..");
    await expect(avgCreditsCard).toContainText("3.25");
    // avgDuration: 42s → "42s"
    await expect(cards.getByText("42s")).toBeVisible();
  });

  test("pass rate card shows green for ≥80%", async ({ page }) => {
    await mockAllAPIs(page);
    await page.goto("/");

    // passRate is 85% which should be green-500
    const passRateValue = page.locator("text=85%");
    await expect(passRateValue).toBeVisible();
    await expect(passRateValue).toHaveClass(/text-green-500/);
  });

  test("pass rate and avg duration show unavailable when there are no runs", async ({
    page,
  }) => {
    await mockEmptyAPIs(page);
    await page.goto("/");

    const cards = page.locator("div.grid").first();
    const passRateCard = cards
      .locator("div")
      .filter({ hasText: /^Pass Rate$/ })
      .locator("..");
    const passRateValue = passRateCard.locator("p");
    await expect(passRateValue).toHaveText("—");
    await expect(passRateValue).not.toHaveClass(/text-red-500/);

    const avgDurationCard = cards
      .locator("div")
      .filter({ hasText: /^Avg Duration$/ })
      .locator("..");
    await expect(avgDurationCard.locator("p")).toHaveText("—");
  });
});

test.describe("Runs Table", () => {
  test("table renders with run data", async ({ page }) => {
    await mockAllAPIs(page);
    await page.goto("/");

    // Check table headers
    await expect(page.getByRole("button", { name: /Spec/ })).toBeVisible();
    await expect(page.getByRole("button", { name: /Model/ })).toBeVisible();

    // Check run data appears
    await expect(page.getByText("code-explainer")).toBeVisible();
    await expect(page.getByText("skill-checker")).toBeVisible();
    await expect(page.getByText("doc-writer")).toBeVisible();
  });

  test("AI Credits column renders values and an unavailable state", async ({
    page,
  }) => {
    await mockAllAPIs(page);
    await page.goto("/");

    await expect(page.getByText("code-explainer")).toBeVisible();
    await expect(
      page.getByRole("button", { name: "AI Credits", exact: true }),
    ).toBeVisible();

    // RUNS fixture: aiCredits = 2.5, 4.75, and run-003 has none (legacy artifact).
    const tbody = page.locator("tbody");
    await expect(tbody.getByText("2.50", { exact: true })).toBeVisible();
    await expect(tbody.getByText("4.75", { exact: true })).toBeVisible();
    await expect(tbody.getByText("—", { exact: true }).first()).toBeVisible();
  });

  test("column sorting works", async ({ page }) => {
    await mockAllAPIs(page);
    await page.goto("/");

    // Wait for table to render
    await expect(page.getByText("code-explainer")).toBeVisible();

    // Click the Spec header to trigger sort (asc)
    await page.getByRole("button", { name: /Spec/ }).click();

    // After ascending sort: code-explainer, doc-writer, skill-checker
    // Note: first column is the outcome icon, spec is the second column
    const rows = page.locator("tbody tr");
    await expect(rows).toHaveCount(3);
    await expect(rows.nth(0).locator("td:nth-child(2)")).toContainText("code-explainer");
    await expect(rows.nth(2).locator("td:nth-child(2)")).toContainText("skill-checker");

    // Click again to reverse (desc)
    await page.getByRole("button", { name: /Spec/ }).click();
    await expect(rows.nth(0).locator("td:nth-child(2)")).toContainText("skill-checker");
  });

  test("pass/fail badges display correctly", async ({ page }) => {
    await mockAllAPIs(page);
    await page.goto("/");

    // The OutcomeBadge renders SVG icons — CheckCircle2 (green) for pass, XCircle (red) for fail
    // We check for the SVG elements with the right color class in the table rows
    const greenIcons = page.locator("tbody svg.text-green-500");
    const redIcons = page.locator("tbody svg.text-red-500");

    // 2 passing runs (run-001, run-003) and 1 failing run (run-002)
    await expect(greenIcons.first()).toBeVisible();
    await expect(redIcons.first()).toBeVisible();
  });

  test("empty state message when no runs exist", async ({ page }) => {
    await mockEmptyAPIs(page);
    await page.goto("/");

    await expect(page.getByText("No runs found.")).toBeVisible();
  });
});
