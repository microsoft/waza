import { test, expect, type Page } from "@playwright/test";

const start = Date.UTC(2026, 0, 1);

test.use({ timezoneId: "UTC" });

function makeRuns(count: number, passCount = (index: number) => index % 101) {
  return Array.from({ length: count }, (_, index) => ({
    id: `run-${index}`,
    spec: "large-history",
    model: "gpt-5.4",
    outcome: "passed",
    passCount: passCount(index),
    taskCount: 100,
    tokens: 1000 + index,
    premiumRequests: 1,
    aiCredits: 1 + index / 1000,
    cost: 0.1,
    duration: 30 + index,
    timestamp: new Date(start + index * 3_600_000).toISOString(),
  }));
}

async function mockRuns(page: Page, runs: ReturnType<typeof makeRuns>) {
  await page.route(/\/api\/runs(\?|$)/, (route) =>
    route.fulfill({ json: runs }),
  );
}

test("large trend histories keep bounded DOM and exact endpoint tooltips", async ({
  page,
}) => {
  const count = 5000;
  await mockRuns(page, makeRuns(count));

  await page.goto("/#/trends");
  await expect(
    page.getByRole("heading", { name: "Duration per Run" }),
  ).toBeVisible();

  const pointPaths = page.getByTestId("trend-points");
  await expect(pointPaths).toHaveCount(4);
  for (const path of await pointPaths.all()) {
    await expect(path).toHaveAttribute("data-point-count", String(count));
    const data = await path.getAttribute("d");
    expect(data?.match(/\b[ML] /g)).toHaveLength(count);
    const marker = await path.getAttribute("marker-start");
    expect(marker).toMatch(/^url\(#trend-point-.+\)$/);
    await expect(path).toHaveAttribute("marker-mid", marker!);
    await expect(path).toHaveAttribute("marker-end", marker!);
  }
  expect(await page.locator("*").count()).toBeLessThan(500);

  const chart = pointPaths.first().locator("xpath=..");
  const box = await chart.boundingBox();
  expect(box).not.toBeNull();
  await page.mouse.move(box!.x + 56, box!.y + box!.height / 2);
  await expect(page.getByTestId("trend-tooltip").first()).toHaveText(
    /^0%\s*1\/1$/,
  );
  await page.mouse.move(box!.x + box!.width - 16, box!.y + box!.height / 2);
  await expect(page.getByTestId("trend-tooltip").first()).toHaveText(
    /^50%\s*7\/28$/,
  );
});

test("two-point midpoint ties select the earlier point", async ({ page }) => {
  await mockRuns(page, makeRuns(2, (index) => (index === 0 ? 25 : 75)));
  await page.goto("/#/trends");

  const chart = page.getByTestId("trend-points").first().locator("xpath=..");
  const box = await chart.boundingBox();
  expect(box).not.toBeNull();
  const plotMidpoint = box!.x + 56 + (box!.width - 56 - 16) / 2;
  await page.mouse.move(plotMidpoint, box!.y + box!.height / 2);
  await expect(page.getByTestId("trend-tooltip").first()).toHaveText(
    /^25%\s*1\/1$/,
  );
});

test("multi-point midpoint ties select the earlier point despite roundoff", async ({
  page,
}) => {
  await mockRuns(page, makeRuns(51, (index) => index + 10));
  await page.goto("/#/trends");

  const chart = page.getByTestId("trend-points").first().locator("xpath=..");
  await chart.evaluate((svg) => {
    (svg as SVGSVGElement).style.width = "472px";
  });
  await expect
    .poll(async () => (await chart.boundingBox())?.width)
    .toBe(472);
  const box = await chart.boundingBox();
  // Points 3 and 4 render at x=80 and x=88; x=84 yields position 3.5000000000000004.
  await page.mouse.move(box!.x + 84, box!.y + box!.height / 2);
  await expect(page.getByTestId("trend-tooltip").first()).toHaveText(/^13%/);
});

for (const count of [1, 5000]) {
  test(`${count}-run flat histories retain visible marker centers`, async ({
    page,
  }) => {
    await mockRuns(page, makeRuns(count, () => 50));
    await page.goto("/#/trends");

    const chart = page.getByTestId("trend-points").first().locator("xpath=..");
    await expect(chart).toBeVisible();
    const pixel = await chart.evaluate(async (svg, pointCount) => {
      const source = svg.cloneNode(true) as SVGSVGElement;
      const { width, height } = svg.getBoundingClientRect();
      source.setAttribute("xmlns", "http://www.w3.org/2000/svg");
      source.setAttribute("width", String(width));
      source.setAttribute("height", String(height));
      const image = new Image();
      const loaded = new Promise<void>((resolve, reject) => {
        image.onload = () => resolve();
        image.onerror = () => reject(new Error("failed to rasterize trend SVG"));
      });
      image.src = `data:image/svg+xml;charset=utf-8,${encodeURIComponent(
        new XMLSerializer().serializeToString(source),
      )}`;
      await loaded;
      const canvas = document.createElement("canvas");
      canvas.width = width;
      canvas.height = height;
      const context = canvas.getContext("2d");
      if (!context) throw new Error("2D canvas is unavailable");
      context.drawImage(image, 0, 0, width, height);
      const pointX = pointCount === 1 ? 56 + (width - 56 - 16) / 2 : width - 16;
      return Array.from(context.getImageData(Math.round(pointX), 94, 1, 1).data);
    }, count);
    expect(pixel).toEqual([59, 130, 246, 255]);
  });
}

test("y-axis clamps pass rate to 0%–100% and avoids duplicate or negative ticks on constant tokens", async ({
  page,
}) => {
  const runs = makeRuns(3, (index) => index * 50).map((run) => ({
    ...run,
    tokens: 22_200,
  }));
  await mockRuns(page, runs);
  await page.goto("/#/trends");

  const passRateChart = page.getByTestId("trend-points").nth(0).locator("xpath=..");
  await expect(passRateChart).toBeVisible();
  const passRateTicks = await passRateChart.locator("g > text").allTextContents();
  expect(passRateTicks).toHaveLength(5);
  expect(passRateTicks[0]).toBe("0%");
  expect(passRateTicks[passRateTicks.length - 1]).toBe("100%");
  for (const tick of passRateTicks) {
    expect(tick).not.toContain("-");
  }

  const tokensChart = page.getByTestId("trend-points").nth(1).locator("xpath=..");
  await expect(tokensChart).toBeVisible();
  const tokenTicks = await tokensChart.locator("g > text").allTextContents();
  expect(tokenTicks).toHaveLength(5);
  expect(new Set(tokenTicks).size).toBe(5);
  for (const tick of tokenTicks) {
    expect(tick).not.toContain("-");
  }
});

test("constant 1,000 tokens, all-zero duration, and constant credits have unique non-negative ticks", async ({
  page,
}) => {
  const runs = makeRuns(3, () => 50).map((run) => ({
    ...run,
    tokens: 1_000,
    aiCredits: 2.5,
    duration: 0,
  }));
  await mockRuns(page, runs);
  await page.goto("/#/trends");

  const charts = page.getByTestId("trend-points");
  await expect(charts).toHaveCount(4);

  for (const index of [1, 2, 3]) {
    const chart = charts.nth(index).locator("xpath=..");
    await expect(chart).toBeVisible();
    const ticks = await chart.locator("g > text").allTextContents();
    expect(ticks.length).toBeGreaterThanOrEqual(1);
    expect(new Set(ticks).size).toBe(ticks.length);
    for (const tick of ticks) {
      expect(tick).not.toContain("-");
    }
  }
});

test("constant sub-second duration has distinct ticks and stays centered", async ({
  page,
}) => {
  const runs = makeRuns(3, () => 50).map((run) => ({
    ...run,
    duration: 0.5,
  }));
  await mockRuns(page, runs);
  await page.goto("/#/trends");

  const durationChart = page.getByTestId("trend-points").nth(3).locator("xpath=..");
  await expect(durationChart).toBeVisible();
  const durationTicks = await durationChart.locator("g > text").allTextContents();
  expect(durationTicks.length).toBeGreaterThanOrEqual(1);
  expect(new Set(durationTicks).size).toBe(durationTicks.length);
  for (const tick of durationTicks) {
    expect(tick).not.toContain("-");
  }

  // The plot spans y=20 (top) to y=168 (baseline); a constant series must stay
  // in the middle half rather than being pushed toward the baseline.
  const path = await page.getByTestId("trend-points").nth(3).getAttribute("d");
  const ys = [...(path ?? "").matchAll(/[ML] [\d.]+ ([\d.]+)/g)].map((m) =>
    Number(m[1]),
  );
  expect(ys).toHaveLength(3);
  for (const y of ys) {
    expect(y).toBeGreaterThan(20 + 148 * 0.25);
    expect(y).toBeLessThan(20 + 148 * 0.75);
  }
});
