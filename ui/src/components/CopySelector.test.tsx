import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { CopySelector } from "./PathRowParts";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("marks a copy button that has just copied, which keeps it shown where it otherwise shows on hover, until focus leaves it", async () => {
  const writeText = vi.fn(async () => undefined);
  vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
  render(<CopySelector label="Copy path" value="work:runs/42" />);

  // The shared rule in design.css shows `.copy-selector` over its container, and while it carries `data-copied`.
  const button = screen.getByRole("button", { name: "Copy path" });
  expect(button.classList.contains("copy-selector")).toBe(true);
  expect(button.hasAttribute("data-copied")).toBe(false);

  fireEvent.click(button);
  await waitFor(() => expect(button.hasAttribute("data-copied")).toBe(true));
  expect(writeText).toHaveBeenCalledWith("work:runs/42");

  fireEvent.blur(button);
  expect(button.hasAttribute("data-copied")).toBe(false);
});

it("shows a quiet control by one rule: over the nearest container marked data-reveal, on focus, or just after it copied", async () => {
  const { readFileSync } = await vi.importActual<{ readFileSync(path: URL, encoding: "utf8"): string }>("node:fs");
  const { URL: NodeURL } = await vi.importActual<{ URL: typeof URL }>("node:url");
  const css = readFileSync(new NodeURL("../design.css", import.meta.url), "utf8");
  const rule = css.slice(css.indexOf("[data-reveal] { --reveal: 0; }"));

  expect(rule).toContain("[data-reveal]:is(:hover, :focus-within, [data-selected]) { --reveal: 1; }");
  // Outside a marked container the variable is unset, so the control always shows; so it does where nothing hovers.
  expect(rule).toContain(".copy-selector, .record-edit { opacity: var(--reveal, 1);");
  expect(rule).toContain(":is(.copy-selector, .record-edit):is(:focus-visible, [data-copied]) { opacity: 1; }");
  expect(css.slice(0, css.indexOf("[data-reveal] { --reveal: 0; }")).trimEnd().endsWith("@media (hover: hover) {")).toBe(true);
  // No other rule hides either control.
  expect(css.match(/\.(copy-selector|record-edit)[^{}]*\{[^}]*opacity: 0/g)).toBeNull();
});
