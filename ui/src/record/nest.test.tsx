import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { parseRecordSearch } from "../navigation";
import { archive } from "../test/v1";
import { registered } from "../test/v1-record";
import { belowCountQuery, canHold, COUNTS_AT_ONCE, NEST_BLOCKED, nestBlock, pathInside, useHeldColumns, useNestedList } from "./nest";

afterEach(() => {
  vi.unstubAllGlobals();
});

it("offers Nested with no query, no grouping and the path order, and says what keeps it otherwise", () => {
  const block = (search: Record<string, unknown>) => nestBlock(parseRecordSearch(search));
  expect(block({ nest: "1" })).toBeUndefined();
  expect(block({ nest: "1", sort: "path", cols: "t:tool", row: "area" })).toBeUndefined();
  expect(block({ q: "area:results" })).toBe("query");
  expect(block({ q: "   " })).toBeUndefined();
  expect(block({ group: "t:area" })).toBe("group");
  expect(block({ sort: "-size" })).toBe("sort");
  expect(block({ sort: "-path" })).toBe("sort");
  expect(block({ sort: "my-core.pipeline" })).toBe("sort");
  expect(NEST_BLOCKED.query).toBe("Nested shows every registered path in place; clear the search to use it");
});

it("shows a path from its parent row, and asks only for paths that can hold others", () => {
  expect(pathInside("work/sigma/work-0337cf/1f/9c2e/", "work/")).toBe("sigma/work-0337cf/1f/9c2e/");
  expect(pathInside("atlas/runs/42", "atlas")).toBe("runs/42");
  expect(pathInside("work/", "")).toBe("work/");
  expect(canHold("bucket", { path: "work/", kind: "prefix" })).toBe(true);
  expect(canHold("bucket", { path: "work/report.html", kind: "object" })).toBe(false);
  expect(canHold("filesystem", { path: "atlas", kind: null })).toBe(true);
  expect(canHold("filesystem", { path: "atlas/notes.txt", kind: "file" })).toBe(false);
});

/** readLevels answers listPaths from `answer`, by the request's address, and counts every other read as none. */
function readLevels(answer: (url: URL) => Response) {
  const fetcher = vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    if (url.pathname === "/api/v1/paths/query") return Response.json({ items: [], total: 0, next_cursor: null, groups: {} });
    return answer(url);
  });
  vi.stubGlobal("fetch", fetcher);
  const levelReads = () => fetcher.mock.calls.map(([input]) => String(input)).filter((url) => url.includes("/paths?"));
  return { levelReads };
}

function renderNested(enabled = true, client = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  return renderHook(({ root, storage }) => useNestedList(storage, root, enabled), { initialProps: { root: "", storage: archive.id }, wrapper });
}

it("pages a long level with Load more, each page read once after the one before it", async () => {
  const keys = ["a/", "b/", "c/"];
  const { levelReads } = readLevels((url) => {
    const start = Number(url.searchParams.get("cursor") ?? 0);
    return Response.json({ items: keys.slice(start, start + 2).map((key) => registered(archive, key)), total: 3, next_cursor: start === 0 ? "2" : null });
  });
  const { result } = renderNested();

  expect(result.current.pending).toBe(true);
  await waitFor(() => expect(result.current.items.map((item) => item.kind === "row" ? item.row.path : item.kind)).toEqual(["a/", "b/", "more"]));
  expect(result.current.items[2]).toMatchObject({ kind: "more", depth: 0, path: "", shown: 2, total: 3, loading: false });
  expect(levelReads()).toEqual([`/api/v1/storage/${archive.id}/paths?under_path=&nearest_descendants=true&include_automatic=true&limit=1000`]);

  act(() => result.current.loadMore(""));
  await waitFor(() => expect(result.current.rows.map((row) => row.path)).toEqual(keys));
  expect(result.current.items.some((item) => item.kind === "more")).toBe(false);
  expect(levelReads()).toEqual([
    `/api/v1/storage/${archive.id}/paths?under_path=&nearest_descendants=true&include_automatic=true&limit=1000`,
    `/api/v1/storage/${archive.id}/paths?under_path=&nearest_descendants=true&include_automatic=true&limit=1000&cursor=2`,
  ]);
});

