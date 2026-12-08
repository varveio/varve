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

it("draws a registered path's About beside its tabs, before them in reading order, and moves it above them from the title row", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  window.localStorage.clear();
  fakeAPI({ ...storyAnswers(), [`/api/v1/storage/${archive.id}`]: archive, [`/api/v1/storage/${archive.id}/path`]: archiveRoot });
  function open() {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const location = { kind: "bucket" as const, relativePath: "", resource: storageResource(archive, [], null, []) };
    const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={{ view: "paths" }} /> });
    const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/s/archive"] }) });
    render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);
  }

  open();
  const about = await screen.findByRole("complementary", { name: "About archive" });
  expect(within(about).getByRole("heading", { level: 2, name: "About" })).toBeTruthy();
  // About and the tabs share one body, About first, whatever the width.
  const tabs = screen.getByRole("navigation", { name: "Location views" });
  const body = about.parentElement!;
  expect(body.classList.contains("location-body")).toBe(true);
  expect(body.contains(tabs)).toBe(true);
  expect(about.compareDocumentPosition(tabs) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(body.hasAttribute("data-about")).toBe(false);
  // Skip to contents, About's first stop, moves focus past it to the first view.
  const skip = within(about).getByRole("button", { name: "Skip to contents" });
  expect(about.querySelector("a, button")).toBe(skip);
  fireEvent.click(skip);
  expect(document.activeElement).toBe(within(tabs).getAllByRole("link")[0]);

  // The title row's About moves it; it opens no sheet over the page.
  expect(screen.queryByRole("button", { name: "Details" })).toBeNull();
  const toggle = screen.getByRole("button", { name: "About beside the contents" });
  expect(toggle.getAttribute("aria-pressed")).toBe("true");
  fireEvent.click(toggle);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(toggle.getAttribute("aria-pressed")).toBe("false");
  expect(body.getAttribute("data-about")).toBe("top");
  expect(window.localStorage.getItem("varve.about.side")).toBe("false");

  // The browser keeps the choice.
  cleanup();
  open();
  await screen.findByRole("complementary", { name: "About archive" });
  expect(screen.getByRole("button", { name: "About beside the contents" }).getAttribute("aria-pressed")).toBe("false");
  expect(document.querySelector(".location-body")?.getAttribute("data-about")).toBe("top");
  window.localStorage.clear();
});

it("gives a registered file's page its record alone, with no views and nothing to move", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  function open(path: string, kind: "object" | "prefix") {
    const row = { ...archiveRoot, path, description: "One table.", observation: { ...archiveRoot.observation, kind, entry: { size_bytes: 10, allocated_bytes: null, last_modified_at: null }, subtree: null } };
    fakeAPI({ ...storyAnswers(), [`/api/v1/storage/${archive.id}`]: archive, [`/api/v1/storage/${archive.id}/path`]: row, "/api/v1/paths/query": page([]) });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const location = { kind: "bucket" as const, relativePath: path, resource: storageResource(archive, [], null, []) };
    const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={{}} /> });
    const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [`/s/archive/${path}`] }), trailingSlash: "preserve" });
    render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);
    return router;
  }

  const router = open("atlas/a.csv", "object");
  const about = await screen.findByRole("complementary", { name: "About a.csv" });
  expect(within(about).getByText("One table.")).toBeTruthy();
  expect(about.parentElement!.getAttribute("data-about")).toBe("alone");
  expect(screen.queryByRole("navigation", { name: "Location views" })).toBeNull();
  expect(screen.queryByRole("button", { name: "About beside the contents" })).toBeNull();
  expect(within(about).queryByRole("button", { name: "Skip to contents" })).toBeNull();
  expect(router.state.location.href).toBe("/s/archive/atlas/a.csv");

  // A key ending in a slash is a folder, even where only its marker object was found.
  cleanup();
  open("atlas/", "object");
  await screen.findByRole("complementary", { name: "About atlas/" });
  expect(screen.getByRole("navigation", { name: "Location views" })).toBeTruthy();
  expect(screen.getByRole("button", { name: "About beside the contents" })).toBeTruthy();
});

/** holdPathRead holds the read of `path` until the returned release is called. */
function holdPathRead(path: string) {
  let release = () => undefined as void;
  const held = new Promise<void>((resolve) => { release = resolve; });
  const served = vi.mocked(fetch).getMockImplementation()!;
  vi.stubGlobal("fetch", vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = new URL(String(input), "http://varve.test");
    if (url.pathname.endsWith("/path") && url.searchParams.get("path") === path) await held;
    return served(input, init);
  }));
  return release;
}

