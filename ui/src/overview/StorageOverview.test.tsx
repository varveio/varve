import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider, useRouterState } from "@tanstack/react-router";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { machineKeys } from "../api/v1/machines";
import { type PathUsage, usageQuery } from "../api/v1/usage";
import { overviewPartsQuery, pageParts, pageQuery } from "./analysis";
import { pathKeys, type Path } from "../api/v1/paths";
import type { PathGroupValue } from "../record/model";
import type { Cost } from "./cost";
import { pathRowFromRegistration, pathRecordQuery } from "../explorer/legacyRows";
import type { StorageResource } from "../explorer/StorageExplorer";
import { parseRecordSearch, parseSearch, type RecordSearch, stringifySearch } from "../navigation";
import type { SizeBand } from "../record/query";
import { AddTagProvider } from "../paths/addTag";
import { TagsPart } from "../paths/PathRecord";
import { machineFilesystems } from "../storage/machines";
import { entryPage, folder } from "../test/overview-page";
import { archive, archiveRoot, devbox, Failure, fakeAPI, page, readOnlyRecord, record, work } from "../test/v1";
import { archiveExternal } from "../test/v1-inventories";
import { archiveOverview, atlasUsage, directFiles, measure, usageChild, unpricedCost, workUsage as workUsageFixture } from "../test/v1-usage";
import { registered } from "../test/v1-record";
import { MeasureSwitch, StorageOverview } from "./StorageOverview";

const bucket = { id: archive.id, slug: "archive" } satisfies StorageResource;

/** parts is the `include` of the page's parts read, as it is sent: once per part. */
const parts = new URLSearchParams(pageParts.map((part) => ["include", part])).toString();

/** included is the parts a read asked for, comma-joined to compare, or null when it asked for none. */
function included(url: URL) {
  return url.searchParams.has("include") ? url.searchParams.getAll("include").join(",") : null;
}

beforeEach(() => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

/** PathAnswers answer `getPath` in `resource` by the path it asks for. */
type PathAnswers = Record<string, () => Response | Promise<Response>>;

type OverviewOptions = {
  /** asks draws the Overview as a location's lens does: the slim totals, Ask this record, the panels folded. */
  asks?: boolean;
  address?: string;
  cached?: [readonly unknown[], unknown][];
  controls?: React.ReactNode;
  header?: React.ReactNode;
  hold?: (url: URL) => Promise<void> | undefined;
  kind?: "bucket" | "filesystem";
  machine?: string;
  paths?: PathAnswers;
  relativePath?: string;
  resource?: StorageResource;
  search?: Record<string, string>;
  staleTime?: number;
};

/**
 * renderOverview renders a storage path's Overview. It seeds the given cache entries before the
 * visit, and waits for any hold on a request before returning the answer.
 */
function renderOverview(answers: Record<string, unknown>, {
  address = "/s/archive", asks, cached = [], controls, header, hold, kind = "bucket",
  machine, paths, relativePath = "", resource = bucket, search = {}, staleTime,
}: OverviewOptions = {}) {
  const api = fakeAPI({ "/api/v1/tag-keys": page([]), ...answers });
  const fetcher = paths || hold ? vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    const pending = hold?.(url);
    if (pending) await pending;
    const answer = url.pathname === `/api/v1/storage/${resource.id}/path` ? paths?.[url.searchParams.get("path") ?? ""] : undefined;
    return answer ? answer() : api.fetcher(input);
  }) : api.fetcher;
  if (fetcher !== api.fetcher) vi.stubGlobal("fetch", fetcher);

  const Page = () => {
    const current = useRouterState({ select: (state) => state.location.search }) as RecordSearch;
    if (useRouterState({ select: (state) => state.location.pathname }) === "/away") return null;
    const page = <>
      <MeasureSwitch base="/s/archive" relativePath={relativePath} search={current} storageID={resource.id} />
      <StorageOverview asks={asks} controls={controls} kind={kind} machine={machine} relativePath={relativePath} resource={resource} search={current} />
    </>;
    return header === undefined ? page : <AddTagProvider>{header}{page}</AddTagProvider>;
  };
  const query = new URLSearchParams(search).toString();
  const router = createRouter({ routeTree: createRootRoute({ component: Page, validateSearch: parseRecordSearch }), history: createMemoryHistory({ initialEntries: [`${address}${query ? `?${query}` : ""}`] }), parseSearch, stringifySearch, trailingSlash: "preserve" });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime } } });
  // The app has read the record before it shows an Overview, so the Overview does not read it.
  client.setQueryDefaults(machineKeys.record, { staleTime: Infinity });
  client.setQueryData(machineKeys.record, record);
  for (const [key, value] of cached) client.setQueryData(key, value);
  render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);

  return { ...api, client, fetcher, router };
}

/** registeredAt is `getPath`'s answer for a registered path. */
function registeredAt(path: string, description: string | null) {
  return () => Response.json({ ...archiveRoot, path, description });
}

/** refusedAt is `getPath`'s PATH_NOT_REGISTERED answer for `path`, naming the nearest registered path above it. */
function refusedAt(path: string, nearest: unknown) {
  const details = { storage_id: archive.id, path, nearest_registered_path: nearest };
  return () => Response.json({ error: { code: "PATH_NOT_REGISTERED", message: `${path} is not registered in archive`, details, request_id: null } }, { status: 404 });
}

/** rows are a table's body rows, each its cells' text. */
function rows(name: string) {
  const table = within(screen.getByRole("region", { name })).getAllByRole("table")[0];
  return within(table).getAllByRole("row").slice(1).map((row) => within(row).getAllByRole("cell").map((cell) => cell.querySelector(".overview-name-line")?.textContent ?? (() => {
    const copy = cell.cloneNode(true) as HTMLElement;
    copy.querySelectorAll(".overview-mobile-facts details").forEach((detail) => detail.remove());
    return copy.textContent;
  })()));
}

it("reads a Bucket prefix's Overview and shows its totals, its folders by size with their shares, and the files directly there", async () => {
  const { fetcher } = renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: atlasUsage, [`/api/v1/storage/${archive.id}/path`]: archiveRoot }, { relativePath: "atlas/" });

  expect(await screen.findByRole("region", { name: "Totals" })).toBeTruthy();
  // The files no registered path in atlas/ holds send one read for the registered path above it.
  // With no tag key in the record, the Tags panel asks nothing more.
  await screen.findByText("No tags on the registered paths below here yet.");
  // The folders' descriptions and last writes come from one page of the same inventory's entries.
  await waitFor(() => expect(fetcher.mock.calls.map((call) => String(call[0]))).toEqual([
    `/api/v1/storage/${archive.id}/usage?path=atlas%2F`,
    // The registered paths here, one of which may have been measured since.
    `/api/v1/storage/${archive.id}/paths?under_path=atlas%2F&nearest_descendants=true&include_automatic=true&limit=1000`,
    `/api/v1/storage/${archive.id}/entries?path=atlas%2F&source=inventory&sort=kind&direction=desc&limit=1000`,
    `/api/v1/storage/${archive.id}/path?path=`,
    // The Tags panel reads the Bucket root's featured keys.
    `/api/v1/storage/${archive.id}/path?path=`,
    // In the record counts the registered paths here and reads the tag keys, which Tags reads again once stale.
    "/api/v1/paths/query",
    "/api/v1/tag-keys?limit=1000",
    `/api/v1/storage/${archive.id}/usage?${parts}&path=atlas%2F`,
    "/api/v1/tag-keys?limit=1000",
  ]));
  expect(screen.getByRole("region", { name: "Totals" }).textContent).toBe("7.7 GiBsize322files");
  expect(rows("Folders")).toEqual([
    ["2026/", "", "7.7 GiB", ">99%", "—"],
    ["drafts/", "", "3.5 MiB", "<1%", "—"],
    ["Files directly here2 files · <1% share", "", "1.0 KiB", "<1%", ""],
  ]);
  // A folder opens this storage's Overview of it; its other measure is its hover.
  const folder = within(screen.getByRole("region", { name: "Folders" })).getByRole("link", { name: "2026/" });
  expect(folder.getAttribute("href")).toBe("/s/archive/atlas/2026/?view=overview");
  expect(folder.closest("tr")?.getAttribute("title")).toBe("Size: 7.7 GiB · 310 files");
});

it("notes a registered path here measured after the inventory, as Inside does, and none that is not", async () => {
  const measured = (path: string, through: string, inventory: string | null = null) => ({ ...archiveRoot, path, observation: { ...archiveRoot.observation, observed_at: through, current_through: through, inventory_id: inventory } });
  const usage = { ...atlasUsage, observed_at: "2026-11-24T03:10:00Z", current_through: "2026-11-24T03:10:00Z" } satisfies PathUsage;
  const older = measured("atlas/2025/", "2026-11-24T03:10:00Z");
  // A refresh written into the inventory in use is one of its figures.
  const written = measured("atlas/2024/", "2026-11-25T09:00:00Z", usage.inventory_id);
  const newer = measured("atlas/2026/", "2026-11-25T09:00:00Z");
  const answers = (paths: unknown[]) => ({ [`/api/v1/storage/${archive.id}/usage`]: usage, [`/api/v1/storage/${archive.id}/paths`]: page(paths) });

  renderOverview(answers([older, written, newer]), { relativePath: "atlas/" });
  const note = await screen.findByRole("link", { name: "Newer refresh inside: 2026" });
  expect(note.getAttribute("href")).toBe("/s/archive/atlas/2026/");

  cleanup();
  const { client } = renderOverview(answers([older, written]), { relativePath: "atlas/" });
  await screen.findByRole("region", { name: "Totals" });
  await waitFor(() => expect(client.isFetching()).toBe(0));
  expect(screen.queryByText(/Newer refresh/)).toBeNull();
});

it.each([
  [{}, "varve du archive:atlas/"],
  [{ "o.q": "ext:bam file_size:>=1GiB" }, "varve du archive:atlas/ -q 'ext:bam file_size:>=1GiB'"],
])("prints the du command of what the Overview counts, its filter %j included", async (search, command) => {
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: atlasUsage }, { asks: true, relativePath: "atlas/", search });

  const folders = await screen.findByRole("region", { name: "Folders" });
  expect(folders.querySelector(".overview-command")?.getAttribute("title")).toBe(command);
});

it("says a folder counted whole from the stored totals above it lists no folders, and reads no entries for them", async () => {
  const whole = { ...atlasUsage, direct: { ...directFiles(measure(0, 0)), file_count: null, size_bytes: null, allocated_bytes: null, estimated_storage_cost: null }, children: [], totals_only: true } satisfies PathUsage;
  const { fetcher } = renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: whole, [`/api/v1/storage/${archive.id}/path`]: archiveRoot }, { relativePath: "atlas/" });

  const note = await within(await screen.findByRole("region", { name: "Folders" })).findByText(/counted whole, from the stored totals of the registered path above it/);
  // A count registers a folder this large, which lists them.
  expect(note.textContent).toBe("The folders and files in this folder are not listed: it is counted whole, from the stored totals of the registered path above it. Run an inventory analysis to list them.");
  expect(screen.getByRole("region", { name: "Totals" }).textContent).toBe("7.7 GiBsize322files");
  expect(within(screen.getByRole("region", { name: "Folders" })).queryByRole("table")).toBeNull();
  expect(fetcher.mock.calls.map((call) => String(call[0])).filter((url) => url.includes("/entries?"))).toEqual([]);
});

it("says to register a folder counted whole from a truncated inventory, of which a count registers no folder by its objects", async () => {
  const whole = { ...atlasUsage, coverage: "truncated", direct: { ...directFiles(measure(0, 0)), file_count: null, size_bytes: null, allocated_bytes: null, estimated_storage_cost: null }, children: [], totals_only: true } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: whole, [`/api/v1/storage/${archive.id}/path`]: archiveRoot }, { relativePath: "atlas/" });

  const note = await within(await screen.findByRole("region", { name: "Folders" })).findByText(/counted whole, from the stored totals of the registered path above it/);
  expect(note.textContent).toBe("The folders and files in this folder are not listed: it is counted whole, from the stored totals of the registered path above it. Register this folder to list them.");
});

it("says on a folder counted whole that it has no ages, sizes, types or timeline, in words, and each opened panel says so", async () => {
  const unavailable = ["panel_path", "timeline", "ages", "size_bands", "types"] as const;
  const whole = { ...atlasUsage, subtree: { ...atlasUsage.subtree, file_count: 2_000_000 }, direct: { ...directFiles(measure(0, 0)), file_count: null, size_bytes: null, allocated_bytes: null, estimated_storage_cost: null }, children: [], totals_only: true, unavailable_parts: [...unavailable] } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: whole, [`/api/v1/storage/${archive.id}/path`]: archiveRoot }, { relativePath: "atlas/" });

  const note = await screen.findByText(/^Not shown: /);
  expect(note.textContent).toBe("Not shown: the single folder below, this timeline unit, the file ages, the file sizes, the file types. This path is counted whole, from the stored totals of the registered path above it.");
  for (const title of ["File size", "Last modified"]) {
    const panel = within(await screen.findByRole("region", { name: title }));
    fireEvent.click(panel.getByRole("button", { name: title }));
    expect((await panel.findByText(/counted whole/)).textContent).toBe("Not shown: this path is counted whole, from the stored totals of the registered path above it.");
    expect(panel.queryByText(/A month or coarser/)).toBeNull();
  }
});

it("reads a Bucket key that names an object without parts, which it has none of, in one read the measure switch shares", async () => {
  const object = { ...atlasUsage, path: "atlas/notes.txt", subtree: measure(0, 0), direct: directFiles(measure(0, 0)), children: [], registered: [], unregistered: measure(0, 0) } satisfies PathUsage;
  const { fetcher } = renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: object }, { address: "/s/archive/atlas/notes.txt", relativePath: "atlas/notes.txt" });

  await screen.findByText("No files here.");
  expect(fetcher.mock.calls.map((call) => String(call[0])).filter((url) => url.includes("/usage"))).toEqual([
    `/api/v1/storage/${archive.id}/usage?path=atlas%2Fnotes.txt`,
  ]);
  expect(screen.queryByText(/INVALID_PATH/)).toBeNull();
});

it("keeps a Bucket key the server answered as the key", async () => {
  const object = { ...atlasUsage, path: "atlas/notes.txt", subtree: measure(0, 0), direct: directFiles(measure(0, 0)), children: [], registered: [], unregistered: measure(0, 0) } satisfies PathUsage;
  const { router } = renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: object }, { address: "/s/archive/atlas/notes.txt", relativePath: "atlas/notes.txt" });

  await screen.findByText("No files here.");
  expect(router.state.location.pathname).toBe("/s/archive/atlas/notes.txt");
});

/** totalsCells are the totals strip's cells as they read on screen. */
async function totalsCells() {
  const strip = await screen.findByRole("region", { name: "Totals" });

  return [...strip.querySelectorAll(".overview-total")].map((cell) => cell.textContent);
}

/**
 * cssRule is the declarations of the top-level one-line rule for `selector` in design.css, by
 * property. jsdom lays nothing out, so layout is asserted on the rules themselves.
 */
async function cssRule(selector: string): Promise<Record<string, string>> {
  const { readFileSync } = await vi.importActual<{ readFileSync(path: URL, encoding: "utf8"): string }>("node:fs");
  const { URL: NodeURL } = await vi.importActual<{ URL: typeof URL }>("node:url");
  const css = readFileSync(new NodeURL("../design.css", import.meta.url), "utf8");
  const line = css.split("\n").find((text) => text.startsWith(`${selector} {`)) ?? "";

  return Object.fromEntries((line.match(/\{(.*)\}/)?.[1] ?? "").split(";").map((part) => part.split(":").map((side) => side.trim())).filter(([property]) => property));
}

/** workResource is work as the Overview's page names it. */
const workResource = { id: work.id, slug: "work" } satisfies StorageResource;

/** workUsage gives the root measures a whole-Filesystem listing can report. */
const workUsage = {
  ...workUsageFixture,
  subtree: { ...workUsageFixture.subtree, allocated_bytes: null },
  unregistered: { ...workUsageFixture.unregistered, allocated_bytes: null },
} satisfies PathUsage;

/** analysisOf is `getUsage`'s answer for `overview` with the page's parts, the panels given. */
function analysisOf(overview: PathUsage, panels: Record<string, unknown> = {}) {
  return { ...overview, ...panels };
}

it("opens a Filesystem's Overview with its totals strip: size, files and the volume's disk with its bar", async () => {
  const GiB = 1024 ** 3;
  const space = { total_bytes: 926 * GiB, free_bytes: 70 * GiB, available_bytes: 60 * GiB, measured_at: "2026-11-05T12:00:00Z" };
  const overview = { ...workUsage, subtree: measure(1261692, 116 * GiB) } satisfies PathUsage;
  const { fetcher } = renderOverview({
    [`/api/v1/storage/${work.id}/usage`]: analysisOf(overview, { space }),
  }, { kind: "filesystem", resource: workResource });

  await waitFor(async () => expect(await totalsCells()).toEqual(["—on disk", "1,261,692files", "60.0 GiB available6% of 926.0 GiB"]));
  // The size leads with the space on disk, which this listing does not know; the apparent size is its hover.
  expect(screen.getByRole("region", { name: "Totals" }).querySelector(".overview-total")?.getAttribute("title")).toBe("On disk: unavailable · Apparent size: 116.0 GiB");
  expect(screen.getByRole("region", { name: "Totals" }).getAttribute("data-cells")).toBe("3");
  // One analysis read of the path the page shows.
  expect(analysisCalls(fetcher).map((url) => included(url))).toEqual([`${initialBigParts},space`]);
  const disk = screen.getByRole("region", { name: "Totals" }).querySelectorAll(".overview-total")[2];
  // In use is total less free: the 10.0 GiB free but not available is reserved, not used, and each
  // of the three takes its own share of the bar.
  const bar = within(disk as HTMLElement).getByRole("img", { name: "856.0 GiB in use, 60.0 GiB available, 10.0 GiB reserved for the system, of 926.0 GiB" });
  expect([...bar.children].map((part) => [part.getAttribute("title"), Number((part as HTMLElement).style.flexGrow)])).toEqual([
    ["In use: 856.0 GiB", 856 * GiB],
    ["Reserved for the system: 10.0 GiB", 10 * GiB],
    ["Available: 60.0 GiB", 60 * GiB],
  ]);
  expect(disk.getAttribute("title")).toContain("856.0 GiB in use, 60.0 GiB available, 10.0 GiB reserved for the system, of 926.0 GiB");
  expect(disk.getAttribute("title")).toContain("counts a hard-linked file once and each clone in full");
  // On a phone a figure wraps rather than being cut.
  const value = await cssRule(".overview-total-value");
  expect(value["overflow-wrap"]).toBe("anywhere");
  expect([value["white-space"], value["text-overflow"], value.overflow]).toEqual([undefined, undefined, undefined]);
  // The strip leads the page, then Folders and Tags; no source line.
  const page = document.querySelector(".overview")!;
  expect(page.firstElementChild!.getAttribute("aria-label")).toBe("Totals");
  expect(page.firstElementChild!.nextElementSibling!.firstElementChild!.id).toBe("overview-where");
  expect(screen.queryByText(/Inventory from/)).toBeNull();
  expect(screen.queryByText(/could not read/)).toBeNull();
  expect(screen.queryByText(/files only/)).toBeNull();

  // With no file here the strip is left out.
  cleanup();
  const empty = { ...workUsage, subtree: measure(0, 0), direct: directFiles(measure(0, 0)), children: [] } satisfies PathUsage;
  renderOverview({
    [`/api/v1/storage/${work.id}/usage`]: analysisOf(empty, { space }),
  }, { kind: "filesystem", resource: workResource });
  await screen.findByText("No files here.");
  expect(screen.queryByRole("region", { name: "Totals" })).toBeNull();
});

