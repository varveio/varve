import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import type { Entry, EntryPage } from "../api/v1/contents";
import type { PathUsage } from "../api/v1/usage";
import { retryQuery } from "../app/query";
import { daysAgo, entryPage, folder, renderOverviewPage } from "../test/overview-page";
import { archive } from "../test/v1";
import { atlasUsage, measure, usageChild } from "../test/v1-usage";
import { FolderLists } from "./WorthALook";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const bucket = { id: archive.id, slug: "archive" };
const listed = daysAgo(1);

/** here is an Overview of `atlas/`, listed a day ago, with three folders. */
const here = {
  ...atlasUsage,
  observed_at: listed,
  children: [
    usageChild("atlas/runs/", "prefix", measure(400, 9_000_000)),
    usageChild("atlas/old/", "prefix", measure(20, 5_000_000)),
    usageChild("atlas/new/", "prefix", measure(5, 1_000)),
  ],
} satisfies PathUsage;

/** levels are the folders at each level: runs/ holds four, the others none, so they are candidates themselves. */
const levels: Record<string, Entry[]> = {
  "atlas/": [
    folder("atlas/runs/", "prefix", 400, 9_000_000, daysAgo(2)),
    folder("atlas/old/", "prefix", 20, 5_000_000, daysAgo(90)),
    folder("atlas/new/", "prefix", 5, 1_000, daysAgo(2)),
  ],
  "atlas/runs/": [
    folder("atlas/runs/a/", "prefix", 150, 3_000_000, daysAgo(45)),
    folder("atlas/runs/b/", "prefix", 250, 6_000_000, daysAgo(2)),
    // Written 30.5 days ago, 29.5 days before the listing: not quiet.
    folder("atlas/runs/c/", "prefix", 10, 1_000, daysAgo(30.5)),
    // 120 files averaging 1 MiB: many files, not small ones.
    folder("atlas/runs/d/", "prefix", 120, 120 * 1024 * 1024, daysAgo(2)),
  ],
  "atlas/old/": [],
  "atlas/new/": [],
};

/** answer answers the Overview and each level's entries, through `page` where a test changes one. */
function answer(page: (path: string, entries: Entry[]) => EntryPage | undefined = (_, entries) => entryPage(here, entries)) {
  return (url: URL) => {
    const path = url.searchParams.get("path") ?? "";
    if (url.pathname.endsWith("/usage")) return here;
    if (url.pathname.endsWith("/entries") && levels[path]) return page(path, levels[path]);
    return undefined;
  };
}

/** openTab chooses a Worth a look tab and is the list's rows, each its cells' text. */
async function openTab(name: string) {
  const panel = await screen.findByRole("region", { name: "Worth a look" });
  await userEvent.setup().click(within(panel).getByRole("button", { name }));
  await within(panel).findAllByText((_, node) => node?.tagName === "TABLE" || (node?.classList.contains("overview-note") ?? false));
  const table = within(panel).queryByRole("table");

  return table ? within(table).getAllByRole("row").slice(1).map((row) => within(row).getAllByRole("cell").map((cell) => {
    const collapsed = cell.cloneNode(true) as HTMLElement;
    collapsed.querySelectorAll("details").forEach((node) => node.remove());
    return collapsed.textContent;
  })) : [];
}

it("reads the folders' entries only when No recent writes is chosen, and lists those quiet for 30 days before the listing by size", async () => {
  const fetched = renderOverviewPage(answer(), { relativePath: "atlas/", resource: bucket });
  await screen.findByRole("region", { name: "Totals" });
  expect(fetched.filter((url) => url.includes("/entries"))).toHaveLength(1);

  expect(await openTab("No recent writes")).toEqual([
    ["old/", "4.8 MiB", "20", "3mo ago"],
    ["runs/a/", "2.9 MiB", "150", "6w ago"],
  ]);
  expect(screen.getByText("Nothing written for 30 days or more before the listing. Reads are not visible here.")).toBeTruthy();
  expect(fetched.filter((url) => url.includes("/entries")).map((url) => new URL(url, "http://varve.test").searchParams.get("path"))).toEqual(["atlas/", "atlas/runs/", "atlas/old/", "atlas/new/"]);
});

