import { cleanup, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Entry } from "../api/v1/contents";
import type { PathUsage } from "../api/v1/usage";
import { daysAgo, entryPage, folder, renderOverviewPage } from "../test/overview-page";
import { pageParts } from "./analysis";
import { foldFolders } from "./folders";
import { archive, work } from "../test/v1";
import { atlasUsage, directFiles, measure, usageChild, unpricedCost, workUsage } from "../test/v1-usage";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const bucket = { id: archive.id, slug: "archive" };
const filesystem = { id: work.id, slug: "work" };

/** folderRows are the Folders table's rows, each its cells' text, the name cell's first line alone. */
function folderRows() {
  const table = within(screen.getByRole("region", { name: "Folders" })).getByRole("table");
  return within(table).getAllByRole("row").slice(1).map((row) => within(row).getAllByRole("cell").map((cell) => cell.querySelector(".overview-name-line")?.textContent ?? (() => {
    const copy = cell.cloneNode(true) as HTMLElement;
    copy.querySelectorAll(".overview-mobile-facts details").forEach((detail) => detail.remove());
    return copy.textContent;
  })()));
}

/** answers answers each Overview and each level's entries by the path the request names. */
function answers(overviews: Record<string, PathUsage>, levels: Record<string, Entry[]> = {}) {
  return (url: URL) => {
    const path = url.searchParams.get("path") ?? "";
    if (url.pathname.endsWith("/usage")) return overviews[path];
    if (url.pathname.endsWith("/entries") && levels[path]) return entryPage(Object.values(overviews)[0], levels[path]);
    return undefined;
  };
}

it("folds the folders past the tenth by size into + N smaller folders, their figures added up, before the files directly here", async () => {
  const children = Array.from({ length: 12 }, (_, index) => usageChild(`atlas/f${String(index).padStart(2, "0")}/`, "prefix", measure(index + 1, (12 - index) * 1000)));
  renderOverviewPage(answers({ "atlas/": { ...atlasUsage, children } }), { relativePath: "atlas/", resource: bucket });

  await screen.findByRole("region", { name: "Totals" });
  const rows = folderRows();
  expect(rows).toHaveLength(12);
  expect(rows[9][0]).toBe("f09/");
  expect(rows[10]).toEqual(["+ 2 smaller folders23 files · <1% share", "", "2.9 KiB", "<1%", ""]);
  expect(rows[11][0]).toMatch(/^Files directly here/);
  // A Bucket's folders share no object, so the hard-link note is a Filesystem's alone.
  expect(screen.queryByText(/the same file more than once/)).toBeNull();
});

it("ranks the folders by files under the files measure before folding, and notes hard links on a Filesystem", async () => {
  const children = Array.from({ length: 11 }, (_, index) => usageChild(`d${String(index).padStart(2, "0")}`, "directory", measure(index + 1, (11 - index) * 1000)));
  renderOverviewPage(answers({ "": { ...workUsage, children } }), { kind: "filesystem", resource: filesystem, search: { measure: "files" } });

  await screen.findByRole("region", { name: "Totals" });
  const rows = folderRows();
  expect(rows[0][0]).toBe("d10");
  expect(rows[10][0]).toMatch(/^Other, 1 folders/);
  expect(rows[10][2]).toBe("1");
  // The folders hold 66 files and the parent 40, so the hard-link sentence follows.
  expect(screen.getByText(/^Other adds up/).textContent).toBe("Other adds up the folders it holds, so it can count the same file more than once. A file with several hard links counts once within each folder that holds a name of it, so the folders' shares can add up to more than 100%.");
});

it("names one folder folded by size + 1 smaller folder, as varve patterns does, and says the smaller folders are added up", async () => {
  const children = Array.from({ length: 11 }, (_, index) => usageChild(`d${String(index).padStart(2, "0")}`, "directory", measure(1, (11 - index) * 1000)));
  renderOverviewPage(answers({ "": { ...workUsage, subtree: measure(11, 66000), direct: directFiles(measure(0, 0)), children } }), { kind: "filesystem", resource: filesystem });

  await screen.findByRole("region", { name: "Totals" });
  const rows = folderRows();
  expect(rows[0][0]).toBe("d00");
  expect(rows[10][0]).toMatch(/^\+ 1 smaller folder(?!s)/);
  expect(screen.getByText(/^The smaller folders/).textContent).toBe("The smaller folders are added up, so they can count the same file more than once.");
});

