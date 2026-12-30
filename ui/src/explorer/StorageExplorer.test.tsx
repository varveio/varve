import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { parseSort, sortParam } from "../record/sort";
import { createBrowserHistory, createMemoryHistory, createRootRoute, createRouter, RouterProvider, type RouterHistory, useRouterState } from "@tanstack/react-router";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState, type ComponentProps } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { AddTagProvider, useAddTag } from "../paths/addTag";
import { utcTime } from "../paths/RelativeTime";
import { RegisteredCard } from "../location/RegisteredCard";
import { RecordLead } from "../location/RecordLead";
import { FilesView, LocationDetails, storageSegments } from "./StorageExplorer";
import { locatorPath, namedStorage } from "../storage/storageLabels";
import { resolveMachinePath } from "../storage/addresses";
import { MAC_DATA, macFilesystems } from "../test/fixtures/mac";
import { pricedLivePage, v1Wire } from "../test/v1-explorer";
import type { EntryPage } from "../api/v1/contents";
import { archiveExternal, archiveInUse } from "../test/v1-inventories";
import { rootUsage } from "../test/overviewFixture";
import { answerRecord } from "../test/v1";
import type { PathRow } from "./legacyRows";
import { pathRecordQuery } from "./legacyRows";
import { pathRun42 } from "./pathRun42.fixture";

const filesystemID = "fs_00000000000000000000";
const bucketID = "bk_00000000000000000000";

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

/** stubFetch serves the explorer's api/v1 reads from a handler of the rows' legacy routes. */
function stubFetch(handler: Parameters<typeof v1Wire>[0]) {
  vi.stubGlobal("fetch", v1Wire(handler));
}

function pathRow(overrides: Record<string, unknown> = {}) {
  return {
    storage_id: filesystemID,
    path: "",
    registered: true,
    registered_at: "2026-08-24T07:00:00Z",
    description: "Project source",
    attributes: {},
    tags: { project: { value: "varve", inherited_from: null } },
    kind: null,
    exact: null,
    coverage: null,
    stats: null,
    observed_at: null,
    exclusions: null,
    ...overrides,
  };
}

function child(path: string, overrides: Record<string, unknown> = {}) {
  return pathRow({
    path,
    description: null,
    attributes: {},
    tags: {},
    registered: false,
    type: "file",
    navigable: true,
    listing_exact: null,
    ...overrides,
  });
}

function children(items: Record<string, unknown>[] = []) {
  return { items, total: items.length, next_cursor: null };
}

/** renderExplorer renders a location's header, About and Files, on a server that writes unless `writes` is false. */
function renderExplorer(props: Partial<ComponentProps<typeof LocationDetails>> & { history?: RouterHistory; inventoryView?: ComponentProps<typeof FilesView>["inventoryView"]; queryClient?: QueryClient; search?: { inventory?: string; sort?: string; source?: "live"; view?: "contents" }; writes?: boolean } = {}) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const { history = createMemoryHistory({ initialEntries: ["/"] }), inventoryView, queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } }), search, writes = true, ...location } = props;
  answerRecord(queryClient, writes);
  const shared = {
    kind: "filesystem" as const,
    resource: { id: filesystemID, slug: "work", live_listing: true },
    relativePath: "",
    ...location,
  };

  // Browse sorts and filters by navigating, so the explorer renders inside a router.
  const root = createRootRoute({ component: function Explorer() {
    // A sort Browse opens reaches it through the address, as on the location page.
    const sort = sortParam(parseSort(useRouterState({ select: (state) => (state.location.search as { sort?: string }).sort }) ?? search?.sort));

    return <AddTagProvider>
      <LocationDetails {...shared} about={{ detailsID: ABOUT_DETAILS }} />
      <ExplorerAbout {...shared} />
      <FilesView {...shared} hasRun={search?.view === "contents"} inventoryView={inventoryView} search={{ inventory: search?.inventory, sort, source: search?.source }} />
    </AddTagProvider>;
  } });
  const router = createRouter({ routeTree: root, history });

  return { ...render(<><QueryClientProvider client={queryClient}><RouterProvider router={router} /></QueryClientProvider></>), queryClient, router };
}

const ABOUT_DETAILS = "about-details";

/** ExplorerAbout is a registered path's lead and its Registered card, as its page draws them: its description, then its record. */
function ExplorerAbout(props: Omit<ComponentProps<typeof RegisteredCard>, "detailsID" | "row">) {
  const current = useQuery(pathRecordQuery(props.resource.id, props.relativePath));
  if (!current.data?.registered) return null;

  return <>
    <RecordLead kind={props.kind} listed={false} relativePath={props.relativePath} resource={props.resource} row={current.data} />
    <RegisteredCard {...props} detailsID={ABOUT_DETAILS} row={current.data} />
  </>;
}

/** stubRefresh serves one never-refreshed path and collects the bodies of the refreshes requested for it. */
function stubRefresh(path: string) {
  const bodies: Record<string, unknown>[] = [];
  stubFetch(vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = String(input);
    if (url.endsWith("/refresh")) {
      bodies.push(JSON.parse(String(init?.body)));
      return new Response(JSON.stringify({ scope: pathRow({ path, coverage: "full" }), updated_prefix_count: 1, unchanged_prefix_count: 0, unchanged_samples: [] }), { status: 200 });
    }
    if (url.endsWith("/inventories") && init?.method === "POST") {
      bodies.push(JSON.parse(String(init.body)));
      return Response.json({ inventory: archiveInUse, created: true }, { status: 201 });
    }
    if (url.includes("/children")) return new Response(JSON.stringify(children()), { status: 200 });
    return new Response(JSON.stringify(pathRow({ path })), { status: 200 });
  }));

  return bodies;
}

function mockReads(currentRow: Record<string, unknown>, items: Record<string, unknown>[] = []) {
  stubFetch(vi.fn(async (input: string | URL | Request) => new Response(
    JSON.stringify(String(input).includes("/children") ? children(items) : currentRow),
    { status: 200 },
  )));
}

/** about is the location's Registered card, its own record beside the explorer. */
function about() {
  return screen.findByRole("complementary", { name: /^Registered: / });
}

it("reads the location's own path with getPath, its registered time from the contract", async () => {
  const target = `/api/v1/storage/${pathRun42.storage_id}/path?path=atlas%2Fruns%2F42&include_automatic=true`;
  const fetcher = vi.fn(async (input: string) => Response.json(input === target ? pathRun42 : { items: [], total: 0, next_cursor: null }));
  vi.stubGlobal("fetch", fetcher);

  renderExplorer({ relativePath: pathRun42.path, resource: { id: pathRun42.storage_id, slug: "work" } });
  expect(await screen.findByText("Run 42: baseline")).toBeTruthy();
  const inspector = await about();
  await waitFor(() => expect(inspector.querySelector(`time[datetime="${pathRun42.registered_at}"]`)).toBeTruthy());
  expect(fetcher.mock.calls.filter(([url]) => url === target).length).toBeGreaterThan(0);
});

it("offers to register a location getPath answers PATH_NOT_REGISTERED for", async () => {
  const error = { code: "PATH_NOT_REGISTERED", message: "nothing is registered at atlas/runs/43", details: { nearest_path: "atlas" }, request_id: null };
  vi.stubGlobal("fetch", vi.fn(async (input: string) => input.includes("/path?") ? Response.json({ error }, { status: 404 }) : Response.json({ items: [], total: 0, next_cursor: null })));

  renderExplorer({ relativePath: "atlas/runs/43", resource: { id: pathRun42.storage_id, slug: "work" } });
  // The header offers Register; the page's Registered card is what says the path is not registered.
  expect(await screen.findByRole("button", { name: "Register this path" })).toBeTruthy();
  expect(screen.queryByText(error.message)).toBeNull();
});

/** aboutFacts reads what the Registered card's head says, one "label: value" line: when the path was registered. */
async function aboutFacts() {
  const when = (await about()).querySelector(".registered-when");
  return when ? [when.textContent!.replace(/^registered /, "Registered: ")] : [];
}

function factValue(name: string) {
  const facts = screen.getAllByText(name).find((element) => element.tagName === "DT");
  return facts?.parentElement?.querySelector("dd")?.textContent;
}

it("uses the navigable fact precedence, the figures in the header line and About left with the registered time", async () => {
  vi.spyOn(Date, "now").mockReturnValue(new Date("2026-08-25T12:00:00Z").valueOf());
  mockReads(pathRow({
    kind: "directory",
    coverage: "truncated",
    stats: { count: 5, bytes: 1024, modified_at: "2026-08-23T12:00:00Z" },
    observed_at: "2026-08-24T12:00:00Z", current_through: "2026-08-24T12:00:00Z",
  }));

  renderExplorer({ relativePath: "runs/current" });

  expect(await screen.findByRole("heading", { level: 1, name: "runs/current" })).toBeTruthy();
  // About says when the path was registered; its figures are the header's one line, below the root as at it.
  expect(await aboutFacts()).toEqual(["Registered: 24 Aug 2026, 07:00 UTC"]);
  expect(screen.getByLabelText("Path facts").textContent).toBe("— on disk in 5 files · refreshed 1d ago");
  expect(screen.queryByText("Partly refreshed")).toBeNull();
});

it("says the refresh's facts in the header line, the same on every view, and opens the inventory's details from it", async () => {
  vi.spyOn(Date, "now").mockReturnValue(new Date("2026-11-10T15:00:00Z").valueOf());
  const run = { publishedAt: "2026-11-09T20:00:00Z", currentThrough: "2026-11-09T20:00:00Z" };
  let inventory = true;
  const measured = pathRow({ path: "", kind: "directory", coverage: "full", stats: { count: 5, bytes: 1024, modified_at: null }, observed_at: "2026-11-08T15:00:00Z", current_through: "2026-11-08T15:00:00Z", observation_source: "inventory" });
  const overview = rootUsage(filesystemID, { file_count: 1261692, size_bytes: 116 * 1024 ** 3 }, "inv_00000000000000000001", run.publishedAt);
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = String(input);
    if (url.includes("/usage")) {
      return inventory
        ? Response.json(overview)
        : Response.json({ error: { code: "INVENTORY_REQUIRED", message: "no", details: {}, request_id: null } }, { status: 409 });
    }
    if (url.includes("/prefixes/data")) return Response.json(pathRow({ path: "data", registered: false, registered_at: null }));
    return Response.json(measured);
  }));
  const onToggle = vi.fn();
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const header = (props: Partial<ComponentProps<typeof LocationDetails>>) => {
    const root = createRootRoute({ component: () => <LocationDetails kind="filesystem" listing={{ controls: "details", expanded: false, onToggle }} relativePath="" resource={{ id: filesystemID, slug: "work" }} run={run} {...props} /> });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    answerRecord(client, false);
    render(<QueryClientProvider client={client}><RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} /></QueryClientProvider>);
  };

  header({});
  await waitFor(() => expect(screen.getByLabelText("Path facts").textContent).toMatch(/^— on disk in 5 files · inventory of \d+ \w{3} \d{4}$/));
  fireEvent.click(screen.getByRole("button", { name: /^inventory of/ }));
  expect(onToggle).toHaveBeenCalledOnce();

  // A folder that is not registered has no facts line on any view.
  cleanup();
  header({ relativePath: "data" });
  await screen.findByRole("heading", { level: 1, name: "data" });
  await waitFor(() => expect(document.querySelector(".location-title-row")).toBeTruthy());
  expect(screen.queryByLabelText("Path facts")).toBeNull();
});

it("offers the page's Registered card's tag editor where the card can add a tag, and nothing where it cannot", async () => {
  function Caller() {
    const addTag = useAddTag();
    return addTag ? <button onClick={(event) => addTag(event.currentTarget)} type="button">Add a tag elsewhere</button> : <p>No tag action</p>;
  }
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const page = (path: string, writes: boolean) => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    answerRecord(client, writes);
    const root = createRootRoute({ component: () => <AddTagProvider><LocationDetails kind="filesystem" relativePath={path} resource={{ id: filesystemID, slug: "work" }} /><ExplorerAbout kind="filesystem" relativePath={path} resource={{ id: filesystemID, slug: "work" }} /><Caller /></AddTagProvider> });
    render(<QueryClientProvider client={client}><RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} /></QueryClientProvider>);
  };
  stubFetch(vi.fn(async (input: string | URL | Request) => Response.json(String(input).includes("/prefixes/data") ? pathRow({ path: "data", registered: false, registered_at: null }) : pathRow())));

  page("", true);
  await userEvent.click(await screen.findByRole("button", { name: "Add a tag elsewhere" }));
  expect(document.activeElement).toBe(screen.getByRole("textbox", { name: "Key" }));

  for (const [path, writes] of [["", false], ["data", true]] as const) {
    cleanup();
    page(path, writes);
    await screen.findByRole("heading", { level: 1 });
    expect(screen.getByText("No tag action")).toBeTruthy();
  }
});

it("says a listed root has no total yet, names no unread count and reads nothing for one, and has no badge", async () => {
  const run = { publishedAt: "2026-11-09T20:00:00Z", currentThrough: "2026-11-09T20:00:00Z" };
  const listing = { source: "inventory", observed_at: run.publishedAt, current_through: run.publishedAt, coverage: "full" };
  const reads: string[] = [];
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = String(input);
    if (url.includes("/children")) reads.push(url);
    return new Response(JSON.stringify(url.includes("/children") ? { ...children([]), listing, warnings: [{ code: "unread_entries", count: 5 }] } : pathRow({ path: "" })), { status: 200 });
  }));

  // The header alone, as on a root opened in another view than Browse.
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  answerRecord(client);
  const root = createRootRoute({ component: () => <LocationDetails kind="filesystem" relativePath="" resource={{ id: filesystemID, slug: "work" }} run={run} /> });
  render(<QueryClientProvider client={client}><RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} /></QueryClientProvider>);

  await waitFor(() => expect(screen.getByLabelText("Path facts").textContent).toMatch(/^Listed .+ ago · no total yet · See sizes in Overview$/));
  expect(screen.getByRole("link", { name: "See sizes in Overview" }).getAttribute("href")).toBe("/s/work?view=overview");
  expect(screen.queryByText(/not refreshed yet/i)).toBeNull();
  // The header asks the listing for nothing.
  expect(reads).toEqual([]);
});

it("keeps Browse's unread note on its listing's line, the one place a listing tells it, and the header plain", async () => {
  const listing = { source: "inventory", observed_at: "2026-11-09T20:00:00Z", current_through: "2026-11-09T20:00:00Z", coverage: "truncated" };
  const measured = pathRow({ path: "", kind: "directory", coverage: "truncated", stats: { count: 5, bytes: 1024, modified_at: null }, observed_at: listing.observed_at, observation_source: "inventory", exclusions: { permission_denied: 0, nested_mount: 0, symlink: 0, budget: 0, io_error: 18 } });
  stubFetch(vi.fn(async (input: string | URL | Request) => new Response(JSON.stringify(String(input).includes("/children")
    ? { ...children([child("a", { type: "directory" })]), listing, warnings: [{ code: "unread_entries", count: 17 }] }
    : measured), { status: 200 })));

  renderExplorer({ search: { view: "contents" } });

  expect(await screen.findByText("17 entries could not be read in this inventory.")).toBeTruthy();
  await waitFor(() => expect(screen.getByLabelText("Path facts").textContent).toMatch(/^— on disk in 5 files · inventory of \d+ \w{3} \d{4}$/));
  // The measurement's own count is in Details, not beside the listing's.
  expect(screen.queryByText(/18 entries/)).toBeNull();
  expect(screen.queryByText(/could not open/)).toBeNull();
});

it("says once in a refresh's result what it could not open, its count opening the Registered card's Refresh details at the coverage", async () => {
  const user = userEvent.setup();
  const exclusions = { permission_denied: 12, nested_mount: 3, symlink: 0, budget: 0, io_error: 5 };
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = String(input);
    if (url.endsWith("/refresh")) return Response.json({ scope: pathRow({ path: "runs", kind: "directory", coverage: "truncated", stats: { count: 5, bytes: 1024, modified_at: null }, exclusions }), updated_prefix_count: 1, unchanged_prefix_count: 0, unchanged_samples: [] });
    if (url.includes("/children")) return Response.json(children());
    return Response.json(pathRow({ path: "runs", kind: "directory", coverage: "truncated", stats: { count: 5, bytes: 1024, modified_at: null }, observed_at: "2026-08-24T12:00:00Z", current_through: "2026-08-24T12:00:00Z", exclusions }));
  }));

  renderExplorer({ relativePath: "runs" });

  // Before the refresh nothing says it: the figures are plain.
  await aboutFacts();
  expect(screen.queryByText(/Couldn't open/)).toBeNull();
  await user.click(await screen.findByRole("button", { name: "Refresh" }));
  const gaps = await screen.findByText(/Couldn't open/);
  expect(gaps.textContent).toBe("Couldn't open 17 entries; sizes leave them out.");
  const sheet = await about();
  const details = within(sheet).getByText("Refresh details").closest("details")!;
  const scroll = vi.fn();
  Object.defineProperty(details, "scrollIntoView", { configurable: true, value: scroll });
  expect(details.open).toBe(false);
  await user.click(within(gaps).getByRole("button", { name: "17 entries" }));
  expect(details.open).toBe(true);
  expect(scroll).toHaveBeenCalledOnce();
  expect(within(sheet).getByText(/^Permission denied: 12/)).toBeTruthy();
});

it("tells no read gaps when the refresh kept a newer observation of the path pressed", async () => {
  const user = userEvent.setup();
  const exclusions = { permission_denied: 0, nested_mount: 0, symlink: 0, budget: 0, io_error: 6 };
  const kept = pathRow({ path: "runs", kind: "directory", coverage: "truncated", stats: { count: 5, bytes: 1024, modified_at: null }, observed_at: "2026-08-24T12:00:00Z", current_through: "2026-08-24T12:00:00Z", exclusions });
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = String(input);
    // The receipt's scope is the observation an earlier read wrote; this refresh wrote none there.
    if (url.endsWith("/refresh")) return Response.json({ scope: kept, updated_prefix_count: 0, unchanged_prefix_count: 1, unchanged_samples: [{ path: "runs", reason: "superseded" }] });
    if (url.includes("/children")) return Response.json(children());
    return Response.json(kept);
  }));

  renderExplorer({ relativePath: "runs" });

  await user.click(await screen.findByRole("button", { name: "Refresh" }));
  expect(await screen.findByText(/Registered paths: 0 updated, 1 unchanged\./)).toBeTruthy();
  expect(screen.queryByText(/Couldn't open/)).toBeNull();
});

it("uses exact leaf facts and omits the invented entry count", async () => {
  vi.spyOn(Date, "now").mockReturnValue(new Date("2026-08-25T12:00:00Z").valueOf());
  mockReads(pathRow({
    kind: "file",
    exact: { bytes: 512, modified_at: "2026-08-25T10:00:00Z" },
    coverage: "full",
    observed_at: "2026-08-25T11:00:00Z", current_through: "2026-08-25T11:00:00Z",
  }));

  renderExplorer({ relativePath: "runs/result.json" });

  await screen.findByRole("heading", { level: 1, name: "runs/result.json" });
  // A file has no file count, and complete coverage is not stated.
  expect(await aboutFacts()).toEqual(["Registered: 24 Aug 2026, 07:00 UTC"]);
  expect(screen.getByLabelText("Path facts").textContent).toBe("— on disk · refreshed 1h ago");
  expect(screen.queryByText("Complete")).toBeNull();
  expect(screen.queryByText("Partly refreshed")).toBeNull();
});

it("makes unobserved facts explicit and reserves badges for evidence state", async () => {
  mockReads(pathRow());

  renderExplorer();

  await screen.findByRole("heading", { level: 1, name: "work" });
  // No measurement is invented: the line says only that the path was never refreshed.
  expect(screen.queryByText("Size")).toBeNull();
  expect(screen.queryByText("Files")).toBeNull();
  expect(screen.getByLabelText("Path facts").textContent).toBe("Not refreshed yet.");
  // No evidence badge beside the name; the line says it.
  expect(screen.queryByText("not refreshed yet")).toBeNull();
  expect(screen.queryByText("missing when last refreshed")).toBeNull();
  expect(screen.queryByText("Partly refreshed")).toBeNull();
});

it("titles a Filesystem without a slug by its registration path, and links its rows by its ID", async () => {
  mockReads(pathRow(), [child("runs", { type: "directory" })]);

  renderExplorer({ resource: { id: filesystemID, locator: "file:///data/my%20runs", slug: null }, search: { view: "contents" } });

  expect(await screen.findByRole("heading", { level: 1, name: "/data/my runs" })).toBeTruthy();
  expect((await screen.findByRole("link", { name: /^Open .*runs$/ })).getAttribute("href")).toMatch(new RegExp(`^/s/${filesystemID}/runs(\\?|$)`));
});

it("titles and links a Filesystem without an alias by its machine and path", async () => {
  mockReads(pathRow(), [child("runs", { type: "directory" }), child("a:b", { type: "directory" })]);

  const filesystems = [{ id: filesystemID, slug: null, locator: "file:///people/alice", machine: { id: "mch_00000000000000000000", name: "devbox" }, marker_expected: false, boot_volume_group: null, live_listing: true, created_at: "2026-10-04T00:00:00Z", updated_at: "2026-10-04T00:00:00Z" }];
  renderExplorer({ resource: { filesystems, id: filesystemID, locator: "file:///people/alice", mountedAt: { machine: "devbox", path: "/people/alice" }, slug: null }, search: { view: "contents" } });

  expect(await screen.findByRole("heading", { level: 1, name: "devbox:/people/alice" })).toBeTruthy();
  expect((await screen.findByRole("link", { name: "Open path runs" })).getAttribute("href")).toBe("/s/devbox/people/alice/runs?view=inside");
  expect(screen.getByRole("link", { name: "Open path a:b" }).getAttribute("href")).toBe("/s/devbox/people/alice/a%3Ab?view=inside");
});

const devbox = { id: "mch_00000000000000000000", name: "devbox" };

function placed(id: string, path: string, slug: string | null, machine = devbox) {
  return { id, slug, locator: `file://${path}`, machine, marker_expected: false, boot_volume_group: null, live_listing: true, created_at: "2026-10-04T00:00:00Z", updated_at: "2026-10-04T00:00:00Z" };
}

/**
 * boundaryFilesystems are the Filesystem at `/` on devbox, two more of devbox inside it (with and
 * without an alias), and one of another machine at a path only that machine has.
 */
const boundaryFilesystems = [
  placed(filesystemID, "/", null),
  placed("fs_00000000000000000020", "/people/alice", null),
  placed("fs_00000000000000000030", "/workspaces", "work"),
  placed("fs_00000000000000000040", "/srv", null, { id: "mch_11111111111111111110", name: "laptop" }),
];

/** rootOfDevbox is the Filesystem at `/` on devbox, as its location page reads it. */
const rootOfDevbox = { filesystems: boundaryFilesystems, id: filesystemID, locator: "file:///", mountedAt: { machine: "devbox", path: "/" }, slug: null };

/** serveBoundaries answers a listing with `listed` and the record's own level with `registered`. */
function serveBoundaries(listed: Record<string, unknown>[], registered: Record<string, unknown>[] = []) {
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = String(input);
    if (url.startsWith("/api/filesystems")) return Response.json({ items: boundaryFilesystems, total: boundaryFilesystems.length, next_cursor: null });
    if (url.includes("/children")) return Response.json(children(url.includes("view=registered") ? registered : listed));
    return Response.json(pathRow());
  }));
}

it("marks a listed folder where another Filesystem of the machine starts, and opens it in one click", async () => {
  serveBoundaries([child("workspaces", { type: "directory" }), child("srv", { type: "directory" }), child("etc", { type: "directory" })]);

  renderExplorer({ resource: rootOfDevbox, search: { view: "contents" } });

  const workspaces = await screen.findByRole("link", { name: "Open filesystem work" });
  expect(workspaces.getAttribute("href")).toBe("/s/work");
  const row = workspaces.closest("tr")!;
  expect(within(row).getByText("separate volume")).toBeTruthy();
  expect(within(row).queryByText("Filesystem")).toBeNull();
  expect(within(row).queryByRole("button", { name: /Register/ })).toBeNull();
  // A Filesystem of another machine at the same path is not an edge here.
  expect(screen.getByRole("link", { name: "Open path srv" }).getAttribute("href")).toBe("/s/devbox/srv?view=inside");
  expect(screen.getByRole("link", { name: "Open path etc" })).toBeTruthy();
});

it("marks a nested Filesystem without an alias by its path, linked by its machine", async () => {
  serveBoundaries([child("people/alice", { type: "directory" })]);

  renderExplorer({ writes: false, relativePath: "people", resource: rootOfDevbox, search: { view: "contents" } });

  expect((await screen.findByRole("link", { name: "Open filesystem /people/alice" })).getAttribute("href")).toBe("/s/devbox/people/alice");
  expect(screen.getByText("separate volume")).toBeTruthy();
});

it("marks a registered row of the parent at a child Filesystem's root as the boundary, with no parent inspector", async () => {
  serveBoundaries([], [child("workspaces", { registered: true, type: "directory", description: "Old parent row" }), child("etc", { registered: true, type: "directory" })]);

  renderExplorer({ writes: false, resource: rootOfDevbox });

  const boundary = await screen.findByRole("link", { name: "Open filesystem work" });
  expect(boundary.getAttribute("href")).toBe("/s/work");
  const row = boundary.closest("li")!;
  expect(within(row).getByText("separate volume")).toBeTruthy();
  expect(within(row).queryByRole("button", { name: /^Details for/ })).toBeNull();
  expect(screen.getByRole("button", { name: /^Details for devbox:\/etc/ })).toBeTruthy();
});

it("marks boundaries among the record's rows a listing did not return, without Record only", async () => {
  serveBoundaries([child("etc", { type: "directory" })], [
    child("workspaces", { registered: true, type: "directory" }),
    child("people/alice/old", { registered: true, type: "directory" }),
  ]);

  renderExplorer({ writes: false, relativePath: "people", resource: rootOfDevbox, search: { view: "contents" } });
  const connecting = await screen.findByRole("link", { name: "Open filesystem /people/alice" });
  const folderRow = connecting.closest("tr")!;
  expect(within(folderRow).getByText("separate volume")).toBeTruthy();
  expect(within(folderRow).queryByText("Record only")).toBeNull();

  cleanup();
  serveBoundaries([child("etc", { type: "directory" })], [child("workspaces", { registered: true, type: "directory" })]);
  renderExplorer({ writes: false, resource: rootOfDevbox, search: { view: "contents" } });
  const registered = (await screen.findByRole("link", { name: "Open filesystem work" })).closest("tr")!;
  expect(within(registered).getByText("separate volume")).toBeTruthy();
  expect(within(registered).queryByText("Record only")).toBeNull();
  expect(within(registered).queryByRole("button", { name: /^Details for/ })).toBeNull();
});

