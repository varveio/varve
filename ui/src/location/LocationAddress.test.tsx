import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { PathUsage } from "../api/v1/usage";
import type { StorageResource } from "../explorer/StorageExplorer";
import type { RecordSearch } from "../navigation";
import { LocationPage } from "./LocationPage";
import { work } from "../test/v1";
import { v1Wire } from "../test/v1-explorer";
import { workInUse } from "../test/v1-inventories";
import { rootUsage } from "../test/overviewFixture";

const filesystemID = "fs_00000000000000000020";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

/** renderLocation opens `relativePath` in a Filesystem, reading nothing it does not need, from the address `entry`. */
function renderLocation(resource: StorageResource, { capabilities = [], entry = "/", own = false, relativePath = "projects", registered = [], search = { view: "paths" } }: { capabilities?: string[]; entry?: string; own?: boolean; relativePath?: string; registered?: Record<string, unknown>[]; search?: RecordSearch } = {}) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  vi.stubGlobal("fetch", vi.fn(v1Wire(async (input: string | URL | Request) => {
    const url = String(input);
    if (url === "/api/capabilities") return Response.json({ capabilities });
    if (url.startsWith("/api/filesystems?")) return Response.json({ items: filesystems, total: filesystems.length, next_cursor: null });
    if (url === "/api/v1/paths/query") return Response.json({ items: registered, total: registered.length, next_cursor: null, groups: {} });
    if (own && url === `/api/storage/id/${resource.id}/prefixes/${relativePath}`) return Response.json({ storage_id: resource.id, path: relativePath, registered: true, registered_at: null, description: null, attributes: {}, tags: {}, kind: null, exact: null, coverage: null, stats: null, observed_at: null, observation_source: null, observation_run: null, exclusions: null });
    return Response.json({ items: [], total: 0, next_cursor: null });
  })));
  const location = { kind: "filesystem" as const, relativePath, resource };
  const root = createRootRoute({ component: () => <LocationPage capabilities={capabilities} location={location} now={Date.now} search={search} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [entry] }) });
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><RouterProvider router={router} /></QueryClientProvider>);

  return { router, writeText };
}

const devbox = { id: "mch_00000000000000000000", name: "devbox" };
const filesystems = [
  { id: "fs_00000000000000000010", slug: null, locator: "file:///", machine: devbox, marker_expected: false, boot_volume_group: null, live_listing: true, created_at: "2026-10-04T00:00:00Z", updated_at: "2026-10-04T00:00:00Z" },
  { id: filesystemID, slug: null, locator: "file:///people/alice", machine: devbox, marker_expected: false, boot_volume_group: null, live_listing: true, created_at: "2026-10-04T00:00:00Z", updated_at: "2026-10-04T00:00:00Z" },
];
const mountedAt = { machine: "devbox", path: "/people/alice" };

it("shows a Filesystem without an alias as machine › path, copies machine:/path, and keeps its ID as the stable link in Details", async () => {
  const { writeText } = renderLocation({ filesystems, id: filesystemID, locator: "file:///people/alice", machine: null, mountedAt, slug: null }, { capabilities: ["paths.sparse"], own: true });

  const trail = await screen.findByRole("navigation", { name: "Path location" });
  expect(trail.textContent).toMatch(/^Record\/devbox › \/people\/alice\/projects/);
  expect(within(trail).getByRole("link", { name: "devbox" }).getAttribute("href")).toBe("/s/devbox");
  expect(within(trail).getByRole("link", { name: "alice" }).getAttribute("href")).toBe("/s/devbox/people/alice?view=paths");
  // Each folder above it is that folder on the machine, in whichever Filesystem holds it.
  expect(within(trail).getByRole("link", { name: "people" }).getAttribute("href")).toBe("/s/devbox/people?view=paths");
  expect(within(trail).getByRole("link", { name: "/" }).getAttribute("href")).toBe("/s/devbox?view=paths");
  // The breadcrumb holds Copy path and nothing more; the stable link is in Details.
  expect(within(trail).queryByRole("link", { name: "Stable link" })).toBeNull();
  fireEvent.click(within(trail).getByRole("button", { name: "Copy path" }));
  await waitFor(() => expect(writeText).toHaveBeenCalledWith("devbox:/people/alice/projects"));
  expect(screen.getByRole("link", { name: /^Registered paths/ }).getAttribute("href")).toBe("/s/devbox/people/alice/projects?view=paths");

  fireEvent.click(await screen.findByRole("button", { name: "Details" }));
  const sheet = await screen.findByRole("dialog");
  expect(within(sheet).getByRole("link", { name: `/s/${filesystemID}/projects` }).getAttribute("href")).toBe(`/s/${filesystemID}/projects`);
  fireEvent.click(within(sheet).getByRole("button", { name: "Copy stable link" }));
  await waitFor(() => expect(writeText).toHaveBeenCalledWith(`${window.location.origin}/s/${filesystemID}/projects`));
});

