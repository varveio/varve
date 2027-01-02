import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { TooltipProvider } from "../components/ui/tooltip";
import { parseRecordSearch, parseSearch, recordHref, type RecordSearch, stringifySearch } from "../navigation";
import { analytics, archive, Failure, labbox, work } from "../test/v1";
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
  // Another page to leave the list for, and come back from with Back.
  const elsewhere = createRoute({ getParentRoute: () => root, path: "/elsewhere", component: () => <p>Elsewhere</p> });
  const router = createRouter({ routeTree: root.addChildren([index, elsewhere]), history: createMemoryHistory({ initialEntries: [href ?? recordHref(search)] }), parseSearch, stringifySearch });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime } } });
  render(<QueryClientProvider client={queryClient}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);

  return { ...api, router };
}

async function recordList() {
  return screen.findByRole("list", { name: "Registered path list" });
}

/** shownQuery is the applied query as the bar's pills hold it, one item each. */
function shownQuery() {
  return screen.queryAllByTestId("query-pill").map((pill) => pill.title).join(" ");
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

it("says in its scope strip where it looks, how many registered paths there are and how many a query matches", async () => {
  renderRecord();
  await recordList();
  const strip = screen.getByTestId("scope-strip");
  await waitFor(() => expect(strip.textContent).toMatch(/ · 4 registered paths · from the record, each as last refreshed · Size is on disk for Filesystems$/));
  // The record's Machine control sits after its where, and nowhere in the toolbar.
  expect(strip.firstElementChild?.textContent).toBe("In all storage");
  expect(within(strip).getByRole("button", { name: "Filter by machine" })).toBeTruthy();
  expect(within(screen.getByRole("region", { name: "Record filters" })).queryByRole("button", { name: "Filter by machine" })).toBeNull();

  cleanup();
  renderRecord({ search: { q: "atlas" } });
  await waitFor(() => expect(screen.getByTestId("scope-strip").textContent).toMatch(/ · [1-3] of 4 registered paths · from the record/));
});

it("reads only the v1 routes", async () => {
  const { fetcher } = renderRecord();

  await recordList();
  await screen.findByRole("group", { name: "Filter by kind" });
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

it("sends the URL's query as the filter's query", async () => {
  const query = "atlas runs project:atlas -owner:* size:>=1KiB direct:kind:run refresh:never,absent";
  const { listQueries } = renderRecord({ search: { q: query } });

  await screen.findByText(/No registered paths match|Registered paths/);
  await waitFor(() => expect(listQueries().at(-1)?.filter).toEqual({ query }));
  expect(shownQuery()).toBe(query);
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
  expect(within(problem).queryByRole("button")).toBeNull();
  fireEvent.click(problem);
  expect(document.activeElement).toBe(input);
  expect([input.selectionStart, input.selectionEnd]).toEqual([7, 9]);
  expect(input.value.slice(7, 9)).toBe("OR");
});

it("asks nothing with a query the bar cannot split, and says why under it", async () => {
  const { listQueries } = renderRecord({ search: { q: "atlas \\" } });

  const problem = await screen.findByRole("alert");
  expect(problem.textContent).toBe("A \\ escapes the character after it, and none follows");
  expect(await screen.findByText(/The search cannot be read/)).toBeTruthy();
  expect(listQueries().filter((sent) => sent.filter?.query?.includes("atlas"))).toEqual([]);
  const input = screen.getByRole("searchbox", { name: "Search and filter paths" }) as HTMLInputElement;
  fireEvent.click(problem);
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

it("keeps the last rows, dimmed and busy, while a typed query is refused", async () => {
  const user = userEvent.setup();
  renderRecord();
  await recordList();
  refuseQueries("OR", "the query mixes OR with terms side by side", 4, 6);
  await user.type(screen.getByRole("searchbox", { name: "Search and filter paths" }), "a b OR c{Enter}");

  expect((await screen.findByRole("alert")).textContent).toBe("The query mixes OR with terms side by side");
  expect(screen.queryAllByTestId("query-pill")).toEqual([]);
  expect(screen.getByTestId("record-list-panel").getAttribute("aria-busy")).toBe("true");
  expect(screen.getByTestId("record-list-panel").hasAttribute("data-stale")).toBe(true);
  expect(rowNames()).toHaveLength(4);
});

it("dims the old rows and marks the list busy while a new query is asked", async () => {
  const user = userEvent.setup();
  renderRecord();
  await recordList();
  // The new query's reads wait until they are let go.
  let release = () => {};
  const held = new Promise<void>((resolve) => { release = resolve; });
  const served = vi.mocked(fetch).getMockImplementation()!;
  vi.stubGlobal("fetch", vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const body = typeof init?.body === "string" ? JSON.parse(init.body) as { filter?: { query?: string } } : {};
    if (body.filter?.query === "project:atlas") await held;
    return served(input, init);
  }));
  await user.type(screen.getByRole("searchbox", { name: "Search and filter paths" }), "project:atlas{Enter}");

  const panel = screen.getByTestId("record-list-panel");
  await waitFor(() => expect(panel.getAttribute("aria-busy")).toBe("true"));
  expect(panel.hasAttribute("data-stale")).toBe(true);
  expect(rowNames()).toHaveLength(4);
  release();
  await waitFor(() => expect(panel.hasAttribute("data-stale")).toBe(false));
  expect(panel.getAttribute("aria-busy")).toBeNull();
});

it("dims what the last totals leave out while the totals of a new query are read", async () => {
  const user = userEvent.setup();
  const measured = directory(200, 4);
  renderRecord({ paths: [registered(archive, "a/", { tags: { project: "atlas" }, observation: { ...measured, subtree: { ...measured.subtree!, unsized_files: 3 } } }), registered(archive, "b/", { tags: { project: "other" }, observation: directory(100, 1) })], storage: [archive] });
  const note = await screen.findByText("Sizes exclude 3 files with no recorded length.");
  expect(note.hasAttribute("data-stale")).toBe(false);
  let release = () => {};
  const held = new Promise<void>((resolve) => { release = resolve; });
  const served = vi.mocked(fetch).getMockImplementation()!;
  vi.stubGlobal("fetch", vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const body = typeof init?.body === "string" ? JSON.parse(init.body) as { filter?: { query?: string }; group_figures?: string } : {};
    if (body.filter?.query === "project:other" && body.group_figures === "record") await held;
    return served(input, init);
  }));
  await user.type(screen.getByRole("searchbox", { name: "Search and filter paths" }), "project:other{Enter}");

  await waitFor(() => expect(rowNames()).toEqual(["b/"]));
  expect(note.hasAttribute("data-stale")).toBe(true);
  release();
  await waitFor(() => expect(screen.queryByText(/with no recorded length/)).toBeNull());
});

it("keeps the page still when a value is chosen at the top of the page", async () => {
  renderRecord({ paths: fiveKeys });
  await valueRows();
  const scroll = vi.mocked(HTMLElement.prototype.scrollIntoView);
  scroll.mockClear();
  fireEvent.click(screen.getByRole("button", { name: /^run/ }));
  await waitFor(() => expect(shownQuery()).toBe("kind:run"));
  await new Promise((resolve) => requestAnimationFrame(resolve));
  expect(scroll).not.toHaveBeenCalled();
});

it("offers Group by and Sort in More options on a phone", async () => {
  vi.spyOn(window, "matchMedia").mockImplementation((media) => ({ matches: media.includes("max-width"), media, onchange: null, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }));
  renderRecord();
  await recordList();
  expect(screen.queryByRole("button", { name: /^Sort: / })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "More options" }));
  const more = await screen.findByRole("dialog", { name: "More options" });
  expect(within(more).getByRole("button", { name: /^Sort: / })).toBeTruthy();
  expect(within(more).getByRole("button", { name: /^Group by/ })).toBeTruthy();
});

