import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider, useLocation } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { machineKeys } from "../api/v1/machines";
import { TooltipProvider } from "../components/ui/tooltip";
import { parseRecordSearch } from "../navigation";
import { storageResource } from "../storage/machines";
import { archive, archiveRoot, Failure, fakeAPI, page, record, storyAnswers, work } from "../test/v1";
import { atlasUsage, workUsage } from "../test/v1-usage";
import { StorageLocationPage } from "./LocationPage";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("keeps a Bucket's file patterns off Registered paths, an inventory or not", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  fakeAPI({ ...storyAnswers(), [`/api/v1/storage/${archive.id}`]: archive });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(machineKeys.record, { ...record, server: { features: ["file-patterns"] } });
  const location = { kind: "bucket" as const, relativePath: "", resource: storageResource(archive, [], null, ["summary"]) };
  const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={{ view: "paths" }} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/s/archive"] }) });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

  await screen.findByRole("heading", { name: "Registered paths" });
  expect(screen.queryByRole("button", { name: "File patterns" })).toBeNull();
});

it("honours an explicit Bucket Overview before and after an inventory is in use, and lands a bare URL with nothing registered on Files", async () => {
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
  expect(screen.queryByRole("region", { name: "Files" })).toBeNull();
  expect(empty.router.state.location.href).toBe(overviewURL);
  empty.unmount();

  const listed = openBucket(overviewURL, archive.inventory_id);
  const totals = await within(await screen.findByRole("region", { name: "Overview" })).findByRole("region", { name: "Totals" });
  expect(totals.textContent).toBe("7.7 GiBsize322files");
  expect(listed.router.state.location.href).toBe(overviewURL);
  listed.unmount();

  const bare = openBucket(path, null);
  const files = within(await screen.findByRole("region", { name: "Files" }));
  expect(await files.findByText("No inventory in use.")).toBeTruthy();
  await waitFor(() => expect(bare.router.state.location.href).toBe(`${path}?view=files`));
});

it.each([
  ["Registered paths where any path is registered inside", "", 3, "paths"],
  ["Files where nothing is registered inside", "", 0, "files"],
  ["Registered paths at once where the URL asks a query", "?q=kind%3Arun", 0, "paths"],
  ["the Overview where the URL asks a files query alone", "?o.q=ext%3Abam", 3, "overview"],
  ["the Overview from an earlier address's tag filter", "?o.t.area=results", 3, "overview"],
] as const)("lands a bare URL on %s, whatever view was stored before", async (_, query, total, view) => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  window.localStorage.setItem("varve.location.view", "overview");
  window.localStorage.setItem(`varve.location.view.${archive.id}`, "overview");
  try {
    fakeAPI({
      ...storyAnswers(),
      [`/api/v1/storage/${archive.id}`]: archive,
      [`/api/v1/storage/${archive.id}/path`]: { ...archiveRoot, attributes: { "ui.view.big": JSON.stringify({ title: "Big", query: "view=paths&sort=-size" }) } },
      [`/api/v1/storage/${archive.id}/paths`]: page([]),
      [`/api/v1/storage/${archive.id}/usage`]: atlasUsage,
      [`/api/v1/storage/${archive.id}/entries`]: { ...page([]), warnings: [], listing: { source: "inventory", inventory_id: archive.inventory_id, observed_at: "2026-11-24T03:10:00Z", coverage: "full" } },
      "/api/v1/paths/query": { ...page([]), total },
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const location = { kind: "bucket" as const, relativePath: "", resource: storageResource(archive, [], null, ["summary"]) };
    const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={parseRecordSearch(root.useSearch())} /> });
    const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [`/s/archive/${query}`] }), trailingSlash: "preserve" });
    render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

    await waitFor(() => expect(router.state.location.search).toMatchObject({ view }));
    const tabs = screen.getByRole("navigation", { name: "Location views" });
    expect(within(tabs).getAllByRole("link").map((link) => link.firstChild?.textContent)).toEqual(["Registered paths", "Files", "Overview"]);
    expect(within(tabs).getByRole("link", { current: "page" }).firstChild?.textContent).toBe({ paths: "Registered paths", files: "Files", overview: "Overview" }[view]);
  } finally {
    window.localStorage.clear();
  }
});

