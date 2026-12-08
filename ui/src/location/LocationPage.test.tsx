import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider, useLocation } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { machineKeys } from "../api/v1/machines";
import { TooltipProvider } from "../components/ui/tooltip";
import { parseRecordSearch, rememberChosenView } from "../navigation";
import { storageResource } from "../storage/machines";
import { archive, archiveRoot, Failure, fakeAPI, page, record, storyAnswers, work } from "../test/v1";
import { atlasUsage, workUsage } from "../test/v1-usage";
import { StorageLocationPage } from "./LocationPage";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it.each([
  ["no inventory", null, false],
  ["an inventory", archive.inventory_id, true],
])("offers a Bucket's file patterns only when it has %s", async (_, inventoryID, offered) => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const bucket = { ...archive, inventory_id: inventoryID };
  fakeAPI({ ...storyAnswers(), [`/api/v1/storage/${archive.id}`]: bucket });
  // The record already advertises summary, so the page decides on its first render.
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(machineKeys.record, { ...record, server: { features: ["file-patterns"] } });
  const location = { kind: "bucket" as const, relativePath: "", resource: storageResource(bucket, [], null, ["summary"]) };
  const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={{ view: "paths" }} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/s/archive"] }) });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

  await screen.findByRole("heading", { name: "Registered paths" });
  expect(screen.queryByRole("button", { name: "File patterns" }) !== null).toBe(offered);
});

it("honours an explicit Bucket Overview before and after an inventory is in use, and keeps the bare URL's Browse fallback", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const path = "/s/archive/atlas/";
  const overviewURL = `${path}?view=overview`;

  function openBucket(url: string, inventoryID: string | null) {
    const bucket = { ...archive, inventory_id: inventoryID };
    fakeAPI({
      ...storyAnswers(),
      [`/api/v1/storage/${archive.id}`]: bucket,
      [`/api/v1/storage/${archive.id}/path`]: new Failure(404, "PATH_NOT_REGISTERED"),
      [`/api/v1/storage/${archive.id}/paths`]: page([]),
      [`/api/v1/storage/${archive.id}/usage`]: inventoryID ? atlasUsage : new Failure(409, "INVENTORY_REQUIRED"),
      "/api/v1/paths/query": page([]),
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const location = { kind: "bucket" as const, relativePath: "atlas/", resource: storageResource(bucket, [], null, []) };
    const root = createRootRoute({
      component: () => <StorageLocationPage location={location} now={Date.now} search={parseRecordSearch(root.useSearch())} />,
    });
    const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [url] }), trailingSlash: "preserve" });
    const view = render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);
    return { router, unmount: view.unmount };
  }

  const empty = openBucket(overviewURL, null);
  const overview = within(await screen.findByRole("region", { name: "Overview" }));
  expect(await overview.findByText((_, element) => element?.getAttribute("role") === "status" && element.textContent === "This bucket has no inventory in use, so there is nothing to summarize. Its inventories page starts a listing or imports one.")).toBeTruthy();
  expect(overview.getByRole("link", { name: "Its inventories page" }).getAttribute("href")).toBe("/inventories/archive");
  expect(screen.queryByRole("region", { name: "Browse" })).toBeNull();
  expect(empty.router.state.location.href).toBe(overviewURL);
  empty.unmount();

  const listed = openBucket(overviewURL, archive.inventory_id);
  const totals = await within(await screen.findByRole("region", { name: "Overview" })).findByRole("region", { name: "Totals" });
  expect(totals.textContent).toBe("7.7 GiBsize322files");
  expect(listed.router.state.location.href).toBe(overviewURL);
  listed.unmount();

  rememberChosenView(archive.id, "overview");
  try {
    const bare = openBucket(path, null);
    const browse = within(await screen.findByRole("region", { name: "Browse" }));
    expect(await browse.findByText("No inventory in use.")).toBeTruthy();
    await waitFor(() => expect(bare.router.state.location.href).toBe(`${path}?view=browse`));
  } finally {
    window.localStorage.clear();
  }
});

it("opens a storage root with pinned views on the Overview, unless a view was chosen for it", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  function openRoot() {
    fakeAPI({
      ...storyAnswers(),
      [`/api/v1/storage/${archive.id}`]: archive,
      [`/api/v1/storage/${archive.id}/path`]: { ...archiveRoot, attributes: { "ui.view.big": JSON.stringify({ title: "Big", query: "view=paths&sort=size-desc" }) } },
      [`/api/v1/storage/${archive.id}/paths`]: page([]),
      [`/api/v1/storage/${archive.id}/usage`]: atlasUsage,
      [`/api/v1/storage/${archive.id}/entries`]: { ...page([]), warnings: [], listing: { source: "inventory", inventory_id: archive.inventory_id, observed_at: "2026-11-24T03:10:00Z", coverage: "full" } },
      "/api/v1/paths/query": page([]),
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const location = { kind: "bucket" as const, relativePath: "", resource: storageResource(archive, [], null, []) };
    const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={parseRecordSearch(root.useSearch())} /> });
    const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/s/archive/"] }), trailingSlash: "preserve" });
    const view = render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);
    return { router, unmount: view.unmount };
  }

  const landing = openRoot();
  await waitFor(() => expect(landing.router.state.location.search).toMatchObject({ view: "overview" }));
  landing.unmount();

  rememberChosenView(archive.id, "browse");
  try {
    const chosen = openRoot();
    await waitFor(() => expect(chosen.router.state.location.search).toMatchObject({ view: "browse" }));
  } finally {
    window.localStorage.clear();
  }
});