it("opens a mount top with its counted disk note and no empty-folder message", async () => {
  const mount = {
    ...workUsage, path: "data/mount", issue: "nested_mount", nested_mount_count: 1,
    subtree: measure(0, 0, 0), direct: directFiles(measure(0, 0, 0)), children: [],
  } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${work.id}/usage`]: mount }, {
    kind: "filesystem", relativePath: mount.path, resource: workResource,
  });

  expect(await screen.findByText("1 folder here is on another disk and is not counted")).toBeTruthy();
  expect(screen.queryByText("No files here.")).toBeNull();
  expect(screen.queryByRole("region", { name: "Totals" })).toBeNull();
});

/** byInclude answers the plain read with `plain` and a read that asks for parts with `parts`. */
function byInclude(plain: unknown, parts: unknown) {
  return (url: URL) => url.searchParams.has("include") ? parts : plain;
}

it("shows no disk cell and no error where the parts read has no measured volume or is not built", async () => {
  for (const answer of [analysisOf(workUsage), new Failure(501, "NOT_IMPLEMENTED")]) {
    cleanup();
    const { client } = renderOverview({
      [`/api/v1/storage/${work.id}/usage`]: byInclude(workUsage, answer),
    }, { kind: "filesystem", resource: workResource });

    const key = overviewPartsQuery(work.id, "", pageParts).queryKey;
    await waitFor(() => expect(client.getQueryCache().find({ queryKey: key, exact: false, type: "active" })?.state.status).toBe(answer instanceof Failure ? "error" : "success"));
    expect(await totalsCells()).toEqual(["—on disk", "40files"]);
    expect(screen.getByRole("region", { name: "Totals" }).getAttribute("data-cells")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("region", { name: "Folders" })).toBeTruthy();
  }
});

it("says in place that the panels' read failed, keeps the figures it has, and reads again on request", async () => {
  let failing = true;
  renderOverview({
    [`/api/v1/storage/${work.id}/usage`]: (url: URL) => !url.searchParams.has("include") ? workUsage : failing ? new Failure(500, "INTERNAL") : analysisOf(workUsage, { size_bands: [band("<4 KiB", 40, 0)] }),
  }, { kind: "filesystem", resource: workResource });

  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toContain("The ages, sizes and types of the files could not be read: ");
  expect(await totalsCells()).toEqual(["—on disk", "40files"]);
  expect(screen.getByRole("region", { name: "Folders" })).toBeTruthy();
  expect(screen.queryByRole("region", { name: "File size" })).toBeNull();

  failing = false;
  await userEvent.click(within(alert).getByRole("button", { name: "Try again" }));
  expect(await screen.findByRole("region", { name: "File size" })).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
});

it("drops the disk cell when a refresh of the parts read fails after a read that measured the volume", async () => {
  const space = { total_bytes: 100, free_bytes: 60, available_bytes: 50, measured_at: "2026-11-05T12:00:00Z" };
  for (const failure of [new Failure(409, "INVENTORY_REQUIRED"), new Failure(501, "NOT_IMPLEMENTED")]) {
    cleanup();
    const { client } = renderOverview({
      [`/api/v1/storage/${work.id}/usage`]: byInclude(workUsage, analysisOf(workUsage, { space })),
    }, { kind: "filesystem", resource: workResource });
    await waitFor(async () => expect(await totalsCells()).toEqual(["—on disk", "40files", "50 B available50% of 100 B"]));

    // The refresh fails while the plain read still answers; the measured volume stays cached.
    fakeAPI({ "/api/v1/tag-keys": page([]), [`/api/v1/storage/${work.id}/usage`]: byInclude(workUsage, failure) });
    const key = overviewPartsQuery(work.id, "", pageParts).queryKey;
    await act(() => client.invalidateQueries({ queryKey: key }));
    await waitFor(() => expect(client.getQueryCache().find({ queryKey: key, exact: false, type: "active" })?.state.status).toBe("error"));
    expect(client.getQueryCache().find({ queryKey: key, exact: false, type: "active" })?.state.data).toBeTruthy();
    expect(await totalsCells()).toEqual(["—on disk", "40files"]);
    expect(screen.getByRole("region", { name: "Totals" }).getAttribute("data-cells")).toBeNull();
    expect(screen.queryByText(/INVENTORY_REQUIRED|NOT_IMPLEMENTED/)).toBeNull();
    expect(document.body.textContent).not.toContain("has no inventory in use");
    expect(screen.getByRole("region", { name: "Folders" })).toBeTruthy();
  }
});

it("keeps a volume's reported figures with no bar where they do not divide its total, as under a quota", async () => {
  const space = { total_bytes: 100, free_bytes: 1000, available_bytes: 50, measured_at: "2026-11-05T12:00:00Z" };
  renderOverview({
    [`/api/v1/storage/${work.id}/usage`]: analysisOf(workUsage, { space }),
  }, { kind: "filesystem", resource: workResource });

  await waitFor(async () => expect(await totalsCells()).toHaveLength(3));
  const disk = screen.getByRole("region", { name: "Totals" }).querySelectorAll(".overview-total")[2] as HTMLElement;
  expect(disk.textContent).toBe("50 B available50% of 100 B");
  expect(disk.querySelector(".overview-strip")).toBeNull();
  expect(disk.getAttribute("title")).toContain("50 B available, 1000 B free, of 100 B");
});

it("gives a Bucket one size and no disk cell, even where its analysis answers with a volume", async () => {
  const space = { total_bytes: 100, free_bytes: 60, available_bytes: 50, measured_at: "2026-11-05T12:00:00Z" };
  const { fetcher } = renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: analysisOf(atlasUsage, { space }),
    [`/api/v1/storage/${archive.id}/path`]: archiveRoot,
  }, { relativePath: "atlas/" });

  await screen.findByText("No tags on the registered paths below here yet.");
  expect(await totalsCells()).toEqual(["7.7 GiBsize", "322files"]);
  expect(fetcher.mock.calls.map((call) => String(call[0])).filter((url) => url.includes("include="))).toEqual([`/api/v1/storage/${archive.id}/usage?${parts}&path=atlas%2F`]);
});

/** band is one age band of an analysis, by its label, file count, size and space on disk, none unless given. */
/** BAND_KEYS are the size bands' keys by their labels; another label stands for a band of small files. */
const BAND_KEYS: Record<string, SizeBand> = { "0 B": "empty", "<16 KiB": "under_16_kib", "16 KiB-1 MiB": "16_kib_to_1_mib", "1-64 MiB": "1_mib_to_64_mib", ">=64 MiB": "64_mib_and_over" };

function band(label: string, files: number, bytes: number, allocated: number | null = null) {
  return { band: BAND_KEYS[label] ?? "under_16_kib", label, subtree: measure(files, bytes, allocated) };
}

/** totalsParts are the strip's cells, each as its large figure and its quiet lines. */
async function totalsParts() {
  const strip = await screen.findByRole("region", { name: "Totals" });

  return [...strip.querySelectorAll(".overview-total")].map((cell) => [
    cell.querySelector(".overview-total-value")?.textContent,
    ...[...cell.querySelectorAll(".overview-total-detail")].map((detail) => detail.textContent),
  ]);
}

/** spacedOverview is a Filesystem of 10 files, 4,000 B long, taking 2 KiB on disk. */
const spacedOverview = { ...workUsage, subtree: measure(10, 4000, 2048) } satisfies PathUsage;

/** renderSpaced renders spacedOverview's Overview with the analysis panels given. */
function renderSpaced(panels: Record<string, unknown>, search: Record<string, string> = {}, asks = false) {
  return renderOverview({
    [`/api/v1/storage/${work.id}/usage`]: analysisOf(spacedOverview, panels),
  }, { asks, kind: "filesystem", resource: workResource, search });
}

it("works a Filesystem root's shares from its bands' space on disk when the root has no total on disk", async () => {
  const overview = { ...workUsage, subtree: measure(10, 1000, null) } satisfies PathUsage;
  const ages = [band("0-7 days", 3, 300, 1024), band("7-30 days", 1, 100, 1024), band("30-90 days", 6, 600, 2048)];
  const sizes = [band("<16 KiB", 6, 600, 2048), band("16 KiB-1 MiB", 4, 400, 2048)];
  renderOverview({ [`/api/v1/storage/${work.id}/usage`]: analysisOf(overview, { ages, size_bands: sizes }) }, { kind: "filesystem", resource: workResource });
  await waitFor(async () => expect((await totalsCells()).length).toBeGreaterThan(2));
  // 2.0 KiB of the 4.0 KiB the dated files take on disk.
  expect((await totalsCells()).at(-1)).toBe("50%modified in the last 30 days");
  expect(document.querySelector("#overview-size .overview-legend")?.textContent).toContain("on disk");
});

it("gives every Filesystem strip cell a large figure with a small unit and one quiet line saying what it is", async () => {
  const GiB = 1024 ** 3;
  const space = { total_bytes: 926 * GiB, free_bytes: 54 * GiB, available_bytes: 44 * GiB, measured_at: "2026-11-05T12:00:00Z" };
  const ages = [band("0-7 days", 3, 3000, 384), band("7-30 days", 1, 100, 128), band("30-90 days", 6, 900, 1536)];
  renderSpaced({ ages, median_bytes: 100, space });

  await waitFor(async () => expect(await totalsParts()).toHaveLength(4));
  expect(await totalsParts()).toEqual([
    ["2.0 KiB", "on disk"],
    ["10", "files · typical 100 B apparent size"],
    ["44.0 GiB available", "5% of 926.0 GiB"],
    ["25%", "modified in the last 30 days"],
  ]);
  const cells = screen.getByRole("region", { name: "Totals" }).querySelectorAll(".overview-total");
  // Each figure's unit is small; the share is the activity's figure, of the space on disk.
  expect([...cells].map((cell) => [...cell.querySelectorAll(".overview-total-value .meta")].map((unit) => unit.textContent))).toEqual([["KiB"], [], ["GiB", " available"], []]);
  expect(cells[0].getAttribute("title")).toBe("On disk: 2.0 KiB · Apparent size: 3.9 KiB");
  expect(cells[3].getAttribute("title")).toBe("512 B on disk of 2.0 KiB, files modified in the 30 days before the listing");
  expect(cells[2].getAttribute("title")).toContain("872.0 GiB in use, 44.0 GiB available, 10.0 GiB reserved for the system, of 926.0 GiB");

  // Filtered, the size says so on its one line.
  cleanup();
  renderSpaced({ ages, median_bytes: 100 }, { "o.q": "kind:dataset" });
  await waitFor(async () => expect((await totalsParts())[0]).toEqual(["2.0 KiB", "on disk · filtered"]));
});

it("gives a Filesystem's last 30 days as the share of files where the ages carry no space on disk, and under Files", async () => {
  const ages = [band("0-7 days", 3, 300), band("7-30 days", 1, 100), band("30-90 days", 6, 600)];
  renderSpaced({ ages });
  await waitFor(async () => expect(await totalsParts()).toHaveLength(3));
  // An old server sends no space on disk in the ages: the share is of files, never of the length beside an on-disk total.
  expect((await totalsParts())[2]).toEqual(["40%", "of files modified in 30 days"]);
  expect(screen.getByRole("region", { name: "Totals" }).querySelectorAll(".overview-total")[2].getAttribute("title")).toBe("4 of 10 files modified in the 30 days before the listing");
  expect(document.body.textContent).not.toMatch(/apparent size \(/i);

  // Under Files the share is of files though the ages carry space on disk.
  cleanup();
  renderSpaced({ ages: [band("0-7 days", 1, 3000, 1024), band("7-30 days", 0, 0, 0)] }, { measure: "files" });
  await waitFor(async () => expect(await totalsParts()).toHaveLength(3));
  expect((await totalsParts())[2]).toEqual(["10%", "of files modified in 30 days"]);

  cleanup();
  renderSpaced({ ages: [band("0-7 days", 0, 0, 0), band("7-30 days", 0, 0, 0), band("30-90 days", 10, 4000, 2048)] });
  await waitFor(async () => expect(await totalsParts()).toHaveLength(3));
  expect((await totalsParts())[2]).toEqual(["Nothing modified", "in the last 30 days"]);
});

it("says no known recent changes, in the strip and in Last modified, where none are recent and some files have no date", async () => {
  const overview = { ...atlasUsage, subtree: measure(10, 1000) } satisfies PathUsage;
  const ages = [band("0-7 days", 0, 0), band("7-30 days", 0, 0), band("30-90 days", 9, 900), band("unknown", 1, 100)];
  const timeline = { resolution: "month", bins: [{ start: "2026-08-01T00:00:00Z", end: "2026-09-01T00:00:00Z", subtree: measure(9, 900) }], older: measure(0, 0), undated_count: 1 };
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: analysisOf(overview, { ages, timeline }) }, { relativePath: "atlas/" });

  await waitFor(async () => expect(await totalsParts()).toHaveLength(3));
  expect((await totalsParts())[2]).toEqual(["No known recent changes", "in the last 30 days"]);
  expect((await screen.findByRole("region", { name: "Last modified" })).querySelector(".overview-panel-head")!.nextElementSibling!.textContent).toBe("No known recent changes");
});

it("gives every Bucket strip cell one figure and one quiet line, the last 30 days a share of size or of files", async () => {
  const overview = { ...atlasUsage, subtree: measure(10, 1000) } satisfies PathUsage;
  const ages = [band("0-7 days", 3, 300), band("7-30 days", 1, 100), band("30-90 days", 6, 600)];
  const strip = async (panels: Record<string, unknown>, search: Record<string, string> = {}) => {
    cleanup();
    renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: analysisOf(overview, panels) }, { relativePath: "atlas/", search });
    await waitFor(async () => expect((await totalsParts()).length).toBeGreaterThan(2));
    return totalsParts();
  };

  expect(await strip({ ages, median_bytes: 100 })).toEqual([["1000 B", "size"], ["10", "files · typical 100 B"], ["40%", "modified in the last 30 days"]]);
  expect(screen.getByRole("region", { name: "Totals" }).getAttribute("data-cells")).toBe("3");
  expect(screen.getByRole("region", { name: "Totals" }).querySelectorAll(".overview-total")[2].getAttribute("title")).toBe("400 B of 1000 B, files modified in the 30 days before the listing");
  expect((await strip({ ages, median_bytes: 100 }, { measure: "files" }))[2]).toEqual(["40%", "of files modified in 30 days"]);
  expect((await strip({ ages: [band("0-7 days", 0, 0), band("7-30 days", 0, 0), band("30-90 days", 10, 1000)] }))[2]).toEqual(["Nothing modified", "in the last 30 days"]);
  // Recent empty files are activity, by size too.
  expect((await strip({ ages: [band("0-7 days", 3, 0), band("7-30 days", 0, 0), band("30-90 days", 7, 1000)] }))[2]).toEqual(["0%", "modified in the last 30 days"]);
  // One file is one file.
  cleanup();
  const one = { ...overview, subtree: measure(1, 1000) } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: one }, { relativePath: "atlas/" });
  expect((await totalsParts())[1]).toEqual(["1", "file"]);
});

it("lays out the strip on a phone as rows of two, an odd last cell taking the whole row", async () => {
  const { readFileSync } = await vi.importActual<{ readFileSync(path: URL, encoding: "utf8"): string }>("node:fs");
  const { URL: NodeURL } = await vi.importActual<{ URL: typeof URL }>("node:url");
  const css = readFileSync(new NodeURL("../design.css", import.meta.url), "utf8");
  const phone = css.slice(css.indexOf("@media (max-width: 599px)"));
  expect(phone).toContain(".overview-total:last-child:nth-child(odd) { grid-column: 1 / -1; }");
  expect(await cssRule(".overview-totals")).toEqual({ display: "grid", "grid-template-columns": "repeat(2, minmax(0, 1fr))" });
});

it("draws a Filesystem's Last modified on disk, and on the length, named so, where the timeline carries no space on disk", async () => {
  const timeline = (allocated: (n: number) => number | null) => ({
    resolution: "day",
    bins: [
      { start: "2026-11-02T00:00:00Z", end: "2026-11-03T00:00:00Z", subtree: measure(6, 3000, allocated(512)) },
      { start: "2026-11-03T00:00:00Z", end: "2026-11-04T00:00:00Z", subtree: measure(4, 1000, allocated(1536)) },
    ],
    older: measure(2, 7000, allocated(4096)),
    undated_count: 0,
  });
  const panel = async () => within(await screen.findByRole("region", { name: "Last modified" }));

  renderSpaced({ timeline: timeline((n) => n), ages: [band("0-7 days", 4, 1000, 1536), band("7-30 days", 0, 0, 0)] });
  let modified = await panel();
  expect(modified.getByText("1.5 KiB (75%) last modified in the past 30 days")).toBeTruthy();
  const columns = modified.getAllByRole("link").filter((link) => link.classList.contains("overview-column"));
  // The taller bar is the day with more space on disk, though it holds less length.
  expect(columns.map((column) => (column.firstElementChild as HTMLElement).style.height)).toEqual(["33.33333333333333%", "100%"]);
  expect(columns[1].getAttribute("title")).toMatch(/: On disk: 1\.5 KiB · Apparent size: 1000 B · 4 files$/);
  expect(modified.getByText(/^On disk by day/)).toBeTruthy();
  expect(modified.getByRole("link", { name: /older files/ }).textContent).toMatch(/^2 older files \(4\.0 KiB\) before /);

  cleanup();
  renderSpaced({ timeline: timeline(() => null), ages: [band("0-7 days", 4, 1000), band("7-30 days", 0, 0)] });
  modified = await panel();
  expect(modified.getByText("4 files (40%) last modified in the past 30 days")).toBeTruthy();
  const lengths = modified.getAllByRole("link").filter((link) => link.classList.contains("overview-column"));
  expect(lengths.map((column) => (column.firstElementChild as HTMLElement).style.height)).toEqual(["100%", "33.33333333333333%"]);
  expect(modified.getByText(/^Apparent size by day/)).toBeTruthy();
  expect(modified.getByRole("link", { name: /older files/ }).textContent).toMatch(/^2 older files \(6\.8 KiB\) before /);
});

it("gives a Filesystem's File size bytes on disk, the bands still classed by length, and the length, named so, without", async () => {
  const bands = (allocated: (n: number) => number | null) => [band("<4 KiB", 8, 1000, allocated(1536)), band(">=64 MiB", 2, 3000, allocated(512))];
  renderSpaced({ size_bands: bands((n) => n), median_bytes: 100 });
  let sizes = within(await screen.findByRole("region", { name: "File size" }));
  expect(screen.getByRole("region", { name: "File size" }).querySelector(".overview-legend")?.textContent).toBe("files on disk");
  expect(sizes.getByLabelText("1.5 KiB on disk").textContent).toBe("75%");
  expect(sizes.getByLabelText("512 B on disk").textContent).toBe("25%");
  expect(sizes.getByText("Typical file ≈100 B apparent size")).toBeTruthy();

  cleanup();
  renderSpaced({ size_bands: bands(() => null), median_bytes: 100 });
  sizes = within(await screen.findByRole("region", { name: "File size" }));
  expect(screen.getByRole("region", { name: "File size" }).querySelector(".overview-legend")?.textContent).toBe("files apparent size");
  expect(sizes.getByLabelText("1000 B apparent size").textContent).toBe("25%");
  expect(sizes.getByLabelText("2.9 KiB apparent size").textContent).toBe("75%");
});

it("ranks a Filesystem's types by their share on disk, and by length without it", async () => {
  const rollup = (allocated: (n: number) => number | null) => ({ top: [band("a.bin", 2, 3000, allocated(512)), band("b.log", 8, 1000, allocated(1536))], other: measure(0, 0, allocated(0)), distinct: 2, capped: false });
  const shares = async () => {
    const what = await screen.findByRole("region", { name: "What the files are" });
    return within(within(what).getByRole("table")).getAllByRole("row").slice(1).map((row) => [row.querySelector(".overview-path")?.textContent, row.querySelectorAll("td")[2].textContent]);
  };

  renderSpaced({ types: rollup((n) => n) });
  expect(await shares()).toEqual([["b.log", "75%"], ["a.bin", "25%"]]);
  expect(within(screen.getByRole("region", { name: "What the files are" })).getAllByRole("columnheader").map((header) => header.textContent)).toEqual(["Type", "On disk", "Files"]);
  expect(within(await screen.findByRole("region", { name: "What the files are" })).getByText("b.log").closest("tr")?.getAttribute("title")).toBe("On disk: 1.5 KiB · Apparent size: 1000 B · 8 files");

  cleanup();
  renderSpaced({ types: rollup(() => null) });
  expect(await shares()).toEqual([["a.bin", "75%"], ["b.log", "25%"]]);
  expect(screen.getByRole("region", { name: "What the files are" }).textContent).toContain("Shares are of the apparent size: the analysis does not give space on disk for all of these files.");

  // One type without space on disk is not every type without it.
  cleanup();
  renderSpaced({ types: rollup((n) => n === 512 ? null : n) });
  expect(await shares()).toEqual([["a.bin", "75%"], ["b.log", "25%"]]);
  expect(screen.getByRole("region", { name: "What the files are" }).textContent).toContain("Shares are of the apparent size: the analysis does not give space on disk for all of these files.");
});

it("sums the types up on a folded panel by the shares its table gives, and names what they are of", async () => {
  // By length a.bin leads; on disk b.log does.
  const rollup = (allocated: (n: number) => number | null) => ({ top: [band("a.bin", 2, 3000, allocated(512)), band("b.log", 8, 1000, allocated(1536))], other: measure(0, 0, allocated(0)), distinct: 2, capped: false });
  const fold = async (name: string) => (await screen.findByRole("button", { name: new RegExp(`^${name}`) })).querySelector(".overview-fold-summary")?.textContent;
  const largest = [{ path: "a.bin", raw_key: null, display_name: "a.bin", size_bytes: 3000, allocated_bytes: 512, last_modified_at: null }];

  renderSpaced({ median_bytes: 1500, size_bands: [band("<4 KiB", 10, 4000, 2048)], types: rollup((n) => n), largest_files: largest as unknown as PathUsage["largest_files"] }, {}, true);
  await waitFor(async () => expect(await fold("What the files are")).toBe("on disk: b.log 75% · a.bin 25%"));
  // A typical file is a length, the largest one a space on disk: each says which.
  expect(await fold("File size")).toBe("typical file 1.5 KiB apparent size");
  expect(await fold("Worth a look")).toBe("largest file 512 B on disk · no recent writes · many small files");

  cleanup();
  renderSpaced({ types: rollup(() => null) }, {}, true);
  await waitFor(async () => expect(await fold("What the files are")).toBe("apparent size: a.bin 75% · b.log 25%"));
});

it.each([undefined, 1])("marks the types, sizes, timeline and tag amounts of a truncated Overview as lower bounds, and keeps them bare for unread entries alone (%s)", async (unread) => {
  const overview = { ...spacedOverview, coverage: "truncated", unread_entries: 1, unread_entries_only: unread } satisfies PathUsage;
  const onDisk = (files: number, bytes: number, allocated: number) => ({ subtree: measure(files, bytes, allocated), estimated_storage_cost: null });
  renderOverview({
    [`/api/v1/storage/${work.id}/usage`]: analysisOf(overview, {
      types: { top: [band("a.bin", 2, 3000, 512), band("b.log", 8, 1000, 1536)], other: measure(0, 0, 0), distinct: 2, capped: false },
      size_bands: [band("<4 KiB", 8, 1000, 1536), band(">=64 MiB", 2, 3000, 512)],
      ages: [band("0-7 days", 4, 1000, 1536), band("7-30 days", 0, 0, 0)],
      timeline: {
        resolution: "day",
        bins: [{ start: "2026-11-02T00:00:00Z", end: "2026-11-03T00:00:00Z", subtree: measure(6, 3000, 512) }],
        older: measure(2, 7000, 4096),
        undated_count: 0,
      },
      tags: [{ key: "kind", distinct: 2, values: [{ value: "dataset", ...onDisk(9, 900, 1536) }, { value: "scratch", ...onDisk(1, 100, 512) }], other: onDisk(0, 0, 0), none: onDisk(0, 0, 0) }],
    }),
  }, { kind: "filesystem", resource: workResource });
  const mark = unread ? "" : "≥";

  const what = within(await screen.findByRole("region", { name: "What the files are" }));
  const log = what.getByText("b.log").closest("tr")!;
  expect(log.querySelectorAll("td")[3].textContent).toBe(`${mark}8`);
  expect(log.getAttribute("title")).toBe(`On disk: ${mark}1.5 KiB · Apparent size: ${mark}1000 B · ${mark}8 files`);

  const sizes = within(await screen.findByRole("region", { name: "File size" }));
  expect(sizes.getByLabelText(`${mark}1.5 KiB on disk`).textContent).toBe("75%");
  expect(sizes.getByLabelText(`${mark}8 files`).textContent).toBe("80%");

  const modified = within(await screen.findByRole("region", { name: "Last modified" }));
  expect(modified.getByRole("link", { name: /older files/ }).textContent).toMatch(new RegExp(`^${mark}2 older files \\(${mark}4\\.0 KiB\\) before `));
  const column = modified.getAllByRole("link").find((link) => link.classList.contains("overview-column"))!;
  expect(column.getAttribute("aria-label")).toMatch(new RegExp(`: On disk: ${mark}512 B · Apparent size: ${mark}2\\.9 KiB · ${mark}6 files$`));
  expect([...modified.getByRole("table", { hidden: true }).querySelectorAll("td")].map((cell) => cell.textContent)).toEqual([`${mark}512 B`, `${mark}6 files`]);

  const tag = within(await screen.findByRole("region", { name: "Tag kind" }));
  const dataset = tag.getByText("dataset").closest("li")!;
  expect(dataset.querySelectorAll(".overview-number")[1].textContent).toBe(`${mark}1.5 KiB`);
  expect(dataset.getAttribute("title")).toBe(`${mark}9 files`);
});

it("says a filtered truncated Overview with no file found lists none, not that none is here", async () => {
  const none = { ...workUsage, coverage: "truncated", unread_entries: 0, subtree: measure(0, 0, 0), children: [] } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${work.id}/usage`]: analysisOf(none, {}) }, { kind: "filesystem", resource: workResource, search: { "o.q": "ext:tmp" } });

  expect(await screen.findByText(/^No files listed here match the filter\./)).toBeTruthy();
  expect(screen.queryByText(/^No files here match/)).toBeNull();
});