it("explains folder shares that add up past the whole when the folders' files exceed the parent's, as a hard link does", async () => {
  // mkdir a b && printf x > a/f && ln a/f b/f: the root counts the file once, each folder once.
  const linked = { ...workUsage, subtree: measure(1, 1), direct: directFiles(measure(0, 0)), children: [usageChild("a", "directory", measure(1, 1)), usageChild("b", "directory", measure(1, 1))] } satisfies PathUsage;
  const note = "A file with several hard links counts once within each folder that holds a name of it, so the folders' shares can add up to more than 100%.";
  renderOverviewPage(answers({ "": linked }), { kind: "filesystem", resource: filesystem, search: { measure: "files" } });

  await screen.findByRole("region", { name: "Totals" });
  expect(folderRows().map((row) => [row[0], row[3]])).toEqual([["a", "100%"], ["b", "100%"]]);
  expect(screen.getByText(note)).toBeTruthy();
  cleanup();

  // Folders that add up to the parent count no file twice.
  const apart = { ...linked, subtree: measure(2, 2) } satisfies PathUsage;
  renderOverviewPage(answers({ "": apart }), { kind: "filesystem", resource: filesystem, search: { measure: "files" } });
  await screen.findByRole("region", { name: "Totals" });
  expect(screen.queryByText(/several hard links/)).toBeNull();
});

it("shows no folded file count that adds up past the safe integer range", async () => {
  // The last two folders fold under either measure. Each count is safe, but their sum, 2^53 + 3,
  // is not: JavaScript rounds it.
  const counts = [4_503_599_627_370_497, 4_503_599_627_370_498];
  const children = Array.from({ length: 12 }, (_, index) => usageChild(`atlas/f${String(index).padStart(2, "0")}/`, "prefix", measure(index < 10 ? 5_000_000_000_000_000 : counts[index - 10], (12 - index) * 1000)));
  renderOverviewPage(answers({ "atlas/": { ...atlasUsage, children } }), { relativePath: "atlas/", resource: bucket });

  await screen.findByRole("region", { name: "Totals" });
  expect(folderRows()[10]).toEqual(["+ 2 smaller folders<1% share", "", "2.9 KiB", "<1%", ""]);
  cleanup();

  renderOverviewPage(answers({ "atlas/": { ...atlasUsage, children } }), { relativePath: "atlas/", resource: bucket, search: { measure: "files" } });
  await screen.findByRole("region", { name: "Totals" });
  expect(folderRows().find((row) => row[0]?.startsWith("Other"))?.[2]).toBe("—");
});

it("shows a folder's registered description and its last write from the same inventory's entries", async () => {
  const levels = { "atlas/": [folder("atlas/drafts/", "prefix", 10, 3661768, daysAgo(3), "Drafts of the atlas"), folder("atlas/2026/", "prefix", 310, 8246337208, null)] };
  const fetched = renderOverviewPage(answers({ "atlas/": atlasUsage }, levels), { relativePath: "atlas/", resource: bucket });

  await waitFor(() => expect(folderRows()[1]).toEqual(["drafts/", "", "3.5 MiB", "<1%", "3d ago"]));
  expect(folderRows()[0]).toEqual(["2026/", "", "7.7 GiB", ">99%", "—"]);
  expect(screen.getByText("Drafts of the atlas")).toBeTruthy();
  // The Overview's own registered rows describe 2026/ where the entries do not.
  expect(screen.getAllByText("Atlas results kept for the 2026 paper").some((node) => node.closest("#overview-where"))).toBe(true);
  expect(fetched.filter((url) => url.includes("/entries"))).toHaveLength(1);
});

