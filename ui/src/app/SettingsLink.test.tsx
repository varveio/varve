import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { SidebarProvider } from "../components/ui/sidebar";
import { TooltipProvider } from "../components/ui/tooltip";
import { ColorSchemeProvider } from "./ColorSchemeProvider";
import { Sidebar } from "./Sidebar";
import { fakeAPI, storyAnswers } from "../test/v1";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

/** renderSidebar shows the sidebar expanded on a wide screen, or as the icon rail. */
function renderSidebar(entry: string, rail: boolean) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  vi.spyOn(window, "matchMedia").mockImplementation((media) => ({
    matches: rail && media.includes("min-width: 600px") && media.includes("1023"), media, onchange: null,
    addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false,
  }));
  fakeAPI(storyAnswers());
  const root = createRootRoute({ component: () => <SidebarProvider defaultOpen={!rail}><Sidebar /></SidebarProvider> });
  const index = createRoute({ getParentRoute: () => root, path: "/" });
  const settings = createRoute({ getParentRoute: () => root, path: "/settings" });
  const router = createRouter({ routeTree: root.addChildren([index, settings]), history: createMemoryHistory({ initialEntries: [entry] }) });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={client}><ColorSchemeProvider><TooltipProvider><RouterProvider router={router} /></TooltipProvider></ColorSchemeProvider></QueryClientProvider>);
}

it.each([false, true])("puts the gear at the foot, rail %s, with no Inventories entry and no scheme switch", async (rail) => {
  renderSidebar("/", rail);

  const gear = await screen.findByRole("link", { name: "Settings" });
  expect(gear.getAttribute("href")).toBe("/settings");
  expect(gear.getAttribute("aria-current")).toBeNull();
  const foot = gear.closest('[data-sidebar="footer"]') as HTMLElement | null;
  expect(foot).toBeTruthy();
  expect(within(foot!).getByRole("status")).toBeTruthy();

  await screen.findByRole("link", { name: "Open bucket archive" });
  expect(screen.queryByRole("link", { name: /Inventories/ })).toBeNull();
  expect(screen.queryByRole("button", { name: /^Color scheme/ })).toBeNull();
});

it("marks the gear current while Settings is open", async () => {
  renderSidebar("/settings", false);

  const gear = await screen.findByRole("link", { name: "Settings" });
  expect(gear.getAttribute("aria-current")).toBe("page");
});

it("is current only on exactly /settings", async () => {
  renderSidebar("/settings/x", false);

  const gear = await screen.findByRole("link", { name: "Settings" });
  expect(gear.getAttribute("aria-current")).toBeNull();
});

it("takes the foot's icon-button slot, which gives it the 44 px hit area on touch and narrow screens", async () => {
  renderSidebar("/", false);

  const gear = await screen.findByRole("link", { name: "Settings" });
  expect(gear.getAttribute("data-slot")).toBe("button");
  expect(gear.getAttribute("data-size")).toBe("icon-sm");
});

it("leaves the phone's top row no spacing rule for the switch it no longer holds", async () => {
  const { readFileSync } = await vi.importActual<{ readFileSync(path: URL, encoding: "utf8"): string }>("node:fs");
  const { URL: NodeURL } = await vi.importActual<{ URL: typeof URL }>("node:url");
  const designCSS = readFileSync(new NodeURL("../design.css", import.meta.url), "utf8");
  const rule = /\.mobile-status\s*\{([^}]*)\}/.exec(designCSS)?.[1];
  expect(rule).toBeDefined();
  expect(rule).not.toMatch(/gap/);
});
