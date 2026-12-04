#!/usr/bin/env node

// With `npm run dev` running: node scripts/control-check.mjs http://127.0.0.1:5174
// Real owned components and compiled CSS catch cascade regressions jsdom cannot.
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { chromium } = require(process.env.PLAYWRIGHT_CORE ?? "/usr/local/share/npm-global/lib/node_modules/@playwright/cli/node_modules/playwright-core");
const browser = await chromium.launch({ headless: true, ...(process.env.PLAYWRIGHT_EXECUTABLE_PATH ? { executablePath: process.env.PLAYWRIGHT_EXECUTABLE_PATH } : {}) });

try {
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.goto(process.argv[2] ?? "http://127.0.0.1:5174", { waitUntil: "networkidle" });
  await page.evaluate(async () => {
    const react = await import("/node_modules/.vite/deps/react.js");
    const reactDOM = await import("/node_modules/.vite/deps/react-dom_client.js");
    const { createElement: h } = react.default ?? react;
    const { createRoot } = reactDOM.default ?? reactDOM;
    const { Button } = await import("/src/components/ui/button.tsx");
    const { Input } = await import("/src/components/ui/input.tsx");
    const { Textarea } = await import("/src/components/ui/textarea.tsx");
    const host = document.createElement("div");
    document.body.replaceChildren(host);
    createRoot(host).render(h("div", null,
      ...["xs", "sm", "default", "lg", "icon-xs"].map((size) => h(Button, { id: size, key: size, size }, "Test")),
      h(Button, { id: "link", size: "icon-xs", nativeButton: false, render: h("a", { href: "#test" }) }, "Link"),
      h(Button, { id: "pressed", variant: "ghost", "aria-pressed": true }, "Pressed"),
      h(Button, { id: "override", variant: "outline", className: "h-10 rounded-none" }, "Override"),
      h(Input, { id: "input", placeholder: "Placeholder" }),
      h(Textarea, { id: "textarea", placeholder: "Placeholder" }),
      h("button", { id: "native" }, "Native"),
      h("label", { className: "window-choice" }, h("input", { id: "radio", type: "radio" })),
    ));
  });
  await page.locator("#textarea").waitFor();
  const style = (id) => page.locator(`#${id}`).evaluate((element) => {
    const css = getComputedStyle(element);
    return { height: element.getBoundingClientRect().height, width: element.getBoundingClientRect().width, font: css.fontSize, radius: css.borderRadius, background: css.backgroundColor, color: css.color };
  });

  for (const dark of [false, true]) {
    await page.evaluate((dark) => document.documentElement.classList.toggle("dark", dark), dark);
    for (const [size, height] of [["xs", 24], ["sm", 32], ["default", 36], ["lg", 40], ["icon-xs", 24], ["link", 24]]) {
      assert.equal((await style(size)).height, height, `${dark ? "dark" : "light"} ${size} height`);
    }
    assert.equal((await style("xs")).font, "13px");
    assert.equal((await style("override")).height, 40);
    assert.equal((await style("override")).radius, "0px");
    assert.equal((await style("native")).height, 32);
    assert.equal((await style("radio")).height, 16);
    assert.equal((await style("input")).font, "14px");
    const palette = await page.evaluate(() => {
      const probe = document.createElement("span");
      probe.style.transition = "none";
      document.body.append(probe);
      const values = {};
      for (const token of ["surface", "selected", "primary"]) {
        probe.style.color = `var(--${token})`;
        values[token] = getComputedStyle(probe).color;
      }
      probe.remove();
      return values;
    });
    assert.equal((await style("input")).background, palette.surface);
    assert.equal((await style("textarea")).background, palette.surface);
    assert.equal((await style("pressed")).background, palette.selected);
    assert.equal((await style("pressed")).color, palette.primary);
  }

  await page.setViewportSize({ width: 360, height: 800 });
  for (const id of ["xs", "sm", "default", "lg", "icon-xs", "link", "input", "native"]) assert.ok((await style(id)).height >= 44, `${id} narrow touch target`);
  for (const id of ["icon-xs", "link"]) assert.ok((await style(id)).width >= 44, `${id} icon touch width`);
  assert.equal((await style("radio")).height, 16, "native radio is not expanded by field styling");
  console.log("PASS: control sizes, caller overrides, light/dark surfaces and pressed state, narrow touch targets, native controls");
} finally {
  await browser.close();
}
