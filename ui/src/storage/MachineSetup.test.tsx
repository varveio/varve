import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider, useRouterState } from "@tanstack/react-router";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { type ReactNode, useState } from "react";
import { afterEach, describe, expect, it, type Mock, vi } from "vitest";
import { BROWSER_CAPABILITIES } from "../app/capabilities";
import { type Machine, machineKeys } from "../api/v1/machines";
import { listStorage, type Storage, storageKeys, storageSettings } from "../api/v1/storage";
import { TooltipProvider } from "../components/ui/tooltip";
import { parseRecordSearch } from "../navigation";
import { HomePage } from "../location/LocationPage";
import { rootOnly } from "../test/fixtures/record";
import { StorageGroups } from "../test/StorageGroups";
import { archive, archiveRoot, legacyWire, page, record, work } from "../test/v1";
import { MachineSetup, MachineSetupPage } from "./MachineSetup";
import { StoragePage } from "./StoragePage";

/** MachineMount is a mount as the old mounts route answered it, which legacyWire translates. */
type MachineMount = { path: string; [member: string]: unknown };

/** server is the fake of the old routes the last stubFetch put behind legacyWire, for a test to read or change. */
let server: Mock<Parameters<typeof legacyWire>[0]>;

/** stubFetch fakes the server with `old`, its old routes, which legacyWire answers the v1 calls through. */
function stubFetch(old: typeof server) {
  server = old;
  vi.stubGlobal("fetch", legacyWire(old));
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const GiB = 1024 ** 3;

function mount(path: string, overrides: Partial<MachineMount> = {}): MachineMount {
  return { path, locator: `file://${path}`, source: "/dev/vdb1", fstype: "btrfs", kind: "local", suggestion: "ticked", mounts_left_out: 0, container_root: false, ...overrides };
}

/**
 * proposal is a devcontainer's: the home volume is already added and is a Docker volume, a
 * Docker volume sits inside it and another inside /projects, and one entry is under an
 * entry that is not listed.
 */
const proposal: MachineMount[] = [
  mount("/", { source: "overlay", fstype: "overlay", container_root: true, mounts_left_out: 2 }),
  mount("/data/resident", { docker_volume: "example_home", under: "/", mounts_left_out: 3, filesystem: { id: "fs_00000000000000000009", slug: null } }),
  mount("/data/resident/.auth", { under: "/data/resident", kind: "host_share", fstype: "virtiofs", source: "mac", suggestion: "unticked" }),
  mount("/data/resident/.packages", { docker_volume: "example_package-build", under: "/data/resident", suggestion: "unticked", counted_in: "/data/resident" }),
  mount("/projects", { under: "/", kind: "host_share", fstype: "virtiofs", source: "mac" }),
  mount("/projects/app/node_modules", { under: "/projects" }),
  mount("/media/usb", { under: "/media", capacity: { total_bytes: 64 * GiB, free_bytes: 20 * GiB, available_bytes: 16 * GiB } }),
];

const hidden = mount("/boot", { suggestion: "hidden", fstype: "ext4" });

type Reply = { status?: number; body: unknown };

type InventoryRead = { status: string; entries?: number; bytes?: number; error_reason?: string; in_use?: boolean | null };

type Stub = {
  /** A Filesystem's reply by locator; others are created without a slug. */
  filesystems?: Record<string, Reply>;
  /** The reply to an add with new_id by locator; others are created. */
  retries?: Record<string, Reply>;
  /** An inventory request's reply by its path; others start an inventory. */
  inventories?: Record<string, Reply>;
  /** The reads of a Filesystem's inventory by Filesystem ID, in turn; the last repeats. Unlisted, it is completed. */
  reads?: Record<string, InventoryRead[]>;
  /** A refresh's reply by its path; others measure 12 GiB in 34 files. */
  refreshes?: Record<string, Reply>;
  items?: MachineMount[];
  /** Which reads of the proposal fail: those with the hidden mounts, or every read after the first. */
  mountsFail?: "hidden" | "later";
  /** Every read of the proposal after the first waits until the test answers it in `held`. */
  holdMounts?: boolean;
  /** The locator of a Mac's boot Data volume, whose Filesystem is created with its verified boot volume group. */
  boot?: string;
};

/** HeldRead is a read of the proposal the test answers, with the proposal or a failure. */
type HeldRead = { url: string; answered: boolean; answer(ok: boolean): void };

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
const refusal = (code: string, message: string, details: Record<string, unknown> = {}) => ({ error: { code, message, details } });
const fsID = (n: number) => `fs_0000000000000000000${n}`;
const refreshPath = (n: number) => `/api/storage/id/${fsID(n)}/refresh`;
const measured = (bytes: number | null, count: number, allocated_bytes: number | null = null): Reply => ({ body: { unchanged_samples: [], scope: { path: "", stats: { bytes, allocated_bytes, count, modified_at: null } } } });

/**
 * stubAPI answers the proposal, the storage lists, inventories and refreshes, and records each
 * POST by path and body. Filesystems are numbered in the order they are created. A refresh of
 * a Filesystem whose inventory was last read still active is refused, so a refresh that starts
 * before the listing ends fails the test. The Filesystems list answers those created.
 */
function stubAPI({ filesystems = {}, retries = {}, inventories = {}, reads = {}, refreshes = {}, items = proposal, mountsFail, holdMounts = false, boot }: Stub = {}) {
  const posts: { path: string; body: { locator?: string; slug?: string; from?: string; path?: string; write_marker?: boolean; mount_only?: boolean; new_id?: boolean; expect_marker_id?: string; expect_inventory_id?: string } }[] = [];
  const mountReads: string[] = [];
  const held: HeldRead[] = [];
  const lastStatus: Record<string, string> = {};
  const created: Record<string, unknown>[] = [];
  let next = 1;
  stubFetch(vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (url.startsWith("/api/machine/mounts")) {
      mountReads.push(url);
      const failure = () => json(refusal("UNAVAILABLE", "the mount table could not be read"), 503);
      const success = () => json({ items: url.endsWith("all=true") ? [...items, hidden] : items });
      if (holdMounts && mountReads.length > 1) {
        return new Promise<Response>((resolve) => {
          const read: HeldRead = { url, answered: false, answer: (ok) => { read.answered = true; resolve(ok ? success() : failure()); } };
          held.push(read);
        });
      }
      if ((mountsFail === "hidden" && url.endsWith("all=true")) || (mountsFail === "later" && mountReads.length > 1)) return failure();
      return success();
    }
    const inventory = /^\/api\/storage\/id\/([^/]+)\/inventories\/([^/]+)$/.exec(url);
    if (inventory) {
      const script = reads[inventory[1]] ?? [{ status: "completed" }];
      const read = script.length > 1 ? script.shift()! : script[0];
      lastStatus[inventory[1]] = read.status;
      const progress = read.entries === undefined ? null : { phase: "listing", entries_listed: read.entries, entries_retained: null, object_bytes_listed: read.bytes ?? null, as_of: "2026-11-23T10:00:00Z" };
      // A completed listing is in use unless the read says otherwise.
      const inUse = read.in_use === undefined ? (read.status === "completed" ? true : null) : read.in_use;
      return json({ id: inventory[2], status: read.status, progress, error_reason: read.error_reason ?? null, in_use: inUse, use_error: null });
    }
    if (init?.method === "POST") {
      const body = JSON.parse(String(init.body));
      posts.push({ path: url, body });
      if (url === "/api/filesystems") {
        const reply = body.new_id ? retries[body.locator] : filesystems[body.locator];
        if (reply) return json(reply.body, reply.status);
        const group = body.locator === boot ? { firmlinks: [{ machine_path: "/Users", filesystem_path: "Users" }] } : null;
        const filesystem = { id: fsID(next++), slug: body.slug ?? null, locator: body.locator, boot_volume_group: group };
        created.push(filesystem);
        return json({ filesystem, created: true });
      }
      if (url.endsWith("/refresh")) {
        if (lastStatus[url.split("/")[4]] !== "completed") return json(refusal("INVENTORY_ACTIVE", "refresh before the listing ended"), 409);
        if (refreshes[url]) return json(refreshes[url].body, refreshes[url].status);
        return json({ scope: { path: "", stats: { bytes: 12 * GiB, count: 34, modified_at: null } }, updated_prefix_count: 1, unchanged_prefix_count: 0, unchanged_samples: [] });
      }
      const reply = inventories[url];
      if (reply) return json(reply.body, reply.status);
      return json({ inventory: { id: `inv_${url.split("/")[4]}`, status: "requested", progress: null }, created: true });
    }
    if (url === "/api/filesystems") return json({ items: created, total: created.length, next_cursor: null });
    return json({ items: [], total: 0, next_cursor: null });
  }));
  return { held, posts, reads: mountReads };
}

function renderWith(component: () => ReactNode, entry: string, queries: { staleTime?: number } = {}) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: vi.fn() });
  const rootRoute = createRootRoute({ component });
  const router = createRouter({ routeTree: rootRoute, history: createMemoryHistory({ initialEntries: [entry] }) });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, ...queries } } });
  render(<QueryClientProvider client={client}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);
  return { client, router };
}

const renderPage = () => renderWith(MachineSetupPage, "/setup");

/** Reopenable is the setup with a button that closes it and opens it again, as the home does. */
function Reopenable() {
  const [open, setOpen] = useState(true);
  return <>
    <button onClick={() => setOpen(!open)} type="button">{open ? "Close setup" : "Open setup"}</button>
    {open && <MachineSetup />}
  </>;
}

const checkbox = (title: string) => screen.getByRole("checkbox", { name: title }) as HTMLInputElement;
/** rowOf is the list item of the entry titled `title`, in the tick list or the result. */
const rowOf = (title: string) => screen.getByText(title, { selector: ".setup-title" }).closest("li") as HTMLElement;
const creates = (posts: ReturnType<typeof stubAPI>["posts"]) => posts.filter((post) => post.path === "/api/filesystems");
const refreshCalls = (posts: ReturnType<typeof stubAPI>["posts"]) => posts.filter((post) => post.path.endsWith("/refresh"));
/** enabledScan is the Scan button when it can be pressed. */
const enabledScan = () => screen.queryAllByRole("button", { name: /^Scan \d/ }).find((button) => !(button as HTMLButtonElement).disabled);
const result = () => screen.findByText(/^Varve (scanned|could not scan|started listing)/, {}, { timeout: 5000 });
/** openRow opens the details of the row titled `title`, when they are closed. */
async function openRow(title: string) {
  const button = screen.getByRole("button", { name: `Details for ${title}` });
  if (button.getAttribute("aria-expanded") !== "true") await userEvent.click(button);
}
/** lineIn is the line (a paragraph) inside `container` whose whole text matches, monospace parts included. */
const lineIn = (container: HTMLElement, text: RegExp) => within(container).getByText((_, element) => element?.tagName === "P" && text.test(element.textContent ?? ""));
/** showOthers reveals the left-out rows. */
const showOthers = async () => userEvent.click(await screen.findByRole("button", { name: /^Show \d+ other places?$/ }));
/** placeTitles are the titles of the rows the list shows, in order. */
const placeTitles = () => [...screen.getByRole("list", { name: "Places to scan" }).querySelectorAll(":scope > li > .setup-row .setup-title")].map((title) => title.textContent);

