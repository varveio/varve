import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider, useLocation } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { TooltipProvider } from "../components/ui/tooltip";
import { rowKeys } from "../explorer/legacyRows";
import { invalidateAfterUse } from "../inventories/InventoryPanel";
import { pageQuery } from "../overview/analysis";
import { parseRecordSearch, parseSearch, stringifySearch } from "../navigation";
import { utcDate } from "../paths/RelativeTime";
import { storageResource } from "../storage/machines";
import { archive, archiveRoot, Failure, fakeAPI, page, record, storyAnswers, work } from "../test/v1";
import { v1Entry } from "../test/v1-explorer";
import { archiveInUse } from "../test/v1-inventories";
import { atlasUsage, measure } from "../test/v1-usage";
import { HomePage, StorageLocationPage } from "./LocationPage";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

/** lensLabel is a lens tab's word, without its icon and its count. */
const lensLabel = (link: HTMLElement) => [...link.childNodes].find((node) => node.nodeType === Node.TEXT_NODE)?.textContent;

it("says a folder an inventory analysis registered is registered automatically, with the outline mark, why and how a person registers it", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  window.localStorage.clear();
  fakeAPI({ ...storyAnswers(), [`/api/v1/storage/${archive.id}`]: archive, [`/api/v1/storage/${archive.id}/path`]: { ...archiveRoot, registration_method: "parent" } });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const location = { kind: "bucket" as const, relativePath: "", resource: storageResource(archive, [], null, []) };
  const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={{ view: "paths" }} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/s/archive"] }) });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

  const card = await screen.findByRole("complementary", { name: "Registered automatically: archive" });
  const heading = await within(card).findByRole("heading", { level: 2, name: "Registered automatically" });
  expect(heading.previousElementSibling?.getAttribute("fill")).toBe("none");
  expect(card.querySelector(".registered-when")).toBeNull();
  expect(within(card).getByText(/Varve registered this folder to keep its totals. A description, tag or attribute makes the registration yours/)).toBeTruthy();
});

it("gives the command that prints a folder an inventory analysis registered the flag that shows it", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  window.localStorage.clear();
  fakeAPI({ ...storyAnswers(), [`/api/v1/storage/${archive.id}`]: archive, [`/api/v1/storage/${archive.id}/path`]: { ...archiveRoot, path: "atlas/", registration_method: "parent" } });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const location = { kind: "bucket" as const, relativePath: "atlas/", resource: storageResource(archive, [], null, []) };
  const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={{ view: "paths" }} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/s/archive/atlas/"] }), trailingSlash: "preserve" });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

  const card = await screen.findByRole("complementary", { name: "Registered automatically: atlas/" });
  expect(card.querySelector(".record-show-panel code")?.textContent).toBe("$ varve show --include-automatic archive:atlas/");
});

it("draws a registered path's Registered card beside its lenses, before them in reading order, with nothing that moves it", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  window.localStorage.clear();
  fakeAPI({ ...storyAnswers(), [`/api/v1/storage/${archive.id}`]: archive, [`/api/v1/storage/${archive.id}/path`]: { ...archiveRoot, description: "The lab's archive." } });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const location = { kind: "bucket" as const, relativePath: "", resource: storageResource(archive, [], null, []) };
  const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={{ view: "paths" }} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/s/archive"] }) });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

  const card = await screen.findByRole("complementary", { name: "Registered: archive" });
  expect(await within(card).findByRole("heading", { level: 2, name: "Registered" })).toBeTruthy();
  // Its head says when the path was registered; the description is the card's first part. It is
  // clamped to four lines, so a long one does not fill the panel: a short one fits and offers nothing more.
  expect(card.querySelector(".registered-when")?.textContent).toBe("registered 19 Nov 2026, 11:41 UTC");
  const lead = screen.getByRole("region", { name: "About this path" });
  // A root's description has four lines before "more"; a folder's, three.
  expect(within(lead).getByText("The lab's archive.").className).toBe("description-text description-clamped clamp-4");
  expect(within(lead).queryByRole("button", { name: /more/i })).toBeNull();
  // A root shows no command here, its listing's own is the one on the page; the panel does not say the description again.
  expect(within(lead).queryByText(/^varve show/)).toBeNull();
  expect(within(card).queryByText("The lab's archive.")).toBeNull();
  expect(lead.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  // The card and the lenses share one grid, the card first, whatever the width.
  const tabs = screen.getByRole("navigation", { name: "Location views" });
  const grid = card.parentElement!;
  expect(grid.className).toBe("location-grid");
  expect(grid.hasAttribute("data-record")).toBe(false);
  expect(grid.contains(tabs)).toBe(true);
  expect(card.compareDocumentPosition(tabs) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  // Skip to contents moves focus past the card to the first lens.
  fireEvent.click(within(card).getByRole("button", { name: "Skip to contents" }));
  expect(document.activeElement).toBe(within(tabs).getAllByRole("link")[0]);

  // Where the page is narrow the card is folded, and Show record opens it in place: no sheet over the page.
  expect(screen.queryByRole("button", { name: "Details" })).toBeNull();
  const show = within(card).getByRole("button", { name: "Show record" });
  expect(show.getAttribute("aria-expanded")).toBe("false");
  expect(document.getElementById(show.getAttribute("aria-controls")!)?.className).toBe("registered-body");
  fireEvent.click(show);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect([show.textContent, show.getAttribute("aria-expanded"), card.hasAttribute("data-expanded")]).toEqual(["Show less of the record", "true", true]);

  // The record has one place: the title row has nothing that moves it, and the browser keeps no choice.
  expect(screen.queryByRole("button", { name: "About beside the contents" })).toBeNull();
  expect(window.localStorage.getItem("varve.about.side")).toBeNull();
});

it("gives a registered file's page its record alone, with no views and nothing to skip to or unfold", async () => {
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
  const card = await screen.findByRole("complementary", { name: "Registered: a.csv" });
  // The card holds the whole record, its description first, and stays open: there are no contents to fold it above.
  expect(await screen.findByText("One table.")).toBeTruthy();
  expect(card.parentElement!.getAttribute("data-record")).toBe("alone");
  expect(card.hasAttribute("data-alone")).toBe(true);
  expect(screen.queryByRole("navigation", { name: "Location views" })).toBeNull();
  expect(within(card).queryByRole("button", { name: "Skip to contents" })).toBeNull();
  expect(within(card).queryByRole("button", { name: "Show record" })).toBeNull();
  expect(router.state.location.href).toBe("/s/archive/atlas/a.csv");

  // A key ending in a slash is a folder, even where only its marker object was found.
  cleanup();
  open("atlas/", "object");
  const folder = await screen.findByRole("complementary", { name: "Registered: atlas/" });
  expect(await screen.findByRole("navigation", { name: "Location views" })).toBeTruthy();
  expect(folder.parentElement!.hasAttribute("data-record")).toBe(false);
  expect(within(folder).getByRole("button", { name: "Skip to contents" })).toBeTruthy();
  expect(within(folder).getByRole("button", { name: "Show record" })).toBeTruthy();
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

it("keeps the page's grid and its views mounted while the next path is read, its Registered card a skeleton meanwhile", async () => {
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

  const first = await screen.findByRole("complementary", { name: "Registered: archive" });
  await within(first).findByRole("heading", { level: 2, name: "Registered" });
  const grid = document.querySelector(".location-grid")!;
  const tabs = screen.getByRole("navigation", { name: "Location views" });

  // While the next path's record is read its card holds its place, and says so.
  await router.navigate({ href: "/s/archive/atlas/?view=paths" });
  const pending = await screen.findByRole("complementary", { name: "Registered: atlas/" });
  expect(within(pending).getByRole("status", { name: "Reading the record" })).toBeTruthy();
  expect(document.querySelector(".location-grid")).toBe(grid);
  expect(screen.getByRole("navigation", { name: "Location views" })).toBe(tabs);

  release();
  await screen.findByRole("complementary", { name: "Registered: atlas/" });
  expect(await screen.findByText("The atlas.")).toBeTruthy();
  expect(screen.queryByRole("status", { name: "Reading the record" })).toBeNull();
  expect(document.querySelector(".location-grid")).toBe(grid);
  expect(screen.getByRole("navigation", { name: "Location views" })).toBe(tabs);
});

it("names no view in a file's address, while its read is pending though its count answered first, or after", async () => {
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
  await screen.findByRole("complementary", { name: "Registered: a.csv" });
  expect(await screen.findByText("One table.")).toBeTruthy();
  expect(router.state.location.href).toBe("/s/archive/atlas/a.csv");
  expect(screen.queryByRole("navigation", { name: "Location views" })).toBeNull();
});

it("honors an explicit Bucket Overview before and after an inventory is in use, and opens a bare URL on Inside without naming it", async () => {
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
  // A path that is not registered says so in its Registered card; nothing above it is registered either.
  const card = screen.getByRole("complementary", { name: "Not registered: atlas/" });
  expect(await within(card).findByRole("heading", { level: 2, name: "Not registered" })).toBeTruthy();
  expect(card.querySelector(".registered-body")?.textContent).toBe("This path has no description, tags or attributes of its own.");
  expect(screen.queryByText("This path is not registered")).toBeNull();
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
  // The address stays bare: no view is written into it, and nothing stands in for the page meanwhile.
  expect(within(screen.getByRole("navigation", { name: "Location views" })).getByRole("link", { current: "page" }).textContent).toBe("Inside");
  expect(bare.router.state.location.href).toBe(path);
});

it.each([
  // Unasked, a storage's root opens on Inside, as every folder below it does.
  ["Inside at a storage's root where paths are registered inside", "", "", 3, "files"],
  ["Inside at a storage's root where nothing is registered inside", "", "", 0, "files"],
  ["Inside at a storage's root where the URL asks an order Inside has", "", "?sort=-size", 3, "files"],
  ["Inside at a folder below the root where paths are registered inside", "atlas/", "", 3, "files"],
  ["Inside at a folder below the root where nothing is registered inside", "atlas/", "", 0, "files"],
  ["Inside at a folder below the root where the URL asks an order Inside has", "atlas/", "?sort=-size", 3, "files"],
  ["Registered paths where the URL asks a query", "", "?q=kind%3Arun", 0, "paths"],
  ["Registered paths where the URL groups", "", "?group=t%3Aproject", 3, "paths"],
  ["Registered paths where the URL chooses columns", "", "?cols=t%3Aproject", 3, "paths"],
  ["Registered paths where the URL nests", "", "?nest=1", 3, "paths"],
  ["Registered paths where the URL asks an order only that table has", "", "?sort=-project", 3, "paths"],
  ["Registered paths at a folder below the root where the URL asks a query", "atlas/", "?q=kind%3Arun", 3, "paths"],
  ["the Overview where the URL asks a files query alone", "", "?o.q=ext%3Abam", 3, "overview"],
  ["the Overview at a folder below the root where the URL asks a files query alone", "atlas/", "?o.q=ext%3Abam", 3, "overview"],
  ["Registered paths where the URL asks both queries", "", "?q=kind%3Arun&o.q=ext%3Abam", 3, "paths"],
  ["the view the URL names, whatever else it asks", "", "?view=inside&q=kind%3Arun", 3, "files"],
  ["the view the URL names at a folder below the root", "atlas/", "?view=overview", 3, "overview"],
] as const)("opens a bare URL on %s, and leaves the address as it is, whatever view was stored before", async (_, relativePath, query, total, view) => {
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
      [`/api/v1/storage/${archive.id}/entries`]: { ...page([]), warnings: [], listing: { source: "inventory", inventory_id: archive.inventory_id, observed_at: "2026-11-24T03:10:00Z", current_through: "2026-11-24T03:10:00Z", coverage: "full" } },
      "/api/v1/paths/query": { ...page([]), total },
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const location = { kind: "bucket" as const, relativePath, resource: storageResource(archive, [], null, ["summary"]) };
    const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={parseRecordSearch(root.useSearch())} /> });
    // The address's parameters are read as text, as the app's router reads them.
    const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [`/s/archive/${relativePath}${query}`] }), parseSearch, stringifySearch, trailingSlash: "preserve" });
    render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

    // The lens is chosen at once, from the address alone: nothing stands in for the page while a count is read.
    const tabs = await screen.findByRole("navigation", { name: "Location views" });
    expect(screen.queryByLabelText("Opening")).toBeNull();
    const links = within(tabs).getAllByRole("link");
    expect(links.map(lensLabel)).toEqual(["Inside", "Registered paths", "Overview"]);
    expect(links.every((link) => link.className === "lens")).toBe(true);
    expect(lensLabel(within(tabs).getByRole("link", { current: "page" }))).toBe({ paths: "Registered paths", files: "Inside", overview: "Overview" }[view]);
    // The count of what is registered inside changes nothing, and no view is written into the address.
    await waitFor(() => expect(links[1].textContent).toBe(`Registered paths, ${total}`));
    expect(lensLabel(within(tabs).getByRole("link", { current: "page" }))).toBe({ paths: "Registered paths", files: "Inside", overview: "Overview" }[view]);
    expect(router.state.location.searchStr).toBe(query);
  } finally {
    window.localStorage.clear();
  }
});

