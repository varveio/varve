import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Outlet, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { pathAbove, type Path } from "../api/v1/paths";
import type { ErrorBody } from "../api/v1/request";
import { createAppRouter } from "../app/router";
import { resourceHref } from "../navigation";

vi.mock("../app/App", () => ({ App: () => <Outlet />, AppError: ({ error }: { error: unknown }) => <p>{String(error)}</p> }));

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

const devbox = { id: "mch_00000000000000000000", name: "devbox" };
const nestedID = "fs_00000000000000000200";
const filesystems = [
  { id: "fs_00000000000000000100", slug: null, locator: "file:///", machine: devbox, marker_expected: false, boot_volume_group: null, live_listing: true },
  { id: nestedID, slug: null, locator: "file:///a/b", machine: devbox, marker_expected: false, boot_volume_group: null, live_listing: true },
];
/** v1 answers the storage page's own reads: devbox, its Filesystems root at / and nested at /a/b, and the Bucket archive. */
const v1Machine = { id: devbox.id, slug: "devbox", description: null, tags: {}, filesystem_count: 2, created_at: "2026-10-04T00:00:00.000000000Z", updated_at: "2026-10-04T00:00:00.000000000Z" };
const v1Filesystem = (id: string, slug: string, path: string) => ({ id, slug, kind: "filesystem", uri: `file://${path}`, description: null, tags: {}, live_listing: true, inventory_id: null, created_at: "2026-10-04T00:00:00.000000000Z", updated_at: "2026-10-04T00:00:00.000000000Z", settings: { machine_id: devbox.id, path, marker_required: false, boot_volume_group: null }, provider: null, cloud_account_id: null });
const v1Bucket = { id: "bk_00000000000000000000", slug: "archive", kind: "bucket", uri: "s3://archive", description: null, tags: {}, live_listing: false, inventory_id: null, created_at: "2026-10-04T00:00:00.000000000Z", updated_at: "2026-10-04T00:00:00.000000000Z", provider: "s3", cloud_account_id: null, settings: { bucket: "archive", region: "us-east-1", endpoint_url: null, path_style: false, profile: null } };
const v1Storage = [v1Bucket, v1Filesystem(nestedID, "nested", "/a/b"), v1Filesystem("fs_00000000000000000100", "root", "/")];

function v1Answer(url: string): Response | undefined {
  if (url === "/api/v1/record") return Response.json({ home_path: "/h", own_machine: v1Machine, default_machine_slug: null, server: { features: [] } });
  if (url.startsWith("/api/v1/storage?")) return Response.json({ items: v1Storage, total: v1Storage.length, next_cursor: null });
  if (url.startsWith("/api/v1/machines?")) return Response.json({ items: [v1Machine], total: 1, next_cursor: null });
  if (url === "/api/v1/storage/devbox") return Response.json({ error: { code: "STORAGE_NOT_FOUND", message: "no storage devbox", details: {}, request_id: null } }, { status: 404 });
  if (url === "/api/v1/machines/devbox") return Response.json(v1Machine);
  if (url === "/api/v1/storage/archive" || url === `/api/v1/storage/${v1Bucket.id}`) return Response.json(v1Bucket);
  if (url === "/api/v1/paths/query") return Response.json({ items: [], total: 0, next_cursor: null, groups: {} });
  return undefined;
}

const v1Root = { storage_id: nestedID, path: "", registered_at: "2026-08-24T07:00:00.000000000Z", updated_at: "2026-08-24T07:00:00.000000000Z", description: null, tags: {}, effective_tags: {}, attributes: {}, registration_method: "manual", observation: null } satisfies Path;
const notRegistered = { error: { code: "PATH_NOT_REGISTERED", message: "the path is not registered", details: {}, request_id: null } } satisfies { error: ErrorBody };

it("opens /s/devbox/a//b as /a/b, shows /a/b in the address bar and its Filesystem in the breadcrumb before any edit, and writes /a/b", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const fetcher = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = String(input);
    if (url === `/api/v1/storage/${nestedID}/path?path=` && init?.method === "PATCH") return Response.json({ registration: { ...v1Root, tags: { owner: "ops" }, effective_tags: { owner: { value: "ops", inherited: false, inherited_from: null } } }, created: false, changed: true, refresh: { outcome: "skipped", source: null, error: null } });
    const v1 = v1Answer(url);
    if (v1) return v1;
    if (url === "/api/capabilities") return Response.json({ capabilities: ["filesystems.read", "machine.name", "paths.sparse", "tags.direct"] });
    if (url === "/api/machine") return Response.json(devbox);
    if (url.startsWith("/api/filesystems?")) return Response.json({ items: filesystems, total: filesystems.length, next_cursor: null });
    if (url === `/api/v1/storage/${nestedID}/path?path=`) return Response.json(v1Root);
    return Response.json({ items: [], total: 0, next_cursor: null });
  });
  vi.stubGlobal("fetch", fetcher);
  window.history.replaceState(null, "", "/s/devbox/a//b?view=paths");
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><RouterProvider router={createAppRouter()} /></QueryClientProvider>);

  const trail = await screen.findByRole("navigation", { name: "Path location" });
  expect(window.location.pathname).toBe("/s/devbox/a/b");
  // Every Filesystem has a slug, which names it under its machine: the trail holds the machine, and the title the Filesystem.
  expect(trail.textContent).toBe("Record/devbox/");
  expect(screen.getByRole("heading", { level: 1 }).textContent).toBe("nested");

  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "+ Add tag" }));
  const tags = screen.getByRole("region", { name: "Tags" });
  await user.type(within(tags).getByLabelText("Key"), "owner");
  await user.type(within(tags).getByLabelText("Value"), "ops");
  await user.click(within(tags).getByRole("button", { name: "Save tag" }));
  await waitFor(() => expect(fetcher.mock.calls.some(([, init]) => init?.method === "PATCH")).toBe(true));
  expect(fetcher.mock.calls.filter(([, init]) => ["PATCH", "PUT", "DELETE"].includes(init?.method ?? "")).map(([input, init]) => [String(input), init?.body])).toEqual([[`/api/v1/storage/${nestedID}/path?path=`, JSON.stringify({ tags: { owner: "ops" } })]]);
});