describe("MachineSetupPage", () => {
  it("puts unticked disks in their own rows after the recommended places", async () => {
    stubAPI({ items: [
      mount("/archive", { suggestion: "unticked" }),
      mount("/data"),
      mount("/data/disk", { under: "/data", suggestion: "unticked" }),
      mount("/work"),
    ] });
    renderPage();

    await screen.findByRole("checkbox", { name: "/data" });
    expect(placeTitles()).toEqual(["/data", "/work", "/archive", "/data/disk"]);
    expect(checkbox("/archive").checked).toBe(false);
    expect(checkbox("/data/disk").checked).toBe(false);
    await openRow("/data");
    expect(screen.queryByRole("checkbox", { name: "disk" })).toBeNull();
  });

  it("keeps the hidden places switch available when it reveals a boot mount", async () => {
    stubAPI({ items: [mount("/data"), mount("/media/usb", { suggestion: "unticked" })] });
    renderPage();

    await screen.findByRole("checkbox", { name: "/data" });
    expect(checkbox("/media/usb").checked).toBe(false);
    expect(screen.queryByRole("checkbox", { name: "/boot" })).toBeNull();

    const toggle = "Show places usually hidden from this list";
    await userEvent.click(checkbox(toggle));
    expect((await screen.findByRole<HTMLInputElement>("checkbox", { name: "/boot" })).checked).toBe(false);
    expect(checkbox(toggle).checked).toBe(true);

    await userEvent.click(checkbox(toggle));
    expect(checkbox(toggle).checked).toBe(false);
    await waitFor(() => expect(screen.queryByRole("checkbox", { name: "/boot" })).toBeNull());
  });

  it("shows a second Windows drive unticked when the server proposes one", async () => {
    stubAPI({ items: [
      mount("C:\\", { fstype: "ntfs" }),
      mount("D:\\", { fstype: "ntfs", suggestion: "unticked" }),
    ] });
    renderPage();

    await screen.findByRole("checkbox", { name: "C:\\" });
    expect(placeTitles()).toEqual(["C:\\", "D:\\"]);
    expect(checkbox("C:\\").checked).toBe(true);
    expect(checkbox("D:\\").checked).toBe(false);
  });

  it("keeps shares and Docker volumes in other places and boot mounts behind their own toggle", async () => {
    stubAPI({ items: [
      mount("/data"),
      mount("/media/cache", { docker_volume: "build-cache", suggestion: "unticked" }),
      mount("/mnt/nas", { kind: "network", suggestion: "unticked" }),
    ] });
    renderPage();

    await screen.findByRole("checkbox", { name: "/data" });
    expect(placeTitles()).toEqual(["/data"]);
    await userEvent.click(screen.getByRole("button", { name: "Show 2 other places" }));
    expect(checkbox("/mnt/nas").checked).toBe(false);
    expect(checkbox("/media/cache").checked).toBe(false);
    expect(screen.queryByRole("checkbox", { name: "/boot" })).toBeNull();
    await userEvent.click(screen.getByRole("checkbox", { name: "Show places usually hidden from this list" }));
    expect((await screen.findByRole<HTMLInputElement>("checkbox", { name: "/boot" })).checked).toBe(false);
    await userEvent.click(screen.getByRole("button", { name: "Hide unselected places" }));
    expect(placeTitles()).toEqual(["/data"]);
  });

  it("ticks the recommended root, says what Scan will do, and sends nothing before Scan is pressed", async () => {
    stubAPI({ items: [mount("/", { kind: "host_share", marker_suggestion: "ticked" }), mount("/mnt/nas", { kind: "network", suggestion: "unticked" })] });
    const requests = vi.spyOn(globalThis, "fetch");
    renderPage();

    const root = await screen.findByRole("checkbox", { name: "/" }) as HTMLInputElement;
    expect(root.checked).toBe(true);
    expect(within(rowOf("/")).getByText("Recommended")).toBeTruthy();
    expect(screen.queryByRole("checkbox", { name: "/mnt/nas" })).toBeNull();
    const scan = screen.getByRole("button", { name: "Scan 1 place" }) as HTMLButtonElement;
    expect(scan.disabled).toBe(false);
    expect(screen.getByText("Scans 1 place: reads file names and sizes, writes nothing.")).toBeTruthy();

    // The marker sentence comes only with the marker box, which never starts ticked.
    await openRow("/");
    const marker = within(rowOf("/")).getByRole("checkbox", { name: /varveio-fs/ }) as HTMLInputElement;
    expect(marker.checked).toBe(false);
    await userEvent.click(marker);
    expect(screen.getByText("Scans 1 place: reads file names and sizes, and writes 1 marker (.varveio-fs), nothing else.")).toBeTruthy();

    await userEvent.click(root);
    expect((screen.getByRole("button", { name: "Scan 0 places" }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.queryByText(/^Scans /)).toBeNull();
    expect(requests.mock.calls.filter(([, init]) => init?.method === "POST")).toEqual([]);
  });

  it("lists places, not mounts: one row per place, the entries inside folded into its details", async () => {
    stubAPI();
    renderPage();

    await screen.findByRole("checkbox", { name: "/" });
    // An entry under one that is not listed stands on its own; `/` holds nothing.
    expect(placeTitles()).toEqual(["/", "/data/resident", "/projects", "/media/usb"]);
    expect(checkbox("/").checked).toBe(true);
    expect(within(rowOf("/")).getByText("This container's own files")).toBeTruthy();
    expect(within(rowOf("/projects")).getByText("Folder shared from the host · Includes 1 volume that Varve will scan separately")).toBeTruthy();
    // What is inside a place is in its details, one click away.
    expect(screen.queryByRole("checkbox", { name: "app/node_modules" })).toBeNull();
    expect(screen.queryByText(/lost when the container is rebuilt/)).toBeNull();

    await openRow("/");
    expect(lineIn(rowOf("/"), /^overlay · lost when the container is rebuilt · its scan skips 2 nested mounts$/)).toBeTruthy();
    await openRow("/projects");
    expect(checkbox("app/node_modules").checked).toBe(true);
    expect(within(rowOf("app/node_modules")).getByText("Recommended")).toBeTruthy();
    expect(within(rowOf("app/node_modules")).getByText(/scanned separately/)).toBeTruthy();
    await openRow("/media/usb");
    expect(within(rowOf("/media/usb")).getByText(/16 GiB free of 64 GiB/)).toBeTruthy();
    await openRow("/data/resident");
    expect(checkbox(".auth").checked).toBe(false);
    expect(checkbox(".packages").checked).toBe(false);
    expect(within(rowOf(".packages")).getAllByText(/already counted in/)[0].textContent).toContain("/data/resident");
    // The page gives no entry a slug, so none says what it will be added as.
    expect(screen.queryByText(/Will be added as/)).toBeNull();
    expect(screen.getByText("Reads names, sizes and dates, never file contents. By default, Varve keeps the inventory in use and the one it replaced for each Filesystem.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Scan 3 places" })).toBeTruthy();
  });

  it("describes a checkbox by its entry's facts when the mount path has a space", async () => {
    stubAPI({ items: [mount("/media/usb stick")] });
    renderPage();

    const tick = await screen.findByRole("checkbox", { name: "/media/usb stick" });
    const ids = tick.getAttribute("aria-describedby")!.split(/\s+/);
    expect(ids.map((id) => document.getElementById(id)?.textContent)).toEqual([expect.stringContaining("Local disk")]);
  });

  it("names a Docker volume in a note, never in the title or the request", async () => {
    const { posts } = stubAPI();
    renderPage();

    // The home volume keeps its path as its title, though it is a Docker volume.
    expect(await screen.findByText("/data/resident", { selector: ".setup-title" })).toBeTruthy();
    await openRow("/data/resident");
    expect(within(rowOf(".packages")).getByText("Docker volume")).toBeTruthy();
    // A child's technical facts are on its own line inside the parent's details.
    expect(lineIn(rowOf(".packages"), /^btrfs · volume example_package-build · already counted in \/data\/resident$/)).toBeTruthy();
    expect(screen.queryByText("example_package-build", { selector: ".setup-title" })).toBeNull();

    await userEvent.click(checkbox(".packages"));
    await userEvent.click(screen.getByRole("button", { name: "Scan 4 places" }));
    await result();
    expect(creates(posts).find((post) => post.body.locator === "file:///data/resident/.packages")?.body).toEqual({ locator: "file:///data/resident/.packages", mount_only: true });
  });

  it("shows an entry already added as a link to its Filesystem by ID, with no checkbox", async () => {
    stubAPI();
    renderPage();

    await screen.findByRole("checkbox", { name: "/" });
    expect(screen.queryByRole("checkbox", { name: "/data/resident" })).toBeNull();
    expect(within(rowOf("/data/resident")).getAllByRole("link", { name: "Added" })[0].getAttribute("href")).toBe("/s/fs_00000000000000000009");
  });

  it("links an entry already added by its slug once the storage list holds it", async () => {
    stubAPI();
    const answer = server;
    const stubbed = answer.getMockImplementation()!;
    const devbox = { id: "mch_00000000000000000000", name: "devbox" };
    answer.mockImplementation(async (input, init) => String(input) === "/api/filesystems"
      ? json(page([{ id: "fs_00000000000000000009", slug: "home", locator: "file:///data/resident", machine: devbox }]))
      : String(input) === "/api/machines"
        ? json(page([devbox]))
        : stubbed(input, init));
    renderPage();

    await screen.findByRole("checkbox", { name: "/" });
    await waitFor(() => expect(within(rowOf("/data/resident")).getAllByRole("link", { name: "Added" })[0].getAttribute("href")).toBe("/s/home"));
  });

  it("adds, lists and measures the ticked entries only, in list order, each by its mount point alone, refused if it is no longer a mount", async () => {
    const { posts } = stubAPI();
    renderPage();

    await userEvent.click(await screen.findByRole("checkbox", { name: "/media/usb" }));
    await openRow("/data/resident");
    await userEvent.click(checkbox(".packages"));
    await userEvent.click(screen.getByRole("button", { name: "Scan 3 places" }));

    // No listing reported a count, so the sentence gives none rather than "0 entries".
    expect((await result()).textContent).toMatch(/^Varve scanned 3 places in /);
    expect(posts.filter((post) => !post.path.endsWith("/refresh"))).toEqual([
      { path: "/api/filesystems", body: { locator: "file:///", mount_only: true } },
      { path: `/api/storage/id/${fsID(1)}/inventories`, body: {} },
      { path: "/api/filesystems", body: { locator: "file:///data/resident/.packages", mount_only: true } },
      { path: `/api/storage/id/${fsID(2)}/inventories`, body: {} },
      { path: "/api/filesystems", body: { locator: "file:///projects", mount_only: true } },
      { path: `/api/storage/id/${fsID(3)}/inventories`, body: {} },
      { path: "/api/filesystems", body: { locator: "file:///projects/app/node_modules", mount_only: true } },
      { path: `/api/storage/id/${fsID(4)}/inventories`, body: {} },
    ]);
    expect(refreshCalls(posts).map((post) => post.path).sort()).toEqual([1, 2, 3, 4].map(refreshPath));
    // Each scan shows its own size, labelled as this place's own when scans inside it are with
    // it; separate scans are never added up, and no row shows an ID.
    expect(within(rowOf("/projects")).getByText("34 files here · — on disk")).toBeTruthy();
    expect(within(rowOf("/projects")).getByText("1 finished")).toBeTruthy();
    // A place that is not scanned itself shows the scan inside it, never a state of its own.
    expect(within(rowOf("/data/resident")).getByText("1 scan inside · 1 finished")).toBeTruthy();
    expect(within(rowOf("/data/resident")).queryByText(/GiB/)).toBeNull();
    expect(screen.queryByText(/fs_0/)).toBeNull();
    await openRow("/projects");
    expect(within(rowOf("app/node_modules")).getByText("34 files · — on disk")).toBeTruthy();
    expect(within(rowOf("app/node_modules")).getByRole("link", { name: "app/node_modules" }).getAttribute("href")).toBe(`/s/${fsID(4)}`);
    await openRow("/data/resident");
    expect(within(rowOf(".packages")).getByRole("link", { name: ".packages" }).getAttribute("href")).toBe(`/s/${fsID(2)}`);
    // A row's title is its path when the proposal names it nothing else, a link to it by its ID.
    expect(screen.getByRole("link", { name: "/projects" }).getAttribute("href")).toBe(`/s/${fsID(3)}`);
  });

  it("places the first Filesystem on this machine, though the record had no machine until it was added", async () => {
    const machine = { id: "mch_00000000000000000000", name: "devbox" };
    const { posts } = stubAPI({ items: [mount("/data")] });
    const added = () => creates(posts).length > 0;
    const answer = server;
    stubFetch(vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input).split("?", 1)[0];
      if (url === "/api/machine") return json(added() ? machine : { id: null, name: null });
      if (url === "/api/filesystems" && init?.method !== "POST") {
        const items = added() ? [{ id: fsID(1), slug: null, locator: "file:///data", machine }] : [];
        return json({ items, total: items.length, next_cursor: null });
      }
      if (url === "/api/machines") return json({ items: added() ? [machine] : [], total: added() ? 1 : 0, next_cursor: null });
      return answer(input, init);
    }));
    renderWith(() => <><MachineSetupPage /><StorageGroups /></>, "/setup");

    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));
    await result();

    expect(within(await screen.findByRole("list", { name: "devbox (this machine)" })).getByText(fsID(1))).toBeTruthy();
    expect(screen.queryByRole("list", { name: "devbox" })).toBeNull();
  });

  it("shows one strip summed over the running listings, then measures each only once it has ended", async () => {
    stubAPI({
      items: [mount("/one"), mount("/two")],
      reads: {
        [fsID(1)]: [{ status: "running", entries: 1000, bytes: GiB }, { status: "completed", entries: 1500, bytes: GiB }],
        [fsID(2)]: [{ status: "running", entries: 2000, bytes: 2 * GiB }, { status: "running", entries: 2500, bytes: 2 * GiB }, { status: "completed", entries: 2500, bytes: 2 * GiB }],
      },
    });
    function holdRead() {
      let arrive!: (url: string) => void;
      let release!: () => void;
      const arrived = new Promise<string>((resolve) => { arrive = resolve; });
      const released = new Promise<void>((resolve) => { release = resolve; });
      return { arrive, arrived, release, released };
    }

    const oneCompletion = holdRead();
    const twoSample = holdRead();
    const twoCompletion = holdRead();
    const oneInventory = `/api/storage/id/${fsID(1)}/inventories/inv_${fsID(1)}`;
    const twoInventory = `/api/storage/id/${fsID(2)}/inventories/inv_${fsID(2)}`;
    const reads = new Map([
      [oneInventory, [undefined, oneCompletion]],
      [twoInventory, [undefined, twoSample, twoCompletion]],
    ]);
    const answer = server;
    stubFetch(vi.fn(async (input, init) => {
      const url = String(input);
      const held = reads.get(url)?.shift();
      if (held) {
        held.arrive(url);
        await held.released;
      }
      return answer(input, init);
    }));
    const requests = vi.spyOn(globalThis, "fetch");
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 2 places" }));

    const strip = await screen.findByRole("region", { name: "Scan progress" });
    expect(await oneCompletion.arrived).toBe(oneInventory);
    expect(await twoSample.arrived).toBe(twoInventory);
    // While it runs, the strip replaces Scan and the checkboxes.
    expect(screen.queryByRole("button", { name: /Scan/ })).toBeNull();
    expect(screen.queryByRole("checkbox")).toBeNull();
    // One line beside the bar; the summed figures wait under Scan details.
    await waitFor(() => expect(within(strip).getByText("0 of 2 places done")).toBeTruthy());
    expect(within(strip).getByText(/^3,000 items listed across scans · — on disk · [0-9.]+s elapsed/).closest("details")?.open).toBe(false);
    expect(lineIn(rowOf("/two"), /^Reading · 2,000 items · — on disk so far · 0:0\d$/)).toBeTruthy();
    // One plain bar with one fill as far as the places done, none yet, and the band moving while places run.
    const bar = () => strip.querySelector(".scan-progress-bar") as HTMLElement;
    const fill = () => strip.querySelectorAll(".scan-progress-bar > *");
    expect(strip.querySelectorAll(".scan-progress-bar")).toHaveLength(1);
    expect(bar().className).toBe("scan-progress-bar scan-progress-running");
    expect(fill()).toHaveLength(1);
    expect((fill()[0] as HTMLElement).style.width).toBe("0%");

    twoSample.release();
    await within(strip).findByText(/^3,500 items listed across scans/);
    oneCompletion.release();

    await waitFor(() => expect(within(strip).getByText("1 of 2 places done")).toBeTruthy(), { timeout: 4000 });
    expect(within(strip).getByText(/^4,000 items listed across scans/)).toBeTruthy();
    expect(fill()).toHaveLength(1);
    expect(fill()[0].className).toBe("scan-progress-fill");
    expect((fill()[0] as HTMLElement).style.width).toBe("50%");
    // The band starts where the fill ends.
    expect(bar().style.getPropertyValue("--scan-filled")).toBe("50%");
    expect(bar().className).toBe("scan-progress-bar scan-progress-running");
    expect(within(rowOf("/one")).getByText("Done")).toBeTruthy();

    expect(await twoCompletion.arrived).toBe(twoInventory);
    twoCompletion.release();

    // A last progress sample is not a final count, so the result gives none.
    expect((await result()).textContent).toMatch(/^Varve scanned 2 places in [0-9.]+s\.$/);
    // Each root is read once its own listing is in use.
    const rootReads = requests.mock.calls.filter(([url]) => String(url).endsWith("/path?path="));
    expect(rootReads.map(([url, request]) => [url, request?.method ?? "GET", request?.body])).toEqual([
      [`/api/v1/storage/${fsID(1)}/path?path=`, "GET", undefined],
      [`/api/v1/storage/${fsID(2)}/path?path=`, "GET", undefined],
    ]);
  }, 10_000);

  it("sums the space on disk of the running listings beside their apparent size when each reports one", async () => {
    stubAPI({
      items: [mount("/one"), mount("/two")],
      reads: {
        [fsID(1)]: [{ status: "running", entries: 1000, bytes: GiB }],
        [fsID(2)]: [{ status: "running", entries: 2000, bytes: 2 * GiB }],
      },
    });
    // The old routes report no space on disk, so each listing's progress is given its own here.
    const allocated: Record<string, number> = { [fsID(1)]: 512 * 1024 ** 2, [fsID(2)]: GiB };
    const wire = globalThis.fetch;
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      const response = await wire(input, init);
      if (!/^\/api\/v1\/inventories\//.test(String(input)) || !response.ok) return response;

      const inventory = await response.json();
      return Response.json({ ...inventory, progress: inventory.progress && { ...inventory.progress, allocated_bytes: allocated[inventory.storage_id] } });
    });
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 2 places" }));

    const strip = await screen.findByRole("region", { name: "Scan progress" });
    const details = within(strip).getByText("Scan details").closest("details") as HTMLElement;
    await waitFor(() => expect(within(details).getByText(/^3,000 items listed across scans · 1\.5 GiB on disk · [0-9.]+s elapsed/)).toBeTruthy());
    expect(within(details).getByText(/^3,000 items listed across scans/).getAttribute("title")).toBe("On disk: 1.5 GiB · Apparent size: 3.0 GiB");
  });

  it("ends with the scanned places largest first, scans inside behind the chevron, what was not read beside the size, and the failures on their rows", async () => {
    stubAPI({
      items: [mount("/small"), mount("/big"), mount("/big/inner", { under: "/big" }), mount("/unread"), mount("/bad")],
      reads: { [fsID(4)]: [{ status: "completed", entries: 5000 }] },
      filesystems: { "file:///bad": { status: 409, body: refusal("STORAGE_CONFLICT", "locator \"file:///bad\" is already used") } },
      refreshes: {
        [refreshPath(1)]: measured(GiB, 10, GiB),
        [refreshPath(2)]: measured(10 * GiB, 90, 10 * GiB),
        [refreshPath(3)]: measured(3 * GiB, 5, 3 * GiB),
        [refreshPath(4)]: { body: { unchanged_samples: [], scope: { path: "", coverage: "truncated", stats: { bytes: 2 * GiB, allocated_bytes: 2 * GiB, count: 40, modified_at: null }, exclusions: { permission_denied: 17, nested_mount: 0, symlink: 0, budget: 0, io_error: 0 } } } },
      },
    });
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 4 places" }));

    expect((await result()).textContent).toMatch(/^Varve scanned 3 places in /);
    expect(screen.queryByText(/no total yet/)).toBeNull();
    expect(screen.getByText("One could not be scanned; see why below.")).toBeTruthy();
    const scanned = screen.getByRole("list", { name: "Scanned places" });
    expect([...scanned.querySelectorAll(":scope > li > .setup-result .setup-title")].map((title) => title.textContent)).toEqual(["/big", "/unread", "/small", "/bad"]);
    expect(within(rowOf("/big")).getByText("90 files here · 10 GiB on disk")).toBeTruthy();
    expect(screen.queryByText("inner")).toBeNull();
    await openRow("/big");
    expect(rowOf("/big").contains(rowOf("inner"))).toBe(true);
    expect(within(rowOf("inner")).getByText("5 files · 3.0 GiB on disk")).toBeTruthy();
    // A listing that could not read some entries is measured all the same, its gaps beside the size.
    expect(within(rowOf("/unread")).getByText("40 files · 2.0 GiB on disk")).toBeTruthy();
    expect(lineIn(rowOf("/unread"), /^Couldn't open 17 entries; sizes leave them out\.$/)).toBeTruthy();
    expect(within(rowOf("/unread")).queryByText("Failed")).toBeNull();
    expect(within(rowOf("/bad")).getByText("Not added: The record already has this storage. (STORAGE_CONFLICT)")).toBeTruthy();
    expect(rowOf("/bad").textContent).not.toContain("is already used");
    expect(within(rowOf("/bad")).getByText("Failed")).toBeTruthy();

    await userEvent.click(screen.getByRole("button", { name: "Scan more" }));
    expect(await screen.findByRole("checkbox", { name: "/bad" })).toBeTruthy();
    expect((screen.getByRole("button", { name: "Scan 1 place" }) as HTMLButtonElement).disabled).toBe(false);
    // The proposal still offers what this page added; the page does not.
    expect(screen.queryByRole("checkbox", { name: "/big" })).toBeNull();
    expect(within(rowOf("/big")).getAllByRole("link", { name: "Added" })[0].getAttribute("href")).toBe(`/s/${fsID(2)}`);
  });

  it("after a scan, offers nothing to tick until a fresh proposal has loaded", async () => {
    stubAPI({ items: [mount("/data"), mount("/other", { suggestion: "unticked" })], mountsFail: "later" });
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));
    await result();
    await userEvent.click(screen.getByRole("button", { name: "Scan more" }));

    expect(await screen.findByText(/the mount table could not be read/)).toBeTruthy();
    expect(screen.queryByRole("checkbox", { name: "/other" })).toBeNull();
    expect(screen.queryByRole("checkbox", { name: "/data" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Scan \d/ })).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText(/the mount table could not be read/)).toBeTruthy();
    expect(screen.queryByRole("checkbox", { name: "/other" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Scan \d/ })).toBeNull();
  });

  it("never offers a proposal an earlier visit left in the cache after a scan, while the fresh read is pending", async () => {
    const { held, posts } = stubAPI({ items: [mount("/data"), mount("/other", { suggestion: "unticked" })], holdMounts: true });
    // The app's queries stay fresh for 15 s, so a proposal read by the first visit is still cached.
    renderWith(Reopenable, "/setup", { staleTime: 15_000 });
    await screen.findByRole("checkbox", { name: "/other" });

    await userEvent.click(screen.getByRole("button", { name: "Close setup" }));
    await userEvent.click(screen.getByRole("button", { name: "Open setup" }));
    await waitFor(() => expect(held.length > 0 || screen.queryByRole("button", { name: "Scan 1 place" }) !== null).toBe(true));
    for (const read of held) read.answer(true);
    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));
    await result();

    await userEvent.click(screen.getByRole("button", { name: "Scan more" }));
    expect(screen.queryByRole("checkbox", { name: "/other" })).toBeNull();
    expect(enabledScan()).toBeUndefined();
    expect(await screen.findByRole("status", { name: /^Reading this machine's drives and mounts/ })).toBeTruthy();

    await waitFor(() => expect(held.some((read) => !read.answered)).toBe(true));
    for (const read of held.filter((candidate) => !candidate.answered)) read.answer(true);
    await userEvent.click(await screen.findByRole("checkbox", { name: "/other" }));
    await userEvent.click(screen.getByRole("button", { name: "Scan 1 place" }));
    await waitFor(() => expect(creates(posts).map((post) => post.body.locator)).toEqual(["file:///data", "file:///other"]));
  });

  it("offers a fresh list after Scan more, though the scan began while the hidden mounts were being read", async () => {
    const { held, posts } = stubAPI({ items: [mount("/data"), mount("/other", { suggestion: "unticked" })], holdMounts: true });
    renderPage();
    await screen.findByRole("button", { name: "Scan 1 place" });

    await userEvent.click(screen.getByLabelText("Show places usually hidden from this list"));
    await waitFor(() => expect(held.some((read) => read.url.endsWith("all=true"))).toBe(true));
    const beforeScan = held.find((read) => read.url.endsWith("all=true"))!;
    await userEvent.click(screen.getByRole("button", { name: "Scan 1 place" }));
    await result();
    await userEvent.click(screen.getByRole("button", { name: "Scan more" }));

    // The read started before the scan answers; nothing from it can be ticked or scanned.
    beforeScan.answer(true);
    expect(await screen.findByRole("status", { name: /^Reading this machine's drives and mounts/ })).toBeTruthy();
    expect(screen.queryByRole("checkbox", { name: "/other" })).toBeNull();
    expect(enabledScan()).toBeUndefined();
    expect(creates(posts)).toHaveLength(1);

    // Every read still pending answers; the page then offers the fresh list.
    await waitFor(() => {
      for (const read of held.filter((candidate) => !candidate.answered)) read.answer(true);
      expect(screen.getByRole("checkbox", { name: "/other" })).toBeTruthy();
    });
    await userEvent.click(checkbox("/other"));
    expect(screen.getByRole("checkbox", { name: "/boot" })).toBeTruthy();
    // What this page added stays added, whatever the fresh proposal says.
    expect(screen.queryByRole("checkbox", { name: "/data" })).toBeNull();
    expect((screen.getByRole("button", { name: "Scan 1 place" }) as HTMLButtonElement).disabled).toBe(false);
    await userEvent.click(screen.getByRole("button", { name: "Scan 1 place" }));
    await waitFor(() => expect(creates(posts).map((post) => post.body.locator)).toEqual(["file:///data", "file:///other"]));
  });

  it("ranks the scanned places and draws their bars by the space on disk their rows show, not by length", async () => {
    stubAPI({ items: [mount("/long"), mount("/wide"), mount("/empty")], refreshes: { [refreshPath(1)]: measured(10 * GiB, 10, GiB), [refreshPath(2)]: measured(GiB, 10, 4 * GiB), [refreshPath(3)]: measured(0, 0, 0) } });
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 3 places" }));

    await result();
    const scanned = screen.getByRole("list", { name: "Scanned places" });
    expect([...scanned.querySelectorAll(":scope > li > .setup-result .setup-title")].map((title) => title.textContent)).toEqual(["/wide", "/long", "/empty"]);
    // An empty place draws no fill.
    expect(["/wide", "/long", "/empty"].map((path) => (rowOf(path).querySelector(".setup-result-bar > span") as HTMLElement | null)?.style.width)).toEqual(["100%", "25%", "0%"]);
  });

  it("calls a root with space on disk and no length measured", async () => {
    stubAPI({ items: [mount("/data")], refreshes: { [refreshPath(1)]: measured(null, 3, GiB) } });
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));

    await result();
    expect(screen.queryByText(/no total/)).toBeNull();
    expect(within(rowOf("/data")).getByText("3 files · 1.0 GiB on disk")).toBeTruthy();
  });

  it("does not call a root without figures a measurement", async () => {
    stubAPI({ items: [mount("/data")], refreshes: { [refreshPath(1)]: { body: { unchanged_samples: [], scope: { path: "", stats: null } } } } });
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));

    expect((await result()).textContent).toMatch(/^Varve scanned 1 place in /);
    expect(screen.getByText("One was listed to the end, but no total is available for it yet; its sizes are in its Overview.")).toBeTruthy();
    expect(within(rowOf("/data")).getByText(/^Listed · no total yet/)).toBeTruthy();
    expect(within(rowOf("/data")).queryByText(/ in \d+ files/)).toBeNull();
  });

  it("shows the measured root figures and counts what its listing could not read", async () => {
    const partial = {
      body: {
        unchanged_samples: [],
        scope: {
          path: "",
          coverage: "truncated",
          stats: { bytes: 4, count: 1, modified_at: null },
          exclusions: { permission_denied: 0, nested_mount: 0, symlink: 0, budget: 0, io_error: 17 },
        },
      },
    };
    stubAPI({ items: [mount("/data")], refreshes: { [refreshPath(1)]: partial } });
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));

    await result();
    expect(lines(rowOf("/data"))).toEqual([
      "1 file · — on disk",
      "Couldn't open 17 entries; sizes leave them out.",
    ]);
  });

  it("titles a macOS volume the server places under the boot disk by its own name", async () => {
    const items = [
      mount("/System/Volumes/Data", { name: "Macintosh HD", source: "/dev/disk3s5", fstype: "apfs", left_out: "sealed_system" }),
      mount("/Volumes/Media", { name: "Media", source: "/dev/disk5s1", fstype: "apfs", under: "/System/Volumes/Data" }),
    ];
    const { posts } = stubAPI({ items });
    renderPage();

    expect(await screen.findByRole("checkbox", { name: "Media" })).toBeTruthy();
    // The server places it under the boot disk, but it stands on its own as a place.
    expect(placeTitles()).toEqual(["Macintosh HD", "Media"]);

    await userEvent.click(screen.getByRole("button", { name: "Scan 2 places" }));
    await result();
    expect(creates(posts).map((post) => post.body)).toEqual([{ locator: "file:///System/Volumes/Data", mount_only: true }, { locator: "file:///Volumes/Media", mount_only: true }]);
  });

  it("fails a run whose root's recorded total cannot be read", async () => {
    stubAPI({
      items: [mount("/data")],
      refreshes: { [refreshPath(1)]: { status: 400, body: refusal("INVALID_REQUEST", "attached Swath inventory cannot feed a refresh", { reasons: ["the listing was not kept to one filesystem, so mount points in it cannot be told from the tree"] }) } },
    });
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));

    expect((await result()).textContent).toBe("Varve could not scan the place.");
    expect(within(rowOf("/data")).getByText("Failed")).toBeTruthy();
    // A failed read says a fixed sentence; the server's message is never shown.
    expect(within(rowOf("/data")).getByText(/reading its recorded total failed: Varve could not read the root's observation\./)).toBeTruthy();
    expect(rowOf("/data").textContent).not.toContain("attached Swath inventory");
  });

  it("shows a listing that failed as a failed entry, and measures nothing", async () => {
    const { posts } = stubAPI({ items: [mount("/data")], reads: { [fsID(1)]: [{ status: "failed", error_reason: "permission denied" }] } });
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));

    await result();
    // The server's message is not shown: the inventory model's sentence and the code are.
    expect(within(rowOf("/data")).getByText(/its listing did not finish: The listing failed\. \(LISTING_FAILED\)/)).toBeTruthy();
    expect(screen.queryByText(/permission denied/)).toBeNull();
    expect(refreshCalls(posts)).toEqual([]);
  });

  it("goes on after one entry fails, and says why with its step in a fixed sentence, never the server's message", async () => {
    const { posts } = stubAPI({
      filesystems: { "file:///projects": { status: 409, body: refusal("STORAGE_CONFLICT", "filesystem locator already has another slug") } },
      inventories: { [`/api/storage/id/${fsID(2)}/inventories`]: { status: 503, body: refusal("UNAVAILABLE", "the record is busy") } },
    });
    const { router } = renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 3 places" }));

    expect((await result()).textContent).toMatch(/^Varve scanned 2 places/);
    expect(screen.getByText("2 could not be scanned; see why below.")).toBeTruthy();
    expect(creates(posts).map((post) => post.body.locator)).toEqual(["file:///", "file:///projects", "file:///projects/app/node_modules", "file:///media/usb"]);
    expect(within(rowOf("/projects")).getByText("Not added: The record already has this storage. (STORAGE_CONFLICT)")).toBeTruthy();
    // A failure inside a place opens it and is counted on the row.
    expect(within(rowOf("/projects")).getByText("1 failed")).toBeTruthy();
    expect(within(rowOf("app/node_modules")).getByText(/its listing did not start/).textContent).toContain("its listing did not start: The server is unavailable. (UNAVAILABLE)");
    expect(screen.getByRole("list", { name: "Scanned places" }).textContent).not.toMatch(/filesystem locator already|the record is busy/);
    expect(within(rowOf("/media/usb")).getByText("34 files · — on disk")).toBeTruthy();
    expect(router.state.location.pathname).toBe("/setup");
  });

  it("keeps ticks when reading the hidden mounts fails, and a result when the proposal's reread fails", async () => {
    const { reads } = stubAPI({ items: [mount("/data"), mount("/other")], mountsFail: "hidden" });
    renderPage();

    await userEvent.click(await screen.findByRole("checkbox", { name: "/other" }));
    await userEvent.click(screen.getByLabelText("Show places usually hidden from this list"));

    expect(await screen.findByText(/the mount table could not be read/)).toBeTruthy();
    expect(checkbox("/other").checked).toBe(false);
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(reads.filter((url) => url.endsWith("all=true"))).toHaveLength(2));
    expect(checkbox("/other").checked).toBe(false);
    cleanup();

    stubAPI({ items: [mount("/data"), mount("/scratch")], filesystems: { "file:///scratch": { status: 409, body: refusal("SLUG_REQUIRED", "taken") } }, mountsFail: "later" });
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Scan 2 places" }));
    await result();
    // The scan's end reads the proposal again, and that read fails; the result stays.
    await waitFor(() => expect(screen.getByText("Not added: A machine, Bucket or cloud account needs a slug when its name gives none. (SLUG_REQUIRED)")).toBeTruthy());
    expect(screen.getByRole("button", { name: "Open the record" })).toBeTruthy();
  });

  it("says the marker check failed for a disk whose marker refuses the add, with the move only for a Filesystem recorded elsewhere", async () => {
    const elsewhere = { reason: "recorded_elsewhere", marker_path: "/mnt/a/.varveio-fs", marker_id: work.id, found_path: "/mnt/a", storage_id: work.id, slug: "work", machine_id: work.settings.machine_id, recorded_path: "/mnt/work" };
    const unreadable = { reason: "unreadable", marker_path: "/mnt/b/.varveio-fs", marker_id: null, found_path: "/mnt/b" };
    stubAPI({
      items: [mount("/mnt/a"), mount("/mnt/b")],
      filesystems: {
        "file:///mnt/a": { status: 409, body: refusal("MARKER_CONFLICT", "the marker names the Filesystem work", elsewhere) },
        "file:///mnt/b": { status: 409, body: refusal("MARKER_CONFLICT", "the marker could not be read", unreadable) },
      },
    });
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 2 places" }));

    await result();
    expect(within(rowOf("/mnt/a")).getByText("Not added: The marker check failed for this disk. (MARKER_CONFLICT) If this is that disk, move it: varve storage edit work --path /mnt/a")).toBeTruthy();
    expect(within(rowOf("/mnt/b")).getByText("Not added: The marker check failed for this disk. (MARKER_CONFLICT)")).toBeTruthy();
  });

  it("adds Macintosh HD and /workspaces with no slug, asks for none, and reads them back by ID", async () => {
    const items = [
      mount("/System/Volumes/Data", { name: "Macintosh HD", source: "/dev/disk3s5", fstype: "apfs", left_out: "sealed_system" }),
      mount("/workspaces"),
    ];
    const { posts } = stubAPI({ items, boot: "file:///System/Volumes/Data" });
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Scan 2 places" }));
    await result();

    const adds = creates(posts);
    expect(adds.map((post) => post.body.locator)).toEqual(["file:///System/Volumes/Data", "file:///workspaces"]);
    expect(adds.every((post) => post.body.slug === undefined)).toBe(true);
    expect(screen.queryByText(/slug/i)).toBeNull();
    expect(screen.queryByText(/Not added/)).toBeNull();
    // Each place links to its own Filesystem, by ID.
    const links = ["Macintosh HD", "/workspaces"].map((title) => within(rowOf(title)).getByRole("link", { name: title }).getAttribute("href"));
    expect(links.map((href) => href?.match(/fs_\w+/)?.[0])).toEqual([fsID(1), fsID(2)]);

    const listed = await listStorage();
    expect(listed.map((storage) => {
      const settings = storageSettings(storage, "filesystem");
      return [storage.id, storage.slug, settings?.path, settings?.boot_volume_group !== null];
    })).toEqual([
      [fsID(1), null, "/System/Volumes/Data", true],
      [fsID(2), null, "/workspaces", false],
    ]);
  });

  it("shows the error in place of the list when the first read fails", async () => {
    stubFetch(vi.fn(async (input: RequestInfo | URL) => String(input).startsWith("/api/machine/mounts") ? json(refusal("UNAVAILABLE", "the mount table could not be read"), 503) : json({ items: [], total: 0, next_cursor: null })));
    renderPage();

    expect((await screen.findByRole("alert")).textContent).toContain("the mount table could not be read");
    expect(screen.getByRole("alert").textContent).toContain("Reading this machine's drives and mounts");
    expect(screen.queryByRole("button", { name: /Scan/ })).toBeNull();
  });

  it("names drives beside mounts where the list is empty or cannot be read", async () => {
    stubAPI({ items: [] });
    renderPage();
    expect(await screen.findByText("No drives or mounts are available to suggest.")).toBeTruthy();

    cleanup();
    const at = BROWSER_CAPABILITIES.indexOf("machine.mounts");
    BROWSER_CAPABILITIES.splice(at, 1);
    try {
      renderPage();
      expect((await screen.findByText(/^This server cannot list/)).textContent).toBe("This server cannot list the machine's drives and mounts. Add storage by its path instead.");
    } finally {
      BROWSER_CAPABILITIES.splice(at, 0, "machine.mounts");
    }
  });

});

