import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { ColorSchemeControl } from "./ColorSchemeControl";
import { ColorSchemeProvider, useColorScheme } from "./ColorSchemeProvider";

const storageKey = "varve.color-scheme";

function matchMedia(dark = false) {
  return vi.fn((query: string): MediaQueryList => ({
    matches: dark && query === "(prefers-color-scheme: dark)",
    media: query,
    onchange: null,
    addListener: vi.fn(),
    removeListener: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    dispatchEvent: vi.fn(),
  }));
}

beforeEach(() => {
  localStorage.removeItem(storageKey);
  vi.stubGlobal("matchMedia", matchMedia());
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  localStorage.removeItem(storageKey);
  document.documentElement.classList.remove("dark");
  document.documentElement.removeAttribute("data-color-scheme");
});

function renderControl() {
  return render(<ColorSchemeProvider><ColorSchemeControl /></ColorSchemeProvider>);
}

it("offers System, Light and Dark and persists the selected mode", async () => {
  const user = userEvent.setup();
  const view = renderControl();
  await user.click(screen.getByRole("button", { name: "Color scheme: System" }));

  const menu = await screen.findByRole("menu");
  expect(within(menu).getAllByRole("menuitemradio").map((item) => item.textContent)).toEqual(["System", "Light", "Dark"]);
  expect(within(menu).getByRole("menuitemradio", { name: "System" }).getAttribute("aria-checked")).toBe("true");

  await user.click(within(menu).getByRole("menuitemradio", { name: "Dark" }));
  expect(screen.getByRole("button", { name: "Color scheme: Dark" })).toBeTruthy();
  expect(document.documentElement.classList.contains("dark")).toBe(true);
  expect(document.documentElement.dataset.colorScheme).toBe("dark");
  expect(localStorage.getItem(storageKey)).toBe("dark");

  view.unmount();
  renderControl();
  await user.click(screen.getByRole("button", { name: "Color scheme: Dark" }));
  const restoredMenu = await screen.findByRole("menu");
  expect(within(restoredMenu).getByRole("menuitemradio", { name: "Dark" }).getAttribute("aria-checked")).toBe("true");

  await user.click(within(restoredMenu).getByRole("menuitemradio", { name: "Light" }));
  expect(screen.getByRole("button", { name: "Color scheme: Light" })).toBeTruthy();
  expect(document.documentElement.classList.contains("dark")).toBe(false);
  expect(document.documentElement.dataset.colorScheme).toBe("light");
  expect(localStorage.getItem(storageKey)).toBe("light");
});

it("still switches mode when localStorage reads and writes are blocked", async () => {
  const user = userEvent.setup();
  vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
    throw new DOMException("blocked", "SecurityError");
  });
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
    throw new DOMException("blocked", "SecurityError");
  });
  renderControl();

  await user.click(screen.getByRole("button", { name: "Color scheme: System" }));
  await user.click(await screen.findByRole("menuitemradio", { name: "Dark" }));
  expect(screen.getByRole("button", { name: "Color scheme: Dark" })).toBeTruthy();
  expect(document.documentElement.classList.contains("dark")).toBe(true);
  expect(document.documentElement.dataset.colorScheme).toBe("dark");
});

it("defines both schemes' CSS variables in the shipped stylesheet", async () => {
  const { readFileSync } = await vi.importActual<{ readFileSync(path: URL, encoding: "utf8"): string }>("node:fs");
  const { URL: NodeURL } = await vi.importActual<{ URL: typeof URL }>("node:url");
  const designCSS = readFileSync(new NodeURL("../design.css", import.meta.url), "utf8");
  expect(designCSS).toMatch(/:root\s*\{[^}]*--background:\s*#FCFCFB;/);
  expect(designCSS).toMatch(/\.dark\s*\{[^}]*--background:\s*#151515;/);
});

it.each(["stored", "system"])("initializes %s dark preference on the first render and commit", (preference) => {
  localStorage.setItem(storageKey, preference === "system" ? "system" : "dark");
  vi.stubGlobal("matchMedia", matchMedia(preference === "system"));
  const renders: string[] = [];
  const commits: boolean[] = [];
  const originalToggle = document.documentElement.classList.toggle.bind(document.documentElement.classList);
  vi.spyOn(document.documentElement.classList, "toggle").mockImplementation((token, force) => {
    if (token === "dark") commits.push(force === true);
    return originalToggle(token, force);
  });

  function InitialScheme() {
    renders.push(useColorScheme().resolved);
    return null;
  }

  render(<ColorSchemeProvider><InitialScheme /></ColorSchemeProvider>);

  expect(renders[0]).toBe("dark");
  expect(commits[0]).toBe(true);
  expect(document.documentElement.classList.contains("dark")).toBe(true);
  expect(document.documentElement.dataset.colorScheme).toBe("dark");
});