it("shows a folder's tag value from the analysis as one whole chip after its name", async () => {
  const long = "softwareheritage-archive-of-every-public-repository-mirrored-nightly-and-kept-for-ten-years";
  renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: analysisOf(atlasUsage, { hints: { "atlas/2026/": long } }),
  }, { relativePath: "atlas/" });

  const chip = (await screen.findByText(long)).closest(".tag-chip")!;
  const folders = within(screen.getByRole("region", { name: "Folders" }));
  const link = folders.getByRole("link", { name: "2026/" });
  expect(chip.classList.contains("overview-hint")).toBe(true);
  expect(chip.previousElementSibling).toBe(link);
  expect(chip.textContent).toBe(long);
  expect(chip.getAttribute("title")).toBe(long);
  expect(within(folders.getByRole("link", { name: "drafts/" }).closest("tr")!).queryByText(long)).toBeNull();
  // The name takes the ellipsis but keeps ten characters; a chip wider than the line wraps there.
  expect(await cssRule(".overview-name-line > .overview-path")).toEqual({ flex: "1 1 10ch", "max-width": "max-content" });
  expect(await cssRule(".overview-name-line")).toMatchObject({ "flex-wrap": "wrap" });
  expect(await cssRule(".overview-hint")).toEqual({ flex: "0 1 auto", "max-width": "100%" });
  expect(await cssRule(".overview-hint .tag-content, .overview-hint .tag-value")).toEqual({ "white-space": "normal" });
  expect(await cssRule(".overview-hint .tag-value")).toEqual({ overflow: "visible", "overflow-wrap": "anywhere" });
});

it("shows no coverage warning for a complete Overview", async () => {
  const overview = { ...atlasUsage, coverage: "full", unread_entries: 0 } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview }, { relativePath: "atlas/" });

  await screen.findByRole("region", { name: "Totals" });
  expect(screen.queryByText(/lower bounds|could not be read/)).toBeNull();
});

it("says the figures are lower bounds when coverage is truncated with no unread entries", async () => {
  const overview = { ...atlasUsage, coverage: "truncated", unread_entries: 0, subtree: measure(0, 0), direct: directFiles(measure(0, 0), unpricedCost(measure(0, 0))), children: [] } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview }, { relativePath: "atlas/" });

  expect(await screen.findByText("Inventory incomplete. Figures are lower bounds.")).toBeTruthy();
  expect(screen.getByText("No files listed here.")).toBeTruthy();
  expect(screen.queryByText(/could not be read/)).toBeNull();
});

it("explains what the storage-wide unread count leaves out of a prefix Overview", async () => {
  const overview = { ...atlasUsage, coverage: "truncated", unread_entries: 12 } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview }, { relativePath: "atlas/" });

  expect(await screen.findByText("Inventory incomplete. Figures are lower bounds. 12 entries in this storage could not be read. They and everything under them are excluded.")).toBeTruthy();
});

it("marks the totals, folders and registered rows of a truncated Overview as du marks them, and keeps them bare for unread entries alone", async () => {
  for (const unread of [undefined, 1]) {
    const overview = { ...archiveOverview, coverage: "truncated", unread_entries: 1, unread_entries_only: unread } satisfies PathUsage;
    renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview });

    const totals = await screen.findByRole("region", { name: "Totals" });
    const look = await screen.findByRole("region", { name: "Own size of registered paths" });
    // A lower bound rounds down, so it stays one.
    const [mark, size] = unread ? ["", "7.7 GiB"] : ["≥", "≥7.7 GiB"];
    expect(totals.querySelectorAll(".overview-total-value")[0].textContent).toBe(size);
    expect(totals.querySelectorAll(".overview-total-value")[1].textContent).toBe(`${mark}323`);
    expect(rows("Folders")[0][2]).toBe(size);
    expect(rows("Own size of registered paths")[0]).toEqual(["atlas/2026/", "", size, ">99%", size, `${mark}310`]);
    expect(look.textContent).toContain("Own size leaves out registered children");
    // The own bar is its share of the whole here, as the Share beside it is, not of the largest row.
    const width = parseFloat(look.querySelector<HTMLElement>("tbody tr .overview-fill:not([data-tone])")!.style.width);
    expect(width).toBeGreaterThan(99);
    expect(width).toBeLessThan(100);
    cleanup();
  }
});

it.each([
  { label: "mount only", path: "", coverage: "full", unread: 0, unreadOnly: undefined, unknown: false, size: "7.7 GiB", files: "323" },
  { label: "mount with counted unread entries only", path: "", coverage: "truncated", unread: 1, unreadOnly: 1, unknown: false, size: "7.7 GiB", files: "323" },
  { label: "a path spanning a mount with unread and unknown device", path: "scope", coverage: "truncated", unread: 1, unreadOnly: undefined, unknown: true, size: "≥7.7 GiB", files: "≥323" },
  { label: "unknown device only", path: "", coverage: "truncated", unread: 0, unreadOnly: undefined, unknown: true, size: "≥7.7 GiB", files: "≥323" },
] as const)("uses the answer's verdict for $label", async ({ label, path, coverage, unread, unreadOnly, unknown, size, files }) => {
  const mountCount = label === "unknown device only" ? 0 : 2;
  const below = (name: string) => path ? `${path}/${name}` : name;
  const empty = measure(0, 0, 0);
  const allocated = (part: PathUsage["subtree"]) => ({ ...part, allocated_bytes: part.size_bytes });
  const problemFolder = (name: string, issue: "nested_mount" | "entry_error" | "permission_denied") =>
    ({ ...usageChild(below(name), "directory", empty), issue });
  const overview = {
    ...workUsage,
    path,
    coverage,
    unread_entries: unread,
    unread_entries_only: unreadOnly,
    subtree: allocated(archiveOverview.subtree),
    registered: archiveOverview.registered.map((row) => ({
      ...row, path: row.path ? below(row.path.replace(/\/$/, "")) : path, own: allocated(row.own), subtree: allocated(row.subtree),
    })),
    nested_mount_count: mountCount || undefined,
    children: [
      usageChild(below("atlas"), "directory", allocated(archiveOverview.children[0].subtree)),
      ...Array.from({ length: mountCount }, (_, index) => problemFolder(`mnt-${index}`, "nested_mount")),
      ...(unknown ? [problemFolder("unknown", "entry_error")] : []),
      ...(unread ? [problemFolder("secret", "permission_denied")] : []),
    ],
  } satisfies PathUsage;

  renderOverview({ [`/api/v1/storage/${work.id}/usage`]: overview }, { kind: "filesystem", relativePath: path, resource: { id: work.id, slug: "work" } });
  const totals = await screen.findByRole("region", { name: "Totals" });
  expect.soft(totals.querySelector(".overview-total-value")?.textContent).toBe(size);
  expect.soft(totals.querySelector(".overview-total-detail")?.textContent).toBe("on disk");
  expect.soft([...totals.querySelectorAll(".overview-total-value")].map((value) => value.textContent)).toContain(files);
  expect.soft(rows("Folders")[0][2]).toBe(size);
  await screen.findByRole("region", { name: "Own size of registered paths" });
  expect.soft([rows("Own size of registered paths")[0][2], rows("Own size of registered paths")[0][4]]).toEqual([size, size]);
  expect.soft(rows("Folders").filter(([name]) => name?.startsWith("mnt-"))).toEqual(
    Array.from({ length: mountCount }, (_, index) => [`mnt-${index}`, "", "on another disk", "", ""]),
  );
  expect.soft(screen.queryAllByText(/^\d+ folders? here .*not counted$/).map((note) => note.textContent))
    .toEqual(mountCount > 0 ? ["2 folders here are on other disks and are not counted"] : []);
  if (unknown) expect.soft(rows("Folders").find(([name]) => name === "unknown")).toEqual(["unknown", "", "unreadable", "", ""]);
  if (unread) expect.soft(rows("Folders").find(([name]) => name === "secret")).toEqual(["secret", "", "unreadable", "", ""]);
});

it("shows the unread entry once and measured folder figures without bounds", async () => {
  const overview = { ...atlasUsage, coverage: "truncated", unread_entries: 1, unread_entries_only: 1 } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview }, { relativePath: "atlas/" });

  expect(await screen.findByText("1 entry could not be read in this inventory.")).toBeTruthy();
  expect(screen.queryByText(/lower bounds/)).toBeNull();
  const folder = within(screen.getByRole("region", { name: "Folders" })).getByRole("link", { name: "2026/" });
  expect(folder.closest("tr")?.getAttribute("title")).toBe("Size: 7.7 GiB · 310 files");
});

it("lists the registered paths here by their own size, with what they hold in all and what no registered path holds", async () => {
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: archiveOverview });

  expect(await screen.findByRole("region", { name: "Own size of registered paths" })).toBeTruthy();
  const look = screen.getByRole("region", { name: "Own size of registered paths" });
  expect(rows("Own size of registered paths")).toEqual([
    ["atlas/2026/", "", "7.7 GiB", ">99%", "7.7 GiB", "310"],
    ["Bucket root", "", "3.5 MiB", "<1%", "7.7 GiB", "13"],
  ]);
  expect(within(look).getByText("Atlas results kept for the 2026 paper").className).toBe("overview-description");
  expect(within(look).getByRole("link", { name: "Bucket root" }).getAttribute("href")).toBe("/s/archive?view=overview");
  expect(look.textContent).toContain("Own size leaves out registered children, so rows do not count anything twice.");
  expect(look.textContent).not.toContain("sits under no registered path");
});

it("counts the registered paths' own files and files with children under the files measure, with headers that say so", async () => {
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: archiveOverview }, { search: { measure: "files" } });

  await waitFor(() => expect(rows("Own size of registered paths")).toEqual([
    ["atlas/2026/", "", "310", "96%", "310"],
    ["Bucket root", "", "13", "4%", "323"],
  ]));
  const look = screen.getByRole("region", { name: "Own size of registered paths" });
  expect(within(look).getAllByRole("columnheader").map((header) => header.textContent)).toEqual(["Registered path", "Own files", "Share", "Files with children"]);
  expect(look.textContent).toContain("Own files leaves out registered children");
});

it("ranks the registered paths by their own files under Files and by their own size under Size", async () => {
  // The root holds more files than atlas/2026/ but far fewer bytes, so the two measures disagree.
  const manySmall = {
    ...archiveOverview,
    subtree: measure(710, 8250000100),
    registered: [
      { path: "", description: null, own: measure(400, 3662892), subtree: measure(710, 8250000100) },
      ...atlasUsage.registered,
    ],
  } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: manySmall }, { search: { measure: "files" } });

  await waitFor(() => expect(rows("Own size of registered paths").map((row) => row[0])).toEqual(["Bucket root", "atlas/2026/"]));
  await userEvent.click(screen.getByRole("button", { name: "Size" }));
  await waitFor(() => expect(rows("Own size of registered paths").map((row) => row[0])).toEqual(["atlas/2026/", "Bucket root"]));
});

it("names its inventory only in the page header and offers no live listing in place of the dashboard", async () => {
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: atlasUsage }, { controls: <button type="button">List this folder live</button>, relativePath: "atlas/" });

  expect(await screen.findByRole("region", { name: "Totals" })).toBeTruthy();
  expect(screen.queryByText(/Inventory as of/)).toBeNull();
  expect(screen.queryByRole("button", { name: "List this folder live" })).toBeNull();
});

it("names a registered row that is the path itself", async () => {
  const overview = { ...atlasUsage, registered: [{ ...atlasUsage.registered[0], path: "atlas/" }], unregistered: measure(0, 0) } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview }, { relativePath: "atlas/" });

  expect(await screen.findByRole("link", { name: "This folder" })).toBeTruthy();
  expect(screen.getByRole("region", { name: "Own size of registered paths" }).textContent).not.toContain("sits under no registered path");
});

it("says what sits under no registered path when none is above the path", async () => {
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: atlasUsage }, { paths: { "": refusedAt("", null) }, relativePath: "atlas/" });

  await waitFor(() => expect(screen.getByRole("region", { name: "Own size of registered paths" }).textContent).toContain("3.5 MiB sits under no registered path."));
  expect(rows("Own size of registered paths")).toEqual([["2026/", "", "7.7 GiB", ">99%", "7.7 GiB", "310"]]);
});

it("names the registered path above an unregistered folder as the owner of the files no registered path in it holds", async () => {
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: atlasUsage }, { paths: { "": registeredAt("", "Archive of record") }, relativePath: "atlas/" });

  await waitFor(() => expect(rows("Own size of registered paths")).toEqual([
    ["2026/", "", "7.7 GiB", ">99%", "7.7 GiB", "310"],
    ["Bucket root", "", "3.5 MiB", "<1%", "7.7 GiB", "12"],
  ]));
  const look = screen.getByRole("region", { name: "Own size of registered paths" });
  expect(within(look).getByText("Archive of record").className).toBe("overview-description");
  expect(look.textContent).not.toContain("sits under no registered path");
});

it("names the nearest registered path above, out of the path, from the refusal of the folder above", async () => {
  const folder = "pilot_data/data/HG03006/";
  const overview = { ...atlasUsage, path: folder, children: [], classes: [], registered: [], unregistered: atlasUsage.subtree } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview }, {
    paths: { "pilot_data/data/": refusedAt("pilot_data/data/", "pilot_data/"), "pilot_data/": registeredAt("pilot_data/", null) },
    relativePath: folder,
  });

  await waitFor(() => expect(rows("Own size of registered paths")).toEqual([["pilot_data/", "", "7.7 GiB", "100%", "7.7 GiB", "322"]]));
  const look = screen.getByRole("region", { name: "Own size of registered paths" });
  expect(within(look).getByRole("link", { name: "pilot_data/" }).getAttribute("href")).toBe("/s/archive/pilot_data/?view=overview");
  expect(look.textContent).not.toContain("sits under no registered path");
});

it("hides a cached owner during and after a failed ancestor refetch", async () => {
  let finishRefetch!: (response: Response) => void;
  const refetch = new Promise<Response>((resolve) => { finishRefetch = resolve; });
  // The owner's read and the Tags panel's read of the root's settings answer first.
  const root = vi.fn<() => Response | Promise<Response>>()
    .mockImplementationOnce(registeredAt("", "Archive of record"))
    .mockImplementationOnce(registeredAt("", "Archive of record"))
    .mockReturnValue(refetch);
  const { client } = renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: atlasUsage }, { paths: { "": root }, relativePath: "atlas/" });
  const look = await screen.findByRole("region", { name: "Own size of registered paths" });
  expect(await within(look).findByRole("link", { name: "Bucket root" })).toBeTruthy();

  const queryKey = [...pathKeys.path(archive.id, ""), "nearest"];
  const pending = client.invalidateQueries({ queryKey });
  await waitFor(() => expect(root).toHaveBeenCalledTimes(3));
  try {
    await waitFor(() => expect(within(look).queryByRole("link", { name: "Bucket root" })).toBeNull());
    expect(look.textContent).not.toContain("sits under no registered path");
  } finally {
    await act(async () => {
      finishRefetch(new Response(null, { status: 503 }));
      await pending;
    });
  }
  expect(client.getQueryState(queryKey)?.status).toBe("error");
  expect(within(look).queryByRole("link", { name: "Bucket root" })).toBeNull();
  expect(look.textContent).not.toContain("sits under no registered path");
});

it.each([
  ["missing", undefined],
  ["malformed", 42],
])("leaves ownership unknown when the nearest registered path is %s", async (_, nearest) => {
  const { client } = renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: atlasUsage }, { paths: { "": refusedAt("", nearest) }, relativePath: "atlas/" });
  const look = await screen.findByRole("region", { name: "Own size of registered paths" });
  const queryKey = [...pathKeys.path(archive.id, ""), "nearest"];

  await waitFor(() => expect(client.getQueryState(queryKey)?.fetchStatus).toBe("idle"));
  expect(look.textContent).not.toContain("sits under no registered path");
  expect(rows("Own size of registered paths").map(([path]) => path)).toEqual(["2026/"]);
  expect(client.getQueryData(queryKey)).toBeUndefined();
});

it("places a zero-byte owner ahead of an unknown size and displays the unknown as a dash", async () => {
  const unknown = measure(310, null);
  const overview = {
    ...atlasUsage,
    subtree: measure(322, null),
    registered: [{ ...atlasUsage.registered[0], own: unknown, subtree: unknown }],
    unregistered: measure(12, 0),
  } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview }, { paths: { "": registeredAt("", null) }, relativePath: "atlas/" });

  await waitFor(() => expect(rows("Own size of registered paths")).toEqual([
    ["Bucket root", "", "0 B", "—", "—", "12"],
    ["2026/", "", "—", "—", "—", "310"],
  ]));
});