/**
 * devcontainer is a container's proposal: its own root, a Docker volume for the home with a
 * volume of the same disk inside it, the workspace folder shared from the host with two Docker
 * volumes inside and a nested host share left unticked, and a network share left out.
 */
const devcontainer: MachineMount[] = [
  mount("/", { source: "overlay", fstype: "overlay", container_root: true, mounts_left_out: 1 }),
  mount("/data/resident", { docker_volume: "example_home", under: "/", marker_suggestion: "unticked" }),
  mount("/data/resident/.packages", { docker_volume: "example_packages", under: "/data/resident", suggestion: "unticked", counted_in: "/data/resident", marker_suggestion: "unticked" }),
  mount("/projects", { under: "/", kind: "host_share", fstype: "virtiofs", source: "mac", marker_suggestion: "ticked" }),
  mount("/projects/app/node_modules", { docker_volume: "app_modules", under: "/projects", marker_suggestion: "unticked" }),
  mount("/projects/app/.cache", { docker_volume: "app_cache", under: "/projects", marker_suggestion: "unticked" }),
  mount("/projects/example", { under: "/projects", kind: "host_share", fstype: "virtiofs", source: "mac", suggestion: "unticked", marker_suggestion: "ticked" }),
  mount("/mnt/nas", { under: "/", kind: "network", fstype: "nfs4", suggestion: "unticked", marker_suggestion: "ticked" }),
];