it("keeps a page opened by its ID linking by that ID, while each row copies the machine form that leads back to it", async () => {
  serveBoundaries([], [child("etc", { registered: true, type: "directory" }), child("people/alice/old", { registered: true, type: "directory" })]);

  renderExplorer({ writes: false, resource: { ...rootOfDevbox, byID: true } });

  const etc = await screen.findByRole("link", { name: "devbox:/etc" });
  expect(etc.getAttribute("href")).toBe(`/s/${filesystemID}/etc?view=inside`);
  expect(screen.getByRole("button", { name: "Copy devbox:/etc" })).toBeTruthy();
  // A connecting folder of this page stays on its ID too.
  expect(screen.getByRole("link", { name: "Open folder people" }).getAttribute("href")).toBe(`/s/${filesystemID}/people?view=inside`);
});

it("shows only the absent badge for a fully observed absent path", async () => {
  mockReads(pathRow({ kind: "absent", coverage: "full", observed_at: "2026-08-25T11:00:00Z", current_through: "2026-08-25T11:00:00Z" }));

  renderExplorer();

  await screen.findByRole("heading", { level: 1 });
  expect(screen.getByLabelText("Path facts").textContent).toMatch(/^Missing when last refreshed · refreshed .+ ago$/);
  expect(screen.queryByLabelText("Observation status")).toBeNull();
  expect(screen.queryByText("not refreshed yet")).toBeNull();
  expect(screen.queryByText("Partly refreshed")).toBeNull();
});

it("keeps exact evidence in one collapsed disclosure", async () => {
  mockReads(pathRow({
    storage_id: bucketID,
    kind: "object_and_prefix",
    exact: { bytes: 256, modified_at: "2026-08-25T09:00:00Z" },
    coverage: "truncated",
    stats: { count: 3, bytes: 4096, modified_at: "2026-08-25T08:00:00Z" },
    observed_at: "2026-08-25T10:00:00Z", current_through: "2026-08-25T10:00:00Z",
    exclusions: { permission_denied: 0, nested_mount: 0, symlink: 2, budget: 1, io_error: 0 },
  }));

  renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "archive" }, relativePath: "runs/" });

  expect(screen.queryByText("Refresh details")).toBeNull();
  const inspector = await about();
  const summary = within(inspector).getByText("Refresh details");
  const details = summary.closest("details");
  expect(details?.hasAttribute("open")).toBe(false);
  fireEvent.click(summary);
  expect(details?.hasAttribute("open")).toBe(true);
  expect(within(details!).getByText(bucketID)).toBeTruthy();
  // Timestamps read as local dates; the raw RFC 3339 value stays on the element.
  expect(within(details!).getByText(utcTime("2026-08-25T10:00:00Z")!).getAttribute("datetime")).toBe("2026-08-25T10:00:00Z");
  expect(within(details!).getByText(utcTime("2026-08-25T09:00:00Z")!)).toBeTruthy();
  expect(within(details!).getAllByText(utcTime("2026-08-25T08:00:00Z")!)).toHaveLength(1);
  expect(within(details!).getByText("Partly refreshed. Known sizes and entry counts are lower bounds.")).toBeTruthy();
  expect(within(details!).getByText("Symlink: 2 · Budget: 1")).toBeTruthy();
  expect(within(details!).getByText("256 B")).toBeTruthy();
  expect(within(details!).getByText("≥4.0 KiB")).toBeTruthy();
  expect(within(details!).getByText("The subtrees of nested registered paths overlap.")).toBeTruthy();
  expect(within(details!).getByLabelText("kind").textContent).toBe("Found as");
  expect(within(details!).getByLabelText("observed_at").textContent).toBe("Observed at");
  expect(within(details!).getByLabelText("registered_at").textContent).toBe("Registered at");
  expect(within(details!).getByText(utcTime("2026-08-24T07:00:00Z")!).getAttribute("datetime")).toBe("2026-08-24T07:00:00Z");
});

it("qualifies an inventory observation time as the Swath run's in Refresh details", async () => {
  mockReads(pathRow({
    storage_id: bucketID,
    kind: "prefix",
    coverage: "full",
    stats: { count: 3, bytes: 4096, modified_at: null },
    observed_at: "2026-08-25T10:00:00Z", current_through: "2026-08-25T10:00:00Z",
    observation_source: "inventory",
    observation_run: "a".repeat(64),
    exclusions: { permission_denied: 0, nested_mount: 0, symlink: 0, budget: 0, io_error: 0 },
  }));

  renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "archive" }, relativePath: "runs/" });

  const details = within(await about()).getByText("Refresh details").closest("details");
  expect(within(details!).getByLabelText("observed_at").textContent).toBe("Observed at");
  expect(within(details!).getByText((_, element) => element?.tagName === "DD" && element.textContent === `${utcTime("2026-08-25T10:00:00Z")} · inventory`)).toBeTruthy();
});

it("uses one empty-field affordance before opening each editor", async () => {
  mockReads(pathRow({ description: null, attributes: {}, tags: {} }));

  renderExplorer();

  expect(await screen.findByRole("button", { name: "+ Add description" })).toBeTruthy();
  expect(screen.getByRole("button", { name: "+ Add tag" })).toBeTruthy();
  const inspector = await about();
  const addAttribute = within(inspector).getByRole("button", { name: "+ Add attribute" });
  expect(within(inspector).queryByLabelText("Key")).toBeNull();
  fireEvent.click(addAttribute);
  expect(within(within(inspector).getByRole("region", { name: /^Attributes/ })).getByLabelText("Key")).toBeTruthy();
  fireEvent.click(within(inspector).getByRole("button", { name: "Cancel attribute edit" }));
  expect(within(inspector).queryByLabelText("Key")).toBeNull();
  expect(document.activeElement).toBe(within(inspector).getByRole("button", { name: "+ Add attribute" }));
});

it("edits a typed scalar attribute after the on-demand affordance", async () => {
  const user = userEvent.setup();
  const fetcher = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = String(input);
    if (url.includes("/attributes") && init?.method === "PATCH") return new Response(JSON.stringify({ ...pathRow({ attributes: { ready: true } }), changed: true }), { status: 200 });
    if (url.includes("/children")) return new Response(JSON.stringify(children()), { status: 200 });
    return new Response(JSON.stringify(pathRow()), { status: 200 });
  });
  stubFetch(fetcher);

  renderExplorer();

  const inspector = await about();
  await user.click(within(inspector).getByRole("button", { name: "+ Add attribute" }));
  const attributes = within(inspector).getByRole("region", { name: /^Attributes/ });
  fireEvent.change(within(attributes).getByLabelText("Key"), { target: { value: "ready" } });
  await user.selectOptions(within(attributes).getByLabelText("Type"), "boolean");
  await user.selectOptions(within(attributes).getByLabelText("Value"), "true");
  fireEvent.click(within(attributes).getByRole("button", { name: "Save attribute" }));
  await waitFor(() => expect(fetcher.mock.calls.some(([input]) => String(input).includes("/attributes"))).toBe(true));
  const call = fetcher.mock.calls.find(([input]) => String(input).includes("/attributes"));
  expect(call?.[1]).toMatchObject({ method: "PATCH", body: JSON.stringify({ attributes: { ready: true } }) });
  // The editor stays open for the next attribute until Cancel or Escape.
  await waitFor(() => expect((within(attributes).getByLabelText("Key") as HTMLInputElement).value).toBe(""));
  await user.keyboard("{Escape}");
  expect(within(attributes).queryByLabelText("Key")).toBeNull();
  // Focus returns to the section's own control, whichever the server's answer leaves it.
  await waitFor(() => expect(document.activeElement).toBe(within(attributes).getByRole("button", { name: /^Edit attributes$|^\+ Add attribute$/ })));
});

it("edits tags in place: overrides an inherited tag, removes a direct one, and keeps a failed draft", async () => {
  const user = userEvent.setup();
  const tags = { owner: { value: "platform", inherited_from: "team" }, stage: { value: "raw", inherited_from: null } };
  let failPatch = true;
  const fetcher = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = String(input);
    if (url.includes("/tags") && init?.method === "PATCH") {
      if (failPatch) {
        failPatch = false;
        return new Response(JSON.stringify({ error: { code: "INVALID_REQUEST", details: { field: "tags.owner" }, message: "\"tags.owner\" holds U+001B: the only control characters it may hold are a line break and a tab" } }), { status: 400 });
      }
      return new Response(JSON.stringify({ ...pathRow({ tags: { ...tags, owner: { value: "storage", inherited_from: null } } }), changed: true }), { status: 200 });
    }
    if (url.includes("/tags") && init?.method === "DELETE") return new Response(JSON.stringify({ ...pathRow({ tags: { owner: tags.owner } }), changed: true }), { status: 200 });
    if (url.includes("/children")) return new Response(JSON.stringify(children()), { status: 200 });
    return new Response(JSON.stringify(pathRow({ tags })), { status: 200 });
  });
  stubFetch(fetcher);

  renderExplorer();

  await user.click(await screen.findByRole("button", { name: "Edit tags" }));
  const region = screen.getByRole("region", { name: /^Tags/ });
  expect(within(region).queryByRole("button", { name: "Remove tag owner" })).toBeNull();
  await user.click(within(region).getByRole("button", { name: "Override tag owner" }));
  const key = within(region).getByLabelText("Key") as HTMLInputElement;
  const value = within(region).getByLabelText("Value") as HTMLInputElement;
  expect(key.value).toBe("owner");
  expect(value.value).toBe("");

  await user.type(value, "storage");
  await user.click(within(region).getByRole("button", { name: "Save tag" }));
  expect((await within(region).findByRole("alert")).textContent).toBe("\"tags.owner\" holds U+001B: the only control characters it may hold are a line break and a tab");
  expect(key.value).toBe("owner");
  expect(value.value).toBe("storage");

  await user.click(within(region).getByRole("button", { name: "Save tag" }));
  await waitFor(() => expect(value.value).toBe(""));
  expect(fetcher.mock.calls.filter(([input, init]) => String(input).includes("/tags") && init?.method === "PATCH").at(-1)?.[1]).toMatchObject({ body: JSON.stringify({ tags: { owner: "storage" } }) });

  await user.click(within(region).getByRole("button", { name: "Remove tag stage" }));
  await waitFor(() => expect(fetcher.mock.calls.some(([input, init]) => String(input).includes("/tags") && init?.method === "DELETE")).toBe(true));
});

it("shows a Filesystem inventory entry whose name is not valid text as inert", async () => {
  mockReads(pathRow(), [
    child("caf\uFFFD-latin1", { type: "directory", navigable: false, key_base64: "Y2Fm6S1sYXRpbjEv" }),
    child("raw.csv", { listing_exact: { bytes: 0, modified_at: "2026-08-25T11:00:00Z" } }),
  ]);

  renderExplorer({ search: { view: "contents" } });

  const inert = await screen.findByRole("row", { name: /caf\uFFFD-latin1/ });
  expect(within(inert).queryByRole("link")).toBeNull();
  expect(within(inert).queryByRole("button")).toBeNull();
  expect(within(inert).getByText("Name is not valid text; Varve cannot record it")).toBeTruthy();
  const regular = screen.getByRole("row", { name: /raw\.csv/ });
  expect(within(regular).getByRole("button", { name: "Register raw.csv" })).toBeTruthy();
});

it("names a run's unreadable entries once on its source line, not as a warning about this folder", async () => {
  stubFetch(vi.fn(async (input: string | URL | Request) => new Response(
    JSON.stringify(String(input).includes("/children")
      ? { ...children([child("raw.csv", { listing_exact: { bytes: 0, modified_at: "2026-08-25T11:00:00Z" } })]), warnings: [{ code: "unread_entries", count: 1 }] }
      : pathRow()),
    { status: 200 },
  )));

  renderExplorer({ search: { view: "contents" } });

  const note = await screen.findByText("1 entry could not be read in this inventory.");
  expect(note.getAttribute("title")).toMatch(/somewhere in this Filesystem.*The run does not record where/);
  // The scope strip is a status of its own; no warning is.
  expect(screen.queryAllByRole("status").filter((status) => status.dataset.testid !== "scope-strip")).toEqual([]);
  expect(screen.queryByText(/missing here/)).toBeNull();
});

it("says unreadable across the figures of a row the listing could not read, and keeps — on a row that is only unmeasured", async () => {
  mockReads(pathRow(), [
    child("broken", { type: "other", navigable: false, issue: "entry_error" }),
    child("mnt", { type: "directory", navigable: false, issue: "nested_mount" }),
    child("plain", { type: "directory" }),
    child("secret", { type: "directory", navigable: false, issue: "permission_denied" }),
  ]);

  renderExplorer();
  fireEvent.click(await screen.findByRole("button", { name: "List this folder live" }));

  for (const name of ["broken", "secret"]) {
    const figures = within(await screen.findByRole("row", { name: new RegExp(name) })).getAllByRole("cell").slice(3, -1);
    expect(figures.map((cell) => [cell.textContent, cell.getAttribute("colspan")])).toEqual([["unreadable", "3"]]);
  }
  const figures = within(screen.getByRole("row", { name: /plain/ })).getAllByRole("cell").slice(3, -1);
  expect(figures.map((cell) => cell.textContent)).toEqual(["—", "—", "—"]);
  const mount = screen.getByRole("row", { name: /mnt/ });
  expect(within(mount).getAllByRole("cell").slice(3, -1).map((cell) => cell.textContent)).toEqual(["on another disk"]);
  expect(screen.queryByText("1 folder here is on another disk and is not counted")).toBeNull();
  expect(screen.getByRole("row", { name: /secret/ }).querySelector(".contents-mobile-facts")?.textContent).toBe("unreadable");
});

it("marks a registered row with a bookmark that opens its details, offers Register on another, named by its path on the machine, and registration leaves the listing figures alone", async () => {
  let registered = false;
  const logs = () => registered
    ? child("logs", { registered: true, type: "directory", kind: "directory", coverage: "full", stats: { count: 3, bytes: 2048, modified_at: "2026-08-24T12:00:00Z" }, observed_at: "2026-08-25T10:00:00Z", current_through: "2026-08-25T10:00:00Z" })
    : child("logs", { type: "directory" });
  const fetcher = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = String(input);
    if (init?.method === "PUT") {
      registered = true;
      return new Response(JSON.stringify({ ...pathRow({ path: "logs", description: null }), changed: true }), { status: 200 });
    }
    if (url.includes("/children")) return new Response(JSON.stringify(children([child("backups", { registered: true, type: "directory" }), logs()])), { status: 200 });
    return new Response(JSON.stringify(pathRow()), { status: 200 });
  });
  stubFetch(fetcher);

  renderExplorer({ resource: { id: filesystemID, slug: "work", mountedAt: { machine: "devbox", path: "/workspaces" } }, search: { view: "contents" } });

  const open = await screen.findByRole("button", { name: "Registered: backups/" });
  expect(open.querySelector("svg.lucide-bookmark")?.getAttribute("fill")).toBe("currentColor");
  expect(open.closest("td")?.classList.contains("contents-about")).toBe(true);

  const register = screen.getByRole("button", { name: "Register /workspaces/logs" });
  expect(register.textContent).toBe("Register");
  expect(register.closest("td")).toBe(screen.getByRole("row", { name: /logs/ }).querySelector("td.contents-about"));
  fireEvent.click(register);
  await screen.findByText("logs was registered.");
  expect(fetcher.mock.calls.filter(([, init]) => init?.method === "PUT").map(([input]) => String(input))).toEqual([`/api/storage/id/${filesystemID}/registration/logs`]);

  // The registration is visible, while the inventory still has no figures for this folder.
  await screen.findByRole("button", { name: "Registered: logs/" });
  const figures = within(screen.getByRole("row", { name: /logs/ })).getAllByRole("cell").slice(3, -1);
  expect(figures.map((cell) => cell.textContent)).toEqual(["—", "—", "—"]);
});

it("separates provider facts from Varve's registration in Contents", async () => {
  vi.spyOn(Date, "now").mockReturnValue(new Date("2026-08-25T12:00:00Z").valueOf());
  mockReads(pathRow(), [
    child("reports", {
      registered: true,
      description: "Monthly reports",
      tags: { project: { value: "finance", inherited_from: null } },
      type: "directory",
      kind: "directory",
      coverage: "truncated",
      stats: { count: 8, bytes: 2048, modified_at: "2026-08-24T12:00:00Z" },
      observed_at: "2026-08-25T10:00:00Z", current_through: "2026-08-25T10:00:00Z",
    }),
    child("raw.csv", { listing_exact: { bytes: 0, modified_at: "2026-08-25T11:00:00Z" } }),
    child("summary.txt", {
      registered: true,
      description: "Executive summary",
      type: "file",
      kind: "file",
      exact: { bytes: 30, allocated_bytes: 8192, modified_at: null },
      listing_exact: { bytes: 25, allocated_bytes: 4096, modified_at: "2026-08-25T09:00:00Z" },
      observed_at: "2026-08-25T08:00:00Z", current_through: "2026-08-25T08:00:00Z",
      observation_source: "inventory",
    }),
  ]);

  renderExplorer({ search: { view: "contents" } });

  expect((await screen.findByText(/^inventory of /)).getAttribute("title")).toMatch(/^Reads the inventory in use; nothing is refreshed or saved\. Listed /);
  expect((await screen.findAllByRole("columnheader")).map((header) => (header.querySelector("button") ?? header).textContent)).toEqual(["", "Name", "Description", "On disk", "Files", "Modified", "Details"]);
  expect(screen.queryByRole("columnheader", { name: "In Varve" })).toBeNull();

  // The registration stays visible even when the listing has no folder totals.
  const directoryRow = screen.getByRole("row", { name: /reports/ });
  const directoryCells = within(directoryRow).getAllByRole("cell");
  expect(within(directoryRow).getByRole("link", { name: "Open path reports" })).toBeTruthy();
  expect(within(directoryRow).getByText("Monthly reports")).toBeTruthy();
  // Files shows no tags: they are the registered path's, on its own page.
  expect(within(directoryRow).queryByText("finance")).toBeNull();
  expect(within(directoryRow).queryByText(/\+\d+ tags?/)).toBeNull();
  expect(directoryCells.slice(3, 6).map((cell) => cell.textContent)).toEqual(["—", "—", "—"]);
  // About leads with the filled bookmark, which opens the row's details.
  expect(within(directoryCells[2]).getByRole("button", { name: "Registered: reports/" })).toBeTruthy();
  expect(directoryCells[0].querySelector("svg.lucide-folder")).toBeTruthy();

  const unregisteredRow = screen.getByRole("row", { name: /raw\.csv/ });
  const unregisteredCells = within(unregisteredRow).getAllByRole("cell");
  expect(unregisteredCells[3].textContent).toBe("—");
  expect(unregisteredCells[3].querySelector("[title]")?.getAttribute("title")).toBe("From the listing · On disk: unavailable · Apparent size: 0 B");
  expect(unregisteredCells[4].textContent).toBe("—");
  expect(unregisteredCells[0].querySelector("svg.lucide-file")).toBeTruthy();
  expect(within(unregisteredCells[2]).getByRole("button", { name: "Register raw.csv" })).toBeTruthy();
  expect(screen.queryByText("unknown", { exact: false })).toBeNull();

  // An object's Size is its listing, not Varve's observation; the row names a Swath run observation.
  const fileRow = screen.getByRole("row", { name: /summary\.txt/ });
  const fileCells = within(fileRow).getAllByRole("cell");
  expect(fileCells[3].textContent).toBe("4.0 KiB");
  expect(fileCells[3].querySelector("[title]")?.getAttribute("title")).toBe("From the listing · On disk: 4.0 KiB · Apparent size: 25 B");
  expect(fileCells[5].textContent).toBe("3h ago");
  expect(within(fileCells[2]).getByRole("button", { name: "Registered: summary.txt" })).toBeTruthy();
  expect(fileCells[2].textContent).toBe("Executive summary");
});

it("sizes, counts and dates folders from the inventory's totals, and leaves what it lacks empty", async () => {
  mockReads(pathRow({ storage_id: bucketID }), [
    child("crawl-data/", {
      storage_id: bucketID,
      type: "prefix",
      listing_stats: { count: 31601, bytes: 3 * 1024 * 1024, modified_at: "2026-09-01T08:00:00Z" },
      registered: true,
      kind: "prefix",
      coverage: "full",
      stats: { count: 1, bytes: 1, modified_at: "2026-08-24T12:00:00Z" },
      observed_at: "2026-08-25T10:00:00Z", current_through: "2026-08-25T10:00:00Z",
    }),
    child("projects/", { storage_id: bucketID, type: "prefix" }),
    child("undated/", {
      storage_id: bucketID,
      type: "prefix",
      listing_stats: { count: 2, bytes: 10, modified_at: null },
      registered: true,
      kind: "prefix",
      coverage: "full",
      stats: { count: 1, bytes: 1, modified_at: "2026-08-24T12:00:00Z" },
      observed_at: "2026-08-25T10:00:00Z", current_through: "2026-08-25T10:00:00Z",
    }),
  ]);

  renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "archive" }, search: { view: "contents" } });

  const listed = within(await screen.findByRole("row", { name: /crawl-data/ })).getAllByRole("cell");
  expect(listed[3].textContent).toBe("3.0 MiB");
  expect(listed[3].querySelector("[title]")?.getAttribute("title")).toBe("From the listing · Size: 3.0 MiB");
  expect(listed[4].textContent).toBe("31,601");
  // Modified for a folder is the newest time among what the inventory counted beneath it.
  expect(listed[5].querySelector("[title]")?.getAttribute("title")).toMatch(/^From the listing · /);

  const unsummed = within(screen.getByRole("row", { name: /projects/ })).getAllByRole("cell");
  expect(unsummed[3].textContent).toBe("—");
  expect(unsummed[4].textContent).toBe("—");
  expect(unsummed[5].textContent).toBe("—");

  // A folder the inventory counted without a newest time shows none, not its own observation's.
  const undated = within(screen.getByRole("row", { name: /undated/ })).getAllByRole("cell");
  expect(undated[5].textContent).toBe("—");
});

function servePricedRows(priced: boolean, truncated = false, unread?: number) {
  const cost = (monthly: string | null, unpriced = 0) => ({ monthly_usd: monthly, billable_bytes: monthly === null ? 0 : 1024, unpriced_objects: unpriced, unpriced_bytes: unpriced * 1024, price_basis: monthly === null ? null : "provider" });
  const rows = (priced: boolean) => [
    child("whole/", { storage_id: bucketID, type: "prefix", listing_stats: { count: 3, bytes: 1024, modified_at: null }, ...(priced ? { estimated_storage_cost: cost("1.234567") } : {}) }),
    child("partial/", { storage_id: bucketID, type: "prefix", listing_stats: { count: 4, bytes: 3072, modified_at: null }, ...(priced ? { estimated_storage_cost: cost("0.500000", 2) } : {}) }),
    child("uncounted/", { storage_id: bucketID, type: "prefix" }),
    child("notes.csv", { storage_id: bucketID, type: "object", listing_exact: { bytes: 2048, modified_at: null }, ...(priced ? { estimated_storage_cost: cost("2.495000") } : {}) }),
  ];
  const pricing = { service: "aws-s3", region: "us-east-1", dimensions: {}, currency: "USD", rates_as_of: "2026-11-21", price_basis: "provider" };
  const wire = v1Wire(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (!url.pathname.includes("/children")) return Response.json(pathRow({ storage_id: bucketID }));
    if (url.searchParams.get("view") === "registered") return Response.json(children());
    const listing = { coverage: truncated ? "truncated" : "full", observed_at: "2026-11-21T00:00:00Z", current_through: "2026-11-21T00:00:00Z", source: "inventory" };
    return Response.json({ ...children(rows(priced)), listing, ...(priced ? { pricing } : {}) });
  });
  vi.stubGlobal("fetch", async (input: string | URL | Request, init?: RequestInit) => {
    const answer = await wire(input, init);
    if (unread === undefined || !new URL(String(input), "http://varve.test").pathname.endsWith("/entries")) return answer;

    const page = await answer.json() as EntryPage;
    return Response.json({ ...page, listing: { ...page.listing, unread_entries_only: unread } });
  });
}

it("marks a folder's figures under a truncated listing as ls -c does, and keeps them bare for unread entries alone", async () => {
  for (const unread of [undefined, 1, 2]) {
    servePricedRows(true, true, unread);
    renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "archive" }, search: { view: "contents" } });
    const whole = within(await screen.findByRole("row", { name: /whole/ })).getAllByRole("cell");
    expect(whole.slice(3, 5).map((cell) => cell.textContent)).toEqual(unread ? ["1.0 KiB", "3"] : ["≥1.0 KiB", "≥3"]);
    // A listed object's own size is exact under any listing, and an unknown figure stays a dash.
    expect(within(screen.getByRole("row", { name: /notes\.csv/ })).getAllByRole("cell")[3].textContent).toBe("2.0 KiB");
    expect(within(screen.getByRole("row", { name: /uncounted/ })).getAllByRole("cell").slice(3, 5).map((cell) => cell.textContent)).toEqual(["—", "—"]);
    expect(screen.queryByText("The listing is not complete.") !== null).toBe(!unread);
    expect.soft(whole[5].querySelector("[aria-hidden]")?.textContent).toBe(unread ? "$1" : "≥$1");
    expect.soft(whole[5].querySelector("[title]")?.getAttribute("title")).toBe(unread ? "$1.23" : "at least $1.23");
    const partial = within(screen.getByRole("row", { name: /partial/ })).getAllByRole("cell");
    expect(partial[5].querySelector("[aria-hidden]")?.textContent).toBe("≥$0");
    expect(partial[5].querySelector("[title]")?.getAttribute("title")).toBe("at least $0.49");
    if (unread) {
      expect.soft(screen.queryAllByText(/could not be read in this inventory\./).map((note) => note.textContent)).toEqual([
        unread === 1 ? "1 entry could not be read in this inventory." : "2 entries could not be read in this inventory.",
      ]);
    }
    cleanup();
  }
});

it("says an empty page of a truncated listing lists nothing, not that the level is empty", async () => {
  for (const coverage of ["full", "truncated"]) {
    stubFetch(vi.fn(async (input: string | URL | Request) => Response.json(
      String(input).includes("/children") ? { ...children([]), listing: { coverage, observed_at: "2026-11-21T00:00:00Z", current_through: "2026-11-21T00:00:00Z", source: "inventory" } } : pathRow(),
    )));
    renderExplorer({ search: { view: "contents" } });
    const heading = await screen.findByRole("heading", { name: /^No files/ });
    expect(heading.textContent).toBe(coverage === "full" ? "No files at this level" : "No files listed");
    expect(screen.queryByText("The listing is not complete.") !== null).toBe(coverage === "truncated");
    cleanup();
  }
});

