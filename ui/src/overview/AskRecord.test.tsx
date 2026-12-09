import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider, useRouterState } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import type { components } from "../api/v1.gen";
import { parseRecordSearch, parseSearch, type RecordSearch, stringifySearch } from "../navigation";
import { archive, archiveRoot, page } from "../test/v1";
import { directory, registered } from "../test/v1-record";
import { Panel, PanelFolds } from "./charts";
import { AskRecord } from "./AskRecord";

type PathQuery = components["schemas"]["PathQuery"];

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const view = (fields: Record<string, unknown>) => JSON.stringify(fields);

/** views are a storage root's pinned views: a list and a grouping in the current form, and one in the older. */
const views = {
  "ui.view.failed-runs": view({ title: "Failed runs, largest first", question: "Which runs failed and still hold the most data?", note: "Run folders whose latest run failed.", order: 1, query: "view=paths&q=outcome:failed&sort=-size&cols=t:pipeline,a:nextflow.work-dir" }),
  "ui.view.by-pipeline": view({ title: "Where the space goes", note: "Each pipeline's storage.", answer: "sigma leads", order: 2, query: "view=paths&group=t:pipeline&across=t:area" }),
  "ui.view.old-form": view({ title: "Old failed runs", note: "Stored before the query language.", order: 3, query: "view=paths&dt.outcome=failed&sort=size-desc" }),
};

const groupValue = (value: string | null, paths: number, bytes: number) => ({
  value, path_count: paths, file_count: paths * 10, size_bytes: bytes, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 0, size_unknown_count: 0,
  unobserved_count: 0, truncated_count: 0, needs_refresh_count: 0, cost_unknown_count: 0, estimated_storage_cost: null, attributes: {}, columns: [],
});

/** renderAsk renders Ask this record at a location of the archive, and keeps each query it is asked. */
function renderAsk({ attributes = views, relativePath = "", search = "" }: { attributes?: Record<string, string>; relativePath?: string; search?: string } = {}) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const asked: PathQuery[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const path = String(input).split("?", 1)[0];
    if (path === "/api/v1/storage") return Response.json(page([archive]));
    if (path === `/api/v1/storage/${archive.id}/path`) return Response.json({ ...archiveRoot, attributes });
    if (path !== "/api/v1/paths/query") return Response.json({ error: { code: "NOT_FOUND", message: `no answer for ${path}`, details: {}, request_id: null } }, { status: 404 });

    const query = JSON.parse(String(init?.body)) as PathQuery;
    asked.push(query);
    if (query.group_by) return Response.json({ items: [], total: 0, next_cursor: null, groups: { pipeline: { storages: [], total_values: 9, values: [groupValue("sigma", 12, 3 * 1024 ** 4), groupValue("atlas", 7, 1024 ** 4), groupValue(null, 2, 1024 ** 3)] } } });
    return Response.json({
      total: 499, next_cursor: "more", groups: {},
      items: [
        registered(archive, `${relativePath}atlas/results-dev/`, { description: "Results of the dev branch.", tags: { pipeline: "atlas" }, attributes: { "nextflow.work-dir": "s3://example-archive/work/atlas/work-dev" }, observation: { ...directory(2 * 1024 ** 4, 50), kind: "prefix" } }),
        registered(archive, `${relativePath}delta/results-dev/`, { inherited: { pipeline: { value: "delta", from: "delta/" } }, observation: { ...directory(1024 ** 3, 5), kind: "prefix" } }),
      ],
    });
  }));

  const Page = () => {
    const current = useRouterState({ select: (state) => state.location.search }) as RecordSearch;
    return <AskRecord base="/s/archive" kind="bucket" relativePath={relativePath} resource={{ id: archive.id, slug: "archive" }} search={current} />;
  };
  const router = createRouter({ routeTree: createRootRoute({ component: Page, validateSearch: parseRecordSearch }), history: createMemoryHistory({ initialEntries: [`/s/archive${search}`] }), parseSearch, stringifySearch, trailingSlash: "preserve" });
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><RouterProvider router={router} /></QueryClientProvider>);
  return { asked, router };
}

const question = (name: RegExp) => screen.findByRole("button", { name });