it("says when a level could not be read, under its row, and reads nothing while not nested", async () => {
  const { levelReads } = readLevels((url) => url.searchParams.get("under_path") === ""
    ? Response.json({ items: [registered(archive, "a/")], total: 1, next_cursor: null })
    : Response.json({ error: { code: "UNAVAILABLE", message: "down", details: {}, request_id: null } }, { status: 503 }));
  const { result } = renderNested();
  await waitFor(() => expect(result.current.rows).toHaveLength(1));

  act(() => result.current.toggle("a/"));
  await waitFor(() => expect(result.current.items.at(-1)).toEqual({ kind: "failed", depth: 1, path: "a/" }));
  expect(result.current.items[0]).toMatchObject({ kind: "row", open: true });
  expect(result.current.error).toBeNull();

  const before = levelReads().length;
  const idle = renderNested(false);
  expect(idle.result.current).toMatchObject({ items: [], pending: false, rows: [] });
  expect(levelReads()).toHaveLength(before);
});

it("reads at most COUNTS_AT_ONCE row counts at a time, the rest in the order asked", async () => {
  const held: { path: string; answer(): void }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (_input: string | URL | Request, init?: RequestInit) => {
    const path = JSON.parse(String(init?.body)).filter.under_path as string;
    await new Promise<void>((resolve) => held.push({ path, answer: resolve }));
    return Response.json({ items: [], total: path.length, next_cursor: null, groups: {} });
  }));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const paths = ["a/", "b/", "c/", "d/", "e/", "f/"];
  const counts = Promise.all(paths.map((path) => client.fetchQuery(belowCountQuery(archive.id, path))));

  await waitFor(() => expect(held).toHaveLength(COUNTS_AT_ONCE));
  await new Promise((resolve) => setTimeout(resolve, 20));
  expect(held.map((read) => read.path)).toEqual(["a/", "b/", "c/", "d/"]);
  held[1].answer();
  await waitFor(() => expect(held).toHaveLength(5));
  expect(held[4].path).toBe("e/");
  for (const read of held) read.answer();
  await waitFor(() => expect(held).toHaveLength(6));
  held[5].answer();
  expect((await counts).map((count) => count.total)).toEqual([2, 2, 2, 2, 2, 2]);
});

it("keeps the rows open and the pages shown per storage and location, so another starts closed and Back finds them", async () => {
  // Every level holds a/ and b/, two to a page, a/ with more after it.
  readLevels((url) => {
    const under = url.searchParams.get("under_path") ?? "";
    const after = url.searchParams.get("cursor");
    return Response.json({ items: [registered(archive, `${under}${after ? "b/" : "a/"}`)], total: 2, next_cursor: after ? null : "1" });
  });
  const { rerender, result } = renderNested();
  const shown = () => result.current.items.map((item) => item.kind === "row" ? `${item.depth}${item.open ? "-" : "+"}${item.row.path}` : `${item.depth} ${item.kind}`);
  await waitFor(() => expect(shown()).toEqual(["0+a/", "0 more"]));
  act(() => result.current.toggle("a/"));
  act(() => result.current.loadMore(""));
  await waitFor(() => expect(shown()).toEqual(["0-a/", "1+a/a/", "1 more", "0+b/"]));

  // The location a/ lists the same paths, none open and one page each.
  rerender({ root: "a/", storage: archive.id });
  await waitFor(() => expect(shown()).toEqual(["0+a/a/", "0 more"]));
  // So does another storage at the same path.
  rerender({ root: "", storage: "other" });
  await waitFor(() => expect(shown()).toEqual(["0+a/", "0 more"]));

  rerender({ root: "", storage: archive.id });
  expect(shown()).toEqual(["0-a/", "1+a/a/", "1 more", "0+b/"]);
});