it("marks both sizes of a Filesystem folder under a truncated listing, and the facts its details show", async () => {
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (url.pathname.includes("/prefixes/d")) return Response.json({ error: { code: "PATH_NOT_REGISTERED", message: "not registered" } }, { status: 404 });
    if (!url.pathname.includes("/children")) return Response.json(pathRow());
    if (url.searchParams.get("view") === "registered") return Response.json(children());
    return Response.json({ ...children([child("d", { type: "directory", navigable: true, listing_stats: { count: 1, bytes: 10_092_544, allocated_bytes: 3_276_800, modified_at: null } })]), listing: { coverage: "truncated", observed_at: "2026-11-21T00:00:00Z", current_through: "2026-11-21T00:00:00Z", source: "inventory" } });
  }));
  renderExplorer({ search: { view: "contents" } });

  const cells = within(await screen.findByRole("row", { name: /Open path d\b/ })).getAllByRole("cell");
  expect(cells.slice(3, 5).map((cell) => cell.textContent)).toEqual(["≥3.1 MiB", "≥1"]);
  expect(cells[3].querySelector("[title]")?.getAttribute("title")).toBe("From the listing · On disk: ≥3.1 MiB · Apparent size: ≥9.6 MiB");
  fireEvent.click(screen.getByRole("button", { name: "Details for d" }));
  const listed = await within(await screen.findByRole("dialog")).findByLabelText("Listed facts");
  expect(within(listed).getByText("On disk").parentElement?.textContent).toBe("On disk≥3.1 MiB From the listing");
  expect(within(listed).getByText("Apparent size").parentElement?.textContent).toBe("Apparent size≥9.6 MiB From the listing");
  expect(within(listed).getByText("Files").parentElement?.textContent).toBe("Files≥1 From the listing");
});

it.each([
  ["filesystem", undefined, "full", undefined, "directory", 3_260_416, "3.1 MiB", "On disk: 3.1 MiB · Apparent size: 9.6 MiB"],
  ["filesystem", undefined, "truncated", undefined, "directory", 3_260_416, "≥3.1 MiB", "On disk: ≥3.1 MiB · Apparent size: ≥9.6 MiB"],
  ["filesystem", undefined, "truncated", 1, "directory", 3_260_416, "3.1 MiB", "On disk: 3.1 MiB · Apparent size: 9.6 MiB"],
  ["filesystem", undefined, "truncated", undefined, "file", 3_260_416, "3.1 MiB", "On disk: 3.1 MiB · Apparent size: 9.6 MiB"],
  ["filesystem", undefined, "full", undefined, "file", null, "—", "On disk: unavailable · Apparent size: 9.6 MiB"],
  ["filesystem", undefined, "full", undefined, "file", 0, "0 B", "On disk: 0 B · Apparent size: 9.6 MiB"],
  ["filesystem", "logical", "full", undefined, "directory", null, "9.6 MiB", "Size: 9.6 MiB"],
  ["filesystem", "logical", "full", undefined, "file", null, "9.6 MiB", "Size: 9.6 MiB"],
  ["bucket", undefined, "full", undefined, "object", null, "9.6 MiB", "Size: 9.6 MiB"],
  ["bucket", undefined, "truncated", undefined, "prefix", null, "≥9.6 MiB", "Size: ≥9.6 MiB"],
] as const)("shows one %s (%s) size and its hover and Details under %s coverage (%s, %s, %s)", async (kind, sizeBasis, coverage, unread, type, allocation, cell, hover) => {
  const storageID = kind === "bucket" ? bucketID : workID;
  const measured = { bytes: 10_100_000, allocated_bytes: allocation, modified_at: null };
  const exact = type === "file" || type === "object";
  const wire = v1Wire(async (input) => {
    const url = new URL(String(input), "http://varve.test");
    if (!url.pathname.includes("/children")) return Response.json(pathRow({ storage_id: storageID }));
    if (url.searchParams.get("view") === "registered") return Response.json(children());
    return Response.json({ ...children([
      child("data", { storage_id: storageID, type, ...(exact ? { listing_exact: measured } : { listing_stats: { ...measured, count: 1 } }) }),
    ]), listing: { coverage, observed_at: "2026-11-21T00:00:00Z", current_through: "2026-11-21T00:00:00Z", source: "inventory" } });
  });
  vi.stubGlobal("fetch", async (input: string | URL | Request, init?: RequestInit) => {
    const response = await wire(input, init);
    if (unread === undefined || !String(input).split("?")[0].endsWith("/entries")) return response;
    const page = await response.json() as EntryPage;
    return Response.json({ ...page, listing: { ...page.listing, unread_entries_only: unread } });
  });
  renderExplorer({ kind, resource: { id: storageID, slug: "test", sizeBasis }, search: { view: "contents" } });

  const row = await screen.findByRole("row", { name: /data/ });
  const size = within(row).getAllByRole("cell")[3];
  expect(size.textContent).toBe(cell);
  expect(size.querySelector("[title]")?.getAttribute("title")).toBe(`${exact ? "From the listing" : "From the listing"} · ${hover}`);
  fireEvent.click(within(row).getByRole("button", { name: "Details for data" }));
  const listed = await within(await screen.findByRole("dialog")).findByLabelText("Listed facts");
  const fields = Array.from(listed.querySelectorAll("dt")).filter((term) => term.textContent === "Size" || term.textContent === "Apparent size" || term.textContent === "On disk");
  expect(fields.map((term) => `${term.textContent}: ${term.nextElementSibling!.firstElementChild!.textContent}`).join(" · ")).toBe(hover);
});

it.each([
  ["full", undefined, "3.1 MiB"],
  ["truncated", 1, "3.1 MiB"],
  ["truncated", undefined, "≥3.1 MiB"],
] as const)("uses the %s page verdict beside a mount (unread-only count %s)", async (coverage, unread, size) => {
  const facts = { bytes: 10_100_000, allocated_bytes: 3_260_416, modified_at: null };
  const wire = v1Wire(async (input) => {
    const url = new URL(String(input), "http://varve.test");
    if (!url.pathname.includes("/children")) return Response.json(pathRow({ path: "" }));
    if (url.searchParams.get("view") === "registered") return Response.json(children());
    return Response.json({ ...children([
      child("beside", { type: "directory", listing_stats: { ...facts, count: 1 } }),
      child("exact.csv", { listing_exact: facts }),
      child("mnt", { type: "directory", issue: "nested_mount", navigable: false }),
    ]), listing: { nested_mount_count: 1, coverage, observed_at: "2026-11-21T00:00:00Z", current_through: "2026-11-21T00:00:00Z", source: "inventory" } });
  });
  vi.stubGlobal("fetch", async (input: string | URL | Request, init?: RequestInit) => {
    const response = await wire(input, init);
    if (unread === undefined || !String(input).split("?")[0].endsWith("/entries")) return response;
    const page = await response.json() as EntryPage;
    return Response.json({ ...page, listing: { ...page.listing, unread_entries_only: unread } });
  });
  renderExplorer({ search: { view: "contents" } });

  const beside = await screen.findByRole("row", { name: /beside/ });
  expect.soft(within(beside).getAllByRole("cell")[3].textContent).toBe(size);
  expect.soft(within(screen.getByRole("row", { name: /exact\.csv/ })).getAllByRole("cell")[3].textContent).toBe("3.1 MiB");
  const mount = screen.getByRole("row", { name: /mnt/ });
  expect.soft(within(mount).getAllByRole("cell").slice(3, -1).map((cell) => cell.textContent)).toEqual(["on another disk"]);
  expect.soft(screen.queryAllByText("1 folder here is on another disk and is not counted")).toHaveLength(1);
});

it("adds a Per month column only to a listing that prices its rows, in whole dollars with the cents on hover", async () => {
  servePricedRows(true);
  renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "archive" }, search: { view: "contents" } });

  const table = await screen.findByRole("table", { name: "Files" });
  // The icon and Name columns lead; the Size header also says the order, the largest first where an inventory sizes the level.
  const headers = within(table).getAllByRole("columnheader").slice(2).map((header) => header.textContent);
  expect(headers).toEqual(["Description", "Sorted by size, largest firstSize", "Files", "Cost / month", "Modified", "Details"]);
  const priced = within(await within(table).findByRole("row", { name: /whole/ })).getAllByRole("cell");
  expect(priced[5].querySelector("[aria-hidden]")?.textContent).toBe("$1");
  expect(priced[5].querySelector(".visually-hidden")?.textContent).toBe("$1.23");
  expect(priced[5].querySelector("[title]")?.getAttribute("title")).toBe("$1.23");
  // An estimate that leaves objects unpriced is a lower bound, as the Overview marks one.
  const partial = within(screen.getByRole("row", { name: /partial/ })).getAllByRole("cell");
  expect(partial[5].querySelector("[aria-hidden]")?.textContent).toBe("≥$0");
  expect(partial[5].querySelector("[title]")?.getAttribute("title")).toBe("at least $0.49");
  expect(partial[1].querySelector(".contents-mobile-facts")?.textContent).toContain("at least $0.49 / month");
  const uncounted = within(screen.getByRole("row", { name: /uncounted/ })).getAllByRole("cell");
  expect(uncounted[5].textContent).toBe("—");
  // A listed object has its own price.
  const object = within(screen.getByRole("row", { name: /notes\.csv/ })).getAllByRole("cell");
  expect(object[5].querySelector("[title]")?.getAttribute("title")).toBe("$2.50");
  cleanup();

  servePricedRows(false);
  renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "archive" }, search: { view: "contents" } });
  const unpricedTable = await screen.findByRole("table", { name: "Files" });
  await within(unpricedTable).findByRole("row", { name: /whole/ });
  expect(within(unpricedTable).getAllByRole("columnheader").slice(2).map((header) => header.textContent)).toEqual(["Description", "Sorted by size, largest firstSize", "Files", "Modified", "Details"]);
});

it("shows a priced object and a dash for an uncounted prefix on live Contents", async () => {
  const wire = v1Wire((input) => Response.json(String(input).includes("/children") ? children() : pathRow({ storage_id: bucketID })));
  vi.stubGlobal("fetch", (input: string | URL | Request, init?: RequestInit) => {
    const url = new URL(String(input), "http://varve.test");
    if (url.pathname.endsWith("/entries") && url.searchParams.get("source") === "live") return Response.json(pricedLivePage);
    return wire(input, init);
  });
  renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "archive", provider: "s3", live_listing: true } });
  fireEvent.click(await screen.findByRole("button", { name: "List this folder live" }));

  const table = await screen.findByRole("table", { name: "Files" });
  const header = await within(table).findByRole("columnheader", { name: "Cost / month" });
  const column = within(table).getAllByRole("columnheader").indexOf(header);
  const prefix = within(table).getByRole("row", { name: /logs/ });
  expect(within(prefix).getAllByRole("cell")[column].textContent).toBe("—");
  const object = within(table).getByRole("row", { name: /data\.bin/ });
  expect(within(object).getAllByRole("cell")[column].querySelector("[title]")?.getAttribute("title")).toBe("$0.02");
});

it("says in the scope strip where the folder is, how many entries it holds and where the listing came from", async () => {
  vi.spyOn(Date, "now").mockReturnValue(new Date("2026-10-06T12:00:00Z").valueOf());
  const listings = [
    [{ coverage: "full", observed_at: "2026-10-06T12:00:00Z", current_through: "2026-10-06T12:00:00Z", source: "live" }, "In work · 1 entry, 0 registered · read live, just now"],
    [{ coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", source: "inventory" }, "In work · 1 entry, 0 registered · inventory of 18 Sep 2026, 09:00 UTC"],
  ] as const;
  for (const [listing, line] of listings) {
    stubFetch(vi.fn(async (input: string | URL | Request) => new Response(
      JSON.stringify(String(input).includes("/children") ? { ...children([child("logs")]), listing } : pathRow()),
      { status: 200 },
    )));
    renderExplorer({ search: listing.source === "inventory" ? { view: "contents" } : undefined });
    if (listing.source === "live") fireEvent.click(await screen.findByRole("button", { name: "List this folder live" }));
    await waitFor(() => expect(screen.getByTestId("scope-strip").textContent).toBe(line));
    cleanup();
  }
});

/** mockContentsPages serves Storage contents pages by cursor and records each children request. */
function mockContentsPages(pages: Record<string, Record<string, unknown>>) {
  const requests: URL[] = [];
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (!url.pathname.includes("/children")) return new Response(JSON.stringify(pathRow()), { status: 200 });
    // Browse also reads the registered level from the record; these tests count the listing's reads.
    if (url.searchParams.get("view") === "registered") return new Response(JSON.stringify(children()), { status: 200 });
    requests.push(url);
    return new Response(JSON.stringify(pages[url.searchParams.get("cursor") ?? ""]), { status: 200 });
  }));
  return requests;
}

function namedChildren(from: number, count: number, allocated_bytes?: number) {
  return Array.from({ length: count }, (_, index) => child(`entry-${String(from + index).padStart(3, "0")}`, { type: "directory", listing_stats: { count: 1, bytes: 1, allocated_bytes, modified_at: null } }));
}

it("renders the first 50 contents rows at once and loads later pages on request", async () => {
  const user = userEvent.setup();
  const requests = mockContentsPages({
    "": { items: namedChildren(0, 50), total: null, next_cursor: "page-2", listing: { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", source: "inventory" }, warnings: [{ code: "unknown_lengths", count: 2 }] },
    "page-2": { items: namedChildren(50, 10), total: null, next_cursor: null, listing: { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", source: "inventory" }, warnings: [{ code: "unknown_lengths", count: 3 }] },
  });

  renderExplorer({ search: { view: "contents" } });

  await screen.findByRole("row", { name: /entry-049/ });
  expect(screen.getByText("Some listed entries have unknown sizes.")).toBeTruthy();
  expect(screen.getAllByRole("link", { name: /^Open path entry-/ })).toHaveLength(50);
  expect(screen.getAllByText("First 50 entries")).toHaveLength(1);
  await waitFor(() => expect(screen.getByTestId("scope-strip").textContent).toBe("In work · 50+ entries, 0 registered · inventory of 18 Sep 2026, 09:00 UTC"));
  expect(requests).toHaveLength(1);
  expect(requests[0].searchParams.get("limit")).toBe("50");
  expect(requests[0].searchParams.get("view")).toBe("contents");

  await user.click(screen.getByRole("button", { name: "Load more" }));
  await screen.findByRole("row", { name: /entry-059/ });
  expect(screen.getAllByRole("link", { name: /^Open path entry-/ })).toHaveLength(60);
  expect(requests.map((url) => url.searchParams.get("cursor"))).toEqual([null, "page-2"]);
  expect(screen.getByTestId("scope-strip").textContent).toContain(" · 60 entries, 0 registered · ");
  expect(screen.getAllByText("Some listed entries have unknown sizes.")).toHaveLength(1);
  expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
});

it("reads the level again and goes on when Load more meets a cursor of an earlier inventory version", async () => {
  const user = userEvent.setup();
  const listing = { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", source: "inventory" };
  const cursors: (string | null)[] = [];
  let refreshed = false;
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (!url.pathname.includes("/children")) return new Response(JSON.stringify(pathRow()), { status: 200 });
    if (url.searchParams.get("view") === "registered") return new Response(JSON.stringify(children()), { status: 200 });

    const cursor = url.searchParams.get("cursor");
    cursors.push(cursor);
    if (cursor === "version-1-page-2") {
      refreshed = true;
      return Response.json({ error: { code: "INVALID_CURSOR", message: "the inventory changed version", details: {}, request_id: null } }, { status: 400 });
    }
    if (cursor === "version-2-page-2") return Response.json({ items: namedChildren(50, 10), total: null, next_cursor: null, listing });
    return Response.json({ items: namedChildren(0, 50), total: null, next_cursor: refreshed ? "version-2-page-2" : "version-1-page-2", listing });
  }));

  renderExplorer({ search: { view: "contents" } });
  await screen.findByRole("row", { name: /entry-049/ });

  await user.click(screen.getByRole("button", { name: "Load more" }));
  await screen.findByRole("row", { name: /entry-059/ });
  expect(cursors).toEqual([null, "version-1-page-2", null, "version-2-page-2"]);
  expect(screen.getAllByRole("link", { name: /^Open path entry-/ })).toHaveLength(60);
  expect(screen.queryByText(/Loading more failed/)).toBeNull();
  expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
});

it("counts loaded contents against a known total", async () => {
  mockContentsPages({ "": { items: namedChildren(0, 50), total: 31601, next_cursor: "page-2" } });

  renderExplorer({ search: { view: "contents" } });

  expect((await screen.findAllByText("50 of 31,601 entries")).length).toBeGreaterThan(0);
});

it("heads a Filesystem's root with no badge, Refresh on the title row, and its stable link behind the copy button beside the title", async () => {
  const user = userEvent.setup();
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  mockReads(pathRow({ kind: "directory", coverage: "full", stats: { count: 2, bytes: 1024, modified_at: null }, observed_at: "2026-08-25T10:00:00Z", current_through: "2026-08-25T10:00:00Z" }));
  renderExplorer({ resource: { id: filesystemID, slug: null, locator: "file:///people/alice", mountedAt: { machine: "devbox", path: "/people/alice" } }, stableHref: `/s/${filesystemID}` });

  const refresh = await screen.findByRole("button", { name: "Refresh" });
  const title = refresh.closest(".location-title-row") as HTMLElement;
  // The breadcrumb and sidebar icon say it is a Filesystem; no badge repeats it.
  expect(title.querySelector("[data-slot=badge]")).toBeNull();
  // The record has one place, beside the contents, so the title row has nothing that moves it.
  expect(within(title).getAllByRole("button").map((button) => button.getAttribute("aria-label") ?? button.textContent)).not.toContain("About beside the contents");
  // The stable link has no row on the page; the copy button beside the title copies it.
  expect(screen.queryByText(/Stable link/)?.closest("details")?.open ?? false).toBe(false);
  const copy = within(title.querySelector(".location-name") as HTMLElement).getByRole("button", { name: "Copy stable link" });
  await user.click(copy);
  await waitFor(() => expect(writeText).toHaveBeenCalledWith(`${window.location.origin}/s/${filesystemID}`));
  // Then the root's line, which names its figures and its inventory.
  expect(title.nextElementSibling!.contains(screen.getByLabelText("Path facts"))).toBe(true);
});

it("keeps a Bucket root's provider as its one badge", async () => {
  mockReads(pathRow({ storage_id: "bk_00000000000000000000" }));
  renderExplorer({ kind: "bucket", resource: { id: "bk_00000000000000000000", slug: "archive", provider: "s3" } });

  const title = (await screen.findByRole("heading", { level: 1, name: "archive" })).closest(".location-title-row") as HTMLElement;
  expect([...title.querySelectorAll("[data-slot=badge]")].map((badge) => badge.textContent)).toEqual(["S3 bucket"]);
});

/** stubCloudAccounts serves one AWS cloud account, `acct_prod`, through listCloudAccounts, and the Bucket root's PathRow. */
function stubCloudAccounts() {
  const account = { id: "acct_prod", slug: "prod", name: "Production", provider: "aws", provider_account_id: "123456789012", description: null, tags: {}, aws: { profile: "prod" }, bucket_count: 1, created_at: "2026-11-01T00:00:00.000000000Z", updated_at: "2026-11-01T00:00:00.000000000Z" };
  const fetch = vi.fn(async (input: string | URL | Request) => {
    const url = String(input);
    if (url.startsWith("/api/v1/cloud-accounts?")) return new Response(JSON.stringify({ items: [account], total: 1, next_cursor: null }), { status: 200 });
    return new Response(JSON.stringify(url.includes("/children") ? children() : pathRow({ storage_id: bucketID })), { status: 200 });
  });
  stubFetch(fetch);
  return fetch;
}


it("names a Bucket root's cloud account beside its provider, with the provider account and the Bucket's own AWS profile on hover", async () => {
  stubCloudAccounts();
  renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "archive", provider: "s3", cloud_account_id: "acct_prod", aws_profile: "archive-reader" } });

  const name = await screen.findByText("Production");
  expect(name.closest(".location-name")?.querySelector("[data-slot=badge]")?.textContent).toBe("S3 bucket");
  expect(name.getAttribute("title")).toBe("AWS account 123456789012. This Bucket uses AWS profile archive-reader.");
});

it("shows no cloud account for a Bucket that belongs to none", async () => {
  const fetch = stubCloudAccounts();
  renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "archive", provider: "s3", cloud_account_id: null, aws_profile: null } });

  const title = (await screen.findByRole("heading", { level: 1, name: "archive" })).closest(".location-name") as HTMLElement;
  // The title's Copy path button has no text of its own.
  expect([...title.children].map((child) => child.textContent)).toEqual(["archive", "S3 bucket", ""]);
  expect(within(title).getByRole("button", { name: "Copy path" })).toBeTruthy();
  expect(screen.queryByText("Production")).toBeNull();
  expect(fetch.mock.calls.some(([input]) => String(input).includes("/cloud-accounts"))).toBe(false);
});

it("reads no cloud account where the server does not let the browser read them", async () => {
  const fetch = stubCloudAccounts();
  renderExplorer({ writes: false, kind: "bucket", resource: { id: bucketID, slug: "archive", provider: "s3", cloud_account_id: "acct_prod", aws_profile: "archive-reader" } });

  await screen.findByRole("heading", { level: 1, name: "archive" });
  expect(screen.queryByText("Production")).toBeNull();
  expect(fetch.mock.calls.some(([input]) => String(input).includes("/cloud-accounts"))).toBe(false);
});

it("names an Azure container and its storage account beside the cloud account, and offers its live listing", async () => {
  stubCloudAccounts();
  renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "photos", provider: "azblob", live_listing: true, storage_account: "mediastore", cloud_account_id: "acct_prod", aws_profile: null } });

  const title = (await screen.findByRole("heading", { level: 1, name: "photos" })).closest(".location-name") as HTMLElement;
  await within(title).findByText("Production");
  expect([...title.children].map((child) => child.textContent)).toEqual(["photos", "Azure container", "", "mediastore", "Production"]);
  expect(within(title).getByText("mediastore").getAttribute("title")).toBe("Storage account");
  expect(await screen.findByRole("button", { name: "List this folder live" })).toBeTruthy();
});

it("offers List live beside an attached inventory for an S3 bucket and an Azure container alike", async () => {
  const listing = { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", source: "inventory" };
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (!url.pathname.includes("/children")) return new Response(JSON.stringify(pathRow({ storage_id: bucketID })), { status: 200 });
    return new Response(JSON.stringify({ ...children([child("reports/", { navigable: true, type: "directory" })]), listing }), { status: 200 });
  }));

  renderExplorer({ kind: "bucket", resource: { id: bucketID, live_listing: true, provider: "s3", slug: "archive" }, search: { view: "contents" } });
  expect((await screen.findByRole("button", { name: "List this folder live" })).getAttribute("title")).toMatch(/Provider requests may be charged/);

  cleanup();
  renderExplorer({ kind: "bucket", resource: { id: bucketID, live_listing: true, provider: "azblob", slug: "photos", storage_account: "mediastore" }, search: { view: "contents" } });
  expect(await screen.findByRole("button", { name: "List this folder live" })).toBeTruthy();

  // Without entries.live, as on a read-only server, the storage is never offered live.
  cleanup();
  renderExplorer({ writes: false, kind: "bucket", resource: { id: bucketID, live_listing: true, provider: "s3", slug: "archive" }, search: { view: "contents" } });
  expect((await screen.findAllByText(/reports/)).length).toBeGreaterThan(0);
  expect(screen.queryByRole("button", { name: "List this folder live" })).toBeNull();
});

it("heads the location with its name and actions, then the Registered card with the path's record, then the list", async () => {
  const user = userEvent.setup();
  mockReads(pathRow({
    attributes: { owner: "team" },
    kind: "directory",
    coverage: "truncated",
    stats: { count: 2, bytes: 1024, modified_at: null },
    observed_at: "2026-08-25T10:00:00Z", current_through: "2026-08-25T10:00:00Z",
  }));

  renderExplorer({ relativePath: "runs" });

  const path = await screen.findByRole("heading", { level: 1, name: "runs" });
  const header = screen.getByRole("region", { name: "Current Filesystem path" });
  const refresh = screen.getByRole("button", { name: "Refresh" });
  const aside = await about();
  const children = screen.getByRole("region", { name: "Files" });
  for (const part of [path, refresh]) expect(header.contains(part)).toBe(true);
  expect(screen.queryByRole("button", { name: "About beside the contents" })).toBeNull();
  // Below the root the header has its one line of figures, and no chips and no Details.
  expect(within(header).getByLabelText("Path facts").textContent).toMatch(/^— on disk in 2 files · refreshed /);
  expect(header.querySelector(".tag-row")).toBeNull();
  expect(screen.queryByRole("button", { name: "Details" })).toBeNull();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByLabelText("Observation status")).toBeNull();
  expect(within(header).getByText("folder").getAttribute("data-slot")).toBe("badge");

  // The card holds the whole record: when it was registered in its head, then the description, tags, attributes, and Refresh details, closed.
  expect(aside.getAttribute("aria-label")).toBe("Registered: runs");
  const heading = within(aside).getByRole("heading", { level: 2, name: "Registered" });
  expect(aside.querySelector(".registered-when")?.textContent).toBe("registered 24 Aug 2026, 07:00 UTC");
  expect(within(aside).queryByLabelText("Facts")).toBeNull();
  // The description leads the page, under the title; the card does not repeat it.
  const description = screen.getByRole("region", { name: "Description" });
  expect(within(aside).queryByRole("region", { name: "Description" })).toBeNull();
  const tags = within(aside).getByRole("region", { name: /^Tags/ });
  const attributes = within(aside).getByRole("region", { name: /^Attributes/ });
  const details = within(aside).getByText("Refresh details").closest("details")!;
  expect(details.open).toBe(false);
  for (const [before, after] of [[path, description], [description, aside], [heading, tags], [tags, attributes], [attributes, details], [aside, children]] as const) {
    expect(before.compareDocumentPosition(after) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  }

  // Remove controls appear only once the attributes are being edited; Escape ends the edit.
  expect(within(attributes).getByText("owner")).toBeTruthy();
  expect(within(attributes).queryByRole("button", { name: "Remove attribute owner" })).toBeNull();
  await user.click(within(attributes).getByRole("button", { name: "Edit attributes" }));
  expect(within(attributes).getByRole("button", { name: "Remove attribute owner" })).toBeTruthy();
  await user.keyboard("{Escape}");
  expect(within(attributes).queryByLabelText("Key")).toBeNull();
  await waitFor(() => expect(document.activeElement).toBe(within(attributes).getByRole("button", { name: "Edit attributes" })));
});