it("lists the folders with 100 or more files averaging under 64 KiB by files", async () => {
  renderOverviewPage(answer(), { relativePath: "atlas/", resource: bucket });

  expect(await openTab("Many small files")).toEqual([
    ["runs/b/", "5.7 MiB", "250", "2d ago"],
    ["runs/a/", "2.9 MiB", "150", "6w ago"],
  ]);
});

it("follows a level's cursor before it ranks", async () => {
  const split = (path: string, entries: Entry[]) => path === "atlas/runs/" ? entryPage(here, entries.slice(0, 1), { next_cursor: "next" }) : entryPage(here, entries);
  let cursor = false;
  renderOverviewPage((url) => {
    const path = url.searchParams.get("path") ?? "";
    if (path === "atlas/runs/" && url.searchParams.has("cursor")) {
      cursor = true;
      return entryPage(here, levels[path].slice(1));
    }
    return answer(split)(url);
  }, { relativePath: "atlas/", resource: bucket });

  expect((await openTab("Many small files")).map((row) => row[0])).toEqual(["runs/b/", "runs/a/"]);
  expect(cursor).toBe(true);
});

it("never says every folder is recent from an incomplete listing", async () => {
  const recent = (path: string, entries: Entry[]) => path === "atlas/" ? entryPage(here, entries.filter((entry) => entry.path !== "atlas/old/"), { coverage: "truncated" }) : entryPage(here, path === "atlas/runs/" ? entries.slice(1) : entries);
  renderOverviewPage(answer(recent), { relativePath: "atlas/", resource: bucket });

  expect(await openTab("No recent writes")).toEqual([]);
  expect(screen.getByText("No folder read here goes 30 days without a write.")).toBeTruthy();
  expect(screen.getByText("The inventory, or a read of it, left folders out, so this list may miss some.")).toBeTruthy();
  expect(screen.queryByText("Every folder here has a write in the last 30 days.")).toBeNull();
});

it("says every folder is recent when every folder was read and none is quiet", async () => {
  const recent = (path: string, entries: Entry[]) => entryPage(here, entries.map((entry) => {
    const subtree = entry.subtree;
    return folder(entry.path ?? "", "prefix", subtree?.file_count ?? 0, subtree?.size_bytes ?? null, daysAgo(2));
  }));
  renderOverviewPage(answer(recent), { relativePath: "atlas/", resource: bucket });

  expect(await openTab("No recent writes")).toEqual([]);
  expect(screen.getByText("Every folder here has a write in the last 30 days.")).toBeTruthy();
});

it("says there are no folders rather than that every folder is recent", async () => {
  renderOverviewPage((url) => {
    if (url.pathname.endsWith("/usage")) return { ...here, children: [] };
    if (url.pathname.endsWith("/entries")) return entryPage(here, []);
    return undefined;
  }, { relativePath: "atlas/", resource: bucket });

  expect(await openTab("No recent writes")).toEqual([]);
  expect(screen.getByText("No folders here.")).toBeTruthy();
});