/**
 * openForReset opens the archive's root, or its folder `relativePath`, at `href`, with `registered`
 * paths inside; the root's bare address opens the Overview, a folder's opens Inside.
 */
function openForReset(href: string, registered: number, relativePath = "") {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  fakeAPI({
    ...storyAnswers(),
    [`/api/v1/storage/${archive.id}`]: archive,
    [`/api/v1/storage/${archive.id}/path`]: archiveRoot,
    [`/api/v1/storage/${archive.id}/paths`]: page([]),
    "/api/v1/paths/query": { ...page([]), total: registered },
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const location = { kind: "bucket" as const, relativePath, resource: storageResource(archive, [], null, ["summary"]) };
  const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={parseRecordSearch(root.useSearch())} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [href] }), trailingSlash: "preserve" });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);
  return router;
}

const reset = () => screen.queryByRole("link", { name: "Reset view" });
// The test's one route spells the address without its last slash.
const resetSearch = () => new URL(reset()!.getAttribute("href")!, "http://varve.test").search;

it("offers Reset view once the lens shown has a choice of its own, and keeps the lens and the inventory chosen", async () => {
  const router = openForReset("/s/archive/?view=paths&sort=-size&q=kind%3Arun&inventory=inv_1", 3);

  await waitFor(() => expect(resetSearch()).toBe("?view=paths&inventory=inv_1"));
  // Beside the Views menu.
  expect(reset()!.nextElementSibling?.textContent).toBe("Views");
  fireEvent.click(reset()!);
  // The lens stays, with nothing chosen in it, and offers no reset.
  await waitFor(() => expect(router.state.location.searchStr).toBe("?view=paths&inventory=inv_1"));
  await waitFor(() => expect(reset()).toBeNull());
  expect(screen.getByRole("link", { current: "page" }).textContent).toMatch(/^Registered paths/);

  // Another lens alone is no choice; a choice of the lens's own is.
  await router.navigate({ href: "/s/archive/?view=overview" });
  await waitFor(() => expect(screen.getByRole("link", { current: "page" }).textContent).toMatch(/^Overview/));
  expect(reset()).toBeNull();
  await router.navigate({ href: "/s/archive/?view=overview&measure=files" });
  await waitFor(() => expect(resetSearch()).toBe("?view=overview"));
  await router.navigate({ href: "/s/archive/?view=inside" });
  await waitFor(() => expect(screen.getByRole("link", { current: "page" }).textContent).toMatch(/^Inside/));
  expect(reset()).toBeNull();
  await router.navigate({ href: "/s/archive/atlas/?view=inside&sort=modified" });
  await waitFor(() => expect(resetSearch()).toBe("?view=inside"));
});