it("offers Register in an unregistered Contents row's About, just after its name in tab order", async () => {
  const user = userEvent.setup();
  mockReads(pathRow(), [child("logs", { type: "directory" })]);

  renderExplorer({ search: { view: "contents" } });

  const row = await screen.findByRole("row", { name: /logs/ });
  within(row).getByRole("link", { name: "Open path logs" }).focus();
  await user.tab();
  expect(document.activeElement).toBe(within(row).getByRole("button", { name: "Register logs" }));
});

it("orders Contents on the server, keeping the server's order for the first page", async () => {
  const user = userEvent.setup();
  const items = [
    child("gamma", { registered: true, listing_exact: { bytes: 500, modified_at: "2026-09-01T00:00:00Z" } }),
    child("alpha", { type: "directory", listing_exact: null }),
    child("beta", { registered: true, listing_exact: { bytes: 10, modified_at: "2026-01-01T00:00:00Z" } }),
  ];
  const names = () => screen.getAllByRole("link", { name: /^Open path / }).map((link) => link.getAttribute("aria-label"));

  let requests = mockContentsPages({ "": children(items) });
  const { router } = renderExplorer({ search: { view: "contents" } });
  await screen.findByRole("row", { name: /gamma/ });
  expect(names()).toEqual(["Open path gamma", "Open path alpha", "Open path beta"]);
  // An inventory sizes the level, so with no order asked the largest come first.
  expect([requests[0].searchParams.get("sort"), requests[0].searchParams.get("direction")]).toEqual(["size", "desc"]);

  await user.click(screen.getByRole("button", { name: /^Sort by on disk, smallest first/ }));
  await waitFor(() => expect(router.state.location.search).toMatchObject({ sort: "size", view: "inside" }));
  cleanup();

  requests = mockContentsPages({ "": children(items) });
  renderExplorer({ search: { sort: "modified", view: "contents" } });
  await screen.findByRole("row", { name: /gamma/ });
  expect(requests[0].searchParams.get("sort")).toBe("modified_at");
  expect(requests[0].searchParams.get("direction")).toBe("asc");
  expect(screen.getByRole("columnheader", { name: /Modified/ }).getAttribute("aria-sort")).toBe("ascending");
  cleanup();

  requests = mockContentsPages({ "": children(items) });
  renderExplorer({ search: { sort: "-size", view: "contents" } });
  await screen.findByRole("row", { name: /gamma/ });
  expect(requests[0].searchParams.get("sort")).toBe("size");
  expect(requests[0].searchParams.get("direction")).toBe("desc");
  cleanup();

  // A live listing has no inventory's sizes, so with no order asked it is by name.
  requests = mockContentsPages({ "": children(items) });
  renderExplorer({ search: { view: "contents" } });
  await screen.findByRole("row", { name: /gamma/ });
  const before = requests.length;
  await user.click(await screen.findByRole("button", { name: "List this folder live" }));
  await waitFor(() => expect(requests.length).toBeGreaterThan(before));
  expect(requests.at(-1)!.searchParams.has("sort")).toBe(false);
});

it("shows no bookmark on an unregistered row when registration is unavailable, and keeps a registered row's", async () => {
  mockReads(pathRow(), [child("logs"), child("reports", { registered: true, type: "directory" })]);

  renderExplorer({ writes: false, search: { view: "contents" } });

  const row = await screen.findByRole("row", { name: /logs/ });
  expect(within(row).queryByRole("button", { name: /^Register/ })).toBeNull();
  expect(within(row).getAllByRole("cell")[2].childElementCount).toBe(0);
  expect(screen.getByRole("button", { name: "Registered: reports/" }).querySelector("svg.lucide-bookmark")).toBeTruthy();
});

it("shows next-level registered paths as rows and unregistered intermediate folders as navigation", async () => {
  mockReads(pathRow(), [
    child("agent", { description: "Agent checkout", registered: true }),
    child("runs/2026/logs", { description: "Run logs", registered: true }),
    child("runs/2027/logs", { registered: true }),
  ]);

  renderExplorer();

  const agent = (await screen.findByRole("link", { name: "work:agent" })).closest("li")!;
  expect(within(agent).getAllByRole("link")).toHaveLength(1);
  expect(within(agent).getByText("Agent checkout")).toBeTruthy();

  const folder = screen.getByRole("link", { name: "Open folder runs" }).closest("li")!;
  const link = within(folder).getByRole("link", { name: "Open folder runs" });
  expect(link.textContent).toBe("runs/");
  expect(link.getAttribute("href")).toBe("/s/work/runs?view=inside");
  expect(within(folder).getByText("2 registered paths inside")).toBeTruthy();
  expect(within(folder).queryByText(/MiB|KiB|ago/)).toBeNull();
  expect(screen.queryByText("Run logs")).toBeNull();
});

it("lists Browse rows with the registered-path list's columns, sorts, and tag filters", async () => {
  const directory = (bytes: number, count: number) => ({ kind: "directory", coverage: "full", stats: { bytes, allocated_bytes: count * 1024, count, modified_at: null }, observed_at: "2026-08-24T08:00:00Z", current_through: "2026-08-24T08:00:00Z" });
  mockReads(pathRow(), [
    child("big", { registered: true, ...directory(4096, 7), tags: { lifecycle: { value: "durable", inherited_from: null } } }),
    child("small", { registered: true, ...directory(10, 1) }),
    child("runs/2026/logs", { registered: true }),
  ]);

  window.localStorage.setItem("varve.list.showTags", "true");
  const { router } = renderExplorer({ search: { sort: "-size" } });

  const list = await screen.findByRole("list", { name: "Files list" });
  // A measured sort puts folders, which have no facts, after the registered paths.
  expect(within(list).getAllByRole("link").map((link) => link.getAttribute("aria-label"))).toEqual(["work:big", "work:small", "Open folder runs"]);
  expect(screen.getByRole("button", { name: /^Sort by files/ })).toBeTruthy();
  expect(within(list).getAllByRole("listitem")[0].textContent).toContain("7");

  fireEvent.click(screen.getByRole("button", { name: "Sort by on disk, smallest first" }));
  await waitFor(() => expect(router.state.location.search).toMatchObject({ sort: "size", view: "inside" }));

  fireEvent.click(screen.getByRole("button", { name: "Filter to lifecycle: durable" }));
  await waitFor(() => expect(router.state.location.search).toEqual({ q: "lifecycle:durable", view: "paths" }));
});

it("keeps the Bucket's selected inventory when sorting Browse", async () => {
  mockReads(pathRow(), [child("big", { registered: true })]);
  const { router } = renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "archive" }, search: { inventory: "inv_1", sort: "-size" } });

  await screen.findByRole("list", { name: "Files list" });
  fireEvent.click(screen.getByRole("button", { name: "Sort by size, smallest first" }));
  await waitFor(() => expect(router.state.location.search).toMatchObject({ inventory: "inv_1", sort: "size", view: "inside" }));
});

it("opens a Browse row's details from the row, linking to its location and skipping folders when stepping", async () => {
  const user = userEvent.setup();
  mockReads(pathRow(), [
    child("agent", { description: "Agent checkout", registered: true }),
    child("runs/2026/logs", { registered: true }),
    child("tools", { description: "Tooling", registered: true }),
  ]);
  const scrolled: Element[] = [];
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value(this: Element) { scrolled.push(this); } });
  renderExplorer();

  const agent = (await screen.findByRole("link", { name: "work:agent" })).closest("li")!;
  await user.click(within(agent).getByText("Agent checkout"));
  const sheet = await screen.findByRole("dialog");
  expect(within(sheet).getByRole("heading", { name: "agent" })).toBeTruthy();
  expect(within(sheet).getByRole("link", { name: "Open" }).getAttribute("href")).toBe("/s/work/agent?view=inside");

  await user.click(within(sheet).getByRole("button", { name: "Next path" }));
  expect(within(sheet).getByRole("heading", { name: "tools" })).toBeTruthy();
  expect(within(sheet).getByRole("button", { name: "Next path" }).getAttribute("aria-disabled")).toBe("true");
  // The stepped-to row scrolls into view beside the sheet.
  expect(scrolled.at(-1)).toBe(screen.getByRole("button", { hidden: true, name: "Details for work:tools" }));

  await user.keyboard("{Escape}");
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Details for work:tools" })));
  // The location header's own Details still opens the location's inspector.
  await about();
  expect(screen.getByRole("region", { name: "Description" }).textContent).toContain("Project source");
  delete (HTMLElement.prototype as { scrollIntoView?: unknown }).scrollIntoView;
});

/** back goes back one entry in the browser's own history, as its Back button does. */
function back() {
  return new Promise<void>((resolve) => {
    window.addEventListener("popstate", () => resolve(), { once: true });
    window.history.back();
  });
}

it("finds the row again, focused and in view, on Back from the page its card opened", async () => {
  const user = userEvent.setup();
  const rows = [child("agent", { description: "Agent checkout", registered: true }), child("tools", { description: "Tooling", registered: true })];
  mockReads(pathRow(), rows);
  const scrolled: Element[] = [];
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value(this: Element) { scrolled.push(this); } });
  window.history.replaceState(null, "", "/");
  renderExplorer({ history: createBrowserHistory() });
  const listEntry = window.history.state.__TSR_key;

  const tools = (await screen.findByRole("link", { name: "work:tools" })).closest("li")!;
  await user.click(within(tools).getByText("Tooling"));
  await user.click(within(await screen.findByRole("dialog")).getByRole("link", { name: "Open" }));
  await waitFor(() => expect(window.location.pathname).toBe("/s/work/tools"));
  expect(window.history.state["varve.row"]).toBeUndefined();

  // Back mounts the list anew, on its own entry, which notes the row.
  cleanup();
  await back();
  expect(window.history.state).toMatchObject({ __TSR_key: listEntry, "varve.row": "tools" });
  mockReads(pathRow(), rows);
  renderExplorer({ history: createBrowserHistory() });
  const details = await screen.findByRole("button", { name: "Details for work:tools" });
  await waitFor(() => expect(document.activeElement).toBe(details));
  expect(scrolled.at(-1)).toBe(details);
  // The router's own note of the entry stays.
  expect(window.history.state.__TSR_key).toBe(listEntry);
  expect(window.history.state["varve.row"]).toBeUndefined();
  delete (HTMLElement.prototype as { scrollIntoView?: unknown }).scrollIntoView;
  window.history.replaceState(null, "", "/");
});

it("finds the row again on Back where the list stays mounted while the address changes", async () => {
  const user = userEvent.setup();
  mockReads(pathRow(), [child("agent", { description: "Agent checkout", registered: true }), child("tools", { description: "Tooling", registered: true })]);
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: () => undefined });
  window.history.replaceState(null, "", "/");
  renderExplorer({ history: createBrowserHistory() });

  const tools = (await screen.findByRole("link", { name: "work:tools" })).closest("li")!;
  await user.click(within(tools).getByText("Tooling"));
  await user.click(within(await screen.findByRole("dialog")).getByRole("link", { name: "Open" }));
  await waitFor(() => expect(window.location.pathname).toBe("/s/work/tools"));
  // The list stays mounted on the row's page, as Registered paths does from one location to the next.
  if (screen.queryByRole("dialog")) await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  (document.activeElement as HTMLElement | null)?.blur();
  expect(document.activeElement).toBe(document.body);

  await back();
  await waitFor(() => expect(window.location.pathname).toBe("/"));
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Details for work:tools" })));
  expect(window.history.state["varve.row"]).toBeUndefined();
  delete (HTMLElement.prototype as { scrollIntoView?: unknown }).scrollIntoView;
  window.history.replaceState(null, "", "/");
});

it("groups Bucket keys by their next literal component", async () => {
  mockReads(pathRow({ storage_id: bucketID, path: "study/" }), [
    child("study/attempt.s1/", { registered: true, storage_id: bucketID }),
    child("study/noaa/attempt.s1/", { registered: true, storage_id: bucketID }),
  ]);

  renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "archive" }, relativePath: "study/" });

  expect(await screen.findByRole("link", { name: "archive:study/attempt.s1/" })).toBeTruthy();
  expect(screen.getByRole("link", { name: "Open folder study/noaa/" }).getAttribute("href")).toBe("/s/archive/study/noaa/?view=inside");
});
it("treats an empty Bucket component as its own Browse level and copies each row's selector", async () => {
  mockReads(pathRow({ storage_id: bucketID, path: "" }), [
    child("/a/b", { registered: true, storage_id: bucketID }),
    child("top/", { registered: true, storage_id: bucketID }),
  ]);

  renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "archive" }, relativePath: "" });

  expect((await screen.findByRole("link", { name: "Open folder /" })).getAttribute("href")).toContain("/s/archive/");
  expect(screen.queryByRole("link", { name: "archive:/a/b" })).toBeNull();
  expect(screen.getByRole("button", { name: "Copy archive:top/" })).toBeTruthy();
});

it("trims the current parent from next-level paths in the browse view", async () => {
  mockReads(pathRow({ path: "backups" }), [child("backups/logs", { registered: true }), child("backups/2026/logs", { registered: true })]);

  renderExplorer({ relativePath: "backups" });

  expect((await screen.findByRole("link", { name: "work:backups/logs" })).textContent).toBe("logs");
  expect(screen.getByRole("link", { name: "Open folder backups/2026" }).textContent).toBe("2026/");
});
it("names the bucket in the Contents read notice", async () => {
  mockReads(pathRow({ storage_id: bucketID }), [child("object.txt")]);

  renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "archive", provider: "s3", live_listing: true } });

  fireEvent.click(await screen.findByRole("button", { name: "List this folder live" }));
  expect((await screen.findByText(/^read live, /)).getAttribute("title")).toMatch(/^Reads one level of this prefix and saves nothing\. Provider requests may be charged\. Listed /);
});

it("registers exactly one selected Contents row", async () => {
  let registered = false;
  const fetcher = vi.fn(async (input: string | URL | Request) => {
    const url = String(input);
    if (url.includes("/registration/logs")) {
      registered = true;
      return new Response(JSON.stringify({ ...pathRow({ path: "logs", description: null }), changed: true }), { status: 200 });
    }
    if (url.includes("/children")) return new Response(JSON.stringify(children([child("logs", { registered, type: "directory" })])), { status: 200 });
    return new Response(JSON.stringify(pathRow()), { status: 200 });
  });
  stubFetch(fetcher);

  renderExplorer({ search: { view: "contents" } });

  fireEvent.click(await screen.findByRole("button", { name: "Register logs" }));
  await screen.findByText("logs was registered.");
  expect(fetcher.mock.calls.map(([input]) => String(input)).filter((url) => url.includes("/registration/"))).toEqual([`/api/storage/id/${filesystemID}/registration/logs`]);
});

it("refreshes only from the explicit current-path action and renders its receipt", async () => {
  const fetcher = vi.fn(async (input: string | URL | Request) => {
    const url = String(input);
    if (url.endsWith("/refresh")) return new Response(JSON.stringify({ scope: pathRow({ path: "runs", coverage: "truncated" }), updated_prefix_count: 2, unchanged_prefix_count: 1, unchanged_samples: [] }), { status: 200 });
    if (url.includes("/children")) return new Response(JSON.stringify(children()), { status: 200 });
    return new Response(JSON.stringify(pathRow({ path: "runs" })), { status: 200 });
  });
  stubFetch(fetcher);

  renderExplorer({ relativePath: "runs" });

  const button = await screen.findByRole("button", { name: "Refresh" });
  expect(button.getAttribute("title")).toBe("Reads storage live at runs and refreshes the observation of that path and the registered paths under it. It never runs on page load.");
  expect(fetcher.mock.calls.some(([input]) => String(input).endsWith("/refresh"))).toBe(false);
  fireEvent.click(button);
  expect(await screen.findByText(/Registered paths: 2 updated, 1 unchanged\./)).toBeTruthy();
});

it("reads a Bucket path live on Refresh when an inventory is in use, and recalculates at the root", async () => {
  const run = { publishedAt: "2026-11-09T20:00:00Z", currentThrough: "2026-11-09T20:00:00Z" };
  const bodies = stubRefresh("runs/");

  renderExplorer({ kind: "bucket", relativePath: "runs/", resource: { id: bucketID, provider: "s3", slug: "archive" }, run });
  const below = await screen.findByRole("button", { name: "Refresh" });
  expect(below.getAttribute("title")).toBe("Reads storage live at runs/ and refreshes the observation of that path and the registered paths under it. It never runs on page load.");
  // No button has words beside it; its weight is in its tooltip.
  expect(screen.queryByText(/^Lists the whole/)).toBeNull();
  fireEvent.click(below);
  await waitFor(() => expect(bodies).toEqual([{ path: "runs/", coverage_requirement: "allow_truncated", from: "live" }]));

  cleanup();
  const rootBodies = stubRefresh("");
  renderExplorer({ kind: "bucket", relativePath: "", resource: { id: bucketID, provider: "s3", slug: "archive" }, run });
  const root = await screen.findByRole("button", { name: "Refresh" });
  // A root's refresh lists the whole storage anew (`createInventory`), so it names no source.
  expect(root.getAttribute("title")).toBe("Lists the whole bucket again. Provider requests may be charged. It never runs on page load.");
  // The weight of a root's Refresh is in its tooltip, not in words beside it.
  expect(within(root.parentElement!).queryByText("Lists the whole bucket again. Provider requests may be charged.")).toBeNull();
  fireEvent.click(root);
  await waitFor(() => expect(rootBodies).toEqual([{}]));
});

it("says a root's refresh started a listing of the whole storage with its inventory", async () => {
  const run = { publishedAt: "2026-11-09T20:00:00Z", currentThrough: "2026-11-09T20:00:00Z" };
  stubRefresh("");
  const served = globalThis.fetch;
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => String(input) === `/api/v1/storage/${bucketID}/inventories` && init?.method === "POST"
    ? Response.json({ inventory: archiveInUse, created: true }, { status: 201 })
    : served(input, init)));

  renderExplorer({ kind: "bucket", relativePath: "", resource: { id: bucketID, provider: "s3", slug: "archive" }, run });
  fireEvent.click(await screen.findByRole("button", { name: "Refresh" }));

  expect(await screen.findByText(/^Refreshed from a new inventory\. Contents and Overview totals now use this inventory, and eligible registered paths were refreshed from it\.$/)).toBeTruthy();
  expect(screen.queryByText(/Registered paths:/)).toBeNull();
});

it("refreshes a listable Bucket path from its inventory when its live listing is off", async () => {
  const run = { publishedAt: "2026-11-09T20:00:00Z", currentThrough: "2026-11-09T20:00:00Z" };
  stubRefresh("runs/");
  const wire = vi.fn(globalThis.fetch);
  vi.stubGlobal("fetch", wire);

  renderExplorer({ kind: "bucket", relativePath: "runs/", resource: { id: bucketID, live_listing: false, provider: "s3", slug: "archive" }, run });
  const below = await screen.findByRole("button", { name: "Refresh" });
  expect(below.getAttribute("title")).toMatch(/^Reads the inventory in use, not the bucket, for this path and the registered paths under it\. /);
  fireEvent.click(below);
  const refreshes = () => wire.mock.calls.filter(([input]) => String(input).includes("/path/refresh")).map(([input, init]) => [String(input), init?.body]);
  await waitFor(() => expect(refreshes()).toEqual([[`/api/v1/storage/${bucketID}/path/refresh?path=runs%2F`, JSON.stringify({ source: "inventory" })]]));
});

it("reads the inventory on Refresh below the root where the server does not read the storage live, whatever the storage allows", async () => {
  const run = { publishedAt: "2026-11-09T20:00:00Z", currentThrough: "2026-11-09T20:00:00Z" };
  stubRefresh("runs/");

  renderExplorer({ kind: "bucket", relativePath: "runs/", resource: { id: bucketID, live_listing: true, liveSupported: false, provider: "s3", slug: "archive" }, run });
  const below = await screen.findByRole("button", { name: "Refresh" });
  expect(below.getAttribute("title")).toMatch(/^Reads the inventory in use, not the bucket, for this path and the registered paths under it\. /);
  expect(screen.queryByRole("button", { name: "List this folder live" })).toBeNull();

  // With no inventory in use there is nothing it can read there, so there is no Refresh.
  cleanup();
  renderExplorer({ kind: "bucket", relativePath: "runs/", resource: { id: bucketID, live_listing: true, liveSupported: false, provider: "s3", slug: "archive" } });
  await screen.findByTestId("scope-strip");
  expect(screen.queryByRole("button", { name: "Refresh" })).toBeNull();
});

it("reads a Filesystem path live on Refresh when an inventory is in use, and lists the whole disk at the root", async () => {
  const run = { publishedAt: "2026-11-09T20:00:00Z", currentThrough: "2026-11-09T20:00:00Z" };
  const bodies = stubRefresh("runs");

  renderExplorer({ relativePath: "runs", run });
  const below = await screen.findByRole("button", { name: "Refresh" });
  expect(below.getAttribute("title")).toBe("Reads storage live at runs and refreshes the observation of that path and the registered paths under it. It never runs on page load.");
  // Below the root the header's line says, of a path not refreshed yet, what Refresh will read.
  expect(screen.getByLabelText("Path facts").textContent).toBe("Not refreshed yet. Refresh reads this path live.");
  fireEvent.click(below);
  await waitFor(() => expect(bodies).toEqual([{ path: "runs", coverage_requirement: "allow_truncated", from: "live" }]));

  cleanup();
  const rootBodies = stubRefresh("");
  renderExplorer({ relativePath: "", run });
  const root = await screen.findByRole("button", { name: "Refresh" });
  expect(root.getAttribute("title")).toBe("Lists the whole disk again. It never runs on page load.");
  expect(within(root.parentElement!).queryByText("Lists the whole disk again.")).toBeNull();
  // A root with an inventory in use was listed: the stated exception to "Not refreshed yet".
  expect(screen.getByLabelText("Path facts").textContent).toMatch(/^Listed .+ ago · no total yet · See sizes in Overview$/);
  fireEvent.click(root);
  await waitFor(() => expect(rootBodies).toEqual([{}]));
});

it("says at a Bucket's root with a newer inventory in use that Refresh lists the whole bucket again", async () => {
  const run = { publishedAt: "2026-11-09T20:00:00Z", currentThrough: "2026-11-09T20:00:00Z" };
  mockReads(pathRow({ storage_id: bucketID, kind: "prefix", coverage: "full", observed_at: "2026-11-01T00:00:00Z", current_through: "2026-11-01T00:00:00Z", observation_source: "live", stats: { bytes: 1024, count: 2, modified_at: null } }));

  renderExplorer({ kind: "bucket", relativePath: "", resource: { id: bucketID, inventory_id: "inv_d6jd41gfctc5g3p2m7k0", provider: "s3", slug: "archive" }, run });

  expect(await screen.findByRole("button", { name: "Refresh" })).toBeTruthy();
  const newer = screen.getByText(/A newer inventory is in use/).textContent;
  expect(newer).toMatch(/\. Refresh lists the whole bucket again\.$/);
  expect(newer).not.toMatch(/reads/);
});

it.each([
  [true, "Refreshed from a new inventory. Contents and Overview totals now use this inventory, and eligible registered paths were refreshed from it."],
  [false, "This inventory is not currently in use."],
])("follows a Filesystem root refresh until the inventory settles (in use: %s)", async (inUse, receipt) => {
  const inventoryID = archiveInUse.id;
  const pending = { ...archiveInUse, storage_id: filesystemID, status: "pending", in_use: false, result: null };
  const refreshed = { ...archiveInUse, storage_id: filesystemID, in_use: inUse };
  const requests: [string, RequestInit | undefined][] = [];
  const served = v1Wire(async (input) => Response.json(String(input).includes("/children") ? children() : pathRow()));
  vi.stubGlobal("fetch", async (input: string, init?: RequestInit) => {
    requests.push([input, init]);
    if (input === `/api/v1/storage/${filesystemID}/inventories` && init?.method === "POST") return Response.json({ inventory: pending, created: true }, { status: 201 });
    if (input === `/api/v1/inventories/${inventoryID}`) return Response.json(refreshed);
    return served(input, init);
  });

  renderExplorer();
  const root = await screen.findByRole("button", { name: "Refresh" });
  expect(requests.filter(([, init]) => init?.method === "POST")).toEqual([]);
  fireEvent.click(root);
  expect(await screen.findByText(/Inventory started. Inventory figures update/)).toBeTruthy();
  expect(await screen.findByText(receipt, {}, { timeout: 3000 })).toBeTruthy();
  expect(requests.filter(([, init]) => init?.method === "POST").map(([url, init]) => [url, init?.body])).toEqual([
    [`/api/v1/storage/${filesystemID}/inventories`, "{}"],
  ]);
});

it("measures only the registered Filesystem path below the root", async () => {
  const bodies = stubRefresh("runs");
  renderExplorer({ relativePath: "runs", resource: { id: filesystemID, slug: "work", locator: "file:///srv/work" } });
  const below = await screen.findByRole("button", { name: "Refresh" });
  fireEvent.click(below);
  await waitFor(() => expect(bodies).toEqual([{ path: "runs", coverage_requirement: "allow_truncated" }]));
  expect(await screen.findByText(/Registered paths: 1 updated, 0 unchanged\./)).toBeTruthy();
});

it("offers a Filesystem on another machine Refresh from its inventory only, and none without one", async () => {
  const run = { publishedAt: "2026-11-09T20:00:00Z", currentThrough: "2026-11-09T20:00:00Z" };
  const resource = { id: filesystemID, machine: "workstation", slug: "work" };
  const bodies = stubRefresh("runs");

  renderExplorer({ relativePath: "runs", resource, run });
  const below = await screen.findByRole("button", { name: "Refresh" });
  expect(below.getAttribute("title")).toBe("Reads the inventory in use, not the disk, for this path and the registered paths under it. This Filesystem is on workstation, so it cannot be read from here. Run varve refresh or varve inventory create on that machine to read it there.");
  expect(screen.getByText("Not refreshed yet. Refresh reads the inventory in use.")).toBeTruthy();
  // The machine is named where About says where the path is stored.
  expect(factValue("Storage")).toBe("work · Filesystem on workstation");
  fireEvent.click(below);
  await waitFor(() => expect(bodies).toEqual([{ path: "runs", coverage_requirement: "allow_truncated", from: "inventory" }]));

  cleanup();
  stubRefresh("runs");
  renderExplorer({ relativePath: "runs", resource });
  expect(await aboutFacts()).toEqual(["Registered: 24 Aug 2026, 07:00 UTC"]);
  expect(screen.getByLabelText("Path facts").textContent).toBe("Not refreshed yet.");
  expect(factValue("Storage")).toBe("work · Filesystem on workstation");
  expect(screen.queryByRole("button", { name: "Refresh" })).toBeNull();
});