it("shares one budget of entries pages among the inspected folders and says the list may miss some when it runs out", async () => {
  const children = Array.from({ length: 20 }, (_, index) => usageChild(`atlas/f${String(index).padStart(2, "0")}/`, "prefix", measure(20 - index, index + 1)));
  const fetched = renderOverviewPage((url) => {
    const path = url.searchParams.get("path") ?? "";
    if (url.pathname.endsWith("/usage")) return { ...here, children };
    if (!url.pathname.endsWith("/entries")) return undefined;
    if (path === "atlas/") return entryPage(here, children.map((child) => folder(child.path ?? "", "prefix", child.subtree.file_count, child.subtree.size_bytes, daysAgo(2))));
    return entryPage(here, url.searchParams.has("cursor") ? [] : [folder(`${path}x/`, "prefix", 1, 1, daysAgo(2))], { next_cursor: url.searchParams.has("cursor") ? null : "next" });
  }, { relativePath: "atlas/", resource: bucket });

  expect(await openTab("No recent writes")).toEqual([]);
  // Twenty folders share 32 pages: one each, so no level follows its cursor.
  expect(fetched.filter((url) => url.includes("/entries"))).toHaveLength(21);
  expect(screen.getByText("The inventory, or a read of it, left folders out, so this list may miss some.")).toBeTruthy();
});

/** recentLevels answers every level with its folders written two days ago, through `change` where a test changes one. */
function recentLevels(change: (path: string, entries: Entry[]) => Entry[] = (_, entries) => entries) {
  return answer((path, entries) => entryPage(here, change(path, entries.map((entry) => {
    const subtree = entry.subtree;
    return folder(entry.path ?? "", "prefix", subtree?.file_count ?? 0, subtree?.size_bytes ?? null, daysAgo(2));
  }))));
}

it("never says every folder is recent beside an empty folder with no write", async () => {
  renderOverviewPage(recentLevels((path, entries) => path === "atlas/" ? [...entries.slice(0, 2), folder("atlas/new/", "prefix", 0, 0, null)] : entries), { relativePath: "atlas/", resource: bucket });

  expect(await openTab("No recent writes")).toEqual([]);
  expect(screen.getByText("No folder read here goes 30 days without a write.")).toBeTruthy();
});

it("never says every folder is recent beside a folder it cannot address", async () => {
  renderOverviewPage(recentLevels((path, entries) => path === "atlas/runs/" ? [...entries, { ...folder("atlas/runs/e/", "prefix", 1, 1, daysAgo(90)), path: null }] : entries), { relativePath: "atlas/", resource: bucket });

  expect(await openTab("No recent writes")).toEqual([]);
  expect(screen.getByText("No folder read here goes 30 days without a write.")).toBeTruthy();
  expect(screen.getByText("The inventory, or a read of it, left folders out, so this list may miss some.")).toBeTruthy();
});

it("never says every folder is recent when the folders here include one it cannot address", async () => {
  renderOverviewPage(recentLevels((path, entries) => path === "atlas/" ? [...entries, { ...folder("atlas/gone/", "prefix", 1, 1, daysAgo(90)), path: null }] : entries), { relativePath: "atlas/", resource: bucket });

  expect(await openTab("No recent writes")).toEqual([]);
  expect(screen.getByText("No folder read here goes 30 days without a write.")).toBeTruthy();
  expect(screen.getByText("The inventory, or a read of it, left folders out, so this list may miss some.")).toBeTruthy();
});

it("does not retry a folder's failed read, which would read past the budget", async () => {
  const fetched: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    const path = url.searchParams.get("path") ?? "";
    fetched.push(path);
    const page = entryPage(here, levels[path] ?? []);
    // A page from another inventory fails the read with an error the app's client would retry.
    return Response.json(path === "atlas/runs/" ? { ...page, listing: { ...page.listing, inventory_id: "inv_other" } } : page);
  }));
  const client = new QueryClient({ defaultOptions: { queries: { retry: retryQuery, retryDelay: 0 } } });
  render(<QueryClientProvider client={client}><FolderLists href={(path) => path} kind="bucket" list="small" name={(path) => path} overview={here} /></QueryClientProvider>);

  expect(await screen.findByText("No folder read here has 100 or more files averaging under 64 KiB.")).toBeTruthy();
  expect(fetched.filter((path) => path === "atlas/runs/")).toHaveLength(1);
});

