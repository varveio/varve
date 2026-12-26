import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { render } from "@testing-library/react";
import { vi } from "vitest";
import type { Entry, EntryPage } from "../api/v1/contents";
import type { PathUsage } from "../api/v1/usage";
import type { StorageResource } from "../explorer/StorageExplorer";
import type { RecordSearch } from "../navigation";
import { StorageOverview } from "../overview/StorageOverview";
import { archiveRoot } from "./v1";

/** daysAgo is the timestamp `days` days before now. */
export function daysAgo(days: number) {
  return new Date(Date.now() - days * 86_400_000).toISOString();
}

/** folder is an inventory entry of a folder or key relativePath with its subtree, and its registered description when given. */
export function folder(path: string, kind: "directory" | "prefix", file_count: number, size_bytes: number | null, last_modified_at: string | null, description?: string): Entry {
  return {
    path,
    display_name: path,
    raw_key: null,
    kind,
    entry: null,
    subtree: { file_count, size_bytes, allocated_bytes: null, unsized_files: size_bytes === null ? file_count : 0, unmeasured_entries: kind === "directory" ? file_count + 1 : 0, last_modified_at },
    issue: null,
    raw_link_target: null,
    registration: description === undefined ? null : { ...archiveRoot, path, description },
  };
}

/** entryPage is one page of entries read from `overview`'s inventory. */
export function entryPage(overview: PathUsage, items: Entry[], { coverage = "full", next_cursor = null }: { coverage?: "full" | "truncated"; next_cursor?: string | null } = {}): EntryPage {
  return { path: overview.path, items, total: null, next_cursor, hidden_automatic_count: 0, listing: { source: "inventory", inventory_id: overview.inventory_id, observed_at: overview.observed_at, current_through: overview.current_through, coverage }, warnings: [] };
}

/**
 * renderOverviewPage renders the Overview of `relativePath` with fetch answering from `answer`: an
 * answer for a request's URL, or undefined for a 404. It returns the URLs fetched, in order.
 */
export function renderOverviewPage(answer: (url: URL) => unknown, { kind = "bucket", relativePath = "", resource, search = {} }: { kind?: "bucket" | "filesystem"; relativePath?: string; resource: StorageResource; search?: RecordSearch }) {
  const fetched: string[] = [];
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  vi.stubGlobal("fetch", vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    fetched.push(`${url.pathname}${url.search}`);
    const body = answer(url);
    if (body === undefined) return Response.json({ error: { code: "NOT_FOUND", message: "no answer", details: {}, request_id: null } }, { status: 404 });

    return Response.json(body);
  }));
  const root = createRootRoute({ component: () => <StorageOverview kind={kind} relativePath={relativePath} resource={resource} search={search} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/s/archive"] }) });
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><RouterProvider router={router} /></QueryClientProvider>);

  return fetched;
}