it("refreshes an Azure container as any Bucket: its root by a new listing, below it from the inventory while live listing is off", async () => {
  const run = { publishedAt: "2026-11-09T20:00:00Z", currentThrough: "2026-11-09T20:00:00Z" };
  const resource = { id: bucketID, provider: "azblob" as const, slug: "photos", storage_account: "mediastore", live_listing: false };
  stubRefresh("");

  renderExplorer({ kind: "bucket", relativePath: "", resource });
  const root = await screen.findByRole("button", { name: "Refresh" });
  expect(root.getAttribute("title")).toMatch(/^Lists the whole container again\. Provider requests may be charged\./);

  cleanup();
  const bodies = stubRefresh("runs/");
  renderExplorer({ kind: "bucket", relativePath: "runs/", resource, run });
  const below = await screen.findByRole("button", { name: "Refresh" });
  expect(below.getAttribute("title")).toMatch(/^Reads the inventory in use, not the container, for this path and the registered paths under it\. /);
  fireEvent.click(below);
  await waitFor(() => expect(bodies).toEqual([{ path: "runs/", coverage_requirement: "allow_truncated", from: "inventory" }]));
});

it("shows the server's reason when the inventory in use cannot feed a refresh", async () => {
  const run = { publishedAt: "2026-11-09T20:00:00Z", currentThrough: "2026-11-09T20:00:00Z" };
  const reason = "coverage.unreadable: 12 entries could not be read";
  const refusal = { error: { code: "INVALID_REQUEST", message: `attached Swath inventory cannot feed a refresh: ${reason}; it is browsed only`, details: { reasons: [reason] } } };
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = String(input);
    if (url.endsWith("/refresh")) return new Response(JSON.stringify(refusal), { status: 400 });
    if (url.includes("/children")) return new Response(JSON.stringify(children()), { status: 200 });
    return new Response(JSON.stringify(pathRow({ path: "runs" })), { status: 200 });
  }));

  renderExplorer({ relativePath: "runs", resource: { id: filesystemID, machine: "workstation", slug: "work" }, run });
  const button = await screen.findByRole("button", { name: "Refresh" });
  expect(button.getAttribute("title")).not.toMatch(/Recalculates/);
  fireEvent.click(button);

  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toBe(`Refresh failed: ${refusal.error.message}`);
  expect(alert.querySelector("[data-code]")?.getAttribute("data-code")).toBe("INVALID_REQUEST");
  // The reason sits directly under the title row that holds the button, before the description.
  expect(button.closest(".location-title-row")?.nextElementSibling).toBe(alert);
  expect(screen.queryByText(/Registered paths:/)).toBeNull();
});

it("reads a Bucket path with a dot segment by its literal key and removes unsupported actions", async () => {
  const fetcher = vi.fn(v1Wire(async () => new Response(JSON.stringify(children()), { status: 200 })));
  vi.stubGlobal("fetch", fetcher);

  renderExplorer({ writes: false, kind: "bucket", resource: { id: "bk_00000000000000000000", slug: "archive" }, relativePath: "a/../b/" });

  await waitFor(() => expect(fetcher.mock.calls.map(([input]) => String(input))).toContain("/api/v1/storage/bk_00000000000000000000/path?path=a%2F..%2Fb%2F&include_automatic=true"));
  expect(screen.queryByText(/cannot safely address this bucket path/)).toBeNull();
  expect(screen.queryByRole("button", { name: "Refresh" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Register this path" })).toBeNull();
});

it("opens each editor from its section's Edit, where a row loads that item", async () => {
  const user = userEvent.setup();
  mockReads(pathRow({
    attributes: { owner: "team" },
    tags: { project: { value: "search", inherited_from: "team" }, stage: { value: "raw", inherited_from: null } },
  }));

  renderExplorer();

  const aside = await about();
  // At rest a tag is a link to the paths with its value, not a control that edits it.
  expect(within(aside).queryByRole("button", { name: /tag project$/ })).toBeNull();
  await user.click(within(aside).getByRole("button", { name: "Edit tags" }));
  const tags = within(aside).getByRole("region", { name: /^Tags/ });
  // The editor opens on an empty form; a row loads its tag, an inherited one as an override.
  expect((within(tags).getByLabelText("Key") as HTMLInputElement).value).toBe("");
  await user.click(within(tags).getByRole("button", { name: "Override tag project" }));
  expect((within(tags).getByLabelText("Key") as HTMLInputElement).value).toBe("project");
  expect((within(tags).getByLabelText("Value") as HTMLInputElement).value).toBe("");
  await user.click(within(tags).getByRole("button", { name: "Cancel tag edit" }));
  await waitFor(() => expect(document.activeElement).toBe(within(tags).getByRole("button", { name: "Edit tags" })));

  await user.click(within(aside).getByRole("button", { name: "Edit attributes" }));
  await user.click(within(aside).getByRole("button", { name: "Edit attribute owner" }));
  const attributes = within(aside).getByRole("region", { name: /^Attributes/ });
  expect((within(attributes).getByLabelText("Key") as HTMLInputElement).value).toBe("owner");
  expect((within(attributes).getByLabelText("Value") as HTMLInputElement).value).toBe("team");
});

it("offers × remove only for a tag set on this path", async () => {
  const user = userEvent.setup();
  const tags = { project: { value: "search", inherited_from: "team" }, stage: { value: "raw", inherited_from: null } };
  const fetcher = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = String(input);
    if (url.includes("/tags") && init?.method === "DELETE") return new Response(JSON.stringify({ ...pathRow({ tags: { project: tags.project } }), changed: true }), { status: 200 });
    if (url.includes("/children")) return new Response(JSON.stringify(children()), { status: 200 });
    return new Response(JSON.stringify(pathRow({ tags })), { status: 200 });
  });
  stubFetch(fetcher);

  renderExplorer();

  await user.click(await screen.findByRole("button", { name: "Edit tags" }));
  expect(screen.queryByRole("button", { name: "Remove tag project" })).toBeNull();
  await user.click(screen.getByRole("button", { name: "Edit tag stage" }));
  await user.click(screen.getByRole("button", { name: "Remove tag stage" }));
  await waitFor(() => expect(fetcher.mock.calls.some(([request, init]) => String(request).includes("/tags") && init?.method === "DELETE")).toBe(true));
  await waitFor(() => expect((within(screen.getByRole("region", { name: /^Tags/ })).getByLabelText("Key") as HTMLInputElement).value).toBe(""));
});

it("opens a folder and a registered file in Browse, and leaves an unregistered file unlinked", async () => {
  mockReads(pathRow(), [
    child("reports", { type: "directory", navigable: true }),
    child("notes.md", { navigable: false, registered: true }),
    child("errors.jsonl", { navigable: false }),
  ]);
  renderExplorer({ search: { view: "contents" } });

  await screen.findByRole("row", { name: /errors\.jsonl/ });
  expect(screen.getByRole("link", { name: "Open path reports" }).getAttribute("href")).toBe("/s/work/reports?view=inside");
  expect(screen.getByRole("link", { name: "Open path notes.md" }).getAttribute("href")).toBe("/s/work/notes.md?view=inside");
  expect(screen.queryByRole("link", { name: "Open path errors.jsonl" })).toBeNull();
  expect(screen.getByText("errors.jsonl")).toBeTruthy();
});

it.each(["tags", "attributes"] as const)("keeps the %s editor open until its pending save finishes", async (field) => {
  const user = userEvent.setup();
  let finishSave!: (response: Response) => void;
  const saveResponse = new Promise<Response>((resolve) => { finishSave = resolve; });
  const current = pathRow({ attributes: { owner: "platform" } });
  const fetcher = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    if (init?.method === "PATCH") return saveResponse;
    return new Response(JSON.stringify(String(input).includes("/children") ? children() : current), { status: 200 });
  });
  stubFetch(fetcher);
  renderExplorer();

  await screen.findByRole("heading", { name: "work" });
  const host = await about();
  const add = field === "tags" ? "Edit tags" : "Edit attributes";
  await user.click(within(host).getByRole("button", { name: add }));
  const key = screen.getByLabelText("Key");
  await user.type(key, "ready");
  await user.type(screen.getByLabelText("Value"), "yes");
  const singular = field === "tags" ? "tag" : "attribute";
  await user.click(screen.getByRole("button", { name: `Save ${singular}` }));
  await waitFor(() => expect(fetcher.mock.calls.filter(([, init]) => init?.method === "PATCH")).toHaveLength(1));

  const cancel = screen.getByRole("button", { name: `Cancel ${singular} edit` });
  expect((cancel as HTMLButtonElement).disabled).toBe(true);
  await user.click(cancel);
  fireEvent.keyDown(screen.getByLabelText("Key"), { key: "Escape" });
  expect(screen.getByLabelText("Key")).toBe(key);
  expect((screen.getByRole("button", { name: `Save ${singular}` }) as HTMLButtonElement).disabled).toBe(true);

  finishSave(new Response(JSON.stringify({ ...current, changed: true }), { status: 200 }));
  await waitFor(() => expect((cancel as HTMLButtonElement).disabled).toBe(false));
  await user.click(cancel);
  await user.click(within(host).getByRole("button", { name: add }));
  expect((screen.getByLabelText("Key") as HTMLInputElement).value).toBe("");
  expect(fetcher.mock.calls.filter(([, init]) => init?.method === "PATCH")).toHaveLength(1);
});

async function renderChangingMetadataPath() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  for (const path of ["", "next"]) queryClient.setQueryData(pathRecordQuery(filesystemID, path).queryKey, pathRow({ path, attributes: { owner: "platform" } }) as unknown as PathRow);

  answerRecord(queryClient);
  function Explorer() {
    const [path, setPath] = useState("");
    return <>
      <button onClick={() => setPath("next")}>Next path</button>
      <button onClick={() => setPath("")}>First path</button>
      <LocationDetails kind="filesystem" relativePath={path} resource={{ id: filesystemID, slug: "work" }} />
      <ExplorerAbout kind="filesystem" relativePath={path} resource={{ id: filesystemID, slug: "work" }} />
    </>;
  }

  const router = createRouter({ routeTree: createRootRoute({ component: Explorer }), history: createMemoryHistory({ initialEntries: ["/"] }) });
  const rendered = render(<QueryClientProvider client={queryClient}><RouterProvider router={router} /></QueryClientProvider>);
  await screen.findByRole("button", { name: "Next path" });
  return { ...rendered, queryClient };
}

it("closes the tags editor on path navigation without stealing focus", async () => {
  const user = userEvent.setup();
  await renderChangingMetadataPath();
  await user.click(await screen.findByRole("button", { name: "Edit tags" }));
  await user.type(screen.getByLabelText("Key"), "unfinished");

  const next = screen.getByRole("button", { name: "Next path" });
  await user.click(next);

  expect(screen.getByRole("heading", { name: "next" })).toBeTruthy();
  expect(screen.queryByLabelText("Key")).toBeNull();
  expect(document.activeElement).toBe(next);
});

it("does not let a previous path's description save close or focus the next path's editor", async () => {
  const user = userEvent.setup();
  let finishSave!: (response: Response) => void;
  const saveResponse = new Promise<Response>((resolve) => { finishSave = resolve; });
  let firstReads = 0;
  stubFetch(vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    if (init?.method === "PUT") return saveResponse;
    const next = String(input).endsWith("/next");
    if (!next) firstReads += 1;
    return new Response(JSON.stringify(pathRow({ path: next ? "next" : "" })), { status: 200 });
  }));
  await renderChangingMetadataPath();

  await user.click(screen.getByRole("button", { name: "Edit description" }));
  await user.clear(screen.getByRole("textbox", { name: "Description" }));
  await user.type(screen.getByRole("textbox", { name: "Description" }), "Saved on the first path");
  await user.click(screen.getByRole("button", { name: "Save description" }));
  await user.click(screen.getByRole("button", { name: "Next path" }));
  await user.click(screen.getByRole("button", { name: "Edit description" }));
  const nextDraft = screen.getByRole("textbox", { name: "Description" });
  await user.clear(nextDraft);
  await user.type(nextDraft, "Unfinished on the next path");

  const readsBefore = firstReads;
  finishSave(new Response(JSON.stringify({ ...pathRow({ description: "Saved on the first path" }), changed: true }), { status: 200 }));
  // The save marks the first path's read stale; the root, which the storage's settings are read
  // from, is read again at once.
  await waitFor(() => expect(firstReads).toBeGreaterThan(readsBefore));
  expect(screen.getByRole("textbox", { name: "Description" })).toBe(nextDraft);
  expect((nextDraft as HTMLTextAreaElement).value).toBe("Unfinished on the next path");
  expect(document.activeElement).toBe(nextDraft);
});

it.each(["tags", "attributes", "description"] as const)("keeps a pending %s save protected when returning to its path", async (field) => {
  const user = userEvent.setup();
  let finishSave!: (response: Response) => void;
  const saveResponse = new Promise<Response>((resolve) => { finishSave = resolve; });
  const fetcher = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    if (init?.method === "PATCH" || init?.method === "PUT") return saveResponse;
    return new Response(JSON.stringify(pathRow({ path: String(input).endsWith("/next") ? "next" : "", attributes: { owner: "platform" } })), { status: 200 });
  });
  stubFetch(fetcher);
  await renderChangingMetadataPath();
  const opener = field === "tags" ? "Edit tags" : field === "attributes" ? "Edit attributes" : "Edit description";
  await user.click(await screen.findByRole("button", { name: opener }));
  if (field === "description") {
    await user.type(screen.getByRole("textbox", { name: "Description" }), " updated");
  } else {
    await user.type(screen.getByLabelText("Key"), "ready");
    await user.type(screen.getByLabelText("Value"), "yes");
  }
  const singular = field === "tags" ? "tag" : field === "attributes" ? "attribute" : "description";
  await user.click(screen.getByRole("button", { name: `Save ${singular}` }));
  await user.click(screen.getByRole("button", { name: "Next path" }));
  await user.click(screen.getByRole("button", { name: "First path" }));

  expect((screen.getByRole("button", { name: opener }) as HTMLButtonElement).disabled).toBe(true);
  finishSave(new Response(JSON.stringify({ ...pathRow({ attributes: { owner: "platform" } }), changed: true }), { status: 200 }));
  await waitFor(() => expect((screen.getByRole("button", { name: opener }) as HTMLButtonElement).disabled).toBe(false));
  expect(fetcher.mock.calls.filter(([, init]) => init?.method === "PATCH" || init?.method === "PUT")).toHaveLength(1);
});

it("retains a failed description draft, restores focus, and cancels cleanly before reopening", async () => {
  const user = userEvent.setup();
  stubFetch(vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    if (init?.method === "PUT") return new Response(JSON.stringify({ error: { code: "internal", message: "save failed" } }), { status: 500 });
    return new Response(JSON.stringify(String(input).includes("/children") ? children() : pathRow()), { status: 200 });
  }));
  renderExplorer();

  const edit = await screen.findByRole("button", { name: "Edit description" });
  // The description reads as text, titled; its Edit is the pencil the other sections use.
  const description = screen.getByRole("region", { name: "Description" });
  expect(within(description).getByText("Project source").closest("button")).toBeNull();
  expect(description.contains(edit)).toBe(true);
  await user.click(edit);
  const draft = screen.getByRole("textbox", { name: "Description" });
  await user.clear(draft);
  await user.type(draft, "Unsaved purpose");
  await user.click(screen.getByRole("button", { name: "Save description" }));
  await screen.findByText("Save failed");
  expect((draft as HTMLTextAreaElement).value).toBe("Unsaved purpose");
  await waitFor(() => expect(document.activeElement).toBe(draft));

  await user.keyboard("{Escape}");
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Edit description" })));
  await user.click(screen.getByRole("button", { name: "Edit description" }));
  expect((screen.getByRole("textbox", { name: "Description" }) as HTMLTextAreaElement).value).toBe("Project source");
});

it("returns focus to + Add tag once the editor removed the last tag", async () => {
  const user = userEvent.setup();
  let tags: Record<string, { value: string; inherited_from: null }> = { stage: { value: "raw", inherited_from: null } };
  stubFetch(vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    if (init?.method === "DELETE") {
      tags = {};
      return new Response(JSON.stringify({ ...pathRow({ tags }), changed: true }), { status: 200 });
    }
    return new Response(JSON.stringify(String(input).includes("/children") ? children() : pathRow({ tags })), { status: 200 });
  }));
  renderExplorer();

  await user.click(await screen.findByRole("button", { name: "Edit tags" }));
  await user.click(screen.getByRole("button", { name: "Remove tag stage" }));
  await waitFor(() => expect(screen.queryByRole("button", { name: "Remove tag stage" })).toBeNull());
  await user.click(screen.getByRole("button", { name: "Cancel tag edit" }));

  expect(screen.queryByRole("button", { name: "Edit tags" })).toBeNull();
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "+ Add tag" })));
});

it("shows the record alone with no run, and lists storage only from the explicit control", async () => {
  const requests: URL[] = [];
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (!url.pathname.includes("/children")) return new Response(JSON.stringify(pathRow()), { status: 200 });
    requests.push(url);
    return new Response(JSON.stringify(children([child("reports", { registered: true })])), { status: 200 });
  }));

  renderExplorer();

  expect(await screen.findByText("Showing registered paths and connecting folders")).toBeTruthy();
  const list = screen.getByRole("button", { name: "List this folder live" });
  expect(list.getAttribute("href")).toBeNull();
  expect(list.getAttribute("title")).toBe("Reads one level of this folder and saves nothing.");
  // Nothing but the record's registered level was read.
  expect(requests.map((url) => url.searchParams.get("view"))).toEqual(["registered"]);
});

it("keeps live listing unavailable when the storage setting is off", async () => {
  const requests = mockContentsPages({ "": children([child("reports")]) });
  renderExplorer({ resource: { id: filesystemID, live_listing: false, slug: "work" }, search: { source: "live", view: "contents" } });
  await screen.findByRole("table", { name: "Files" });
  expect(screen.queryByRole("button", { name: "List this folder live" })).toBeNull();
  expect(requests.map((url) => url.searchParams.get("source"))).toEqual(["inventory"]);
});

it("offers no live listing for a Filesystem on another machine and says why", async () => {
  mockReads(pathRow(), [child("reports", { registered: true })]);

  renderExplorer({ resource: { id: filesystemID, machine: "workstation", slug: "work" } });

  expect(await screen.findByText(/this Filesystem is on workstation, so it cannot be listed from here/)).toBeTruthy();
  expect(screen.queryByRole("button", { name: "List this folder live" })).toBeNull();
});

it("asks no count of the registered paths under a registered folder: no row has a request of its own", async () => {
  const listing = { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", source: "inventory" };
  const asked: unknown[] = [];
  stubFetch(vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = new URL(String(input), "http://varve.test");
    if (url.pathname.endsWith("/paths/query")) {
      const body = JSON.parse(String(init?.body)) as { filter: unknown };
      asked.push(body.filter);
      return Response.json({ items: [], total: 4, next_cursor: null });
    }
    if (!url.pathname.includes("/children")) return new Response(JSON.stringify(pathRow()), { status: 200 });
    if (url.searchParams.get("view") === "registered") return new Response(JSON.stringify(children([child("reports", { registered: true })])), { status: 200 });
    return new Response(JSON.stringify({ ...children([child("reports", { navigable: true, registered: true, type: "directory" }), child("notes.txt", { registered: true, type: "file" })]), listing }), { status: 200 });
  }));

  renderExplorer({ search: { view: "contents" } });

  const reports = await screen.findByRole("row", { name: /reports/ });
  expect(within(reports).queryByRole("link", { name: /registered$/ })).toBeNull();
  expect(asked).toEqual([]);
});

it("keeps registered paths the listing did not return as Record only rows once the level is loaded", async () => {
  const listing = { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", source: "inventory" };
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (!url.pathname.includes("/children")) return new Response(JSON.stringify(pathRow()), { status: 200 });
    if (url.searchParams.get("view") === "registered") {
      return new Response(JSON.stringify(children([child("reports", { registered: true }), child("gone", { registered: true }), child("deep/inside/run", { registered: true })])), { status: 200 });
    }
    return new Response(JSON.stringify({ ...children([child("reports", { navigable: true, registered: true, type: "directory" })]), listing }), { status: 200 });
  }));

  renderExplorer({ search: { view: "contents" } });

  const gone = await screen.findByRole("row", { name: /gone/ });
  expect(within(gone).getByText("Record only")).toBeTruthy();
  expect(within(gone).getByRole("link", { name: "Open path gone" }).getAttribute("href")).toBe("/s/work/gone?view=inside");
  expect(within(gone).getByRole("button", { name: "Registered: gone" }).querySelector("svg.lucide-bookmark")).toBeTruthy();
  // A folder that only leads to a registered path is kept too, with no bookmark of its own.
  const deep = screen.getByRole("row", { name: /deep/ });
  expect(within(deep).getByRole("link", { name: "1 registered" }).getAttribute("href")).toBe("/s/work/deep?view=paths");
  expect(within(deep).queryByRole("button", { name: /^Details for/ })).toBeNull();
  // A listed registered path is not repeated.
  expect(screen.getAllByRole("row", { name: /reports/ })).toHaveLength(1);
  expect(within(screen.getByRole("row", { name: /reports/ })).queryByText("Record only")).toBeNull();
});

it("claims nothing about unlisted registered paths while more of the level remains to load", async () => {
  const listing = { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", source: "inventory" };
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (!url.pathname.includes("/children")) return new Response(JSON.stringify(pathRow()), { status: 200 });
    if (url.searchParams.get("view") === "registered") return new Response(JSON.stringify(children([child("zeta", { registered: true })])), { status: 200 });
    return new Response(JSON.stringify({ items: [child("alpha")], total: null, next_cursor: "page-2", listing }), { status: 200 });
  }));

  renderExplorer({ search: { view: "contents" } });

  await screen.findByRole("row", { name: /alpha/ });
  expect(screen.queryByText("Record only")).toBeNull();
  expect(screen.getByRole("button", { name: "Load more" })).toBeTruthy();
});

it("opens a listed row in the inspector from a click on the row", async () => {
  const listing = { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", source: "inventory" };
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (url.pathname.includes("/children")) {
      if (url.searchParams.get("view") === "registered") return new Response(JSON.stringify(children()), { status: 200 });
      return new Response(JSON.stringify({ ...children([child("raw.csv", { listing_exact: { bytes: 2048, modified_at: "2026-09-01T00:00:00Z" } })]), listing }), { status: 200 });
    }
    // The inspector reads the exact path; an unregistered one answers PATH_NOT_REGISTERED.
    if (url.pathname.includes("/prefixes/raw.csv")) return new Response(JSON.stringify({ error: { code: "PATH_NOT_REGISTERED", message: "not registered" } }), { status: 404 });
    return new Response(JSON.stringify(pathRow()), { status: 200 });
  }));
  const user = userEvent.setup();

  renderExplorer({ search: { view: "contents" } });

  const row = await screen.findByRole("row", { name: /raw\.csv/ });
  // A click on a fact cell, not on the name or a button, opens the row.
  await user.click(within(row).getAllByRole("cell")[1]);
  const sheet = await screen.findByRole("dialog");
  expect(within(sheet).getByText("This path is not registered")).toBeTruthy();
  expect(within(sheet).getByRole("button", { name: "Register this path" })).toBeTruthy();
  expect(within(within(sheet).getByLabelText("Listed facts")).getByText("Apparent size")).toBeTruthy();
  expect(row.hasAttribute("data-selected")).toBe(true);
});

/** findBelowLine finds the line that names the Filesystems a folder's tags do not reach. */
/** findBelowLine opens the header's tag entry form, the only time the note shows, and finds the note. */
async function findBelowLine() {
  await screen.findByRole("heading", { level: 1 });
  await userEvent.click(await screen.findByRole("button", { name: "Edit tags" }));
  return screen.findByText(/^This tag won't apply/);
}

/**
 * serveNested answers the Filesystem list, the read of the folder in another Filesystem with
 * folderTags, and the root's own row, and records every write.
 */
function serveNested(filesystems: Record<string, unknown>[], current: Record<string, unknown>, folderTags: Record<string, unknown>, registered: Record<string, unknown>[] = []) {
  const writes: Array<{ body: unknown; method: string; url: string }> = [];
  const reads: string[] = [];
  stubFetch(vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = String(input);
    const method = init?.method ?? "GET";
    if (method !== "GET") {
      writes.push({ body: JSON.parse(String(init?.body)), method, url });
      const tags = { ...(current.tags as Record<string, unknown>), ...Object.fromEntries(Object.entries((JSON.parse(String(init?.body)) as { tags: Record<string, string> }).tags).map(([key, value]) => [key, { value, inherited_from: null }])) };
      return Response.json({ ...current, changed: true, tags });
    }
    reads.push(url);
    if (url.startsWith("/api/filesystems")) return Response.json({ items: filesystems, total: filesystems.length, next_cursor: null });
    if (url.includes("/children")) return Response.json(children(registered));
    const folder = /^\/api\/storage\/id\/([^/]+)\/prefixes\/(.+)$/.exec(url);
    if (folder && folder[1] !== current.storage_id) return Response.json(pathRow({ storage_id: folder[1], path: decodeURIComponent(folder[2]), tags: folderTags }));
    return Response.json(current);
  }));

  return { reads, writes };
}


