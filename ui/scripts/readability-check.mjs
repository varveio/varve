#!/usr/bin/env node

/**
 * Readability gate for the browser UI: every visible text run must be at least 12 px and reach
 * WCAG AA 4.5:1 against its composited background, in the light and dark schemes, with no
 * horizontal page scroll. Disabled controls are exempt.
 *
 * With the UI running against a record that holds registered paths:
 *   READABILITY_MACHINE=<machine-slug> READABILITY_LOCATION=<storage-slug>[/<path>] \
 *     node scripts/readability-check.mjs [baseURL] [outDir]
 * READABILITY_MACHINE names a machine in that record with at least one Filesystem; it adds the
 * machine page cases (/s/<machine-slug>). READABILITY_LOCATION names a registered location in it
 * with contents, as it appears after /s/ in the UI's URL; it adds the location, paths and contents
 * cases. Either one unset skips its cases with a printed SKIP line.
 * Screenshots and report.json go to the OS temporary directory by default.
 * PLAYWRIGHT_EXECUTABLE_PATH optionally selects an installed Chromium binary.
 */
import { createRequire } from "node:module";
import { mkdir, writeFile } from "node:fs/promises";
import os from "node:os";
import path from "node:path";

const require = createRequire(import.meta.url);
const playwrightCore = process.env.PLAYWRIGHT_CORE ?? "/usr/local/share/npm-global/lib/node_modules/@playwright/cli/node_modules/playwright-core";
const { chromium } = require(playwrightCore);

const base = process.argv[2] ?? "http://127.0.0.1:5174";
const out = process.argv[3] ?? path.join(os.tmpdir(), "playwright", "readability");
const machine = process.env.READABILITY_MACHINE || null;
const location = process.env.READABILITY_LOCATION || null;
// The case queries are appended to /s/<location>, so it must already be the exact URL pathname.
if (location && (location.startsWith("/") || new URL(`/s/${location}`, base).pathname !== `/s/${location}`)) {
  throw new Error("READABILITY_LOCATION must be <storage-slug> or <storage-slug>/<path>, exactly as it appears after /s/ in the UI's URL");
}
const storageSlug = location?.split("/")[0];
const locationPages = [
  ["location", `/s/${location}?view=browse`],
  ["paths", `/s/${storageSlug}?view=paths`],
  ["contents", `/s/${location}?view=browse&source=live`],
  ["contents-tags", `/s/${location}?view=browse&source=live`, { showTags: "true" }],
  ["inspector-contents", `/s/${location}?view=browse&source=live`, null, 'table[aria-label="Contents"] tbody tr:last-child td:nth-child(2)'],
  ["location-360", `/s/${location}`, { showTags: "true" }, null, 360],
];
const machinePages = [
  ["machine", `/s/${machine}`],
  ["machine-360", `/s/${machine}`, null, null, 360],
];
const skipped = [
  ...(location ? [] : [`${locationPages.map(([name]) => name).join(", ")}: set READABILITY_LOCATION`]),
  ...(machine ? [] : [`${machinePages.map(([name]) => name).join(", ")}: set READABILITY_MACHINE`]),
];
const pages = [
  ["home", "/"],
  ["home-tags", "/", { showTags: "true", kind: "true", modified: "true", refreshed: "true", registered: "true" }],
  ["filter-picker", "/", null, 'button:has-text("Filter")'],
  ["columns-menu", "/", null, 'button:has-text("Columns")'],
  ["scheme-menu", "/settings", null, 'button[aria-label^="Color scheme"]'],
  ["settings", "/settings"],
  ["settings-360", "/settings", null, null, 360],
  ["sort-menu", "/", null, 'button[aria-label^="Sort:"]'],
  ["home-tags-768", "/", { showTags: "true", kind: "true", modified: "true", refreshed: "true", registered: "true" }, null, 768],
  ["home-tags-360", "/", { showTags: "true", kind: "true", modified: "true", refreshed: "true", registered: "true" }, null, 360],
  ...(location ? locationPages : []),
  ...(machine ? machinePages : []),
];
const MIN_SIZE = 12;
const MIN_RATIO = 4.5;
// A page is measured only once its intended content is on screen; an error sentence must not pass.
const READY = {
  home: "[aria-label='Registered path list'] li",
  paths: "[aria-label='Registered path list'] li",
  sort: "[aria-label='Registered path list'] li",
  inspector: "table[aria-label='Contents'] tbody tr",
  location: "section[aria-label='About this path']",
  machine: `[aria-label=${JSON.stringify(`Filesystems on ${machine}`)}] > li`,
  contents: "table[aria-label='Contents'] tbody tr",
  filter: "[aria-label='Registered path list'] li",
  columns: "[aria-label='Registered path list'] li",
  // Settings is measured once its home line and its inventories line are shown.
  scheme: ["[data-settings-line='home']", "[data-settings-line='inventories']"],
  settings: ["[data-settings-line='home']", "[data-settings-line='inventories']"],
};
const OPENED = { filter: "[role=dialog]", columns: "[role=menu]", scheme: "[role=menu]", sort: "[role=menu]", inspector: "[role=dialog]" };