it("names a Filesystem folder's registered parent as the owner of its files", async () => {
  const resource = { id: work.id, slug: "work" } satisfies StorageResource;
  const overview = { ...atlasUsage, storage_id: work.id, path: "data/scratch/job-0001", children: [], classes: [], registered: [], unregistered: { ...atlasUsage.subtree, allocated_bytes: 2048 } } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${work.id}/usage`]: overview }, {
    kind: "filesystem",
    paths: { "data/scratch": registeredAt("data/scratch", null) },
    relativePath: "data/scratch/job-0001",
    resource,
  });

  await waitFor(() => expect(rows("Own size of registered paths")).toEqual([["data/scratch", "", "2.0 KiB", "—", "—", "322"]]));
  expect(screen.getByRole("region", { name: "Own size of registered paths" }).textContent).not.toContain("sits under no registered path");
});

it("measures by files where the URL asks, keeps the measure on every drill-down, and offers no Cost", async () => {
  const user = userEvent.setup();
  const { router } = renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: atlasUsage }, { relativePath: "atlas/", search: { measure: "files" } });

  await waitFor(() => expect(rows("Folders")[0]).toEqual(["2026/", "", "310", "96%", "—"]));
  expect(within(screen.getByRole("region", { name: "Folders" })).getByRole("columnheader", { name: "Files" })).toBeTruthy();
  const folder = within(screen.getByRole("region", { name: "Folders" })).getByRole("link", { name: "2026/" });
  expect(folder.getAttribute("href")).toBe("/s/archive/atlas/2026/?view=overview&measure=files");
  expect(folder.closest("tr")?.getAttribute("title")).toBe("Size: 7.7 GiB");

  const switcher = screen.getByRole("group", { name: "Size or files" });
  expect(within(switcher).getAllByRole("button").map((button) => button.textContent)).toEqual(["Size", "Files"]);
  await user.click(within(switcher).getByRole("button", { name: "Size" }));
  await waitFor(() => expect(router.state.location.search).toEqual({ view: "overview" }));

  // One tab stop: the arrows move between the measures.
  expect(within(switcher).getAllByRole("button").map((button) => button.tabIndex)).toEqual([0, -1]);
  await user.keyboard("{ArrowRight}");
  expect(document.activeElement).toBe(within(switcher).getByRole("button", { name: "Files" }));
});

it("reads a Cost the URL asks for as Size", async () => {
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: atlasUsage }, { relativePath: "atlas/", search: { measure: "cost" } });

  expect(await within(await screen.findByRole("region", { name: "Folders" })).findByRole("columnheader", { name: "Size" })).toBeTruthy();
  expect(within(screen.getByRole("group", { name: "Size or files" })).getByRole("button", { name: "Size" }).getAttribute("aria-pressed")).toBe("true");
});

it("sends a storage with no inventory in use to its inventories page", async () => {
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: new Failure(409, "INVENTORY_REQUIRED") });

  expect(await screen.findByText((_, element) => element?.getAttribute("role") === "status" && element.textContent === "This bucket has no inventory in use, so there is nothing to summarize. Its inventories page starts a listing or imports one.")).toBeTruthy();
  expect(screen.getByRole("link", { name: "Its inventories page" }).getAttribute("href")).toBe("/inventories/archive");
});

it("shows any other failure with its code", async () => {
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: new Failure(501, "NOT_IMPLEMENTED") });

  expect(await screen.findByTitle("NOT_IMPLEMENTED")).toBeTruthy();
  expect(screen.queryByRole("region", { name: "Totals" })).toBeNull();
});

it("says when nothing is here, and keeps the folders listed", async () => {
  const total = measure(0, 0);
  const empty = { ...atlasUsage, subtree: total, estimated_storage_cost: unpricedCost(total), classes: [], direct: directFiles(total, unpricedCost(total)), children: [usageChild("atlas/empty/", "prefix", measure(0, 0))], registered: [], unregistered: measure(0, 0) } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: empty }, { relativePath: "atlas/" });

  expect(await screen.findByText("No files here.")).toBeTruthy();
  expect(rows("Folders")).toEqual([["empty/", "", "0 B", "—", "—"]]);
  expect(screen.queryByRole("region", { name: "Totals" })).toBeNull();
});

it("shows unknown sizes and shares as dashes while keeping file counts and known sizes", async () => {
  const unknown = measure(10, null);
  const total = measure(322, null);
  const overview = {
    ...atlasUsage,
    subtree: total,
    estimated_storage_cost: unpricedCost(total),
    classes: [{ storage_class: "STANDARD", subtree: total, estimated_storage_cost: unpricedCost(total) }],
    children: [atlasUsage.children[0], usageChild("atlas/drafts/", "prefix", unknown)],
    unregistered: measure(12, null),
  } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview }, { relativePath: "atlas/" });

  await waitFor(() => expect(rows("Folders").slice(0, 2)).toEqual([
    ["2026/", "", "7.7 GiB", "—", "—"],
    ["drafts/", "", "—", "—", "—"],
  ]));
  const drafts = screen.getByRole("link", { name: "drafts/" }).closest("tr");
  expect(drafts?.getAttribute("title")).toBe("Size: — · 10 files");
  expect(drafts?.querySelector(".overview-fill")).toBeNull();
});

it("says once how many files of no recorded length its sizes leave out, and folds folders of unknown size as unknown", async () => {
  const unsized = (path: string) => usageChild(path, "prefix", { ...measure(3, null), unsized_files: 3 });
  const sized = Array.from({ length: 10 }, (_, index) => usageChild(`atlas/s${index}/`, "prefix", measure(1, 100)));
  const overview = { ...atlasUsage, subtree: { ...measure(16, 1000), unsized_files: 6 }, direct: directFiles(measure(0, 0)), children: [...sized, unsized("atlas/u1/"), unsized("atlas/u2/")] } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview }, { relativePath: "atlas/" });

  expect(await screen.findByText("Sizes exclude 6 files with no recorded length.")).toBeTruthy();
  expect(rows("Folders").at(-1)).toEqual(["+ 2 smaller folders6 files", "", "—", "—", ""]);
});

it("says what its sizes leave out above the one prefix an inventory covers", async () => {
  const inventory = { ...archiveExternal, storage_id: archive.id, scope_prefix: "atlas/" };
  const overview = { ...atlasUsage, path: "", inventory_id: inventory.id, coverage: "truncated", subtree: { ...measure(322, 8250000000), unsized_files: 5 }, children: [usageChild("atlas/", "prefix", measure(322, 8250000000))] };
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview, [`/api/v1/inventories/${inventory.id}`]: inventory });

  expect(await screen.findByText(/^Inventory covers /)).toBeTruthy();
  expect(screen.getByText("Sizes exclude 5 files with no recorded length.")).toBeTruthy();
});

it("renders paths and descriptions as text and links a Bucket prefix with a dot segment to its own address", async () => {
  const hostile = {
    ...atlasUsage,
    children: [
      usageChild("atlas/<img src=x onerror=alert(1)>/", "prefix", measure(1, 10)),
      usageChild("atlas/../", "prefix", measure(1, 10)),
    ],
    registered: [{ ...atlasUsage.registered[0], description: "<b>bold</b>" }],
  } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: hostile }, { relativePath: "atlas/" });

  expect(await screen.findByText("<img src=x onerror=alert(1)>/")).toBeTruthy();
  expect(document.body.querySelector("img")).toBeNull();
  expect(document.body.querySelector("b")).toBeNull();
  expect(screen.getByText("<b>bold</b>")).toBeTruthy();
  expect(screen.getByText("../").closest("a")?.getAttribute("href")).toBe("/s/archive/atlas/;../?view=overview");
});

it("names a folder whose name is not valid UTF-8 for showing, with its figures and no link", async () => {
  const unnamed = { ...usageChild("atlas/x/", "prefix", measure(1, 10)), path: null, raw_key: "YXRsYXMv/y8=", display_name: "\uFFFD/" };
  const overview = { ...atlasUsage, children: [usageChild("atlas/plain/", "prefix", measure(2, 30)), unnamed] } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview }, { relativePath: "atlas/" });

  expect((await screen.findByText("plain/")).closest("a")?.getAttribute("href")).toBe("/s/archive/atlas/plain/?view=overview");
  expect(screen.getByText("\uFFFD/").closest("a")).toBeNull();
  expect(rows("Folders").slice(0, 2).map((row) => row.slice(0, 3))).toEqual([["plain/", "", "30 B"], ["\uFFFD/", "", "10 B"]]);
});

/** devroot is a Filesystem at devbox's `/`, with data starting at /data and work at /mnt/work. */
const devroot = { ...work, id: "fs_d6jc2s8fctc5g3p2m7k0", slug: "devroot", uri: "file:///", filesystem: { ...work.filesystem, path: "/" } };
const data = { ...work, id: "fs_d6jc2s8fctc5g3p2m7l0", slug: "bulk", uri: "file:///data", filesystem: { ...work.filesystem, path: "/data" } };
const filesystems = machineFilesystems([devroot, data, work], devbox);
const devrootResource = { filesystems, id: devroot.id, mountedAt: { machine: "devbox", path: "/" }, slug: "devroot" } satisfies StorageResource;

it("sizes a volume inside a folder, and a pinned volume with no inventory, from their roots' last refresh", async () => {
  const GiB = 1024 ** 3;
  const recorded = (storage_id: string, size_bytes: number, allocated_bytes: number) => ({ ...archiveRoot, storage_id, observation: { ...archiveRoot.observation, kind: "directory", subtree: { file_count: 9, size_bytes, allocated_bytes, last_modified_at: null } } });
  renderOverview({
    [`/api/v1/storage/${devroot.id}/usage`]: { ...workUsage, storage_id: devroot.id, children: [usageChild("home", "directory", measure(30, 3000))] },
    [`/api/v1/storage/${data.id}/usage`]: new Failure(409, "INVENTORY_REQUIRED"),
    [`/api/v1/storage/${data.id}/path`]: recorded(data.id, 3.2 * GiB, 2 * GiB),
    [`/api/v1/storage/${work.id}/path`]: recorded(work.id, 157 * GiB, 150 * GiB),
  }, { kind: "filesystem", resource: devrootResource });

  const bulk = (await screen.findByRole("link", { name: "Open filesystem bulk" })).closest("tr")!;
  await waitFor(() => expect(bulk.querySelector(".overview-number")?.textContent).toBe("2.0 GiB"));
  expect(bulk.querySelector(".overview-fill")).toBeNull();
  const folder = screen.getByRole("link", { name: "mnt" }).closest("tr")!;
  expect(within(folder).getByText("a volume inside")).toBeTruthy();
  await waitFor(() => expect(within(folder).getByText("a volume inside").getAttribute("title")).toContain("On disk: 150.0 GiB · Apparent size: 157.0 GiB · From the filesystem work"));
  expect(folder.querySelector("details")).toBeNull();
});

it("gives a pinned volume with no inventory the space on disk its root's last refresh recorded", async () => {
  const GiB = 1024 ** 3;
  renderOverview({
    [`/api/v1/storage/${devroot.id}/usage`]: { ...workUsage, storage_id: devroot.id, children: [] },
    [`/api/v1/storage/${data.id}/usage`]: new Failure(409, "INVENTORY_REQUIRED"),
    [`/api/v1/storage/${data.id}/path`]: { ...archiveRoot, storage_id: data.id, observation: { ...archiveRoot.observation, kind: "directory", subtree: { file_count: 9, size_bytes: 3.2 * GiB, allocated_bytes: 3.5 * GiB, last_modified_at: null } } },
  }, { kind: "filesystem", resource: devrootResource });

  const bulk = (await screen.findByRole("link", { name: "Open filesystem bulk" })).closest("tr")!;
  await waitFor(() => expect(bulk.querySelector(".overview-number")?.textContent).toBe("3.5 GiB"));
  expect(bulk.querySelector(".overview-number [title]")?.getAttribute("title")).not.toContain("is not counted");
});

it("marks a pinned volume's figures from a truncated last refresh as lower bounds, and keeps them bare for unread entries alone, as show does", async () => {
  for (const unread of [undefined, 1]) {
    const observation = {
      ...archiveRoot.observation, kind: "directory", coverage: "truncated", unread_entries_only: unread,
      exclusions: { permission_denied: 0, nested_mount: 1, symlink: 0, over_budget: 0, io_error: 1 },
      subtree: { file_count: 9, size_bytes: 10_100_000, allocated_bytes: 3_260_416, last_modified_at: null },
    };
    renderOverview({
      [`/api/v1/storage/${devroot.id}/usage`]: { ...workUsage, storage_id: devroot.id, children: [] },
      [`/api/v1/storage/${data.id}/usage`]: new Failure(409, "INVENTORY_REQUIRED"),
      [`/api/v1/storage/${data.id}/path`]: { ...archiveRoot, storage_id: data.id, observation },
    }, { kind: "filesystem", resource: devrootResource });

    const bulk = (await screen.findByRole("link", { name: "Open filesystem bulk" })).closest("tr")!;
    await waitFor(() => expect(bulk.querySelector(".overview-number")?.textContent).toBe(unread ? "3.1 MiB" : "≥3.1 MiB"));
    await waitFor(() => expect(bulk.querySelector(".overview-number [title]")?.getAttribute("title")?.split(" · ").pop()).toBe(unread ? "9 files" : "≥9 files"));
    expect(bulk.querySelector(".overview-number [title]")?.getAttribute("title")).toContain(unread ? "On disk: 3.1 MiB · Apparent size: 9.6 MiB" : "On disk: ≥3.1 MiB · Apparent size: ≥9.6 MiB");
    expect(bulk.querySelector(".overview-number [title]")?.getAttribute("title")).toContain("1 folder here is on another disk and is not counted");
    cleanup();
  }
});

it("gives a pinned volume whose Overview read failed a dash, not its root's last refresh already read", async () => {
  const refreshed = { ...archiveRoot, storage_id: data.id, observation: { ...archiveRoot.observation, kind: "directory", subtree: { file_count: 9, size_bytes: 3.2 * 1024 ** 3, allocated_bytes: 2 * 1024 ** 3, unsized_files: 0, unmeasured_entries: 0, last_modified_at: null } } } satisfies Path;
  const { client } = renderOverview({
    [`/api/v1/storage/${devroot.id}/usage`]: { ...workUsage, storage_id: devroot.id, children: [usageChild("home", "directory", measure(30, 3000))] },
    [`/api/v1/storage/${data.id}/usage`]: new Failure(500, "INTERNAL"),
  }, { cached: [[pathRecordQuery(data.id, "").queryKey, pathRowFromRegistration(refreshed)]], kind: "filesystem", resource: devrootResource });

  const bulk = (await screen.findByRole("link", { name: "Open filesystem bulk" })).closest("tr")!;
  await waitFor(() => expect(client.getQueryState(usageQuery(data.id, "").queryKey)?.status).toBe("error"));
  expect(bulk.querySelector(".overview-number")?.textContent).toBe("—");
});

it("summarizes a Filesystem folder by component paths, pinning a volume that starts there as its own row and naming one deeper", async () => {
  const root = {
    ...workUsage,
    storage_id: devroot.id,
    children: [
      usageChild("data", "directory", measure(0, 0)),
      usageChild("home", "directory", measure(30, 3000, 8192)),
    ],
  } satisfies PathUsage;
  renderOverview({
    [`/api/v1/storage/${devroot.id}/usage`]: root,
    [`/api/v1/storage/${data.id}/usage`]: { ...workUsage, storage_id: data.id, subtree: measure(5, 2048, 4096) },
  }, { kind: "filesystem", resource: devrootResource });

  await waitFor(() => expect(rows("Folders")).toEqual([
    ["data", "", "4.0 KiB", "", ""],
    ["home", "", "8.0 KiB", "—", "—"],
    ["mnt", "", "—", "—", ""],
    ["Files directly hereApparent size: 96 B · 1 file", "", "4.0 KiB", "—", ""],
  ]));
  expect(screen.getByText("Separate volume · excluded from this total")).toBeTruthy();
  expect(screen.getByRole("link", { name: "Open filesystem bulk" }).getAttribute("href")).toBe("/s/bulk");
  expect(screen.getByRole("link", { name: "home" }).getAttribute("href")).toBe("/s/devroot/home?view=overview");
  // The folder holding work deeper is not in the Overview, so it has no figures of its own.
  expect(screen.getByRole("link", { name: "mnt" }).closest("tr")?.textContent).toContain("a volume inside");
});

it("uses a separate volume's Overview for its bounds and disk and unread notes", async () => {
  for (const unread of [undefined, 1]) {
    renderOverview({
      [`/api/v1/storage/${devroot.id}/usage`]: {
        ...workUsage, storage_id: devroot.id, coverage: "full", unread_entries: 0,
      },
      [`/api/v1/storage/${data.id}/usage`]: {
        ...workUsage, storage_id: data.id, subtree: measure(5, 2048, 4096),
        coverage: "truncated", unread_entries: 1, unread_entries_only: unread,
        nested_mount_count: 1,
        children: [{ ...usageChild("nested", "directory", measure(0, 0, 0)), issue: "nested_mount" }],
      },
    }, { kind: "filesystem", resource: devrootResource });

    const row = (await screen.findByRole("link", { name: "Open filesystem bulk" })).closest("tr")!;
    await waitFor(() => expect(row.querySelector(".overview-number")?.textContent).toBe(unread ? "4.0 KiB" : "≥4.0 KiB"));
    expect(row.querySelector(".overview-number [title]")?.getAttribute("title")?.split(" · ").pop()).toBe(unread ? "5 files" : "≥5 files");
    expect(row.querySelector(".overview-number [title]")?.getAttribute("title")).toContain("1 folder here is on another disk and is not counted");
    expect(screen.queryByText("1 folder here is on another disk and is not counted")).toBeNull();
    if (unread) {
      expect.soft(within(row).queryByText(/could not be read/)).toBeNull();
      const note = await screen.findByText("1 entry could not be read in this inventory.");
      expect(screen.getAllByText(/could not be read/).map((entry) => entry.textContent)).toEqual(["1 entry could not be read in this inventory."]);
      expect.soft(note.closest("p")?.textContent).toBe("bulk · 1 entry could not be read in this inventory.");
    } else {
      expect.soft(screen.queryByText("1 entry could not be read in this inventory.")).toBeNull();
    }
    const size = unread ? "On disk: 4.0 KiB · Apparent size: 2.0 KiB" : "On disk: ≥4.0 KiB · Apparent size: ≥2.0 KiB";
    expect.soft(row.querySelector(".overview-number [title]")?.getAttribute("title")).toMatch(/^From the filesystem bulk · observed /);
    expect.soft(row.querySelector(".overview-number [title]")?.getAttribute("title")).toContain(size);
    expect.soft(row.querySelector(".overview-mobile-facts")?.textContent).toMatch(new RegExp(`^Apparent size: ${unread ? "" : "≥"}2\\.0 KiB`));
    expect(screen.queryByText(/Inventory incomplete/)).toBeNull();
    cleanup();
  }
});

it("drops a folder's, a pinned volume's and the direct files' exact file count from their hover and phone line past the safe integer range", async () => {
  // The wire's 2^53 + 1 parses to 2^53, so its digits would be wrong; the sizes stay.
  const huge: number = JSON.parse("9007199254740993");
  const root = {
    ...workUsage,
    storage_id: devroot.id,
    children: [
      usageChild("home", "directory", measure(huge, 3000, 8192)),
      usageChild("srv", "directory", measure(3, 1000, 4096)),
    ],
    direct: directFiles(measure(huge, 96)),
  } satisfies PathUsage;
  renderOverview({
    [`/api/v1/storage/${devroot.id}/usage`]: root,
    [`/api/v1/storage/${data.id}/usage`]: { ...workUsage, storage_id: data.id, subtree: measure(huge, 2048, 16384) },
  }, { kind: "filesystem", resource: devrootResource });

  await waitFor(() => expect(rows("Folders")[0]).toEqual(["data", "", "16.0 KiB", "", ""]));
  await waitFor(() => expect(screen.getByRole("link", { name: "Open filesystem bulk" }).closest("tr")?.querySelector(".overview-number [title]")?.getAttribute("title")).toMatch(/^From the filesystem bulk · observed [^·]+ · On disk: 16.0 KiB · Apparent size: 2\.0 KiB$/));
  expect(screen.getByRole("link", { name: "home" }).closest("tr")?.getAttribute("title")).toBe("On disk: 8.0 KiB · Apparent size: 2.9 KiB");
  expect(screen.getByRole("link", { name: "home" }).closest("tr")?.textContent).not.toContain(huge.toLocaleString());
  expect(screen.getByRole("link", { name: "srv" }).closest("tr")?.getAttribute("title")).toBe("On disk: 4.0 KiB · Apparent size: 1000 B · 3 files");
  const direct = screen.getByText("Files directly here", { exact: false }).closest("tr");
  expect(direct?.getAttribute("title")).toBe("On disk: unavailable · Apparent size: 96 B");
  expect(direct?.textContent).not.toContain(huge.toLocaleString());
});

/** usd is a cost with an amount, or none where `monthly_usd` is null. */
function usd(monthly_usd: string | null, more: Partial<Cost> = {}): Cost {
  return { monthly_usd, billable_bytes: monthly_usd === null ? 0 : 1024, unpriced_objects: 0, unpriced_bytes: 0, price_basis: monthly_usd === null ? null : "provider", objects_at_minimum: 0, ...more };
}

const pricing = { service: "aws-s3", region: "eu-west-1", dimensions: {}, currency: "USD", rates_as_of: "2026-11-24", price_basis: "provider" } satisfies PathUsage["pricing"];

/** pricedAtlas is atlas/ priced: drafts/ holds fewer bytes but more files and costs more, and two files have no price. */
const pricedAtlas = {
  ...atlasUsage,
  pricing,
  estimated_storage_cost: usd("12.606000", { unpriced_objects: 2, unpriced_bytes: 1024 }),
  children: [
    { ...usageChild("atlas/2026/", "prefix", measure(310, 8246337208)), estimated_storage_cost: usd("2.400000") },
    { ...usageChild("atlas/drafts/", "prefix", measure(400, 3661768)), estimated_storage_cost: usd("10.200000") },
  ],
} satisfies PathUsage;

it("keeps a location's estimate to a short caveat beside it, the rest behind an info control the keyboard reaches", async () => {
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: pricedAtlas }, { asks: true, relativePath: "atlas/" });

  const totals = await screen.findByRole("region", { name: "Totals" });
  expect(totals.textContent).toContain("est. at eu-west-1 list price");
  const info = within(totals).getByRole("button", { name: "About this estimate" });
  expect(info.hasAttribute("aria-describedby")).toBe(true);
  // The sentences are the control's, and no paragraph of the page.
  expect(screen.queryByText(/^Estimated at \d+ \w{3} \d{4} /)).toBeNull();
});

it("adds a priced Bucket's monthly estimate to the totals, with du's notes, and offers Cost without a new read", async () => {
  const user = userEvent.setup();
  const { fetcher, router } = renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: pricedAtlas }, { relativePath: "atlas/" });

  const totals = await screen.findByRole("region", { name: "Totals" });
  // Two unpriced files make the amount a lower bound, which rounds down.
  expect(within(totals).getByTitle("at least $12.60").textContent).toBe("≥$12at least $12.60");
  expect(totals.textContent).toContain("/ montheu-west-1 list price");
  expect(screen.getByText(/^Estimated at \d+ \w{3} \d{4} /).textContent).toBe("Estimated at 24 Nov 2026 list prices, in USD; bills and savings may differ. Requests, retrieval, egress, free allowances, discounts and taxes are outside the estimate. 2 files, 1.0 KiB have no price.");
  expect(within(screen.getByRole("region", { name: "Folders" })).getByRole("link", { name: "2026/" }).closest("tr")?.getAttribute("title")).toBe("Size: 7.7 GiB · 310 files · $2.40 / month");

  const switcher = screen.getByRole("group", { name: "Measure" });
  expect(within(switcher).getAllByRole("button").map((button) => button.textContent)).toEqual(["Size", "Files", "Cost"]);
  await screen.findByText("No tags on the registered paths below here yet.");
  const reads = fetcher.mock.calls.length;
  await user.click(within(switcher).getByRole("button", { name: "Cost" }));
  await waitFor(() => expect(router.state.location.search).toEqual({ view: "overview", measure: "cost" }));
  expect(await within(await screen.findByRole("region", { name: "Folders" })).findByRole("columnheader", { name: "Per month" })).toBeTruthy();
  expect(rows("Folders").map((row) => row[0])).toEqual(["drafts/", "2026/", "Files directly hereSize: 1.0 KiB · 2 files"]);
  expect(fetcher.mock.calls.length).toBe(reads);
});

it("measures the storage classes by cost: amounts and shares of the estimate, ordered by them, with one note", async () => {
  const classed = {
    ...pricedAtlas,
    classes: [
      { storage_class: "STANDARD", subtree: measure(10, 8_000_000_000), estimated_storage_cost: usd("3.000000") },
      { storage_class: "GLACIER", subtree: measure(300, 200_000_000), estimated_storage_cost: usd("9.000000") },
      { storage_class: null, subtree: measure(2, 1024), estimated_storage_cost: usd(null, { unpriced_objects: 2, unpriced_bytes: 1024 }) },
    ],
  } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: classed }, { relativePath: "atlas/", search: { measure: "cost" } });

  const what = await screen.findByRole("region", { name: "Storage classes" });
  expect(within(what).getAllByRole("columnheader").map((header) => header.textContent)).toEqual(["Class", "Per month", "Share"]);
  expect(within(what).getAllByRole("row").slice(1).map((row) => within(row).getAllByRole("cell").map((cell) => cell.textContent))).toEqual([
    ["Glacier", "", "$9$9.00", "71%"],
    ["Standard", "", "$3$3.00", "24%"],
    ["No value", "", "—", "—"],
  ]);
  expect(within(what).getByText("Glacier").closest("tr")?.getAttribute("title")).toBe("190.7 MiB · 300 files");
  expect(within(what).getByText("Estimated storage per month, at list price. A dash marks files with no list price.")).toBeTruthy();
});

it("prices files directly inside the selected folder", async () => {
  const answers = { [`/api/v1/storage/${archive.id}/usage`]: { ...pricedAtlas, direct: directFiles(measure(2, 1024), usd("0.300000")) } };
  renderOverview(answers, { relativePath: "atlas/" });
  await waitFor(() => expect(rows("Folders").map((row) => row[2])).toEqual(["7.7 GiB", "3.5 MiB", "1.0 KiB"]));
  cleanup();

  renderOverview(answers, { relativePath: "atlas/", search: { measure: "files" } });
  await waitFor(() => expect(rows("Folders").map((row) => row[2])).toEqual(["400", "310", "2"]));
  cleanup();

  renderOverview(answers, { relativePath: "atlas/", search: { measure: "cost" } });
  expect(await within(await screen.findByRole("region", { name: "Folders" })).findByRole("columnheader", { name: "Per month" })).toBeTruthy();
  expect(rows("Folders").map((row) => [row[0], row[2], row[3]])).toEqual([
    ["drafts/", "$10$10.20", "81%"],
    ["2026/", "$2$2.40", "19%"],
    ["Files directly hereSize: 1.0 KiB · 2 files · 2% share", "<$1$0.30", "2%"],
  ]);
  expect(within(screen.getByRole("group", { name: "Measure" })).getByRole("button", { name: "Cost" }).getAttribute("aria-pressed")).toBe("true");
  // Registered paths have no cost, so their own sizes stay in size.
  expect(within(screen.getByRole("region", { name: "Own size of registered paths" })).getByRole("columnheader", { name: "Own size" })).toBeTruthy();
});

it("keeps the ten highest-cost folders and says Other's cost of several folders is not worked out", async () => {
  const overview = {
    ...pricedAtlas,
    subtree: measure(12, 12288),
    direct: directFiles(measure(0, 0)),
    estimated_storage_cost: usd("78.000000", { billable_bytes: 12288 }),
    children: Array.from({ length: 12 }, (_, index) => {
      const cost = index + 1;

      return {
        ...usageChild(`atlas/folder-${cost}/`, "prefix", measure(1, 1024)),
        estimated_storage_cost: usd(cost.toFixed(6)),
      };
    }),
  } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview }, { relativePath: "atlas/", search: { measure: "cost" } });

  expect(await within(await screen.findByRole("region", { name: "Folders" })).findByRole("columnheader", { name: "Per month" })).toBeTruthy();
  const folders = rows("Folders");
  expect(folders.map((row) => row[0])).toEqual([
    "folder-12/", "folder-11/", "folder-10/", "folder-9/", "folder-8/",
    "folder-7/", "folder-6/", "folder-5/", "folder-4/", "folder-3/",
    "Other, 2 foldersSize: 2.0 KiB · 2 files",
  ]);
  expect(folders[10][2]).toBe("not worked out");
});

it("gives Other of one folder that folder's own estimate, as du gives each folder's", async () => {
  const overview = {
    ...pricedAtlas,
    subtree: measure(11, 11264),
    direct: directFiles(measure(0, 0)),
    estimated_storage_cost: usd("66.000000", { billable_bytes: 11264 }),
    children: Array.from({ length: 11 }, (_, index) => ({
      ...usageChild(`atlas/folder-${index + 1}/`, "prefix", measure(1, 1024)),
      estimated_storage_cost: usd(`${index + 1}.000000`),
    })),
  } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview }, { relativePath: "atlas/", search: { measure: "cost" } });

  expect(await within(await screen.findByRole("region", { name: "Folders" })).findByRole("columnheader", { name: "Per month" })).toBeTruthy();
  const other = rows("Folders")[10];
  expect(other[0]).toMatch(/^Other, 1 folders/);
  expect(other[2]).toBe("$1$1.00");
  expect(other[3]).not.toBe("—");
});

it("counts the smaller folders as varve patterns does, with no thousands separator under en-US", async () => {
  const toLocaleString = Number.prototype.toLocaleString;
  vi.spyOn(Number.prototype, "toLocaleString").mockImplementation(function (this: number, locales?: Intl.LocalesArgument, options?: Intl.NumberFormatOptions) {
    return toLocaleString.call(this, locales ?? "en-US", options);
  });
  const overview = {
    ...pricedAtlas,
    subtree: measure(1010, 1010 * 1024),
    direct: directFiles(measure(0, 0)),
    children: Array.from({ length: 1010 }, (_, index) => usageChild(`atlas/folder-${index}/`, "prefix", measure(1, 1024))),
  } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview }, { relativePath: "atlas/" });

  await screen.findByRole("region", { name: "Folders" });
  const table = within(screen.getByRole("region", { name: "Folders" })).getAllByRole("table")[0];
  const other = within(table).getAllByRole("row")[11];
  expect(within(other).getAllByRole("cell")[0].firstChild?.textContent).toBe("+ 1000 smaller folders");
});

it("says when a Bucket has no list price", async () => {
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: atlasUsage }, { relativePath: "atlas/" });
  expect(await screen.findByText("Nothing here could be priced: archive has no list price.")).toBeTruthy();
  expect(screen.getByRole("region", { name: "Totals" }).textContent).toBe("7.7 GiBsize322files");
});

it.each([
  ["aws-s3", "assumed", "Estimated at Amazon S3 us-east-1 list prices; this endpoint's real prices may differ."],
  ["cloudflare-r2", "provider", "Estimated at Cloudflare R2 list prices."],
  ["backblaze-b2", "provider", "Estimated at Backblaze B2 pay-as-you-go list prices."],
  ["tigris", "assumed", "Estimated at Tigris Global / Single-Region list prices (placement assumed); this Bucket's actual placement may cost more."],
] as const)("names the %s price list", async (service, price_basis, sentence) => {
  const overview = {
    ...pricedAtlas,
    pricing: { ...pricing, service, region: service === "aws-s3" ? "us-east-1" : "global", price_basis },
    estimated_storage_cost: usd("0.400000", { price_basis }),
  } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${archive.id}/usage`]: overview }, { relativePath: "atlas/" });

  expect(await screen.findByText(`Estimated at 24 Nov 2026 list prices, in USD; bills and savings may differ. Requests, retrieval, egress, free allowances, discounts and taxes are outside the estimate. ${sentence}`, { selector: "p.overview-note" })).toBeTruthy();
  const totals = screen.getByRole("region", { name: "Totals" });
  expect(within(totals).getByTitle("$0.40").textContent).toBe("<$1$0.40");
});

