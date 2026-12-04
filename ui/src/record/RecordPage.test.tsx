import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { TooltipProvider } from "../components/ui/tooltip";
import { parseRecordSearch, recordHref, type RecordSearch } from "../navigation";
import { archive, Failure, labbox, work } from "../test/v1";
import { directory, fakeRecordAPI, lab, recordStory, registered, type RecordAPIOptions } from "../test/v1-record";
import type { Path } from "../api/v1/paths";
import type { PathGroupValue } from "./model";
import { RecordPage, type RecordMachineScope, type RecordScope } from "./RecordPage";

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

type Render = RecordAPIOptions & { basis?: "partition" | "mixed"; machine?: RecordMachineScope; partlyCounted?: boolean; paths?: Path[]; scope?: RecordScope; search?: RecordSearch; staleTime?: number };

/** GroupAnswer is what answerGroupsWith may change of a grouped answer's group. */
type GroupAnswer = { basis: string; values: PathGroupValue[] };

/** answerGroupsWith answers every grouped query with each group changed by `change`, for a rule the record story does not use. */
function answerGroupsWith(change: (group: GroupAnswer) => void) {
  const served = vi.mocked(fetch).getMockImplementation()!;
  vi.stubGlobal("fetch", vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const reply = await served(input, init);
    if (String(input).split("?", 1)[0] !== "/api/v1/paths/query") return reply;

    const body = await reply.json() as { groups?: Record<string, GroupAnswer> };
    for (const group of Object.values(body.groups ?? {})) change(group);
    return Response.json(body, { status: reply.status });
  }));
}

function renderRecord({ basis, machine, partlyCounted = false, paths, scope, search = {}, staleTime = 0, ...options }: Render = {}) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: vi.fn() });
  const api = fakeRecordAPI(paths, options);
  // Counted under `basis`, or with every value's paths partly counted.
  if (basis) answerGroupsWith((group) => { group.basis = basis; });
  if (partlyCounted) answerGroupsWith((group) => group.values.forEach((value) => { value.truncated_count = 1; }));
  const root = createRootRoute();
  const index = createRoute({
    getParentRoute: () => root,
    path: "/",
    validateSearch: parseRecordSearch,
    component: () => <RecordPage machine={machine} now={() => Date.parse("2026-11-26T12:00:00Z")} scope={scope} search={index.useSearch()} />,
  });
  const router = createRouter({ routeTree: root.addChildren([index]), history: createMemoryHistory({ initialEntries: [recordHref(search)] }) });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime } } });
  render(<QueryClientProvider client={queryClient}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

  return { ...api, router };
}

async function recordList() {
  return screen.findByRole("list", { name: "Registered path list" });
}

function rowNames() {
  return within(screen.getByRole("list", { name: "Registered path list" })).getAllByRole("listitem")
    .map((item) => item.querySelector("[data-description]")?.textContent ?? item.querySelector(".path-link bdi")?.textContent ?? "");
}

async function openPicker() {
  fireEvent.click(screen.getByRole("button", { name: "Filter" }));
  return screen.findByRole("dialog", { name: "Filter registered paths" });
}

it("lists the whole record from one query, each path led by its machine and storage", async () => {
  const { listQueries, unexpected } = renderRecord();

  const list = await recordList();
  expect(rowNames()).toHaveLength(4);
  expect(listQueries()[0]).toEqual({ filter: {}, sort: "path", direction: "asc", limit: 200 });
  const atlas = within(list).getAllByRole("listitem").find((item) => item.textContent?.includes("Atlas: retrieval experiments"))!;
  expect(atlas.textContent).toContain("devbox");
  expect(atlas.textContent).toContain("work");
  const scratch = within(list).getAllByRole("listitem").find((item) => item.textContent?.includes("scratch"))!;
  expect(scratch.textContent).toContain("labbox");
  expect(unexpected).toEqual([]);
});

it("reads only the v1 routes", async () => {
  const { fetcher } = renderRecord();

  await recordList();
  await screen.findByRole("group", { name: "Filter by project" });
  expect(fetcher.mock.calls.map(([input]) => String(input)).every((address) => address.startsWith("/api/v1/"))).toBe(true);
});