it("leaves a folder above a Filesystem as plain text in its trail where no Filesystem of the machine holds it", async () => {
  renderLocation({ filesystems: [filesystems[1]], id: filesystemID, locator: "file:///people/alice", machine: null, mountedAt, slug: null });

  const trail = await screen.findByRole("navigation", { name: "Path location" });
  expect(trail.textContent).toMatch(/^Record\/devbox › \/people\/alice\/projects/);
  expect(within(trail).queryByRole("link", { name: "people" })).toBeNull();
  expect(within(trail).queryByRole("link", { name: "/" })).toBeNull();
  expect(within(trail).getByRole("link", { name: "alice" }).getAttribute("href")).toBe("/s/devbox/people/alice?view=paths");
});

it("keeps an aliased Filesystem's links, breadcrumb and copied path as they were", async () => {
  const { writeText } = renderLocation({ filesystems, id: filesystemID, locator: "file:///people/alice", machine: null, mountedAt, slug: "people" });

  const trail = await screen.findByRole("navigation", { name: "Path location" });
  expect(trail.textContent).toMatch(/^Record\/devbox\/people\/projects/);
  expect(within(trail).getByRole("link", { name: "devbox" }).getAttribute("href")).toBe("/s/devbox");
  expect(within(trail).getByRole("link", { name: "people" }).getAttribute("href")).toBe("/s/people?view=paths");
  expect(within(trail).queryByRole("link", { name: "Stable link" })).toBeNull();
  fireEvent.click(within(trail).getByRole("button", { name: "Copy path" }));
  await waitFor(() => expect(writeText).toHaveBeenCalledWith("people:projects"));
});

it("names a row a deeper Filesystem shadows by its ID: links, copied path, and no stable link", async () => {
  const root = { filesystems, id: "fs_00000000000000000010", locator: "file:///", machine: null, mountedAt: { machine: "devbox", path: "/" }, slug: null };
  const { writeText } = renderLocation(root, { relativePath: "people/alice/projects" });

  const trail = await screen.findByRole("navigation", { name: "Path location" });
  // The Filesystem at `/` is inside no other: its trail is the machine, then `/` and its folders.
  expect(trail.textContent).toMatch(/^Record\/devbox › \/\/people\/alice\/projects/);
  expect(within(trail).getByRole("link", { name: "devbox" }).getAttribute("href")).toBe("/s/devbox");
  // The folder `/` is the machine's page.
  expect(within(trail).getByRole("link", { name: "/" }).getAttribute("href")).toBe("/s/devbox?view=paths");
  expect(within(trail).getByRole("link", { name: "alice" }).getAttribute("href")).toBe("/s/fs_00000000000000000010/people/alice?view=paths");
  expect(within(trail).queryByRole("link", { name: "Stable link" })).toBeNull();
  fireEvent.click(within(trail).getByRole("button", { name: "Copy path" }));
  await waitFor(() => expect(writeText).toHaveBeenCalledWith("fs_00000000000000000010:people/alice/projects"));
  expect(screen.getByRole("link", { name: /^Registered paths/ }).getAttribute("href")).toBe("/s/fs_00000000000000000010/people/alice/projects?view=paths");
});

it("copies the root of the Filesystem at / as the folder / on its machine", async () => {
  const root = { filesystems, id: "fs_00000000000000000010", locator: "file:///", machine: null, mountedAt: { machine: "devbox", path: "/" }, slug: null };
  const { writeText } = renderLocation({ ...root, byID: true }, { relativePath: "" });

  const trail = await screen.findByRole("navigation", { name: "Path location" });
  fireEvent.click(within(trail).getByRole("button", { name: "Copy path" }));
  await waitFor(() => expect(writeText).toHaveBeenCalledWith("devbox:/"));
});