function measure() {
  // Chromium resolves modern CSS color-mix/oklab colors into sRGB pixels for contrast.
  const colorContext = document.createElement("canvas").getContext("2d", { willReadFrequently: true });
  function parse(color) {
    const rgb = color.match(/^rgba?\(([^)]+)\)$/);
    if (rgb) {
      const parts = rgb[1].split(/[ ,/]+/).filter(Boolean).map(Number);
      return { r: parts[0], g: parts[1], b: parts[2], a: parts.length > 3 ? parts[3] : 1 };
    }
    const srgb = color.match(/^color\(srgb ([^)]+)\)$/);
    if (srgb) {
      const parts = srgb[1].split(/[ /]+/).filter(Boolean).map(Number);
      return { r: parts[0] * 255, g: parts[1] * 255, b: parts[2] * 255, a: parts.length > 3 ? parts[3] : 1 };
    }
    if (colorContext && CSS.supports("color", color)) {
      colorContext.clearRect(0, 0, 1, 1);
      colorContext.fillStyle = color;
      colorContext.fillRect(0, 0, 1, 1);
      const [r, g, b, a] = colorContext.getImageData(0, 0, 1, 1).data;
      return { r, g, b, a: a / 255 };
    }
    unsupported.add(color);
    return { r: 0, g: 0, b: 0, a: 0 };
  }
  const unsupported = new Set();
  function over(top, bottom) {
    const a = top.a + bottom.a * (1 - top.a);
    if (a === 0) return { r: 0, g: 0, b: 0, a: 0 };
    const mix = (k) => (top[k] * top.a + bottom[k] * bottom.a * (1 - top.a)) / a;
    return { r: mix("r"), g: mix("g"), b: mix("b"), a };
  }
  function background(el) {
    const layers = [];
    for (let node = el; node; node = node.parentElement) {
      const bg = parse(getComputedStyle(node).backgroundColor);
      if (bg && bg.a > 0) layers.push(bg);
      if (bg && bg.a === 1) break;
    }
    let color = { r: 255, g: 255, b: 255, a: 1 };
    for (let i = layers.length - 1; i >= 0; i -= 1) color = over(layers[i], color);
    return color;
  }
  function lum({ r, g, b }) {
    const f = (v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; };
    return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b);
  }
  function ratio(a, b) {
    const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p);
    return (x + 0.05) / (y + 0.05);
  }
  function visible(el) {
    const style = getComputedStyle(el);
    if (style.visibility === "hidden" || style.display === "none" || Number(style.opacity) === 0) return false;
    // Visually hidden text is for assistive technology; aria-hidden text is still on screen.
    if (el.closest(".visually-hidden")) return false;
    const rect = el.getBoundingClientRect();
    return rect.width > 1 && rect.height > 1;
  }
  const results = [];
  const seen = new Set();
  const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    const text = node.textContent.trim();
    if (!text) continue;
    const el = node.parentElement;
    if (!el || seen.has(el) || !visible(el)) continue;
    seen.add(el);
    let opacity = 1;
    for (let n = el; n; n = n.parentElement) opacity *= Number(getComputedStyle(n).opacity);
    const style = getComputedStyle(el);
    const fg = parse(style.color);
    const bg = background(el);
    const fgOver = over({ ...fg, a: fg.a * opacity }, bg);
    const disabled = Boolean(el.closest("[disabled], [aria-disabled='true']"));
    results.push({
      text: text.slice(0, 60),
      size: parseFloat(style.fontSize),
      ratio: Math.round(ratio(fgOver, bg) * 100) / 100,
      disabled,
      tag: el.tagName.toLowerCase(),
      cls: (el.className && typeof el.className === "string" ? el.className : "").split(" ").filter((c) => !c.startsWith("css-")).slice(0, 3).join(" "),
    });
  }
  // Placeholders are text too.
  for (const input of document.querySelectorAll("input[placeholder]")) {
    if (!visible(input) || input.value) continue;
    const style = getComputedStyle(input, "::placeholder");
    const fg = parse(style.color);
    const bg = background(input);
    results.push({ text: `[placeholder] ${input.placeholder}`, size: parseFloat(style.fontSize), ratio: Math.round(ratio(over(fg, bg), bg) * 100) / 100, disabled: false, tag: "input", cls: "" });
  }
  for (const color of unsupported) results.push({ text: `unsupported computed color ${color}`, size: 0, ratio: 0, disabled: false, tag: "page", cls: "" });
  return results;
}

