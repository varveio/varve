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

type Render = RecordAPIOptions & { basis?: "partition" | "mixed"; href?: string; machine?: RecordMachineScope; partlyCounted?: boolean; paths?: Path[]; scope?: RecordScope; search?: RecordSearch; staleTime?: number };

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

/** refuseQueries answers every query whose text holds `fault` as the server refuses a query it cannot read. */
function refuseQueries(fault: string, message: string, start: number, end: number) {
  const served = vi.mocked(fetch).getMockImplementation()!;
  vi.stubGlobal("fetch", vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const body = typeof init?.body === "string" ? JSON.parse(init.body) as { filter?: { query?: string } } : {};
    if (!body.filter?.query?.includes(fault)) return served(input, init);
    return Response.json({ error: { code: "INVALID_REQUEST", message: `filter.query: ${message}`, details: { field: "filter.query", start, end }, request_id: null } }, { status: 400 });
  }));
}

/** renderRecord opens the record page at `href`, else at the address of `search`. */
function renderRecord({ basis, href, machine, partlyCounted = false, paths, scope, search = {}, staleTime = 0, ...options }: Render = {}) {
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
  const router = createRouter({ routeTree: root.addChildren([index]), history: createMemoryHistory({ initialEntries: [href ?? recordHref(search)] }) });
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
  expect(listQueries()[0]).toEqual({ filter: {}, sort: "path", direction: "asc", item_attributes: [], limit: 200 });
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
  expect(listQueries()[0].filter).toEqual({ storage_ids: [work.id], under_path: "atlas", strictly_under: true });
  expect(rowNames()).toEqual(["runs/42"]);
  await waitFor(() => expect(screen.getByTestId("record-header-band").getAttribute("data-total")).toBe("1"));
});

it("lists a machine's page from the storage it names", async () => {
  const { listQueries } = renderRecord({ machine: { base: "/s/labbox", storageIDs: [lab.id] } });

  await recordList();
  expect(listQueries()[0].filter).toEqual({ storage_ids: [lab.id] });
  expect(rowNames()).toEqual(["scratch"]);
});

it("sends the URL's query as the filter's query, the filters outside it as its last terms", async () => {
  const query = "atlas runs project:atlas -owner:* size:>=1KiB";
  const { listQueries } = renderRecord({ search: { q: query, "dt.kind": "run", refresh: "unrefreshed,missing" } });

  await screen.findByText(/No paths match these filters|Registered paths/);
  await waitFor(() => expect(listQueries().at(-1)?.filter).toEqual({ query: `${query} direct:kind:run refresh:never,absent` }));
  expect((screen.getByRole("searchbox", { name: "Search and filter paths" }) as HTMLInputElement).value).toBe(query);
});

it("says the server's message under the bar and selects the part of the query at fault", async () => {
  const query = "a:😀 b OR c";
  renderRecord({ search: { q: query } });
  // The server counts characters: `OR` is characters 6 to 8, UTF-16 units 7 to 9.
  refuseQueries("OR", "OR is not mixed with conditions side by side without parentheses", 6, 8);

  const problem = await screen.findByRole("alert");
  expect(problem.textContent).toBe("OR is not mixed with conditions side by side without parentheses");
  expect(await screen.findByText(/The search cannot be read/)).toBeTruthy();
  const input = screen.getByRole("searchbox", { name: "Search and filter paths" }) as HTMLInputElement;
  expect(input.getAttribute("aria-invalid")).toBe("true");
  fireEvent.click(within(problem).getByRole("button"));
  expect(document.activeElement).toBe(input);
  expect([input.selectionStart, input.selectionEnd]).toEqual([7, 9]);
  expect(input.value.slice(7, 9)).toBe("OR");
});

it("selects the refused part in the bar's own text when the filters' terms put it in parentheses", async () => {
  const query = "café OR b";
  renderRecord({ search: { q: query, "dt.kind": "run" } });
  // The server reads `(café OR b) direct:kind:run`, where `b` is characters 9 to 10.
  refuseQueries("café", "b is not a field (at character 10)", 9, 10);

  const problem = await screen.findByRole("alert");
  expect(problem.textContent).toBe("b is not a field");
  const input = screen.getByRole("searchbox", { name: "Search and filter paths" }) as HTMLInputElement;
  fireEvent.click(within(problem).getByRole("button"));
  expect([input.selectionStart, input.selectionEnd]).toEqual([8, 9]);
});