it("says no registered path matches with the query, and offers to clear it or search all storage", async () => {
  const user = userEvent.setup();
  const scope: RecordScope = { base: "/s/work/d", path: "d", selfRegistered: true, storageID: work.id };
  const { router } = renderRecord({ scope, search: { q: "zzz-none:nothing" }, paths: [registered(work, "d")] });

  expect(await screen.findByText("No registered paths match")).toBeTruthy();
  expect(screen.getByText("zzz-none:nothing", { selector: ".record-empty-query" })).toBeTruthy();
  expect(screen.getByRole("link", { name: "Search all storage" }).getAttribute("href")).toBe(recordHref({ q: "zzz-none:nothing" }, "/"));
  await user.click(screen.getByRole("button", { name: "Clear filters" }));
  await waitFor(() => expect(router.state.location.search.q).toBeUndefined());
});

it("hides the automatic registrations, says how many, and lists them marked on Show until Hide", async () => {
  const user = userEvent.setup();
  const scope: RecordScope = { base: "/", path: "", selfRegistered: true, storageID: archive.id };
  const paths = [
    registered(archive, ""),
    registered(archive, "runs/", { tags: { team: "ml" } }),
    registered(archive, "runs/a/", { registration_method: "parent" }),
    registered(archive, "big/", { registration_method: "object_count" }),
  ];
  const { listQueries, router } = renderRecord({ scope, paths });

  await recordList();
  expect(rowNames()).toEqual(["runs/"]);
  const line = await screen.findByText("2 automatic registrations hidden");
  expect(listQueries()[0].filter).toEqual({ storage_ids: [archive.id], under_path: "", strictly_under: true });

  await user.click(within(line.parentElement!).getByRole("button", { name: "Show" }));
  await waitFor(() => expect(router.state.location.search.auto).toBe("1"));
  await waitFor(() => expect(rowNames()).toEqual(["runs/", "runs/a/", "big/"]));
  expect(listQueries().at(-1)!.filter?.include_automatic).toBe(true);
  const marked = within(screen.getByRole("list", { name: "Registered path list" })).getAllByRole("listitem").filter((item) => item.querySelector(".path-automatic"));
  expect(marked.map((item) => item.querySelector(".path-link bdi")?.textContent)).toEqual(["runs/a/", "big/"]);

  await user.click(screen.getByRole("button", { name: "Hide them" }));
  await waitFor(() => expect(rowNames()).toEqual(["runs/"]));
  expect(router.state.location.search.auto).toBeUndefined();
});

it("counts the automatic registrations in the strip's whole where the list shows them, so that a query never matches more than it", async () => {
  const scope: RecordScope = { base: "/", path: "", selfRegistered: true, storageID: archive.id };
  const paths = [
    registered(archive, ""),
    registered(archive, "runs/"),
    registered(archive, "runs/a/", { registration_method: "parent" }),
    registered(archive, "big/", { registration_method: "object_count" }),
  ];
  renderRecord({ scope, paths, search: { q: "automatic:true" } });

  await waitFor(() => expect(rowNames()).toEqual(["runs/a/", "big/"]));
  expect(await screen.findByText("2 of 3 registered paths")).toBeTruthy();
});

it("reads Nested's count and the automatic registrations it hides in one request", async () => {
  const scope: RecordScope = { base: "/", path: "", selfRegistered: true, storageID: archive.id };
  const paths = [
    registered(archive, ""),
    registered(archive, "runs/"),
    registered(archive, "runs/a/", { registration_method: "parent" }),
    registered(archive, "big/", { registration_method: "object_count" }),
  ];
  const { queries } = renderRecord({ scope, paths, search: { nest: "1" } });

  expect(await screen.findByText("2 automatic registrations hidden")).toBeTruthy();
  // The rows count the paths under each of them on their own.
  const counts = queries.filter((query) => query.limit === 1 && query.sort === undefined && query.filter?.under_path === "");
  expect(counts).toHaveLength(1);
});

it("offers the automatic registrations of a folder that holds no manual one", async () => {
  const scope: RecordScope = { base: "/", path: "big", selfRegistered: true, storageID: work.id };
  renderRecord({ scope, paths: [registered(work, "big"), registered(work, "big/x", { registration_method: "object_count" })] });

  expect(await screen.findByText("1 automatic registration hidden")).toBeTruthy();
  expect(screen.getByText("Nothing is registered under this path.")).toBeTruthy();
});