it("marks the figures of a truncated listing as lower bounds, rounded as the command line rounds", async () => {
  const truncated = { ...pricedAtlas, coverage: "truncated", unread_entries: 0, estimated_storage_cost: usd("0.004000", { unpriced_objects: 2, unpriced_bytes: 1100 }) } satisfies PathUsage;
  const answers = { [`/api/v1/storage/${archive.id}/usage`]: truncated };
  renderOverview(answers, { relativePath: "atlas/" });

  expect(await within(await screen.findByRole("region", { name: "Totals" })).findByTitle("at least $0.00")).toBeTruthy();
  expect(screen.getByText(/^Estimated at \d+ \w{3} \d{4} /).textContent).toContain("≥2 files, ≥1.1 KiB have no price.");
  expect(within(screen.getByRole("region", { name: "Folders" })).getByRole("link", { name: "2026/" }).closest("tr")?.getAttribute("title")).toBe("Size: ≥7.7 GiB · ≥310 files · at least $2.39 / month");
  cleanup();

  renderOverview(answers, { relativePath: "atlas/", search: { measure: "cost" } });
  expect(await within(await screen.findByRole("region", { name: "Folders" })).findByRole("columnheader", { name: "Per month" })).toBeTruthy();
  expect(within(screen.getByRole("region", { name: "Folders" })).getByRole("link", { name: "2026/" }).closest("tr")?.getAttribute("title")).toBe("Size: ≥7.7 GiB · ≥310 files");
});

/** groupValue is one value of a grouped tag key, holding `size` bytes in one path. */
function groupValue(value: string | null, size: number | null, more: Partial<PathGroupValue> = {}): PathGroupValue {
  return { value, path_count: 1, file_count: 10, size_bytes: size, allocated_bytes: null, unsized_files: size === null ? 10 : 0, unmeasured_entries: 0, size_unknown_count: 0, allocation_unknown_count: 1, estimated_storage_cost: usd("1.000000"), cost_unknown_count: 0, last_modified_at: null, unobserved_count: 0, without_stored_totals_count: 0, totals_in_ancestor_count: 0, truncated_count: 0, oldest_observed_at: null, newest_observed_at: null, ...more };
}

const tagKeys = page([{ key: "lifecycle", path_count: 3, value_count: 1 }, { key: "owner", path_count: 1, value_count: 1 }, { key: "project", path_count: 2, value_count: 3 }]);

const tagGroups = {
  items: [],
  total: 3,
  next_cursor: null,
  groups: {
    project: {
      basis: "subtree",
      storages: [],
      overlaps: true,
      total_values: 3,
      values: [
        groupValue("beta", 5000, { estimated_storage_cost: null, cost_unknown_count: 1 }),
        groupValue("atlas", 1100, { path_count: 2, estimated_storage_cost: usd("1.600000"), cost_unknown_count: 1, truncated_count: 1 }),
        groupValue(null, 100),
      ],
    },
    lifecycle: { basis: "subtree", storages: [], overlaps: false, total_values: 1, values: [groupValue("keep", 8100)] },
    owner: { basis: "subtree", storages: [], overlaps: false, total_values: 0, values: [] },
  },
};

it("groups the registered paths here by tag in one read, linking each value to Registered paths filtered by it", async () => {
  const { fetcher } = renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: atlasUsage,
    "/api/v1/tag-keys": tagKeys,
    "/api/v1/paths/query": tagGroups,
  }, { relativePath: "atlas/" });

  const project = await screen.findByRole("region", { name: "Tag project" });
  const tags = screen.getByRole("region", { name: /^Tags by / });
  // In the record's count of the registered paths here asks no group.
  const posts = fetcher.mock.calls.filter((call) => String(call[0]).startsWith("/api/v1/paths/query") && String((call as unknown as [string, RequestInit])[1].body).includes("group_by"));
  expect(posts.map((call) => JSON.parse(String((call as unknown as [string, RequestInit])[1].body)))).toEqual([
    { filter: { storage_ids: [archive.id], under_path: "atlas/" }, include: ["groups", "items"], sort: "path", direction: "asc", limit: 1, group_by: ["lifecycle", "project", "owner"] },
  ]);

  expect(within(project).getAllByRole("listitem").map((item) => item.textContent)).toEqual(["beta4.9 KiB", "atlas≥1.1 KiB"]);
  expect(within(project).getByRole("link", { name: "atlas" }).getAttribute("href")).toBe("/s/archive/atlas/?view=paths&q=project%3Aatlas");
  expect(within(project).getByRole("link", { name: "atlas" }).closest("li")?.getAttribute("title")).toBe("2 registered paths · ≥1.1 KiB · ≥10 files · at least $1.59 / month · 1 path partly counted · 1 path with no known cost");
  expect(within(project).getByRole("link", { name: /^No value/ }).getAttribute("href")).toBe("/s/archive/atlas/?view=paths&q=-project%3A*");
  // A key every registered path here has with one value folds into a line; a key no path here has is left out.
  expect(within(tags).getByRole("link", { name: "lifecycle keep" }).getAttribute("href")).toBe("/s/archive/atlas/?view=paths&q=lifecycle%3Akeep");
  expect(within(tags).queryByText(/owner/)).toBeNull();
  expect(tags.textContent).toContain("Of the registered paths below here. Registered paths with different values nest here, so a file can count under two values.");
  expect(tags.textContent).not.toMatch(/%/);
  // The key opens Registered paths grouped by its values.
  expect(within(project).getByRole("link", { name: "project" }).getAttribute("href")).toBe("/s/archive/atlas/?view=paths&group=t%3Aproject");
});

it("says in the record how many paths are registered here, and how many have no value for the first keys of the order", async () => {
  renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: atlasUsage,
    "/api/v1/tag-keys": tagKeys,
    "/api/v1/paths/query": tagGroups,
  }, { relativePath: "atlas/" });

  const record = await screen.findByTestId("in-the-record");
  expect(within(record).getByRole("heading", { name: "In the record" })).toBeTruthy();
  expect((await within(record).findByRole("link", { name: "3 registered paths" })).getAttribute("href")).toBe("/s/archive/atlas/?view=paths");
  expect(within(record).getByRole("region", { name: "Own size of registered paths" })).toBeTruthy();
  // A key no registered path here has is left out.
  const empty = await within(record).findByRole("region", { name: "Tags with no value" });
  expect(within(empty).getAllByRole("listitem").map((item) => item.textContent)).toEqual(["lifecycle · 0% of registered paths have no value", "project · 25% of registered paths have no value"]);
  expect(within(empty).getByRole("link", { name: "project" }).getAttribute("href")).toBe("/s/archive/atlas/?view=paths&q=-project%3A*");
  expect(within(screen.getByRole("region", { name: "Worth a look" })).queryByRole("button", { name: /No description|Own size of registered paths/ })).toBeNull();
});

it("lists the keys the storage's owner features first, in their order", async () => {
  const { fetcher } = renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: atlasUsage,
    [`/api/v1/storage/${archive.id}/path`]: { ...archiveRoot, attributes: { "ui.featured-tags": JSON.stringify(["owner", "lifecycle", "gone"]) } },
    "/api/v1/tag-keys": tagKeys,
    "/api/v1/paths/query": tagGroups,
  }, { relativePath: "atlas/" });

  await screen.findByRole("region", { name: "Tag project" });
  const posts = fetcher.mock.calls.filter((call) => String(call[0]).startsWith("/api/v1/paths/query"));
  expect(JSON.parse(String((posts.at(-1) as unknown as [string, RequestInit])[1].body)).group_by).toEqual(["owner", "lifecycle", "project"]);
});

it("leaves the location's own registered path out, as Registered paths does", async () => {
  const effective = (value: string) => ({ value, inherited: false, inherited_from: null });
  const own = { ...archiveRoot, path: "atlas/", effective_tags: { project: effective("atlas"), lifecycle: effective("keep") } };
  renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: atlasUsage,
    "/api/v1/tag-keys": tagKeys,
    "/api/v1/paths/query": { ...tagGroups, items: [own] },
  }, { relativePath: "atlas/" });

  // atlas/ shares atlas, whose figures held its own files and are no longer known; keep was atlas/'s alone.
  const project = await screen.findByRole("region", { name: "Tag project" });
  expect(within(project).getAllByRole("listitem").map((item) => item.textContent)).toEqual(["beta4.9 KiB", "atlas—"]);
  // Its partly counted and unpriced counts may be atlas/'s own, so the hover leaves them out.
  expect(within(project).getByRole("link", { name: "atlas" }).closest("li")?.getAttribute("title")).toBe("1 registered path · —");
  expect(within(project).getByRole("link", { name: /^No value/ })).toBeTruthy();
  expect(screen.queryByRole("link", { name: "lifecycle keep" })).toBeNull();
});

it("shows an unknown owner size for the child of an inventoried location with the same owner", async () => {
  const ownBytes = 10;
  const childBytes = 2;
  const tags = { owner: "team" };
  const own = registered(work, "d", { tags });
  const paths = [own, registered(work, "d/sub", { tags })];
  const owner = {
    basis: "partition",
    storages: [{ storage_id: work.id, basis: "partition", pricing: null }],
    overlaps: false,
    total_values: 1,
    values: [groupValue("team", ownBytes + childBytes, { path_count: 2, file_count: 2, estimated_storage_cost: null, cost_unknown_count: 2 })],
  };
  renderOverview({
    [`/api/v1/storage/${work.id}/usage`]: { ...workUsage, path: own.path, direct: measure(1, ownBytes), subtree: measure(2, ownBytes + childBytes) },
    "/api/v1/tag-keys": page([{ key: "owner", path_count: 2, value_count: 1 }]),
    "/api/v1/paths/query": { items: paths.slice(0, 1), total: paths.length, next_cursor: "next", groups: { owner } },
  }, { kind: "filesystem", resource: workResource, relativePath: own.path });

  const team = await screen.findByRole("link", { name: "owner team" });
  expect(team.closest("span")?.textContent).toBe("owner team —");
});

it("shows a known zero owner size for the child of an inventoried location with the same owner", async () => {
  const tags = { owner: "team" };
  const own = registered(work, "d", { tags });
  const paths = [own, registered(work, "d/sub", { tags })];
  const owner = {
    basis: "partition",
    storages: [{ storage_id: work.id, basis: "partition", pricing: null }],
    overlaps: false,
    total_values: 1,
    values: [groupValue("team", 0, { path_count: 2, file_count: 0, allocated_bytes: 0, unobserved_count: 0, truncated_count: 0, estimated_storage_cost: null, cost_unknown_count: 2 })],
  };
  renderOverview({
    [`/api/v1/storage/${work.id}/usage`]: { ...workUsage, path: own.path, direct: measure(0, 0), subtree: measure(0, 0) },
    "/api/v1/tag-keys": page([{ key: "owner", path_count: 2, value_count: 1 }]),
    "/api/v1/paths/query": { items: paths.slice(0, 1), total: paths.length, next_cursor: "next", groups: { owner } },
  }, { kind: "filesystem", resource: workResource, relativePath: own.path });

  const team = await screen.findByRole("link", { name: "owner team" });
  expect(team.closest("span")?.textContent).toBe("owner team 0 B");
});

it("counts the values below here as a lower bound where the location's own value was not returned", async () => {
  const own = { ...archiveRoot, path: "atlas/", effective_tags: { project: { value: "zeta", inherited: false, inherited_from: null } } };
  const project = { ...tagGroups.groups.project, total_values: 7, values: [...tagGroups.groups.project.values, groupValue("gamma", 300), groupValue("delta", 200)] };
  renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: atlasUsage,
    "/api/v1/tag-keys": tagKeys,
    "/api/v1/paths/query": { ...tagGroups, items: [own], groups: { ...tagGroups.groups, project } },
  }, { relativePath: "atlas/" });

  // Two values were not returned, one of them zeta, atlas/'s own: two more values below here if zeta is atlas/'s alone, three if not.
  const region = await screen.findByRole("region", { name: "Tag project" });
  expect(region.querySelector(".overview-note")?.textContent).toBe("at least 2 more values · No value: 100 B");
});

it("keeps the ordering qualifier under Files where the one value not returned is the location's own", async () => {
  const own = { ...archiveRoot, path: "atlas/", effective_tags: { project: { value: "zeta", inherited: false, inherited_from: null } } };
  const project = { ...tagGroups.groups.project, total_values: 6, values: [...tagGroups.groups.project.values, groupValue("gamma", 300), groupValue("delta", 200)] };
  renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: atlasUsage,
    "/api/v1/tag-keys": tagKeys,
    "/api/v1/paths/query": { ...tagGroups, items: [own], groups: { ...tagGroups.groups, project } },
  }, { relativePath: "atlas/", search: { measure: "files" } });

  // zeta, atlas/'s own, was not returned; a path below here may share it, and it may have the most files.
  const region = await screen.findByRole("region", { name: "Tag project" });
  expect(region.querySelector(".overview-note")?.textContent).toBe("at least 1 more value, ordered among the 5 largest · No value: 10");
});

it("orders tag values by cost under Cost, a dash for a value with no known cost", async () => {
  renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: pricedAtlas,
    "/api/v1/tag-keys": tagKeys,
    "/api/v1/paths/query": tagGroups,
  }, { relativePath: "atlas/", search: { measure: "cost" } });

  const project = await screen.findByRole("region", { name: "Tag project" });
  expect(within(project).getAllByRole("listitem").map((item) => item.textContent)).toEqual(["atlas≥$1at least $1.59", "beta—"]);
});

it("offers to tag a registered path when none here has a tag", async () => {
  const { fetcher } = renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: atlasUsage,
    "/api/v1/tag-keys": tagKeys,
    "/api/v1/paths/query": { ...tagGroups, groups: { project: tagGroups.groups.owner, lifecycle: tagGroups.groups.owner, owner: tagGroups.groups.owner } },
  }, { relativePath: "atlas/" });

  expect(await screen.findByText("No tags on the registered paths below here yet.")).toBeTruthy();
  expect(screen.getByRole("link", { name: "Tag a registered path" }).getAttribute("href")).toBe("/s/archive/atlas/?view=paths");
  expect(fetcher.mock.calls.filter((call) => String(call[0]).startsWith("/api/v1/paths/query") && String((call as unknown as [string, RequestInit])[1].body).includes("group_by"))).toHaveLength(1);

  // A read-only server does not invite the visitor to tag.
  cleanup();
  renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: atlasUsage,
    "/api/v1/tag-keys": tagKeys,
    "/api/v1/paths/query": { ...tagGroups, groups: { project: tagGroups.groups.owner, lifecycle: tagGroups.groups.owner, owner: tagGroups.groups.owner } },
  }, { cached: [[machineKeys.record, readOnlyRecord]], relativePath: "atlas/" });
  expect(await screen.findByText("No tags on the registered paths below here yet.")).toBeTruthy();
  expect(screen.queryByRole("link", { name: "Tag a registered path" })).toBeNull();
});

/** tenFiles is atlas/ holding ten files, 1000 B, with no storage class recorded. */
const tenFiles = { ...atlasUsage, subtree: measure(10, 1000), classes: [] } satisfies PathUsage;

/** amountOf is some of the files a tag key divides, unpriced as in a Bucket with no price line. */
function amountOf(files: number, bytes: number) {
  return { subtree: measure(files, bytes), estimated_storage_cost: unpricedCost(measure(files, bytes)) };
}

/** panelsOf are the panels of tenFiles' analysis, with the overrides given. */
function panelsOf(overrides: Record<string, unknown> = {}) {
  return {
    panel_path: "atlas/",
    unfiltered: measure(10, 1000),
    timeline: { resolution: "day", bins: [{ start: "2026-11-03T00:00:00Z", end: "2026-11-04T00:00:00Z", subtree: measure(10, 1000) }], older: measure(0, 0), undated_count: 0 },
    ages: [band("0-7 days", 10, 1000), band("7-30 days", 0, 0)],
    size_bands: [band(">=64 MiB", 10, 1000)],
    types: { top: [band("", 10, 1000)], other: measure(0, 0), distinct: 1, capped: false },
    largest_files: [{ path: "atlas/2026/big.bin", raw_key: null, display_name: "big.bin", size_bytes: 800, last_modified_at: "2026-11-03T12:00:00Z" }],
    largest_one_percent_size_bytes: 800,
    median_bytes: 100,
    described: measure(9, 900),
    inspection: { no_description: [], no_recent_writes: [], many_small_files: [], capped: false },
    tags: [
      { key: "kind", distinct: 1, values: [{ value: "dataset", ...amountOf(9, 900) }], other: amountOf(0, 0), none: amountOf(1, 100) },
      { key: "project", distinct: 1, values: [{ value: "demo", ...amountOf(10, 1000) }], other: amountOf(0, 0), none: amountOf(0, 0) },
    ],
    ...overrides,
  };
}