describe("MachineSetup's places", () => {
  it("shows the three places of a devcontainer, flat, with what is inside them folded and one click away", async () => {
    stubAPI({ items: devcontainer });
    renderPage();

    await screen.findByRole("checkbox", { name: "/" });
    expect(placeTitles()).toEqual(["/", "/data/resident", "/projects"]);
    expect(within(rowOf("/projects")).getByText("Folder shared from the host · Includes 2 volumes that Varve will scan separately")).toBeTruthy();
    expect(within(rowOf("/data/resident")).getByText("Docker volume")).toBeTruthy();
    // No marker box starts ticked, so no row says a marker will be written.
    expect(screen.queryByText(/^Varve will write a small file/)).toBeNull();
    expect(screen.getByRole("button", { name: "Scan 3 places" })).toBeTruthy();

    await openRow("/projects");
    expect(screen.getByRole("button", { name: "Details for /projects" }).getAttribute("aria-expanded")).toBe("true");
    expect([...screen.getByRole("list", { name: "Inside /projects" }).querySelectorAll("input.setup-check")].map((box) => box.getAttribute("aria-label"))).toEqual(["app/node_modules", "app/.cache", "example"]);
    // The place's own marker box sits beside its technical line, before the entries inside.
    const ownMarker = rowOf("/projects").querySelector(":scope > .setup-inside > label input") as HTMLInputElement;
    expect(ownMarker.checked).toBe(false);
    await userEvent.click(ownMarker);
    // Only the host share is offered a marker, so only its row says so.
    expect(screen.getAllByText(/^Varve will write a small file/).map((line) => line.closest("li"))).toEqual([rowOf("/projects")]);
    expect(rowOf("/projects").querySelector(":scope > .setup-inside > .setup-facts")?.textContent).toBe("virtiofs");
    expect(lineIn(rowOf("app/node_modules"), /^btrfs · volume app_modules$/)).toBeTruthy();

    // Ticking a nested host share folds into the place: its count, its marker and Scan follow.
    await userEvent.click(checkbox("example"));
    await userEvent.click(within(rowOf("example")).getByRole("checkbox", { name: /varveio-fs/ }));
    expect(within(rowOf("/projects")).getByText("Folder shared from the host · Includes 3 volumes that Varve will scan separately")).toBeTruthy();
    expect(lineIn(rowOf("/projects"), /^Varve will write a small file here and in 1 volume inside so it can recognize them elsewhere\.$/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Scan 3 places" })).toBeTruthy();

    // The network share is left out until asked for, and stays once ticked.
    expect(screen.queryByRole("checkbox", { name: "/mnt/nas" })).toBeNull();
    expect(screen.queryByLabelText("Show places usually hidden from this list")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Show 1 other place" }));
    expect(screen.getByLabelText("Show places usually hidden from this list")).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "Hide unselected places" }));
    expect(screen.queryByRole("checkbox", { name: "/mnt/nas" })).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Show 1 other place" }));
    await userEvent.click(checkbox("/mnt/nas"));
    expect(screen.getByRole("button", { name: "Scan 4 places" })).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "Hide unselected places" }));
    expect(checkbox("/mnt/nas").checked).toBe(true);
    // A choice made there never vanishes under the pointer.
    await userEvent.click(checkbox("/mnt/nas"));
    expect(checkbox("/mnt/nas").checked).toBe(false);
    expect(screen.queryByRole("button", { name: /^Show \d+ other/ })).toBeNull();
  });

  it("counts places, the rows ticked, on Scan and while scanning, and adds no count of filesystems", async () => {
    stubAPI({ items: devcontainer, reads: { [fsID(1)]: [{ status: "running", entries: 1 }, { status: "completed" }] } });
    renderPage();

    await screen.findByRole("checkbox", { name: "/" });
    await openRow("/data/resident");
    await userEvent.click(checkbox(".packages"));
    await openRow("/projects");
    await userEvent.click(checkbox("example"));
    // Three places, seven filesystems: the button counts what the person sees ticked.
    expect(placeTitles()).toEqual(["/", "/data/resident", "/projects"]);
    expect(screen.getByRole("button", { name: "Scan 3 places" })).toBeTruthy();
    // The rows say what is scanned separately inside them, so no line counts filesystems.
    expect(screen.queryByText(/ in all/)).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: "Scan 3 places" }));
    const strip = await screen.findByRole("region", { name: "Scan progress" });
    expect(within(strip).getByText(/^[0-2] of 3 places done$/)).toBeTruthy();
    await result();
  });

  it("gives way to progress while it scans: no list, one line beside the bar, one row per place", async () => {
    stubAPI({
      items: [mount("/data"), mount("/data/vol", { under: "/data" }), mount("/srv"), mount("/srv/a", { under: "/srv" }), mount("/srv/b", { under: "/srv" })],
      reads: { [fsID(1)]: [{ status: "running", entries: 10 }, { status: "running", entries: 20 }, { status: "completed" }] },
      inventories: { [`/api/storage/id/${fsID(4)}/inventories`]: { status: 503, body: refusal("UNAVAILABLE", "the record is busy") } },
    });
    renderPage();

    // The place stays a row when unticked, so the scans inside it are its own.
    await userEvent.click(await screen.findByRole("checkbox", { name: "/srv" }));
    expect(placeTitles()).toEqual(["/data", "/srv"]);
    const opening = "These disks and folders come from the server’s mount table. Tick the ones to keep a record of. Varve adds and lists the selected storage when you scan.";
    expect(screen.getByText(opening)).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "Scan 2 places" }));
    // Nothing can be ticked while it scans, so the opening paragraph about ticking goes.
    await screen.findByRole("region", { name: "Scan progress" });
    expect(screen.queryByText(opening)).toBeNull();

    const strip = await screen.findByRole("region", { name: "Scan progress" });
    expect(within(strip).getByText(/^\d of 2 places done( · 1 problem)?$/)).toBeTruthy();
    expect(within(strip).getByText("Scan details")).toBeTruthy();
    expect(screen.queryByRole("list", { name: "Places to scan" })).toBeNull();
    const rows = screen.getByRole("list", { name: "Scanning" });
    expect([...rows.querySelectorAll(":scope > li > .setup-row .setup-title")].map((title) => title.textContent)).toEqual(["/data", "/srv"]);
    // A place that is not scanned itself shows the scans inside it, never a state of its own;
    // a failure inside opens it and stays counted on the row.
    await waitFor(() => expect(within(rowOf("/srv")).getByText("2 scans inside · 1 finished · 1 failed")).toBeTruthy());
    // A place is done when everything scanned in it has ended; a failure is said in words and
    // never colours the bar, whose one fill keeps its class.
    expect(within(strip).getByText("1 of 2 places done · 1 problem")).toBeTruthy();
    expect([...strip.querySelectorAll(".scan-progress-bar > *")].map((fill) => [fill.className, (fill as HTMLElement).style.width])).toEqual([["scan-progress-fill", "50%"]]);
    expect(screen.getByRole("button", { name: "Details for /srv" }).getAttribute("aria-expanded")).toBe("true");
    expect(within(rowOf("b")).getByText(/its listing did not start: The server is unavailable\. \(UNAVAILABLE\)/)).toBeTruthy();
    // A listing that reports no bytes says none.
    await waitFor(() => expect(lineIn(rowOf("/data"), /^Reading · (10|20) items · 0:0\d$/)).toBeTruthy());

    await result();
    expect(within(rowOf("/srv")).getByText("2 scans inside · 1 finished · 1 failed")).toBeTruthy();
    expect(within(rowOf("/data")).getByText("34 files here · — on disk")).toBeTruthy();
    expect(screen.queryByText(opening)).toBeNull();
    // It comes back with the list.
    await userEvent.click(screen.getByRole("button", { name: "Scan more" }));
    expect(await screen.findByText(opening)).toBeTruthy();
  }, 10_000);

  it("shows a scan's figures plain, and says once on its result row what it could not open", async () => {
    const partial = { body: { unchanged_samples: [], scope: { path: "", coverage: "truncated", stats: { bytes: 12 * GiB, count: 850, modified_at: null }, exclusions: { permission_denied: 0, nested_mount: 0, symlink: 0, budget: 0, io_error: 17 } } } };
    const full = { body: { unchanged_samples: [], scope: { path: "", coverage: "full", stats: { bytes: 3 * GiB, count: 40, modified_at: null }, exclusions: { permission_denied: 0, nested_mount: 0, symlink: 0, budget: 0, io_error: 0 } } } };
    stubAPI({ items: [mount("/disk"), mount("/home")], refreshes: { [refreshPath(1)]: partial, [refreshPath(2)]: full } });
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 2 places" }));
    await result();
    expect(lines(rowOf("/disk"))).toEqual(["850 files · — on disk", "Couldn't open 17 entries; sizes leave them out."]);
    // The count opens the Filesystem's page, whose Details has what is known.
    expect(within(rowOf("/disk")).getByRole("link", { name: "17 entries" }).getAttribute("href")).toBe(`/s/${fsID(1)}`);
    expect(lines(rowOf("/home"))).toEqual(["40 files · — on disk"]);
    cleanup();

    // Volumes mounted inside and symlinks not followed are by design: nothing to tell.
    const mounts = { body: { unchanged_samples: [], scope: { path: "", coverage: "truncated", stats: { bytes: 2 * GiB, count: 9, modified_at: null }, exclusions: { permission_denied: 0, nested_mount: 3, symlink: 10126, budget: 0, io_error: 0 } } } };
    stubAPI({ items: [mount("/srv")], refreshes: { [refreshPath(1)]: mounts } });
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));
    await result();
    expect(lines(rowOf("/srv"))).toEqual(["9 files · — on disk"]);
  });

  it("tells no read gaps on a scan's row when the refresh kept a newer observation of the root", async () => {
    // The receipt's scope is an earlier read's observation; this scan's refresh wrote none there.
    const kept = { body: { unchanged_samples: [{ path: "", reason: "superseded" }], scope: { path: "", coverage: "truncated", stats: { bytes: 12 * GiB, count: 850, modified_at: null }, exclusions: { permission_denied: 0, nested_mount: 0, symlink: 0, budget: 0, io_error: 6 } } } };
    stubAPI({ items: [mount("/disk")], refreshes: { [refreshPath(1)]: kept } });
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));
    await result();
    expect(lines(rowOf("/disk"))).toEqual(["850 files · — on disk"]);
  });

  it("says on a folded row that a marker inside it could not be written, though every scan succeeded", async () => {
    const { posts } = stubAPI({
      items: [mount("/projects", { kind: "host_share", marker_suggestion: "ticked" }), mount("/projects/share", { under: "/projects", kind: "host_share", marker_suggestion: "ticked" })],
      filesystems: {
        "file:///projects": { body: { filesystem: { id: fsID(1), slug: null }, created: true, marker: { path: "/projects/.varveio-fs", outcome: "written" } } },
        "file:///projects/share": { body: { filesystem: { id: fsID(2), slug: null }, created: true, marker: { path: "/projects/share/.varveio-fs", outcome: "failed", reason: "read-only file system" } } },
      },
    });
    renderPage();

    await screen.findByRole("checkbox", { name: "/projects" });
    await openRow("/projects");
    for (const box of within(rowOf("/projects")).getAllByRole("checkbox", { name: /varveio-fs/ })) await userEvent.click(box);
    await userEvent.click(screen.getByRole("button", { name: "Details for /projects" }));
    expect(lineIn(rowOf("/projects"), /^Varve will write a small file here and in 1 volume inside so it can recognize them elsewhere\.$/)).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "Scan 1 place" }));
    await result();

    expect(creates(posts).map((post) => post.body.write_marker)).toEqual([true, true]);
    expect(screen.queryByText("Failed")).toBeNull();
    expect(within(rowOf("/projects")).getByText("1 finished · 1 marker could not be written")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Details for /projects" }).getAttribute("aria-expanded")).toBe("false");
    await openRow("/projects");
    expect(within(rowOf("share")).getByText("Marker not written: the mount is read-only, or Varve may not write there")).toBeTruthy();
    expect(within(rowOf("/projects")).getByText("Marker written")).toBeTruthy();
  });
});

