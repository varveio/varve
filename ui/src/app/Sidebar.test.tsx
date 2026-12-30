import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { analytics, archive, devbox, Failure, fakeAPI, labbox, page, record, storyAnswers, work } from "../test/v1";
import { SidebarProvider, SidebarTrigger } from "../components/ui/sidebar";
import { TooltipProvider } from "../components/ui/tooltip";
import { ColorSchemeProvider } from "./ColorSchemeProvider";
import { Sidebar } from "./Sidebar";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", "/");
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function renderNavigation(entry: string, phone = true, rail = false, responses: Record<string, unknown> = storyAnswers()) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  vi.spyOn(window, "matchMedia").mockImplementation((media) => ({
    matches: rail ? media.includes("min-width: 600px") && media.includes("1023") : phone && media.includes("599"), media, onchange: null,
    addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false,
  }));
  const api = fakeAPI(responses);
  const root = createRootRoute({ component: () => <SidebarProvider defaultOpen={!rail}><Sidebar /><SidebarTrigger /></SidebarProvider> });
  const index = createRoute({ getParentRoute: () => root, path: "/" });
  const router = createRouter({ routeTree: root.addChildren([index]), history: createMemoryHistory({ initialEntries: [entry] }) });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={client}><ColorSchemeProvider><TooltipProvider><RouterProvider router={router} /></TooltipProvider></ColorSchemeProvider></QueryClientProvider>);
  return Object.assign(router, { api });
}

it.each(["/?view=inside", "/"])("closes resource navigation after selecting Record from %s", async (entry) => {
  const router = renderNavigation(entry);
  const trigger = await screen.findByRole("button", { name: "Toggle Sidebar" });
  fireEvent.click(trigger);
  fireEvent.click(await screen.findByRole("link", { name: "Record: all registered paths" }));
  await waitFor(() => expect(router.state.location.href).toBe("/"));
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "Resource navigation" })).toBeNull());
  await waitFor(() => expect(document.activeElement).toBe(trigger));
});

it.each([false, true])("links to the hosted docs in a new tab with rail=%s", async (rail) => {
  renderNavigation("/", false, rail);
  const docs = await screen.findByRole("link", { name: "Docs" });
  expect(docs.closest('[data-slot="sidebar-footer"]')).not.toBeNull();
  expect(docs.getAttribute("href")).toBe("https://varve.io/docs");
  expect(docs.getAttribute("target")).toBe("_blank");
  expect(docs.getAttribute("rel")).toBe("noopener noreferrer");
});

it("keeps resource navigation open for a modified click and restores focus on Escape", async () => {
  renderNavigation("/?view=inside");
  const trigger = await screen.findByRole("button", { name: "Toggle Sidebar" });
  fireEvent.click(trigger);
  fireEvent.click(await screen.findByRole("link", { name: "Record: all registered paths" }), { ctrlKey: true });
  expect(screen.getByRole("dialog", { name: "Resource navigation" })).toBeTruthy();
  fireEvent.keyDown(screen.getByRole("dialog", { name: "Resource navigation" }), { key: "Escape" });
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "Resource navigation" })).toBeNull());
  await waitFor(() => expect(document.activeElement).toBe(trigger));
});

it("moves focus to the replacement toggle when the desktop sidebar collapses or expands", async () => {
  const user = userEvent.setup();
  renderNavigation("/", false);

  (await screen.findByRole("button", { name: "Collapse sidebar" })).focus();
  await user.keyboard("{Enter}");
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Expand sidebar" })));

  await user.keyboard(" ");
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Collapse sidebar" })));
});

it.each(["Escape", "an outside press"])("returns focus to Expand when the rail's overlay closes on %s", async (dismissal) => {
  const user = userEvent.setup();
  renderNavigation("/", false, true);

  (await screen.findByRole("button", { name: "Expand sidebar" })).focus();
  await user.keyboard("{Enter}");
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Collapse sidebar" })));

  if (dismissal === "Escape") await user.keyboard("{Escape}");
  else fireEvent.pointerDown(document.body);
  await waitFor(() => expect(screen.queryByRole("button", { name: "Collapse sidebar" })).toBeNull());
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Expand sidebar" })));
});

function machineLinks() {
  return screen.getAllByRole("link", { name: /^Open machine / });
}