it("restores the applied query on Escape, then leaves the bar on a second Escape", async () => {
  const user = userEvent.setup();
  const { router } = renderRecord({ search: { q: "atlas" } });

  await recordList();
  const input = screen.getByRole("searchbox", { name: "Search and filter paths" }) as HTMLInputElement;
  await user.click(input);
  await user.type(input, " project:");
  await user.keyboard("{Escape}");
  expect(input.value).toBe("atlas");
  expect(document.activeElement).toBe(input);
  await user.keyboard("{Escape}");
  expect(document.activeElement).not.toBe(input);
  expect(router.state.location.search.q).toBe("atlas");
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

it("applies a typed term once typing pauses and its value is there, and Enter applies the text as it stands", async () => {
  const user = userEvent.setup();
  const { listQueries, router } = renderRecord();

  await recordList();
  const input = screen.getByRole("searchbox", { name: "Search and filter paths" });
  await user.type(input, "project:");
  // `project:` waits for its value, however long typing pauses.
  await new Promise((resolve) => setTimeout(resolve, 400));
  expect(router.state.location.search.q).toBeUndefined();
  expect(screen.queryByRole("alert")).toBeNull();
  await user.type(input, "atlas");
  await waitFor(() => expect(router.state.location.search.q).toBe("project:atlas"));
  await waitFor(() => expect(listQueries().at(-1)?.filter?.query).toBe("project:atlas"));
  // Nothing in between was asked: the draft is applied once typing pauses.
  expect(listQueries().map((query) => query.filter?.query).filter(Boolean)).toEqual(["project:atlas"]);
  await user.type(input, " kind:");
  await new Promise((resolve) => setTimeout(resolve, 400));
  expect(router.state.location.search.q).toBe("project:atlas");
  await user.type(input, "{Enter}");
  await waitFor(() => expect(router.state.location.search.q).toBe("project:atlas kind:"));
});

it("shows one pill for each item of the query: × cuts it from the text, and a term no picker shows is selected in the bar", async () => {
  const user = userEvent.setup();
  const { router } = renderRecord({ search: { q: "-owner:* -stage:tmp (kind:run OR kind:checkpoint) runs" } });

  await screen.findByText(/No registered paths match|Registered paths/);
  const pills = () => screen.getByRole("group", { name: "Filters" });
  expect(within(pills()).getAllByRole("button", { name: /^Edit filter/ }).map((pill) => [...pill.children].map((part) => part.textContent).join(" "))).toEqual(["no owner", "not stage: tmp", "(kind:run OR kind:checkpoint)", "\"runs\""]);

  await user.click(within(pills()).getByRole("button", { name: "Edit filter not stage: tmp" }));
  const input = screen.getByRole("searchbox", { name: "Search and filter paths" }) as HTMLInputElement;
  expect(document.activeElement).toBe(input);
  expect(screen.getByTestId("query-bar").dataset.state).toBe("text");
  expect(input.value.slice(input.selectionStart!, input.selectionEnd!)).toBe("-stage:tmp");
  await user.keyboard("{Escape}");
  expect(screen.getByTestId("query-bar").dataset.state).toBe("pills");

  await user.click(within(pills()).getByRole("button", { name: "Remove filter (kind:run OR kind:checkpoint)" }));
  await waitFor(() => expect(router.state.location.search.q).toBe("-owner:* -stage:tmp runs"));
  await user.click(within(pills()).getByRole("button", { name: "Edit filter no owner" }));
  expect(await screen.findByRole("dialog", { name: "Filter registered paths" })).toBeTruthy();
});

it("opens a direct tag's term in the tag step set to direct, and selects one no step shows in the bar", async () => {
  const user = userEvent.setup();
  const { router } = renderRecord({ search: { q: "direct:env:prod -direct:owner:*" } });

  await screen.findByText(/No registered paths match|Registered paths/);
  const input = screen.getByRole("searchbox", { name: "Search and filter paths" }) as HTMLInputElement;
  await user.click(screen.getByRole("button", { name: "Edit filter no owner (direct)" }));
  expect(input.value.slice(input.selectionStart!, input.selectionEnd!)).toBe("-direct:owner:*");
  expect(screen.queryByRole("dialog", { name: "Filter registered paths" })).toBeNull();
  await user.keyboard("{Escape}");

  await user.click(screen.getByRole("button", { name: "Edit filter env (direct): prod" }));
  const picker = await screen.findByRole("dialog", { name: "Filter registered paths" });
  expect(within(picker).getByRole("button", { name: "Only where it is set directly" }).getAttribute("aria-pressed")).toBe("true");
  await user.click(within(picker).getByRole("button", { name: "Including inherited" }));
  await waitFor(() => expect(router.state.location.search.q).toBe("-direct:owner:* env:prod"));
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
  await screen.findByText(/No registered paths match|Registered paths/);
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
  expect(size.getAttribute("title")).toBe("Space on disk for a machine’s Filesystems, size for other storage");
  const trigger = screen.getByRole("button", { name: "Sort: Location, A to Z" });
  expect(trigger.textContent).toBe("Sort: Location ↑");
  await user.click(trigger);
  const menu = await screen.findByRole("dialog", { name: "Sort" });
  expect(within(within(menu).getByRole("radiogroup", { name: "Sort by" })).getAllByRole("radio").map((radio) => radio.closest("label")?.textContent)).toEqual(["Location", "Size", "Files", "Modified", "Registered", "Refreshed"]);
  await user.click(within(menu).getByRole("radio", { name: "Size" }));
  await waitFor(() => expect(router.state.location.search.sort).toBe("-size"));
  expect(screen.getByRole("button", { name: "Sort: Size, Largest first" }).textContent).toBe("Sort: Size ↓");
  await waitFor(() => expect(listQueries()).toEqual(expect.arrayContaining([
    expect.objectContaining({ sort: "file_size", direction: "desc", filter: { storage_ids: [archive.id] } }),
    expect.objectContaining({ sort: "on_disk", direction: "desc", filter: { storage_ids: [lab.id, work.id] } }),
  ])));
  expect(rowNames()[0]).toBe("Atlas: retrieval experiments");
});

it("shows an attribute it is sorted by as a column, and the order checked in the Sort menu", async () => {
  const user = userEvent.setup();
  const { listQueries, router } = renderRecord({ href: "/?sort=%40task.realtime-s" });

  await recordList();
  expect(listQueries()[0]).toMatchObject({ sort: "@task.realtime-s", direction: "asc", item_attributes: ["task.realtime-s"] });
  // Ascending is the attribute's second direction, so the heading goes back to the path.
  expect(screen.getByRole("button", { name: "Sort by task.realtime-s, A to Z" })).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "Sort: task.realtime-s, Smallest first" }));
  const menu = await screen.findByRole("dialog", { name: "Sort" });
  expect((within(menu).getByRole("radio", { name: "task.realtime-s" }) as HTMLInputElement).checked).toBe(true);
  await user.click(within(menu).getByRole("button", { name: "↓ Largest first" }));
  await waitFor(() => expect(router.state.location.search.sort).toBe("-@task.realtime-s"));
});