it("says under a folder's tags which Filesystems below it they do not reach, each linked", async () => {
  serveNested(boundaryFilesystems, pathRow({ path: "people" }), {});

  renderExplorer({ relativePath: "people", resource: rootOfDevbox });

  // At rest the folder says nothing about it; the note appears only while a tag is being written.
  await screen.findByRole("heading", { name: "people" });
  expect(screen.queryByText(/^This tag won't apply/)).toBeNull();
  const line = await findBelowLine();
  expect(line.textContent).toBe("This tag won't apply to the filesystem at /people/alice.");
  // The line is read as the words it shows.
  expect(line.hasAttribute("aria-label")).toBe(false);
  expect(within(line).getByRole("link", { name: "/people/alice" }).getAttribute("href")).toBe("/s/devbox/people/alice");

  cleanup();
  serveNested(boundaryFilesystems, pathRow({ path: "etc" }), {});
  renderExplorer({ relativePath: "etc", resource: rootOfDevbox });
  await screen.findByRole("heading", { name: "etc" });
  await userEvent.click(await screen.findByRole("button", { name: "Edit tags" }));
  expect(screen.queryByText(/^This tag won't apply/)).toBeNull();
});

it("names a Filesystem whose path is not UTF-8 by its ID, and counts what it does not name", async () => {
  const many = [
    ...boundaryFilesystems,
    placed("fs_00000000000000000050", "/people/%FF", null),
    ...[1, 2, 3, 4, 5].map((index) => placed(`fs_0000000000000000006${index}`, `/people/n${index}`, null)),
  ];
  serveNested(many, pathRow({ path: "people" }), {});

  renderExplorer({ relativePath: "people", resource: { ...rootOfDevbox, filesystems: many } });

  const line = await findBelowLine();
  expect(within(line).getByRole("link", { name: "fs_00000000000000000050" }).getAttribute("href")).toBe("/s/fs_00000000000000000050");
  expect(line.textContent).not.toContain("�");
  // Two are named, then the rest are counted.
  expect(within(line).getAllByRole("link")).toHaveLength(3);
  expect(within(line).getByRole("link", { name: "5 more" }).getAttribute("href")).toBe("/s/devbox");
});

it("says it under the inspector's tag editor for the folder the inspector edits", async () => {
  const user = userEvent.setup();
  const { reads } = serveNested(boundaryFilesystems, pathRow({ path: "etc" }), {}, [child("people", { registered: true, type: "directory" }), child("etc", { registered: true, type: "directory" })]);

  renderExplorer({ relativePath: "", resource: rootOfDevbox });

  await user.click(await screen.findByRole("button", { name: /^Details for devbox:\/people/ }));
  const sheet = await screen.findByRole("dialog");
  expect(within(sheet).queryByText(/^This tag won't apply/)).toBeNull();
  // In the inspector too, the note waits for the editor.
  await user.click(within(sheet).getByRole("button", { name: "Edit tags" }));
  expect(within(sheet).getByText(/^This tag won't apply/).textContent).toBe("This tag won't apply to the filesystem at /people/alice.");
  // The line uses the Filesystem list the page holds and never reads it again.
  expect(reads.filter((url) => url.startsWith("/api/filesystems"))).toEqual([]);
});

/** nestedFilesystems put /people/alice inside /people, itself inside / on devbox. */
const homeID = "fs_00000000000000000010";
const nestedFilesystems = [...boundaryFilesystems, placed(homeID, "/people", null)];
const aliceRoot = { filesystems: nestedFilesystems, id: "fs_00000000000000000020", locator: "file:///people/alice", mountedAt: { machine: "devbox", path: "/people/alice" }, slug: null };

it("shows at a nested Filesystem's root the tags of the folder it is in, and adds only the missing writable keys on request", async () => {
  const user = userEvent.setup();
  const root = pathRow({ storage_id: aliceRoot.id, tags: { team: { value: "infra", inherited_from: null }, owner: { value: "bo", inherited_from: null } } });
  const { reads, writes } = serveNested(nestedFilesystems, root, {
    project: { value: "alpha", inherited_from: "" },
    team: { value: "infra", inherited_from: "" },
    owner: { value: "ana", inherited_from: "" },
    "varve.kind": { value: "store", inherited_from: "" },
  });

  renderExplorer({ resource: aliceRoot });

  // At rest, one quiet line counts them; Review opens the panel in place.
  const panel = await screen.findByRole("region", { name: "Tags not applied here" });
  expect(within(panel).getByText(/^3 tags from the folder above/).textContent).toBe("3 tags from the folder above differ or are missing here · Review");
  expect(within(panel).queryByText(/^Tags on/)).toBeNull();
  await user.click(within(panel).getByRole("button", { name: "Review" }));
  expect(within(panel).getByRole("button", { name: "Hide" }).getAttribute("aria-expanded")).toBe("true");
  expect(within(panel).getByText(/^Tags on/).textContent).toBe("Tags on /people/alice in the Filesystem at /people are not applied here:");
  expect(reads).toContain(`/api/storage/id/${homeID}/prefixes/alice`);
  expect(within(panel).getByRole("link", { name: "/people/alice" }).getAttribute("href")).toBe(`/s/${homeID}/alice`);
  expect(within(panel).queryByText("team")).toBeNull();
  expect(within(panel).getByText("project")).toBeTruthy();
  expect(within(panel).getByText("varve.kind")).toBeTruthy();
  // A screen reader is given this root's value with the words: nothing of it is hidden or relabeled.
  const differs = within(panel).getByText("differs here");
  expect(differs.textContent).toBe("differs here (here: bo)");
  expect(differs.closest("[aria-hidden]") ?? differs.querySelector("[aria-hidden], [aria-label]")).toBeNull();
  expect(differs.hasAttribute("aria-label")).toBe(false);
  expect(writes).toEqual([]);

  await user.click(within(panel).getByRole("button", { name: "Add 1 tag here" }));
  await waitFor(() => expect(writes).toEqual([{ body: { tags: { project: "alpha" } }, method: "PATCH", url: `/api/storage/id/${aliceRoot.id}/tags` }]));
});

it("offers no button when only reserved or differing keys remain, and shows nothing outside another Filesystem", async () => {
  serveNested(nestedFilesystems, pathRow({ storage_id: aliceRoot.id, tags: { owner: { value: "bo", inherited_from: null } } }), {
    owner: { value: "ana", inherited_from: "" },
    "varve.kind": { value: "store", inherited_from: "" },
  });

  renderExplorer({ resource: aliceRoot });

  const panel = await screen.findByRole("region", { name: "Tags not applied here" });
  await userEvent.click(within(panel).getByRole("button", { name: "Review" }));
  expect(within(panel).getAllByRole("button").map((button) => button.textContent)).toEqual(["Hide"]);

  cleanup();
  const { reads } = serveNested(boundaryFilesystems, pathRow(), { project: { value: "alpha", inherited_from: null } });
  renderExplorer({ resource: rootOfDevbox });
  await findBelowLine();
  expect(screen.queryByRole("region", { name: "Tags not applied here" })).toBeNull();
  expect(reads.filter((url) => url.includes("/prefixes/") && !url.startsWith(`/api/storage/id/${rootOfDevbox.id}/`))).toEqual([]);
});

it("places a Filesystem several folders down when Browse shows the record alone, through its folder to the row where it starts", async () => {
  serveBoundaries([], [child("etc", { registered: true, type: "directory" })]);

  renderExplorer({ writes: false, resource: rootOfDevbox });

  const people = await screen.findByRole("link", { name: "Open folder people" });
  expect(within(people.closest("li")!).getByText("a volume inside")).toBeTruthy();

  cleanup();
  serveBoundaries([], []);
  renderExplorer({ writes: false, relativePath: "people", resource: rootOfDevbox });
  const start = await screen.findByRole("link", { name: "Open filesystem /people/alice" });
  expect(start.getAttribute("href")).toBe("/s/devbox/people/alice");
  expect(within(start.closest("li")!).getByText("separate volume")).toBeTruthy();
  expect(screen.queryByText("Nothing is registered under this path")).toBeNull();
});

it("reads the folder inside a containing Filesystem whose own path is not UTF-8", async () => {
  const outerID = "fs_00000000000000000070";
  const innerID = "fs_00000000000000000080";
  const filesystems = [...boundaryFilesystems, placed(outerID, "/people/%FF", null), placed(innerID, "/people/%FF/child", null)];
  const { reads } = serveNested(filesystems, pathRow({ storage_id: innerID, tags: {} }), { project: { value: "alpha", inherited_from: "" } });

  renderExplorer({ resource: { filesystems, id: innerID, locator: "file:///people/%FF/child", slug: null } });

  const panel = await screen.findByRole("region", { name: "Tags not applied here" });
  await userEvent.click(within(panel).getByRole("button", { name: "Review" }));
  expect(reads).toContain(`/api/storage/id/${outerID}/prefixes/child`);
  expect(within(panel).getByText(/^Tags on/).textContent).toBe(`Tags on child in the Filesystem ${outerID} are not applied here:`);
  expect(panel.textContent).not.toContain("\uFFFD");
});

it("opens from a record-only row the Filesystem placed there, never one whose path is not UTF-8", async () => {
  const odd = placed("fs_00000000000000000090", "/people/%FF", null);
  const deep = placed("fs_000000000000000000a0", "/people/%25FF/deep", null);
  const filesystems = [...boundaryFilesystems, odd, deep];
  serveBoundaries([], []);

  renderExplorer({ writes: false, relativePath: "people", resource: { ...rootOfDevbox, filesystems } });

  const folder = await screen.findByRole("link", { name: "Open folder people/%FF" });
  expect(within(folder.closest("li")!).getByText("a volume inside")).toBeTruthy();
  expect(screen.queryByRole("link", { name: "Open filesystem /people/%FF" })).toBeNull();

  cleanup();
  serveBoundaries([], []);
  renderExplorer({ writes: false, relativePath: "people/%FF", resource: { ...rootOfDevbox, filesystems } });
  const start = await screen.findByRole("link", { name: "Open filesystem /people/%FF/deep" });
  expect(start.getAttribute("href")).not.toContain(odd.id);
});

/** trailLinks are a Filesystem's trail as [label, link] pairs, `/` separators left out, for `locator` among `others` on devbox. */
function trailLinks(locator: string, others: ReturnType<typeof placed>[]) {
  const own = { ...placed("fs_000000000000000000d0", "/", null), locator };
  const resource = { filesystems: [placed(filesystemID, "/", null), ...others, own], id: own.id, locator, mountedAt: { machine: "devbox", path: locatorPath(locator) }, slug: null };
  const [segment] = storageSegments("filesystem", resource, "/s/devbox/its-root");

  return segment.parts!.filter((part) => part.label !== "/" || part.href).map((part) => [part.label, part.href]);
}

it("links the folders above a Filesystem in its trail only when every path a link opens is UTF-8", () => {
  expect(trailLinks("file:///people/alice/deep", [])).toEqual([
    ["devbox", "/s/devbox"],
    [" › ", undefined],
    ["/", "/s/devbox"],
    ["people", "/s/devbox/people"],
    ["alice", "/s/devbox/people/alice"],
    ["deep", "/s/devbox/its-root"],
  ]);
  // A folder is spelled and linked by its decoded name, once.
  expect(trailLinks("file:///people/my%20work/deep", [])).toContainEqual(["my work", "/s/devbox/people/my%20work"]);

  // A folder named by the three characters %FF is never the Filesystem whose name is the byte
  // 0xFF, which no address opens: its link opens the folder in the Filesystem at /, as the CLI
  // resolves devbox:/people/%FF.
  const rawByte = placed("fs_000000000000000000d2", "/people/%FF", null);
  const links = trailLinks("file:///people/%25FF/deep", [rawByte]);
  expect(links).toContainEqual(["%FF", "/s/devbox/people/%25FF"]);
  expect(resolveMachinePath([placed(filesystemID, "/", null), rawByte], "devbox", "/people/%FF")).toMatchObject({ filesystem: { id: filesystemID }, relativePath: "people/%FF" });
});

it("names a Filesystem whose own path is not UTF-8 by its ID in its trail, spelling no folder", () => {
  const locator = "file:///people/%25FF/my%20work/%FE/deep";
  const own = { ...placed("fs_000000000000000000d0", "/", null), locator };
  const resource = { filesystems: [placed(filesystemID, "/", null), own], id: own.id, locator, mountedAt: { machine: "devbox", path: locatorPath(locator) }, slug: null };

  expect(storageSegments("filesystem", resource, "/s/devbox/its-root")).toEqual([
    { href: "/s/devbox", label: "devbox" },
    { href: "/s/devbox/its-root", label: own.id },
  ]);
});

it("counts registered paths and Filesystems in one connecting folder", async () => {
  const filesystems = [...boundaryFilesystems, placed("fs_000000000000000000b0", "/srv/a/b/c", null)];
  serveBoundaries([], [child("people/alice", { registered: true, type: "directory" }), child("srv/a", { registered: true, type: "directory" })]);

  renderExplorer({ writes: false, resource: { ...rootOfDevbox, filesystems } });

  const people = await screen.findByRole("link", { name: "Open folder people" });
  expect(people.closest("li")!.querySelector(".path-detail")!.textContent).toBe("1 registered path inside · a volume inside");
  // A Filesystem beneath a registered descendant is counted too, on one row per folder.
  expect(screen.getAllByRole("link", { name: "Open folder srv" })).toHaveLength(1);
  expect(screen.getByRole("link", { name: "Open folder srv" }).closest("li")!.querySelector(".path-detail")!.textContent).toBe("1 registered path inside · a volume inside");
});

const GiB = 1024 ** 3;
const workID = "fs_000000000000000000c1";
const dataID = "fs_000000000000000000c2";
const cacheID = "fs_000000000000000000c3";
const aliceID = "fs_000000000000000000c4";

/**
 * volumeFilesystems are the Filesystem at `/` on devbox and the volumes in it: at /workspaces (an
 * alias), /data and /cache where they start one level down, and /people/alice deeper inside people.
 */
const volumeFilesystems = [
  placed(filesystemID, "/", null),
  placed(workID, "/workspaces", "work"),
  placed(dataID, "/data", null),
  placed(cacheID, "/cache", null),
  placed(aliceID, "/people/alice", null),
];

/** volumeRoots are each volume's own root as its last refresh measured it: whole, a lower bound, never, and whole. */
const volumeRoots: Record<string, Record<string, unknown>> = {
  [workID]: pathRow({ storage_id: workID, kind: "directory", coverage: "full", stats: { bytes: 157 * GiB, allocated_bytes: 149 * GiB, count: 1000, modified_at: null }, observed_at: "2026-11-20T00:00:00Z", current_through: "2026-11-20T00:00:00Z" }),
  [dataID]: pathRow({ storage_id: dataID, kind: "directory", coverage: "truncated", stats: { bytes: 3 * GiB, allocated_bytes: 2 * GiB, count: 40, modified_at: null }, observed_at: "2026-11-20T00:00:00Z", current_through: "2026-11-20T00:00:00Z" }),
  [cacheID]: pathRow({ storage_id: cacheID }),
  [aliceID]: pathRow({ storage_id: aliceID, kind: "directory", coverage: "full", stats: { bytes: 157 * GiB, count: 9, modified_at: null }, observed_at: "2026-11-20T00:00:00Z", current_through: "2026-11-20T00:00:00Z" }),
};

/** folder is a listed folder whose own inventory totals are `bytes` in `count` files. */
function folder(path: string, bytes: number, count: number) {
  return child(path, { type: "directory", listing_stats: { bytes, count, modified_at: null } });
}

/**
 * serveVolumes answers a level with `listed`, one page or several in a row, and `registered`;
 * each volume's root from `roots` after `delay` ms, where "fail" answers a server error; and
 * collects the volume roots read.
 */
function serveVolumes(filesystems: ReturnType<typeof placed>[], listed: Record<string, unknown>[] | Record<string, unknown>[][], registered: Record<string, unknown>[] = [], roots: Record<string, Record<string, unknown> | "fail"> = volumeRoots, delay = 0) {
  const reads: string[] = [];
  const pages = Array.isArray(listed[0]) ? listed as Record<string, unknown>[][] : [listed as Record<string, unknown>[]];
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = String(input);
    if (url.includes("view=registered")) return Response.json(children(registered));
    if (url.includes("/children")) {
      const page = Number(new URL(url, "http://varve.test").searchParams.get("cursor") ?? 0);
      return Response.json({ items: pages[page], next_cursor: page + 1 < pages.length ? String(page + 1) : null, total: pages.flat().length });
    }
    const root = Object.keys(roots).find((id) => url === `/api/storage/id/${id}/prefixes`);
    if (root) {
      reads.push(root);
      await new Promise((resolve) => setTimeout(resolve, delay));
      const answer = roots[root];
      return answer === "fail" ? Response.json({ error: { code: "INTERNAL", message: "failed" } }, { status: 500 }) : Response.json(answer);
    }
    return Response.json(pathRow());
  }));

  return { reads, resource: { filesystems, id: filesystemID, locator: "file:///", mountedAt: { machine: "devbox", path: "/" }, slug: null } };
}


/** settled waits until the volume roots `ids` were read and every read answered, then until the rows show the answers. */
async function settled(queryClient: QueryClient, reads: string[], ids: string[]) {
  await waitFor(() => {
    for (const id of ids) expect(reads).toContain(id);
    expect(queryClient.isFetching()).toBe(0);
  });
  await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
}

/** shownNames are the rows' names in order, in the Files table or else the Files list. */
function shownNames() {
  const rows = screen.queryByRole("table", { name: "Files" })?.querySelectorAll("tbody tr") ?? screen.getByRole("list", { name: "Files list" }).querySelectorAll(":scope > li");
  return [...rows].map((row) => row.querySelector(".path-link")!.textContent);
}

/** cells are a Contents row's Size and Files as shown, after its bookmark and name. */
function cells(row: HTMLElement) {
  const [, , , size, files] = [...row.querySelectorAll("td")].map((cell) => cell.textContent);
  return { files, size };
}

it("links to separate volumes with their own retained figures in Contents", async () => {
  const { reads, resource } = serveVolumes(volumeFilesystems, [folder("workspaces", 0, 0), folder("data", 0, 0), folder("cache", 0, 0), folder("etc", 2048, 3)], [], volumeRoots, 30);

  renderExplorer({ resource, search: { view: "contents" } });

  const work = (await screen.findByRole("link", { name: "Open filesystem work" })).closest("tr")!;
  expect(within(work).getByRole("link", { name: "Open filesystem work" }).getAttribute("href")).toBe("/s/work");
  await waitFor(() => expect(cells(work)).toEqual({ files: "1,000", size: "149.0 GiB" }));
  expect(within(work).getByText("separate volume")).toBeTruthy();
  expect(within(work).queryByText(/starts here/)).toBeNull();
  expect(within(work).queryByRole("button", { name: /Register/ })).toBeNull();
  expect(within(work).queryByRole("link", { name: /^Registered/ })).toBeNull();
  const data = screen.getByRole("link", { name: "Open filesystem /data" }).closest("tr")!;
  await waitFor(() => expect(cells(data)).toEqual({ files: "≥40", size: "≥2.0 GiB" }));
  expect(data.querySelector(".contents-mobile-facts [title]")?.getAttribute("title")).toContain("On disk: ≥2.0 GiB · Apparent size: ≥3.0 GiB");
  expect(data.querySelector("details")).toBeNull();
  expect.soft([...work.querySelectorAll(".contents-mobile-facts > *")].map((fact) => fact.textContent)).toEqual(["149.0 GiB", "Apparent size: 157.0 GiB"]);
  expect.soft([...data.querySelectorAll(".contents-mobile-facts > *")].map((fact) => fact.textContent)).toEqual(["≥2.0 GiB", "Apparent size: ≥3.0 GiB"]);
  const cache = screen.getByRole("link", { name: "Open filesystem /cache" }).closest("tr")!;
  expect(cache.querySelector(".contents-mobile-facts")?.textContent).toBe("—");
  expect(cells(cache)).toEqual({ files: "—", size: "—" });
  expect([...reads].sort()).toEqual([cacheID, dataID, workID].sort());
  // A folder of this Filesystem keeps its own totals.
  expect(cells(screen.getByRole("link", { name: "Open path etc" }).closest("tr")!)).toEqual({ files: "3", size: "—" });
});

it("pins the rows where another Filesystem starts at the top in name order under every sort, each once, even one the listing and the record leave out", async () => {
  // /data is in neither the listing nor the registered paths; the rest keep the server's order.
  const listed = [folder("etc", 2048, 3), folder("cache", 0, 0), folder("workspaces", 0, 0), folder("big", 5 * GiB, 9)];
  for (const sort of [undefined, "-path", "size", "-size", "-modified"] as const) {
    const { resource } = serveVolumes(volumeFilesystems, listed);
    renderExplorer({ resource, search: { sort, view: "contents" } });
    await screen.findByRole("link", { name: "Open path etc" });
    expect(shownNames()).toEqual(["cache/", "data/", "workspaces/", "etc/", "big/"]);
    cleanup();
  }

  // Browse of the record alone pins them the same way, a registered row at that place included.
  const registered = [child("etc", { registered: true, type: "directory", coverage: "full", stats: { bytes: 2048, count: 3, modified_at: null } }), child("workspaces", { registered: true, type: "directory" })];
  for (const sort of [undefined, "-path", "-size", "files"] as const) {
    const { resource } = serveVolumes(volumeFilesystems, [], registered);
    renderExplorer({ resource, search: { sort } });
    await screen.findByRole("list", { name: "Files list" });
    expect(shownNames().slice(0, 3)).toEqual(["cache/", "data/", "workspaces/"]);
    expect([...shownNames().slice(3)].sort()).toEqual(["etc", "people/"]);
    cleanup();
  }
});

it("pins a volume from the listing's second page at the top of the first, and keeps it there when Load more reads on", async () => {
  const user = userEvent.setup();
  // The server pages by the parent listing's figures, so /workspaces comes last, on page two.
  const first = [folder("f0", 3 * GiB, 1), folder("f1", 2 * GiB, 1), folder("f2", 1 * GiB, 1)];
  const { resource } = serveVolumes(volumeFilesystems, [first, [folder("workspaces", 0, 0)]], [], volumeRoots, 50);
  const pinned = ["cache/", "data/", "workspaces/"];

  renderExplorer({ resource, search: { sort: "-size", view: "contents" } });

  await screen.findByRole("link", { name: "Open path f0" });
  expect(shownNames()).toEqual([...pinned, "f0/", "f1/", "f2/"]);
  const work = screen.getByRole("link", { name: "Open filesystem work" }).closest("tr")!;
  await waitFor(() => expect(cells(work).size).toBe("149.0 GiB"));
  expect(shownNames()).toEqual([...pinned, "f0/", "f1/", "f2/"]);

  await user.click(screen.getByRole("button", { name: "Load more" }));
  await waitFor(() => expect(screen.queryByRole("button", { name: "Load more" })).toBeNull());
  expect(shownNames()).toEqual([...pinned, "f0/", "f1/", "f2/"]);
  expect(screen.getAllByRole("link", { name: "Open filesystem work" })).toHaveLength(1);
});

it("reads a volume's root once per row where it starts, only once that row is on screen, and none on a level with no such row", async () => {
  const observed = new Map<Element, IntersectionObserverCallback>();
  class FakeObserver {
    constructor(private readonly callback: IntersectionObserverCallback) {}
    observe(element: Element) { observed.set(element, this.callback); }
    unobserve() {}
    disconnect() {}
  }
  vi.stubGlobal("IntersectionObserver", FakeObserver);
  const enter = (element: Element) => act(() => observed.get(element)?.([{ isIntersecting: true, target: element } as IntersectionObserverEntry], {} as IntersectionObserver));
  const { reads, resource } = serveVolumes(volumeFilesystems, [folder("workspaces", 0, 0), folder("cache", 0, 0), folder("etc", 2048, 3)]);

  renderExplorer({ resource, search: {} });

  const work = (await screen.findByRole("link", { name: "Open filesystem work" })).closest("li")!;
  await new Promise((resolve) => setTimeout(resolve, 20));
  expect(reads).toEqual([]);
  expect(observed.has(work)).toBe(true);
  enter(work);
  await waitFor(() => expect(work.querySelector('[data-label="Size"]')?.textContent).toBe("149.0 GiB"));
  enter(work);
  await new Promise((resolve) => setTimeout(resolve, 20));
  expect(reads).toEqual([workID]);

  // A sort reads nothing off screen either, since the pinned rows' places never depend on their sizes.
  cleanup();
  const sorted = serveVolumes(volumeFilesystems, [folder("etc", 2048, 3), folder("workspaces", 0, 0), folder("cache", 0, 0)]);
  renderExplorer({ resource, search: { sort: "-size" } });
  await screen.findByRole("link", { name: "Open filesystem work" });
  await new Promise((resolve) => setTimeout(resolve, 20));
  expect(sorted.reads).toEqual([]);

  // No row where a Filesystem starts, no volume read.
  cleanup();
  const plain = serveVolumes(volumeFilesystems, [folder("etc/conf", 10, 1)]);
  renderExplorer({ relativePath: "etc", resource, search: {} });
  await screen.findByRole("heading", { name: "etc" });
  await new Promise((resolve) => setTimeout(resolve, 20));
  expect(plain.reads).toEqual([]);
});

it("reads a volume's root once in the session: a failed read is not retried and a row seen again is not read again", async () => {
  // Each row reads once it is on screen, so a row seen again starts with its read off until it is on screen once more.
  const observed = new Map<Element, IntersectionObserverCallback>();
  class FakeObserver {
    constructor(private readonly callback: IntersectionObserverCallback) {}
    observe(element: Element) { observed.set(element, this.callback); }
    unobserve() {}
    disconnect() {}
  }
  vi.stubGlobal("IntersectionObserver", FakeObserver);
  const enterAll = () => act(() => {
    for (const [element, callback] of observed) callback([{ isIntersecting: true, target: element } as IntersectionObserverEntry], {} as IntersectionObserver);
  });
  // A client that retries and counts every answer stale at once, so only the volume reads' own settings keep them.
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: 3, retryDelay: 0, staleTime: 0 } } });
  const { reads, resource } = serveVolumes(volumeFilesystems, [folder("workspaces", 0, 0), folder("cache", 0, 0)], [], { ...volumeRoots, [cacheID]: "fail" });

  renderExplorer({ queryClient, resource, search: {} });
  const work = (await screen.findByRole("link", { name: "Open filesystem work" })).closest("li")!;
  enterAll();
  await waitFor(() => expect(work.querySelector('[data-label="Size"]')?.textContent).toBe("149.0 GiB"));
  await settled(queryClient, reads, [workID, cacheID]);

  cleanup();
  observed.clear();
  renderExplorer({ queryClient, resource, search: {} });
  const again = (await screen.findByRole("link", { name: "Open filesystem work" })).closest("li")!;
  expect(again.querySelector('[data-label="Size"]')?.textContent).toBe("149.0 GiB");
  enterAll();
  await settled(queryClient, reads, [workID, cacheID]);
  expect(reads.filter((id) => id === workID)).toHaveLength(1);
  expect(reads.filter((id) => id === cacheID)).toHaveLength(1);
  expect(screen.getByRole("link", { name: "Open filesystem /cache" }).closest("li")?.querySelector('[data-label="Size"]')?.textContent).toBe("—");
});

it("keeps the rows where another Filesystem starts beside the error when the listing cannot be read", async () => {
  const { resource } = serveVolumes(volumeFilesystems, []);
  // An older inventory may not hold the folder browsed; the Filesystem list still places the volumes in it.
  const served = globalThis.fetch;
  stubFetch(vi.fn(async (input: string | URL | Request) => String(input).includes("view=contents")
    ? Response.json({ error: { code: "INVALID_PATH", message: "the inventory in use does not hold this folder" } }, { status: 400 })
    : served(input)));

  renderExplorer({ resource, search: { view: "contents" } });

  expect(await screen.findByText("The listing could not be read.")).toBeTruthy();
  expect(shownNames()).toEqual(["cache/", "data/", "workspaces/"]);
  const work = screen.getByRole("link", { name: "Open filesystem work" }).closest("tr")!;
  await waitFor(() => expect(cells(work).size).toBe("149.0 GiB"));
});

it.each([
  { kind: "filesystem", resource: { id: filesystemID, slug: "work" }, path: "atlas/README.md", noun: "a file" },
  { kind: "bucket", resource: { id: bucketID, slug: "live-archive", live_listing: true }, path: "special/dense-3MB.bin", noun: "an object" },
] as const)("explains $noun opened as contents when the listing identifies it", async ({ kind, resource, path, noun }) => {
  const others = v1Wire(async () => Response.json(children()));
  vi.stubGlobal("fetch", async (input: string | URL | Request, init?: RequestInit) => {
    const { pathname } = new URL(String(input), "http://varve.test");
    if (pathname.endsWith("/entries")) {
      // These are the refusal bodies from TestListEntriesRefusals.
      return Response.json({
        error: { code: "INVALID_PATH", details: { path, reason: "not_a_folder" }, message: "selected path is not a container", request_id: null },
      }, { status: 400 });
    }
    return others(input, init);
  });

  renderExplorer({ kind, resource, relativePath: path, search: { view: "contents" } });

  expect(await screen.findByText(`This is ${noun}, so it has no contents to list.`)).toBeTruthy();
  expect(screen.queryByText(/not a container|INVALID_PATH/)).toBeNull();
});

it("shows a level the inventory lists nothing at as empty, and any other refusal as the failure it is", async () => {
  // The first body is what `varve serve` answered for a registered key prefix its inventory does not have.
  const path = "projects/new/";
  const cases = [
    { details: { path, reason: "not_in_inventory" }, failed: false },
    { details: { path }, failed: true },
  ];
  for (const { details, failed } of cases) {
    const others = v1Wire(async () => Response.json(children()));
    vi.stubGlobal("fetch", async (input: string | URL | Request, init?: RequestInit) => {
      const { pathname } = new URL(String(input), "http://varve.test");
      if (pathname.endsWith("/entries")) return Response.json({ error: { code: "INVALID_PATH", details, message: "selected path does not exist", request_id: null } }, { status: 400 });
      return others(input, init);
    });
    renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "live-archive", live_listing: true }, relativePath: path, search: { view: "contents" } });

    if (failed) {
      expect(await screen.findByText("The listing could not be read.")).toBeTruthy();
      expect(screen.getByText(/selected path does not exist/)).toBeTruthy();
    } else {
      expect(await screen.findByRole("heading", { name: "No files at this level" })).toBeTruthy();
      expect(screen.queryByText("The listing could not be read.")).toBeNull();
      expect(screen.queryByText(/selected path does not exist/)).toBeNull();
    }
    cleanup();
  }
});