it("collapses a chain of single folders of a Bucket and says which folder it shows", async () => {
  const one = (path: string, child: string) => ({ ...atlasUsage, path, direct: directFiles(measure(0, 0), unpricedCost(measure(0, 0))), children: [usageChild(child, "prefix", atlasUsage.subtree)] });
  const overviews = { "": one("", "a/"), "a/": one("a/", "a/b/"), "a/b/": { ...atlasUsage, path: "a/b/", children: [usageChild("a/b/x/", "prefix", measure(310, 8246337208)), usageChild("a/b/y/", "prefix", measure(10, 3661768))] } };
  const fetched = renderOverviewPage(answers(overviews), { resource: bucket });

  expect(await screen.findByText("a/b/")).toBeTruthy();
  expect(screen.getByText("a/b/").closest("p")?.textContent).toBe("Showing a/b/, the only folder at this level.");
  expect(folderRows().map((row) => row[0])).toEqual(["x/", "y/", "Files directly here2 files · <1% share"]);
  expect(within(screen.getByRole("region", { name: "Folders" })).getByRole("link", { name: "x/" }).getAttribute("href")).toBe("/s/archive/a/b/x/?view=overview");
  expect(fetched.filter((url) => url.includes("/usage"))).toEqual([
    `/api/v1/storage/${archive.id}/usage?path=`,
    `/api/v1/storage/${archive.id}/usage?${new URLSearchParams(pageParts.map((part) => ["include", part]))}&path=`,
    `/api/v1/storage/${archive.id}/usage?path=a%2F`,
    `/api/v1/storage/${archive.id}/usage?path=a%2Fb%2F`,
  ]);
});

it("does not collapse a Filesystem folder whose entries show more than its one folder", async () => {
  const root = { ...workUsage, direct: directFiles(measure(0, 0)), children: [usageChild("data", "directory", measure(39, 4000, 4096))] };
  const link: Entry = { ...folder("latest", "directory", 0, 0, null), kind: "symlink", subtree: null };
  const data = { ...workUsage, path: "data", children: [usageChild("data/a", "directory", measure(20, 2000)), usageChild("data/b", "directory", measure(19, 2000))] };
  renderOverviewPage(answers({ "": root, data }, { "": [folder("data", "directory", 39, 4000, daysAgo(1)), link] }), { kind: "filesystem", resource: filesystem });

  await waitFor(() => expect(folderRows()[0]).toEqual(["data", "", "4.0 KiB", "50%", "1d ago"]));
  expect(screen.queryByText(/the only folder at this level/)).toBeNull();
});

it("does not collapse into a level read from another inventory", async () => {
  const root = { ...atlasUsage, path: "", direct: directFiles(measure(0, 0), unpricedCost(measure(0, 0))), children: [usageChild("a/", "prefix", atlasUsage.subtree)] };
  const other = { ...atlasUsage, path: "a/", inventory_id: "inv_d6jd41gfctc5g3p2m7m0", children: [usageChild("a/x/", "prefix", measure(310, 8246337208))] };
  const fetched = renderOverviewPage(answers({ "": root, "a/": other }), { resource: bucket });

  await waitFor(() => expect(fetched).toContain(`/api/v1/storage/${archive.id}/usage?path=a%2F`));
  await waitFor(() => expect(folderRows().map((row) => row[0])).toEqual(["a/"]));
  expect(screen.queryByText(/the only folder at this level/)).toBeNull();
});

it("keeps the sizes on a folder's phone line under Files, where the row shows no size", async () => {
  const levels = { "atlas/": [folder("atlas/drafts/", "prefix", 10, 3661768, daysAgo(3))] };
  renderOverviewPage(answers({ "atlas/": atlasUsage }, levels), { relativePath: "atlas/", resource: bucket, search: { measure: "files" } });
  const drafts = (await screen.findByRole("link", { name: "drafts/" })).closest("tr")!;
  expect(drafts.querySelector(".overview-mobile-facts")?.textContent).toMatch(/^Size: 3\.5 MiB/);
  cleanup();

  const root = { ...workUsage, children: [usageChild("large-on-disk", "directory", measure(2, 10_100_000, 3_260_416))] };
  renderOverviewPage(answers({ "": root }), { kind: "filesystem", resource: filesystem, search: { measure: "files" } });
  const large = (await screen.findByRole("link", { name: "large-on-disk" })).closest("tr")!;
  expect(large.querySelector(".overview-mobile-facts")?.textContent).toMatch(/^On disk: 3\.1 MiB · Apparent size: 9\.6 MiB/);
});