it("sorts by a tag column from its heading, first A to Z, then Z to A, then by path", async () => {
  const user = userEvent.setup();
  const { listQueries, router } = renderRecord({ search: { cols: "t:project" } });

  await recordList();
  await user.click(screen.getByRole("button", { name: "Sort by project, A to Z" }));
  await waitFor(() => expect(router.state.location.search.sort).toBe("project"));
  await waitFor(() => expect(listQueries().at(-1)).toMatchObject({ sort: "project", direction: "asc" }));
  expect(screen.getByRole("button", { name: "Sort by project, Z to A", description: /^Sorted by project, A to Z\./ })).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "Sort by project, Z to A" }));
  await waitFor(() => expect(listQueries().at(-1)).toMatchObject({ sort: "project", direction: "desc" }));
  await user.click(screen.getByRole("button", { name: "Sort by project, A to Z" }));
  await waitFor(() => expect(router.state.location.search.sort).toBeUndefined());
  expect(listQueries().at(-1)).toMatchObject({ sort: "path", direction: "asc" });
});

it("shows a tag it is sorted by as the last column", async () => {
  renderRecord({ href: "/?sort=-team" });

  await recordList();
  expect(screen.getByRole("button", { name: "Sort by team, A to Z", description: /^Sorted by team, Z to A\./ })).toBeTruthy();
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

it("keeps the rows it has and says so under them when a later page cannot be read", async () => {
  const { fetcher } = renderRecord({ pageSize: 3 });
  await recordList();
  const answer = fetcher.getMockImplementation()!;
  fetcher.mockImplementation(async (input, init) => String(init?.body).includes('"cursor"')
    ? Response.json({ error: { code: "UNAVAILABLE", message: "busy", details: {}, request_id: null } }, { status: 503 })
    : answer(input, init));

  fireEvent.click(screen.getByRole("button", { name: "Load more" }));

  expect((await screen.findByRole("alert")).textContent).toBe("More registered paths could not be loaded. Try again.");
  expect(rowNames()).toHaveLength(3);
  expect(screen.getByText("Showing 3 of 4")).toBeTruthy();
  expect(screen.getByRole("button", { name: "Load more" })).toBeTruthy();
});

it.each([
  ["a cursor that does not move", (page: { next_cursor: string | null; total: number }, cursor: string) => ({ ...page, next_cursor: cursor })],
  ["a record that changed since the first page", (page: { next_cursor: string | null; total: number }) => ({ ...page, total: page.total + 1 })],
])("says a later page could not be loaded, keeping the rows it has, on %s", async (_, alter) => {
  const { fetcher } = renderRecord({ pageSize: 3 });
  await recordList();
  const answer = fetcher.getMockImplementation()!;
  fetcher.mockImplementation(async (input, init) => {
    const cursor = JSON.parse(String(init?.body ?? "{}")).cursor as string | undefined;
    const response = await answer(input, init);
    return cursor ? Response.json(alter(await response.json(), cursor)) : response;
  });

  fireEvent.click(screen.getByRole("button", { name: "Load more" }));

  expect((await screen.findByRole("alert")).textContent).toBe("More registered paths could not be loaded. Try again.");
  expect(rowNames()).toHaveLength(3);
  expect(screen.getByText("Showing 3 of 4")).toBeTruthy();
});

it("offers a row of the first key's values, counted by a grouped query of the whole population", async () => {
  const { queries, router } = renderRecord();

  // kind and project are on three paths each, so the key order takes kind first.
  const kind = await screen.findByRole("group", { name: "Filter by kind" });
  const run = await within(kind).findByRole("button", { name: /^run/ });
  expect(run.textContent).toContain("2");
  const grouped = queries.filter((query) => query.group_by?.[0] === "kind");
  expect(grouped[0]).toEqual({ filter: {}, include: ["groups"], group_by: ["kind", "project"], group_sort: "paths", group_limit: 20 });

  fireEvent.click(run);
  await waitFor(() => expect(router.state.location.search.q).toBe("kind:run"));
  await waitFor(() => expect(rowNames()).toHaveLength(2));
  expect(run.getAttribute("aria-pressed")).toBe("true");
});

it("shows the URL's row key, and its label switches the key, the first key of the order clearing it", async () => {
  const user = userEvent.setup();
  const { router } = renderRecord({ search: { row: "project" } });

  expect(await screen.findByRole("button", { name: "Row of project values; choose another key" })).toBeTruthy();
  await within(screen.getByRole("group", { name: "Filter by project" })).findByRole("button", { name: /^atlas/ });
  await user.click(screen.getByRole("button", { name: "Row of project values; choose another key" }));
  const keys = await screen.findByRole("listbox", { name: "Row keys" });
  expect(within(keys).getAllByRole("option").map((option) => option.textContent)).toEqual(["kind3", "project"]);
  await user.click(within(keys).getByRole("option", { name: /^kind/ }));
  await waitFor(() => expect(router.state.location.search.row).toBeUndefined());
  expect(await screen.findByRole("group", { name: "Filter by kind" })).toBeTruthy();

  await user.click(screen.getByRole("button", { name: "Row of kind values; choose another key" }));
  await user.click(within(await screen.findByRole("listbox", { name: "Row keys" })).getByRole("option", { name: /^project/ }));
  await waitFor(() => expect(router.state.location.search.row).toBe("project"));
});

it("shows no value row on a grouped table", async () => {
  renderRecord({ search: { group: "t:project" } });
  await screen.findByRole("region", { name: "Grouped paths" });
  expect(screen.queryByTestId("value-row")).toBeNull();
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
  const kind = await screen.findByRole("group", { name: "Filter by kind" });
  await within(kind).findByRole("button", { name: /^run/ });
  return screen.getAllByRole("group", { name: /^Filter by / }).map((row) => [row.getAttribute("aria-label"), ...within(row).getAllByRole("button").map((button) => button.textContent)]);
}

it("asks the home page's candidate keys in one grouped request and shows one row", async () => {
  // The browser's client keeps an answer fresh for a while; so does this one.
  const { queries } = renderRecord({ paths: fiveKeys, staleTime: 15_000 });

  expect(await valueRows()).toEqual([
    ["Filter by kind", "kind", "run3", "checkpoint1"],
  ]);
  // A value's name sets its count apart.
  expect(screen.getByRole("button", { name: "run, 3" })).toBeTruthy();
  expect(queries.filter((query) => query.include?.includes("groups") && !query.group_figures)).toEqual([
    { filter: {}, include: ["groups"], group_by: ["kind", "project", "team", "owner", "stage"], group_sort: "paths", group_limit: 20 },
  ]);
});

it("counts a value in the row as the paths choosing it lists, never the location's own row", async () => {
  const paths = [
    registered(work, "atlas", { tags: { kind: "run" }, observation: directory(100, 10) }),
    registered(work, "atlas/a", { tags: { kind: "run" }, observation: directory(10, 1) }),
    registered(work, "atlas/b", { tags: { kind: "run" }, observation: directory(20, 2) }),
    registered(work, "atlas/c", { tags: { kind: "checkpoint" }, observation: directory(30, 3) }),
  ];
  // The page's base is the test's one route, so choosing a value stays on it.
  const scope: RecordScope = { base: "/", path: "atlas", selfRegistered: true, storageID: work.id, kind: "directory", coverage: "full", registeredAt: paths[0].registered_at, tags: { kind: { value: "run", inherited_from: null } } };
  renderRecord({ paths, scope });

  expect(await valueRows()).toEqual([["Filter by kind", "kind", "run2", "checkpoint1"]]);
  fireEvent.click(screen.getByRole("button", { name: /^run/ }));
  await waitFor(() => expect(rowNames()).toEqual(["a", "b"]));
  await waitFor(() => expect(screen.getByTestId("record-header-band").getAttribute("data-total")).toBe("2"));
});

it("keeps the row's values here, dimmed and uncounted, under a query that matches nothing", async () => {
  renderRecord({ paths: fiveKeys, search: { q: "team:nobody" } });
  expect(await valueRows()).toEqual([["Filter by kind", "kind", "run", "checkpoint"]]);
  expect(screen.getByTestId("value-row").querySelector(".value-row-values")!.hasAttribute("data-stale")).toBe(true);
});

it("passes over a key for the row whose top value holds nine paths in ten", async () => {
  const paths = Array.from({ length: 11 }, (_, index) => registered(work, `p${index}`, { tags: { area: index < 10 ? "results" : "inputs", team: index < 6 ? "ml" : "infra" }, observation: directory(10, 1) }));
  renderRecord({ paths });
  const team = await screen.findByRole("group", { name: "Filter by team" });
  await within(team).findByRole("button", { name: /^ml/ });
  expect(screen.queryByRole("group", { name: "Filter by area" })).toBeNull();
});

it("reads a key's values for the picker in a request of its own, as before", async () => {
  const { queries } = renderRecord({ paths: fiveKeys, staleTime: 15_000 });
  await valueRows();

  const picker = await openPicker();
  fireEvent.click(await within(picker).findByRole("option", { name: "team" }));
  await within(picker).findByRole("option", { name: /^Filter to team: ml, 2 registered paths/ });
  expect(queries.filter((query) => query.include?.includes("groups") && !query.group_figures)).toEqual([
    { filter: {}, include: ["groups"], group_by: ["kind", "project", "team", "owner", "stage"], group_sort: "paths", group_limit: 20 },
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
    // A lower bound is marked and rounded as the command line does.
    const size = partlyCounted ? "≥207.7 GiB" : "207.7 GiB";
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
  const others = renderRecord({ search: { machine: "_filesystems" }, paths: [...recordStory, registered(analytics, "events")], storage: [analytics, archive, lab, work] });
  await recordList();
  expect(others.listQueries().at(-1)?.filter).toEqual({ storage_ids: [analytics.id] });
  await user.click(await screen.findByRole("button", { name: "Edit filter machine: Other filesystems" }));
  expect(within(await screen.findByRole("menu")).getAllByRole("menuitemradio").map((item) => item.textContent)).toEqual(["All", "devbox (this machine)", "labbox", "Buckets", "Other filesystems"]);

  cleanup();
  const unknown = renderRecord({ search: { machine: "gone" } });
  expect(await screen.findByText(/No registered paths match/)).toBeTruthy();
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
  const { listQueries } = renderRecord({ search: { sort: "-size" }, pageSize: 1, paths: [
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

it("shows the size of the files, never space on disk, for a Filesystem of no machine, and once how many files the sizes leave out", async () => {
  const observation = directory(200, 4);
  const paths = [
    registered(analytics, "events", { observation: { ...observation, subtree: { ...observation.subtree!, allocated_bytes: null, unsized_files: 3 } } }),
    registered(archive, "object/", { observation: directory(100, 1) }),
  ];
  const sizes = () => [...screen.getByRole("list", { name: "Registered path list" }).querySelectorAll('[data-label="Size"]')].map((cell) => cell.textContent);
  const { listQueries } = renderRecord({ paths, search: { sort: "-size" }, storage: [analytics, archive] });

  await recordList();
  expect(rowNames()).toEqual(["events", "object/"]);
  expect(sizes()).toEqual(["200 B", "100 B"]);
  expect(listQueries().map((query) => query.sort)).toEqual(["file_size"]);
  expect(screen.getByRole("button", { name: /^Sort by size/ }).textContent).toBe("Size");
  await waitFor(() => expect(screen.getByTestId("all-row").querySelector('[data-label="Size"]')?.textContent).toBe("300 B"));
  expect(screen.getByText("Sizes exclude 3 files with no recorded length.")).toBeTruthy();

  // Beside a machine's Filesystem, each still shows its own size, in one order.
  cleanup();
  renderRecord({ paths: [...paths, registered(work, "local", { observation: directory(150, 1) })], search: { sort: "-size" }, storage: [analytics, archive, work] });
  await recordList();
  expect(rowNames()).toEqual(["events", "local", "object/"]);
  expect(sizes()).toEqual(["200 B", "150 B", "100 B"]);
  expect(await screen.findByText("Sizes exclude 3 files with no recorded length.")).toBeTruthy();
});

it("groups by the size of the files, named Size, for a Filesystem of no machine, and by the apparent size beside a machine's", async () => {
  const observation = directory(4096, 1);
  const paths = [registered(analytics, "events", { tags: { owner: "data" }, observation: { ...observation, subtree: { ...observation.subtree!, allocated_bytes: null, unsized_files: 3 } } })];
  const total = () => screen.getByRole("rowheader", { name: "data" }).closest("tr")!.querySelector(".group-total")!.textContent;
  const grouped = (queries: Array<{ group_by?: string[] | null; group_sort?: string | null }>) => queries.filter((query) => query.group_by?.includes("owner")).map((query) => query.group_sort);
  const alone = renderRecord({ paths, search: { group: "t:owner", measure: "size" }, storage: [analytics, archive] });

  await screen.findByRole("rowheader", { name: "data" });
  expect(total()).toBe("4.0 KiB");
  expect(screen.getByRole("button", { name: /^Sort by size/ })).toBeTruthy();
  expect(screen.getByRole("combobox", { name: "Measure" }).textContent).toContain("Size");
  expect(grouped(alone.queries)).toEqual(["size"]);
  expect(within(screen.getByRole("note", { name: "What these figures leave out" })).getByText("Sizes exclude 3 files with no recorded length.")).toBeTruthy();

  cleanup();
  const mixed = renderRecord({ paths, search: { group: "t:owner", measure: "size" }, storage: [analytics, work] });
  await screen.findByRole("rowheader", { name: "data" });
  expect(total()).toBe("4.0 KiB");
  expect(screen.getByRole("button", { name: /^Sort by apparent size/ })).toBeTruthy();
  expect(grouped(mixed.queries)).toEqual(["file_size"]);
});

it("says which rows show space on disk where a Filesystem of no machine is listed too", async () => {
  renderRecord({ paths: [registered(analytics, "events"), registered(work, "local")], storage: [analytics, work] });
  await recordList();
  await waitFor(() => expect(screen.getByTestId("scope-strip").textContent).toMatch(/ · Size is on disk for Filesystems of a machine$/));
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
  await waitFor(() => expect(screen.getByTestId("scope-strip").textContent).toMatch(/ · 3 of \d+ registered paths · /));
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

  expect(await screen.findByText(/No registered paths match/)).toBeTruthy();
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

  expect(await screen.findByText(/No registered paths match/)).toBeTruthy();
  expect(screen.queryByRole("table")).toBeNull();
});

it("shows a grouped table being read for another scope, not the last scope's emptiness", async () => {
  const { router } = renderRecord({ search: { machine: "gone", group: "t:project", measure: "paths" } });
  await screen.findByText(/No registered paths match/);

  let release!: () => void;
  const held = new Promise<void>((resolve) => { release = resolve; });
  answerWith(async (address) => { if (address === "/api/v1/paths/query") await held; return undefined; });
  await router.navigate({ to: "/", search: { machine: "labbox", group: "t:project", measure: "paths" } });

  const table = await screen.findByRole("table");
  expect(table.getAttribute("aria-busy")).toBe("true");
  expect(screen.queryByText(/No registered paths match/)).toBeNull();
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

  await screen.findByText(/No registered paths match|Registered paths/);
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

  await screen.findByText(/No registered paths match|Registered paths/);
  const picker = await openPicker();
  fireEvent.click(await within(picker).findByRole("option", { name: /^project/ }));
  await within(picker).findByRole("option", { name: /^Remove filter project: atlas/ });
  expect(queries.filter((query) => query.group_by?.[0] === "project" && query.group_limit === 1000).map((query) => query.filter)).toContainEqual({ query: "-owner:*" });

  fireEvent.click(await within(picker).findByRole("option", { name: /^Filter to project: beta/ }));
  await waitFor(() => expect(shownQuery()).toBe("project:atlas,beta -owner:*"));
});

it("offers List or Nested on a location's page, keeps the choice in nest=1, and disables it under a query, a grouping or another order", async () => {
  const user = userEvent.setup();
  const scope: RecordScope = { base: "/", path: "atlas", selfRegistered: true, storageID: work.id };
  const { router } = renderRecord({ scope });
  await recordList();

  const control = within(screen.getByTestId("controls-row")).getByRole("group", { name: "Show registered paths as" });
  expect(within(control).getByRole("button", { name: "List" }).getAttribute("aria-pressed")).toBe("true");
  await user.click(within(control).getByRole("button", { name: "Nested" }));
  await waitFor(() => expect(router.state.location.href).toBe("/?nest=1"));
  await user.click(within(screen.getByRole("group", { name: "Show registered paths as" })).getByRole("button", { name: "List" }));
  await waitFor(() => expect(router.state.location.href).toBe("/"));

  // Under List, no line, its live region held empty.
  expect(screen.getByRole("status", { name: "" }).className).toBe("nest-note");
  expect(document.querySelector(".nest-note")?.textContent).toBe("");

  const blocks: [RecordSearch, string, string][] = [
    [{ q: "atlas", nest: "1" }, "Showing matches as a list", "clear the search to use it"],
    [{ group: "t:kind", nest: "1" }, "Showing groups, not nested", "stop grouping to use it"],
    [{ sort: "-size", nest: "1" }, "Showing as a list in this order·Sort by path", "sort by path to use it"],
  ];
  for (const [search, line, tooltip] of blocks) {
    cleanup();
    const blockedPage = renderRecord({ scope, search });
    const blocked = await screen.findByRole("group", { name: "Show registered paths as" });
    expect(within(blocked).getByRole("button", { name: "Nested" }).hasAttribute("disabled")).toBe(true);
    expect(within(blocked).getByRole("button", { name: "List" }).getAttribute("aria-pressed")).toBe("true");
    expect(blocked.getAttribute("tabindex")).toBe("0");
    expect(blocked.getAttribute("aria-disabled")).toBe("true");
    // Said on the page, for a tap that shows no tooltip, and in the tooltip.
    expect(document.querySelector(".nest-note")?.textContent).toBe(line);
    await user.hover(blocked);
    expect((await screen.findByRole("tooltip")).textContent).toBe(`Nested shows every registered path in place; ${tooltip}`);
    if (!search.sort) continue;
    // The sort's own line puts the path order back, and Nested shows.
    await user.click(screen.getByRole("button", { name: "Sort by path" }));
    await waitFor(() => expect(blockedPage.router.state.location.href).toBe("/?nest=1"));
    await waitFor(() => expect(document.querySelector(".nest-note")?.textContent).toBe(""));
    expect(within(screen.getByRole("group", { name: "Show registered paths as" })).getByRole("button", { name: "Nested" }).getAttribute("aria-pressed")).toBe("true");
  }

  // The whole record has no Nested.
  cleanup();
  renderRecord();
  await recordList();
  expect(screen.queryByRole("group", { name: "Show registered paths as" })).toBeNull();
});

it("follows Show and Hide when nested: a hidden automatic registration stands, marked automatic, only where it holds registered paths", async () => {
  const user = userEvent.setup();
  const paths = [
    registered(work, "a"),
    registered(work, "a/auto", { registration_method: "parent" }),
    registered(work, "a/auto/manual"),
    registered(work, "lone", { registration_method: "object_count" }),
  ];
  const scope: RecordScope = { base: "/", path: "", selfRegistered: false, storageID: work.id };
  const { router } = renderRecord({ paths, scope, search: { nest: "1" } });

  const list = await recordList();
  // lone holds no registered path: left out. The line counts both automatic registrations.
  await waitFor(() => expect(rowNames()).toEqual(["a"]));
  expect(await screen.findByText("2 automatic registrations hidden")).toBeTruthy();
  expect(screen.getByTestId("all-row").textContent).toContain("All 2 registered paths");
  await user.click(await within(list).findByRole("button", { name: "Show the 1 registered path under a" }));
  await waitFor(() => expect(rowNames()).toEqual(["a", "auto"]));
  const folder = within(list).getAllByRole("listitem")[1];
  expect(folder.dataset.structure).toBe("true");
  expect(folder.querySelector(".path-automatic")?.textContent).toBe("automatic");
  await user.click(await within(folder).findByRole("button", { name: "Show the 1 registered path under a/auto" }));
  await waitFor(() => expect(rowNames()).toEqual(["a", "auto", "manual"]));

  await user.click(screen.getByRole("button", { name: "Show" }));
  await waitFor(() => expect(router.state.location.search.auto).toBe("1"));
  await waitFor(() => expect(rowNames()).toEqual(["a", "auto", "manual", "lone"]));
  expect(screen.getByTestId("all-row").textContent).toContain("All 4 registered paths");
  // The list is drawn again, the folder now marked as a registration.
  expect(within(await recordList()).getAllByRole("listitem")[1].querySelector(".path-automatic")?.textContent).toBe("automatic");

  await user.click(screen.getByRole("button", { name: "Hide them" }));
  await waitFor(() => expect(rowNames()).toEqual(["a", "auto", "manual"]));
});

it("lists the nearest registered paths when nested, and opens a row's own in place, one read a level", async () => {
  const user = userEvent.setup();
  const paths = [
    registered(work, "atlas", { observation: directory(300, 3) }),
    registered(work, "atlas/runs/42", { description: "Run 42" }),
    registered(work, "atlas/runs/42/ckpt/a"),
    registered(work, "atlas/runs/43"),
    registered(work, "notes.txt", { observation: { ...directory(10, 1), kind: "file", subtree: null } }),
  ];
  const scope: RecordScope = { base: "/", path: "", selfRegistered: false, storageID: work.id };
  const { fetcher, listQueries, router } = renderRecord({ paths, scope, search: { nest: "1" } });
  const levelReads = () => fetcher.mock.calls.map(([input]) => String(input)).filter((url) => url.startsWith(`/api/v1/storage/${work.id}/paths?`));

  const list = await recordList();
  await waitFor(() => expect(rowNames()).toEqual(["atlas", "notes.txt"]));
  expect(levelReads()).toEqual([`/api/v1/storage/${work.id}/paths?under_path=&nearest_descendants=true&include_automatic=true&limit=1000`]);
  // The list's own query is not asked; its totals row counts the location's paths.
  expect(listQueries()).toEqual([]);
  expect(screen.getByTestId("all-row").textContent).toContain("All 5 registered paths");

  const toggle = await within(list).findByRole("button", { name: "Show the 3 registered paths under atlas" });
  expect(toggle.getAttribute("aria-expanded")).toBe("false");
  expect(within(list).getAllByRole("listitem")[0].textContent).toContain("3 below");
  // A path with nothing under it has the slot and no count.
  const notes = within(list).getAllByRole("listitem")[1];
  expect(notes.querySelector(".nest-slot")?.childElementCount).toBe(0);
  expect(notes.textContent).not.toContain("below");

  const href = router.state.location.href;
  await user.click(toggle);
  await waitFor(() => expect(rowNames()).toEqual(["atlas", "Run 42", "runs/43", "notes.txt"]));
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  const run = within(list).getAllByRole("listitem")[1];
  expect(run.dataset.depth).toBe("1");
  expect(run.style.getPropertyValue("--nest-depth")).toBe("1");
  // The path from its parent row, the folder skipped between them as the dim part.
  expect(run.querySelector(".path-link bdi")?.textContent).toBe("runs/42");
  expect(run.querySelector(".path-parent")?.textContent).toBe("runs/");
  // Its tooltip, the path from the location; its level, one under the root's.
  expect(run.querySelector(".path-link")?.getAttribute("title")).toBe("Open atlas/runs/42");
  expect(run.getAttribute("aria-level")).toBe("2");
  expect(within(list).getAllByRole("listitem")[0].getAttribute("aria-level")).toBe("1");
  // Its count follows its copy button, so the button does not move when the count comes; Details still ends the line.
  const below = within(list).getAllByRole("listitem")[0].querySelector(".path-name > .nest-below");
  expect(below?.previousElementSibling?.classList.contains("copy-selector")).toBe(true);
  expect(below?.nextElementSibling?.classList.contains("row-details")).toBe(true);
  expect(levelReads()).toHaveLength(2);
  expect(levelReads()[1]).toBe(`/api/v1/storage/${work.id}/paths?under_path=atlas&nearest_descendants=true&include_automatic=true&limit=1000`);
  expect(router.state.location.href).toBe(href);

  // Right opens, Left closes, from the keyboard.
  const inner = await within(list).findByRole("button", { name: "Show the 1 registered path under atlas/runs/42" });
  inner.focus();
  await user.keyboard("{ArrowRight}");
  await waitFor(() => expect(rowNames()).toEqual(["atlas", "Run 42", "ckpt/a", "runs/43", "notes.txt"]));
  expect(within(list).getAllByRole("listitem")[2].dataset.depth).toBe("2");
  await user.keyboard("{ArrowLeft}");
  await waitFor(() => expect(rowNames()).toEqual(["atlas", "Run 42", "runs/43", "notes.txt"]));

  // A level closed and opened again is not read again.
  await user.click(toggle);
  await waitFor(() => expect(rowNames()).toEqual(["atlas", "notes.txt"]));
  await user.click(toggle);
  await waitFor(() => expect(rowNames()).toEqual(["atlas", "Run 42", "runs/43", "notes.txt"]));
  expect(levelReads()).toHaveLength(3);
  expect(listQueries()).toEqual([]);
});

it("finds the rows that were open, two levels down, after leaving the page and coming back with Back, reading no level again", async () => {
  const user = userEvent.setup();
  const paths = [registered(work, "atlas"), registered(work, "atlas/runs/42"), registered(work, "atlas/runs/42/ckpt/a"), registered(work, "beta")];
  const scope: RecordScope = { base: "/", path: "", selfRegistered: false, storageID: work.id };
  const { fetcher, router } = renderRecord({ paths, scope, search: { nest: "1" } });
  const levelReads = () => fetcher.mock.calls.map(([input]) => String(input)).filter((url) => url.startsWith(`/api/v1/storage/${work.id}/paths?`));

  const list = await recordList();
  await user.click(await within(list).findByRole("button", { name: "Show the 2 registered paths under atlas" }));
  await user.click(await within(list).findByRole("button", { name: "Show the 1 registered path under atlas/runs/42" }));
  await waitFor(() => expect(rowNames()).toEqual(["atlas", "runs/42", "ckpt/a", "beta"]));
  expect(levelReads()).toHaveLength(3);

  act(() => router.history.push("/elsewhere"));
  expect(await screen.findByText("Elsewhere")).toBeTruthy();
  expect(screen.queryByRole("list", { name: "Registered path list" })).toBeNull();
  act(() => router.history.back());

  await waitFor(() => expect(rowNames()).toEqual(["atlas", "runs/42", "ckpt/a", "beta"]));
  const [atlas, run] = within(screen.getByRole("list", { name: "Registered path list" })).getAllByRole("listitem");
  expect(within(atlas).getByRole("button", { name: /under atlas$/ }).getAttribute("aria-expanded")).toBe("true");
  expect(within(run).getByRole("button", { name: /under atlas\/runs\/42$/ }).getAttribute("aria-expanded")).toBe("true");
  expect(levelReads()).toHaveLength(3);
});

it("pages a nested level below the location with its own Load more, named by that level", async () => {
  const user = userEvent.setup();
  const paths = [registered(work, "atlas"), ...["a", "b", "c", "d", "e"].map((name) => registered(work, `atlas/${name}`)), registered(work, "beta")];
  const scope: RecordScope = { base: "/", path: "", selfRegistered: false, storageID: work.id };
  const { fetcher } = renderRecord({ pageSize: 2, paths, scope, search: { nest: "1" } });
  const levelReads = () => fetcher.mock.calls.map(([input]) => String(input)).filter((url) => url.startsWith(`/api/v1/storage/${work.id}/paths?`));

  const list = await recordList();
  await waitFor(() => expect(rowNames()).toEqual(["atlas", "beta"]));
  await user.click(await within(list).findByRole("button", { name: "Show the 5 registered paths under atlas" }));
  // The level's line, which names no path, closes its rows.
  await waitFor(() => expect(rowNames()).toEqual(["atlas", "a", "b", "", "beta"]));
  const line = within(list).getByText("Showing 2 of 5 under atlas").closest("li")!;
  expect(line.nextElementSibling?.textContent).toContain("beta");

  const more = within(line).getByRole("button", { name: "Load more under atlas" });
  await user.click(more);
  await waitFor(() => expect(rowNames()).toEqual(["atlas", "a", "b", "c", "d", "", "beta"]));
  expect(within(list).getByText("Showing 4 of 5 under atlas")).toBeTruthy();
  // The same button, still focused, for the next page.
  expect(document.activeElement).toBe(more);
  expect(levelReads().at(-1)).toBe(`/api/v1/storage/${work.id}/paths?under_path=atlas&nearest_descendants=true&include_automatic=true&limit=1000&cursor=c-2`);
  await user.click(more);
  await waitFor(() => expect(rowNames()).toEqual(["atlas", "a", "b", "c", "d", "e", "beta"]));
  expect(within(list).queryByRole("button", { name: /^Load more/ })).toBeNull();
  expect(levelReads()).toHaveLength(4);
});

it("shows a query's matches as a list under nest=1, says so, and nests again once the query is cleared", async () => {
  const user = userEvent.setup();
  const paths = [registered(work, "atlas"), registered(work, "atlas/runs/42"), registered(work, "beta")];
  const scope: RecordScope = { base: "/", path: "", selfRegistered: false, storageID: work.id };
  const { listQueries, router } = renderRecord({ paths, scope, search: { nest: "1", q: "atlas" } });

  await waitFor(() => expect(rowNames()).toEqual(["atlas", "atlas/runs/42"]));
  expect(listQueries()).toHaveLength(1);
  const note = screen.getByText("Showing matches as a list");
  expect(note.getAttribute("role")).toBe("status");
  // Under the controls row.
  expect(note.previousElementSibling?.getAttribute("data-testid")).toBe("controls-row");
  expect(screen.queryByRole("button", { name: /^Show the / })).toBeNull();

  await user.click(screen.getByRole("button", { name: "Clear the search" }));
  await waitFor(() => expect(rowNames()).toEqual(["atlas", "beta"]));
  expect(router.state.location.href).toBe("/?nest=1");
  expect(screen.queryByText("Showing matches as a list")).toBeNull();
  expect(await screen.findByRole("button", { name: "Show the 1 registered path under atlas" })).toBeTruthy();
  expect(listQueries()).toHaveLength(1);
});

it("counts the paths under a nested row only once the row has stayed on screen, and none for a row scrolled past", async () => {
  const observed = new Map<Element, IntersectionObserverCallback>();
  class FakeObserver {
    constructor(private readonly callback: IntersectionObserverCallback) {}
    observe(element: Element) { observed.set(element, this.callback); }
    unobserve() {}
    disconnect() {}
  }
  vi.stubGlobal("IntersectionObserver", FakeObserver);
  const paths = [registered(work, "atlas"), registered(work, "atlas/runs/42"), registered(work, "beta"), registered(work, "beta/x")];
  const scope: RecordScope = { base: "/", path: "", selfRegistered: false, storageID: work.id };
  const { queries } = renderRecord({ paths, scope, search: { nest: "1" } });
  const rowCounts = () => queries.filter((query) => query.limit === 1 && query.filter?.under_path).map((query) => query.filter?.under_path);

  await waitFor(() => expect(rowNames()).toEqual(["atlas", "beta"]));
  await new Promise((resolve) => setTimeout(resolve, 20));
  expect(rowCounts()).toEqual([]);
  const [atlas, beta] = within(screen.getByRole("list", { name: "Registered path list" })).getAllByRole("listitem");
  const shown = (row: HTMLElement, on: boolean) => {
    const slot = row.querySelector(".nest-slot")!;
    act(() => observed.get(slot)?.([{ isIntersecting: on, target: slot } as IntersectionObserverEntry], {} as IntersectionObserver));
  };

  // Both rows pass by quicker than the dwell: nothing is counted.
  shown(atlas, true);
  shown(beta, true);
  await new Promise((resolve) => setTimeout(resolve, 100));
  shown(atlas, false);
  shown(beta, false);
  await new Promise((resolve) => setTimeout(resolve, 300));
  expect(rowCounts()).toEqual([]);

  // One that stays is.
  shown(atlas, true);
  expect(await within(atlas).findByRole("button", { name: "Show the 1 registered path under atlas" })).toBeTruthy();
  expect(rowCounts()).toEqual(["atlas"]);
});