describe("MachineSetup's scan rows", () => {
  it("reads each running place on a live line whose time counts every second, and a place not yet started waits", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      stubAPI({
        items: [mount("/data"), mount("/next")],
        reads: { [fsID(1)]: [{ status: "running", entries: 2000, bytes: 3 * GiB }], [fsID(2)]: [{ status: "running" }] },
      });
      // The first add waits for the test, so the second place has not started; after its first
      // read, a listing's next read never answers, so only the clock can move its line.
      const answer = server;
      const serve = answer.getMockImplementation()!;
      let release!: () => void;
      const held = new Promise<void>((resolve) => { release = resolve; });
      const read = new Set<string>();
      answer.mockImplementation(async (input, init) => {
        const url = String(input);
        if (url === "/api/filesystems" && String(init?.body).includes("file:///data")) await held;
        if (/\/inventories\/[^/]+$/.test(url)) {
          if (read.has(url)) return new Promise<Response>(() => undefined);
          read.add(url);
        }
        return serve(input, init);
      });
      const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
      renderPage();

      await user.click(await screen.findByRole("button", { name: "Scan 2 places" }));
      await waitFor(() => expect(within(rowOf("/next")).getByText("Waiting")).toBeTruthy());
      expect(within(rowOf("/data")).getByText("Adding…")).toBeTruthy();
      release();

      // The latest sample's figures; a listing with no sample yet has only its time.
      await waitFor(() => expect(lineIn(rowOf("/data"), /^Reading · 2,000 items · — on disk so far · 0:0\d$/)).toBeTruthy());
      await waitFor(() => expect(lineIn(rowOf("/next"), /^Reading · 0:0\d$/)).toBeTruthy());
      // A running listing has no badge; its line is its state.
      expect(within(rowOf("/data")).queryByText(/^Listing/)).toBeNull();

      await act(() => vi.advanceTimersByTimeAsync(42_000));
      expect(lineIn(rowOf("/data"), /^Reading · 2,000 items · — on disk so far · 0:4[2-4]$/)).toBeTruthy();
      await act(() => vi.advanceTimersByTimeAsync(60_000));
      expect(lineIn(rowOf("/data"), /^Reading · 2,000 items · — on disk so far · 1:4[2-4]$/)).toBeTruthy();
    } finally {
      vi.useRealTimers();
    }
  });

  it("counts a listing's time from when it was asked for, though the server holds the request", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      stubAPI({ items: [mount("/data")], reads: { [fsID(1)]: [{ status: "running" }] } });
      // The inventory request waits for the test; after its first read, a listing's next read never answers.
      const answer = server;
      const serve = answer.getMockImplementation()!;
      let release!: () => void;
      const held = new Promise<void>((resolve) => { release = resolve; });
      const read = new Set<string>();
      answer.mockImplementation(async (input, init) => {
        const url = String(input);
        if (init?.method === "POST" && url.endsWith("/inventories")) await held;
        if (/\/inventories\/[^/]+$/.test(url)) {
          if (read.has(url)) return new Promise<Response>(() => undefined);
          read.add(url);
        }
        return serve(input, init);
      });
      const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
      renderPage();

      await user.click(await screen.findByRole("button", { name: "Scan 1 place" }));
      await waitFor(() => expect(answer.mock.calls.some(([input, init]) => init?.method === "POST" && String(input).endsWith("/inventories"))).toBe(true));
      await act(() => vi.advanceTimersByTimeAsync(42_000));
      release();

      await waitFor(() => expect(lineIn(rowOf("/data"), /^Reading · 0:4[2-4]$/)).toBeTruthy());
    } finally {
      vi.useRealTimers();
    }
  });

  it("turns a finished place into its result line, with what its refresh could not open, while others still run", async () => {
    const partial = { body: { unchanged_samples: [], scope: { path: "", coverage: "truncated", stats: { bytes: 116 * GiB, count: 1_261_692, modified_at: null }, exclusions: { permission_denied: 0, nested_mount: 0, symlink: 0, budget: 0, io_error: 17 } } } };
    const running = { status: "running", entries: 1 };
    stubAPI({ items: [mount("/disk"), mount("/slow")], refreshes: { [refreshPath(1)]: partial }, reads: { [fsID(2)]: [running, { status: "completed" }] } });
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 2 places" }));
    await waitFor(() => expect(lines(rowOf("/disk"))).toEqual(["/disk", "1,261,692 files · — on disk", "Couldn't open 17 entries; sizes leave them out."]));
    expect(within(rowOf("/disk")).getByText("Done")).toBeTruthy();
    expect(screen.getByRole("list", { name: "Scanning" })).toBeTruthy();
    await result();
  }, 15_000);

  it("keeps the rows it started with, though a proposal read again meanwhile drops one of them", async () => {
    // The first listing runs a while, so the read again lands while the scan still runs.
    const { held } = stubAPI({ items: [mount("/data")], holdMounts: true, reads: { [fsID(1)]: [{ status: "running", entries: 1 }, { status: "running", entries: 2 }, { status: "completed" }] } });
    renderPage();

    await screen.findByRole("button", { name: "Scan 1 place" });
    await userEvent.click(screen.getByLabelText("Show places usually hidden from this list"));
    await waitFor(() => expect(held).toHaveLength(1));
    held[0].answer(true);
    await userEvent.click(await screen.findByRole("checkbox", { name: "/boot" }));
    // The switch reads the proposal again without the hidden mounts; the scan starts first.
    await userEvent.click(screen.getByLabelText("Show places usually hidden from this list"));
    await userEvent.click(screen.getByRole("button", { name: "Scan 2 places" }));
    await waitFor(() => expect(held.length).toBeGreaterThan(1));
    for (const read of held.filter((candidate) => !candidate.answered)) read.answer(true);
    await waitFor(() => expect(screen.getByRole("region", { name: "Scan progress" })).toBeTruthy());
    await new Promise((resolve) => setTimeout(resolve, 100));
    expect(within(screen.getByRole("list", { name: "Scanning" })).getByText("/boot")).toBeTruthy();

    await result();
    expect(within(screen.getByRole("list", { name: "Scanned places" })).getByText("/boot")).toBeTruthy();
  }, 10_000);

  it("opens a row when a failure inside it arrives, though the person closed it earlier", async () => {
    // Another listing keeps the scan running after the failure, so the scanning row is the one that opens.
    const running = { status: "running", entries: 1 };
    stubAPI({ items: [mount("/data"), mount("/data/vol", { under: "/data" }), mount("/other")], reads: { [fsID(2)]: [running, { status: "failed", error_reason: "the disk went away" }], [fsID(3)]: [running, running, running, running, { status: "completed" }] } });
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 2 places" }));
    const chevron = await screen.findByRole("button", { name: "Details for /data" });
    await userEvent.click(chevron);
    await userEvent.click(chevron);
    expect(chevron.getAttribute("aria-expanded")).toBe("false");

    await waitFor(() => expect(screen.getByRole("button", { name: "Details for /data" }).getAttribute("aria-expanded")).toBe("true"), { timeout: 5000 });
    expect(screen.getByRole("list", { name: "Scanning" })).toBeTruthy();
    // After that the person may close it again.
    await userEvent.click(screen.getByRole("button", { name: "Details for /data" }));
    expect(screen.getByRole("button", { name: "Details for /data" }).getAttribute("aria-expanded")).toBe("false");
    expect(screen.getByRole("list", { name: "Scanning" })).toBeTruthy();
  }, 15_000);

  it("says while scanning what the result says: here on a parent, and what the finished listing could not read", async () => {
    stubAPI({
      items: [mount("/big"), mount("/big/inner", { under: "/big" }), mount("/unread")],
      reads: { [fsID(2)]: [{ status: "running", entries: 1 }, { status: "running", entries: 2 }, { status: "running", entries: 3 }, { status: "completed" }] },
      refreshes: { [refreshPath(3)]: { body: { unchanged_samples: [], scope: { path: "", coverage: "truncated", stats: { bytes: 2 * GiB, count: 40, modified_at: null }, exclusions: { permission_denied: 17, nested_mount: 0, symlink: 0, budget: 0, io_error: 0 } } } } },
    });
    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 2 places" }));
    await waitFor(() => expect(within(rowOf("/big")).getByText("34 files here · — on disk")).toBeTruthy());
    await waitFor(() => expect(lineIn(rowOf("/unread"), /^Couldn't open 17 entries; sizes leave them out\.$/)).toBeTruthy());
    // Both are said while the scan still runs, not only on its result.
    expect(screen.getByRole("region", { name: "Scan progress" })).toBeTruthy();
  }, 15_000);
});

/** homeAPI serves a record with no storage that gains one root once an add succeeds. */
function homeAPI(adds: (locator: string) => boolean, reads: Record<string, string>[] = []) {
  let added = false;
  const fetcher = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (url === "/api/machine/mounts") return json({ items: [mount("/data"), mount("/scratch")] });
    if (url === "/api/filesystems" && init?.method === "POST") {
      const locator = JSON.parse(String(init.body)).locator;
      if (!adds(locator)) return json(refusal("SLUG_REQUIRED", `derived slug for ${locator} is already used`), 409);
      added = true;
      return json({ filesystem: rootOnly.filesystems.items[0], created: true });
    }
    if (url.startsWith("/api/v1/storage?")) return json(page<Storage>(added ? [work] : []));
    if (url === "/api/v1/paths/query") return json({ items: [], total: 0, next_cursor: null, groups: {} });
    if (url === "/api/machine") return json({ id: record.own_machine.id, name: record.own_machine.slug });
    if (url.startsWith("/api/v1/machines?")) return json(page<Machine>([record.own_machine]));
    if (url.startsWith(`/api/v1/storage/${archive.id}/path?`)) return json(archiveRoot);
    if (/\/inventories\/[^/]+$/.test(url)) {
      const read = reads.length > 1 ? reads.shift()! : reads[0] ?? { status: "completed" };
      return json({ id: "inv_1", progress: null, error_reason: null, in_use: read.status === "completed", ...read });
    }
    if (url.endsWith("/inventories")) return json({ inventory: { id: "inv_1", status: "requested", progress: null }, created: true });
    if (url.endsWith("/refresh")) return json({ scope: { path: "", stats: { bytes: 2048, count: 2, modified_at: null } }, updated_prefix_count: 1, unchanged_prefix_count: 0, unchanged_samples: [] });
    return json({ items: [], total: 0, next_cursor: null });
  });
  stubFetch(fetcher);
  const adapted = legacyWire(fetcher);
  vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) =>
    String(input).startsWith("/api/v1/storage?") ? fetcher(input, init) : adapted(input, init));
  return fetcher;
}

