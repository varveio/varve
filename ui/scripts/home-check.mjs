#!/usr/bin/env node

/**
 * Deterministic live checks for the record home (plan 17).
 *
 * Usage: home-check.mjs <record-url> [--out DIR]
 * Output defaults to the OS temporary directory and is refused inside the
 * repository tree.
 * PLAYWRIGHT_EXECUTABLE_PATH optionally selects an installed Chromium binary.
 */
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
import { mkdir, writeFile } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import process from "node:process";

const require = createRequire(import.meta.url);
const playwrightCore = process.env.PLAYWRIGHT_CORE ?? "playwright-core";
const { chromium } = require(playwrightCore);

const SCRIPT_ROOT = fileURLToPath(new URL(".", import.meta.url));
const UI_ROOT = path.resolve(SCRIPT_ROOT, "..");
const REPO_ROOT = path.resolve(UI_ROOT, "..");
const DEFAULT_OUT = path.join(os.tmpdir(), "playwright", "home-check");
const SIZES = [[1920, 1080], [1440, 900], [768, 900]];
const BYTE_TEXT = /\b(?:B|KiB|MiB|GiB|TiB|KB|MB|GB|TB)\b/;
const REQUEST_BUDGET = 14;

function usage() {
  return "Usage: node scripts/home-check.mjs <record-url> [--out DIR]";
}

function isInside(parent, candidate) {
  const relative = path.relative(parent, candidate);
  return relative === "" || (!relative.startsWith(`..${path.sep}`) && relative !== ".." && !path.isAbsolute(relative));
}