it.each([
  ["no Reset view on the root's Overview, with nothing but its name", "", "?view=overview", /^Overview/, false],
  ["no Reset view on the root's Overview, with what only Registered paths and Inside read", "", "?view=overview&q=kind%3Arun&cols=t%3Aproject&row=project&nest=1&sort=-size", /^Overview/, false],
  ["no Reset view on the root's Inside, with nothing but its name", "", "?view=inside", /^Inside/, false],
  ["no Reset view on a folder's Inside, with what only Registered paths and the Overview read", "atlas/", "?view=inside&q=kind%3Arun&cols=t%3Aproject&row=project&nest=1&measure=files", /^Inside/, false],
  ["no Reset view on Registered paths, with a default measure and the Overview's own parameters alone", "", "?view=paths&measure=size&o.q=ext%3Abam&o.res=day", /^Registered paths/, false],
  ["no Reset view on a folder's Overview, with nothing but its name", "atlas/", "?view=overview", /^Overview/, false],
] as const)("offers %s", async (_, relativePath, query, current, offered) => {
  const router = openForReset(`/s/archive/${relativePath}${query}`, 3, relativePath);

  await waitFor(() => expect(router.state.location.searchStr).toBe(query));
  await screen.findByRole("navigation", { name: "Location views" });
  await waitFor(() => expect(screen.getByRole("link", { current: "page" }).textContent).toMatch(current));
  expect(reset() !== null).toBe(offered);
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

  // Through Inside, which keeps both queries, they carry all the same; an address that spells it by its earlier name is read too.
  open(new URLSearchParams({ view: "files", q, "o.q": "ext:bam area:work" }).toString());
  await screen.findByRole("navigation", { name: "Location views" });
  expect(Object.fromEntries(tab("Registered paths"))).toEqual({ view: "paths", q: "@nextflow.cpu-hours:* area:work", "o.q": "ext:bam area:work" });
  expect(Object.fromEntries(tab("Overview"))).toEqual({ view: "overview", q, "o.q": "ext:bam area:results" });
  expect(screen.getByRole("link", { current: "page" }).textContent).toMatch(/^Inside/);
});

/**
 * openAtlas opens the Bucket prefix atlas/ at `query`: it is not registered and the root above it
 * is, tagged project: atlas; the inventory lists two folders and one file directly there, and
 * the usage read counts two files directly there, the second being the prefix's own marker.
 */
function openAtlas(query: string, shape?: { items: ReturnType<typeof v1Entry>[]; usage: unknown }) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const rootRow = { ...archiveRoot, tags: { project: "atlas" }, effective_tags: { project: { value: "atlas", inherited: false, inherited_from: null } } };
  const entries = {
    listing: { source: "inventory", inventory_id: archive.inventory_id, observed_at: "2026-11-24T03:10:00Z", current_through: "2026-11-24T03:10:00Z", coverage: "full" },
    pricing: { service: "aws-s3", region: "us-east-1", dimensions: {}, currency: "USD", rates_as_of: "2026-11-21", price_basis: "provider" },
    items: shape?.items ?? [
      v1Entry({ path: "atlas/2026/", listing_stats: { count: 310, bytes: 8246337208 } }, "atlas/"),
      v1Entry({ path: "atlas/drafts/", listing_stats: { count: 10, bytes: 3661768 } }, "atlas/"),
      v1Entry({ path: "atlas/README.md", type: "object", listing_exact: { bytes: 1000 } }, "atlas/"),
    ],
    total: shape?.items.length ?? 3,
    next_cursor: null,
    warnings: [],
  };
  const api = fakeAPI({
    ...storyAnswers(),
    [`/api/v1/storage/${archive.id}`]: archive,
    [`/api/v1/storage/${archive.id}/path`]: (url: URL) => url.searchParams.get("path") === "" ? rootRow : new Failure(404, "PATH_NOT_REGISTERED", "not registered", { nearest_registered_path: "" }),
    [`/api/v1/storage/${archive.id}/paths`]: page([]),
    [`/api/v1/storage/${archive.id}/usage`]: shape?.usage ?? atlasUsage,
    [`/api/v1/storage/${archive.id}/entries`]: entries,
    "/api/v1/paths/query": page([]),
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const location = { kind: "bucket" as const, relativePath: "atlas/", resource: storageResource(archive, [], null, []) };
  const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={parseRecordSearch(root.useSearch())} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [`/s/archive/atlas/${query}`] }), parseSearch, stringifySearch, trailingSlash: "preserve" });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);
  /** asked are the searches of the requests sent to the path of the API that ends in `suffix`. */
  const asked = (suffix: string) => api.fetcher.mock.calls.map(([input]) => new URL(String(input), "http://varve.test")).filter((url) => url.pathname.endsWith(suffix)).map((url) => url.searchParams);
  return { asked, router };
}

/** sortOf is the order a Files table says its `field` column is in, or null where it is not sorted by it. */
const sortOf = (table: HTMLElement, field: string) => table.querySelector(`.sort-header[data-field="${field}"]`)!.closest("th")!.getAttribute("aria-sort");

/** insideRows are the names of a Files table's rows, top to bottom. */
const insideRows = (table: HTMLElement) => [...table.querySelectorAll("tbody tr")].map((row) => row.querySelector(".contents-name")?.firstElementChild?.textContent);

/** shareBars are the share bars of a Files table, top to bottom: each one's words, and how wide it is drawn in whole percent, null for an empty track. */
const shareBars = (table: HTMLElement) => within(table).getAllByRole("img").filter((bar) => bar.classList.contains("share-bar")).map((bar) => {
  const drawn = bar.querySelector("span");
  return [bar.getAttribute("aria-label"), drawn ? Math.round(parseFloat(drawn.style.width)) : null];
});

it("lists Inside as one list, the largest first where an inventory sizes it, folders and files together, with its Cost column and no scope strip", async () => {
  const { asked, router } = openAtlas("");

  const table = await screen.findByRole("table", { name: "Files" });
  expect(table.hasAttribute("data-inside")).toBe(true);
  await within(table).findByRole("link", { name: "Open path 2026" });
  // The largest first, unasked, as an inventory sizes the level: the listing is asked in that order, and the address says nothing of it.
  expect(asked("/entries").length).toBeGreaterThan(0);
  expect(asked("/entries").every((search) => search.get("sort") === "size" && search.get("direction") === "desc")).toBe(true);
  expect(router.state.location.searchStr).toBe("");
  expect([sortOf(table, "path"), sortOf(table, "size")]).toEqual([null, "descending"]);
  // The name ascending is then an order the address spells out.
  fireEvent.click(within(table).getByRole("button", { name: /^Sort by name/ }));
  await waitFor(() => expect(router.state.location.searchStr).toBe("?view=inside&sort=path"));
  // The address is read back as that order: the table says so and the listing is asked by name.
  const shown = () => screen.getByRole("table", { name: "Files" });
  await waitFor(() => expect([sortOf(shown(), "path"), sortOf(shown(), "size")]).toEqual(["ascending", null]));
  await waitFor(() => expect(asked("/entries").at(-1)!.get("sort")).toBeNull());
  // Pressed again it turns around, and once more it is the name ascending again: never the size by default.
  fireEvent.click(within(shown()).getByRole("button", { name: /^Sort by name/ }));
  await waitFor(() => expect(router.state.location.searchStr).toBe("?view=inside&sort=-path"));
  await waitFor(() => expect(sortOf(shown(), "path")).toBe("descending"));
  expect([asked("/entries").at(-1)!.get("sort"), asked("/entries").at(-1)!.get("direction")]).toEqual(["name", "desc"]);
  // A share bar beside the price, whose heading says it is an estimate at list prices.
  expect(within(table).getByRole("columnheader", { name: "Share of the size here" })).toBeTruthy();
  const cost = within(table).getByRole("columnheader", { name: "Cost per month" });
  // It reads Cost; "per month" is for a screen reader and the hover.
  expect([cost.querySelector("[title]")?.firstChild?.textContent, cost.querySelector(".visually-hidden")?.textContent]).toEqual(["Cost", " per month"]);
  expect(cost.querySelector("[title]")?.getAttribute("title")).toMatch(/^Per month\. Estimated at .* list prices, in USD; bills and savings may differ\./);
  expect(screen.queryByTestId("scope-strip")).toBeNull();
  // The listing's rows as it gave them, under no group.
  await waitFor(() => expect(insideRows(table)).toEqual(["2026/", "drafts/", "README.md"]));
  expect(table.querySelector("tr.contents-group, tr.contents-fold")).toBeNull();
});

it.each([
  ["?sort=path", "ascending", null, null],
  ["?view=inside&sort=name", "ascending", null, null],
  ["?view=inside&sort=-name", "descending", "name", "desc"],
  ["?sort=-path", "descending", "name", "desc"],
  ["", null, "size", "desc"],
])("reads Inside's order from a typed address %s: the name either way, and the size only where none is named", async (query, name, sort, direction) => {
  const { asked } = openAtlas(query);

  const table = await screen.findByRole("table", { name: "Files" });
  await within(table).findByRole("link", { name: "Open path 2026" });
  expect(sortOf(table, "path")).toBe(name);
  expect(sortOf(table, "size")).toBe(name ? null : "descending");
  expect([asked("/entries").at(-1)!.get("sort"), asked("/entries").at(-1)!.get("direction")]).toEqual([sort, direction]);
});