it("narrows a location to its storage and path, and leaves its own row out of the list and the total", async () => {
  const scope: RecordScope = { base: "/s/work/atlas", path: "atlas", selfRegistered: true, storageID: work.id, kind: "directory", coverage: "full", registeredAt: recordStory[0].registered_at, tags: { project: { value: "atlas", inherited_from: null }, kind: { value: "run", inherited_from: null } } };
  const { listQueries } = renderRecord({ scope });

  await recordList();
  expect(listQueries()[0].filter).toEqual({ storage_ids: [work.id], under_path: "atlas" });
  expect(rowNames()).toEqual(["runs/42"]);
  await waitFor(() => expect(screen.getByTestId("record-header-band").getAttribute("data-total")).toBe("1"));
});

it("lists a machine's page from the storage it names", async () => {
  const { listQueries } = renderRecord({ machine: { base: "/s/labbox", storageIDs: [lab.id] } });

  await recordList();
  expect(listQueries()[0].filter).toEqual({ storage_ids: [lab.id] });
  expect(rowNames()).toEqual(["scratch"]);
});

it("sends the URL's filters as the query's filter", async () => {
  const { listQueries } = renderRecord({ search: { "t.project": "atlas", "dt.kind": "run", refresh: "unrefreshed,missing", missing: "owner", size: "1024..", q: "atlas runs" } });

  await screen.findByText(/No paths match these filters|Registered paths/);
  await waitFor(() => expect(listQueries().at(-1)?.filter?.terms).toEqual(["atlas", "runs"]));
  expect(listQueries().at(-1)?.filter).toEqual({
    terms: ["atlas", "runs"],
    effective_tags: { project: ["atlas"] },
    tags: { kind: ["run"] },
    missing_tags: ["owner"],
    observation_status: ["never", "absent"],
    size_bytes: { gte: 1024 },
  });
});

it("states the term limit instead of sending a search the server would refuse", async () => {
  const { listQueries } = renderRecord({ search: { q: Array.from({ length: 33 }, (_, index) => `w${index}`).join(" ") } });

  expect(await screen.findByText("Search with at most 32 words.")).toBeTruthy();
  expect(listQueries().every((query) => !query.filter?.terms)).toBe(true);
});

it("checks search term length in Unicode characters", async () => {
  const term = "𐐀".repeat(256);
  const { listQueries, router } = renderRecord({ search: { q: term } });

  await waitFor(() => expect(listQueries().at(-1)?.filter?.terms).toEqual([term]));
  router.history.push(recordHref({ q: term + "𐐀" }));
  expect(await screen.findByText("Search words can be at most 256 characters each.")).toBeTruthy();
});

it("adds one history entry for a typed search, so Back returns to the list before it", async () => {
  const user = userEvent.setup();
  const { router } = renderRecord();

  await recordList();
  await user.type(screen.getByRole("textbox", { name: "Search paths, descriptions, direct tag values, and attribute keys or string values" }), "atlas");
  await waitFor(() => expect(router.state.location.search.q).toBe("atlas"));
  expect(router.history.length).toBe(2);
  router.history.back();
  await waitFor(() => expect(router.state.location.search.q).toBeUndefined());
});

it("asks the server for the order chosen in the Sort menu", async () => {
  const user = userEvent.setup();
  const { listQueries, router } = renderRecord();

  await recordList();
  const size = screen.getByRole("button", { name: "Sort by size, largest first" });
  expect(size.textContent).toBe("Size");
  expect(size.getAttribute("title")).toBe("On-disk space for Filesystems, size for Buckets");
  await user.click(screen.getByRole("button", { name: "Sort: Location" }));
  await user.click(await screen.findByRole("menuitemradio", { name: "Largest first" }));
  await waitFor(() => expect(router.state.location.search.sort).toBe("size-desc"));
  await waitFor(() => expect(listQueries()).toEqual(expect.arrayContaining([
    expect.objectContaining({ sort: "size_bytes", direction: "desc", filter: { storage_ids: [archive.id] } }),
    expect.objectContaining({ sort: "allocated_bytes", direction: "desc", filter: { storage_ids: [lab.id, work.id] } }),
  ])));
  expect(rowNames()[0]).toBe("Atlas: retrieval experiments");
});