const bucket = { id: "bk_00000000000000000000", slug: "archive", name: "archive", provider: "s3", region: null, endpoint_url: null, use_path_style: null, cloud_account_id: null, aws_profile: null, live_listing: false, locator: "s3://archive", created_at: "2026-10-04T00:00:00Z", updated_at: "2026-10-04T00:00:00Z" };

/**
 * openBucket opens `address` with the app's router and pages and returns the keys of the Bucket's
 * path reads it sent, as the `path` each read asked for, once the page has settled. With `follow`,
 * the record holds the registered key `follow`, and the reads are those sent after clicking its link.
 * The page's own read comes first; its Registered card then reads the keys above one that is not
 * registered, looking for the nearest registered one (`withAbove`).
 */
async function openBucket(address: string, follow?: string) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const fetcher = vi.fn(async (input: string | URL | Request) => {
    const url = String(input);
    if (follow !== undefined && url === "/api/v1/paths/query") return Response.json({ items: [{ ...v1Root, storage_id: bucket.id, path: follow }], total: 1, next_cursor: null, groups: {} });
    const v1 = v1Answer(url);
    if (v1) return v1;
    if (url === "/api/capabilities") return Response.json({ capabilities: ["buckets.read", "paths.sparse", "children"] });
    if (url.startsWith("/api/buckets?")) return Response.json({ items: [bucket], total: 1, next_cursor: null });
    if (url.startsWith(`/api/v1/storage/${bucket.id}/path?`)) return Response.json(notRegistered, { status: 404 });
    return Response.json({ items: [], total: 0, next_cursor: null, warnings: [] });
  });
  vi.stubGlobal("fetch", fetcher);
  window.history.replaceState(null, "", address);
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><RouterProvider router={createAppRouter()} /></QueryClientProvider>);

  await screen.findByRole("navigation", { name: "Path location" });
  let since = 0;
  if (follow !== undefined) {
    const link = await screen.findByRole("link", { name: `archive:${follow}` });
    since = fetcher.mock.calls.length;
    await userEvent.setup().click(link);
  }

  const reads = () => fetcher.mock.calls.slice(since).map(([input]) => new URL(String(input), window.location.origin)).filter((url) => url.pathname === `/api/v1/storage/${bucket.id}/path`).map((url) => url.searchParams.get("path"));
  await waitFor(() => expect(reads().length).toBeGreaterThan(0));
  await new Promise((resolve) => setTimeout(resolve, 50));
  return reads();
}

/** withAbove is a key's own read, then its card's read of the nearest registered path above it, asked of the prefix it is in; the root has none above. */
const withAbove = (key: string) => key === "" ? [key] : [key, pathAbove("bucket", key)];

it.each([
  ["/s/archive/tail%20", "tail "],
  ["/s/archive/%20", " "],
  ["/s/archive/a%2500b", "a%00b"],
  ["/s/archive/runs/", "runs/"],
])("reads the Bucket at %s by the literal key its address spells, and leaves the address as it is", async (address, key) => {
  const reads = await openBucket(`${address}?view=inside`);

  expect(reads).toEqual(withAbove(key));
  expect(window.location.pathname).toBe(address);
});

it("reads a hand-typed // in a Bucket address as the router collapses it; the key a//b has its own address", async () => {
  const reads = await openBucket("/s/archive/a//b?view=inside");

  expect(reads).toEqual(withAbove("a/b"));
  expect(window.location.pathname).toBe("/s/archive/a/b");
});

it.each(["a//b", "a/./b", "a/../b", "/a", "a/", "./..", ""])("opens the Bucket key %j at its own address, which reads exactly that key and stays as it is", async (key) => {
  const address = resourceHref("bucket", "archive", key);
  const reads = await openBucket(`${address}?view=inside`);

  expect(reads).toEqual(withAbove(key));
  expect(window.location.pathname).toBe(address);
});

it.each(["a/../[", "x]y", "p|q", "[]|/;"])("follows the link to the Bucket key %j, which reads exactly that key at its own address", async (key) => {
  const reads = await openBucket("/s/archive?view=paths", key);

  expect(reads).toEqual(withAbove(key));
  expect(window.location.pathname).toBe(resourceHref("bucket", "archive", key));
});