it("draws a share bar on every row of Inside, a file's too, against the largest row, and says the row's share of the folder", async () => {
  openAtlas("");

  const table = await screen.findByRole("table", { name: "Files" });
  await within(table).findByRole("link", { name: "Open path 2026" });
  // The words are the share of the folder.
  await waitFor(() => expect(shareBars(table).map(([words]) => words)).toEqual([">99% of atlas/", "<1% of atlas/", "<1% of atlas/"]));
  const bars = within(table).getAllByRole("img", { name: /of atlas\/$/ });
  expect(bars.every((bar) => bar.getAttribute("title") === bar.getAttribute("aria-label"))).toBe(true);
  // The largest row is a full bar, and a file has one as a folder does.
  expect(shareBars(table)[0][1]).toBe(100);
  expect(bars[2].closest("tr")?.querySelector(".contents-name")?.firstElementChild?.textContent).toBe("README.md");
});

/** filesHeavy is atlas/ where two files directly there hold everything; the three folders under it hold empty objects alone. */
const filesHeavy = {
  items: [
    v1Entry({ path: "atlas/a.bam", type: "object", listing_exact: { bytes: 6000 } }, "atlas/"),
    v1Entry({ path: "atlas/b.bam", type: "object", listing_exact: { bytes: 4000 } }, "atlas/"),
    v1Entry({ path: "atlas/logs/", listing_stats: { count: 2, bytes: 0 } }, "atlas/"),
    v1Entry({ path: "atlas/tmp/", listing_stats: { count: 1, bytes: 0 } }, "atlas/"),
    v1Entry({ path: "atlas/work/", listing_stats: { count: 1, bytes: 0 } }, "atlas/"),
  ],
  usage: { ...atlasUsage, subtree: { ...atlasUsage.subtree, file_count: 6, size_bytes: 10000 }, direct: { ...atlasUsage.direct, file_count: 2, size_bytes: 10000 }, children: [] },
};

it("shows an empty-folder placeholder for what it is, and counts objects in a folder of 0 B", async () => {
  // Two placeholders, each one 0-byte object whose key ends in a slash, and one folder of two 0-byte objects.
  openAtlas("", {
    items: [
      v1Entry({ path: "atlas/a.bam", type: "object", listing_exact: { bytes: 6000 } }, "atlas/"),
      v1Entry({ path: "atlas/logs/", listing_stats: { count: 2, bytes: 0 } }, "atlas/"),
      v1Entry({ path: "atlas/stat/", type: "object", listing_exact: { bytes: 0 } }, "atlas/"),
      v1Entry({ path: "atlas/tmp/", type: "object", listing_exact: { bytes: 0 } }, "atlas/"),
    ],
    usage: { ...atlasUsage, subtree: { ...atlasUsage.subtree, file_count: 5, size_bytes: 6000 }, direct: { ...atlasUsage.direct, file_count: 3, size_bytes: 6000 }, children: [] },
  });

  const table = await screen.findByRole("table", { name: "Files" });
  const row = (name: string) => [...table.querySelectorAll<HTMLElement>("tbody tr")].find((line) => line.querySelector(".contents-name")?.textContent?.startsWith(name))!;
  await waitFor(() => expect(row("stat/")).toBeTruthy());
  // The listing says a placeholder is one: it stays in the list, dim, named an empty folder, with no count and no price.
  expect(row("stat/").hasAttribute("data-placeholder")).toBe(true);
  expect(within(row("stat/")).getByText("empty folder")).toBeTruthy();
  expect(row("stat/").querySelector("td.contents-files")?.textContent).toBe("—");
  expect(row("stat/").querySelector(".share-bar > span")).toBeNull();
  // A folder of 0 B holds objects the listing does not tell apart, so its count is of objects, said in its hover.
  expect(row("logs/").hasAttribute("data-placeholder")).toBe(false);
  expect(row("logs/").querySelector("td.contents-files[data-objects] [title]")?.getAttribute("title")).toMatch(/^2 objects of 0 B: the listing does not say/);
  expect(row("a.bam").querySelector("td.contents-files")?.hasAttribute("data-objects")).toBe(false);
});

it("lists the folders with no data among Inside's rows, each an empty bar", async () => {
  openAtlas("", filesHeavy);

  const table = await screen.findByRole("table", { name: "Files" });
  // Every row is listed, in the listing's order: nothing leads, and nothing folds.
  await waitFor(() => expect(insideRows(table)).toEqual(["a.bam", "b.bam", "logs/", "tmp/", "work/"]));
  // The largest row is a full bar and the others are drawn against it; a row of 0 B is an empty track.
  await waitFor(() => expect(shareBars(table)).toEqual([
    ["60% of atlas/", 100], ["40% of atlas/", 67],
    ["0% of atlas/", null], ["0% of atlas/", null], ["0% of atlas/", null],
  ]));
});

it("asks the listing for the order the address names", async () => {
  const { asked, router } = openAtlas("?sort=-size");

  const table = await screen.findByRole("table", { name: "Files" });
  await within(table).findByRole("link", { name: "Open path 2026" });
  expect(asked("/entries").length).toBeGreaterThan(0);
  expect(asked("/entries").every((search) => search.get("sort") === "size" && search.get("direction") === "desc")).toBe(true);
  expect([sortOf(table, "path"), sortOf(table, "size")]).toEqual([null, "descending"]);
  // The address keeps the order it was given: it is not the list's own.
  expect(router.state.location.searchStr).toBe("?sort=-size");
});

it("reads Inside's Cost column from the browser's list preference, and writes the choice its Columns menu makes back to it", async () => {
  // The choice is the browser's, as every path list's built-in columns are: no address carries it.
  window.localStorage.setItem("varve.list.cost", "false");
  const { router } = openAtlas("");

  const table = await screen.findByRole("table", { name: "Files" });
  await within(table).findByRole("link", { name: "Open path 2026" });
  expect(within(table).queryByRole("columnheader", { name: "Cost per month" })).toBeNull();
  expect(within(table).getByRole("columnheader", { name: "Files" })).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "Columns" }));
  const menu = await screen.findByRole("menu", { name: "Columns" });
  // Name and Size are not choices; the list's other columns are.
  expect(within(menu).getAllByRole("menuitemcheckbox").map((item) => [item.textContent, item.getAttribute("aria-checked")])).toEqual([["Description", "true"], ["Files", "true"], ["Cost", "false"], ["Modified", "true"]]);
  fireEvent.click(within(menu).getByRole("menuitemcheckbox", { name: "Cost" }));
  expect(await within(table).findByRole("columnheader", { name: "Cost per month" })).toBeTruthy();
  expect(window.localStorage.getItem("varve.list.cost")).toBe("true");

  fireEvent.click(within(menu).getByRole("menuitemcheckbox", { name: "Files" }));
  // A column switched off is not drawn: no heading, and no cell in any row.
  await waitFor(() => expect(within(table).queryByRole("columnheader", { name: "Files" })).toBeNull());
  expect(table.querySelector("td.contents-files")).toBeNull();
  expect(window.localStorage.getItem("varve.list.files")).toBe("false");
  expect(router.state.location.searchStr).toBe("");
  window.localStorage.clear();
});

it("says an unregistered path is not registered in its Registered card, with the tags of the nearest registered path above, and offers Register beside the title", async () => {
  const { asked } = openAtlas("");

  const card = await screen.findByRole("complementary", { name: "Not registered: atlas/" });
  expect(await within(card).findByRole("heading", { level: 2, name: "Not registered" })).toBeTruthy();
  expect(card.hasAttribute("data-unregistered")).toBe(true);
  // The card reads the nearest registered path above, which the path's own refusal names: here the root.
  const chips = await within(card).findByRole("list", { name: "Inherited from the root" });
  expect(card.querySelector(".registered-plain")?.textContent).toBe("This path has no description, tags or attributes of its own. It is inside the root, a registered path, whose tags apply here.");
  // The words and the tags' caption both name the root.
  expect(within(card).getAllByRole("link", { name: "the root" }).map((link) => link.getAttribute("href"))).toEqual(["/s/archive", "/s/archive"]);
  expect(card.querySelector(".record-source")?.textContent).toBe("Inherited from the root");
  expect(within(chips).getAllByRole("link").map((link) => [link.className, link.getAttribute("title")])).toEqual([["tag-chip inherited", "Show paths in archive tagged project:atlas. Inherited from the root"]]);
  // Nothing of it can be edited there: the tags are the path's above.
  expect(within(card).queryByRole("button", { name: /^Edit|^\+ Add/ })).toBeNull();
  expect([...new Set(asked("/path").map((search) => search.get("path")))]).toEqual(["atlas/", ""]);

  // The header does not say it again: it only offers Register, in the title row.
  expect(screen.queryByText("This path is not registered")).toBeNull();
  const register = screen.getByRole("button", { name: "Register this path" });
  expect(register.closest(".location-title-row")).toBeTruthy();
  expect(register.closest(".location-unregistered")).toBeNull();
});