it("asks nothing with a query the bar cannot split, and says why under it", async () => {
  const { listQueries } = renderRecord({ search: { q: "atlas \\", "dt.kind": "run" } });

  const problem = await screen.findByRole("alert");
  expect(problem.textContent).toBe("a \\ escapes the character after it, and none follows");
  expect(await screen.findByText(/The search cannot be read/)).toBeTruthy();
  expect(listQueries().filter((sent) => sent.filter?.query?.includes("atlas"))).toEqual([]);
  const input = screen.getByRole("searchbox", { name: "Search and filter paths" }) as HTMLInputElement;
  fireEvent.click(within(problem).getByRole("button"));
  expect([input.selectionStart, input.selectionEnd]).toEqual([6, 7]);
});

it("marks a query refused while it is typed without selecting its fault, and selects it on Enter", async () => {
  const user = userEvent.setup();
  renderRecord();
  await recordList();
  refuseQueries("OR", "OR is not mixed with conditions side by side without parentheses", 4, 6);
  const input = screen.getByRole("searchbox", { name: "Search and filter paths" }) as HTMLInputElement;
  await user.type(input, "a b OR c");

  await screen.findByRole("alert");
  expect(input.getAttribute("aria-invalid")).toBe("true");
  expect([input.selectionStart, input.selectionEnd]).toEqual([8, 8]);
  await user.type(input, "{Enter}");
  await waitFor(() => expect([input.selectionStart, input.selectionEnd]).toEqual([4, 6]));
});

it("adds one history entry for a typed search, so Back returns to the list before it", async () => {
  const user = userEvent.setup();
  const { router } = renderRecord();

  await recordList();
  await user.type(screen.getByRole("searchbox", { name: "Search and filter paths" }), "atlas");
  await waitFor(() => expect(router.state.location.search.q).toBe("atlas"));
  expect(router.history.length).toBe(2);
  router.history.back();
  await waitFor(() => expect(router.state.location.search.q).toBeUndefined());
});

it("applies a typed term once its value is there, and Enter applies the text as it stands", async () => {
  const user = userEvent.setup();
  const { listQueries, router } = renderRecord();

  await recordList();
  const input = screen.getByRole("searchbox", { name: "Search and filter paths" });
  await user.type(input, "project:");
  // `project` was free text; `project:` waits for its value.
  await waitFor(() => expect(router.state.location.search.q).toBe("project"));
  await user.type(input, "atlas");
  await waitFor(() => expect(router.state.location.search.q).toBe("project:atlas"));
  await waitFor(() => expect(listQueries().at(-1)?.filter?.query).toBe("project:atlas"));
  await user.type(input, " kind:");
  await waitFor(() => expect(router.state.location.search.q).toBe("project:atlas kind"));
  await user.type(input, "{Enter}");
  await waitFor(() => expect(router.state.location.search.q).toBe("project:atlas kind:"));
});

it("shows one chip for each item of the query: × cuts it from the text, and a term no picker shows is selected in the bar", async () => {
  const user = userEvent.setup();
  const { router } = renderRecord({ search: { q: "-owner:* -stage:tmp (kind:run OR kind:checkpoint) runs" } });

  await screen.findByText(/No paths match these filters|Registered paths/);
  const chips = screen.getByLabelText("Active record filters");
  expect(within(chips).getAllByRole("button", { name: /^Edit filter/ }).map((chip) => chip.textContent)).toEqual(["no owner", "not stage: tmp", "(kind:run OR kind:checkpoint)", "\"runs\""]);

  await user.click(within(chips).getByRole("button", { name: "Edit filter not stage: tmp" }));
  const input = screen.getByRole("searchbox", { name: "Search and filter paths" }) as HTMLInputElement;
  expect(document.activeElement).toBe(input);
  expect(input.value.slice(input.selectionStart!, input.selectionEnd!)).toBe("-stage:tmp");

  await user.click(within(chips).getByRole("button", { name: "Remove filter (kind:run OR kind:checkpoint)" }));
  await waitFor(() => expect(router.state.location.search.q).toBe("-owner:* -stage:tmp runs"));
  await user.click(within(chips).getByRole("button", { name: "Edit filter no owner" }));
  expect(await screen.findByRole("dialog", { name: "Filter registered paths" })).toBeTruthy();
});

it("selects a direct tag's term in the bar, which no picker step shows", async () => {
  const user = userEvent.setup();
  renderRecord({ search: { q: "direct:env:prod -direct:owner:*" } });

  await screen.findByText(/No paths match these filters|Registered paths/);
  const chips = screen.getByLabelText("Active record filters");
  const input = screen.getByRole("searchbox", { name: "Search and filter paths" }) as HTMLInputElement;
  for (const [chip, term] of [["direct:env: prod", "direct:env:prod"], ["no direct:owner", "-direct:owner:*"]]) {
    await user.click(within(chips).getByRole("button", { name: `Edit filter ${chip}` }));
    expect(input.value.slice(input.selectionStart!, input.selectionEnd!)).toBe(term);
    expect(screen.queryByRole("dialog", { name: "Filter registered paths" })).toBeNull();
  }
});