/**
 * renderAnalyzed renders tenFiles' Overview with its analysis answering `overview` and the panels
 * given; `more` are further answers and `header` the location header above the page.
 */
function renderAnalyzed(panels: Record<string, unknown> = {}, search: Record<string, string> = {}, overview: PathUsage = tenFiles, { header, more = {} }: { header?: React.ReactNode; more?: Record<string, unknown> } = {}) {
  return renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: analysisOf(overview, panelsOf(panels)),
    ...more,
  }, { address: "/s/archive/atlas/", header, relativePath: "atlas/", search });
}

/** analysisCalls are the analysis reads made, each as its URL. */
function analysisCalls(fetcher: ReturnType<typeof renderOverview>["fetcher"]) {
  return fetcher.mock.calls.map((call) => new URL(String(call[0]), "http://varve.test")).filter((url) => url.searchParams.has("include"));
}

const initialBigParts = "ages,largest_files,median_bytes,described,inspection,tags,hints";
const bigCount = 1_000_001;

/** thresholdUsage is a fully listed prefix with all its objects directly inside. */
function thresholdUsage(files: number) {
  const subtree = measure(files, files * 100);
  return { ...tenFiles, children: [], direct: directFiles(subtree), registered: [], subtree, unregistered: measure(0, 0) };
}

/** renderThresholdPage answers only the requested parts, with ten objects left when filtered. */
function renderThresholdPage(count: number, search: Record<string, string> = {}) {
  const plain = thresholdUsage(count);
  const selected = thresholdUsage(search["o.q"] ? 10 : count);
  const { subtree } = selected;
  const tagged = Math.floor(subtree.file_count / 2);
  const panels = {
    unfiltered: plain.subtree,
    ages: [band("0-7 days", subtree.file_count, subtree.file_count * 100)],
    types: { top: [{ label: "", subtree }], other: measure(0, 0), distinct: 1, capped: false },
    tags: [{
      key: "kind",
      distinct: 1,
      values: [{ value: "dataset", ...amountOf(tagged, tagged * 100) }],
      other: amountOf(0, 0),
      none: amountOf(subtree.file_count - tagged, (subtree.file_count - tagged) * 100),
    }],
  };
  const { fetcher } = renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: (url: URL) => requestedParts(url, url.searchParams.has("query") ? selected : plain, {
      ...panels,
      timeline: { ...panelsOf().timeline, resolution: url.searchParams.get("resolution") ?? "day" },
    }),
  }, { address: "/s/archive/atlas/", relativePath: "atlas/", search });

  const requests = () => fetcher.mock.calls.map(([url]) => new URL(String(url), "http://varve.test"));
  return {
    usage: () => requests().filter((url) => url.pathname.endsWith("/usage")).map((url) => [
      included(url), url.searchParams.get("query"),
    ]),
  };
}

it("defers a big prefix's breakdowns until opened", async () => {
  const { usage } = renderThresholdPage(bigCount);
  await screen.findByRole("link", { name: "dataset" });
  expect(usage()).toEqual([[null, null], [initialBigParts, null]]);

  const user = userEvent.setup();
  const types = screen.getByRole("button", { name: "Types", pressed: false });
  await user.click(types);
  await screen.findByRole("link", { name: "No extension" });
  expect(usage()).toEqual([[null, null], [initialBigParts, null], ["types", null]]);

  await user.click(types);
  expect(screen.queryByRole("link", { name: "No extension" })).toBeNull();
  await user.click(types);
  expect(screen.getByRole("link", { name: "No extension" })).toBeTruthy();
  expect(usage()).toEqual([[null, null], [initialBigParts, null], ["types", null]]);

  await user.click(screen.getByRole("button", { name: "Last modified", expanded: false }));
  await screen.findByRole("group", { name: "Files by day of last modification" });
  expect(usage().at(-1)).toEqual(["timeline", null]);

  await user.click(screen.getByRole("button", { name: "File size", expanded: false }));
  await within(screen.getByRole("region", { name: "File size" })).findByText(/Typical file/);
  expect(usage()).toEqual([[null, null], [initialBigParts, null], ["types", null], ["timeline", null], ["size_bands", null]]);
});

it("loads every part in one read after the plain read at the cutoff", async () => {
  const { usage } = renderThresholdPage(bigCount - 1);
  await screen.findByRole("link", { name: "No extension" });
  expect(usage()).toEqual([[null, null], [pageParts.join(","), null]]);
});

it("uses the unfiltered count for a big prefix with a small filtered result", async () => {
  const { usage } = renderThresholdPage(bigCount, { "o.q": "kind:dataset" });
  await screen.findByRole("link", { name: "dataset" });
  expect(screen.getByRole("region", { name: "Totals" }).textContent).toContain("10files");
  expect(usage()).toEqual([[null, null], [initialBigParts, "kind:dataset"]]);
  await userEvent.click(screen.getByRole("button", { name: "Types" }));
  await screen.findByRole("link", { name: "No extension" });
  expect(usage().at(-1)).toEqual(["types", "kind:dataset"]);
});

const bucketUsage = `/api/v1/storage/${archive.id}/usage`;

/** requestedParts mirrors getUsage's omission of parts the request did not ask for. */
function requestedParts(url: URL, usage: PathUsage, overrides: Record<string, unknown> = {}) {
  const include = url.searchParams.getAll("include");
  const panels = panelsOf(overrides);
  return { ...usage, ...Object.fromEntries(include.map((part) => [part, panels[part as keyof typeof panels]])) };
}

it.each([false, true])("waits for the current plain read with a cached small count (failure: %s)", async (failed) => {
  const current = thresholdUsage(bigCount);
  const { fetcher } = renderOverview({
    [bucketUsage]: (url: URL) => url.searchParams.has("include")
      ? requestedParts(url, current)
      : failed ? new Failure(400, "INVALID_PATH") : current,
  }, {
    cached: [[pageQuery(archive.id, "atlas/").queryKey, thresholdUsage(42)]],
    relativePath: "atlas/",
  });

  // The current count is big, so its breakdowns wait to be opened.
  if (failed) await screen.findAllByText(/INVALID_PATH/);
  else await screen.findByRole("button", { name: "Types", pressed: false });
  expect.soft(analysisCalls(fetcher).map((url) => included(url))).toEqual(failed ? [] : [initialBigParts]);
});

it("waits for Types to open again after clearing a big prefix's filter", async () => {
  const { usage } = renderThresholdPage(bigCount, { "o.q": "kind:dataset" });
  const types = await screen.findByRole("button", { name: "Types", pressed: false });
  await userEvent.click(types);
  await screen.findByRole("link", { name: "No extension" });
  await userEvent.click(types);
  await userEvent.click(screen.getByRole("button", { name: "Clear the filter" }));
  await waitFor(() => expect(screen.getByRole("region", { name: "Totals" }).textContent).toContain("1,000,001files"));
  expect(usage().filter(([include]) => include === "types")).toEqual([["types", "kind:dataset"]]);
});

it("reads a new resolution inside an open big prefix's Last modified panel", async () => {
  const { usage } = renderThresholdPage(bigCount);
  await userEvent.click(await screen.findByRole("button", { name: "Last modified", expanded: false }));
  await userEvent.click(await screen.findByRole("button", { name: "Resolution: Day · auto" }));
  await userEvent.click(await screen.findByRole("menuitemradio", { name: "Year" }));
  await screen.findByRole("group", { name: "Files by year of last modification" });
  expect(usage().filter(([include]) => include === "timeline")).toHaveLength(2);
});

it.each(["types", "initial parts"])("refreshes the figures when %s returns another inventory", async (changedOn) => {
  const previous = thresholdUsage(bigCount);
  const replacement = { ...thresholdUsage(bigCount * 2), inventory_id: "inv_replacement" };
  let replaced = false;
  const { fetcher } = renderOverview({
    [bucketUsage]: (url: URL) => {
      const include = included(url);
      if (include === (changedOn === "types" ? "types" : initialBigParts)) replaced = true;
      const overview = replaced ? replacement : previous;
      return requestedParts(url, overview, {
        types: { top: [{ label: "", subtree: overview.subtree }], other: measure(0, 0), distinct: 1, capped: false },
      });
    },
  }, { relativePath: "atlas/" });

  if (changedOn === "types") {
    await screen.findByRole("link", { name: "dataset" });
    await userEvent.click(screen.getByRole("button", { name: "Types" }));
    await waitFor(() => expect(fetcher.mock.calls.some(([url]) => String(url).includes("include=types"))).toBe(true));
    await waitFor(() => {
      expect(screen.queryByRole("link", { name: "No extension" })?.closest("tr")?.textContent ?? "").not.toContain("200%");
      expect(screen.getByRole("region", { name: "Totals" }).textContent).toContain("2,000,002files");
    });
    await userEvent.click(screen.getByRole("button", { name: "Types", pressed: false }));
    expect((await screen.findByRole("link", { name: "No extension" })).closest("tr")?.textContent).toContain("100%");
  } else {
    await screen.findByRole("link", { name: "dataset" });
    await waitFor(() => expect(screen.getByRole("region", { name: "Totals" }).textContent).toContain("2,000,002files"));
  }
});

it("reads Types again on return after a tag changes in the same inventory", async () => {
  const plain = thresholdUsage(bigCount);
  let tagged = 10;
  const { router } = renderOverview({
    [bucketUsage]: (url: URL) => {
      const overview = url.searchParams.has("query") ? thresholdUsage(tagged) : plain;
      return requestedParts(url, overview, {
        types: { top: [{ label: "", subtree: overview.subtree }], other: measure(0, 0), distinct: 1, capped: false },
      });
    },
  }, { address: "/s/archive/atlas/", relativePath: "atlas/", search: { "o.q": "kind:dataset" } });

  const openTypes = async () => {
    await userEvent.click(await screen.findByRole("button", { name: "Types", pressed: false }));
    return (await screen.findByRole("link", { name: "No extension" })).closest("tr")?.textContent;
  };
  expect(await openTypes()).toMatch(/100%10$/);
  const back = router.state.location.href;
  await act(() => router.navigate({ href: "/away" }));
  tagged = 20;
  await act(() => router.navigate({ href: back }));
  await waitFor(() => expect(screen.getByRole("region", { name: "Totals" }).textContent).toContain("20files"));
  expect(await openTypes()).toMatch(/100%20$/);
});

const taggedVisit = { address: "/s/archive/atlas/", relativePath: "atlas/", search: { "o.q": "kind:dataset" } };

/** holdResponse lets a test inspect one visit before a named response resolves. */
function holdResponse() {
  let resolve!: () => void;
  const promise = new Promise<void>((release) => { resolve = release; });
  return { promise, resolve };
}

function totals() {
  return screen.queryByRole("region", { name: "Totals" })?.textContent ?? null;
}

/** showFilteredTotals is the scope strip, which says the filtered size and its share of the size here. */
function showFilteredTotals() {
  return screen.getByTestId("scope-strip").textContent;
}

function filteredUsage(url: URL) {
  return url.pathname === bucketUsage && url.searchParams.has("query");
}

it("keeps filtered totals and the filter share loading during both reads on return", async () => {
  const plain = holdResponse();
  const filtered = holdResponse();
  const whole = thresholdUsage(bigCount);
  let returning = false;
  const { fetcher, router } = renderOverview({
    [bucketUsage]: (url: URL) => requestedParts(url, filteredUsage(url) ? thresholdUsage(returning ? 20 : 10) : whole),
  }, {
    ...taggedVisit,
    hold: (url) => !returning || url.pathname !== bucketUsage ? undefined : filteredUsage(url) ? filtered.promise : plain.promise,
  });

  await waitFor(() => expect(totals()).toContain("10files"));
  const back = router.state.location.href;
  await act(() => router.navigate({ href: "/away" }));
  returning = true;
  await act(() => router.navigate({ href: back }));
  expect.soft(totals(), "while the current unfiltered read is held").toBeNull();
  expect.soft(showFilteredTotals()).not.toMatch(/%\)/);

  await act(() => plain.resolve());
  await waitFor(() => expect(analysisCalls(fetcher)).toHaveLength(2));
  expect.soft(totals(), "while the current filtered read is held").toBeNull();
  expect.soft(showFilteredTotals()).not.toMatch(/%\)/);

  await act(() => filtered.resolve());
  await waitFor(() => expect(totals()).toContain("20files"));
  expect(showFilteredTotals()).toMatch(/ of .* \([<>]?\d+%\)/);
});

it("sends the initial parts once when returning from cached inventory A to B", async () => {
  const a = thresholdUsage(bigCount);
  const b = { ...thresholdUsage(bigCount + 1), inventory_id: "inv_b" };
  const parts = holdResponse();
  const reconcile = holdResponse();
  let returning = false;
  let plainReads = 0;
  const { client, fetcher, router } = renderOverview({
    [bucketUsage]: (url: URL) => requestedParts(url, returning ? b : a, {
      tags: [{ ...panelsOf().tags[0], values: [{ value: returning ? "replacement" : "dataset", ...amountOf(9, 900) }] }],
    }),
  }, {
    address: "/s/archive/atlas/", relativePath: "atlas/",
    hold: (url) => {
      if (!returning || url.pathname !== bucketUsage) return undefined;
      if (url.searchParams.has("include")) return parts.promise;
      if (++plainReads > 1) return reconcile.promise;
    },
  });

  await screen.findByRole("link", { name: "dataset" });
  const back = router.state.location.href;
  await act(() => router.navigate({ href: "/away" }));
  returning = true;
  await act(() => router.navigate({ href: back }));
  await waitFor(() => expect(analysisCalls(fetcher)).toHaveLength(2));
  await act(() => parts.resolve());
  await screen.findByRole("link", { name: "replacement" });
  await act(() => reconcile.resolve());
  await waitFor(() => expect(client.isFetching()).toBe(0));
  expect(analysisCalls(fetcher).map((url) => included(url))).toEqual([initialBigParts, initialBigParts]);
});

it("lets a big reconciliation read replace the earlier small inventory's bundle", async () => {
  const a = thresholdUsage(10);
  const b = { ...thresholdUsage(20), inventory_id: "inv_b" };
  const c = { ...thresholdUsage(bigCount), inventory_id: "inv_c" };
  const reconcile = holdResponse();
  let recovering = false;
  const { fetcher } = renderOverview({
    [bucketUsage]: (url: URL) => {
      const include = included(url);
      if (!include) return recovering ? c : a;
      recovering = true;
      return requestedParts(url, include === initialBigParts ? c : b);
    },
  }, {
    relativePath: "atlas/",
    hold: (url) => recovering && url.pathname === bucketUsage && !url.searchParams.has("include") ? reconcile.promise : undefined,
  });

  const plainCalls = () => fetcher.mock.calls.filter(([url]) => String(url).startsWith(bucketUsage + "?path="));
  await waitFor(() => expect(plainCalls()).toHaveLength(2));
  expect(analysisCalls(fetcher).map((url) => included(url))).toEqual([pageParts.join(",")]);
  await act(() => reconcile.resolve());
  await screen.findByRole("link", { name: "dataset" });
  expect(analysisCalls(fetcher).map((url) => included(url))).toEqual([pageParts.join(","), initialBigParts]);
});

it("reconciles a filtered fallback from a replacement before showing its figures", async () => {
  const a = thresholdUsage(bigCount);
  const b = { ...thresholdUsage(20), inventory_id: "inv_b" };
  const reconcile = holdResponse();
  let recovering = false;
  const { fetcher } = renderOverview({
    [bucketUsage]: (url: URL) => {
      const include = included(url);
      if (include === initialBigParts) return new Failure(500, "INTERNAL");
      if (filteredUsage(url)) {
        recovering = true;
        return requestedParts(url, b);
      }
      return recovering ? b : a;
    },
  }, {
    ...taggedVisit,
    hold: (url) => recovering && url.pathname === bucketUsage && !filteredUsage(url) ? reconcile.promise : undefined,
  });

  const freshPlain = () => fetcher.mock.calls.filter(([url]) => String(url).startsWith(bucketUsage + "?path="));
  await vi.waitFor(() => {
    if (freshPlain().length < 2 && !totals()) throw new Error("Waiting for the filtered fallback");
  });
  expect.soft(freshPlain(), "the fallback should request a fresh unfiltered count").toHaveLength(2);
  expect.soft(totals(), "while the replacement's plain count is held").toBeNull();
  expect.soft(showFilteredTotals()).not.toMatch(/%\)/);
  await act(() => reconcile.resolve());
  await waitFor(() => expect(totals()).toContain("20files"));
});

it("reconciles the filtered measures when Types observes a tag edit in the same inventory", async () => {
  const refresh = holdResponse();
  let tagged = 10;
  const { fetcher } = renderOverview({
    [bucketUsage]: (url: URL) => {
      const usage = thresholdUsage(filteredUsage(url) ? tagged : bigCount);
      return requestedParts(url, usage, {
        types: { top: [{ label: "", subtree: usage.subtree }], other: measure(0, 0), distinct: 1, capped: false },
      });
    },
  }, {
    ...taggedVisit,
    hold: (url) => tagged === 20 && included(url) === initialBigParts ? refresh.promise : undefined,
  });

  await waitFor(() => expect(totals()).toContain("10files"));
  tagged = 20;
  await userEvent.click(screen.getByRole("button", { name: "Types" }));
  await waitFor(() => expect(analysisCalls(fetcher).some((url) => included(url) === "types")).toBe(true));
  await vi.waitFor(() => {
    const requests = analysisCalls(fetcher).filter((url) => included(url) === initialBigParts);
    if (requests.length < 2 && !screen.queryByRole("link", { name: "No extension" })) throw new Error("Waiting for Types");
  });
  expect.soft(screen.queryByRole("link", { name: "No extension" })?.closest("tr")?.textContent ?? "").not.toContain("200%");
  expect.soft(analysisCalls(fetcher).filter((url) => included(url) === initialBigParts)).toHaveLength(2);
  await act(() => refresh.resolve());
  await waitFor(() => expect(totals()).toContain("20files"));
  expect((await screen.findByRole("link", { name: "No extension" })).closest("tr")?.textContent).toMatch(/100%20$/);
});

it("leaves a never-opened timeline resolution unread when Back changes a closed panel", async () => {
  const plain = thresholdUsage(bigCount);
  const { fetcher, router } = renderOverview({
    [bucketUsage]: (url: URL) => requestedParts(url, plain, {
      timeline: { ...panelsOf().timeline, resolution: url.searchParams.get("resolution") ?? "day" },
    }),
  }, { address: "/s/archive/atlas/", relativePath: "atlas/", search: { "o.res": "year" } });

  await screen.findByRole("button", { name: "Last modified", expanded: false });
  await act(() => router.navigate({ href: "/s/archive/atlas/" }));
  await userEvent.click(screen.getByRole("button", { name: "Last modified", expanded: false }));
  await screen.findByRole("group", { name: "Files by day of last modification" });
  await userEvent.click(screen.getByRole("button", { name: "Last modified", expanded: true }));
  await act(async () => router.history.back());
  await waitFor(() => expect(router.state.location.search).toMatchObject({ "o.res": "year" }));
  expect(screen.getByRole("button", { name: "Last modified", expanded: false })).toBeTruthy();
  expect(analysisCalls(fetcher).filter((url) => included(url) === "timeline").map((url) => url.searchParams.get("resolution"))).toEqual([null]);
});

it.each(["full", "truncated", "failed scope"] as const)("uses the inspection scope on a big filtered prefix (%s)", async (coverage) => {
  const deeper = holdResponse();
  const plain = thresholdUsage(bigCount);
  const filtered = thresholdUsage(10);
  const level = (usage: typeof plain) => ({
    ...usage, coverage: coverage === "truncated" ? "truncated" as const : "full" as const, path: "data/", direct: directFiles(measure(0, 0)),
    children: [usageChild("data/deep/", "prefix", usage.subtree)],
  });
  const inspected = usageChild("data/deep/x/", "prefix", measure(10, 1000));
  const { client, fetcher } = renderOverview({
    [bucketUsage]: (url: URL) => {
      if (url.searchParams.get("path") === "data/deep/") {
        return coverage === "failed scope" ? new Failure(500, "INTERNAL") : { ...plain, path: "data/deep/" };
      }
      return requestedParts(url, url.searchParams.has("query") ? level(filtered) : level(plain), {
        inspection: { no_description: [inspected], no_recent_writes: [], many_small_files: [], capped: false },
      });
    },
  }, {
    relativePath: "data/", search: { "o.q": "kind:dataset" },
    hold: (url) => coverage === "failed scope" && url.pathname === bucketUsage && url.searchParams.get("path") === "data/deep/"
      ? deeper.promise
      : undefined,
  });

  if (coverage === "failed scope") {
    await waitFor(() => expect(fetcher.mock.calls.some(([url]) => String(url) === `${bucketUsage}?path=data%2Fdeep%2F`)).toBe(true));
    await act(() => deeper.resolve());
    await waitFor(() => expect(client.isFetching()).toBe(0));
  }
  const look = within(await screen.findByRole("region", { name: "Under a description" }));
  expect(await look.findByRole("link", { name: coverage === "failed scope" ? "data/deep/x/" : "x/" })).toBeTruthy();
  expect(analysisCalls(fetcher).map((url) => included(url))).toEqual([initialBigParts]);
});