it("keeps a page reached by a Filesystem's ID on that ID when it names its view, and copies the machine form", async () => {
  const entry = `/s/${filesystemID}/projects`;
  const { router, writeText } = renderLocation({ byID: true, filesystems, id: filesystemID, locator: "file:///people/alice", machine: null, mountedAt, slug: null }, { capabilities: ["children"], entry, search: {} });

  await waitFor(() => expect(router.state.location.href).toBe(`${entry}?view=browse`));
  const trail = screen.getByRole("navigation", { name: "Path location" });
  expect(within(trail).queryByRole("link", { name: "Stable link" })).toBeNull();
  fireEvent.click(within(trail).getByRole("button", { name: "Copy path" }));
  await waitFor(() => expect(writeText).toHaveBeenCalledWith("devbox:/people/alice/projects"));
});

it("keeps the Registered paths rows of a page opened by its ID on that ID", async () => {
  const row = { storage_id: filesystemID, path: "projects/varve", registered_at: "2026-08-24T07:00:00Z", updated_at: "2026-08-24T07:00:00Z", description: null, attributes: {}, tags: {}, effective_tags: {}, observation: null, match: null };
  renderLocation({ byID: true, filesystems, id: filesystemID, locator: "file:///people/alice", machine: null, mountedAt, slug: null }, { capabilities: ["paths.sparse", "filesystems.read"], entry: `/s/${filesystemID}/projects?view=paths`, registered: [row] });

  const list = await screen.findByRole("list", { name: "Registered path list" });
  await waitFor(() => expect(within(list).getAllByRole("link").map((link) => link.getAttribute("href"))).toContain(`/s/${filesystemID}/projects/varve?view=browse`));
});

const attached = { location: "/record/inventories/run", manifest_sha256: "a".repeat(64), published_at: "2026-11-09T10:05:00Z", attached_at: "2026-11-09T10:06:00Z", refresh_from: "live", inventory_id: "inv_00000000000000000001" };
const liveRoot = { storage_id: filesystemID, path: "", registered: true, registered_at: null, description: null, attributes: {}, tags: {}, kind: "directory", exact: null, coverage: "full", stats: { bytes: 2048, count: 2, modified_at: null }, observed_at: "2026-11-10T00:00:00Z", observation_source: "live", observation_run: null, exclusions: { permission_denied: 0, nested_mount: 0, symlink: 0, budget: 0, io_error: 0 } };

/**
 * renderRoot opens a Filesystem's root with an inventory attached, its own read answering `root`,
 * or failing without it, in the view `search` names; its Overview answers `overview`, else that
 * it has no inventory.
 */
function renderRoot(root?: Record<string, unknown>, search: RecordSearch = { view: "paths" }, overview?: PathUsage) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  vi.stubGlobal("fetch", vi.fn(v1Wire(async (input: string | URL | Request) => {
    const [url] = String(input).split("?", 2);
    if (url === `/api/filesystems/id/${filesystemID}`) return Response.json({ ...filesystems[1], inventory: attached });
    if (url === `/api/storage/id/${filesystemID}/prefixes`) return root ? Response.json(root) : Response.json({ error: { code: "UNAVAILABLE", message: "the record is busy", details: {} } }, { status: 503 });
    // The inventory details read the attached inventory's ID from the storage, then that inventory.
    if (url === `/api/v1/storage/${filesystemID}`) return Response.json({ ...work, id: filesystemID, inventory_id: attached.inventory_id });
    if (url === `/api/v1/inventories/${attached.inventory_id}`) return Response.json({ ...workInUse, id: attached.inventory_id, storage_id: filesystemID });
    if (url === `/api/v1/storage/${filesystemID}/usage`) return overview ? Response.json(overview) : Response.json({ error: { code: "INVENTORY_REQUIRED", message: "no", details: {}, request_id: null } }, { status: 409 });
    return Response.json({ items: [], total: 0, next_cursor: null });
  })));
  const capabilities = ["filesystems.read", "filesystems.usage", "inventories.read", "paths.sparse", "tags.direct"];
  const location = { kind: "filesystem" as const, relativePath: "", resource: { filesystems, id: filesystemID, inventory_retention: "two", locator: "file:///people/alice", machine: null, mountedAt, slug: null } };
  const page = createRootRoute({ component: () => <LocationPage capabilities={capabilities} location={location} now={Date.now} search={search} /> });
  const router = createRouter({ routeTree: page, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><RouterProvider router={router} /></QueryClientProvider>);
}