it("writes the picker's choices into the query: a size, a time window and an attribute", async () => {
  const user = userEvent.setup();
  const { router } = renderRecord({ search: { q: "runs" } });

  await recordList().catch(() => undefined);
  let picker = await openPicker();
  await user.click(await within(picker).findByRole("option", { name: "Size" }));
  await user.click(within(picker).getByRole("radio", { name: "At least 1 GiB" }));
  await waitFor(() => expect(router.state.location.search.q).toBe("runs size:>=1GiB"));
  await user.click(within(picker).getByRole("radio", { name: "Under 1 MiB" }));
  await waitFor(() => expect(router.state.location.search.q).toBe("runs size:<1MiB"));

  await user.click(within(picker).getByRole("button", { name: "Back to filters" }));
  await user.click(await within(picker).findByRole("option", { name: "Modified" }));
  await user.click(within(picker).getByRole("radio", { name: "More than 90 days ago" }));
  await waitFor(() => expect(router.state.location.search.q).toBe("runs size:<1MiB modified:<now-90d"));
  await user.click(within(picker).getByRole("radio", { name: "Any time" }));
  await waitFor(() => expect(router.state.location.search.q).toBe("runs size:<1MiB"));
  await user.keyboard("{Escape}");

  cleanup();
  vi.unstubAllGlobals();
  const attribute = renderRecord({ search: { q: "@task.exit-code:137" } });
  await screen.findByText(/No paths match these filters|Registered paths/);
  await user.click(screen.getByRole("button", { name: "Edit filter @task.exit-code: 137" }));
  picker = await screen.findByRole("dialog", { name: "Filter registered paths" });
  await user.click(within(picker).getByRole("radio", { name: "Has no task.exit-code" }));
  await waitFor(() => expect(attribute.router.state.location.search.q).toBe("-@task.exit-code:*"));
  await user.click(within(picker).getByRole("radio", { name: "Has task.exit-code" }));
  await waitFor(() => expect(attribute.router.state.location.search.q).toBe("@task.exit-code:*"));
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
    expect.objectContaining({ sort: "file_size", direction: "desc", filter: { storage_ids: [archive.id] } }),
    expect.objectContaining({ sort: "on_disk", direction: "desc", filter: { storage_ids: [lab.id, work.id] } }),
  ])));
  expect(rowNames()[0]).toBe("Atlas: retrieval experiments");
});

it("shows an attribute it is sorted by as a column, and the order checked in the Sort menu", async () => {
  const user = userEvent.setup();
  const { listQueries } = renderRecord({ search: { sort: "a:task.realtime-s:asc" } });

  await recordList();
  expect(listQueries()[0]).toMatchObject({ sort: "@task.realtime-s", direction: "asc", item_attributes: ["task.realtime-s"] });
  expect(screen.getByRole("button", { name: "Sort by task.realtime-s, descending" })).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "Sort: realtime, ascending" }));
  expect((await screen.findByRole("menuitemradio", { name: "realtime \u2191" })).getAttribute("aria-checked")).toBe("true");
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
  expect(grouped[0]).toEqual({ filter: {}, include: ["groups"], group_by: ["project", "kind"], group_sort: "paths", group_limit: 20 });

  fireEvent.click(atlas);
  await waitFor(() => expect(router.state.location.search.q).toBe("project:atlas"));
  await waitFor(() => expect(rowNames()).toHaveLength(3));
});

/** fiveKeys are paths carrying five tag keys, so the value row weighs five candidates and shows one. */
const fiveKeys = [
  registered(work, "a", { tags: { project: "atlas", kind: "run", team: "ml", stage: "dev", owner: "ana" }, observation: directory(10, 1) }),
  registered(work, "b", { tags: { project: "atlas", kind: "checkpoint", team: "ml", stage: "prod", owner: "bo" }, observation: directory(20, 2) }),
  registered(archive, "c", { tags: { project: "beta", kind: "run", team: "infra", stage: "dev" }, observation: directory(30, 3) }),
  registered(lab, "d", { tags: { project: "beta", kind: "run", team: "infra", owner: "ana" }, observation: directory(40, 4) }),
];