it("answers the first pinned view in place, and only the open one", async () => {
  const { asked } = renderAsk();
  const first = await question(/Which runs failed and still hold the most data\?/);
  expect(first.getAttribute("aria-expanded")).toBe("true");
  const section = within(screen.getByRole("region", { name: "Ask this record" }));

  // The list's first paths, each with its description, the view's columns, the one that leads somewhere first, and its size.
  const rows = (await section.findAllByRole("row")).map((row) => within(row).getAllByRole(row.querySelector("th") ? "columnheader" : "cell").map((cell) => cell.textContent));
  expect(rows).toEqual([
    ["Path", "work-dir", "pipeline", "Size"],
    ["atlas/results-dev/Results of the dev branch.", "work/atlas/work-dev", "atlas", "2.0 TiB"],
    ["delta/results-dev/", "—", "delta", "1.0 GiB"],
  ]);
  // A registered row opens its own page, and an attribute that names a place here stays a link.
  expect(section.getByTitle("atlas/results-dev/").getAttribute("href")).toBe("/s/archive/atlas/results-dev/");
  expect(section.getByRole("link", { name: "work/atlas/work-dev" }).getAttribute("href")).toBe("/s/archive/work/atlas/work-dev/");
  // The command that prints the same, and all of it in Registered paths.
  expect(section.getByText("varve find archive: -q outcome:failed --sort size --reverse -L 5")).toBeTruthy();
  expect(section.getByRole("button", { name: "Copy command" })).toBeTruthy();
  expect(section.getByRole("link", { name: "Open all 499 in Registered paths →" }).getAttribute("href")).toBe("/s/archive?view=paths&sort=-size&q=outcome%3Afailed&cols=t%3Apipeline%2Ca%3Anextflow.work-dir");
  expect(section.getByText("saved view “Failed runs, largest first”")).toBeTruthy();
  // Its line is what was read; a closed question says its stored answer, or its note, and asks nothing.
  expect(first.textContent).toBe("Which runs failed and still hold the most data?499 registered paths · the largest atlas/results-dev/, 2.0 TiB");
  expect((await question(/Where the space goes/)).textContent).toBe("Where the space goessigma leads");
  expect((await question(/Old failed runs/)).textContent).toBe("Old failed runsStored before the query language.");
  expect(asked).toEqual([{ filter: { storage_ids: [archive.id], under_path: "", strictly_under: true, query: "outcome:failed" }, sort: "file_size", direction: "desc", item_attributes: ["nextflow.work-dir"], limit: 5 }]);
  expect(section.getByRole("link", { name: "Ask your own in Registered paths →" }).getAttribute("href")).toBe("/s/archive?view=paths");
});

it("opens one question at a time and keeps which in the address", async () => {
  const { asked, router } = renderAsk();
  await userEvent.click(await question(/Where the space goes/));
  await waitFor(() => expect(router.state.location.href).toBe("/s/archive?view=overview&ask=by-pipeline"));
  expect((await question(/Which runs failed/)).getAttribute("aria-expanded")).toBe("false");

  // A grouping answers with its leading values, each opening its paths, and the figures the command prints.
  const section = within(screen.getByRole("region", { name: "Ask this record" }));
  expect((await section.findAllByRole("row")).map((row) => row.textContent)).toEqual(["pipelinePathsFilesSize", "sigma121203.0 TiB", "atlas7701.0 TiB", "No value2201.0 GiB"]);
  expect(section.getByRole("link", { name: "atlas" }).getAttribute("href")).toBe("/s/archive?view=paths&q=pipeline%3Aatlas");
  expect(section.getByRole("link", { name: "No value" }).getAttribute("href")).toBe("/s/archive?view=paths&q=-pipeline%3A*");
  expect(section.getByText("varve find archive: --group-by pipeline --group-limit 6")).toBeTruthy();
  expect(section.getByRole("link", { name: "Open all 9 values in Registered paths →" }).getAttribute("href")).toBe("/s/archive?view=paths&group=t%3Apipeline&across=t%3Aarea");
  expect(asked.at(-1)).toEqual({ filter: { storage_ids: [archive.id], under_path: "", strictly_under: true }, include: ["groups"], group_by: ["pipeline"], group_sort: "size", group_limit: 6 });

  // Pressing the open question closes it, which the address says too; the first, opened again, is the bare address.
  await userEvent.click(await question(/Where the space goes/));
  await waitFor(() => expect(router.state.location.href).toBe("/s/archive?view=overview&ask=-"));
  expect(screen.queryAllByRole("button", { expanded: true })).toEqual([]);
  await userEvent.click(await question(/Which runs failed/));
  await waitFor(() => expect(router.state.location.href).toBe("/s/archive?view=overview"));
  expect((await question(/Which runs failed/)).getAttribute("aria-expanded")).toBe("true");
});