it("shows and hides the Registered panel with one button, by the browser's stored choice from the first paint", async () => {
  window.localStorage.setItem("varve.registered.open", "false");
  openAtlas("");

  // The pattern is collapsed from the page's first render: nothing moves once it has loaded.
  await waitFor(() => expect(document.querySelector(".location-grid")).toBeTruthy());
  expect(document.querySelector(".location-grid")?.getAttribute("data-panel")).toBe("hidden");
  const toggle = await screen.findByRole("button", { name: "Not registered" });
  const state = () => [toggle.getAttribute("aria-pressed"), toggle.getAttribute("aria-expanded"), toggle.getAttribute("title")];
  expect(state()).toEqual(["false", "false", "Show what the record says of this path"]);
  // It names the panel it shows, which stays in the page while hidden.
  await waitFor(() => expect(document.getElementById(toggle.getAttribute("aria-controls")!)?.classList.contains("registered-card")).toBe(true));

  toggle.focus();
  fireEvent.click(toggle);
  expect(document.querySelector(".location-grid")?.hasAttribute("data-panel")).toBe(false);
  expect(window.localStorage.getItem("varve.registered.open")).toBe("true");
  // The same button, in the same place, now pressed; the keyboard stays on it.
  expect(screen.getAllByRole("button", { name: "Not registered" })).toEqual([toggle]);
  expect(state()).toEqual(["true", "true", "Hide what the record says of this path"]);
  expect(document.activeElement).toBe(toggle);

  fireEvent.click(toggle);
  expect(document.querySelector(".location-grid")?.getAttribute("data-panel")).toBe("hidden");
  expect(window.localStorage.getItem("varve.registered.open")).toBe("false");
  expect(document.activeElement).toBe(toggle);
  window.localStorage.clear();
});

it("shows the Registered panel unless the browser was told otherwise", async () => {
  window.localStorage.clear();
  openAtlas("");

  await screen.findByRole("complementary", { name: "Not registered: atlas/" });
  expect(document.querySelector(".location-grid")?.hasAttribute("data-panel")).toBe(false);
});

it("shows a path that is not registered and that the inventory does not list as one plain page, with no Register, no figures and no lenses", async () => {
  const nothing = { ...atlasUsage, kind: null, entry: null, children: [], registered: [], subtree: { ...atlasUsage.subtree, file_count: 0, size_bytes: 0 } };
  openAtlas("", { items: [], usage: nothing });

  const gone = await screen.findByRole("region", { name: "Nothing at this path" });
  expect(within(gone).getByRole("heading", { level: 2 }).textContent).toBe("Nothing is recorded or listed at this path");
  // A server that writes offers no Register for it either, and nothing claims figures or registered paths there.
  expect(screen.queryByRole("button", { name: "Register this path" })).toBeNull();
  expect(screen.queryByRole("navigation", { name: "Location views" })).toBeNull();
  expect(screen.queryByLabelText("Path facts")).toBeNull();
  expect(screen.queryByRole("complementary")).toBeNull();
});

/**
 * openKey opens a Bucket key; `usageOf` answers the usage read of each path, `under` is how many
 * registered paths the record counts under the key's text, `pathOf` answers its getPath (by
 * default nothing is registered), the page is served under `basepath` with the query `query`, a
 * `live` Bucket is one this server lists live, and `answers` are any others.
 */
function openKey(relativePath: string, usageOf: (path: string) => unknown, under = 0, { answers = {}, basepath = "/", live = false, pathOf, query = "", inventory = true }: { answers?: Record<string, unknown>; basepath?: string; inventory?: boolean; live?: boolean; pathOf?: (path: string) => unknown; query?: string } = {}) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const api = fakeAPI({
    ...storyAnswers(),
    [`/api/v1/storage/${archive.id}`]: inventory ? archive : { ...archive, inventory_id: null },
    [`/api/v1/storage/${archive.id}/path`]: (url: URL) => pathOf?.(url.searchParams.get("path") ?? "") ?? new Failure(404, "PATH_NOT_REGISTERED", "not registered", { nearest_registered_path: "" }),
    [`/api/v1/storage/${archive.id}/usage`]: (url: URL) => usageOf(url.searchParams.get("path") ?? ""),
    "/api/v1/paths/query": { ...page([]), total: under },
    ...answers,
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const location = { kind: "bucket" as const, relativePath, resource: { ...storageResource(inventory ? archive : { ...archive, inventory_id: null }, [], null, []), ...(live && { canCreateInventory: true, live_listing: true, liveSupported: true }) } };
  const root = createRootRoute({ component: () => <StorageLocationPage location={location} now={Date.now} search={parseRecordSearch(root.useSearch())} /> });
  const prefix = basepath === "/" ? "" : basepath;
  const history = createMemoryHistory({ initialEntries: [`${prefix}/`, `${prefix}/s/archive/${relativePath}${query}`] });
  const router = createRouter({ basepath, routeTree: root, history, parseSearch, stringifySearch, trailingSlash: "preserve" });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);
  const asked = () => api.fetcher.mock.calls.map(([input]) => new URL(String(input), "http://varve.test").pathname.replace(`/api/v1/storage/${archive.id}`, ""));
  return { asked, client, history, router };
}

const nothingAt = { ...atlasUsage, kind: null, entry: null, children: [], registered: [], subtree: { ...atlasUsage.subtree, file_count: 0, size_bytes: 0 } };

it("shows a path registered after the inventory, which lists nothing there, as empty, with show's cost statement and no error", async () => {
  // The refusal is what `varve serve` answers for a listing of a path its inventory does not have.
  const path = "projects/new/";
  const registered = { ...archiveRoot, path, registered_at: "2026-11-25T09:00:00.000000000Z", observation: null };
  openKey(path, () => nothingAt, 0, {
    pathOf: (asked) => asked === path ? registered : undefined,
    answers: { [`/api/v1/storage/${archive.id}/entries`]: new Failure(400, "INVALID_PATH", "selected path does not exist", { path, reason: "not_in_inventory" }) },
  });

  const cost = await screen.findByRole("note", { name: "Cost" });
  expect(within(cost).getByText("Cost not known: the inventory current through 24 Nov 2026, 03:10 UTC lists nothing here, and the path was registered after it.")).toBeTruthy();
  expect(screen.getByLabelText("Path facts").textContent).not.toMatch(/\$/);

  expect(await screen.findByRole("heading", { name: "No files at this level" })).toBeTruthy();
  expect(within(cost).queryByRole("button")).toBeNull();
  expect(screen.queryByText("The listing could not be read.")).toBeNull();
  expect(screen.queryByText(/selected path does not exist/)).toBeNull();
  expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
});