it("puts a Bucket's file patterns last on the Overview, after its own content", async () => {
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
  const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={{ view: "overview" }} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/s/archive/atlas/?view=overview"] }), trailingSlash: "preserve" });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

  const content = await screen.findByRole("region", { name: "Overview" });
  const panel = await screen.findByRole("region", { name: "File patterns" });
  expect(content.compareDocumentPosition(panel) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(content.contains(panel)).toBe(false);
  expect(panel.nextElementSibling).toBeNull();
  expect(panel.previousElementSibling).toBe(content);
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

it("carries the tag terms from Registered paths to the Overview, names what stays behind, and carries the Overview's back, keeping both queries", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  fakeAPI({
    ...storyAnswers(),
    [`/api/v1/storage/${archive.id}`]: archive,
    [`/api/v1/storage/${archive.id}/path`]: new Failure(404, "PATH_NOT_REGISTERED"),
    [`/api/v1/storage/${archive.id}/paths`]: page([]),
    [`/api/v1/storage/${archive.id}/usage`]: atlasUsage,
    "/api/v1/paths/query": { ...page([]), total: 3 },
  });
  const open = (query: string) => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const location = { kind: "bucket" as const, relativePath: "atlas/", resource: storageResource(archive, [], null, ["summary"]) };
    const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={parseRecordSearch(root.useSearch())} /> });
    const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [`/s/archive/atlas/?${query}`] }), trailingSlash: "preserve" });
    render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);
  };
  const tab = (name: string) => new URL(within(screen.getByRole("navigation", { name: "Location views" })).getByRole("link", { name: new RegExp(`^${name}`) }).getAttribute("href")!, "http://varve.test").searchParams;
  const q = "area:results @nextflow.cpu-hours:*";

  open(new URLSearchParams({ view: "paths", q, "o.q": "ext:bam" }).toString());
  await screen.findByRole("heading", { name: "Registered paths" });
  expect(Object.fromEntries(tab("Overview"))).toEqual({ view: "overview", q, "o.q": "ext:bam area:results" });
  cleanup();

  open(new URLSearchParams({ view: "overview", q, "o.q": "ext:bam area:work" }).toString());
  const line = await screen.findByText(/^Not applied here:/);
  expect(line.textContent).toBe("Not applied here: @nextflow.cpu-hours:* · it filters registered paths, not files · Show them on Registered paths");
  expect(line.closest("section")?.getAttribute("aria-label")).toBe("Overview filters");
  const shown = new URL(within(line).getByRole("link", { name: "Show them on Registered paths" }).getAttribute("href")!, "http://varve.test");
  expect([shown.pathname, Object.fromEntries(shown.searchParams)]).toEqual(["/s/archive/atlas/", { view: "paths", q: "@nextflow.cpu-hours:* area:work", "o.q": "ext:bam area:work" }]);
  expect(Object.fromEntries(tab("Registered paths"))).toEqual({ view: "paths", q: "@nextflow.cpu-hours:* area:work", "o.q": "ext:bam area:work" });
  cleanup();

  // Through Files, which keeps both queries, they carry all the same.
  open(new URLSearchParams({ view: "files", q, "o.q": "ext:bam area:work" }).toString());
  await screen.findByRole("navigation", { name: "Location views" });
  expect(Object.fromEntries(tab("Registered paths"))).toEqual({ view: "paths", q: "@nextflow.cpu-hours:* area:work", "o.q": "ext:bam area:work" });
  expect(Object.fromEntries(tab("Overview"))).toEqual({ view: "overview", q, "o.q": "ext:bam area:results" });
  cleanup();

  // An earlier address's tag filter is read as the Overview's query.
  open(new URLSearchParams({ view: "overview", "o.t.area": "results" }).toString());
  await screen.findByRole("searchbox", { name: "Filter files" });
  expect(screen.getAllByTestId("query-pill").map((pill) => pill.title)).toEqual(["area:results"]);
});