const renderHome = () => renderWith(() => <HomePage now={() => Date.parse("2026-08-26T17:00:00Z")} search={{}} />, "/");
const storageReads = (fetcher: ReturnType<typeof homeAPI>) => fetcher.mock.calls.filter(([input]) => String(input).startsWith("/api/v1/storage?")).length;

describe("the record home with no storage", () => {
  it("holds the proposal through a scan and its result, while the record refills, until the record is opened", async () => {
    const fetcher = homeAPI((locator) => locator === "file:///data", [{ status: "running" }, { status: "completed" }]);
    const { client } = renderHome();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 2 places" }));
    await waitFor(() => expect(lineIn(rowOf("/data"), /^Reading · 0:0\d$/)).toBeTruthy());

    // The storage list is read again while the listing still runs, and now has a Filesystem.
    const before = storageReads(fetcher);
    await client.invalidateQueries({ queryKey: storageKeys.list });
    await waitFor(() => expect(storageReads(fetcher)).toBeGreaterThan(before));
    expect(screen.getByRole("region", { name: "Scan progress" })).toBeTruthy();

    expect((await result()).textContent).toMatch(/^Varve scanned 1 place/);
    await waitFor(() => expect(fetcher.mock.calls.some(([input]) => String(input) === "/api/v1/paths/query")).toBe(true));
    expect(screen.getByRole("heading", { name: "This machine's filesystems" })).toBeTruthy();
    expect(within(rowOf("/scratch")).getByText("Not added: A machine, Bucket or cloud account needs a slug when its name gives none. (SLUG_REQUIRED)")).toBeTruthy();

    await userEvent.click(screen.getByRole("button", { name: "Open the record" }));
    expect(await screen.findByRole("heading", { name: "Record" })).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "This machine's filesystems" })).toBeNull();
  }, 10_000);

  it("opens the record when asked, even when nothing was added", async () => {
    homeAPI(() => false);
    renderHome();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 2 places" }));
    expect((await result()).textContent).toBe("Varve could not scan any of the 2 places.");

    await userEvent.click(screen.getByRole("button", { name: "Open the record" }));
    expect(await screen.findByLabelText("Empty record guidance")).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "This machine's filesystems" })).toBeNull();
  });
});