it("shows a file the inventory lists as a file: its own size, no lenses, and no listing or summary asked of it", async () => {
  const object = { ...nothingAt, kind: "object", entry: { size_bytes: 2230153, allocated_bytes: null, last_modified_at: "2026-10-15T21:51:00.000000000Z" } };
  const { asked, router } = openKey("atlas/report.html", () => object);

  const facts = await screen.findByLabelText("Path facts");
  // Its own size, and no count of files: a file's usage counts nothing under it.
  expect(facts.textContent).toMatch(/^2\.1 MiB · modified .+ · inventory of /);
  expect(facts.textContent).not.toMatch(/files?\b|\$/);
  expect(await screen.findByRole("complementary", { name: "Not registered: report.html" })).toBeTruthy();
  expect(document.querySelector(".location-grid")?.getAttribute("data-record")).toBe("alone");
  expect(screen.queryByRole("navigation", { name: "Location views" })).toBeNull();
  expect(screen.queryByRole("region", { name: "Patterns" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  await waitFor(() => expect(asked()).toContain("/usage"));
  expect(asked().filter((path) => path === "/entries" || path === "/path-patterns" || path === "/paths")).toEqual([]);
  expect(router.state.location.href).toBe("/s/archive/atlas/report.html");
});

it("opens a folder addressed without its closing slash as the folder the server answered for, replacing the address, whatever is registered under it", async () => {
  // Ten paths are registered under the folder, which the count of the slashless text finds too.
  // The server answers the usage of atlas for atlas/.
  const { asked, history, router } = openKey("atlas", (path) => path === "atlas" || path === "atlas/" ? atlasUsage : nothingAt, 10);

  await waitFor(() => expect(router.state.location.href).toBe("/s/archive/atlas/"));
  // The address is replaced: Back leaves the storage, and does not return to the slashless one.
  expect(history.length).toBe(2);
  // Nothing claimed figures, a registration or a listing for the slashless key meanwhile.
  expect(asked().filter((path) => path === "/entries" || path === "/path-patterns")).toEqual([]);
  expect(screen.queryByRole("button", { name: "Register this path" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
});

it("opens a folder addressed without its closing slash as the folder a refusal names, so that no write is offered for the bare key", async () => {
  // The folder is not registered and too large to size: the usage read refuses, naming the folder it was asked of.
  const withoutStoredTotals = new Failure(422, "USAGE_READ_LIMIT", "no stored totals", { storage_id: archive.id, path: "atlas/", reason: "not_registered", file_count: 2345678, file_count_exact: true, limit_files: 1000000 });
  const { router } = openKey("atlas", (path) => path === "atlas" || path === "atlas/" ? withoutStoredTotals : nothingAt);

  await waitFor(() => expect(router.state.location.href).toBe("/s/archive/atlas/"));
  expect(screen.queryByRole("button", { name: "Register this path" })).toBeNull();
});

it("moves a folder addressed without its closing slash under the base path, keeping its query, and shows no write meanwhile", async () => {
  const { history, router } = openKey("atlas", (path) => path === "atlas" || path === "atlas/" ? atlasUsage : nothingAt, 0, { basepath: "/varve", query: "?view=paths&q=kind%3Arun" });

  await waitFor(() => expect(history.location.pathname).toBe("/varve/s/archive/atlas/"));
  expect(history.location.search).toBe("?view=paths&q=kind%3Arun");
  expect(router.state.location.pathname).toBe("/s/archive/atlas/");
  expect(screen.queryByRole("button", { name: "Register this path" })).toBeNull();
});

it("moves a registered folder addressed without its closing slash to its address with no inventory in use, before any write is offered", async () => {
  const { router } = openKey("atlas", () => nothingAt, 0, { inventory: false, pathOf: (path) => path === "atlas" || path === "atlas/" ? { ...archiveRoot, path: "atlas/" } : undefined });

  await waitFor(() => expect(router.state.location.href).toBe("/s/archive/atlas/"));
  expect(screen.queryByRole("button", { name: /Edit|Tag|Unregister|Register this path/ })).toBeNull();
});

it("keeps an object addressed by its key, whose folder exists too", async () => {
  const object = { ...nothingAt, path: "atlas", kind: "object", entry: { size_bytes: 10, allocated_bytes: null, last_modified_at: "2026-10-15T21:51:00.000000000Z" } };
  const { router } = openKey("atlas", (path) => path === "atlas" ? object : atlasUsage);

  expect(await screen.findByRole("complementary", { name: "Not registered: atlas" })).toBeTruthy();
  expect(router.state.location.href).toBe("/s/archive/atlas");
});

it("shows a slashless key that is neither a file nor a folder as nothing at this path, though paths are registered under its text", async () => {
  const { asked, router } = openKey("atl", () => nothingAt, 10);

  const gone = await screen.findByRole("region", { name: "Nothing at this path" });
  expect(await within(gone).findByRole("heading", { level: 2 })).toBeTruthy();
  expect(within(gone).getByRole("heading", { level: 2 }).textContent).toBe("Nothing is recorded or listed at this path");
  expect(router.state.location.href).toBe("/s/archive/atl");
  expect(screen.queryByRole("navigation", { name: "Location views" })).toBeNull();
  expect(asked().filter((path) => path === "/entries" || path === "/path-patterns")).toEqual([]);
});

it("asks a large folder of a Bucket for its summary once, which the server refuses without reading, and reads it only once Read anyway is pressed", async () => {
  const withoutStoredTotals = new Failure(422, "USAGE_READ_LIMIT", "no stored totals", { reason: "not_registered", file_count: 2345678, file_count_exact: true, limit_files: 1000000 });
  const large = new Failure(422, "PATH_PATTERNS_READ_LIMIT", "too many objects", { entries_read: 0, limit_entries: 1000000, file_count: 2345678, reason: "not_registered" });
  const readLarge: string[] = [];
  const { asked } = openKey("atlas/", () => withoutStoredTotals, 0, { answers: {
    "/api/v1/record": { ...record, server: { features: ["path-patterns"], read_only: false } },
    [`/api/v1/storage/${archive.id}/path-patterns`]: (url: URL) => {
      readLarge.push(url.searchParams.get("read_large") ?? "");
      return large;
    },
    [`/api/v1/storage/${archive.id}/entries`]: { ...page([]), warnings: [], listing: { source: "inventory", inventory_id: archive.inventory_id, observed_at: "2026-11-24T03:10:00Z", current_through: "2026-11-24T03:10:00Z", coverage: "full" } },
  } });

  // Inside says so in its one line, which opens the Patterns tab; the tab says the rest, from the same read.
  fireEvent.click(await screen.findByRole("link", { name: "Too many files to look for patterns on the spot" }));
  const inside = within(await screen.findByRole("region", { name: "Patterns" }));
  expect((await inside.findByText(/too many to describe on the spot/)).textContent).toMatch(/^This folder holds 2,345,678 objects, too many to describe on the spot\./);
  expect(asked().filter((path) => path === "/path-patterns")).toEqual(["/path-patterns"]);
  expect(readLarge).toEqual([""]);

  fireEvent.click(inside.getByRole("button", { name: "Read anyway (up to 30 seconds)" }));
  await waitFor(() => expect(readLarge).toEqual(["", "true"]));
});

it("keeps Reset view on Registered paths where the address opened it by a query alone", async () => {
  openForReset("/s/archive/?q=kind%3Arun", 3);

  await waitFor(() => expect(screen.getByRole("link", { current: "page" }).textContent).toMatch(/^Registered paths/));
  // Without the query the bare address would open the Overview: the reset names the lens it stays on.
  await waitFor(() => expect(resetSearch()).toBe("?view=paths"));
});

it("arrives with the Registered panel hidden at a storage's root and shown on a path under it, until the person chooses", async () => {
  window.localStorage.clear();
  openForReset("/s/archive/", 3);
  await waitFor(() => expect(document.querySelector(".location-grid")).toBeTruthy());
  expect(document.querySelector(".location-grid")?.getAttribute("data-panel")).toBe("hidden");
  cleanup();

  openAtlas("");
  await waitFor(() => expect(document.querySelector(".location-grid")).toBeTruthy());
  expect(document.querySelector(".location-grid")?.hasAttribute("data-panel")).toBe(false);
  cleanup();

  // A choice made anywhere holds everywhere, the root included.
  window.localStorage.setItem("varve.registered.open", "true");
  openForReset("/s/archive/", 3);
  await waitFor(() => expect(document.querySelector(".location-grid")).toBeTruthy());
  expect(document.querySelector(".location-grid")?.hasAttribute("data-panel")).toBe(false);
  window.localStorage.clear();
});

it.each([
  // `own` is what the registered path's measurement, in the inventory in use or in `measuredIn`, leaves out,
  // `listed` what the inventory's figures and the lens's do;
  // `ready` is text the lens shows with its figures.
  { page: "Inside of a path that is not registered", own: undefined, listed: 69, query: "?view=files", ready: "164", said: [69] },
  { page: "Overview", own: 69, listed: 69, query: "?view=overview", ready: "Folders", said: [69] },
  { page: "Overview of a newer inventory", own: 69, listed: 70, query: "?view=overview", ready: "Folders", said: [69, 70] },
  { page: "Overview of a path measured in another inventory", own: 14, measuredIn: "inv_d6jf8q0fctc5g3p2m7k0", listed: 69, query: "?view=overview", ready: "Folders", said: [69] },
  { page: "Patterns", own: 69, listed: 69, query: "?view=patterns", ready: "See what it holds on Inside", said: [69] },
  { page: "Patterns of a newer inventory", own: 69, listed: 70, query: "?view=patterns", ready: "See what it holds on Inside", said: [69, 70] },
  { page: "Registered paths", own: 69, listed: 69, query: "?view=paths", ready: "All", said: [69] },
  { page: "Registered paths that hold fewer of them", own: 69, listed: 14, query: "?view=paths", ready: "All", said: [69, 14] },
  { page: "Registered paths by tag", own: 69, listed: 69, query: "?view=paths&group=t:kind&measure=size", ready: "All", said: [69] },
  { page: "Registered paths by tag that hold fewer of them", own: 69, listed: 14, query: "?view=paths&group=t:kind&measure=size", ready: "All", said: [69, 14] },
  { page: "Overview where the path's own read fails", own: "fails", listed: 69, query: "?view=overview", ready: "Folders", said: [69] },
  { page: "Patterns where the path's own read fails", own: "fails", listed: 69, query: "?view=patterns", ready: "See what it holds on Inside", said: [69] },
  { page: "Inside of a path refreshed after the inventory in use", own: 0, listed: 69, query: "?view=files", ready: "164", said: [69] },
  { page: "Overview with every length known", own: 0, listed: 0, query: "?view=overview", ready: "Folders", said: [] },
])("says each count of the files its sizes leave out once: $page", async ({ own, measuredIn = archive.inventory_id, listed, query, ready, said }) => {
  const part = (unsized_files: number) => ({ ...measure(164, 8250000000), unsized_files });
  const total = {
    ...part(listed), path_count: 1, size_unknown_count: 0, allocation_unknown_count: 0, cost_unknown_count: 0, estimated_storage_cost: null, last_modified_at: null, unobserved_count: 0,
    without_stored_totals_count: 0, totals_in_ancestor_count: 0, truncated_count: 0, oldest_observed_at: null, newest_observed_at: null,
  };
  const grouped = { basis: "subtree", storages: [] };
  openKey("atlas/", () => ({ ...atlasUsage, subtree: part(listed) }), 1, {
    answers: {
      "/api/v1/record": { ...record, server: { features: ["path-patterns"], read_only: false } },
      ...insideAtlas(archive.inventory_id),
      "/api/v1/paths/query": {
        ...page([{ ...archiveRoot, path: "atlas/2026/", match: null }]), summary: { ...grouped, ...total },
        groups: { kind: { ...grouped, overlaps: false, total_values: 1, values: [{ ...total, value: "run" }] } },
      },
      [`/api/v1/storage/${archive.id}/path-patterns`]: {
        ...atlasUsage, subtree: part(listed), outside: part(listed), covered: measure(0, 0), abstained: true, caps: [], sampled_file_count: 164,
        immediate_folders: [], uncovered_branches: [], largest_files: [], outside_examples: [], rows: [],
      },
    },
    pathOf: own === undefined ? undefined : own === "fails" ? () => new Failure(500, "INTERNAL", "the record cannot be read") : () => ({ ...archiveRoot, path: "atlas/", observation: { ...archiveRoot.observation, inventory_id: measuredIn, subtree: { ...part(own as number), last_modified_at: null } } }),
    query,
  });

  await screen.findAllByText(ready);
  await waitFor(() => expect(screen.queryAllByText(/with no recorded length/).map((note) => note.textContent)).toEqual(said.map((count) => `Sizes exclude ${count} files with no recorded length.`)));
});

it.each([
  { list: "of every path", listed: 69, said: [69] },
  { list: "of the paths a query keeps", listed: 0, said: [69] },
])("says once on Record what its storage's sizes leave out, over a list $list", async ({ listed, said }) => {
  const root = { ...archiveRoot, observation: { ...archiveRoot.observation, subtree: { ...archiveRoot.observation.subtree, unsized_files: 69 } } };
  const total = {
    ...measure(164, 8250000000), unsized_files: listed, basis: "subtree", storages: [], path_count: 1, size_unknown_count: 0, allocation_unknown_count: 0, cost_unknown_count: 0, estimated_storage_cost: null, last_modified_at: null,
    unobserved_count: 0, without_stored_totals_count: 0, totals_in_ancestor_count: 0, truncated_count: 0, oldest_observed_at: null, newest_observed_at: null,
  };
  fakeAPI({ ...storyAnswers(), "/api/v1/storage": page([archive]), [`/api/v1/storage/${archive.id}/path`]: root, "/api/v1/paths/query": { ...page([{ ...root, match: null }]), summary: total } });
  const route = createRootRoute({ component: () => <HomePage now={Date.now} search={{}} /> });
  const router = createRouter({ routeTree: route, history: createMemoryHistory({ initialEntries: ["/"] }), parseSearch, stringifySearch });
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

  // Both lists are whole before the count: either could say it a moment before the other does.
  await waitFor(() => expect(screen.getByRole("list", { name: "Storage" }).textContent).toContain("2.0 KiB"));
  await waitFor(() => expect(screen.getByTestId("all-row").textContent).toContain("164"));
  await waitFor(() => expect(screen.queryAllByText(/with no recorded length/).map((note) => note.textContent)).toEqual(said.map((count) => `Sizes exclude ${count} files with no recorded length.`)));
});

it.each([
  { path: "a registered path, whose figures the header then hides", registered: true, facts: 0 },
  { path: "an unregistered folder, whose figures it keeps", registered: false, facts: 1 },
])("says once what the sizes leave out after a later read of the record fails: $path", async ({ registered, facts }) => {
  const subtree = { ...archiveRoot.observation.subtree, unsized_files: 69 };
  let failing = false;
  const { client } = openKey("atlas/", () => ({ ...atlasUsage, subtree: { ...atlasUsage.subtree, unsized_files: 69 } }), 0, {
    pathOf: () => failing ? new Failure(500, "INTERNAL", "the record cannot be read") : registered ? { ...archiveRoot, path: "atlas/", observation: { ...archiveRoot.observation, subtree } } : undefined,
    query: "?view=overview",
  });
  expect(await screen.findByText("Folders")).toBeTruthy();
  expect(screen.getAllByText("Sizes exclude 69 files with no recorded length.")).toHaveLength(1);

  failing = true;
  await client.refetchQueries({ queryKey: rowKeys.path(archive.id, "atlas/") });
  expect(await screen.findByText(/the record cannot be read/)).toBeTruthy();
  expect(screen.queryAllByLabelText("Path facts")).toHaveLength(facts);
  expect(screen.getAllByText("Sizes exclude 69 files with no recorded length.")).toHaveLength(1);
});

it("says nothing of the inventory's sizes over a folder listed live", async () => {
  openKey("atlas/", () => ({ ...atlasUsage, subtree: { ...atlasUsage.subtree, unsized_files: 69 } }), 0, {
    answers: {
      [`/api/v1/storage/${archive.id}/paths`]: page([]),
      [`/api/v1/storage/${archive.id}/entries`]: { ...page([v1Entry({ path: "atlas/a.bin", type: "file" }, "atlas/")]), warnings: [], listing: { source: "live", inventory_id: null, observed_at: "2026-11-24T03:10:00Z", current_through: "2026-11-24T03:10:00Z", coverage: "full" } },
    },
    live: true,
    pathOf: () => ({ ...archiveRoot, path: "atlas/" }),
    query: "?view=files",
  });
  fireEvent.click(await screen.findByRole("button", { name: "List this folder live" }));

  expect(await screen.findByText("This listing saves nothing.", { exact: false })).toBeTruthy();
  expect(screen.queryByText(/with no recorded length/)).toBeNull();
});

it.each([
  { page: "a root the record does not hold", at: "", query: "?view=overview", ready: "Folders", usage: {}, refused: false, facts: /^$/ },
  { page: "a folder refused as too large after it was read", at: "atlas/", query: "?view=files", ready: "2026/", usage: {}, refused: true, facts: /^No stored totals/ },
  { page: "a folder marker, which shows its own size", at: "atlas/", query: "?view=files", ready: "2026/", usage: { kind: "object", entry: { size_bytes: 0, allocated_bytes: null, last_modified_at: null } }, refused: false, facts: /^0 B · inventory of / },
])("says what a lens's sizes leave out where the header shows no total: $page", async ({ at, query, ready, usage, refused, facts }) => {
  let refusing = false;
  const { client } = openKey(at, () => refusing
    ? new Failure(422, "USAGE_READ_LIMIT", "too many objects", { reason: "not_registered", limit_files: 1_000_000 })
    : { ...atlasUsage, path: at, ...usage, subtree: { ...atlasUsage.subtree, unsized_files: 69 } }, 1, { answers: insideAtlas(archive.inventory_id), query });
  await screen.findAllByText(ready);
  refusing = refused;
  if (refused) await client.refetchQueries({ queryKey: pageQuery(archive.id, at).queryKey });

  // The header is settled first: before the refusal it says the sentence itself.
  await waitFor(() => expect(screen.queryByLabelText("Path facts")?.textContent ?? "").toMatch(facts));
  expect(screen.getAllByText("Sizes exclude 69 files with no recorded length.")).toHaveLength(1);
});

it("says no count on Inside while its rows are of another inventory than the usage read", async () => {
  let listed = "inv_d6jd41gfctc5g3p2m7zz";
  const { client } = openKey("atlas/", () => ({ ...atlasUsage, subtree: { ...atlasUsage.subtree, unsized_files: 69 } }), 1, {
    answers: { ...insideAtlas(null), [`/api/v1/storage/${archive.id}/entries`]: () => insideAtlas(listed)[`/api/v1/storage/${archive.id}/entries`] },
    pathOf: () => ({ ...archiveRoot, path: "atlas/" }),
    query: "?view=files",
  });
  await screen.findAllByText("2026/");
  await waitFor(() => expect(client.getQueryState(pageQuery(archive.id, "atlas/").queryKey)?.status).toBe("success"));
  expect(screen.queryByText(/with no recorded length/)).toBeNull();

  listed = atlasUsage.inventory_id;
  await client.refetchQueries({ queryKey: rowKeys.level(archive.id, "atlas/") });
  expect(await screen.findByText("Sizes exclude 69 files with no recorded length.")).toBeTruthy();
});

/** dated is a line's text with each age read as its day, so the words hold whenever the test runs. */
function dated(line: HTMLElement) {
  return [...line.querySelectorAll("time")].reduce((text, time) => text.replace(time.textContent!, utcDate(time.dateTime) ?? ""), line.textContent!);
}

it.each([
  { measured: "in another inventory", observation: { inventory_id: "inv_d6jf8q0fctc5g3p2m7k0" }, usage: atlasUsage, facts: "7.7 GiB in 322 files · inventory of 24 Nov 2026", note: "This path's last measurement in the record is 2.0 KiB in 3 files, taken 20 Nov 2026." },
  { measured: "live, outside any inventory", observation: { source: "live", inventory_id: null }, usage: atlasUsage, facts: "7.7 GiB in 322 files · inventory of 24 Nov 2026", note: "This path's last measurement in the record is 2.0 KiB in 3 files, taken 20 Nov 2026." },
  { measured: "live, before the inventory in use was listed", observation: { source: "live", inventory_id: null }, usage: atlasUsage, answers: { [`/api/v1/inventories/${archive.inventory_id}`]: archiveInUse }, facts: "7.7 GiB in 322 files · inventory of 24 Nov 2026", note: "This path's last measurement in the record is 2.0 KiB in 3 files, taken 20 Nov 2026." },
  { measured: "in another inventory that counted the same", observation: { inventory_id: "inv_d6jf8q0fctc5g3p2m7k0", subtree: { ...archiveRoot.observation.subtree, file_count: 322, size_bytes: 8250000000 } }, usage: atlasUsage, facts: "7.7 GiB in 322 files · inventory of 24 Nov 2026", note: undefined },
  { measured: "live, into the inventory in use", observation: { source: "live" }, usage: atlasUsage, facts: "2.0 KiB in 3 files · refreshed 20 Nov 2026", note: undefined },
  { measured: "in the inventory the storage still names, where a newer read names another", observation: { inventory_id: archive.inventory_id }, usage: { ...atlasUsage, inventory_id: "inv_d6jf8q0fctc5g3p2m7k0" }, facts: "7.7 GiB in 322 files · inventory of 24 Nov 2026", note: "This path's last measurement in the record is 2.0 KiB in 3 files, taken 20 Nov 2026." },
  { measured: "live, where the inventory in use lists a file", observation: { source: "live", inventory_id: null }, usage: { ...nothingAt, kind: "object" }, facts: "2.0 KiB in 3 files · refreshed 20 Nov 2026", note: undefined },
  { measured: "missing, where the inventory in use lists files", observation: { source: "live", inventory_id: null, kind: "absent", subtree: null }, usage: atlasUsage, facts: "7.7 GiB in 322 files · inventory of 24 Nov 2026", note: "Missing when last refreshed, 20 Nov 2026." },
  { measured: "live, where the inventory in use lists nothing", observation: { source: "live", inventory_id: null }, usage: nothingAt, facts: "2.0 KiB in 3 files · refreshed 20 Nov 2026", note: undefined },
])("heads a folder with what the inventory in use counts, and says its own measurement apart where that differs: measured $measured", async ({ observation, usage, answers, facts, note }) => {
  const { client } = openKey("atlas/", () => usage, 1, { answers, pathOf: () => ({ ...archiveRoot, path: "atlas/", observation: { ...archiveRoot.observation, ...observation } }), query: "?view=overview" });

  await waitFor(() => expect(dated(screen.getByLabelText("Path facts"))).toBe(facts));
  await waitFor(() => expect(client.isFetching()).toBe(0));
  expect(screen.queryAllByText(/^(This path's last measurement|Missing when last refreshed,|A newer inventory is in use)/).map(dated)).toEqual(note ? [note] : []);
  if (usage === atlasUsage && facts.startsWith("7.7")) expect((await screen.findByTestId("scope-strip")).textContent).toContain("7.7 GiB in 322 files · inventory of 24 Nov 2026");
});

it.each([
  { reread: "fails", answer: () => new Failure(409, "INVENTORY_NOT_USABLE"), facts: "2.0 KiB in 3 files · refreshed 20 Nov 2026" },
  { reread: "is under way", answer: () => new Promise(() => undefined), facts: "" },
])("never gives a folder the count of the inventory used before the one put in use on the page: the new one's read $reread", async ({ answer, facts }) => {
  let inUse: string | null = archive.inventory_id;
  const next = "inv_d6jf8q0fctc5g3p2m7k0";
  const priced = { ...atlasUsage, pricing: { service: "aws-s3", region: "us-east-1", dimensions: {}, currency: "USD", rates_as_of: "2026-11-21", price_basis: "provider" }, estimated_storage_cost: { monthly_usd: "0.180000", billable_bytes: 8250000000, unpriced_objects: 0, unpriced_bytes: 0, price_basis: "provider", objects_at_minimum: 0 } };
  const { client } = openKey("atlas/", () => inUse === next ? answer() : priced, 1, {
    answers: { [`/api/v1/storage/${archive.id}`]: () => ({ ...archive, inventory_id: inUse }) },
    pathOf: () => ({ ...archiveRoot, path: "atlas/", observation: { ...archiveRoot.observation, inventory_id: next } }),
    query: "?view=overview",
  });
  await waitFor(() => expect(dated(screen.getByLabelText("Path facts"))).toBe("7.7 GiB in 322 files · inventory of 24 Nov 2026 · est. $0.18 / month"));

  inUse = next;
  void invalidateAfterUse(client, archive.id);
  await waitFor(() => expect(dated(screen.getByLabelText("Path facts"))).toBe(facts));
  expect(screen.queryByText(/^This path's last measurement/)).toBeNull();
});

/** insideAtlas is what Inside of atlas/ lists, its one folder 2026/, from the inventory `id`. */
function insideAtlas(id: string | null): Record<string, unknown> {
  return {
    [`/api/v1/storage/${archive.id}/paths`]: page([]),
    [`/api/v1/storage/${archive.id}/entries`]: {
      ...page([v1Entry({ path: "atlas/2026/", listing_stats: { count: 164, bytes: 8250000000 } }, "atlas/")]), warnings: [],
      listing: { source: "inventory", inventory_id: id, observed_at: "2026-11-24T03:10:00Z", current_through: "2026-11-24T03:10:00Z", coverage: "full" },
    },
  };
}