it("pages with the cursor of the page before and the same query", async () => {
  const { listQueries } = renderRecord({ pageSize: 3 });

  await recordList();
  expect(rowNames()).toHaveLength(3);
  expect(screen.getByText("Showing 3 of 4")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Load more" }));
  await waitFor(() => expect(rowNames()).toHaveLength(4));
  expect(listQueries().at(-1)).toEqual({ ...listQueries()[0], cursor: "c-3" });
  expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
});

it("offers rows of tag values counted by a grouped query of the whole population", async () => {
  const { queries, router } = renderRecord();

  const project = await screen.findByRole("group", { name: "Filter by project" });
  const atlas = await within(project).findByRole("button", { name: /^atlas/ });
  expect(atlas.textContent).toContain("3");
  const grouped = queries.filter((query) => query.group_by?.[0] === "project");
  expect(grouped[0]).toEqual({ filter: {}, include: ["groups"], group_by: ["project", "kind"], group_sort: "path_count", group_limit: 20 });

  fireEvent.click(atlas);
  await waitFor(() => expect(router.state.location.search["t.project"]).toBe("atlas"));
  await waitFor(() => expect(rowNames()).toHaveLength(3));
});

/** fiveKeys are paths carrying five tag keys, so the value rows weigh five candidates and show three. */
const fiveKeys = [
  registered(work, "a", { tags: { project: "atlas", kind: "run", team: "ml", stage: "dev", owner: "ana" }, observation: directory(10, 1) }),
  registered(work, "b", { tags: { project: "atlas", kind: "checkpoint", team: "ml", stage: "prod", owner: "bo" }, observation: directory(20, 2) }),
  registered(archive, "c", { tags: { project: "beta", kind: "run", team: "infra", stage: "dev" }, observation: directory(30, 3) }),
  registered(lab, "d", { tags: { project: "beta", kind: "run", team: "infra", owner: "ana" }, observation: directory(40, 4) }),
];

/** valueRows are the value rows as a person reads them: each key and its buttons' names. */
async function valueRows() {
  const team = await screen.findByRole("group", { name: "Filter by team" });
  await within(team).findByRole("button", { name: /^ml/ });
  return screen.getAllByRole("group", { name: /^Filter by / }).map((row) => [row.getAttribute("aria-label"), ...within(row).getAllByRole("button").map((button) => button.textContent)]);
}

it("asks the home page's candidate keys in one grouped request and draws each row from it", async () => {
  // The browser's client keeps an answer fresh for a while; so does this one.
  const { queries } = renderRecord({ paths: fiveKeys, staleTime: 15_000 });

  expect(await valueRows()).toEqual([
    ["Filter by project", "atlas2", "beta2"],
    ["Filter by kind", "run3", "checkpoint1"],
    ["Filter by team", "infra2", "ml2"],
  ]);
  expect(queries.filter((query) => query.include?.includes("groups"))).toEqual([
    { filter: {}, include: ["groups"], group_by: ["project", "kind", "team", "owner", "stage"], group_sort: "path_count", group_limit: 20 },
  ]);
});

it("after a filter change asks the keys whose filters agree together and a key whose filter differs on its own", async () => {
  const { queries } = renderRecord({ paths: fiveKeys, staleTime: 15_000 });
  const grouped = () => queries.filter((query) => query.include?.includes("groups"));
  await valueRows();
  const before = grouped().length;

  fireEvent.click(within(screen.getByRole("group", { name: "Filter by project" })).getByRole("button", { name: /^atlas/ }));
  // Project leaves out its own filter, so its answer is the one already read; kind and team agree.
  await waitFor(() => expect(grouped().slice(before)).toEqual([
    { filter: { effective_tags: { project: ["atlas"] } }, include: ["groups"], group_by: ["kind", "team"], group_sort: "path_count", group_limit: 20 },
  ]));
  const kind = screen.getByRole("group", { name: "Filter by kind" });
  await waitFor(() => expect(within(kind).getByRole("button", { name: /^run/ }).textContent).toBe("run1"));
  const afterProject = grouped().length;

  fireEvent.click(within(kind).getByRole("button", { name: /^run/ }));
  // Now project, kind and team each leave out a different filter; kind's answer is already read.
  await waitFor(() => expect(grouped().slice(afterProject)).toEqual([
    { filter: { effective_tags: { kind: ["run"] } }, include: ["groups"], group_by: ["project"], group_sort: "path_count", group_limit: 20 },
    { filter: { effective_tags: { project: ["atlas"], kind: ["run"] } }, include: ["groups"], group_by: ["team"], group_sort: "path_count", group_limit: 20 },
  ]));
  expect(await valueRows()).toEqual([
    ["Filter by project", "atlas1", "beta2"],
    ["Filter by kind", "run1", "checkpoint1"],
    ["Filter by team", "ml1"],
  ]);
});

it("omits a shortcut row when the applied filters leave it without choices", async () => {
  renderRecord({ paths: [
    registered(work, "a", { tags: { project: "atlas" } }),
    registered(work, "b", { tags: { project: "beta", team: "ml" } }),
    registered(work, "c", { tags: { project: "beta", team: "infra" } }),
  ], staleTime: 15_000 });

  const team = await screen.findByRole("group", { name: "Filter by team" });
  await within(team).findByRole("button", { name: /^ml/ });
  const project = screen.getByRole("group", { name: "Filter by project" });
  fireEvent.click(within(project).getByRole("button", { name: /^atlas/ }));

  await waitFor(() => expect(screen.queryByRole("group", { name: "Filter by team" })).toBeNull());
});

it("reads a key's values for the picker in a request of its own, as before", async () => {
  const { queries } = renderRecord({ paths: fiveKeys, staleTime: 15_000 });
  await valueRows();

  const picker = await openPicker();
  fireEvent.click(await within(picker).findByRole("option", { name: "team" }));
  await within(picker).findByRole("option", { name: /^Filter to team: ml, 2 registered paths/ });
  expect(queries.filter((query) => query.include?.includes("groups"))).toEqual([
    { filter: {}, include: ["groups"], group_by: ["project", "kind", "team", "owner", "stage"], group_sort: "path_count", group_limit: 20 },
    { filter: {}, include: ["groups"], group_by: ["team"], group_sort: "path_count", group_limit: 1000 },
  ]);
});

it("lists the tag keys in the picker and a key's values with their counts and sizes", async () => {
  const { router } = renderRecord();

  await recordList();
  const picker = await openPicker();
  expect(await within(picker).findByRole("group", { name: "Tags" })).toBeTruthy();
  fireEvent.click(await within(picker).findByRole("option", { name: "project" }));
  const atlas = await within(picker).findByRole("option", { name: /^Filter to project: atlas, 3 registered paths, \d/ });
  expect(within(picker).getByRole("option", { name: /^Filter to project: beta, 1 registered path,/ })).toBeTruthy();
  fireEvent.click(atlas);
  await waitFor(() => expect(router.state.location.search["t.project"]).toBe("atlas"));
});

it("marks a value's size in the picker as a lower bound while some of its paths are partly counted, as Tags does", async () => {
  for (const partlyCounted of [false, true]) {
    renderRecord({ partlyCounted });

    await recordList();
    const picker = await openPicker();
    fireEvent.click(await within(picker).findByRole("option", { name: "project" }));
    const atlas = await within(picker).findByRole("option", { name: /^Filter to project: atlas, 3 registered paths, / });
    // A lower bound rounds down, so it stays one.
    const size = partlyCounted ? "≥207 GiB" : "208 GiB";
    expect(atlas.querySelector(".filter-trailing")?.textContent).toBe(size);
    expect(atlas.getAttribute("aria-label")).toBe(`Filter to project: atlas, 3 registered paths, ${size}`);
    cleanup();
    vi.unstubAllGlobals();
  }
});

it("keeps the tag picker size bounded for a group with a counted unread contribution", async () => {
  const observation = {
    ...directory(3 * 1024 ** 3, 1),
    coverage: "truncated" as const,
    unread_entries_only: 1,
    exclusions: { permission_denied: 0, nested_mount: 0, symlink: 0, over_budget: 0, io_error: 1 },
  };
  const path = registered(work, "atlas", { tags: { project: "atlas" }, observation });
  renderRecord({ paths: [path], partlyCounted: true });

  await recordList();
  const picker = await openPicker();
  fireEvent.click(await within(picker).findByRole("option", { name: "project" }));
  const atlas = await within(picker).findByRole("option", { name: /^Filter to project: atlas, 1 registered path,/ });
  expect(atlas.querySelector(".filter-trailing")?.textContent).toBe("≥3.0 GiB");
});

it("says how a key's value sizes were counted, by the answer's basis, and keeps the subtree sentence where the answer has none", async () => {
  // One test for every basis, so that it fails as a whole when the picker reads no basis.
  const cases = [
    [undefined, "For each value, a path adds the subtree its last refresh measured only if no path above it with the same value has a measurement. A registered file or object adds itself under the same rule. Different values can overlap."],
    ["partition", "Each file is counted once, under the value of its nearest registered path."],
    ["mixed", "On some storage: Each file is counted once, under the value of its nearest registered path. On the rest: For each value, a path adds the subtree its last refresh measured only if no path above it with the same value has a measurement. A registered file or object adds itself under the same rule. Different values can overlap."],
  ] as const;
  for (const [basis, says] of cases) {
    renderRecord({ basis });

    await recordList();
    const picker = await openPicker();
    fireEvent.click(await within(picker).findByRole("option", { name: "project" }));
    await within(picker).findByRole("option", { name: /^Filter to project: atlas, 3 registered paths, \d/ });

    expect(await within(picker).findByText(says)).toBeTruthy();
    cleanup();
    vi.unstubAllGlobals();
  }
});

it("leaves the location's own row out of its key's counts", async () => {
  const scope: RecordScope = { base: "/s/work/atlas", path: "atlas", selfRegistered: true, storageID: work.id, kind: "directory", coverage: "full", stats: { bytes: 214748364800, count: 5310, modified_at: null }, tags: { project: { value: "atlas", inherited_from: null }, kind: { value: "run", inherited_from: null } } };
  renderRecord({ scope });

  await recordList();
  const picker = await openPicker();
  fireEvent.click(await within(picker).findByRole("option", { name: "kind" }));
  expect(await within(picker).findByRole("option", { name: /^Filter to kind: checkpoint, 1 registered path, —$/ })).toBeTruthy();
  expect(within(picker).queryByRole("option", { name: /kind: run/ })).toBeNull();
});

it("shows an unknown owner size after leaving the location out of an inventory group", async () => {
  const ownBytes = 10;
  const childBytes = 2;
  const tags = { owner: "team" };
  const scope: RecordScope = { base: "/s/work/d", path: "d", selfRegistered: true, storageID: work.id };
  renderRecord({ scope, paths: [
    registered(work, "d", { tags }),
    registered(work, "d/sub", { tags }),
  ] });
  answerGroupsWith((group) => {
    group.basis = "partition";
    for (const value of group.values) {
      value.file_count = 2;
      value.size_bytes = ownBytes + childBytes;
      value.unobserved_count = 0;
    }
  });

  await recordList();
  const picker = await openPicker();
  fireEvent.click(await within(picker).findByRole("option", { name: "owner" }));
  const team = await within(picker).findByRole("option", { name: /^Filter to owner: team, 1 registered path/ });
  expect(team.querySelector(".filter-trailing")?.textContent).toBe("—");
});

it("shows a known zero owner size after leaving the location out of an inventory group", async () => {
  const tags = { owner: "team" };
  const scope: RecordScope = { base: "/s/work/d", path: "d", selfRegistered: true, storageID: work.id };
  renderRecord({ scope, paths: [
    registered(work, "d", { tags }),
    registered(work, "d/sub", { tags }),
  ] });
  answerGroupsWith((group) => {
    group.basis = "partition";
    for (const value of group.values) {
      value.file_count = 0;
      value.size_bytes = 0;
      value.allocated_bytes = 0;
      value.unobserved_count = 0;
      value.truncated_count = 0;
    }
  });

  await recordList();
  const picker = await openPicker();
  fireEvent.click(await within(picker).findByRole("option", { name: "owner" }));
  const team = await within(picker).findByRole("option", { name: /^Filter to owner: team, 1 registered path/ });
  expect(team.querySelector(".filter-trailing")?.textContent).toBe("0 B");
});

it("filters by machine with the machine's ID, by Buckets with their storage, and asks nothing for an unknown machine", async () => {
  const user = userEvent.setup();
  const { listQueries, router } = renderRecord();

  await recordList();
  await user.click(await screen.findByRole("button", { name: "Filter by machine" }));
  const menu = await screen.findByRole("menu");
  expect(within(menu).getAllByRole("menuitemradio").map((item) => item.textContent)).toEqual(["All", "devbox (this machine)", "labbox", "Buckets"]);
  await user.click(within(menu).getByRole("menuitemradio", { name: "labbox" }));
  await waitFor(() => expect(router.state.location.search.machine).toBe("labbox"));
  await waitFor(() => expect(listQueries().at(-1)?.filter).toEqual({ machine: { id: labbox.id } }));
  await waitFor(() => expect(rowNames()).toEqual(["scratch"]));

  cleanup();
  const buckets = renderRecord({ search: { machine: "_buckets" } });
  await recordList();
  expect(buckets.listQueries().at(-1)?.filter).toEqual({ storage_ids: [archive.id] });

  cleanup();
  const unknown = renderRecord({ search: { machine: "gone" } });
  expect(await screen.findByText(/No paths match these filters/)).toBeTruthy();
  expect(unknown.listQueries()).toEqual([]);
});

it("shows a failed query with Retry, which asks again", async () => {
  const { listQueries } = renderRecord({ queryFailure: new Failure(501, "NOT_IMPLEMENTED") });

  const alert = await screen.findByText(/The registered record could not be loaded/);
  const asked = listQueries().length;
  fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
  await waitFor(() => expect(listQueries().length).toBe(asked + 1));
});

it("shows first-run guidance for an empty record, with the v1 command that adds storage", async () => {
  renderRecord({ paths: [], storage: [] });

  const guidance = await screen.findByRole("region", { name: "Empty record guidance" });
  expect(within(guidance).getByText("varve storage add /explicit/path")).toBeTruthy();
});

it("renders path, description and tag text as text, never as markup or a link it chooses", async () => {
  const hostile = registered(work, "<img src=x onerror=alert(1)>", { description: "<b>bold</b>", tags: { project: "javascript:alert(1)" }, observation: directory(1, 1) });
  renderRecord({ paths: [hostile] });

  const list = await recordList();
  expect(list.querySelector("img, b")).toBeNull();
  expect(list.textContent).toContain("<b>bold</b>");
  for (const link of list.querySelectorAll("a")) expect(link.getAttribute("href")).not.toMatch(/^javascript:/);
});

it("merges mixed storage size order across server pages using the numbers shown", async () => {
  const fs = (path: string, size: number, allocation: number | null) => {
    const observation = directory(size, 1);
    return registered(work, path, { observation: {
      ...observation,
      subtree: { file_count: 1, size_bytes: size, allocated_bytes: allocation, unsized_files: 0, unmeasured_entries: allocation === null ? 2 : 0, last_modified_at: null },
    } });
  };
  const { listQueries } = renderRecord({ search: { sort: "size-desc" }, pageSize: 1, paths: [
    fs("large-on-disk", 10, 300),
    fs("small-on-disk", 1_000, 100),
    fs("unknown-on-disk", 2_000, null),
    registered(archive, "object", { observation: directory(200, 1) }),
  ] });

  await recordList();
  expect(rowNames()).toEqual(["large-on-disk", "object", "small-on-disk", "unknown-on-disk"]);
  expect([...screen.getByRole("list", { name: "Registered path list" }).querySelectorAll('[data-label="Size"]')].map((cell) => cell.textContent))
    .toEqual(["300 B", "200 B", "100 B", "—"]);
  expect(listQueries().filter((query) => query.sort === "allocated_bytes").map((query) => query.cursor)).toEqual([undefined, "c-1", "c-2"]);
});

it("orders Filesystem picker values by allocated size and shows each group's own bound", async () => {
  const scope: RecordScope = { base: "/s/work/d", path: "d", selfRegistered: false, storageID: work.id };
  renderRecord({ scope, paths: [
    registered(work, "d/one", { tags: { owner: "small" } }),
    registered(work, "d/two", { tags: { owner: "large" } }),
    registered(work, "d/three", { tags: { owner: "unknown" } }),
  ] });
  answerGroupsWith((group) => {
    for (const value of group.values) {
      value.unobserved_count = 0;
      value.size_bytes = value.value === "large" ? 1024 : value.value === "small" ? 16384 : 32768;
      value.allocated_bytes = value.value === "large" ? 8192 : value.value === "small" ? 4096 : null;
      value.truncated_count = value.value === "large" ? 1 : 0;
    }
    group.values.sort((left, right) => (right.size_bytes ?? 0) - (left.size_bytes ?? 0));
  });

  await recordList();
  const picker = await openPicker();
  fireEvent.click(await within(picker).findByRole("option", { name: "owner" }));
  await within(picker).findByRole("option", { name: /^Filter to owner: small/ });
  fireEvent.click(within(picker).getByRole("button", { name: "Size" }));
  await waitFor(() => expect(within(picker).getAllByRole("option", { name: /^Filter to owner:/ })
    .map((item) => item.getAttribute("aria-label"))).toEqual([
    "Filter to owner: large, 1 registered path, ≥8.0 KiB",
    "Filter to owner: small, 1 registered path, 4.0 KiB",
    "Filter to owner: unknown, 1 registered path, —",
  ]));
});