const browser = await chromium.launch({
  executablePath: process.env.PLAYWRIGHT_EXECUTABLE_PATH || undefined,
});
const report = [];
let failures = 0;
await mkdir(out, { recursive: true });

for (const scheme of ["light", "dark"]) {
  for (const [name, path, prefs, open, width = 1440] of pages) {
    const context = await browser.newContext({ viewport: { width, height: 900 }, colorScheme: scheme });
    if (prefs) {
      await context.addInitScript((entries) => {
        for (const [key, value] of Object.entries(entries)) window.localStorage.setItem(`varve.list.${key}`, value);
      }, prefs);
    }
    const page = await context.newPage();
    await page.goto(base + path, { waitUntil: "networkidle" });
    const kind = name.split("-")[0];
    let notReady = null;
    try {
      for (const ready of [READY[kind]].flat()) await page.locator(ready).first().waitFor({ timeout: 15000 });
      await page.waitForFunction(() => !document.querySelector('[aria-label="Loading registered paths"], [data-slot="skeleton"]'), null, { timeout: 15000 });
      await page.waitForTimeout(600);
      if (open) {
        await page.locator(open).first().click();
        await page.locator(OPENED[kind]).first().waitFor({ timeout: 5000 });
        await page.waitForTimeout(300);
      }
    } catch {
      notReady = { text: `page not ready: ${open ? OPENED[kind] : READY[kind]} never appeared`, size: 0, ratio: 0, tag: "page", cls: "" };
    }
    const rows = notReady ? [] : await page.evaluate(measure);
    const bad = rows.filter((r) => !r.disabled && (r.size < MIN_SIZE || r.ratio < MIN_RATIO));
    if (notReady) bad.push(notReady);
    else if (rows.length === 0) bad.push({ text: "page has no measurable text", size: 0, ratio: 0, tag: "page", cls: "" });
    const scroll = await page.evaluate(() => ({ scrollWidth: document.documentElement.scrollWidth, viewport: window.innerWidth }));
    if (scroll.scrollWidth > scroll.viewport) bad.push({ text: `horizontal page scroll ${scroll.scrollWidth} > ${scroll.viewport}`, size: 0, ratio: 0, tag: "page", cls: "" });
    failures += bad.length;
    report.push({ scheme, page: name, checked: rows.length, failures: bad });
    await page.screenshot({ path: `${out}/${scheme}-${name}.png` });
    await context.close();
  }
}
await browser.close();
await writeFile(`${out}/report.json`, JSON.stringify(report, null, 2));

for (const entry of report) {
  console.log(`${entry.failures.length ? "FAIL" : "PASS"} ${entry.scheme}/${entry.page}: ${entry.checked} text runs, ${entry.failures.length} below ${MIN_SIZE}px or ${MIN_RATIO}:1`);
  const grouped = new Map();
  for (const f of entry.failures) {
    const key = `${f.size}px ${f.ratio}:1 <${f.tag}${f.cls ? ` .${f.cls}` : ""}>`;
    grouped.set(key, [...(grouped.get(key) ?? []), f.text]);
  }
  for (const [key, texts] of grouped) console.log(`    ${key} ×${texts.length}  e.g. "${texts[0]}"`);
}
for (const notice of skipped) console.log(`SKIP ${notice}`);
process.exitCode = failures ? 1 : 0;