it("lists this machine first and marked, then each other machine by slug, each one entry, then Buckets", async () => {
  const other = { ...labbox, id: "mch_d6jc2rofctc5g3p2m7e0", slug: "atlas-box" };
  const router = renderNavigation("/", false, false, { ...storyAnswers(), "/api/v1/machines": page([other, devbox, labbox]) });

  await waitFor(() => expect(machineLinks().map((link) => link.getAttribute("aria-label"))).toEqual(["Open machine devbox (the record’s own machine)", "Open machine atlas-box", "Open machine labbox"]));
  expect(machineLinks().map((link) => link.getAttribute("href"))).toEqual(["/s/devbox", "/s/atlas-box", "/s/labbox"]);
  // A machine is one entry: its page is the tree of its Filesystems, so none is listed under it.
  expect(screen.queryAllByRole("link", { name: /^Open filesystem / })).toEqual([]);
  // The record's own machine carries a dot named for it instead of words.
  expect(screen.getByRole("img", { name: "the record’s own machine" })).toBeTruthy();
  expect(screen.getByRole("link", { name: "Open machine devbox (the record’s own machine)" }).textContent).toBe("devbox");
  const buckets = screen.getByRole("heading", { name: "Buckets" });
  expect(screen.getByRole("region", { name: "labbox" }).compareDocumentPosition(buckets) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(screen.getByRole("link", { name: "Open bucket archive" }).getAttribute("href")).toBe("/s/archive");
  expect(router.api.unexpected).toEqual([]);
  // Every list is read whole, at the contract's largest page.
  expect(router.api.fetcher.mock.calls.map((call) => String(call[0])).sort()).toEqual(["/api/v1/machines?limit=1000", "/api/v1/record", "/api/v1/storage?limit=1000"]);
});

it.each([
  ["its page", "/s/devbox"],
  ["a folder on it", "/s/devbox/home/vscode/projects"],
  ["a Filesystem's page by its ID", `/s/${work.id}/projects`],
  ["a Filesystem's page by its slug", "/s/work/src"],
])("marks the machine's entry current on %s", async (_, address) => {
  // The sidebar reads the address as the browser holds it.
  window.history.replaceState(null, "", address);
  renderNavigation(address, false, false);

  const machine = await screen.findByRole("link", { name: "Open machine devbox (the record’s own machine)" });
  await waitFor(() => expect(machine.hasAttribute("data-active")).toBe(true));
  expect(screen.getByRole("link", { name: "Open machine labbox" }).hasAttribute("data-active")).toBe(false);
});

it("marks no machine on the record's home or a Bucket", async () => {
  for (const address of ["/", "/s/archive/runs"]) {
    cleanup();
    window.history.replaceState(null, "", address);
    renderNavigation(address, false, false);

    await waitFor(() => expect(machineLinks()).toHaveLength(2));
    expect(machineLinks().some((link) => link.hasAttribute("data-active"))).toBe(false);
  }
});

it("marks no machine as this one before the record's own machine exists", async () => {
  renderNavigation("/", false, false, { ...storyAnswers(), "/api/v1/record": { ...record, own_machine: null, default_machine_slug: "devbox" } });

  await waitFor(() => expect(machineLinks().map((link) => link.getAttribute("aria-label"))).toEqual(["Open machine devbox", "Open machine labbox"]));
  expect(screen.queryByRole("img", { name: "the record’s own machine" })).toBeNull();
});

it.each([
  ["the storage list is not built", "/api/v1/storage", new Failure(501, "NOT_IMPLEMENTED")],
  ["the machine list is forbidden", "/api/v1/machines", new Failure(403, "FORBIDDEN")],
  ["the storage list fails", "/api/v1/storage", new Failure(500, "INTERNAL")],
])("says storage could not be loaded when %s", async (_, path, failure) => {
  renderNavigation("/", false, false, { ...storyAnswers(), [path]: failure });

  expect(await screen.findByText("Storage could not be loaded.")).toBeTruthy();
});

it("lists the Buckets and the Filesystems of no machine without machines, and never a machine's Filesystem", async () => {
  const imported = { ...analytics, id: "fs_d6jc2s8fctc5g3p2m7kg", slug: "dwd", uri: "external:dwd", protocol: "external", reader: null };
  renderNavigation("/", false, false, { ...storyAnswers(), "/api/v1/storage": page([analytics, archive, imported, work]), "/api/v1/machines": page([]) });

  expect(await screen.findByRole("link", { name: "Open bucket archive" })).toBeTruthy();
  const others = screen.getByRole("heading", { name: "Other filesystems" });
  expect(screen.getByRole("heading", { name: "Buckets" }).compareDocumentPosition(others) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(screen.getAllByRole("link", { name: /^Open filesystem / }).map((link) => [link.textContent, link.getAttribute("href")])).toEqual([["analytics", "/s/analytics"], ["dwd", "/s/dwd"]]);
  expect(screen.queryByRole("link", { name: /work/ })).toBeNull();
});

it("offers Add storage as a link to its page", async () => {
  renderNavigation("/", false, false);

  expect((await screen.findByRole("link", { name: "Add storage" })).getAttribute("href")).toBe("/add-storage");
});

it("is connected while the server answers the record's read, even with a refusal", async () => {
  renderNavigation("/", false, false, { ...storyAnswers(), "/api/v1/record": new Failure(403, "FORBIDDEN") });
  expect((await screen.findByRole("status", { name: `Connected to ${window.location.origin}` })).textContent).toBe(window.location.host);

  // No answer at all is a lost connection.
  cleanup();
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("Failed to fetch")));
  const root = createRootRoute({ component: () => <SidebarProvider><Sidebar /></SidebarProvider> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><ColorSchemeProvider><TooltipProvider><RouterProvider router={router} /></TooltipProvider></ColorSchemeProvider></QueryClientProvider>);
  expect(await screen.findByRole("status", { name: `Connection to ${window.location.origin} lost` })).toBeTruthy();
});