it("reads a later page again from where its page before now ends, after a write, so no path is lost or shown twice", async () => {
  // A keyset listing two to a page: a cursor is the last path its page showed.
  const keys = ["a/", "b/", "c/"];
  const { levelReads } = readLevels((url) => {
    const after = url.searchParams.get("cursor");
    const rest = keys.filter((key) => !after || key > after);
    const page = rest.slice(0, 2);
    return Response.json({ items: page.map((key) => registered(archive, key)), total: keys.length, next_cursor: rest.length > 2 ? page[1] : null });
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const { result } = renderNested(true, client);
  await waitFor(() => expect(result.current.rows).toHaveLength(2));
  act(() => result.current.loadMore(""));
  await waitFor(() => expect(result.current.rows.map((row) => row.path)).toEqual(["a/", "b/", "c/"]));
  expect(levelReads().at(-1)).toContain("cursor=b%2F");

  // A path registered inside the first page moves where it ends: the second is read from there.
  keys.splice(1, 0, "a1/");
  await act(() => client.invalidateQueries({ queryKey: ["children", archive.id] }));
  await waitFor(() => expect(result.current.rows.map((row) => row.path)).toEqual(["a/", "a1/", "b/", "c/"]));
  expect(levelReads()).toContain(`/api/v1/storage/${archive.id}/paths?under_path=&nearest_descendants=true&include_automatic=true&limit=1000&cursor=a1%2F`);
});

it("reads again only the pages that failed when Retry is pressed", async () => {
  let down = true;
  const { levelReads } = readLevels((url) => {
    const under = url.searchParams.get("under_path");
    if (under === "a/" && down) return Response.json({ error: { code: "UNAVAILABLE", message: "down", details: {}, request_id: null } }, { status: 503 });
    return Response.json({ items: [registered(archive, `${under}a/`)], total: 1, next_cursor: null });
  });
  const { result } = renderNested();
  await waitFor(() => expect(result.current.rows).toHaveLength(1));
  act(() => result.current.toggle("a/"));
  await waitFor(() => expect(result.current.items.at(-1)).toEqual({ kind: "failed", depth: 1, path: "a/" }));
  expect(levelReads()).toHaveLength(2);

  down = false;
  act(() => result.current.retry("a/"));
  await waitFor(() => expect(result.current.rows.map((row) => row.path)).toEqual(["a/", "a/a/"]));
  // One read more, of the failed level; the root's, read fine, is not read again.
  expect(levelReads()).toEqual([
    `/api/v1/storage/${archive.id}/paths?under_path=&nearest_descendants=true&include_automatic=true&limit=1000`,
    `/api/v1/storage/${archive.id}/paths?under_path=a%2F&nearest_descendants=true&include_automatic=true&limit=1000`,
    `/api/v1/storage/${archive.id}/paths?under_path=a%2F&nearest_descendants=true&include_automatic=true&limit=1000`,
  ]);
});

it("keeps a Kind or Project column at a nested location once a level showed it, and starts afresh at another", () => {
  const { rerender, result } = renderHook(({ kind, location }) => useHeldColumns({ kind, project: false }, location), { initialProps: { kind: false, location: "s\u0000" as string | undefined } });
  expect(result.current).toEqual({ kind: false, project: false });
  rerender({ kind: true, location: "s\u0000" });
  // A level closed again, its rows gone, keeps the column.
  rerender({ kind: false, location: "s\u0000" });
  expect(result.current).toEqual({ kind: true, project: false });
  rerender({ kind: false, location: "s\u0000atlas" });
  expect(result.current).toEqual({ kind: false, project: false });
  // The list's columns are its rows' own.
  rerender({ kind: true, location: undefined });
  rerender({ kind: false, location: undefined });
  expect(result.current).toEqual({ kind: false, project: false });
});