it("says a root's inventory retention in its Details, not on the page", async () => {
  renderRoot(liveRoot);

  fireEvent.click(await screen.findByRole("button", { name: "Details" }));
  const sheet = await screen.findByRole("dialog");
  expect(within(sheet).getByText("Inventory retention").nextElementSibling?.textContent).toBe(`two. Change it with varve storage edit ${filesystemID} --inventory-retention RETENTION.`);
  expect(screen.getAllByText(/Inventory retention/)).toHaveLength(1);
});

it("opens the attached inventory's details from the header line of a root measured live, and closes them", async () => {
  renderRoot(liveRoot);

  const trigger = await screen.findByRole("button", { name: /^inventory listed / });
  expect(screen.getByLabelText("Path facts").contains(trigger)).toBe(true);
  expect(trigger.getAttribute("aria-expanded")).toBe("false");
  fireEvent.click(trigger);
  const details = await screen.findByRole("region", { name: "Inventory in use" });
  expect(details.textContent).toContain("inv_00000000000000000001");
  expect(trigger.getAttribute("aria-expanded")).toBe("true");
  fireEvent.click(trigger);
  await waitFor(() => expect(screen.queryByRole("region", { name: "Inventory in use" })).toBeNull());
});

it("says the Overview's figures in the header line while Overview is the view, and the refresh's otherwise", async () => {
  renderRoot(liveRoot, { view: "overview" });

  await waitFor(() => expect(screen.getByLabelText("Path facts").textContent).toBe("This storage has no inventory in use."));
  // Overview's measure switch follows the view tabs, at the row's end.
  const views = screen.getByRole("navigation", { name: "Location views" });
  expect(within(views.parentElement!).getByRole("group", { name: "Size or files" }).parentElement!.previousElementSibling).toBe(views);

  cleanup();
  renderRoot(liveRoot);
  await screen.findByRole("navigation", { name: "Location views" });
  expect(screen.queryByRole("group", { name: "Size or files" })).toBeNull();
  await waitFor(() => expect(screen.getByLabelText("Path facts").textContent).toMatch(/^— on disk in 2 files · observed .+ · inventory listed /));
});

it("names the Overview's inventory in the header line while Overview is the view though the root's own read fails", async () => {
  vi.spyOn(Date, "now").mockReturnValue(new Date("2026-11-10T10:05:00Z").valueOf());
  renderRoot(undefined, { view: "overview" }, rootUsage(filesystemID, { file_count: 2, size_bytes: 2048 }, "inv_00000000000000000001", attached.published_at));

  expect(await screen.findByRole("alert")).toBeTruthy();
  await waitFor(() => expect(screen.getByLabelText("Path facts").textContent).toBe("Inventory as of 1d ago · Inventory details · All inventories"));
  expect(screen.getByRole("link", { name: "All inventories" }).getAttribute("href")).toBe(`/inventories/${filesystemID}`);
});

it("keeps the inventory and All inventories reachable when the root's own read fails", async () => {
  renderRoot();

  expect(await screen.findByRole("alert")).toBeTruthy();
  expect(screen.getByRole("link", { name: "All inventories" }).getAttribute("href")).toBe(`/inventories/${filesystemID}`);
  // The inventory's own read names it once it answers, which may be after the root's failure.
  fireEvent.click(await screen.findByRole("button", { name: /^Inventory as of / }));
  expect(await screen.findByRole("region", { name: "Inventory in use" })).toBeTruthy();
});

it("gives an unregistered folder addressed by its machine its stable link behind the copy button beside its title", async () => {
  const { writeText } = renderLocation({ filesystems, id: filesystemID, locator: "file:///people/alice", machine: null, mountedAt, slug: null }, { capabilities: ["paths.sparse"] });

  await screen.findByText("This path is not registered");
  expect(screen.queryByRole("button", { name: "Details" })).toBeNull();
  // No row of its own: the title's copy button holds it.
  expect(screen.queryByText(/Stable link/)).toBeNull();
  const name = screen.getByRole("heading", { level: 1 }).parentElement!;
  fireEvent.click(within(name).getByRole("button", { name: "Copy stable link" }));
  await waitFor(() => expect(writeText).toHaveBeenCalledWith(`${window.location.origin}/s/${filesystemID}/projects`));
});