it("does not say there are no folders from a truncated listing", async () => {
  renderOverviewPage((url) => {
    if (url.pathname.endsWith("/usage")) return { ...here, children: [], coverage: "truncated" };
    if (url.pathname.endsWith("/entries")) return entryPage(here, [], { coverage: "truncated" });
    return undefined;
  }, { relativePath: "atlas/", resource: bucket });

  expect(await openTab("No recent writes")).toEqual([]);
  expect(screen.queryByText("No folders here.")).toBeNull();
  expect(screen.getByText("No folder read here goes 30 days without a write.")).toBeTruthy();
});

it("shows a dash for a file count past the safe integer range", async () => {
  const huge = (path: string, entries: Entry[]) => entryPage(here, path === "atlas/" ? entries.map((entry) => entry.path === "atlas/old/" ? folder("atlas/old/", "prefix", 2 ** 53, 5_000_000, daysAgo(90)) : entry) : entries);
  renderOverviewPage(answer(huge), { relativePath: "atlas/", resource: bucket });

  expect((await openTab("No recent writes"))[0]).toEqual(["old/", "4.8 MiB", "—", "3mo ago"]);
});

it.each([
  ["full", "full", undefined, "", "2.9 MiB", "4.8 MiB"],
  ["truncated", "truncated", undefined, "≥", "2.9 MiB", "4.8 MiB"],
  ["unread-only", "truncated", 1, "", "2.9 MiB", "4.8 MiB"],
] as const)("ranks quiet Filesystem folders by allocated bytes with a %s entries listing", async (_, coverage, unread_entries_only, bound, nestedLength, ownLength) => {
  const resource = { id: "fs_d6jd41gfctc5g3p2m7zz", slug: "work" };
  // Keep the Overview full so the test detects a bound taken from the wrong response.
  const root = { ...here, storage_id: resource.id, path: "atlas", registered: [], children: here.children.map((child) => ({ ...child, path: child.path?.replace(/\/$/, "") ?? null })) };
  const measured = (entry: Entry, allocated_bytes: number): Entry => ({
    ...entry, subtree: { ...entry.subtree!, allocated_bytes },
  });
  renderOverviewPage((url) => {
    const path = url.searchParams.get("path") ?? "";
    if (url.pathname.endsWith("/usage")) return root;
    if (!url.pathname.endsWith("/entries")) return undefined;
    const entries = path === "atlas" ? levels["atlas/"].map((entry) =>
      entry.path === "atlas/old/" ? measured(entry, 1024) : entry)
      : path === "atlas/runs" ? [
        measured(levels["atlas/runs/"][0], 4096),
        folder("atlas/runs/unknown", "directory", 1, 100_000_000, daysAgo(45)),
      ] : [];
    const page = entryPage(root, entries.map((entry) => ({ ...entry, kind: "directory", path: entry.path?.replace(/\/$/, "") ?? null })), { coverage });
    return { ...page, listing: { ...page.listing, unread_entries_only } };
  }, { kind: "filesystem", relativePath: "atlas", resource });

  expect(await openTab("No recent writes")).toEqual([
    [`runs/aApparent size: ${bound}${nestedLength}`, `${bound}4.0 KiB`, "150", "6w ago"],
    [`oldApparent size: ${bound}${ownLength}`, `${bound}1.0 KiB`, "20", "3mo ago"],
    [`runs/unknownApparent size: ${bound}95.4 MiB`, "—", "1", "6w ago"],
  ]);
  const panel = screen.getByRole("region", { name: "Worth a look" });
  expect([...panel.querySelectorAll("tbody tr")].map((row) => row.querySelectorAll("td")[1].getAttribute("title"))).toEqual([
    `On disk: ${bound}4.0 KiB · Apparent size: ${bound}${nestedLength}`,
    `On disk: ${bound}1.0 KiB · Apparent size: ${bound}${ownLength}`,
    `On disk: unavailable · Apparent size: ${bound}95.4 MiB`,
  ]);
  expect(panel.querySelector("tbody details")).toBeNull();
});