it("ranks Filesystem folders and sizes their bars and shares by the visible on-disk bytes, both of the whole here", async () => {
  const root = {
    ...workUsage,
    subtree: measure(3, 22_100_000, 6_520_832),
    direct: directFiles(measure(0, 0, 0)),
    children: [
      usageChild("small-on-disk", "directory", measure(1, 12_000_000, 1_630_208)),
      usageChild("large-on-disk", "directory", measure(2, 10_100_000, 3_260_416)),
    ],
  };
  renderOverviewPage(answers({ "": root }), { kind: "filesystem", resource: filesystem });

  const folders = await screen.findByRole("region", { name: "Folders" });
  expect(within(folders).getByRole("columnheader", { name: "On disk" })).toBeTruthy();
  expect(folderRows().map(([name, , size, share]) => [name, size, share])).toEqual([
    ["large-on-disk", "3.1 MiB", "50%"],
    ["small-on-disk", "1.6 MiB", "25%"],
  ]);
  expect([...folders.querySelectorAll<HTMLElement>(".overview-fill")].map((fill) => fill.style.width)).toEqual(["50%", "25%"]);
  const row = within(folders).getByRole("link", { name: "large-on-disk" }).closest("tr")!;
  expect(row.getAttribute("title")).toBe("On disk: 3.1 MiB · Apparent size: 9.6 MiB · 2 files");
  expect(row.querySelector(".overview-mobile-facts")?.textContent).toBe("Apparent size: 9.6 MiB · 2 files · 50% share");
  expect(row.querySelector("details")).toBeNull();
});

it("adds up the known sizes of the folded folders where one of them has none", () => {
  // The two folded folders each lack one size: the first its length, the second its space on disk.
  const rows = Array.from({ length: 12 }, (_, index) => ({ subtree: measure(1, index === 0 ? null : 100 * (index + 1), index === 1 ? null : 10 * (index + 1)) }));

  const { other } = foldFolders(rows, (row) => row.subtree.size_bytes ?? undefined);
  expect(other?.count).toBe(2);
  expect(other?.subtree.allocated_bytes).toBe(10);
  expect(other?.subtree.size_bytes).toBe(200);
});

it.each([
  // Each folder and the sum: files, bytes, files of no recorded length.
  ["an empty folder", [[0, 0, 0]], [0, 0, 0]],
  ["an unknown length", [[1, null, 1]], [1, null, 1]],
  ["an unknown length, then an empty folder", [[1, null, 1], [0, 0, 0]], [1, null, 1]],
  ["an empty folder, then an unknown length", [[0, 0, 0], [1, null, 1]], [1, null, 1]],
  ["an empty file and an unknown length", [[1, 0, 0], [1, null, 1]], [2, 0, 1]],
  ["two unknown lengths", [[1, null, 1], [1, null, 1]], [2, null, 2]],
  ["16 bytes and an unknown length", [[1, 16, 0], [1, null, 1]], [2, 16, 1]],
  ["16 bytes and an empty folder", [[1, 16, 0], [0, 0, 0]], [1, 16, 0]],
  ["two empty folders", [[0, 0, 0], [0, 0, 0]], [0, 0, 0]],
] as const)("gives the folded folders no size where they hold files and the length of none is known: %s", (_, folded, [files, bytes, unsized]) => {
  const leading = Array.from({ length: 10 }, () => ({ subtree: measure(1, 100) }));
  const rows = folded.map((folder) => ({ subtree: { ...measure(folder[0], folder[1]), unsized_files: folder[2] } }));

  // One figure for every row keeps their order.
  const { other } = foldFolders([...leading, ...rows], () => 1);
  expect(other?.subtree).toEqual({ ...measure(files, bytes), unsized_files: unsized });
});