it("marks class and file-tag costs for truncated coverage only when it adds a bound", async () => {
  const priced = { subtree: measure(3, 900), estimated_storage_cost: usd("9.000000") };
  const partial = { subtree: measure(2, 100), estimated_storage_cost: usd("3.000000", { unpriced_objects: 1, unpriced_bytes: 50 }) };
  const tags = [{ key: "kind", distinct: 2, values: [{ value: "dataset", ...priced }, { value: "other", ...partial }], none: amountOf(0, 0), other: amountOf(0, 0) }];
  for (const unread of [undefined, 1]) {
    const overview = {
      ...pricedAtlas, coverage: "truncated", unread_entries: 1, unread_entries_only: unread,
      classes: [{ storage_class: "GLACIER", ...priced }, { storage_class: "STANDARD", ...partial }],
    } satisfies PathUsage;
    renderOverview({
      [`/api/v1/storage/${archive.id}/usage`]: analysisOf(overview, panelsOf({ types: null, tags })),
    }, { relativePath: "atlas/", search: { measure: "cost" } });
    const classes = await screen.findByRole("region", { name: "Storage classes" });
    const tag = await screen.findByRole("region", { name: "Tag kind" });
    const glacier = within(classes).getByText("Glacier").closest("tr")!;
    const dataset = within(tag).getByText("dataset").closest("li")!;
    const title = unread ? "$9.00" : "at least $8.99";
    for (const row of [glacier, dataset]) {
      const price = row.querySelector(".overview-number [title]")!;
      expect.soft(price.getAttribute("title")).toBe(title);
      expect.soft(price.querySelector("[aria-hidden]")?.textContent).toBe(unread ? "$9" : "≥$8");
    }
    for (const panel of [classes, tag]) {
      expect(within(panel).getByTitle("at least $2.99").textContent).toBe("≥$2at least $2.99");
    }
    cleanup();
  }
});

it("ends the last bar's link at the listing's end, so it counts the files the bar does", async () => {
  const bins = [
    { start: "2026-10-01T00:00:00Z", end: "2026-11-01T00:00:00Z", subtree: measure(4, 400) },
    { start: "2026-11-01T00:00:00Z", end: "2026-12-01T00:00:00Z", subtree: measure(6, 600) },
  ];
  renderAnalyzed({ timeline: { resolution: "month", bins, older: measure(0, 0), undated_count: 1 } }, {}, { ...tenFiles, observed_at: "2026-11-24T03:10:00Z", current_through: "2026-11-24T03:10:00Z" });

  const columns = await screen.findByRole("group", { name: "Files by month of last modification" });
  const query = (name: RegExp) => new URL(within(columns).getByRole("link", { name }).getAttribute("href") ?? "", "http://test").searchParams.get("o.q");
  expect(query(/^Oct 2026/)).toBe("modified:>=2026-10-01 modified:<2026-11-01");
  // A file dated after the listing's end is no bar's, but a bound at the calendar's end would take it.
  expect(query(/^Nov 2026/)).toBe("modified:>=2026-11-01 modified:<=2026-11-24T03:10:00Z");
});

it("zooms into a timeline bar beside a bound typed, and links the files older than the first", async () => {
  const bins = [
    { start: "2026-09-01T00:00:00Z", end: "2026-10-01T00:00:00Z", subtree: measure(4, 400) },
    { start: "2026-10-01T00:00:00Z", end: "2026-11-01T00:00:00Z", subtree: measure(6, 600) },
  ];
  const { router } = renderAnalyzed({ timeline: { resolution: "month", bins, older: measure(2, 20), undated_count: 0 } }, { "o.q": "modified:<2026-10-15 modified:>=2020-01-01" });

  const columns = await screen.findByRole("group", { name: "Files by month of last modification" });
  const october = new URL(within(columns).getByRole("link", { name: /^Oct 2026/ }).getAttribute("href") ?? "", "http://test");
  // The bar's files are those the bound typed leaves; the lower bound it lies inside goes.
  expect(october.searchParams.get("o.q")).toBe("modified:<2026-10-15 modified:>=2026-10-01 modified:<2026-11-01");

  const older = new URL(screen.getByRole("link", { name: /^2 older files/ }).getAttribute("href") ?? "", "http://test");
  expect(older.searchParams.get("o.q")).toBe("modified:<2026-09-01 modified:>=2020-01-01");

  await userEvent.click(screen.getByRole("button", { name: "Resolution: Month · auto" }));
  await userEvent.click(await screen.findByRole("menuitemradio", { name: "Year" }));
  await waitFor(() => expect(router.state.location.href).toContain("o.res=year"));
});

it("leads with tags that split the files and folds the rest into one line", async () => {
  renderAnalyzed();

  await screen.findByRole("heading", { name: "kind" });
  const tags = screen.getByRole("region", { name: /^Tags by / });
  expect(within(tags).getByText(/Every file:/).textContent).toContain("project demo");
  expect(within(tags).queryByRole("heading", { name: "project" })).toBeNull();
});

/** linkQuery is the Overview's query a link opens. */
function linkQuery(link: HTMLElement) {
  return new URL(link.getAttribute("href") ?? "", "http://test").searchParams.get("o.q");
}

it("filters by a tag with a link that stays on the dashboard, in place of the key's own term", async () => {
  renderAnalyzed();

  const value = await screen.findByRole("link", { name: "dataset" });
  expect(value.getAttribute("href")).toContain("view=overview");
  expect(linkQuery(value)).toBe("kind:dataset");
  expect(linkQuery(screen.getByRole("link", { name: "10% of the size has no value" }))).toBe("-kind:*");

  cleanup();
  renderAnalyzed({}, { "o.q": "ext:bam -kind:* file_size:>0" });
  expect(linkQuery(await screen.findByRole("link", { name: "dataset" }))).toBe("ext:bam kind:dataset file_size:>0");
});

it("writes a type into the query in place of the field's own, and a size band beside the sizes typed", async () => {
  renderAnalyzed({}, { "o.q": "kind:dataset ext:tmp file_size:<1GiB" });

  expect(linkQuery(await screen.findByRole("link", { name: "No extension" }))).toBe("kind:dataset -ext:* file_size:<1GiB");
  expect(linkQuery(screen.getByRole("link", { name: "≥64 MiB" }))).toBe("kind:dataset ext:tmp file_size:<1GiB file_size:>=64MiB");
});

it("sends the bar's query to the server, its terms the bar's pills, and drops one with its ×", async () => {
  const query = "kind:dataset file_size:>=64MiB -ext:* modified:>=2026-10-01T00:00:00Z modified:<2026-11-01T00:00:00Z";
  const { fetcher, router } = renderAnalyzed({ unfiltered: measure(100, 10000) }, { "o.q": query, "o.res": "day", "o.name": "part-N.log" });

  await waitFor(() => expect(screen.getByTestId("scope-strip").textContent).toContain("(10%)"));
  const bar = screen.getByRole("region", { name: "Overview filters" });
  expect(within(bar).getByRole("searchbox", { name: "Filter files" })).toBeTruthy();
  expect(within(bar).getAllByTestId("query-pill").map((pill) => pill.title)).toEqual(query.split(" "));
  // The files by name are gone, and an address that still names one filters nothing.
  expect(bar.textContent).not.toContain("part-N.log");

  const [url] = analysisCalls(fetcher);
  expect(url.searchParams.get("query")).toBe("kind:dataset file_size:>=64MiB -ext:* modified:>=2026-10-01T00:00:00Z modified:<2026-11-01T00:00:00Z");
  expect(included(url)).toBe(pageParts.join(","));
  expect(url.searchParams.get("resolution")).toBe("day");
  expect(url.searchParams.get("path")).toBe("atlas/");
  // The plain read gives the unfiltered count before the filtered parts read.
  const reads = fetcher.mock.calls.map((call) => new URL(String(call[0]), "http://varve.test")).filter((read) => read.pathname.endsWith("/usage"));
  expect(reads.map((read) => read.search)).toEqual([
    "?path=atlas%2F",
    url.search,
  ]);

  await userEvent.click(within(bar).getByRole("button", { name: "Remove filter kind: dataset" }));
  await waitFor(() => expect(router.state.location.search).toMatchObject({ "o.q": query.slice("kind:dataset ".length), "o.res": "day" }));
});

it("keeps filters when drilling into a folder", async () => {
  renderAnalyzed({}, { "o.q": "kind:dataset" });

  expect((await within(await screen.findByRole("region", { name: "Folders" })).findByRole("link", { name: "2026/" })).getAttribute("href")).toContain("o.q=kind%3Adataset");
});

it("keeps the Bucket's selected inventory when filtering and clearing", async () => {
  const { router } = renderAnalyzed({}, { inventory: "inv_1", "o.q": "file_size:>=64MiB" });

  expect((await screen.findByRole("link", { name: "dataset" })).getAttribute("href")).toContain("inventory=inv_1");
  await userEvent.click(screen.getByRole("button", { name: "Clear the filter" }));
  await waitFor(() => expect(router.state.location.search).toEqual({ inventory: "inv_1", view: "overview" }));
});

it("says so when no file matches the filter, with a way to clear it, and offers no tag to add", async () => {
  const none = { ...tenFiles, subtree: measure(0, 0), children: [], direct: directFiles(measure(0, 0)) } satisfies PathUsage;
  renderAnalyzed({ tags: [] }, { "o.q": "file_size:0", "o.res": "day" }, none);

  const notice = await screen.findByText(/^No files here match the filter\./);
  expect(notice.textContent).toBe("No files here match the filter. Clear the filter");
  const clear = new URL(within(notice).getByRole("link", { name: "Clear the filter" }).getAttribute("href")!, "http://test");
  expect([clear.searchParams.has("o.q"), clear.searchParams.get("view")]).toEqual([false, "overview"]);
  expect(screen.queryByRole("region", { name: /^Tags by / })).toBeNull();
  expect(screen.queryByRole("button", { name: "Add a tag" })).toBeNull();
});

it("says no matching file has a tag, rather than offering one, under a filter", async () => {
  renderAnalyzed({ tags: [] }, { "o.q": "ext:tmp" });
  const tags = await screen.findByRole("region", { name: /^Tags by / });
  expect(within(tags).getByText("No file that matches the filter has a tag.")).toBeTruthy();
  expect(within(tags).queryByRole("button", { name: "Add a tag" })).toBeNull();
});

it("says filtered in the strip under a filter, with the filtered totals", async () => {
  // The filtered answer's totals differ from the ordinary read's 10 files and 1000 B.
  renderAnalyzed({ unfiltered: measure(100, 10000) }, { "o.q": "kind:dataset" }, { ...tenFiles, subtree: measure(4, 400) });
  expect((await totalsCells()).slice(0, 2)).toEqual(["400 Bsize · filtered", "4files · typical 100 B"]);

  cleanup();
  renderAnalyzed({ unfiltered: measure(100, 10000) });
  await waitFor(async () => expect((await totalsCells())[1]).toBe("10files · typical 100 B"));
  expect((await totalsCells())[0]).toBe("1000 Bsize");
});

const machinePage = { address: "/s/devbox", kind: "filesystem", machine: devbox.id, resource: devrootResource } as const;
const machineOverviewURL = `/api/v1/machines/${devbox.id}/usage`;
const rootOverviewURL = `/api/v1/storage/${devroot.id}/usage`;
const machineOverview = {
  ...workUsage,
  machine_id: devbox.id,
  path: "/",
  subtree: measure(10, 1000),
  children: [usageChild("/data", "directory", measure(10, 1000))],
  inputs: [
    { storage_id: devroot.id, inventory_id: workUsage.inventory_id, path: "/", observed_at: workUsage.observed_at },
    { storage_id: data.id, inventory_id: workUsage.inventory_id, path: "/data", observed_at: workUsage.observed_at },
  ],
  observed_from: { storage_id: devroot.id, inventory_id: workUsage.inventory_id },
  uncounted_filesystems: [],
};

it("says the machine's size and files in the strip under a refused query, as the storage's page does", async () => {
  renderOverview({
    [machineOverviewURL]: (url: URL) => url.searchParams.has("query")
      ? new Failure(400, "INVALID_REQUEST", "query: an attribute is set on a registered path; a file has none", { field: "query", start: 0, end: 5 })
      : { ...machineOverview, ...panelsOf() },
  }, { ...machinePage, search: { view: "overview", "o.q": "@cpu:>1" } });

  expect((await screen.findByRole("alert")).textContent).toMatch(/^An attribute is set on a registered path; a file has none/);
  await waitFor(() => expect(screen.getByTestId("scope-strip").textContent).toMatch(/ in 10 files · inventory of /));
  expect(screen.getByText(/^This filter can't be applied to files/)).toBeTruthy();
});

it.each([2, 0, undefined])("uses the machine boundary count %s for the other-disks note", async (count) => {
  renderOverview({
    [machineOverviewURL]: { ...machineOverview, nested_mount_count: count, ...panelsOf() },
  }, machinePage);

  await screen.findByRole("region", { name: "Totals" });
  expect(screen.queryAllByText(/^\d+ folders? here .*not counted$/).map((note) => note.textContent))
    .toEqual(count === 2 ? ["2 folders here are on other disks and are not counted"] : []);
});

it("draws machine panels and totals from the same analysis and links inspected folders to their volume", async () => {
  const folder = { path: "/data/quiet", raw_key: null, display_name: "quiet", subtree: measure(10, 500), last_modified_at: null };
  const { fetcher } = renderOverview({
    [machineOverviewURL]: {
      ...machineOverview,
      children: [usageChild("/data", "directory", measure(10, 1000, 4096))],
      ...panelsOf({
        panel_path: "/data",
        hints: { "/data": "dataset" },
        largest_files: [{ path: "/data/big.bin", raw_key: null, display_name: "big.bin", size_bytes: 800, last_modified_at: null }],
        inspection: { no_description: [folder], no_recent_writes: [folder], many_small_files: [folder], capped: false },
      }),
    },
  }, machinePage);

  expect(await screen.findByRole("region", { name: "Last modified" })).toBeTruthy();
  expect(screen.getByRole("region", { name: "File size" })).toBeTruthy();
  expect(screen.getByRole("link", { name: "No extension" })).toBeTruthy();
  const folders = within(screen.getByRole("region", { name: "Folders" }));
  const dataRow = folders.getByRole("link", { name: "data" }).closest("tr")!;
  expect(within(dataRow).getByText("dataset")).toBeTruthy();
  expect(dataRow.querySelector(".overview-number")?.textContent).toBe("4.0 KiB");
  expect(dataRow.getAttribute("title")).toBe("On disk: 4.0 KiB · Apparent size: 1000 B · 10 files");
  expect(dataRow.querySelector(".overview-mobile-facts")?.textContent).toMatch(/^Apparent size: 1000 B · 10 files/);
  expect(dataRow.querySelector("details")).toBeNull();
  const look = within(screen.getByRole("region", { name: "Worth a look" }));
  expect(look.getByText("data/big.bin")).toBeTruthy();

  const requests = () => fetcher.mock.calls.map(([url]) => String(url));
  const entryReads = requests().filter((url) => url.includes("/entries"));
  for (const tab of ["No recent writes", "Many small files"]) {
    await userEvent.click(look.getByRole("button", { name: tab }));
    expect(look.getByRole("link", { name: "quiet" }).getAttribute("href")).toBe("/s/bulk/quiet?view=overview");
  }
  // In the record's folders open Files.
  expect(within(screen.getByRole("region", { name: "Under a description" })).getByRole("link", { name: "quiet" }).getAttribute("href")).toBe("/s/bulk/quiet?view=inside");
  expect(requests().filter((url) => url.includes("/entries"))).toEqual(entryReads);
  expect(requests().filter((url) => url.includes("/usage"))).toEqual([machineOverviewURL, `${machineOverviewURL}?${parts}`]);
});

it("keeps a failed filtered machine read on the machine even when the root volume can answer", async () => {
  const root = { ...workUsage, storage_id: devroot.id };
  const { fetcher } = renderOverview({
    [machineOverviewURL]: new Failure(501, "NOT_IMPLEMENTED"),
    [rootOverviewURL]: analysisOf(root, panelsOf()),
  }, { ...machinePage, search: { view: "overview", "o.q": "-ext:*" } });

  expect(await screen.findByTitle("NOT_IMPLEMENTED")).toBeTruthy();
  expect(screen.queryByRole("region", { name: "Totals" })).toBeNull();
  expect(fetcher.mock.calls.map(([url]) => String(url))).toEqual([`${machineOverviewURL}?query=-ext%3A*`, `${machineOverviewURL}?${parts}&query=-ext%3A*`]);
});

it("says about for both machine estimates, preserving zero and leaving null empty", async () => {
  for (const estimate of [100, 0, null]) {
    const overview = { ...machineOverview, subtree: measure(10, estimate === 0 ? 0 : 1000) };
    renderOverview({
      [machineOverviewURL]: { ...overview, ...panelsOf({ median_bytes: estimate, largest_one_percent_size_bytes: estimate }) },
    }, machinePage);

    await screen.findByRole("region", { name: "File size" });
    const takeaways = [...document.querySelectorAll(".overview-takeaway")].map((node) => node.textContent);
    expect(takeaways.filter((text) => /Typical file|largest 1%/.test(text ?? ""))).toEqual(estimate === null ? [] : [
      `Typical file about ${estimate} B apparent size`,
      ...(estimate > 0 ? [`The largest 1% of files hold about ${estimate / 10}% of the apparent size.`] : []),
    ]);
    expect(screen.queryByText(/^files · typical about /)?.textContent ?? null).toBe(estimate === null ? null : `files · typical about ${estimate} B apparent size`);
    cleanup();
  }
});

it("keeps a filtered Overview on a machine's page, and clears its filters there", async () => {
  const { fetcher, router } = renderOverview({
    [machineOverviewURL]: { ...machineOverview, subtree: measure(4, 400, 16384), ...panelsOf() },
  }, { ...machinePage, search: { view: "overview", "o.q": "stage:active team:ml", "o.res": "day" } });

  // A machine's files are a Filesystem's: the filtered size is their space on disk, their apparent size its hover.
  expect((await totalsCells())[0]).toBe("16.0 KiBon disk · filtered");
  expect(screen.getByRole("region", { name: "Totals" }).querySelector(".overview-total")?.getAttribute("title")).toBe("On disk: 16.0 KiB · Apparent size: 400 B");
  expect(analysisCalls(fetcher).map((url) => url.search)).toEqual([`?${parts}&query=stage%3Aactive+team%3Aml&resolution=day`]);
  expect((await screen.findByRole("link", { name: "dataset" })).getAttribute("href")).toBe("/s/devbox?view=overview&o.q=stage%3Aactive+team%3Aml+kind%3Adataset&o.res=day");
  await userEvent.click(screen.getByRole("button", { name: "Clear the filter" }));
  await waitFor(() => expect(router.state.location.href).toBe("/s/devbox?view=overview&o.res=day"));
});

it("puts Folders, with no age bars, legend or measure switch, beside Tags, then Last modified, led by its 30-day figure, File size and the types panel, without a click", async () => {
  renderAnalyzed({ ages: [band("0-7 days", 3, 300), band("7-30 days", 1, 100), band("30-90 days", 6, 600)] });

  const folders = await screen.findByRole("region", { name: "Folders" });
  await screen.findByRole("region", { name: "Last modified" });
  expect(folders.querySelector(".overview-panel-head")!.textContent).toBe("Folders");
  expect(within(folders).queryByRole("columnheader", { name: "Age" })).toBeNull();
  expect(within(folders).queryByRole("img", { name: /Bytes by age/ })).toBeNull();
  expect(within(folders).queryByRole("group", { name: "Measure" })).toBeNull();
  const panels = [folders, ...[1, 2, 3, 4, 5].map((step) => [...Array(step)].reduce((element: Element) => element.nextElementSibling!, folders))];
  expect(panels.map((panel) => [panel.getAttribute("aria-label"), panel.getAttribute("data-span")])).toEqual([
    ["Folders", "8"],
    ["Tags by size", null],
    ["Last modified", null],
    ["File size", null],
    ["What the files are", null],
    ["In the record", "12"],
  ]);
  expect(panels[2].querySelector(".overview-panel-head")!.nextElementSibling!.textContent).toBe("400 B (40%) last modified in the past 30 days");
  expect(within(panels[3] as HTMLElement).getByText("Typical file ≈100 B")).toBeTruthy();
  const sizes = within(panels[3] as HTMLElement).getByRole("link", { name: "≥64 MiB" });
  expect(linkQuery(sizes)).toBe("file_size:>=64MiB");
  const what = panels[4] as HTMLElement;
  expect(within(what).getAllByRole("button").map((tab) => [tab.textContent, tab.getAttribute("aria-pressed")])).toEqual([["Types", "true"]]);
  const noExtension = within(what).getByRole("link", { name: "No extension" });
  expect(linkQuery(noExtension)).toBe("-ext:*");
  expect(within(what).getByText("By file extension, not verified formats.")).toBeTruthy();
  // The panel's strip of tabs stays on one line; jsdom lays nothing out, so its rules are read.
  expect(within(what).getByRole("group", { name: "What the files are" }).getAttribute("data-one-line")).toBe("true");
  const { readFileSync } = await vi.importActual<{ readFileSync(path: URL, encoding: "utf8"): string }>("node:fs");
  const { URL: NodeURL } = await vi.importActual<{ URL: typeof URL }>("node:url");
  const stylesheet = readFileSync(new NodeURL("../design.css", import.meta.url), "utf8");
  expect(stylesheet).toContain(".overview-tabs[data-one-line] { flex-wrap: nowrap; min-width: 0; max-width: 100%; overflow-x: auto; }");
  expect(screen.queryByRole("button", { name: "File sizes" })).toBeNull();

  cleanup();
  renderAnalyzed({ ages: [band("0-7 days", 0, 0), band("7-30 days", 0, 0), band("30-90 days", 10, 1000)] });
  expect((await screen.findByRole("region", { name: "Last modified" })).querySelector(".overview-panel-head")!.nextElementSibling!.textContent).toBe("Nothing modified in the past 30 days");
  expect(screen.queryByText(/0 B \(0%\)/)).toBeNull();

  cleanup();
  const none = { ...tenFiles, subtree: measure(0, 0), children: [], direct: directFiles(measure(0, 0)) } satisfies PathUsage;
  renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: analysisOf(none, panelsOf()),
  }, { relativePath: "atlas/" });
  await screen.findByText("No files here.");
  expect(screen.queryByText(/in the past 30 days/)).toBeNull();
});

it("marks capped file types", async () => {
  renderAnalyzed({ types: { top: [band("x", 10, 1000)], other: measure(0, 0), distinct: 1, capped: true } });

  expect(within(await screen.findByRole("region", { name: "What the files are" })).getByText(/Too many to track them all/)).toBeTruthy();
});