it.each(["overview", "browse"] as const)("puts a Bucket's file patterns last on %s, after the view's own content", async (view) => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  fakeAPI({
    ...storyAnswers(),
    [`/api/v1/storage/${archive.id}`]: archive,
    [`/api/v1/storage/${archive.id}/path`]: new Failure(404, "PATH_NOT_REGISTERED"),
    [`/api/v1/storage/${archive.id}/paths`]: page([]),
    [`/api/v1/storage/${archive.id}/usage`]: atlasUsage,
    [`/api/v1/storage/${archive.id}/entries`]: { ...page([]), warnings: [], listing: { source: "inventory", inventory_id: archive.inventory_id, observed_at: "2026-11-24T03:10:00Z", coverage: "full" } },
    [`/api/v1/storage/${archive.id}/file-patterns`]: new Failure(409, "INVENTORY_REQUIRED"),
    "/api/v1/paths/query": page([]),
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(machineKeys.record, { ...record, server: { features: ["file-patterns"] } });
  const location = { kind: "bucket" as const, relativePath: "atlas/", resource: storageResource(archive, [], null, ["summary"]) };
  const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={{ view }} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [`/s/archive/atlas/?view=${view}`] }), trailingSlash: "preserve" });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

  const content = await screen.findByRole("region", { name: view === "overview" ? "Overview" : "Browse" });
  const panel = await screen.findByRole("region", { name: "File patterns" });
  expect(content.compareDocumentPosition(panel) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(content.contains(panel)).toBe(false);
  expect(panel.nextElementSibling).toBeNull();
  expect(panel.parentElement!.firstElementChild!.contains(content)).toBe(true);
  expect(screen.getByRole("navigation", { name: "Location views" }).compareDocumentPosition(panel) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
});

it.each([
  ["full", "runs/empty", "This inventory lists no files under this folder."],
  ["truncated", "runs/identity", "This inventory lists no file under this folder that the summary could count."],
])("describes a disk folder with no counted files and %s coverage", async (coverage, relativePath, sentence) => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const disk = { ...work, inventory_id: archive.inventory_id };
  const route = `/api/v1/storage/${work.id}/file-patterns`;
  const { fetcher } = fakeAPI({
    ...storyAnswers(),
    [`/api/v1/storage/${work.id}`]: disk,
    [`/api/v1/storage/${work.id}/usage`]: { ...workUsage, path: relativePath },
    [route]: { inventory_id: workUsage.inventory_id, subtree: { file_count: 0 }, coverage },
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(machineKeys.record, { ...record, server: { features: ["file-patterns"] } });
  const location = { kind: "filesystem" as const, relativePath, resource: storageResource(disk, [], null, ["summary"]) };
  const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={{ view: "overview" }} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [`/s/work/${relativePath}`] }) });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

  const toggle = await screen.findByRole("button", { name: "File patterns", expanded: false });
  expect(fetcher.mock.calls.some(([url]) => String(url).startsWith(route))).toBe(false);
  fireEvent.click(toggle);
  expect(await screen.findByText(sentence)).toBeTruthy();
  expect(fetcher.mock.calls.some(([url]) => String(url) === `${route}?path=${encodeURIComponent(relativePath)}`)).toBe(true);
});

it("waits to read File patterns again after following a disk folder link in the same view", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const disk = { ...work, inventory_id: archive.inventory_id };
  const route = `/api/v1/storage/${work.id}/file-patterns`;
  const { fetcher } = fakeAPI({
    ...storyAnswers(),
    [`/api/v1/storage/${work.id}`]: disk,
    [`/api/v1/storage/${work.id}/usage`]: { ...workUsage, path: "runs" },
    [route]: {
      inventory_id: workUsage.inventory_id,
      subtree: { file_count: 3 },
      coverage: "full",
      abstained: true,
      immediate_folders: [{ name: "raw", layout_confirmed: true }],
    },
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(machineKeys.record, { ...record, server: { features: ["file-patterns"] } });
  const resource = storageResource(disk, [], null, ["summary"]);
  const root = createRootRoute({
    component: function DiskLocation() {
      const { pathname } = useLocation();
      const relativePath = pathname.slice("/s/work/".length);
      return <StorageLocationPage location={{ kind: "filesystem", relativePath, resource }} now={Date.now} search={parseRecordSearch(root.useSearch())} />;
    },
  });
  const router = createRouter({
    routeTree: root,
    history: createMemoryHistory({ initialEntries: ["/s/work/runs?view=overview"] }),
  });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

  const panel = within(await screen.findByRole("region", { name: "File patterns" }));
  fireEvent.click(screen.getByRole("button", { name: "File patterns", expanded: false }));
  fireEvent.click(await panel.findByRole("link", { name: "raw/" }));
  await waitFor(() => expect(router.state.location.href).toBe("/s/work/runs/raw?view=overview"));

  const requestedDestination = () => fetcher.mock.calls.some(([url]) => String(url) === `${route}?path=runs%2Fraw`);
  expect(requestedDestination()).toBe(false);
  fireEvent.click(await screen.findByRole("button", { name: "File patterns", expanded: false }));
  await waitFor(() => expect(requestedDestination()).toBe(true));
});