it("keeps the page's body and its views mounted while the next path is read", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const atlas = { ...archiveRoot, path: "atlas/", description: "The atlas." };
  fakeAPI({ ...storyAnswers(), [`/api/v1/storage/${archive.id}`]: archive, [`/api/v1/storage/${archive.id}/path`]: (url: URL) => url.searchParams.get("path") === "atlas/" ? atlas : archiveRoot, "/api/v1/paths/query": page([]) });
  const release = holdPathRead("atlas/");
  const resource = storageResource(archive, [], null, []);
  function Page() {
    const relativePath = useLocation().pathname.replace(/^\/s\/archive\/?/, "");
    return <StorageLocationPage location={{ kind: "bucket", relativePath, resource }} now={Date.now} search={{ view: "paths" }} />;
  }
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const router = createRouter({ routeTree: createRootRoute({ component: Page }), history: createMemoryHistory({ initialEntries: ["/s/archive"] }), trailingSlash: "preserve" });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

  await screen.findByRole("complementary", { name: "About archive" });
  const body = document.querySelector(".location-body")!;
  const tabs = screen.getByRole("navigation", { name: "Location views" });

  await router.navigate({ href: "/s/archive/atlas/?view=paths" });
  await waitFor(() => expect(screen.queryByRole("complementary", { name: "About archive" })).toBeNull());
  expect(document.querySelector(".location-body")).toBe(body);
  expect(body.getAttribute("data-about")).toBe("none");
  expect(screen.getByRole("navigation", { name: "Location views" })).toBe(tabs);

  release();
  expect(within(await screen.findByRole("complementary", { name: "About atlas/" })).getByText("The atlas.")).toBeTruthy();
  expect(document.querySelector(".location-body")).toBe(body);
  expect(body.hasAttribute("data-about")).toBe(false);
  expect(screen.getByRole("navigation", { name: "Location views" })).toBe(tabs);
});

it("names no view in a file's address while its read is pending, though its count answered first", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const file = { ...archiveRoot, path: "atlas/a.csv", description: "One table.", observation: { ...archiveRoot.observation, kind: "object", entry: { size_bytes: 10, allocated_bytes: null, last_modified_at: null }, subtree: null } };
  fakeAPI({ ...storyAnswers(), [`/api/v1/storage/${archive.id}`]: archive, [`/api/v1/storage/${archive.id}/path`]: file, "/api/v1/paths/query": page([]) });
  const release = holdPathRead("atlas/a.csv");
  const location = { kind: "bucket" as const, relativePath: "atlas/a.csv", resource: storageResource(archive, [], null, []) };
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const router = createRouter({ routeTree: createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={{}} /> }), history: createMemoryHistory({ initialEntries: ["/s/archive/atlas/a.csv"] }), trailingSlash: "preserve" });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

  await waitFor(() => expect(vi.mocked(fetch).mock.calls.some(([input]) => String(input).includes("/paths/query"))).toBe(true));
  await waitFor(() => expect(client.isFetching({ predicate: (query) => !query.queryKey.includes("atlas/a.csv") })).toBe(0));
  expect(router.state.location.href).toBe("/s/archive/atlas/a.csv");

  release();
  await screen.findByRole("complementary", { name: "About a.csv" });
  expect(router.state.location.href).toBe("/s/archive/atlas/a.csv");
  expect(screen.queryByRole("navigation", { name: "Location views" })).toBeNull();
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
  // A path that is not registered has no About.
  expect(screen.queryByRole("complementary")).toBeNull();
  expect(screen.queryByRole("button", { name: "About beside the contents" })).toBeNull();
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

/** openForReset opens the archive's root at `href`, its bare address landing on Registered paths when `registered` paths are inside, else Files. */
function openForReset(href: string, registered: number) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  fakeAPI({
    ...storyAnswers(),
    [`/api/v1/storage/${archive.id}`]: archive,
    [`/api/v1/storage/${archive.id}/path`]: archiveRoot,
    [`/api/v1/storage/${archive.id}/paths`]: page([]),
    "/api/v1/paths/query": { ...page([]), total: registered },
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const location = { kind: "bucket" as const, relativePath: "", resource: storageResource(archive, [], null, ["summary"]) };
  const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={parseRecordSearch(root.useSearch())} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [href] }), trailingSlash: "preserve" });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);
  return router;
}

const reset = () => screen.queryByRole("link", { name: "Reset view" });
// The test's one route spells the address without its last slash.
const resetSearch = () => new URL(reset()!.getAttribute("href")!, "http://varve.test").search;

it("offers Reset view once the view differs from the bare address's, and keeps the inventory chosen", async () => {
  const router = openForReset("/s/archive/?view=paths&sort=-size&q=kind%3Arun&inventory=inv_1", 3);

  await waitFor(() => expect(resetSearch()).toBe("?inventory=inv_1"));
  // Beside the Views menu.
  expect(reset()!.nextElementSibling?.textContent).toBe("Views");
  fireEvent.click(reset()!);
  await waitFor(() => expect(router.state.location.searchStr).toBe("?view=paths&inventory=inv_1"));
  expect(reset()).toBeNull();

  // The view the bare address opens, asked for by name, is still the default; another view is not.
  await router.navigate({ href: "/s/archive/?view=files" });
  await waitFor(() => expect(resetSearch()).toBe(""));
  await router.navigate({ href: "/s/archive/?view=paths" });
  await waitFor(() => expect(reset()).toBeNull());
});

it.each([
  ["Registered paths, with a default measure and the Overview's own parameters", "?view=paths&measure=size&o.q=ext%3Abam&o.res=day", 3],
  ["Files, with what only Registered paths and the Overview read", "?view=files&q=kind%3Arun&cols=t%3Aproject&row=project&nest=1&measure=files", 0],
] as const)("offers no Reset view on %s", async (_, query, registered) => {
  const router = openForReset(`/s/archive/${query}`, registered);

  await waitFor(() => expect(router.state.location.searchStr).toBe(query));
  await screen.findByRole("navigation", { name: "Location views" });
  await waitFor(() => expect(screen.getByRole("link", { current: "page" }).textContent).toMatch(registered ? /^Registered paths/ : /^Files/));
  expect(reset()).toBeNull();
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
});