describe("the setup page on a phone", () => {
  it("leaves every result row, failed ones included, one column below 600 px", async () => {
    const { readFileSync } = await vi.importActual<{ readFileSync(path: URL, encoding: "utf8"): string }>("node:fs");
    const { URL: NodeURL } = await vi.importActual<{ URL: typeof URL }>("node:url");
    const css = readFileSync(new NodeURL("../design.css", import.meta.url), "utf8");
    // Every rule inside a 599px media block, wherever it sits in the stylesheet.
    const rules = css.split("@media (max-width: 599px) {").slice(1).flatMap((rest) => {
      const block = rest.slice(0, rest.search(/\n\}/));
      return [...block.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map(([, selector, body]) => ({ selector: selector.replace(/\/\*[\s\S]*?\*\//g, "").trim(), body }));
    });
    const tracks = (body: string) => /grid-template-columns:\s*([^;]+)/.exec(body)?.[1].replace(/minmax\([^)]*\)/g, "x").trim().split(/\s+/).length ?? 0;
    const columned = rules.filter((rule) => /grid-column:\s*2/.test(rule.body) || tracks(rule.body) > 1);
    expect(columned.length).toBeGreaterThan(0);

    stubAPI({
      items: [mount("/data"), mount("/bad")],
      filesystems: { "file:///bad": { status: 409, body: refusal("SLUG_REQUIRED", "taken") } },
    });
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Scan 2 places" }));
    await result();

    const rows = [...screen.getByRole("list", { name: "Scanned places" }).querySelectorAll("li > div")];
    expect(rows).toHaveLength(2);
    // jsdom cannot evaluate some selectors, such as :has(); those parts are skipped.
    const matches = (element: Element, selector: string) => selector.split(/,(?![^(]*\))/).some((part) => {
      try { return element.matches(part.trim()); } catch { return false; }
    });
    for (const element of rows.flatMap((row) => [row, ...row.querySelectorAll("*")])) {
      for (const rule of columned) expect(matches(element, rule.selector), `${rule.selector} matches a result row's ${element.className}`).toBe(false);
    }
    const single = rules.filter((rule) => rows.every((row) => matches(row, rule.selector)) && tracks(rule.body) === 1);
    expect(single.length).toBeGreaterThan(0);
  });
});

/**
 * stubMachine answers the record's own machine on top of stubAPI: its read gives `initial`
 * until a name is saved, and a PUT answers `refuse` when given, otherwise the name it was sent.
 * It records each PUT body and, in `order`, each PUT and Filesystem add as it arrives.
 */
function stubMachine(initial: Record<string, unknown>, refuse?: { status: number; body: unknown }, hold?: Promise<void>) {
  const puts: unknown[] = [];
  const order: string[] = [];
  let current = initial;
  const answer = server;
  stubFetch(vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (url === "/api/machine" && init?.method === "PUT") {
      const body = JSON.parse(String(init.body));
      puts.push(body);
      order.push(`name ${body.name}`);
      await hold;
      if (refuse) return json(refuse.body, refuse.status);
      current = { id: "mch_00000000000000000000", name: body.name };
      return json(current);
    }
    if (url === "/api/machine") return json(current);
    if (url === "/api/filesystems" && init?.method === "POST") {
      order.push(`add ${JSON.parse(String(init.body)).locator}`);
      // The first add records the machine under the name the server would give it.
      if (!current.id && current.default_name) current = { id: "mch_00000000000000000000", name: current.default_name };
    }
    return answer(input, init);
  }));
  return { order, puts };
}

const nameField = () => screen.findByRole("textbox", { name: /This machine (is|will be) recorded as/ }) as Promise<HTMLInputElement>;

describe("MachineSetup's machine name", () => {
  it("holds the name the server would give, and asks for one only in a container", async () => {
    stubAPI();
    stubMachine({ id: null, name: null, default_name: "c0ffee0123ab" });
    renderPage();

    expect((await nameField()).value).toBe("c0ffee0123ab");
    expect(screen.getByText(/This machine will be recorded as/)).toBeTruthy();
    expect(screen.getByText("A container's own host name is not one you will recognize, so give it a name you will.")).toBeTruthy();
    cleanup();

    // Once the container's machine is recorded, its name is the person's to keep.
    stubAPI();
    stubMachine({ id: "mch_00000000000000000000", name: "devbox" });
    renderPage();
    expect((await nameField()).value).toBe("devbox");
    expect(screen.queryByText(/host name is not one you will recognize/)).toBeNull();
    cleanup();

    stubAPI({ items: [mount("/"), mount("/data", { under: "/" })] });
    stubMachine({ id: "mch_00000000000000000000", name: "laptop" });
    renderPage();
    expect((await nameField()).value).toBe("laptop");
    expect(screen.getByText(/This machine is recorded as/)).toBeTruthy();
    expect(screen.queryByText(/host name is not one you will recognize/)).toBeNull();
  });

  it("sends a changed name before the first add, and nothing for a name left as shown", async () => {
    stubAPI({ items: [mount("/data")] });
    const { order } = stubMachine({ id: null, name: null, default_name: "c0ffee0123ab" });
    renderPage();

    const field = await nameField();
    await userEvent.clear(field);
    await userEvent.type(field, "devbox");
    await userEvent.click(screen.getByRole("button", { name: "Scan 1 place" }));
    await result();
    expect(order).toEqual(["name devbox", "add file:///data"]);
    expect(screen.getByText(/This machine is recorded as/).textContent).toContain("devbox");
    cleanup();

    stubAPI({ items: [mount("/data")] });
    const unchanged = stubMachine({ id: null, name: null, default_name: "c0ffee0123ab" });
    renderPage();
    await nameField();
    await userEvent.click(screen.getByRole("button", { name: "Scan 1 place" }));
    await result();
    expect(unchanged.puts).toEqual([]);
    expect(unchanged.order).toEqual(["add file:///data"]);
  });

  it("sends nothing for a cleared field, and shows the server's name on the result", async () => {
    stubAPI({ items: [mount("/data")] });
    const { puts } = stubMachine({ id: null, name: null, default_name: "c0ffee0123ab" });
    renderPage();

    await userEvent.clear(await nameField());
    await userEvent.click(screen.getByRole("button", { name: "Scan 1 place" }));
    await result();
    expect(puts).toEqual([]);
    await waitFor(() => expect(screen.getByText(/This machine is recorded as/).textContent).toBe("This machine is recorded as c0ffee0123ab"));
  });

  it("shows a refused name beside the field and adds nothing", async () => {
    stubAPI({ items: [mount("/data")] });
    const { order } = stubMachine({ id: null, name: null, default_name: "c0ffee0123ab" }, { status: 400, body: refusal("INVALID_REQUEST", "machine name \"archive\" is already used by Bucket bk_x; choose a different name") });
    renderPage();

    const field = await nameField();
    await userEvent.clear(field);
    await userEvent.type(field, "archive");
    await userEvent.click(screen.getByRole("button", { name: "Scan 1 place" }));

    expect((await screen.findByRole("alert")).textContent).toBe("machine name \"archive\" is already used by Bucket bk_x; choose a different name");
    expect(order).toEqual(["name archive"]);
    expect(checkbox("/data").checked).toBe(true);
    expect(screen.getByRole("button", { name: "Scan 1 place" })).toBeTruthy();
  });

  it("stops at the first add when the machine has no name, keeps the ticks and asks once", async () => {
    const { posts } = stubAPI({
      items: [mount("/one"), mount("/two")],
      filesystems: { "file:///one": { status: 409, body: refusal("MACHINE_NAME_REQUIRED", "this machine has no name yet; name it with varve machine set NAME") } },
    });
    stubMachine({ id: null, name: null });
    renderPage();

    expect((await nameField()).value).toBe("");
    await userEvent.click(screen.getByRole("button", { name: "Scan 2 places" }));

    expect((await screen.findByRole("alert")).textContent).toBe("Give this machine a name to add its filesystems.");
    expect(creates(posts).map((post) => post.body.locator)).toEqual(["file:///one"]);
    expect(checkbox("/one").checked).toBe(true);
    expect(checkbox("/two").checked).toBe(true);
    expect(screen.getByRole("button", { name: "Scan 2 places" })).toBeTruthy();
    expect(screen.queryByText(/^Varve (scanned|could not scan)/)).toBeNull();
  });
});

describe("MachineSetup's mounts of the same disk", () => {
  it("starts one unticked, and says ticking it counts its files twice whether or not its parent is ticked", async () => {
    stubAPI({ items: [mount("/data"), mount("/data/cache", { under: "/data", suggestion: "unticked", counted_in: "/data" })] });
    renderPage();

    await screen.findByRole("checkbox", { name: "/data" });
    await openRow("/data");
    expect(checkbox("cache").checked).toBe(false);
    expect(within(rowOf("cache")).getAllByText(/already counted in/)[0].textContent).toContain("/data");
    expect(within(rowOf("cache")).queryByText(/scanned separately/)).toBeNull();
    expect(within(rowOf("cache")).queryByText(/counts these files twice/)).toBeNull();

    await userEvent.click(checkbox("cache"));
    expect(lineIn(rowOf("cache"), /^Local disk · Scanning both counts these files twice$/)).toBeTruthy();
    await userEvent.click(checkbox("/data"));
    expect(lineIn(rowOf("cache"), /^Local disk · Scanning both counts these files twice$/)).toBeTruthy();
  });
});

const markerLabelText = "Write .varveio-fs so this volume is recognized elsewhere";

describe("MachineSetup's markers", () => {
  const foreignID = "fs_d6jc2s8fctc5g3p2m7g0";
  const foreignVolume = { status: 404, body: refusal("FILESYSTEM_NOT_FOUND", "the marker names a Filesystem this record does not know; the volume most likely belongs to another record", { id: foreignID, marker: "/vol/.varveio-fs" }) };
  const foreignLine = "This volume was last added by another Varve record. Use it here writes a new marker for this record; the other record's tags stay in that record.";

  it("locks the boxes from the moment Scan is pressed, so a name save cannot outlast a change", async () => {
    let release = () => undefined as void;
    const hold = new Promise<void>((resolve) => { release = resolve; });
    const { posts } = stubAPI({ items: [mount("/projects", { kind: "host_share", marker_suggestion: "ticked" }), mount("/srv")] });
    stubMachine({ id: null, name: null, default_name: "c0ffee0123ab" }, undefined, hold);
    renderPage();

    const field = await nameField();
    await userEvent.clear(field);
    await userEvent.type(field, "devbox");
    await openRow("/projects");
    await userEvent.click(screen.getByRole("checkbox", { name: markerLabelText }));
    await userEvent.click(screen.getByRole("button", { name: "Scan 2 places" }));

    // While the name is saved, nothing the scan will send can be changed.
    expect(screen.queryByRole("checkbox", { name: markerLabelText })).toBeNull();
    expect(screen.queryByRole("checkbox", { name: "/srv" })).toBeNull();
    expect(screen.queryByRole("textbox")).toBeNull();
    release();
    await result();
    expect(creates(posts).map((post) => post.body)).toEqual([{ locator: "file:///projects", write_marker: true, mount_only: true }, { locator: "file:///srv", mount_only: true }]);
  });

  it("waits for a name being saved by Save before it scans, so the older save cannot land last", async () => {
    let release = () => undefined as void;
    const hold = new Promise<void>((resolve) => { release = resolve; });
    const { posts } = stubAPI({ items: [mount("/srv")] });
    const { order } = stubMachine({ id: null, name: null, default_name: "c0ffee0123ab" }, undefined, hold);
    renderPage();

    const field = await nameField();
    await userEvent.clear(field);
    await userEvent.type(field, "devbox");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));

    // While Save is on its way, Scan cannot start a second save or an add.
    expect((screen.getByRole("button", { name: "Scan 1 place" }) as HTMLButtonElement).disabled).toBe(true);
    release();
    await waitFor(() => expect((screen.getByRole("button", { name: "Scan 1 place" }) as HTMLButtonElement).disabled).toBe(false));
    await userEvent.click(screen.getByRole("button", { name: "Scan 1 place" }));
    await result();
    expect(order).toEqual(["name devbox", "add file:///srv"]);
    expect(creates(posts)).toHaveLength(1);
  });

  const items = [
    mount("/", { source: "overlay", fstype: "overlay", container_root: true }),
    mount("/projects", { under: "/", kind: "host_share", fstype: "virtiofs", marker_suggestion: "ticked" }),
    mount("/srv", { under: "/", marker_suggestion: "unticked" }),
    mount("/mnt/nas", { under: "/", kind: "network", fstype: "nfs4", suggestion: "unticked", marker_suggestion: "ticked" }),
  ];
  // An entry's own marker box, in its row's details.
  const markerBox = async (title: string) => {
    await openRow(title);
    return within(rowOf(title)).queryByRole("checkbox", { name: /marker|varveio-fs/ }) as HTMLInputElement | null;
  };

  it("offers the box on a ticked entry where the server can write one, never ticked, none where it suggests nothing", async () => {
    stubAPI({ items });
    renderPage();

    await screen.findByRole("checkbox", { name: "/" });
    expect(await markerBox("/")).toBeNull();
    // A marker is written only where the person asks for one, though the server recommends it.
    expect((await markerBox("/projects"))?.checked).toBe(false);
    expect(within(rowOf("/projects")).queryByText(/Varve will write a small file/)).toBeNull();
    await userEvent.click(within(rowOf("/projects")).getByRole("checkbox", { name: markerLabelText }));
    // A row says when a marker will be written for it, and only then.
    expect(within(rowOf("/projects")).getByText("Varve will write a small file here so it can recognize this same folder from the host machine.")).toBeTruthy();
    expect((await markerBox("/srv"))?.checked).toBe(false);
    expect(within(rowOf("/srv")).queryByText(/Varve will write a small file/)).toBeNull();
    // An unticked entry shows no box until it is ticked; a share names the file it writes.
    await showOthers();
    expect(await markerBox("/mnt/nas")).toBeNull();
    await userEvent.click(checkbox("/mnt/nas"));
    expect((within(rowOf("/mnt/nas")).getByRole("checkbox", { name: "Write .varveio-fs at the top of this share so Varve can recognize it elsewhere" }) as HTMLInputElement).checked).toBe(false);
  });

  it("sends write_marker exactly for the ticked boxes and says what became of each marker, never failing an entry for one", async () => {
    const outcome = (path: string, extra: Record<string, unknown>) => ({ body: { filesystem: { id: fsID(path === "/projects" ? 2 : path === "/srv" ? 3 : 4), slug: null }, created: true, marker: { path: `${path}/.varveio-fs`, ...extra } } });
    const { posts } = stubAPI({
      items: [...items, mount("/opt", { under: "/", marker_suggestion: "ticked" })],
      filesystems: {
        "file:///projects": outcome("/projects", { outcome: "written" }),
        "file:///srv": outcome("/srv", { outcome: "present" }),
        "file:///opt": outcome("/opt", { outcome: "failed" }),
      },
    });
    renderPage();

    await screen.findByRole("checkbox", { name: "/" });
    await userEvent.click((await markerBox("/projects"))!);
    await userEvent.click((await markerBox("/srv"))!);
    await userEvent.click((await markerBox("/opt"))!);
    await userEvent.click(checkbox("/"));
    await userEvent.click(screen.getByRole("button", { name: "Scan 3 places" }));
    await result();

    expect(creates(posts).map((post) => post.body)).toEqual([
      { locator: "file:///projects", write_marker: true, mount_only: true },
      { locator: "file:///srv", write_marker: true, mount_only: true },
      { locator: "file:///opt", write_marker: true, mount_only: true },
    ]);
    // A marker that is as asked is in the row's details; one that is not is said on the row.
    expect(within(rowOf("/projects")).queryByText("Marker written")).toBeNull();
    expect(within(rowOf("/opt")).getByText("34 files · — on disk")).toBeTruthy();
    expect(within(rowOf("/opt")).getByText("1 marker could not be written")).toBeTruthy();
    await openRow("/projects");
    expect(within(rowOf("/projects")).getByText("Marker written")).toBeTruthy();
    await openRow("/srv");
    expect(within(rowOf("/srv")).getByText("Marker already there")).toBeTruthy();
    await openRow("/opt");
    expect(within(rowOf("/opt")).getByText("Marker not written: the mount is read-only, or Varve may not write there")).toBeTruthy();
  });

  it("adds without write_marker where the box is cleared", async () => {
    const { posts } = stubAPI({ items: [mount("/projects", { kind: "host_share", marker_suggestion: "ticked" })] });
    renderPage();

    await screen.findByRole("checkbox", { name: "/projects" });
    await openRow("/projects");
    await userEvent.click(screen.getByRole("checkbox", { name: markerLabelText }));
    await userEvent.click(screen.getByRole("checkbox", { name: markerLabelText }));
    expect(within(rowOf("/projects")).queryByText(/Varve will write a small file/)).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Scan 1 place" }));
    await result();
    expect(creates(posts).map((post) => post.body)).toEqual([{ locator: "file:///projects", mount_only: true }]);
  });
});

/** lines are a row's lines of text, each whole, as a lower bound's words split them across elements. */
function lines(row: HTMLElement) {
  return [...row.querySelectorAll("p")].map((line) => line.textContent);
}

/**
 * renderFlow is the setup page, or `page` in its place, beside the app's machine page, so a scan
 * can end on the machine and the notice's link can come back.
 */
function renderFlow(page: () => ReactNode = MachineSetupPage) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const root = createRootRoute();
  const setup = createRoute({ getParentRoute: () => root, path: "/setup", component: page });
  const machine = createRoute({ getParentRoute: () => root, path: "/s/$slug", validateSearch: parseRecordSearch, component: () => <StoragePage pathname={useRouterState({ select: (state) => state.location.pathname })} search={machine.useSearch()} slug={machine.useParams().slug} /> });
  const router = createRouter({ routeTree: root.addChildren([setup, machine]), history: createMemoryHistory({ initialEntries: ["/setup"] }) });
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><TooltipProvider><RouterProvider router={router} /></TooltipProvider></QueryClientProvider>);
  return router;
}

const DEVBOX_ID = "mch_00000000000000000000";

/**
 * withMachine places every Filesystem added on one machine, named in the add response as it was
 * named then, and lists that machine as devbox, its name now. It never answers `/api/machine`.
 */
function withMachine() {
  const answer = server;
  stubFetch(vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    // The machine page reads the machine named in its address through api/v1.
    const devbox = { id: DEVBOX_ID, slug: "devbox", description: null, tags: {}, filesystem_count: 1, created_at: "2026-11-24T00:00:00.000000000Z", updated_at: "2026-11-24T00:00:00.000000000Z" };
    if (url === "/api/v1/storage/devbox") return Response.json({ error: { code: "STORAGE_NOT_FOUND", message: "no storage devbox", details: {}, request_id: null } }, { status: 404 });
    if (url === "/api/v1/machines/devbox") return Response.json(devbox);
    if (url.startsWith("/api/v1/storage?")) return Response.json({ items: [], total: 0, next_cursor: null });
    if (url === "/api/v1/record") return Response.json({ home_path: "/srv/alice/.varveio", own_machine: devbox, default_machine_slug: null, server: { features: [] } });
    // Another machine comes first in the list: the page must pick by ID, not take the first.
    if (url.startsWith("/api/machines")) return json({ items: [{ id: "mch_0000000000000000000a", name: "archive", filesystem_count: 0, created_at: "2026-11-24T00:00:00Z", updated_at: "2026-11-24T00:00:00Z" }, { id: DEVBOX_ID, name: "devbox", filesystem_count: 1, created_at: "2026-11-24T00:00:00Z", updated_at: "2026-11-24T00:00:00Z" }], total: 2, next_cursor: null });
    const response = await answer(input, init);
    if (url !== "/api/filesystems" || init?.method !== "POST" || !response.ok) return response;
    const body = await response.json();
    return json({ ...body, filesystem: { ...body.filesystem, machine: { id: DEVBOX_ID, name: "c0ffee0123ab" } } });
  }));
}

const notice = () => screen.findByRole("status", { name: "Scan finished" });