it("explains a file opened as contents instead of showing the server error", async () => {
  // The bodies are what `varve serve` answered, with this test's storage and path, for a registered
  // file (`GET /entries?path=…`, with or without `source=live`, and `GET /path?path=…`) and for a
  // registered path whose last refresh found nothing (`GET /entries?path=…&source=live` and `GET /path?path=…`).
  const path = "special/dense-3MB.bin";
  const refusal = (message: string) => ({ error: { code: "INVALID_PATH", details: { path }, message, request_id: null } });
  const fileEntry = { allocated_bytes: 4096, last_modified_at: "2026-11-30T06:48:22.193423000Z", size_bytes: 3 };
  // Each case keeps its own probe's times: only a read begun after registration can report `absent`.
  const fileTimes = { observed_at: "2026-11-30T07:17:47.708234081Z", current_through: "2026-11-30T07:17:47.708234081Z", registered_at: "2026-11-30T07:17:47.683939495Z" };
  const absentTimes = { observed_at: "2026-11-30T07:10:28.544672088Z", current_through: "2026-11-30T07:10:28.544672088Z", registered_at: "2026-11-30T07:10:28.519986005Z" };
  const registeredPath = (kind: string, entry: typeof fileEntry | null, times: typeof fileTimes) => ({
    attributes: {},
    description: null,
    effective_tags: {},
    observation: { coverage: "full", entry, exclusions: null, inventory_id: null, kind, observed_at: times.observed_at, source: "live", subtree: null },
    path,
    registered_at: times.registered_at,
    storage_id: filesystemID,
    tags: {},
    updated_at: times.registered_at,
  });

  // A path whose last refresh found nothing is refused with the same code, and the page shows the server's own error.
  const cases = [
    { kind: "file", entry: fileEntry, times: fileTimes, message: "selected path is not a container", explained: true },
    { kind: "absent", entry: null, times: absentTimes, message: "selected path does not exist", explained: false },
  ];
  for (const { kind, entry, times, message, explained } of cases) {
    const others = v1Wire(async () => Response.json(children()));
    vi.stubGlobal("fetch", async (input: string | URL | Request, init?: RequestInit) => {
      const { pathname } = new URL(String(input), "http://varve.test");
      if (pathname.endsWith("/entries")) return Response.json(refusal(message), { status: 400 });
      if (pathname.endsWith("/path")) return Response.json(registeredPath(kind, entry, times));
      return others(input, init);
    });
    renderExplorer({ relativePath: path, search: { view: "contents" } });

    expect(await screen.findByText("The listing could not be read.")).toBeTruthy();
    if (explained) {
      expect(await screen.findByText("The last refresh found a file here, so it has no contents to list.")).toBeTruthy();
      expect(screen.queryByText(/not a container|INVALID_PATH/)).toBeNull();
    } else {
      expect(await screen.findByTitle("INVALID_PATH")).toBeTruthy();
      expect(screen.getByText(/selected path does not exist/)).toBeTruthy();
      expect(screen.queryByText(/no contents to list/)).toBeNull();
    }
    cleanup();
  }
});

it("shows the row where another Filesystem starts in Browse of the record alone, of a live listing and of an inventory", async () => {
  const { resource } = serveVolumes(volumeFilesystems, [folder("workspaces", 0, 0)], [child("etc", { registered: true, type: "directory" })]);

  for (const search of [{}, { source: "live" as const }, { view: "contents" as const }]) {
    renderExplorer({ resource: { ...resource, live_listing: true }, search });
    if ("source" in search) {
      fireEvent.click(await screen.findByRole("button", { name: "List this folder live" }));
      await screen.findByRole("table", { name: "Files" });
    }
    const start = await screen.findByRole("link", { name: "Open filesystem work" });
    const row = (start.closest("tr") ?? start.closest("li"))!;
    expect(within(row).getByText("separate volume")).toBeTruthy();
    if ("source" in search || "view" in search) {
      await waitFor(() => expect(cells(row)).toEqual({ size: "149.0 GiB", files: "1,000" }));
    } else {
      await waitFor(() => expect(row.querySelector('[data-label="Size"], td:nth-child(3)')!.textContent).toBe("149.0 GiB"));
      expect(row.querySelector('[data-label="Files"], td:nth-child(4)')!.textContent).toBe("1,000");
      expect(row.querySelector(".mobile-facts, .contents-mobile-facts")!.textContent).toContain("1,000 files");
    }
    cleanup();
  }

  // With Modified age shown, the record alone gives the row a dim dash there, as the listing does.
  window.localStorage.setItem("varve.list.modified", "true");
  renderExplorer({ resource });
  const row = (await screen.findByRole("link", { name: "Open filesystem work" })).closest("li")!;
  expect(row.querySelector('[data-label="Modified"]')!.textContent).toBe("—");
});

it("gives a volume's row in Browse of the record alone both its sizes from its root's last refresh, the space on disk as recorded", async () => {
  const { resource } = serveVolumes(volumeFilesystems, [], []);
  // The legacy rows record no space on disk, so the root's answer gains the one its refresh recorded.
  const served = globalThis.fetch;
  vi.stubGlobal("fetch", async (input: string | URL | Request, init?: RequestInit) => {
    const answer = await served(input, init);
    if (!String(input).startsWith(`/api/v1/storage/${workID}/path`)) return answer;

    const path = await answer.json();
    return Response.json({ ...path, observation: { ...path.observation, exclusions: { ...path.observation.exclusions, nested_mount: 1 }, subtree: { ...path.observation.subtree, allocated_bytes: 160 * GiB } } });
  });

  renderExplorer({ resource });

  const row = (await screen.findByRole("link", { name: "Open filesystem work" })).closest("li")!;
  await waitFor(() => expect(row.querySelector('[data-label="Size"]')!.textContent).toBe("160.0 GiB"));
  expect(within(row).getAllByText("1 folder here is on another disk and is not counted")).toHaveLength(1);
});

it("says what lies in the volumes inside a folder, one, two, three or four, never as a sum and never in the folder's own size", async () => {
  const more = [
    placed("fs_000000000000000000c5", "/people/1", null),
    placed("fs_000000000000000000c6", "/people/2/c", null),
    placed("fs_000000000000000000c7", "/people/3", null),
  ];
  const roots = {
    ...volumeRoots,
    fs_000000000000000000c5: pathRow({ storage_id: "fs_000000000000000000c5", kind: "directory", coverage: "full", stats: { bytes: 3.2 * GiB, allocated_bytes: 2 * GiB, count: 2, modified_at: null } }),
    fs_000000000000000000c6: pathRow({ storage_id: "fs_000000000000000000c6", kind: "directory", coverage: "truncated", stats: { bytes: 1 * GiB, count: 2, modified_at: null } }),
    fs_000000000000000000c7: pathRow({ storage_id: "fs_000000000000000000c7", kind: "directory", coverage: "full", stats: { bytes: 2 * GiB, count: 2, modified_at: null } }),
  };
  const measurements = [
    ["On disk: 2.0 GiB · Apparent size: 3.2 GiB", "From the filesystem /people/1"],
    ["On disk: unavailable · Apparent size: ≥1.0 GiB", "From the filesystem /people/2/c"],
    ["On disk: unavailable · Apparent size: 2.0 GiB", "From the filesystem /people/3"],
  ];
  const sums = [[], ["160.0 GiB"], ["161.0 GiB", "4.2 GiB"], ["163.0 GiB", "6.2 GiB"]];

  for (let added = 0; added <= more.length; added++) {
    const filesystems = [...volumeFilesystems, ...more.slice(0, added)];
    const { resource } = serveVolumes(filesystems, [child("people", { type: "directory", listing_stats: { bytes: 0, allocated_bytes: 0, count: 0, modified_at: null } })], [], roots);
    renderExplorer({ resource, search: { view: "contents" } });
    const people = (await screen.findByRole("link", { name: "Open path people" })).closest("tr")!;
    const countText = added === 0 ? "a volume inside" : `${added + 1} volumes inside`;
    const line = await within(people).findByText(countText);
    const expected = [...measurements.slice(0, added), ["On disk: unavailable · Apparent size: 157.0 GiB", "From the filesystem /people/alice"]];
    const lead = "Separate filesystems, each size its own and never added to this folder's: ";
    await expect.poll(() => line.getAttribute("title")?.startsWith(lead) && line.getAttribute("title")!.slice(lead.length).split("; ").map((volume) => volume.split(" · observed")[0])).toEqual(expected.map((facts) => facts.join(" · ")));
    expect(people.querySelector("details")).toBeNull();
    // On a wide screen the sizes are only in hover; below 600 px they follow the count.
    const wide = people.cloneNode(true) as HTMLElement;
    wide.querySelectorAll(".phone-facts").forEach((fact) => fact.remove());
    expect.soft(wide.textContent).not.toMatch(/\d(?:\.\d+)? GiB/);
    await expect.poll(() => line.querySelector(".phone-facts")?.textContent).toContain("/people/alice On disk: unavailable · Apparent size: 157.0 GiB");
    // The folder's own totals stay what its listing measured.
    expect(cells(people)).toEqual({ files: "0", size: "0 B" });
    for (const sum of sums[added]) expect(people.textContent).not.toContain(sum);
    cleanup();
  }

  // A volume measured by nothing leaves the line counting them, with no figure, once every read has answered.
  const unmeasured = "fs_000000000000000000c8";
  const { reads, resource } = serveVolumes([...volumeFilesystems, placed(unmeasured, "/people/cache", null)], [child("people", { type: "directory", listing_stats: { bytes: 0, allocated_bytes: 0, count: 0, modified_at: null } })], [], { ...roots, [unmeasured]: pathRow({ storage_id: unmeasured }) }, 30);
  const { queryClient } = renderExplorer({ resource, search: { view: "contents" } });
  const people = (await screen.findByRole("link", { name: "Open path people" })).closest("tr")!;
  await settled(queryClient, reads, [aliceID, unmeasured]);
  expect(within(people).getByText("2 volumes inside")).toBeTruthy();
});

it("leaves the machine to the breadcrumb once it names it, so a root's header line does not begin On MACHINE", async () => {
  stubRefresh("");

  renderExplorer({ writes: false, relativePath: "", resource: { id: filesystemID, machine: "workstation", mountedAt: { machine: "workstation", path: "/work" }, slug: "work" } });

  expect((await screen.findByLabelText("Path facts")).textContent).toBe("Not refreshed yet.");
});

it("names where a Mac's boot Data volume is shown and where it is scanned in its root's Refresh details, and nowhere else", async () => {
  const filesystems = macFilesystems();
  const resource = namedStorage(filesystems[0], filesystems);
  mockReads(pathRow({ storage_id: MAC_DATA }));
  renderExplorer({ resource });

  const sheet = await about();
  const details = within(sheet).getByText("Refresh details").closest("details")!;
  expect(within(details).getByText("Machine path").nextElementSibling!.textContent).toBe("/");
  expect(within(details).getByText("Scan location").nextElementSibling!.textContent).toBe("/System/Volumes/Data");

  cleanup();
  mockReads(pathRow());
  renderExplorer({ resource: namedStorage(filesystems[1], filesystems) });
  expect(within(await about()).queryByText("Machine path")).toBeNull();
});