/** valueRows are the value rows as a person reads them: each key and its buttons' names. */
async function valueRows() {
  const project = await screen.findByRole("group", { name: "Filter by project" });
  await within(project).findByRole("button", { name: /^atlas/ });
  return screen.getAllByRole("group", { name: /^Filter by / }).map((row) => [row.getAttribute("aria-label"), ...within(row).getAllByRole("button").map((button) => button.textContent)]);
}

it("asks the home page's candidate keys in one grouped request and shows one row", async () => {
  // The browser's client keeps an answer fresh for a while; so does this one.
  const { queries } = renderRecord({ paths: fiveKeys, staleTime: 15_000 });

  expect(await valueRows()).toEqual([
    ["Filter by project", "atlas2", "beta2"],
  ]);
  expect(queries.filter((query) => query.include?.includes("groups") && !query.group_figures)).toEqual([
    { filter: {}, include: ["groups"], group_by: ["project", "kind", "team", "owner", "stage"], group_sort: "paths", group_limit: 20 },
  ]);
});

it("reads a key's values for the picker in a request of its own, as before", async () => {
  const { queries } = renderRecord({ paths: fiveKeys, staleTime: 15_000 });
  await valueRows();

  const picker = await openPicker();
  fireEvent.click(await within(picker).findByRole("option", { name: "team" }));
  await within(picker).findByRole("option", { name: /^Filter to team: ml, 2 registered paths/ });
  expect(queries.filter((query) => query.include?.includes("groups") && !query.group_figures)).toEqual([
    { filter: {}, include: ["groups"], group_by: ["project", "kind", "team", "owner", "stage"], group_sort: "paths", group_limit: 20 },
    { filter: {}, include: ["groups"], group_by: ["team"], group_sort: "paths", group_limit: 1000 },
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
  await waitFor(() => expect(router.state.location.search.q).toBe("project:atlas"));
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
  expect(listQueries().filter((query) => query.sort === "on_disk").map((query) => query.cursor)).toEqual([undefined, "c-1", "c-2"]);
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

it("groups the list by a tag key into one table, with the All row first and each value opening its paths", async () => {
  const { listQueries, queries, router } = renderRecord({ search: { group: "t:project", across: "t:kind", measure: "paths", q: "project:atlas" } });

  const table = await screen.findByRole("table");
  await within(table).findByRole("rowheader", { name: "All" });
  expect(within(table).getAllByRole("row")[1].textContent).toMatch(/^All/);
  // The table's own read counts its paths; no list or rows of values are read for it.
  await waitFor(() => expect(screen.getByText("3 paths")).toBeTruthy());
  expect(listQueries()).toEqual([]);
  expect(queries.filter((query) => query.include?.includes("groups")).map((query) => query.group_by)).toEqual([["project", "kind"]]);
  expect(screen.getByRole("button", { name: "Group by: project × kind" })).toBeTruthy();
  expect(screen.queryByRole("list", { name: "Registered path list" })).toBeNull();

  await userEvent.click(within(table).getByRole("link", { name: "atlas" }));
  await waitFor(() => expect(router.state.location.search).not.toHaveProperty("group"));
  expect(router.state.location.search).toMatchObject({ q: "project:atlas" });
  expect(await screen.findByRole("list", { name: "Registered path list" })).toBeTruthy();
});

it("reads a grouped table once, for the machine its filter names", async () => {
  const { queries } = renderRecord({ search: { machine: "labbox", group: "t:project", measure: "paths" } });

  await within(await screen.findByRole("table")).findByRole("rowheader", { name: "All" });
  expect(queries.filter((query) => query.group_by?.includes("project")).map((query) => query.filter)).toEqual([{ machine: { id: labbox.id } }]);
});

it("says no paths match a grouped scope that holds no storage, and shows no table", async () => {
  const { queries } = renderRecord({ search: { machine: "gone", group: "t:project", measure: "paths" } });

  expect(await screen.findByText(/No paths match these filters/)).toBeTruthy();
  expect(screen.queryByRole("table")).toBeNull();
  expect(queries.filter((query) => query.group_by)).toEqual([]);
});

/** answerWith answers the requests `take` names with its reply, and every other as before. */
function answerWith(take: (address: string, init?: RequestInit) => Promise<Response | undefined> | Response | undefined) {
  const served = vi.mocked(fetch).getMockImplementation()!;
  vi.stubGlobal("fetch", vi.fn(async (input: string | URL | Request, init?: RequestInit) => await take(String(input).split("?", 1)[0], init) ?? served(input, init)));
}

it("says a grouped record could not be loaded when the storage list fails, and Retry reads it", async () => {
  let failing = true;
  const { queries } = renderRecord({ search: { machine: "labbox", group: "t:project", measure: "paths" } });
  answerWith((address) => failing && address === "/api/v1/storage" ? Response.json({ error: { code: "INTERNAL", message: "down", details: {}, request_id: null } }, { status: 500 }) : undefined);

  const alert = await screen.findByText(/The registered record could not be loaded/);
  expect(screen.queryByRole("table")).toBeNull();
  expect(queries.filter((query) => query.group_by)).toEqual([]);
  failing = false;
  fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
  await within(await screen.findByRole("table")).findByRole("rowheader", { name: "All" });
  expect(queries.filter((query) => query.group_by).map((query) => query.filter)).toEqual([{ machine: { id: labbox.id } }]);
});

it("says a grouped read failed with Retry, which asks again", async () => {
  const { queries } = renderRecord({ queryFailure: new Failure(501, "NOT_IMPLEMENTED"), search: { group: "t:project", measure: "paths" } });

  const alert = await screen.findByText(/The registered record could not be loaded/);
  expect(screen.queryByRole("table")).toBeNull();
  const asked = queries.length;
  fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
  await waitFor(() => expect(queries.length).toBe(asked + 1));
});

it("says no paths match a grouped query that matches none, and shows no table", async () => {
  renderRecord({ search: { q: "nothing-is-named-this", group: "t:project", measure: "paths" } });

  expect(await screen.findByText(/No paths match these filters/)).toBeTruthy();
  expect(screen.queryByRole("table")).toBeNull();
});

it("shows a grouped table being read for another scope, not the last scope's emptiness", async () => {
  const { router } = renderRecord({ search: { machine: "gone", group: "t:project", measure: "paths" } });
  await screen.findByText(/No paths match these filters/);

  let release!: () => void;
  const held = new Promise<void>((resolve) => { release = resolve; });
  answerWith(async (address) => { if (address === "/api/v1/paths/query") await held; return undefined; });
  await router.navigate({ to: "/", search: { machine: "labbox", group: "t:project", measure: "paths" } });

  const table = await screen.findByRole("table");
  expect(table.getAttribute("aria-busy")).toBe("true");
  expect(screen.queryByText(/No paths match these filters/)).toBeNull();
  release();
  await within(table).findByRole("rowheader", { name: "All" });
});

it("says a grouped search cannot be read, and shows no table", async () => {
  renderRecord({ search: { q: "atlas \\", group: "t:project", measure: "paths" } });

  expect(await screen.findByText(/The search cannot be read/)).toBeTruthy();
  expect(screen.queryByRole("table")).toBeNull();
});

it("reads each missing key as its own term, in the chips and the picker", async () => {
  const user = userEvent.setup();
  const { listQueries, router } = renderRecord({ search: { q: "-owner:* -stage:*" } });

  await screen.findByText(/No paths match these filters|Registered paths/);
  await waitFor(() => expect(listQueries().at(-1)?.filter).toEqual({ query: "-owner:* -stage:*" }));
  expect(screen.getByRole("button", { name: "Edit filter no owner" })).toBeTruthy();
  expect(screen.getByRole("button", { name: "Edit filter no stage" })).toBeTruthy();

  const picker = await openPicker();
  expect((await within(picker).findByRole("option", { name: /^owner/ })).textContent).toContain("1 selected");
  fireEvent.click(within(picker).getByRole("option", { name: /^stage/ }));
  const none = await within(picker).findByRole("option", { name: /^Remove filter stage: no stage tag/ });
  fireEvent.click(none);
  await waitFor(() => expect(router.state.location.search.q).toBe("-owner:*"));

  await user.click(screen.getByRole("button", { name: "Remove filter no owner" }));
  await waitFor(() => expect(router.state.location.search.q).toBeUndefined());
});

it("counts a key's values in the picker without that key's own terms", async () => {
  const { queries } = renderRecord({ search: { q: "project:atlas -owner:*" } });

  await screen.findByText(/No paths match these filters|Registered paths/);
  const picker = await openPicker();
  fireEvent.click(await within(picker).findByRole("option", { name: /^project/ }));
  await within(picker).findByRole("option", { name: /^Remove filter project: atlas/ });
  expect(queries.filter((query) => query.group_by?.[0] === "project" && query.group_limit === 1000).map((query) => query.filter)).toContainEqual({ query: "-owner:*" });

  fireEvent.click(await within(picker).findByRole("option", { name: /^Filter to project: beta/ }));
  await waitFor(() => expect(screen.getByRole("searchbox", { name: "Search and filter paths" })).toHaveProperty("value", "project:atlas,beta -owner:*"));
});