function parseArgs(argv) {
  const [target, ...rest] = argv;
  let out = DEFAULT_OUT;
  for (let i = 0; i < rest.length; i += 1) {
    if (rest[i] !== "--out" || !rest[i + 1]) throw new Error(usage());
    out = path.resolve(rest[i + 1]);
    i += 1;
  }
  if (!target || rest.some((value, index) => value !== "--out" && rest[index - 1] !== "--out")) throw new Error(usage());
  if (isInside(REPO_ROOT, out)) throw new Error(`--out must not be inside the repository tree: ${REPO_ROOT}`);
  if (!/^https?:\/\//.test(target)) throw new Error(usage());
  return { target, out };
}

function makeCheck(name, pass, measured) {
  return { name, pass: Boolean(pass), measured };
}

// filterPickerChecks opens the Filter picker, walks key → values, and closes it with Escape.
async function filterPickerChecks(page, width, { filterButton, list, railCount }) {
  const dialog = page.getByRole("dialog", { name: "Filter registered paths", exact: true });
  const listWidth = Math.round((await list.boundingBox())?.width ?? 0);
  // The record column spans the content width; the list spans it too, plus its 12 px hover bleed on each side.
  const contentWidth = Math.round((await page.getByTestId("record-home").boundingBox())?.width ?? 0) + 24;

  await filterButton.click();
  await dialog.waitFor();
  const keyOptions = dialog.getByRole("option");
  await keyOptions.last().waitFor();
  const keys = await keyOptions.allTextContents();
  const pathFilters = ["Registered", "Observed", "Modified", "Refresh state", "Size"];
  const tagKeys = keys.filter((key) => !pathFilters.includes(key));
  let valueFacts = { values: 0, counted: 0 };
  if (tagKeys.length > 0) {
    await dialog.getByRole("option", { name: tagKeys[0], exact: true }).click();
    const values = dialog.getByRole("option");
    await values.first().waitFor();
    const labels = await values.evaluateAll((elements) => elements.map((element) => element.getAttribute("aria-label") ?? ""));
    valueFacts = { values: labels.length, counted: labels.filter((label) => /registered paths?\b/.test(label)).length };
  }
  const dialogBox = await dialog.boundingBox();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  // Focus moves to Filter when the popover's exit transition ends, just after it hides.
  const focusReturned = await filterButton.evaluate((element) => new Promise((resolve) => {
    const deadline = Date.now() + 1000;
    const poll = () => element === document.activeElement ? resolve(true) : Date.now() > deadline ? resolve(false) : setTimeout(poll, 20);
    poll();
  }));

  return [makeCheck(`${width}-filter-picker`, railCount === 0
    && (keys.includes("Refresh state") || keys.length === 0)
    && (tagKeys.length === 0 || (valueFacts.values > 0 && valueFacts.counted > 0))
    && dialogBox !== null && dialogBox.x >= 0 && dialogBox.x + dialogBox.width <= width
    && focusReturned
    // The list takes the full content width: no column is reserved beside it.
    && listWidth === contentWidth, { contentWidth, dialogWidth: Math.round(dialogBox?.width ?? 0), focusReturned, keys, listWidth, railCount, ...valueFacts })];
}

// rowDetailsCheck tabs from a row's path link through its controls to Details, the row's last stop, opens the
// inspector, and closes it back onto the button.
async function rowDetailsCheck(page, row, width) {
  // The modal sheet hides the list from role queries, so the row is held directly.
  const item = await row.elementHandle();
  const link = row.locator("a.path-link").first();
  const name = await link.getAttribute("aria-label");
  const stops = [];
  await link.focus();
  for (let press = 0; press < 12 && !stops.at(-1)?.startsWith("Details for "); press += 1) {
    await page.keyboard.press("Tab");
    stops.push(await item.evaluate((element) => element.contains(document.activeElement) ? document.activeElement?.getAttribute("aria-label") ?? "" : "(left the row)"));
  }
  const focused = stops.at(-1) ?? "";
  // Copy follows the path, and Details closes the row's tab order, as both appear on screen.
  const ordered = Boolean(stops[0]?.startsWith("Copy ")) && !stops.slice(0, -1).some((stop) => stop === "(left the row)" || stop.startsWith("Details for "));
  await page.keyboard.press("Enter");
  const dialog = page.getByRole("dialog");
  await dialog.waitFor();
  const selected = await item.getAttribute("data-selected");
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  const returned = await page.waitForFunction((label) => document.activeElement?.getAttribute("aria-label") === label, `Details for ${name}`, { timeout: 1000 }).then(() => true, () => false);

  return makeCheck(`${width}-row-details-keyboard`, focused === `Details for ${name}` && ordered && selected !== null && returned, { focused, ordered, returned, selected, stops });
}

function apiObserver(page) {
  const entries = [];
  const pendingResponses = [];
  page.on("request", (request) => {
    if (!["xhr", "fetch"].includes(request.resourceType())) return;
    const url = new URL(request.url());
    if (url.pathname !== "/api" && !url.pathname.startsWith("/api/")) return;
    const entry = { url: `${url.pathname}${url.search}`, body: request.postData() ?? null };
    entries.push(entry);

    const requestBody = entry.body ? JSON.parse(entry.body) : null;
    if (!requestBody?.facets) return;
    pendingResponses.push((async () => {
      // A read still in flight when the check navigates away has no body to record.
      const response = await request.response().catch(() => null);
      entry.response = response ? await response.json().catch(() => null) : null;
    })());
  });
  return { entries, settle: () => Promise.all(pendingResponses) };
}

async function waitForHome(page) {
  await page.locator("[data-testid='record-home'], [aria-label='Empty record guidance']").waitFor();
  await page.waitForTimeout(150);
}

async function screenshot(browser, out, name, base) {
  const shots = [];
  for (const [width, height] of SIZES) {
    // Capture independently of the accumulated interaction sequence below.
    // Keep viewportChecks on its shared page to retain navigation coverage.
    const context = await browser.newContext({ viewport: { width, height } });
    try {
      const page = await context.newPage();
      await page.goto(`${base}/`, { waitUntil: "networkidle" });
      await waitForHome(page);
      await page.waitForTimeout(100);
      const filename = path.join(out, `${name}-${width}x${height}.png`);
      await page.screenshot({ path: filename, fullPage: false });
      shots.push(filename);
    } finally {
      await context.close();
    }
  }
  return shots;
}

async function viewportChecks(page, base, width, height) {
  await page.setViewportSize({ width, height });
  await page.goto(`${base}/`, { waitUntil: "networkidle" });
  await waitForHome(page);
  const main = page.getByRole("main");
  const guidance = page.getByLabel("Empty record guidance", { exact: true });
  const guidanceCount = await guidance.count();
  const scrollWidth = await page.evaluate(() => document.documentElement.scrollWidth);

  if (guidanceCount === 1) {
    const controlCounts = {
      filterButton: await page.getByRole("button", { name: "Filter", exact: true }).count(),
      filterRegion: await page.getByRole("region", { name: "Record filters", exact: true }).count(),
      headerBand: await page.getByTestId("record-header-band").count(),
      search: await page.getByRole("textbox", { name: "Search paths, descriptions, and tags", exact: true }).count(),
    };
    const command = guidance.getByText("varve filesystems add /explicit/path", { exact: true });

    return [
      makeCheck(`${width}-empty-command-and-routes`, await command.count() === 1
        && await guidance.getByRole("button", { name: "Copy command", exact: true }).count() === 1
        && (await guidance.textContent()).includes("ask an agent to register meaningful output")
        && (await guidance.textContent()).includes("varve-survey skill"), { text: await guidance.textContent() }),
      makeCheck(`${width}-empty-no-controls`, Object.values(controlCounts).every((count) => count === 0), controlCounts),
      makeCheck(`${width}-no-horizontal-scroll`, scrollWidth === width, { scrollWidth, viewportWidth: width }),
    ];
  }

  const search = page.getByRole("textbox", { name: "Search paths, descriptions, and tags", exact: true });
  const filters = page.getByRole("region", { name: "Record filters", exact: true });
  const list = page.getByRole("region", { name: "Registered paths", exact: true });
  const rows = list.locator("ul[aria-label='Registered path list'] > li");
  const rowCount = await rows.count();
  const oldHeadings = await page.getByRole("heading", { name: /^(Latest|Browse)/ }).count();
  const groupControls = await main.getByRole("button", { name: /group|collapse|expand/i }).count();
  const dropdownSelects = await page.getByRole("combobox").count();
  const railCount = await page.getByRole("complementary", { name: "Record facets", exact: true }).count();
  const filterButton = filters.getByRole("button", { name: "Filter", exact: true });
  const scopeChipCount = await page.getByLabel(/Remove filter (?:storage|path)=/).count();
  const headerBand = list.getByTestId("record-header-band");
  const headerSorts = headerBand.getByRole("button", { name: /^Sort by / });
  const oldSortSelect = await page.getByLabel("Sort paths", { exact: true }).count();
  // The footer under the rows says how much is loaded and offers Load more.
  const showMore = list.getByRole("button", { name: "Load more", exact: true });
  const showMoreCount = await showMore.count();
  const bandFacts = await headerBand.evaluate((element) => {
    const style = getComputedStyle(element);
    return {
      hasNextPage: element.getAttribute("data-has-next-page") === "true",
      loaded: Number(element.getAttribute("data-loaded-count")),
      // The band must end where the first row begins; a sticky offset inside a scrolling grid once covered it.
      overlapsFirstRow: (() => {
        const first = element.parentElement?.querySelector("li");
        return first ? element.getBoundingClientRect().bottom - first.getBoundingClientRect().top > 1 : false;
      })(),
      position: style.position,
      top: style.top,
      total: Number(element.getAttribute("data-total")),
    };
  });
  const showMoreFacts = showMoreCount === 1 ? await showMore.evaluate((element) => {
    const button = element.getBoundingClientRect();
    const lastRow = [...document.querySelectorAll("ul[aria-label='Registered path list'] > li")].at(-1)?.getBoundingClientRect();
    const footer = element.closest(".record-qualification")?.textContent ?? "";
    return { belowRows: lastRow ? button.top >= lastRow.bottom : false, footer, height: Math.round(button.height) };
  }) : null;
  const aggregateText = (await list.locator(":scope > :not([data-testid='record-list-panel']), :scope > [data-testid='record-list-panel'] > :not(ul):not([data-testid='record-header-band'])").allTextContents()).join(" ");
  // Default tracks: path (which leads with its location at the record root), the Kind and Project tag columns when a
  // loaded row carries those tags (Project folds away below 768 px), size and files.
  const promotedTracks = await headerBand.evaluate((band) => [...band.children].filter((cell) => cell.matches(".tag-cell") && getComputedStyle(cell).display !== "none").length);
  const rowFacts = await rows.evaluateAll((elements, expectedTracks) => elements.map((row) => {
    const size = [...row.querySelectorAll("[aria-label$='; stats.bytes or exact.bytes']")];
    const entries = [...row.querySelectorAll("[aria-label$='; stats.count']")];
    const refreshed = [...row.children].filter((child) => child.matches("time[datetime], [aria-label='not refreshed yet']"));
    const path = row.querySelector("a bdi")?.textContent ?? "";
    const registered = row.querySelectorAll("[aria-label^='registered '], [aria-label='registration time unknown']");
    const link = row.querySelector("a");
    const clipped = link ? link.scrollWidth > link.clientWidth + 1 || [...link.querySelectorAll("*")].some((element) => element.scrollWidth > element.clientWidth + 1) : true;
    const copy = row.querySelectorAll("button[aria-label^='Copy ']");
    const refreshedText = refreshed[0]?.textContent?.trim() ?? "";
    // Rows are subgrids of the list grid; the list grid owns the resolved tracks.
    const gridColumns = getComputedStyle(row.closest("[data-testid='record-grid']")).gridTemplateColumns.split(/\s+/).length;
    const subgrid = getComputedStyle(row).gridTemplateColumns.startsWith("subgrid");

    return {
      clipped,
      copy: copy.length,
      entries: entries.length,
      gridColumns,
      pass: gridColumns === expectedTracks
        && subgrid
        && !clipped
        && copy.length === 1
        && refreshed.length === 0
        && registered.length === 0
        && path.length > 0
        && size.length <= 1
        && size.length === entries.length,
      path,
      refreshed: refreshedText,
      registered: registered.length,
      size: size.length,
    };
  }), 3 + promotedTracks);
  const rowsInView = await rows.evaluateAll((elements) => elements.filter((row) => row.getBoundingClientRect().bottom <= window.innerHeight).length);
  // Every column of every row starts under a header cell: the header row and the rows are subgrids of one list grid.
  const headerLefts = await headerBand.evaluate((band) => {
    const headerRow = band;
    return headerRow ? [...headerRow.children].filter((cell) => getComputedStyle(cell).display !== "none").map((cell) => {
      const box = cell.getBoundingClientRect();
      return [Math.round(box.left), Math.round(box.right)];
    }) : [];
  });
  // A start-aligned cell shares its header's left edge; an end-aligned number shares its right edge.
  // The keyboard-only Details control is absolutely positioned, so it is no grid cell.
  const misalignedRows = await rows.evaluateAll((elements, edges) => elements
    .map((row) => [...row.children].filter((cell) => getComputedStyle(cell).display !== "none" && getComputedStyle(cell).position !== "absolute").map((cell) => cell.getBoundingClientRect()))
    .filter((cells) => cells.length !== edges.length || cells.some((box, index) => Math.abs(box.left - edges[index][0]) > 1 && Math.abs(box.right - edges[index][1]) > 1)).length, headerLefts);
  // With Show tags off (the default), a one-line path is 58 px with its description line and 44 px without; tags never add a line.
  const rowHeights = await rows.evaluateAll((elements) => elements
    .filter((row) => !row.classList.contains("folder-row") && Math.round(row.querySelector(".path-name")?.getBoundingClientRect().height ?? 0) === 20)
    .map((row) => ({ described: Boolean(row.querySelector(".path-detail")), height: Math.round(row.getBoundingClientRect().height), tagLine: Boolean(row.querySelector(".path-tag-line")) })));
  const offHeight = rowHeights.filter((row) => row.tagLine || row.height !== (row.described ? 58 : 44));
  const checks = [
    makeCheck(`${width}-row-heights`, offHeight.length === 0, { offHeight: offHeight.slice(0, 5), rows: rowHeights.length }),
    makeCheck(`${width}-one-flat-population`, await search.count() === 1 && await filters.count() === 1 && await list.count() === 1 && oldHeadings === 0 && groupControls === 0, { groupControls, listSections: await list.count(), oldHeadings, searches: await search.count() }),
    makeCheck(`${width}-no-dropdown-selects`, dropdownSelects === 0, { dropdownSelects }),
    makeCheck(`${width}-no-scope-chips`, scopeChipCount === 0, { scopeChipCount }),
    makeCheck(`${width}-header-band`, await headerBand.count() === 1 && await headerSorts.count() === 3 && oldSortSelect === 0 && bandFacts.position === "static" && !bandFacts.overlapsFirstRow, { ...bandFacts, oldSortSelect, sortHeaders: await headerSorts.count() }),
    // A partial list says honestly how much of the total is loaded beside Load more.
    makeCheck(`${width}-load-more`, showMoreCount === (bandFacts.hasNextPage ? 1 : 0) && (showMoreFacts === null || (showMoreFacts.height >= (width <= 768 ? 44 : 28)
      && showMoreFacts.belowRows
      && showMoreFacts.footer.includes(`Showing ${bandFacts.loaded.toLocaleString("en-US")} of ${bandFacts.total.toLocaleString("en-US")}`))), { ...showMoreFacts, count: showMoreCount, hasNextPage: bandFacts.hasNextPage }),
    makeCheck(`${width}-row-facts`, rowFacts.every((row) => row.pass), { rowFacts, rows: rowCount, rowsInView }),
    makeCheck(`${width}-columns-aligned`, headerLefts.length > 0 && misalignedRows === 0, { headerLefts, misalignedRows, rows: rowCount }),
    // A live record must render rows, or every per-row check above passes vacuously.
    makeCheck(`${width}-rows-present`, rowCount > 0, { rows: rowCount }),
    makeCheck(`${width}-no-aggregate-byte-entry-total`, !BYTE_TEXT.test(aggregateText) && !/\bentries\b/.test(aggregateText), { text: aggregateText }),
    makeCheck(`${width}-no-horizontal-scroll`, scrollWidth === width, { scrollWidth, viewportWidth: width }),
  ];

  checks.push(...await filterPickerChecks(page, width, { filterButton, list, railCount }));

  if (width === 1440 && rowCount > 0) checks.push(await rowDetailsCheck(page, rows.first(), width));

  if (width === 768) {
    const narrowControls = filters.locator("[role=combobox], button");
    const offenders = await narrowControls.evaluateAll((elements) => elements
      .filter((element) => {
        const style = getComputedStyle(element);
        return style.visibility !== "hidden" && style.display !== "none";
      })
      .map((element) => ({ name: element.getAttribute("aria-label") ?? element.textContent?.trim() ?? "", height: Math.round(element.getBoundingClientRect().height) }))
      .filter((element) => element.height < 44));
    const searchHeight = await search.evaluate((element) => Math.round((element).getBoundingClientRect().height));
    checks.push(makeCheck("768-controls-44px", searchHeight >= 44 && offenders.length === 0, { offenders, searchHeight }));

    // A phone row hides its secondary cells, but Details stays the keyboard route to the inspector.
    if (rowCount > 0) {
      await page.setViewportSize({ width: 390, height: 844 });
      checks.push(await rowDetailsCheck(page, rows.first(), 390));
      await page.setViewportSize({ width, height });
    }
  }

  return checks;
}

function requestBudgetCheck(requests) {
  return makeCheck("api-request-count", requests.length <= REQUEST_BUDGET, {
    ceiling: REQUEST_BUDGET,
    count: requests.length,
    requests,
  });
}

async function runTarget({ name, base, out }) {
  const browser = await chromium.launch({
    headless: true,
    executablePath: process.env.PLAYWRIGHT_EXECUTABLE_PATH || undefined,
  });
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
  const consoleErrors = [];
  page.on("console", (message) => {
    // Reading an unregistered location's own path answers the documented 404 PATH_NOT_REGISTERED, which Chromium logs.
    const notRegistered = message.text().startsWith("Failed to load resource: the server responded with a status of 404")
      && /\/api\/storage\/id\/[^/]+\/prefixes(?:\?|$)/.test(message.location().url);
    if (message.type() === "error" && !notRegistered) consoleErrors.push(message.text());
  });
  const apiObserverLog = apiObserver(page);
  const checks = [];
  const saveProgress = (phase, error) => writeFile(path.join(out, `${name}-progress.json`), `${JSON.stringify({
    name, phase, checks, consoleErrors, ...(error ? { error: String(error) } : {}),
  }, null, 2)}\n`);
  try {
    await page.goto(`${base}/`, { waitUntil: "networkidle" });
    await waitForHome(page);
    await apiObserverLog.settle();
    const loadRequests = [...apiObserverLog.entries];
    for (const [width, height] of SIZES) {
      checks.push(...await viewportChecks(page, base, width, height));
      await saveProgress(`checked-${width}`);
    }
    checks.push(requestBudgetCheck(loadRequests));
    checks.push(makeCheck("console-errors", consoleErrors.length === 0, { errors: consoleErrors }));
    await saveProgress("capturing");
    await page.close();
    const screenshots = await screenshot(browser, out, name, base);
    await saveProgress("complete");
    return { name, base, screenshots, checks, consoleErrors, requestEntries: [] };
  } catch (error) {
    await saveProgress("failed", error);
    throw error;
  } finally {
    await browser.close();
  }
}

function markdown(report) {
  const lines = ["# Record-home live check", "", `Overall: **${report.pass ? "PASS" : "FAIL"}**`, ""];
  for (const target of report.targets) {
    const pass = target.checks.every((check) => check.pass);
    lines.push(`## ${target.name}: ${pass ? "PASS" : "FAIL"}`, "");
    for (const check of target.checks) lines.push(`- ${check.pass ? "PASS" : "FAIL"} ${check.name}: \`${JSON.stringify(check.measured)}\``);
    lines.push("");
  }
  return lines.join("\n");
}

async function main() {
  const args = parseArgs(process.argv.slice(2));
  await mkdir(args.out, { recursive: true });
  const report = { generatedAt: new Date().toISOString(), target: args.target, targets: [], pass: false };
  report.targets.push(await runTarget({ name: "record", base: args.target.replace(/\/$/, ""), out: args.out }));
  report.pass = report.targets.every((target) => target.checks.every((check) => check.pass));
  await writeFile(path.join(args.out, "report.json"), `${JSON.stringify(report, null, 2)}\n`);
  process.stdout.write(`${markdown(report)}\n`);
  process.exitCode = report.pass ? 0 : 1;
}

main().catch(async (error) => {
  const message = error instanceof Error ? error.stack ?? error.message : String(error);
  process.stderr.write(`${message}\n`);
  process.exitCode = 1;
});