it("reads one folder live on a press and restores its inventory sort at the same address", async () => {
  const requests = mockContentsPages({ "": { ...children([child("reports")]), listing: { observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", coverage: "full" } } });
  const { router } = renderExplorer({ search: { source: "live", sort: "-size", view: "contents" } });
  await screen.findByRole("table", { name: "Files" });
  const address = router.state.location.href;
  expect(requests.map((url) => url.searchParams.get("source"))).toEqual(["inventory"]);
  fireEvent.click(screen.getByRole("button", { name: "List this folder live" }));
  await waitFor(() => expect(requests.map((url) => url.searchParams.get("source"))).toEqual(["inventory", "live"]));
  fireEvent.click(screen.getByRole("button", { name: "Back to inventory" }));
  expect(router.state.location.href).toBe(address);
  await screen.findByText(/^inventory of /);
  expect((await screen.findByRole("columnheader", { name: /^Sorted by on disk, largest first/ })).getAttribute("aria-sort")).toBe("descending");
});

it("shows a live listing's sort on its column, and sorts it from the headers without leaving it", async () => {
  const requests = mockContentsPages({ "": children([child("reports", { listing_exact: { bytes: 4, modified_at: null } })]) });
  const { router } = renderExplorer({ search: { sort: "-size", view: "contents" } });
  fireEvent.click(await screen.findByRole("button", { name: "List this folder live" }));
  await screen.findByText(/^read live, /);
  const live = requests.filter((url) => url.searchParams.get("source") === "live");
  expect(live.map((url) => [url.searchParams.get("sort"), url.searchParams.get("direction")])).toEqual([["size", "desc"]]);
  expect(screen.getByRole("columnheader", { name: /^Sorted by on disk, largest first/ }).getAttribute("aria-sort")).toBe("descending");

  // A header sorts the live listing at the folder's address, and the listing stays live.
  fireEvent.click(screen.getByRole("button", { name: /^Sort by modified/ }));
  await waitFor(() => expect(router.state.location.search).toMatchObject({ sort: "-modified" }));
  expect(router.state.location.state.liveListing).toBeDefined();
  // It reads storage again in the new order; the test's legacy route spells `modified` as `modified_at`.
  await waitFor(() => expect(requests.filter((url) => url.searchParams.get("source") === "live").map((url) => [url.searchParams.get("sort"), url.searchParams.get("direction")])).toEqual([["size", "desc"], ["modified_at", "desc"]]));
});

it("appends each next live page to the ones read, counts them together and shows a repeated entry once", async () => {
  const listing = { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z" };
  const requests = mockContentsPages({
    "": { items: namedChildren(0, 50), total: 120, next_cursor: "page-2", listing },
    // The level is read anew for this page, and entry-049 moved past the cursor in between.
    "page-2": { items: namedChildren(49, 51), total: 120, next_cursor: "page-3", listing },
  });
  renderExplorer();
  fireEvent.click(await screen.findByRole("button", { name: "List this folder live" }));
  expect((await screen.findAllByText("50 of 120 entries")).length).toBeGreaterThan(0);

  fireEvent.click(screen.getByRole("button", { name: "List next page live" }));
  await screen.findByRole("row", { name: /entry-099/ });
  expect(screen.getAllByRole("link", { name: /^Open path entry-/ })).toHaveLength(100);
  expect(screen.getAllByRole("row", { name: /entry-049/ })).toHaveLength(1);
  expect(screen.getByRole("row", { name: /entry-000/ })).toBeTruthy();
  expect(screen.getAllByText("100 of 120 entries").length).toBeGreaterThan(0);
  expect(screen.queryByText("50 of 120 entries")).toBeNull();
  expect(requests.filter((url) => url.searchParams.get("source") === "live").map((url) => url.searchParams.get("cursor"))).toEqual([null, "page-2"]);
});

// It reads and draws 60 rows twice, inventory then live, which takes about 4 s alone.
it("takes the coverage of every page read, as ls -c joins them: a later truncated page makes the listing truncated", async () => {
  for (const source of ["inventory", "live"] as const) {
    mockContentsPages({
      "": { items: namedChildren(0, 50, 4096), total: 60, next_cursor: "page-2", listing: { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", source } },
      "page-2": { items: namedChildren(50, 10), total: 60, next_cursor: null, listing: { coverage: "truncated", observed_at: "2026-09-18T09:01:00Z", current_through: "2026-09-18T09:01:00Z", source } },
    });
    renderExplorer({ search: { view: "contents" } });
    if (source === "live") fireEvent.click(await screen.findByRole("button", { name: "List this folder live" }));
    // A live listing gives a folder no figures, so only the inventory's rows show bounds.
    const first = () => within(screen.getByRole("row", { name: /entry-000/ })).getAllByRole("cell").slice(3, 5).map((cell) => cell.textContent);
    await screen.findByRole("row", { name: /entry-049/ });
    expect(screen.queryByText("The listing is not complete.")).toBeNull();
    expect(first()).toEqual(source === "inventory" ? ["4.0 KiB", "1"] : ["—", "—"]);

    fireEvent.click(screen.getByRole("button", { name: source === "live" ? "List next page live" : "Load more" }));
    await screen.findByRole("row", { name: /entry-059/ });
    expect(screen.getByText("The listing is not complete.")).toBeTruthy();
    expect(first()).toEqual(source === "inventory" ? ["≥4.0 KiB", "≥1"] : ["—", "—"]);
    cleanup();
  }
}, 15_000);

it("steps Back from a live listing to the inventory of the same folder", async () => {
  const requests = mockContentsPages({ "": { ...children([child("reports")]), listing: { observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", coverage: "full" } } });
  const { router } = renderExplorer({ search: { view: "contents" } });
  await screen.findByText(/^inventory of /);
  const address = router.state.location.href;
  fireEvent.click(screen.getByRole("button", { name: "List this folder live" }));
  await screen.findByText(/^read live, /);

  router.history.back();
  await screen.findByText(/^inventory of /);
  expect(router.state.location.href).toBe(address);
  expect(screen.getByRole("button", { name: "List this folder live" })).toBeTruthy();
  expect(requests.map((url) => url.searchParams.get("source"))).toEqual(["inventory", "live"]);
});

it("reads storage again on each press of List this folder live, never from the read before", async () => {
  const sources: Array<string | null> = [];
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (!url.pathname.includes("/children")) return new Response(JSON.stringify(pathRow()), { status: 200 });
    if (url.searchParams.get("view") === "registered") return new Response(JSON.stringify(children()), { status: 200 });
    sources.push(url.searchParams.get("source"));
    // The second live read finds the folder changed.
    const name = sources.filter((source) => source === "live").length === 2 ? "later" : "reports";
    return new Response(JSON.stringify({ ...children([child(name)]), listing: { observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", coverage: "full" } }), { status: 200 });
  }));
  renderExplorer({ search: { view: "contents" } });
  await screen.findByText(/^inventory of /);
  fireEvent.click(screen.getByRole("button", { name: "List this folder live" }));
  await screen.findByText(/^read live, /);
  fireEvent.click(screen.getByRole("button", { name: "Back to inventory" }));
  fireEvent.click(await screen.findByRole("button", { name: "List this folder live" }));

  await screen.findByRole("row", { name: /later/ });
  expect(screen.queryByRole("row", { name: /reports/ })).toBeNull();
  expect(sources).toEqual(["inventory", "live", "live"]);
});

it("registers a row of a live listing without reading storage again", async () => {
  const live: URL[] = [];
  const registeredReads: URL[] = [];
  let registered = false;
  stubFetch(vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = new URL(String(input), "http://varve.test");
    if (init?.method === "PUT") {
      registered = true;
      return new Response(JSON.stringify({ ...pathRow({ path: "logs", description: null }), changed: true }), { status: 200 });
    }
    if (!url.pathname.includes("/children")) return new Response(JSON.stringify(pathRow()), { status: 200 });
    if (url.searchParams.get("view") === "registered") {
      registeredReads.push(url);
      return new Response(JSON.stringify(children(registered ? [child("logs", { registered: true })] : [])), { status: 200 });
    }
    if (url.searchParams.get("source") === "live") live.push(url);
    return new Response(JSON.stringify({ ...children([child("logs", { type: "directory" })]), listing: { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z" } }), { status: 200 });
  }));
  renderExplorer({ search: { view: "contents" } });
  fireEvent.click(await screen.findByRole("button", { name: "List this folder live" }));
  await screen.findByText(/^read live, /);
  await waitFor(() => expect(registeredReads).toHaveLength(1));

  fireEvent.click(await screen.findByRole("button", { name: "Register logs" }));
  await screen.findByText("logs was registered.");
  // The record is read again for the registration; storage is not.
  await waitFor(() => expect(registeredReads).toHaveLength(2));
  expect(live).toHaveLength(1);
  await screen.findByRole("button", { name: "Details for logs" });
});

it("keeps registered paths as Record only rows in a live listing opened from Overview", async () => {
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (!url.pathname.includes("/children")) return new Response(JSON.stringify(pathRow()), { status: 200 });
    if (url.searchParams.get("view") === "registered") {
      return new Response(JSON.stringify(children([child("reports", { registered: true }), child("gone", { registered: true })])), { status: 200 });
    }
    return new Response(JSON.stringify({ ...children([child("reports", { navigable: true, type: "directory" })]), listing: { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z" } }), { status: 200 });
  }));
  renderExplorer({ search: { view: "contents" }, inventoryView: (controls) => <section aria-label="Overview">{controls}</section> });
  fireEvent.click(await screen.findByRole("button", { name: "List this folder live" }));
  await screen.findByText(/^read live, /);

  const gone = await screen.findByRole("row", { name: /gone/ });
  expect(within(gone).getByText("Record only")).toBeTruthy();
  expect(within(screen.getByRole("row", { name: /reports/ })).queryByText("Record only")).toBeNull();
});

it("shows a file named like a raw key's Base64 beside the raw key it spells", async () => {
  mockContentsPages({ "": { ...children([child("gA=="), child("\uFFFD", { key_base64: "gA==" })]), listing: { observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", coverage: "full" } } });
  renderExplorer({ search: { view: "contents" } });
  await screen.findByText(/^inventory of /);

  expect(screen.getByRole("button", { name: "Register gA==" })).toBeTruthy();
  expect(within(screen.getByRole("row", { name: /\uFFFD/ })).getByText("Name is not valid text; Varve cannot record it")).toBeTruthy();
});

it("drops the file a raw key's Base64 spells when a reread no longer lists it, keeping the raw key", async () => {
  const listing = { observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", coverage: "full" };
  const pages = { "": { ...children([child("gA=="), child("\uFFFD", { key_base64: "gA==" })]), listing } };
  mockContentsPages(pages);
  const { queryClient } = renderExplorer({ search: { view: "contents" } });
  await screen.findByRole("button", { name: "Register gA==" });

  pages[""] = { ...children([child("a-new"), child("\uFFFD", { key_base64: "gA==" })]), listing };
  await queryClient.refetchQueries();
  await screen.findByRole("button", { name: "Register a-new" });

  expect(screen.queryByRole("button", { name: "Register gA==" })).toBeNull();
  expect(screen.queryByRole("row", { name: /gA==/ })).toBeNull();
  const raw = screen.getByRole("row", { name: /\uFFFD/ });
  expect(within(raw).getByText("Name is not valid text; Varve cannot record it")).toBeTruthy();
  expect(within(raw).queryByRole("button", { name: /^Register/ })).toBeNull();
  expect(within(screen.getByRole("row", { name: /a-new/ })).getByRole("button", { name: "Register a-new" })).toBeTruthy();
});

it("keeps registered paths a live listing did not return as Record only rows once the level is loaded", async () => {
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (!url.pathname.includes("/children")) return new Response(JSON.stringify(pathRow()), { status: 200 });
    if (url.searchParams.get("view") === "registered") {
      return new Response(JSON.stringify(children([child("reports", { registered: true }), child("gone", { registered: true })])), { status: 200 });
    }
    return new Response(JSON.stringify({ ...children([child("reports", { navigable: true, type: "directory" })]), listing: { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z" } }), { status: 200 });
  }));
  renderExplorer();
  fireEvent.click(await screen.findByRole("button", { name: "List this folder live" }));
  await screen.findByText(/^read live, /);

  const gone = await screen.findByRole("row", { name: /gone/ });
  expect(within(gone).getByText("Record only")).toBeTruthy();
  expect(screen.getAllByRole("row", { name: /reports/ })).toHaveLength(1);
  expect(within(screen.getByRole("row", { name: /reports/ })).queryByText("Record only")).toBeNull();
});

it("adds a listed Filesystem entry's apparent size as a column from the Columns menu, kept per browser and off by default", async () => {
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (url.pathname.includes("/children")) {
      if (url.searchParams.get("view") === "registered") return new Response(JSON.stringify(children()), { status: 200 });
      return new Response(JSON.stringify({ ...children([child("sparse.bin", { listing_exact: { bytes: 209_715_200, allocated_bytes: 16_384, modified_at: null } })]), listing: { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", source: "inventory" } }), { status: 200 });
    }
    return new Response(JSON.stringify(pathRow({ kind: "directory", coverage: "full", observed_at: "2026-09-18T10:00:00Z", current_through: "2026-09-18T10:00:00Z", stats: { count: 1, bytes: 209_715_200, allocated_bytes: 16_384, modified_at: null } })), { status: 200 });
  }));
  renderExplorer({ search: { view: "contents" } });

  const row = await screen.findByRole("row", { name: /sparse\.bin/ });
  const header = () => screen.getAllByRole("columnheader").map((cell) => cell.textContent);
  expect(header()).not.toContain("Apparent size");
  expect(within(row).getAllByRole("cell")[3].textContent).toBe("16.0 KiB");

  fireEvent.click(screen.getByRole("button", { name: "Columns" }));
  fireEvent.click(within(await screen.findByRole("menu", { name: "Columns" })).getByRole("menuitemcheckbox", { name: "Apparent size" }));
  await waitFor(() => expect(header()).toContain("Apparent size"));
  // The space on disk still leads; the length follows it in its own column and on the phone line.
  const cells = within(screen.getByRole("row", { name: /sparse\.bin/ })).getAllByRole("cell");
  expect(cells.slice(3, 5).map((cell) => cell.textContent)).toEqual(["16.0 KiB", "200.0 MiB"]);
  expect(screen.getByRole("row", { name: /sparse\.bin/ }).querySelector(".contents-mobile-facts")?.textContent).toContain("Apparent size: 200.0 MiB");
  expect(window.localStorage.getItem("varve.list.apparentSize")).toBe("true");
});

it("states space on disk beside the size of a listed file and of a registered folder", async () => {
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (url.pathname.includes("/children")) {
      if (url.searchParams.get("view") === "registered") return new Response(JSON.stringify(children()), { status: 200 });
      return new Response(JSON.stringify({ ...children([child("one-byte.dat", { listing_exact: { bytes: 1, allocated_bytes: 4096, modified_at: null } })]), listing: { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", source: "inventory" } }), { status: 200 });
    }
    if (url.pathname.includes("/prefixes/one-byte.dat")) return new Response(JSON.stringify({ error: { code: "PATH_NOT_REGISTERED", message: "not registered" } }), { status: 404 });
    return new Response(JSON.stringify(pathRow({ kind: "directory", coverage: "full", observed_at: "2026-09-18T10:00:00Z", current_through: "2026-09-18T10:00:00Z", stats: { count: 3, bytes: 2048, allocated_bytes: 12288, modified_at: null } })), { status: 200 });
  }));
  const user = userEvent.setup();
  renderExplorer({ search: { view: "contents" } });

  const row = await screen.findByRole("row", { name: /one-byte\.dat/ });
  expect(row.querySelector(".contents-number [title]")?.getAttribute("title")).toBe("From the listing · On disk: 4.0 KiB · Apparent size: 1 B");
  await user.click(within(row).getByRole("button", { name: "Details for one-byte.dat" }));
  const listed = within(await screen.findByRole("dialog")).getByLabelText("Listed facts");
  expect(within(listed).getByText("On disk").parentElement?.textContent).toBe("On disk4.0 KiB From the listing");
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  // A root's figures are its header line's; its Registered card keeps when it was registered.
  const card = await about();
  expect(within(card).queryByText("On disk")).toBeNull();
  expect(card.querySelector(".registered-when")?.textContent).toMatch(/^registered \d/);
  expect(screen.getByRole("region", { name: "Current Filesystem path" }).textContent).toContain("12.0 KiB");
});

it("shows a listed Filesystem entry's two sizes in its Size cell, labeled, and a dash for space on disk it does not know", async () => {
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (url.pathname.includes("/children")) {
      if (url.searchParams.get("view") === "registered") return new Response(JSON.stringify(children()), { status: 200 });
      return new Response(JSON.stringify({ ...children([
        child("one-byte.dat", { listing_exact: { bytes: 1, allocated_bytes: 4096, modified_at: null } }),
        child("reports", { type: "directory", listing_stats: { count: 3, bytes: 2048, allocated_bytes: null, modified_at: null } }),
      ]), listing: { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", source: "inventory" } }), { status: 200 });
    }
    return new Response(JSON.stringify(pathRow({ kind: "directory", coverage: "full", observed_at: "2026-09-18T10:00:00Z", current_through: "2026-09-18T10:00:00Z", stats: { count: 3, bytes: 2049, allocated_bytes: 4096, modified_at: null } })), { status: 200 });
  }));
  renderExplorer({ search: { view: "contents" } });

  const file = within(await screen.findByRole("row", { name: /one-byte\.dat/ })).getAllByRole("cell");
  expect(file[3].textContent).toBe("4.0 KiB");
  const folder = within(screen.getByRole("row", { name: /reports/ })).getAllByRole("cell");
  expect(folder[3].textContent).toBe("—");
  expect(folder[3].querySelector("[title]")?.getAttribute("title")).toBe("From the listing · On disk: unavailable · Apparent size: 2.0 KiB");
});

it("shows a listed Filesystem folder's known space on disk when its length is unknown", async () => {
  const wire = v1Wire(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (url.pathname.includes("/children")) {
      if (url.searchParams.get("view") === "registered") return new Response(JSON.stringify(children()), { status: 200 });
      return new Response(JSON.stringify({ ...children([
        child("reports", { type: "directory", listing_stats: { count: 3, bytes: 0, allocated_bytes: 4096, modified_at: null } }),
      ]), listing: { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", source: "inventory" } }), { status: 200 });
    }
    return new Response(JSON.stringify(pathRow({ kind: "directory", coverage: "full", observed_at: "2026-09-18T10:00:00Z", current_through: "2026-09-18T10:00:00Z", stats: { count: 3, bytes: 0, allocated_bytes: 4096, modified_at: null } })), { status: 200 });
  }));
  // The fixture rows cannot state an unknown length, so the listing's is cleared on the wire.
  vi.stubGlobal("fetch", async (input: string | URL | Request, init?: RequestInit) => {
    const answer = await wire(input, init);
    if (!new URL(String(input), "http://varve.test").pathname.endsWith("/entries")) return answer;

    const page = await answer.json() as EntryPage;
    return Response.json({ ...page, items: page.items.map((entry) => entry.subtree ? { ...entry, subtree: { ...entry.subtree, size_bytes: null } } : entry) });
  });
  renderExplorer({ search: { view: "contents" } });

  const folder = within(await screen.findByRole("row", { name: /reports/ })).getAllByRole("cell");
  expect(folder[3].textContent).toBe("4.0 KiB");
});

it("leaves the tags an unregistered entry inherits off its row and shows them, read only, in its inspector", async () => {
  window.localStorage.setItem("varve.list.showTags", "true");
  const inherited = { project: { value: "atlas", inherited: true, inherited_from: "" } };
  stubFetch(vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (url.pathname.includes("/children")) {
      if (url.searchParams.get("view") === "registered") return Response.json(children());
      return Response.json({ ...children([child("one-byte.dat", { listing_exact: { bytes: 1, modified_at: null }, effective_tags: inherited })]), listing: { coverage: "full", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", source: "inventory" } });
    }
    if (url.pathname.includes("/prefixes/one-byte.dat")) return Response.json({ error: { code: "PATH_NOT_REGISTERED", message: "not registered" } }, { status: 404 });
    return Response.json(pathRow());
  }));
  const user = userEvent.setup();
  renderExplorer({ search: { view: "contents" } });

  const row = await screen.findByRole("row", { name: /one-byte\.dat/ });
  // The project is set on the root, so it shows at the root's own row, not on every entry below it.
  expect(row.querySelector(".tag-chip")).toBeNull();
  await user.click(within(row).getByRole("button", { name: "Details for one-byte.dat" }));
  const dialog = await screen.findByRole("dialog");
  const tags = within(dialog).getByRole("region", { name: /^Tags/ });
  expect(tags.textContent).toContain("atlas");
  expect(within(tags).queryByRole("button")).toBeNull();
});

it("shows no retained folder figures in a live listing", async () => {
  mockReads(pathRow(), [child("reports", { registered: true, type: "directory", kind: "directory", coverage: "full", observed_at: "2026-09-18T10:00:00Z", current_through: "2026-09-18T10:00:00Z", stats: { count: 8, bytes: 2048, modified_at: "2026-09-18T09:00:00Z" } })]);
  renderExplorer();
  fireEvent.click(await screen.findByRole("button", { name: "List this folder live" }));
  expect(await screen.findByText("To see folder totals here, use a saved listing.")).toBeTruthy();
  const row = await screen.findByRole("row", { name: /reports/ });
  expect(within(row).getAllByRole("cell").slice(3, -1).map((cell) => cell.textContent)).toEqual(["—", "—", "—"]);
});

it("lets the source line wrap at phone width, and says a row's newer refresh in its About", async () => {
  const { readFileSync } = await vi.importActual<{ readFileSync(path: URL, encoding: "utf8"): string }>("node:fs");
  const { URL: NodeURL } = await vi.importActual<{ URL: typeof URL }>("node:url");
  const css = readFileSync(new NodeURL("../design.css", import.meta.url), "utf8");
  const phone = /@media \(max-width: 599px\) \{\n {2}\.contents-table \{[\s\S]*?\n\}/.exec(css)?.[0] ?? "";
  expect(phone).toContain(".contents-source-end { flex-wrap: wrap; white-space: normal; }");

  mockReads(pathRow(), [child("reports", { registered: true, type: "directory", kind: "directory", coverage: "full", observed_at: "2026-09-19T09:00:00Z", current_through: "2026-09-19T09:00:00Z", listing_stats: { count: 1, bytes: 25, modified_at: null }, stats: { count: 8, bytes: 2048, modified_at: null } })]);
  renderExplorer({ search: { view: "contents" } });
  const note = await screen.findByRole("button", { name: "Newer refresh of this path" });
  expect(note.closest(".contents-note")?.closest("td")?.classList.contains("contents-about")).toBe(true);
});

it("gives a name the width that bookmarks alone leave, and its whole text in its hover", async () => {
  const { readFileSync } = await vi.importActual<{ readFileSync(path: URL, encoding: "utf8"): string }>("node:fs");
  const { URL: NodeURL } = await vi.importActual<{ URL: typeof URL }>("node:url");
  const css = readFileSync(new NodeURL("../design.css", import.meta.url), "utf8");
  const wordless = ".contents-table[data-inside]:not(:has(td.contents-about > :not(.contents-register, .row-mark)))";
  expect(css).toContain(`${wordless} td.contents-name, .contents-table[data-inside][data-no-about] td.contents-name { width: 100%; }`);
  expect(css).toContain(`${wordless} td.contents-about { width: 1%; }`);

  const folder = "a-very-long-folder-name-that-keeps-going";
  mockReads(pathRow(), [child(folder, { type: "directory", kind: "directory" }), child("notes-of-the-whole-season.txt", { type: "file", kind: "file" })]);
  renderExplorer({ search: { view: "contents" } });
  expect((await screen.findByRole("link", { name: `Open path ${folder}` })).title).toBe(`${folder}/`);
  expect(screen.getByRole("row", { name: /notes-of/ }).querySelector<HTMLElement>(".path-link")?.title).toBe("notes-of-the-whole-season.txt");
});

it("shows a name with a direction override as the command line prints it, and links the name itself", async () => {
  mockReads(pathRow(), [
    child("run\u202egnp.d", { type: "directory", kind: "directory" }),
    child("rtl\u202egnp.exe", { type: "file", kind: "file" }),
  ]);
  renderExplorer({ search: { view: "contents" } });

  const folder = await screen.findByText("run\\u{202E}gnp.d/");
  expect(folder.closest("a")?.getAttribute("href")).toContain("run%E2%80%AEgnp.d");
  expect(folder.closest("a")?.title).toBe("run\\u{202E}gnp.d/");
  expect(screen.getByText("rtl\\u{202E}gnp.exe")).toBeTruthy();
  expect(document.body.textContent).not.toContain("\u202e");
});

it("opens a loaded newer descendant beside its unchanged inventory figure", async () => {
  const measured = child("reports/daily", { registered: true, kind: "directory", coverage: "full", observed_at: "2026-09-19T09:00:00Z", current_through: "2026-09-19T09:00:00Z", stats: { count: 8, bytes: 2048, allocated_bytes: 8192, modified_at: null } });
  stubFetch(async (input) => {
    const url = new URL(String(input), "http://varve.test");
    if (url.searchParams.get("view") === "registered") return Response.json(children([measured]));
    if (url.searchParams.get("view") === "contents") return Response.json({
      ...children([child("reports", { type: "directory", listing_stats: { count: 1, bytes: 25, allocated_bytes: 4096, modified_at: null } })]),
      listing: { source: "inventory", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", coverage: "full" },
    });
    return Response.json(pathRow({ ...measured }));
  });
  renderExplorer({ search: { view: "contents" } });
  const row = await screen.findByRole("row", { name: /reports/ });
  const newer = await within(row).findByRole("button", { name: "Newer refresh inside: daily" });
  expect(within(row).getAllByRole("cell")[3].textContent).toBe("4.0 KiB");
  fireEvent.click(newer);
  expect(await screen.findByRole("dialog")).toBeTruthy();
});

it("marks a listed row whose own measurement is newer than the listing, beside its unchanged inventory figure", async () => {
  const measured = { registered: true, kind: "directory" as const, coverage: "full" as const, observed_at: "2026-09-19T09:00:00Z", current_through: "2026-09-19T09:00:00Z", stats: { count: 3, bytes: 5242880, allocated_bytes: 8192, modified_at: null } };
  stubFetch(async (input) => {
    const url = new URL(String(input), "http://varve.test");
    if (url.searchParams.get("view") === "registered") return Response.json(children([]));
    if (url.searchParams.get("view") === "contents") return Response.json({
      ...children([
        child("run-1", { ...measured, type: "directory", listing_stats: { count: 1, bytes: 25, allocated_bytes: 4096, modified_at: null } }),
        child("run-0", { ...measured, observed_at: "2026-09-17T09:00:00Z", current_through: "2026-09-17T09:00:00Z", type: "directory", listing_stats: { count: 1, bytes: 25, allocated_bytes: 4096, modified_at: null } }),
      ]),
      listing: { source: "inventory", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", coverage: "full" },
    });
    return Response.json(pathRow());
  });
  renderExplorer({ search: { view: "contents" } });
  const row = await screen.findByRole("row", { name: /run-1/ });
  const newer = await within(row).findByRole("button", { name: "Newer refresh of this path" });
  expect(within(row).getAllByRole("cell")[3].textContent).toBe("4.0 KiB");
  expect(within(screen.getByRole("row", { name: /run-0/ })).queryByRole("button", { name: /Newer refresh/ })).toBeNull();
  fireEvent.click(newer);
  expect(await screen.findByRole("dialog")).toBeTruthy();
});

it("marks no newer refresh on a row whose measurement a refresh wrote into the inventory listed", async () => {
  const listed = "inv_d6jd41gfctc5g3p2m7j0";
  const measured = { registered: true, kind: "directory" as const, coverage: "full" as const, observed_at: "2026-09-19T09:00:00Z", current_through: "2026-09-19T09:00:00Z", stats: { count: 3, bytes: 5242880, modified_at: null } };
  stubFetch(async (input) => {
    const url = new URL(String(input), "http://varve.test");
    if (url.searchParams.get("view") === "registered") return Response.json(children([]));
    if (url.searchParams.get("view") === "contents") return Response.json({
      ...children([
        child("run-1", { ...measured, observation_inventory_id: listed, type: "directory", listing_stats: { count: 3, bytes: 5242880, modified_at: null } }),
        child("run-2", { ...measured, observation_inventory_id: "inv_00000000000000000000", type: "directory", listing_stats: { count: 1, bytes: 25, modified_at: null } }),
      ]),
      listing: { source: "inventory", inventory_id: listed, observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", coverage: "full" },
    });
    return Response.json(pathRow());
  });
  renderExplorer({ search: { view: "contents" } });
  const other = await screen.findByRole("row", { name: /run-2/ });
  expect(await within(other).findByRole("button", { name: "Newer refresh of this path" })).toBeTruthy();
  expect(within(screen.getByRole("row", { name: /run-1/ })).queryByRole("button", { name: /Newer refresh/ })).toBeNull();
});

it("offers an inventory import from the registered paths when no inventory is in use", async () => {
  mockReads(pathRow(), [child("reports", { registered: true })]);
  renderExplorer();
  expect(await screen.findByText("No inventory in use.")).toBeTruthy();
  expect(screen.getByRole("link", { name: "Import inventory" }).getAttribute("href")).toBe("/inventories/work#inventory-import-title");
  expect(screen.getByRole("list", { name: "Files list" })).toBeTruthy();
});

it("names what refreshing a registered path updated", async () => {
  vi.spyOn(Date, "now").mockReturnValue(new Date("2026-08-28T12:00:00Z").valueOf());
  stubRefresh("reports");
  renderExplorer({ relativePath: "reports" });
  fireEvent.click(await screen.findByRole("button", { name: "Refresh" }));
  const receipt = await screen.findByText(/Registered paths: 1 updated, 0 unchanged\./);
  const time = receipt.querySelector("time")?.textContent;
  expect(time).toMatch(/^.+ ago$/);
  expect(receipt.textContent).toBe("Refreshed live · 3d ago. Registered paths: 1 updated, 0 unchanged. Overview reads the inventory in use. Contents reads it by default and can read storage live when live listing is available.");
});

it("explains missing folder totals once when Browse reaches the multi-name limit", async () => {
  const listing = { source: "inventory", observed_at: "2026-11-09T20:00:00Z", current_through: "2026-11-09T20:00:00Z", coverage: "full" };
  stubFetch(vi.fn(async (input: string | URL | Request) => Response.json(String(input).includes("/children")
    ? { ...children([child("empty", { type: "directory" }), child("holds-links", { type: "directory" })]), listing, warnings: [{ code: "multi_name_limit", count: 2 }] }
    : pathRow({ path: "" }))));

  renderExplorer({ search: { view: "contents" } });

  const sentence = "Folder totals are missing because this read reached its limit on files with several names.";
  expect(await screen.findByText(sentence)).toBeTruthy();
  expect(screen.getAllByText(sentence)).toHaveLength(1);
  expect(screen.getByRole("link", { name: "Open path empty" })).toBeTruthy();
  expect(screen.getByRole("link", { name: "Open path holds-links" })).toBeTruthy();
});

function renderImportedTree(path: string) {
  const inventoryID = "inv_00000000000000000001";
  const observedAt = "2026-11-30T03:10:00Z";
  const subtree = { file_count: 1, size_bytes: 12, allocated_bytes: 4096 };
  const overview = {
    ...rootUsage(filesystemID, subtree, inventoryID, observedAt),
    kind: "directory",
    coverage: "truncated",
    direct: { file_count: null, size_bytes: null, allocated_bytes: null, estimated_storage_cost: null },
  };
  const imported = {
    ...archiveExternal,
    id: inventoryID,
    storage_id: filesystemID,
    location: "/listings/work-lab",
    in_use: true,
    scope_prefix: "lab",
    result: { ...archiveExternal.result, ...subtree, listing_finished_at: observedAt },
  };

  vi.stubGlobal("fetch", async (input: string) => {
    const url = new URL(input, "http://varve.test");
    if (url.pathname.endsWith("/entries")) {
      if (path === "sibling") {
        const details = { reason: "outside_prefix", storage_id: filesystemID, inventory_id: inventoryID, scope_prefix: "lab", path };
        return Response.json({ error: { code: "INVENTORY_NOT_USABLE", message: "inventory refused", details } }, { status: 409 });
      }

      return Response.json({
        items: [{ path: "lab", display_name: "lab", kind: "directory", entry: null, subtree: { ...subtree, last_modified_at: null }, registration: null, issue: null }],
        total: null, next_cursor: null, warnings: [],
        listing: { source: "inventory", inventory_id: inventoryID, observed_at: observedAt, current_through: observedAt, coverage: "truncated" },
      });
    }

    if (url.pathname.endsWith(`/inventories/${inventoryID}`)) return Response.json(imported);
    if (url.pathname.endsWith("/usage")) return Response.json(overview);

    return Response.json({ error: { code: "NOT_FOUND", message: "no answer" } }, { status: 404 });
  });

  renderExplorer({ relativePath: path, search: { view: "contents" } });
}

it("shows the scoped inventory's one leading row and lower-bound total above its prefix", async () => {
  renderImportedTree("");

  expect(await screen.findByText("Inventory covers work:lab")).toBeTruthy();
  const contents = within(screen.getByRole("table", { name: "Files" }));
  expect(contents.getAllByRole("row")).toHaveLength(2);
  expect(contents.getByRole("link", { name: "Open path lab" }).getAttribute("href")).toContain("/lab");
  expect(await screen.findByText("Storage total: ≥1 file · ≥4.0 KiB on disk")).toBeTruthy();
});

it("links to the imported prefix from an outside path without showing a total or empty folder", async () => {
  renderImportedTree("sibling");

  expect(await screen.findByText("Not covered by this inventory")).toBeTruthy();
  expect(screen.getByRole("link", { name: "Open work:lab" }).getAttribute("href")).toContain("/lab");
  expect(screen.queryByText(/Storage total|No files/)).toBeNull();
  expect(screen.queryByRole("table", { name: "Files" })).toBeNull();
});

it("lists a Bucket level too large to sort by size by name, and sizes a prefix the listing left unsized on request", async () => {
  const user = userEvent.setup();
  const entry = { raw_key: null, issue: null, raw_link_target: null, registration: null, effective_tags: {} };
  const listing = { source: "inventory", inventory_id: "inv_d6jf8q0fctc5g3p2m7k0", observed_at: "2026-09-18T09:00:00Z", current_through: "2026-09-18T09:00:00Z", coverage: "full" } as const;
  const prefix = (name: string) => ({ ...entry, path: name, display_name: name, kind: "prefix" as const, entry: null, subtree: null });
  const pages: Record<string, EntryPage> = {
    "": {
      path: "",
      items: [
        { ...entry, path: "empty/", display_name: "empty/", kind: "prefix", entry: null, subtree: { file_count: 2, size_bytes: 0, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 0, last_modified_at: null } },
        prefix("gone/"),
        prefix("huge/"),
        prefix("logs/"),
        { ...prefix("raw/"), path: null, display_name: "r\uFFFD/", raw_key: "cv8v" },
      ],
      total: null, next_cursor: "next", hidden_automatic_count: 0, listing, warnings: [{ code: "not_summed", count: 4 }],
    },
    next: { path: "", items: [prefix("more/")], total: null, next_cursor: null, hidden_automatic_count: 0, listing, warnings: [{ code: "not_summed", count: 1 }] },
  };
  const orders: (string | null)[] = [];
  const sized: string[] = [];
  const wire = v1Wire((input) => Response.json(String(input).includes("/children") ? children() : pathRow({ storage_id: bucketID })));
  vi.stubGlobal("fetch", (input: string | URL | Request, init?: RequestInit) => {
    const url = new URL(String(input), "http://varve.test");
    if (url.pathname.endsWith("/entries") && url.searchParams.get("source") === "inventory") {
      orders.push(url.searchParams.get("sort"));
      if (url.searchParams.get("sort") !== null) {
        return Response.json({ error: { code: "SORT_READ_LIMIT", message: "too many objects", details: { field: "sort", limit_files: 1000000, reason: "files" }, request_id: null } }, { status: 422 });
      }
      return Response.json(pages[url.searchParams.get("cursor") ?? ""]);
    }
    if (url.pathname.endsWith("/usage") && url.searchParams.get("depth") === "0") {
      const path = url.searchParams.get("path") ?? "";
      sized.push(path);
      if (path === "huge/") return Response.json({ error: { code: "INVENTORY_REQUIRED", message: "too large", details: { reason: "too_large" }, request_id: null } }, { status: 422 });
      return Response.json({ inventory_id: path === "gone/" ? "inv_d6jf8q0fctc5g3p2m7zz" : listing.inventory_id, coverage: "full", subtree: { file_count: 3, size_bytes: 2048, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 0, last_modified_at: null } });
    }
    return wire(input, init);
  });
  const { router } = renderExplorer({ kind: "bucket", resource: { id: bucketID, slug: "archive" }, search: { view: "contents" } });

  const table = await screen.findByRole("table", { name: "Files" });
  const row = (name: RegExp) => within(table).getByRole("row", { name });
  const logs = await within(table).findByRole("row", { name: /logs/ });
  expect(orders).toEqual(["size", null]);
  expect(screen.getByRole("columnheader", { name: /Name/ }).getAttribute("aria-sort")).toBe("ascending");
  expect(within(logs).getAllByText(/not summed/).length).toBeGreaterThan(0);
  expect(within(row(/empty/)).queryByText(/not summed/)).toBeNull();
  expect(within(row(/r\uFFFD/)).queryByRole("button", { name: /^Size/ })).toBeNull();

  await user.click(screen.getByRole("button", { name: "Load more" }));
  await within(table).findByRole("row", { name: /more/ });
  expect(screen.getByText("5 key prefixes here are not summed: too large to sum for this listing. Sum one to see its totals.")).toBeTruthy();
  expect(orders).toEqual(["size", null, null]);

  await user.click(within(logs).getAllByRole("button", { name: /^Sum logs/ })[0]);
  await waitFor(() => expect(logs.textContent).toContain("2.0 KiB"));
  await user.click(within(row(/huge/)).getAllByRole("button", { name: /^Sum huge/ })[0]);
  await waitFor(() => expect(row(/huge/).textContent).toContain("too large to sum here"));
  await user.click(within(row(/gone/)).getAllByRole("button", { name: /^Sum gone/ })[0]);
  await waitFor(() => expect(row(/gone/).textContent).toContain("inventory changed"));
  expect(sized).toEqual(["logs/", "huge/", "gone/"]);

  // The order by size, asked for by its heading, is named in the address and refused with a way back.
  const sizeHeading = within(table).getAllByRole("columnheader").find((heading) => heading.textContent?.endsWith("Size"));
  await user.click(within(sizeHeading!).getByRole("button"));
  await waitFor(() => expect((router.state.location.search as { sort?: string }).sort).toBeDefined());
  expect(await screen.findByText(/too many files to sum its entries for a sort/)).toBeTruthy();
});