it("shows a view in an older form with its note and a way to open it, and no answer", async () => {
  const { asked } = renderAsk({ search: "?view=overview&ask=old-form" });
  expect((await question(/Old failed runs/)).getAttribute("aria-expanded")).toBe("true");
  const section = within(screen.getByRole("region", { name: "Ask this record" }));
  expect(section.getByText("Stored before the query language. This view is stored in a form this page does not read, so its answer is not shown here.")).toBeTruthy();
  expect(section.getByRole("link", { name: "Open the view →" }).getAttribute("href")).toBe("/s/archive?view=paths&sort=size-desc");
  expect(section.queryByRole("table")).toBeNull();
  expect(section.queryByText(/varve find/)).toBeNull();
  expect(asked).toEqual([]);
});

it("answers of the folder it is in, without the storage's own stored answer", async () => {
  const { asked } = renderAsk({ relativePath: "sigma/", search: "?view=overview&ask=by-pipeline" });
  const open = await question(/Where the space goes/);
  await waitFor(() => expect(open.textContent).toBe("Where the space goessigma 3.0 TiB · atlas 1.0 TiB · 7 more"));
  expect(screen.getByText("varve find archive:sigma/ --group-by pipeline --group-limit 6")).toBeTruthy();
  expect(asked[0].filter).toEqual({ storage_ids: [archive.id], under_path: "sigma/", strictly_under: true });
});

it("shows eight views and a way to the rest, and nothing where none is pinned", async () => {
  const many = Object.fromEntries(Array.from({ length: 10 }, (_, index) => [`ui.view.v${index}`, view({ title: `View ${index}`, order: index, query: "view=paths" })]));
  renderAsk({ attributes: many });
  await question(/View 0/);
  expect(within(screen.getByRole("list")).getAllByRole("button").filter((button) => button.hasAttribute("aria-expanded")).map((button) => button.textContent?.slice(0, 6))).toEqual(["View 0", "View 1", "View 2", "View 3", "View 4", "View 5", "View 6", "View 7"]);
  expect(screen.getByText(/2 more pinned views/)).toBeTruthy();
  cleanup();

  renderAsk({ attributes: {} });
  await waitFor(() => expect(vi.mocked(fetch)).toHaveBeenCalled());
  expect(screen.queryByRole("region", { name: "Ask this record" })).toBeNull();
});

it("folds a panel to one row with its summary, and opens it in place", async () => {
  const toggle = { open: false, toggle: vi.fn() };
  render(<PanelFolds.Provider value={{ "overview-size": "typical file 1.3 KiB" }}>
    <Panel control={<span>legend</span>} id="overview-size" title="File size"><p>the bands</p></Panel>
    <Panel id="overview-modified" title="Last modified" toggle={toggle}><p>the timeline</p></Panel>
  </PanelFolds.Provider>);
  const row = screen.getByRole("button", { name: "File size typical file 1.3 KiB" });
  expect(row.getAttribute("aria-expanded")).toBe("false");
  expect(screen.queryByText("the bands")).toBeNull();
  await userEvent.click(row);
  expect(row.getAttribute("aria-expanded")).toBe("true");
  expect(within(screen.getByRole("region", { name: "File size" })).getByText("the bands")).toBeTruthy();
  expect(screen.getByText("legend")).toBeTruthy();
  await userEvent.click(row);
  expect(screen.queryByText("the bands")).toBeNull();

  // A panel that reads on opening follows its row, so the read starts then.
  await userEvent.click(screen.getByRole("button", { name: "Last modified" }));
  expect(toggle.toggle).toHaveBeenCalledOnce();
  expect(screen.queryByText("the timeline")).toBeNull();
});

it("says a closed panel is read when opened, where panels are not folded", () => {
  render(<Panel id="overview-modified" title="Last modified" toggle={{ open: false, toggle: () => undefined }}><p>the timeline</p></Panel>);
  expect(screen.getByRole("button", { name: "Last modified" }).getAttribute("aria-expanded")).toBe("false");
  expect(screen.getByText("Read when opened: there are too many files here to count this with the rest.")).toBeTruthy();
  expect(screen.queryByText("the timeline")).toBeNull();
});