it("measures a Filesystem's totals, filter share, file tags and described size by their space on disk, both sides of each share", async () => {
  // On disk and the length differ in every figure here, so a share of lengths would read 90% or 100%.
  const filtered = { ...workUsage, subtree: measure(10, 1000, 4000), children: [] } satisfies PathUsage;
  const onDisk = (files: number, bytes: number, allocated: number) => ({ subtree: measure(files, bytes, allocated), estimated_storage_cost: null });
  renderOverview({
    [`/api/v1/storage/${work.id}/usage`]: analysisOf(filtered, panelsOf({
      panel_path: "",
      unfiltered: measure(10, 1000, 8000),
      described: measure(9, 900, 2000),
      tags: [{ key: "kind", distinct: 1, values: [{ value: "dataset", ...onDisk(9, 900, 3000) }], other: onDisk(0, 0, 0), none: onDisk(1, 100, 1000) }],
    })),
  }, { kind: "filesystem", resource: workResource, search: { "o.q": "kind:dataset" } });

  const totals = await screen.findByRole("region", { name: "Totals" });
  expect(totals.querySelector(".overview-total")?.textContent).toBe("3.9 KiBon disk · filtered");
  expect(totals.querySelector(".overview-total")?.getAttribute("title")).toBe("On disk: 3.9 KiB · Apparent size: 1000 B");
  expect(screen.getByTestId("scope-strip").textContent).toContain("(50%)");

  const tag = await screen.findByRole("region", { name: "Tag kind" });
  const dataset = within(tag).getByText("dataset").closest("li")!;
  expect([...dataset.querySelectorAll(".overview-number")].map((cell) => cell.textContent)).toEqual(["75%", "2.9 KiB"]);
  expect(within(tag).getByRole("link", { name: /no value$/ }).textContent).toBe("25% of the space on disk has no value");

  expect(within(screen.getByRole("region", { name: "Under a description" })).getByText("2.0 KiB (50%) under a description")).toBeTruthy();
});

it("says in Worth a look how much the largest 1% of files hold, and in the record how much sits under a description", async () => {
  renderAnalyzed();

  const look = await screen.findByRole("region", { name: "Worth a look" });
  expect(await within(look).findByText("The largest 1% of files hold about 80% of the size.")).toBeTruthy();
  expect(within(look).getByText("atlas/2026/big.bin").closest("tr")!.textContent).toContain("800 B");
  expect(within(screen.getByRole("region", { name: "Under a description" })).getByText("900 B (90%) under a description")).toBeTruthy();

  cleanup();
  renderAnalyzed({ described: measure(0, 0) });
  expect(await screen.findByText("0 B under a description")).toBeTruthy();

  // Where all of it is under a description, as at a root described as a whole, no folder list follows.
  cleanup();
  renderAnalyzed({ described: measure(10, 1000), inspection: { no_description: [], no_recent_writes: [], many_small_files: [], capped: false } });
  const described = await screen.findByRole("region", { name: "Under a description" });
  expect(within(described).getByText("All 1000 B here is under a description")).toBeTruthy();
  expect(within(described).queryByRole("table")).toBeNull();
  expect(within(described).queryByText(/None of the folders/)).toBeNull();
});

it("lists the analysis's folders with no recent write under a filter, not those of every file", async () => {
  const quiet = { path: "atlas/drafts/", raw_key: null, display_name: "drafts/", subtree: measure(3, 300), last_modified_at: null };
  renderAnalyzed({ inspection: { no_description: [], no_recent_writes: [quiet], many_small_files: [], capped: false } }, { "o.q": "file_size:>=64MiB" });

  const look = await screen.findByRole("region", { name: "Worth a look" });
  await userEvent.click(within(look).getByRole("button", { name: "No recent writes" }));
  const row = within(look).getByRole("link", { name: "drafts/" }).closest("tr")!;
  expect(within(row).getAllByRole("cell").map((cell) => cell.textContent)).toEqual(["drafts/", "300 B", "3", "—"]);
  expect(within(row).getByRole("link", { name: "drafts/" }).getAttribute("href")).toContain("o.q=file_size%3A%3E%3D64MiB");
});

it("shows the server's refusal of the query in the bar, with its fault marked, and no figure as if it applied", async () => {
  const { fetcher } = renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: (url: URL) => url.searchParams.has("query")
      ? new Failure(400, "INVALID_REQUEST", "query: an attribute is set on a registered path; a file has none (at character 9)", { field: "query", start: 8, end: 12 })
      : tenFiles,
  }, { address: "/s/archive/atlas/", relativePath: "atlas/", search: { view: "overview", "o.q": "ext:bam @cpu:>1" } });

  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toBe("An attribute is set on a registered path; a file has none · Filter registered paths by it");
  const moved = new URL(within(alert).getByRole("link", { name: "Filter registered paths by it" }).getAttribute("href")!, "http://test");
  expect(Object.fromEntries(moved.searchParams)).toEqual({ view: "paths", q: "@cpu:>1", "o.q": "ext:bam" });
  const field = screen.getByRole("searchbox", { name: "Filter files" }) as HTMLInputElement;
  expect(field.value).toBe("ext:bam @cpu:>1");
  expect(field.getAttribute("aria-invalid")).toBe("true");
  expect(document.querySelector(".q-fault")?.textContent).toBe("@cpu");
  expect(screen.queryByRole("region", { name: "Totals" })).toBeNull();
  // The strip says what is here with no filter.
  await waitFor(() => expect(screen.getByTestId("scope-strip").textContent).toMatch(/ in 10 files · inventory of /));
  expect(screen.getByRole("link", { name: "Clear the filter" }).getAttribute("href")).toBe("/s/archive/atlas/?view=overview");
  expect(screen.getByText(/^This filter can't be applied to files, so nothing is shown\./)).toBeTruthy();
  // The filtered read is not asked again by the fallback that stands in for a failed parts read.
  expect(analysisCalls(fetcher)).toHaveLength(1);
});

it("asks nothing for a query the bar cannot split, and says why there", async () => {
  const { fetcher } = renderAnalyzed({}, { "o.q": "env:\"prod" });

  expect((await screen.findByRole("alert")).textContent).toBe("A quote is not closed");
  expect(analysisCalls(fetcher)).toEqual([]);
  expect(fetcher.mock.calls.map(([url]) => String(url)).filter((url) => url.includes("query="))).toEqual([]);
});

it("shows neither Totals nor Folders when the filtered read fails, only its error under the bar", async () => {
  renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: new Failure(500, "INTERNAL", "the analysis failed"),
  }, { address: "/s/archive/atlas/", relativePath: "atlas/", search: { "o.q": "file_size:>=64MiB" } });

  expect(await screen.findByText("the analysis failed")).toBeTruthy();
  expect(screen.getByRole("searchbox", { name: "Filter files" })).toBeTruthy();
  expect(screen.queryByRole("region", { name: "Totals" })).toBeNull();
  expect(screen.queryByRole("region", { name: "Folders" })).toBeNull();
});

it("names a folder's last write as of all its files under a filter, since it comes from the unfiltered entries", async () => {
  const entries = { [`/api/v1/storage/${archive.id}/entries`]: entryPage(tenFiles, [folder("atlas/2026/", "prefix", 310, 8246337208, "2026-11-20T00:00:00Z")]) };
  renderAnalyzed({}, {}, tenFiles, { more: entries });
  const plain = await screen.findByRole("region", { name: "Folders" });
  expect(within(plain).getByRole("columnheader", { name: "Modified" })).toBeTruthy();
  await waitFor(() => expect(within(plain).getByText(/· last write \d/)).toBeTruthy());

  cleanup();
  renderAnalyzed({}, { "o.q": "modified:>=2026-10-01T00:00:00Z modified:<2026-11-01T00:00:00Z" }, tenFiles, { more: entries });
  const filtered = await screen.findByRole("region", { name: "Folders" });
  expect(within(filtered).getByRole("columnheader", { name: "Modified, all files" })).toBeTruthy();
  await waitFor(() => expect(within(filtered).getByText(/· last write of all files \d/)).toBeTruthy());
});

it("offers no folder lists of every file under a filter the analysis gives no inspection for", async () => {
  renderAnalyzed({ inspection: undefined }, { "o.q": "file_size:>=64MiB" });

  const look = await screen.findByRole("region", { name: "Worth a look" });
  expect(within(look).getAllByRole("button").map((tab) => tab.textContent)).toEqual(["Largest files"]);

  cleanup();
  renderAnalyzed({ inspection: undefined });
  const plain = await screen.findByRole("region", { name: "Worth a look" });
  await within(plain).findByRole("button", { name: "Largest files" });
  expect(within(plain).getAllByRole("button").map((tab) => tab.textContent)).toEqual(["Largest files", "No recent writes", "Many small files"]);
});

it("says an empty inspection list covers the folders it looked at, not every folder or file here", async () => {
  renderAnalyzed({ described: measure(0, 0) }, { "o.q": "file_size:>=64MiB" });

  const look = await screen.findByRole("region", { name: "Worth a look" });
  expect(within(screen.getByRole("region", { name: "Under a description" })).getByText("None of the folders looked at holds a file with no description.")).toBeTruthy();
  await userEvent.click(within(look).getByRole("button", { name: "No recent writes" }));
  expect(within(look).getByText("None of the folders looked at has gone 30 days without a write, leaving out any that hold a file with no date.")).toBeTruthy();
  expect(within(look).queryByText(/^Every (folder|file) here/)).toBeNull();
  await userEvent.click(within(look).getByRole("button", { name: "Many small files" }));
  expect(within(look).getByText("None of the folders looked at has 100 or more files averaging under 64 KiB.")).toBeTruthy();
  expect(within(look).queryByText(/^Every (folder|file) here/)).toBeNull();
});

it("says the Files ranking of a key's values is among the five largest by size when the key has more", async () => {
  // Five values of one 10 B file each lead by size; the sixth, of two 1 B files, is in Other.
  const tags = [{
    key: "run",
    distinct: 6,
    values: ["a", "b", "c", "d", "e"].map((value) => ({ value, ...amountOf(1, 10) })),
    other: amountOf(2, 2),
    none: amountOf(0, 0),
  }];
  for (const [measure, note] of [["bytes", "3 more values"], ["files", "3 more values, ordered among the 5 largest by size"]]) {
    renderAnalyzed({ tags }, { measure });
    const run = await screen.findByRole("region", { name: "Tag run" });
    expect(run.querySelector(".overview-note")?.textContent).toBe(note);
    cleanup();
  }
});

it("gives a tag value with no price a dash for its share under Cost, not 0%", async () => {
  const priced = { ...tenFiles, pricing, estimated_storage_cost: usd("2.000000", { unpriced_objects: 1, unpriced_bytes: 100 }) } satisfies PathUsage;
  const tags = [{
    key: "kind",
    distinct: 2,
    values: [{ value: "dataset", subtree: measure(9, 900), estimated_storage_cost: usd("2.000000") }, { value: "scratch", ...amountOf(1, 100) }],
    other: amountOf(0, 0),
    none: amountOf(0, 0),
  }];
  renderOverview({
    [`/api/v1/storage/${archive.id}/usage`]: analysisOf(priced, panelsOf({ tags })),
  }, { address: "/s/archive/atlas/", relativePath: "atlas/", search: { measure: "cost" } });

  const kind = await screen.findByRole("region", { name: "Tag kind" });
  expect(within(kind).getAllByRole("listitem").map((item) => item.textContent)).toEqual(["dataset100%$2$2.00", "scratch——"]);
});

it("keeps What the files are's heading, with its tabs beside it", async () => {
  renderAnalyzed();

  const what = await screen.findByRole("region", { name: "What the files are" });
  const heading = within(what).getByRole("heading", { name: "What the files are" });
  expect(heading.nextElementSibling).toBe(within(what).getByRole("group", { name: "What the files are" }));
});

it("with no tagged file offers the tag editor of the page's Registered card, returning focus on cancel, else Registered paths", async () => {
  // A key whose files all lack a value carries no tag, whatever its rounded share.
  const untagged = [{ key: "kind", values: [], other: amountOf(0, 0), none: amountOf(10, 1000), distinct: 0 }];
  const header = (canEdit: boolean) => <TagsPart canEdit={canEdit} offersAdd path="atlas/" storage={{ id: archive.id, kind: "bucket", name: "archive", href: (path) => `/s/archive/${path}` }} tags={{}} />;
  for (const tags of [[], untagged]) {
    cleanup();
    renderAnalyzed({ tags }, {}, tenFiles, { header: header(true) });
    const empty = (await screen.findByText("No tags on files here yet.")).closest("section")!;
    expect(empty.id).toBe("overview-tags");
    await userEvent.click(within(empty).getByRole("button", { name: "Add a tag" }));
    // The header's own editor opens, with focus in it.
    expect(document.activeElement).toBe(screen.getByRole("textbox", { name: "Key" }));
    expect(empty.contains(document.activeElement)).toBe(false);
    // Cancel returns focus to the control that opened it, here or in the header.
    await userEvent.click(screen.getByRole("button", { name: "Cancel tag edit" }));
    expect(document.activeElement).toBe(within(empty).getByRole("button", { name: "Add a tag" }));
    await userEvent.click(screen.getByRole("button", { name: "+ Add tag" }));
    await userEvent.click(screen.getByRole("button", { name: "Cancel tag edit" }));
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "+ Add tag" }));
  }

  // Where the header has no tag action, or there is no header, the call is Registered paths.
  for (const shown of [header(false), undefined]) {
    cleanup();
    renderAnalyzed({ tags: [] }, { inventory: "inv_1" }, tenFiles, { header: shown });
    const empty = (await screen.findByText("No tags on files here yet.")).closest("section")!;
    expect(within(empty).queryByRole("button")).toBeNull();
    expect(within(empty).getByRole("link", { name: "Tag a registered path" }).getAttribute("href")).toBe("/s/archive/atlas/?view=paths&inventory=inv_1");
  }
});

it("shows a dash for a null overview count instead of zero files", async () => {
  const overview = {
    ...workUsage,
    coverage: "truncated",
    subtree: { file_count: null, size_bytes: null, allocated_bytes: null },
    children: [],
  };
  renderOverview({ [`/api/v1/storage/${work.id}/usage`]: overview }, { kind: "filesystem", resource: workResource });

  const totals = within(await screen.findByRole("region", { name: "Totals" }));
  // Neither the space on disk nor the count is known: each is a dash, never 0.
  expect(totals.getAllByText("—")).toHaveLength(2);
  expect(totals.queryByText(/0 files/)).toBeNull();
});

it("keeps Own on disk and With children as separate single-figure cells", async () => {
  const own = measure(2, 10_100_000, 3_260_416);
  const subtree = measure(3, 20_200_000, 6_520_832);
  const overview = {
    ...workUsage,
    subtree,
    registered: [{ path: "data", description: null, own, subtree }],
  } satisfies PathUsage;
  renderOverview({ [`/api/v1/storage/${work.id}/usage`]: overview }, { kind: "filesystem", resource: { id: work.id, slug: "work" } });

  const panel = await screen.findByRole("region", { name: "Own size of registered paths" });
  expect(within(panel).getByRole("columnheader", { name: "Own on disk" })).toBeTruthy();
  expect(within(panel).getByRole("columnheader", { name: "With children" })).toBeTruthy();
  const cells = within(within(panel).getByRole("row", { name: /data/ })).getAllByRole("cell");
  expect(cells[2].textContent).toBe("3.1 MiB");
  expect(cells[2].title).toBe("On disk: 3.1 MiB · Apparent size: 9.6 MiB · 2 files");
  expect(cells[4].textContent).toBe("6.2 MiB");
  expect(cells[4].title).toMatch(/^On disk: 6\.2 MiB · Apparent size: 19\.3 MiB · /);
  expect(cells[0].querySelector("details")).toBeNull();
  expect(cells[0].querySelector(".overview-mobile-facts")?.textContent).toBe("Apparent size: 9.6 MiB own · 19.3 MiB with children");
});

it("shows a Filesystem's largest files by their space on disk, with the apparent size in hover", async () => {
  renderOverview({
    [`/api/v1/storage/${work.id}/usage`]: analysisOf(workUsage, panelsOf({
      panel_path: "",
      largest_files: [{ path: "vm/disk.img", raw_key: null, display_name: "disk.img", size_bytes: 300 * 1024 ** 2, allocated_bytes: 12 * 1024 ** 2, last_modified_at: null }],
    })),
  }, { kind: "filesystem", resource: workResource, address: "/s/work" });

  const panel = await screen.findByRole("region", { name: "Worth a look" });
  await waitFor(() => expect(rows("Worth a look").map((row) => row.slice(0, 2))).toEqual([["vm/disk.img", "12.0 MiB"]]));
  expect(panel.querySelector("tbody tr")?.querySelectorAll("td")[1].getAttribute("title")).toBe("On disk: 12.0 MiB · Apparent size: 300.0 MiB");
});

it.each([undefined, 1])("uses allocation and coverage in Filesystem inspection rows and preserves file length in hover (%s)", async (unread) => {
  const overview: PathUsage = { ...workUsage, coverage: "truncated", unread_entries: 1, unread_entries_only: unread };
  const quiet = (path: string, bytes: number, allocated: number | null) => ({
    path, raw_key: null, display_name: path, subtree: measure(3, bytes, allocated), last_modified_at: null,
  });
  renderOverview({
    [`/api/v1/storage/${work.id}/usage`]: analysisOf(overview, panelsOf({
      panel_path: "",
      inspection: { no_description: [], no_recent_writes: [
        quiet("unknown", 32768, null), quiet("small", 16384, 4096), quiet("large", 1024, 8192),
      ], many_small_files: [], capped: false },
    })),
  }, { kind: "filesystem", resource: workResource, address: "/s/work", search: { "o.q": "file_size:>=64MiB" } });

  const panel = await screen.findByRole("region", { name: "Worth a look" });
  expect.soft(rows("Worth a look").map((row) => row.slice(0, 2))).toEqual([["atlas/2026/big.bin", "—"]]);
  expect.soft(panel.querySelector("tbody tr")?.querySelectorAll("td")[1].getAttribute("title")).toBe("On disk: unavailable · Apparent size: 800 B");
  await userEvent.click(within(panel).getByRole("button", { name: "No recent writes" }));
  const mark = unread ? "" : "≥";
  expect.soft(rows("Worth a look").map((row) => row.slice(0, 3))).toEqual([
    ["large", `${mark}8.0 KiB`, `${mark}3`], ["small", `${mark}4.0 KiB`, `${mark}3`], ["unknown", "—", `${mark}3`],
  ]);
  const hovers = [...panel.querySelectorAll("tbody tr")].map((row) => row.querySelectorAll("td")[1].getAttribute("title"));
  expect(hovers).toEqual([
    `On disk: ${mark}8.0 KiB · Apparent size: ${mark}1.0 KiB`,
    `On disk: ${mark}4.0 KiB · Apparent size: ${mark}16.0 KiB`,
    `On disk: unavailable · Apparent size: ${mark}32.0 KiB`,
  ]);
});

it("lists a Filesystem's inspected folders by their length, under an Apparent size heading, where none carries space on disk", async () => {
  const folder = (path: string, bytes: number, allocated: number | null) => ({
    path, raw_key: null, display_name: path, subtree: measure(3, bytes, allocated), last_modified_at: null,
  });
  const inspection = (allocated: (n: number) => number | null) => ({ no_description: [], no_recent_writes: [
    folder("short", 1024, allocated(8192)), folder("long", 16384, allocated(4096)),
  ], many_small_files: [], capped: false });
  const quiet = async () => {
    const panel = await screen.findByRole("region", { name: "Worth a look" });
    await userEvent.click(within(panel).getByRole("button", { name: "No recent writes" }));
    return { header: within(panel).getAllByRole("columnheader")[1].textContent, rows: rows("Worth a look").map((row) => row.slice(0, 2)) };
  };
  const render = (allocated: (n: number) => number | null) => renderOverview({
    [`/api/v1/storage/${work.id}/usage`]: analysisOf(workUsage, panelsOf({ panel_path: "", inspection: inspection(allocated) })),
  }, { kind: "filesystem", resource: workResource, address: "/s/work", search: { "o.q": "file_size:>=64MiB" } });

  render((n) => n);
  expect(await quiet()).toEqual({ header: "On disk", rows: [["short", "8.0 KiB"], ["long", "4.0 KiB"]] });

  cleanup();
  render(() => null);
  expect(await quiet()).toEqual({ header: "Apparent size", rows: [["long", "16.0 KiB"], ["short", "1.0 KiB"]] });
});

it("ranks Filesystem tag groups by allocation and bounds each group by its own coverage", async () => {
  renderOverview({
    [`/api/v1/storage/${work.id}/usage`]: workUsage,
    "/api/v1/tag-keys": tagKeys,
    "/api/v1/paths/query": { ...tagGroups, groups: {
      ...tagGroups.groups,
      project: { ...tagGroups.groups.project, values: [
        groupValue("unknown", 32768), groupValue("small", 16384, { allocated_bytes: 4096 }),
        groupValue("large", 1024, { allocated_bytes: 8192, truncated_count: 1 }),
      ] },
    } },
  }, { kind: "filesystem", resource: workResource, address: "/s/work" });

  const project = await screen.findByRole("region", { name: "Tag project" });
  expect(within(project).getAllByRole("listitem").map((item) => item.textContent)).toEqual([
    "large≥8.0 KiB", "small4.0 KiB", "unknown—",
  ]);
});

it("uses logical size_bytes instead of allocated_bytes for remote filesystems", async () => {
  const remoteResource = { ...workResource, canCreateInventory: false, inventorySource: "import_only" as const, machine: null, mountedAt: undefined, protocol: "external", sizeBasis: "logical" as const };
  const remoteUsage = {
    ...workUsage,
    subtree: measure(4, 35 * 1024, null),
    direct: { ...measure(1, 10 * 1024, null), estimated_storage_cost: null },
    children: [
      { ...workUsage.children[0], path: "a", display_name: "a", subtree: measure(2, 20 * 1024, null) },
      { ...workUsage.children[0], path: "implicit", display_name: "implicit", subtree: measure(1, 5 * 1024, null) },
    ],
    registered: [],
    unregistered: measure(4, 35 * 1024, null),
  } satisfies PathUsage;

  renderOverview({
    [`/api/v1/storage/${work.id}/usage`]: remoteUsage,
  }, { kind: "filesystem", resource: remoteResource, address: "/s/work" });

  const totals = await screen.findByRole("region", { name: "Totals" });
  expect(totals.textContent).toContain("35.0 KiB");
  expect(totals.textContent).not.toContain("on disk");
  const folderRows = rows("Folders");
  expect(folderRows[0]).toEqual(["a", "", "20.0 KiB", "57%", "—"]);
  expect(folderRows[1]).toEqual(["implicit", "", "5.0 KiB", "14%", "—"]);
});