describe("the scan's end", () => {
  it("opens the machine's page by its name now when nothing failed, with a notice shown once until dismissed", async () => {
    stubAPI({ items: [mount("/data"), mount("/data/vol", { under: "/data" })] });
    withMachine();
    const router = renderFlow();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));
    expect(await screen.findByRole("heading", { level: 1, name: "devbox" })).toBeTruthy();
    expect(router.state.location.pathname).toBe("/s/devbox");
    expect((await notice()).textContent).toMatch(/^Varve scanned 1 place in [0-9.]+s\. Details$/);

    await userEvent.click(within(await notice()).getByRole("button", { name: "Dismiss" }));
    expect(screen.queryByRole("status", { name: "Scan finished" })).toBeNull();
    // Opening the page again, as a reload does, shows no notice.
    await router.navigate({ to: "/setup" });
    await router.navigate({ to: "/s/$slug", params: { slug: "devbox" } });
    expect(await screen.findByRole("heading", { level: 1, name: "devbox" })).toBeTruthy();
    expect(screen.queryByRole("status", { name: "Scan finished" })).toBeNull();
  });

  it("leads back from a clean scan's notice to its result, shown as it was without reading the proposal", async () => {
    const { reads } = stubAPI({ items: [mount("/data")] });
    withMachine();
    const router = renderFlow();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));
    const readsBefore = reads.length;
    await userEvent.click(within(await notice()).getByRole("button", { name: "Details" }));
    expect((await result()).textContent).toMatch(/^Varve scanned 1 place in /);
    expect(router.state.location.pathname).toBe("/setup");
    expect(within(rowOf("/data")).getByText("34 files · — on disk")).toBeTruthy();
    expect(reads).toHaveLength(readsBefore);
  });

  it("stays on the result when a scan failed, and See why shows that failure though the proposal cannot be read", async () => {
    stubAPI({
      items: [mount("/data"), mount("/bad")],
      filesystems: { "file:///bad": { status: 409, body: refusal("STORAGE_CONFLICT", "locator \"file:///bad\" is already used") } },
      mountsFail: "later",
    });
    withMachine();
    const router = renderFlow();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 2 places" }));
    expect((await result()).textContent).toMatch(/^Varve scanned 1 place in /);
    expect(router.state.location.pathname).toBe("/setup");
    expect(screen.queryByRole("button", { name: "Open the record" })).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: "Open the machine" }));
    expect((await notice()).textContent).toMatch(/^Varve scanned 1 place in [0-9.]+s\. 1 could not be scanned\. See why$/);

    await userEvent.click(within(await notice()).getByRole("button", { name: "See why" }));
    expect((await result()).textContent).toMatch(/^Varve scanned 1 place in /);
    expect(within(rowOf("/bad")).getByText("Not added: The record already has this storage. (STORAGE_CONFLICT)")).toBeTruthy();
    expect(rowOf("/bad").textContent).not.toContain("is already used");
    expect(screen.queryByText(/the mount table could not be read/)).toBeNull();
  });

  it("shows no notice from a scan left by Scan more when the machine's page is opened another way", async () => {
    stubAPI({
      items: [mount("/data"), mount("/bad")],
      filesystems: { "file:///bad": { status: 409, body: refusal("LOCATOR_CONFLICT", "taken") } },
    });
    withMachine();
    const router = renderFlow();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 2 places" }));
    await result();
    await userEvent.click(screen.getByRole("button", { name: "Scan more" }));
    expect(await screen.findByRole("checkbox", { name: "/bad" })).toBeTruthy();
    await router.navigate({ to: "/s/$slug", params: { slug: "devbox" } });
    expect(await screen.findByRole("heading", { level: 1, name: "devbox" })).toBeTruthy();
    expect(screen.queryByRole("status", { name: "Scan finished" })).toBeNull();
  });

  it("stays on the result when a marker was not written", async () => {
    stubAPI({
      items: [mount("/projects", { kind: "host_share", marker_suggestion: "ticked" })],
      filesystems: { "file:///projects": { body: { filesystem: { id: fsID(1), slug: null }, created: true, marker: { path: "/projects/.varveio-fs", outcome: "failed", reason: "read-only file system" } } } },
    });
    withMachine();
    const router = renderFlow();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));
    expect((await result()).textContent).toMatch(/^Varve scanned 1 place in /);
    expect(router.state.location.pathname).toBe("/setup");
    await userEvent.click(screen.getByRole("button", { name: "Open the machine" }));
    expect((await notice()).textContent).toMatch(/1 marker could not be written\. See why$/);
  });

  it("stays on the result when the machine list has no matching machine", async () => {
    stubAPI({ items: [mount("/data")] });
    const router = renderFlow();

    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));
    await result();
    expect(router.state.location.pathname).toBe("/setup");
    expect(screen.getByRole("button", { name: "Open the record" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Open the machine" })).toBeNull();
  });
});

/** stepTitles are the guided steps' headings, number and title, in page order. */
const stepTitles = () => screen.queryAllByRole("heading", { level: 2 }).map((heading) => heading.textContent);
/** stepOf is the guided step whose heading is `title`, with its number. */
const stepOf = (title: string) => screen.getByRole("heading", { level: 2, name: title }).closest(".setup-step") as HTMLElement;
const WELCOME = ["Varve keeps a record on your machine so you can find the folders that matter and remember what they're for.", "Scan the places you choose to see which folders are there and how much space they use."];
/** settle lets pending reads answer and the page render what they gave. */
const settle = () => new Promise((resolve) => setTimeout(resolve, 50));

/**
 * homeWith serves the record home of homeAPI, with the record's own machine where `machine` is
 * given, a PUT of its name that waits for `hold`, a storage list that waits for `list` or fails
 * when it gives null, and the storage list of a record that has storage once `storage.appeared`
 * is set.
 */
function homeWith({ hold, list, machine }: { hold?: Promise<void>; list?: Promise<unknown>; machine?: Record<string, unknown> } = {}) {
  const fetcher = homeAPI(() => true);
  const answer = fetcher.getMockImplementation()!;
  const storage = { appeared: false };
  const puts: unknown[] = [];
  fetcher.mockImplementation(async (input, init) => {
    const url = String(input);
    if (url === "/api/machine" && init?.method === "PUT") {
      puts.push(JSON.parse(String(init.body)));
      await hold;
      return json({ id: "mch_00000000000000000000", name: JSON.parse(String(init.body)).name });
    }
    if (url === "/api/machine" && machine) return json(machine);
    if (url.startsWith("/api/v1/storage?") && storage.appeared) return json(page<Storage>([work]));
    if (url.startsWith("/api/v1/storage?") && list) {
      const body = await list;
      return body === null ? json(refusal("UNAVAILABLE", "the storage list could not be read"), 503) : json(body);
    }
    return answer(input, init);
  });
  return { fetcher, puts, storage };
}

describe("the guided first run", () => {
  it("welcomes and walks three numbered steps on one page, each with its line and its controls", async () => {
    stubAPI();
    stubMachine({ id: null, name: null, default_name: "c0ffee0123ab" });
    renderWith(() => <MachineSetup welcome />, "/");

    expect(await screen.findByRole("heading", { level: 1, name: "Welcome to Varve" })).toBeTruthy();
    for (const sentence of WELCOME) expect(screen.getByText(sentence)).toBeTruthy();
    await screen.findByRole("checkbox", { name: "/" });
    expect(stepTitles()).toEqual(["1 Name this machine", "2 Choose places to scan", "3 Scan"]);

    const name = stepOf("1 Name this machine");
    expect(within(name).getByRole("textbox", { name: "Machine name" })).toBeTruthy();
    const under = lineIn(name, /^Choose a name you'll recognize later\. If you call it laptop, Varve will show paths like laptop:\/people\/alice\.$/);
    expect([...under.querySelectorAll("code")].map((code) => code.textContent)).toEqual(["laptop", "laptop:/people/alice"]);
    // The step says what the name is for, so a container's own sentence is left out.
    expect(screen.queryByText(/host name/)).toBeNull();

    const choose = stepOf("2 Choose places to scan");
    expect(within(choose).getByText("Varve has suggested some disks and shared folders on this machine. Tick the ones you want to scan. Open a row to see what else it includes.")).toBeTruthy();
    expect(within(choose).getByRole("list", { name: "Places to scan" })).toBeTruthy();
    expect(within(choose).getByRole("checkbox", { name: "Show places usually hidden from this list" })).toBeTruthy();

    const scan = stepOf("3 Scan");
    expect(within(scan).getByText("Varve reads file and folder names, sizes and dates. It skips file contents. By default, Varve keeps the inventory in use and the one it replaced for each Filesystem.")).toBeTruthy();
    expect((within(scan).getByRole("button", { name: "Scan 3 places" }) as HTMLButtonElement).disabled).toBe(false);
    // The plain page's sentences are not repeated.
    expect(screen.queryByText(/Tick the ones to keep a record of/)).toBeNull();
    expect(screen.queryByText(/^Reads names, sizes and dates/)).toBeNull();
  });

  it("never sends a name the person cannot see, and drops it when the machine cannot be read", async () => {
    const { posts } = stubAPI({ items: [mount("/data")] });
    const machine = { failing: false };
    const puts: unknown[] = [];
    const answer = server;
    stubFetch(vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (String(input) !== "/api/machine") return answer(input, init);
      if (init?.method === "PUT") {
        puts.push(JSON.parse(String(init.body)));
        return json({ id: "mch_00000000000000000000", name: "devbox" });
      }
      return machine.failing ? json(refusal("UNAVAILABLE", "the machine could not be read"), 503) : json({ id: null, name: null, default_name: "c0ffee0123ab" });
    }));
    const { client } = renderWith(() => <MachineSetup welcome />, "/");
    const field = () => screen.findByRole("textbox", { name: "Machine name" }) as Promise<HTMLInputElement>;
    const readFails = async () => {
      machine.failing = true;
      await client.invalidateQueries({ queryKey: machineKeys.record });
      await waitFor(() => expect(stepTitles()).toEqual(["1 Choose places to scan", "2 Scan"]));
    };

    await userEvent.clear(await field());
    await userEvent.type(await field(), "devbox");
    await readFails();
    // Read again, the field holds the server's name: the hidden draft was dropped.
    machine.failing = false;
    await client.invalidateQueries({ queryKey: machineKeys.record });
    expect((await field()).value).toBe("c0ffee0123ab");

    await userEvent.clear(await field());
    await userEvent.type(await field(), "devbox");
    await readFails();
    await userEvent.click(screen.getByRole("button", { name: "Scan 1 place" }));
    await result();
    expect(puts).toEqual([]);
    expect(creates(posts)).toHaveLength(1);
  });

  it("is the empty home's setup, titled as setting up while it scans, and plain after Scan more", async () => {
    homeAPI((locator) => locator === "file:///data", [{ status: "running" }, { status: "completed" }]);
    renderHome();

    expect(await screen.findByRole("heading", { level: 1, name: "Welcome to Varve" })).toBeTruthy();
    await userEvent.click(await screen.findByRole("button", { name: "Scan 2 places" }));
    expect(await screen.findByRole("heading", { level: 1, name: "Setting up: scanning 2 places…" })).toBeTruthy();
    expect(screen.queryByText(WELCOME[1])).toBeNull();

    await result();
    // The title follows the result once the page hears the scan has ended.
    expect(await screen.findByRole("heading", { level: 1, name: "This machine's filesystems" })).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "Scan more" }));
    expect(await screen.findByRole("checkbox", { name: "/scratch" })).toBeTruthy();
    expect(screen.getByRole("heading", { level: 1, name: "This machine's filesystems" })).toBeTruthy();
    expect(screen.queryByText(WELCOME[0])).toBeNull();
    expect(stepTitles()).toEqual([]);
  }, 10_000);

  it("holds the home from the moment Scan is pressed, though storage appears while the name is saved", async () => {
    let release = () => {};
    const hold = new Promise<void>((resolve) => { release = resolve; });
    const { fetcher, puts, storage } = homeWith({ hold, machine: { id: null, name: null, default_name: "c0ffee0123ab" } });
    const { client } = renderHome();

    const field = await screen.findByRole("textbox", { name: "Machine name" });
    await userEvent.clear(field);
    await userEvent.type(field, "devbox");
    await userEvent.click(screen.getByRole("button", { name: "Scan 2 places" }));
    await waitFor(() => expect(puts).toEqual([{ name: "devbox" }]));

    // An agent adds storage while the name is being saved; the record now has some.
    storage.appeared = true;
    const before = storageReads(fetcher);
    await client.invalidateQueries({ queryKey: storageKeys.list });
    await waitFor(() => expect(storageReads(fetcher)).toBeGreaterThan(before));
    await settle();
    expect(screen.getByRole("heading", { level: 1, name: "Welcome to Varve" })).toBeTruthy();

    release();
    expect((await result()).textContent).toMatch(/^Varve scanned 2 places/);
  }, 10_000);

  it("waits for the storage list, and is never shown when it has a Bucket or fails", async () => {
    let answer: (body: unknown) => void = () => {};
    const list = new Promise<unknown>((resolve) => { answer = resolve; });
    const { fetcher } = homeWith({ list });
    renderHome();

    await waitFor(() => expect(storageReads(fetcher)).toBeGreaterThan(0));
    await settle();
    expect(screen.queryByRole("heading", { name: "Welcome to Varve" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Scan / })).toBeNull();

    answer(page<Storage>([archive]));
    expect(await screen.findByRole("heading", { level: 1, name: "Record" })).toBeTruthy();
    await settle();
    expect(screen.queryByRole("heading", { name: "Welcome to Varve" })).toBeNull();
    cleanup();

    homeWith({ list: Promise.resolve(null) });
    renderHome();
    await waitFor(() => expect(server.mock.calls.some(([input]) => String(input).startsWith("/api/v1/storage?"))).toBe(true));
    await settle();
    expect(screen.queryByRole("heading", { name: "Welcome to Varve" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Scan / })).toBeNull();
  });

  it("is never shown on /setup, whose scan keeps its plain title", async () => {
    stubAPI({ items: [mount("/one"), mount("/two")], reads: { [fsID(1)]: [{ status: "running" }, { status: "completed" }] } });
    stubMachine({ id: "mch_00000000000000000000", name: "devbox" });
    renderPage();

    await screen.findByRole("checkbox", { name: "/one" });
    expect(screen.getByRole("heading", { level: 1, name: "This machine's filesystems" })).toBeTruthy();
    expect(screen.queryByText(WELCOME[0])).toBeNull();
    expect(stepTitles()).toEqual([]);

    await userEvent.click(screen.getByRole("button", { name: "Scan 2 places" }));
    expect(await screen.findByRole("region", { name: "Scan progress" })).toBeTruthy();
    expect(screen.getByRole("heading", { level: 1, name: "This machine's filesystems" })).toBeTruthy();
    expect(screen.queryByRole("heading", { name: /^Setting up/ })).toBeNull();
    await result();
  });

  it("ends on the machine's page with where to go next, which a plain scan's notice does not say", async () => {
    stubAPI({ items: [mount("/data")] });
    withMachine();
    const router = renderFlow(() => <MachineSetup welcome />);

    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));
    expect((await notice()).textContent).toMatch(/^Varve scanned 1 place in [0-9.]+s\. DetailsOpen a place below to browse its folders\.$/);
    // Like the rest of the notice, it is for that visit only.
    await router.navigate({ to: "/setup" });
    await router.navigate({ to: "/s/$slug", params: { slug: "devbox" } });
    expect(await screen.findByRole("heading", { level: 1, name: "devbox" })).toBeTruthy();
    expect(screen.queryByRole("status", { name: "Scan finished" })).toBeNull();
    expect(screen.queryByText("Open a place below to browse its folders.")).toBeNull();
    cleanup();

    stubAPI({ items: [mount("/data")] });
    withMachine();
    renderFlow();
    await userEvent.click(await screen.findByRole("button", { name: "Scan 1 place" }));
    expect((await notice()).textContent).toMatch(/^Varve scanned 1 place in [0-9.]+s\. Details$/);
  });
});
