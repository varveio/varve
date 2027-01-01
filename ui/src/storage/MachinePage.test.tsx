import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { type Machine, machineKeys, machineQuery } from "../api/v1/machines";
import type { Storage } from "../api/v1/storage";
import { archive, archiveRoot, devbox, Failure, fakeAPI, labbox, page, readOnlyRecord, record, storyAnswers, work } from "../test/v1";
import { archiveFailed, archiveInUse } from "../test/v1-inventories";
import { HOME, HOME_CACHE, inventoryOf, machineStorage, measuredRoot, NODE_MODULES, ROOT, rootInventory, serveMachine, SRV, unmeasuredRoot, USB, WORK, type MachineStory } from "../test/v1-machine";
import { entryPage, folder } from "../test/overview-page";
import { measure, workUsage } from "../test/v1-usage";
import { MachinePage } from "./MachinePage";
import { pageParts } from "../overview/analysis";

/** pageQuery is the `include` of an Overview page's one read, as it is sent: once per part. */
const pageQuery = new URLSearchParams(pageParts.map((part) => ["include", part])).toString();

/** browse.real has a test render the real Browse in place of its stand-in. */
const browse = vi.hoisted(() => ({ real: false }));

vi.mock("../explorer/StorageExplorer", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../explorer/StorageExplorer")>();
  return {
    ...actual,
    FilesView: (props: Parameters<typeof actual.FilesView>[0]) => {
      if (browse.real) return <actual.FilesView {...props} />;
      const { base, resource, inventoryView } = props;
      return inventoryView ? inventoryView(null, null) : <p>{`browse ${resource.id} at ${base}`}</p>;
    },
  };
});
vi.mock("../record/RecordPage", () => ({ RecordPage: ({ machine }: { machine: { storageIDs: string[] } }) => <p>{`paths of ${machine.storageIDs.join(" ")}`}</p> }));

beforeEach(() => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
});

afterEach(() => {
  browse.real = false;
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function renderMachine(machine: Machine, answers: Record<string, unknown> = storyAnswers(), address = "/s/devbox") {
  const api = fakeAPI(answers);
  const root = createRootRoute({ component: () => <MachinePage machine={machine} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [address] }) });
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><RouterProvider router={router} /></QueryClientProvider>);
  return { ...api, router };
}

/** filesystem is a Filesystem of devbox at `path`. */
function filesystem(id: string, slug: string, path: string, boot = false): Storage {
  return { ...work, id, slug, uri: `file://${path}`, filesystem: { ...work.filesystem, path, boot_volume_group: boot ? { firmlinks: [{ machine_path: "/Users", filesystem_path: "Users" }] } : null } };
}

/** lines are the list's lines, each its link's text, the path beside it and its size. */
function lines() {
  return [...screen.getByRole("list", { name: "Filesystems on devbox" }).children].map((line) => [
    within(line as HTMLElement).getByRole("link").textContent,
    line.querySelector(".machine-filesystem-path")?.textContent,
    line.querySelector(".machine-filesystem-size")?.textContent,
  ]);
}

it("heads the page with the machine's own slug, ID, description and tags, and This machine on the record's own", async () => {
  const api = renderMachine(devbox);

  expect(await screen.findByRole("heading", { level: 1, name: "devbox" })).toBeTruthy();
  expect(screen.getByRole("button", { name: `Copy machine ID ${devbox.id}` })).toBeTruthy();
  const header = screen.getByRole("region", { name: "About this machine" });
  await waitFor(() => expect(within(header).getByText("This machine")).toBeTruthy());
  expect(within(header).getByText("The lab's shared dev box")).toBeTruthy();
  expect(header.textContent).toContain("owner");
  expect(header.textContent).toContain("dana");
  // The machine's description and tags are its own; nothing reads a root of the machine's.
  expect(api.fetcher.mock.calls.some((call) => String(call[0]).includes(devbox.id))).toBe(false);
  expect(within(header).getByRole("button", { name: "Edit description" })).toBeTruthy();
});

/**
 * renderReadMachine renders the page at `/s/<slug>` with the machine read by its slug
 * (`getMachine`), as the app opens it, so what a write changes is read again from the server.
 */
function renderReadMachine(answers: Record<string, unknown>, address: string) {
  const api = fakeAPI(answers);
  const root = createRootRoute();
  const machinePage = createRoute({
    getParentRoute: () => root,
    path: "/s/$slug",
    component: function ReadMachine() {
      const machine = useQuery(machineQuery(machinePage.useParams().slug));
      return machine.data ? <MachinePage machine={machine.data} /> : null;
    },
  });
  const router = createRouter({ routeTree: root.addChildren([machinePage]), history: createMemoryHistory({ initialEntries: [address] }) });
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><RouterProvider router={router} /></QueryClientProvider>);
  // The fake API takes each request's init too, which its type leaves out.
  const requests = () => api.fetcher.mock.calls as unknown as [string, RequestInit | undefined][];
  return { requests, router };
}

it("edits the machine's description and tags through the routes that take its ID", async () => {
  const user = userEvent.setup();
  const answers = storyAnswers();
  const byID = `/api/v1/machines/${devbox.id}`;
  const { requests } = renderReadMachine(answers, "/s/devbox");
  const writes = () => requests().filter(([, init]) => init?.method === "PATCH").map(([input, init]) => [String(input), init?.body]);
  // The server answers a write, and every read after it, with the machine as the write left it.
  const written = (machine: Machine) => {
    answers[byID] = machine;
    answers["/api/v1/machines/devbox"] = machine;
  };

  await user.click(await screen.findByRole("button", { name: "Edit description" }));
  written({ ...devbox, description: "Rebuilt weekly" });
  const description = screen.getByRole("textbox");
  await user.clear(description);
  await user.type(description, "Rebuilt weekly");
  await user.click(screen.getByRole("button", { name: "Save description" }));
  await waitFor(() => expect(writes()).toEqual([[byID, JSON.stringify({ description: "Rebuilt weekly" })]]));
  const header = screen.getByRole("region", { name: "About this machine" });
  await waitFor(() => expect(within(header).getByText("Rebuilt weekly")).toBeTruthy());

  written({ ...devbox, description: "Rebuilt weekly", tags: { owner: "dana", team: "ops" } });
  // The tags read as chips; one Edit opens their editor.
  const tags = within(header).getByRole("region", { name: "Tags" });
  await user.click(within(tags).getByRole("button", { name: "Edit tags" }));
  await user.type(within(tags).getByLabelText("Key"), "team");
  await user.type(within(tags).getByLabelText("Value"), "ops");
  await user.click(within(tags).getByRole("button", { name: "Save tag" }));
  await waitFor(() => expect(writes()[1]).toEqual([byID, JSON.stringify({ tags: { team: "ops" } })]));

  written({ ...devbox, description: "Rebuilt weekly", tags: { team: "ops" } });
  await user.click(within(tags).getByRole("button", { name: "Remove tag owner" }));
  await waitFor(() => expect(writes()[2]).toEqual([byID, JSON.stringify({ tags: { owner: null } })]));
  await user.click(within(tags).getByRole("button", { name: "Cancel tag edit" }));
  await waitFor(() => expect(document.activeElement).toBe(within(tags).getByRole("button", { name: "Edit tags" })));
  await waitFor(() => expect(tags.textContent).toBe("teamops"));

  // Each write is followed by a new read of the machine, which is what the page then shows.
  const calls = requests().map(([input, init]) => `${init?.method ?? "GET"} ${String(input).split("?", 1)[0]}`);
  expect(calls.lastIndexOf("GET /api/v1/machines/devbox")).toBeGreaterThan(calls.lastIndexOf(`PATCH ${byID}`));

  // Read again from the server, the page shows what was saved.
  cleanup();
  renderReadMachine(answers, "/s/devbox");
  const reloaded = await screen.findByRole("region", { name: "About this machine" });
  expect(within(reloaded).getByText("Rebuilt weekly")).toBeTruthy();
  expect(within(reloaded).getByRole("region", { name: "Tags" }).textContent).toBe("teamops");
});

it("drops a tag or description draft when the page moves to another machine", async () => {
  const user = userEvent.setup();
  const { requests, router } = renderReadMachine(storyAnswers(), "/s/devbox");

  await user.click(await screen.findByRole("button", { name: "Edit tags" }));
  await user.type(within(screen.getByRole("region", { name: "Tags" })).getByLabelText("Key"), "owner");
  await user.click(screen.getByRole("button", { name: "Edit description" }));

  await router.navigate({ to: "/s/$slug", params: { slug: "labbox" } });
  expect(await screen.findByRole("heading", { level: 1, name: "labbox" })).toBeTruthy();
  // The labbox's editors are live; neither holds the devbox draft.
  expect(await screen.findByRole("button", { name: "+ Add description" })).toBeTruthy();
  expect(within(screen.getByRole("region", { name: "Tags" })).queryByLabelText("Key")).toBeNull();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(requests().some(([, init]) => init?.method && init.method !== "GET")).toBe(false);
});

it("marks no other machine as this one", async () => {
  renderMachine(labbox);

  expect(await screen.findByRole("heading", { level: 1, name: "labbox" })).toBeTruthy();
  await waitFor(() => expect(screen.getByRole("group", { name: "No filesystems on labbox" })).toBeTruthy());
  expect(screen.queryByText("This machine")).toBeNull();
});

it("lists only its own Filesystems, in path order with a Mac's Data volume first as /, each by its slug with its size", async () => {
  const items = [
    filesystem("fs_d6jc2s8fctc5g3p2m7h0", "backup", "/Volumes/Backup"),
    filesystem("fs_d6jc2s8fctc5g3p2m7i0", "data", "/System/Volumes/Data", true),
    work,
    { ...filesystem("fs_d6jc2s8fctc5g3p2m7j0", "elsewhere", "/srv"), filesystem: { ...work.filesystem, machine_id: labbox.id, path: "/srv" } },
  ];
  const answers = { ...storyAnswers(), "/api/v1/storage": page([archive, ...items]), "/api/v1/storage/fs_d6jc2s8fctc5g3p2m7i0/path": measuredRoot("fs_d6jc2s8fctc5g3p2m7i0", 2048, { subtree: { ...measure(1, 2048, 8192), last_modified_at: null } }), "/api/v1/storage/fs_d6jc2s8fctc5g3p2m7h0/path": new Failure(501, "NOT_IMPLEMENTED"), [`/api/v1/storage/${work.id}/path`]: { ...archiveRoot, observation: null } };
  renderMachine({ ...devbox, slug: "devbox" }, answers, "/s/devbox?view=filesystems");

  await waitFor(() => expect(lines()).toEqual([
    ["data", "/", "8.0 KiB"],
    ["work", "/mnt/work", "—"],
    ["backup", "/Volumes/Backup", "—"],
  ]));
  expect(screen.getByRole("link", { name: "Open filesystem data" }).getAttribute("href")).toBe("/s/data");
});

it.each([
  ["not built", new Failure(501, "NOT_IMPLEMENTED")],
  ["forbidden", new Failure(403, "FORBIDDEN")],
])("keeps the header and says why the Filesystems could not be listed when listStorage is %s", async (_, failure) => {
  renderMachine(devbox, { ...storyAnswers(), "/api/v1/storage": failure });

  expect(await screen.findByTitle(failure.code)).toBeTruthy();
  expect(screen.getByRole("heading", { level: 1, name: "devbox" })).toBeTruthy();
  expect(screen.queryByRole("list", { name: "Filesystems on devbox" })).toBeNull();
});

it("shows no machine as this one when the record cannot be read", async () => {
  renderMachine(devbox, { ...storyAnswers(), "/api/v1/record": new Failure(500, "INTERNAL"), "/api/v1/storage": page([]) });

  await waitFor(() => expect(screen.getByRole("group", { name: "No filesystems on devbox" })).toBeTruthy());
  expect(screen.queryByText("This machine")).toBeNull();
  expect(record.own_machine.id).toBe(devbox.id);
});

/** rootFS is devbox's Filesystem at `/`, with an inventory in use; data starts at /data and work at /mnt/work. */
const rootFS = { ...filesystem("fs_d6jc2s8fctc5g3p2m7k0", "devroot", "/"), inventory_id: "inv_d6jd41gfctc5g3p2m7m0" };
const dataFS = { ...filesystem("fs_d6jc2s8fctc5g3p2m7l0", "bulk", "/data"), inventory_id: "inv_d6jd41gfctc5g3p2m7n0" };

/** treeAnswers are the story's, with devbox holding rootFS, dataFS and work, and their Overviews. */
function treeAnswers(): Record<string, unknown> {
  return {
    ...storyAnswers(),
    "/api/v1/storage": page([archive, dataFS, rootFS, work]),
    [`/api/v1/storage/${rootFS.id}/usage`]: {
      ...workUsage,
      storage_id: rootFS.id,
      inventory_id: rootFS.inventory_id,
      subtree: measure(12, 12288),
      direct: measure(0, 0),
      children: [
        { path: "home", kind: "directory", subtree: measure(10, 10240, 6144) },
        { path: "data", kind: "directory", subtree: measure(0, 0) },
        { path: "mnt", kind: "directory", subtree: measure(2, 2048, 4096) },
      ],
    },
    [`/api/v1/storage/${dataFS.id}/usage`]: { ...workUsage, storage_id: dataFS.id, subtree: measure(7, 5 * 1024 ** 3, 4 * 1024 ** 3) },
  };
}

/** folderRows are the Folders table's rows, each its name and its value. */
function folderRows() {
  const table = within(screen.getByRole("region", { name: "Folders" })).getByRole("table");
  return within(table).getAllByRole("row").slice(1).map((row) => [row.querySelector(".overview-name-line")?.textContent ?? row.querySelector(".overview-name")?.textContent, row.querySelectorAll(".overview-number")[0]?.textContent]);
}

it("opens a bare address on the Overview of its Filesystem at /, with every other Filesystem as a volume row of its own Overview's figures", async () => {
  const { fetcher, router } = renderMachine(devbox, treeAnswers());
  // The machine's page names its view in a bare address, spelled as every link spells it.

  await waitFor(() => expect(router.state.location.search).toEqual({ view: "overview" }));
  await waitFor(() => expect(folderRows()).toEqual([
    ["data", "4.0 GiB"],
    ["home", "6.0 KiB"],
    ["mnt", "4.0 KiB"],
  ]));
  const requests = fetcher.mock.calls.map((call) => String(call[0]));
  expect(requests).toContain(`/api/v1/storage/${rootFS.id}/usage?${pageQuery}&path=`);
  expect(requests).toContain(`/api/v1/storage/${dataFS.id}/usage?path=`);
  // No total of the machine is made: the strip is the root Filesystem's own, the volume excluded.
  expect(screen.getByRole("region", { name: "Totals" }).textContent).toBe("—on disk12files");
  // The totals lead with the space on disk, unknown here; the length is the figure's hover.
  expect(screen.getByRole("region", { name: "Totals" }).querySelector(".overview-total")?.getAttribute("title")).toBe("On disk: unavailable · Apparent size: 12.0 KiB");
  expect(screen.getByText("Separate volume · excluded from this total")).toBeTruthy();
  expect(screen.getByRole("link", { name: "Open filesystem bulk" }).getAttribute("href")).toBe("/s/bulk");
  expect(screen.getByText("a volume inside")).toBeTruthy();
  // The header links the machine's Filesystems.
  expect((await screen.findByRole("link", { name: "3 filesystems" })).getAttribute("href")).toBe("/s/devbox?view=filesystems");
  expect(screen.getByRole("group", { name: "Size or files" }).textContent).toBe("SizeFiles");
});

it("opens the Overview of its Filesystem at / when a read-only server refuses the machine's", async () => {
  renderMachine(devbox, { ...treeAnswers(), [`/api/v1/machines/${devbox.id}/usage`]: new Failure(403, "READ_ONLY") }, "/s/devbox?view=overview");

  await waitFor(() => expect(folderRows()).toEqual([
    ["data", "4.0 GiB"],
    ["home", "6.0 KiB"],
    ["mnt", "4.0 KiB"],
  ]));
  expect(screen.queryByTitle("READ_ONLY")).toBeNull();
});

it("asks a read-only server for the Overview of its Filesystem at / alone, not the machine's it refuses", async () => {
  const root = measuredRoot(rootFS.id, 12288, { inventory_id: rootFS.inventory_id, subtree: { ...measure(12, 12288, 10240), last_modified_at: null } });
  const { fetcher } = renderMachine(devbox, { ...treeAnswers(), [`/api/v1/storage/${rootFS.id}/path`]: root, "/api/v1/record": readOnlyRecord, [`/api/v1/machines/${devbox.id}/usage`]: new Failure(403, "READ_ONLY") }, "/s/devbox?view=overview");

  await waitFor(() => expect(folderRows()).toEqual([
    ["data", "4.0 GiB"],
    ["home", "6.0 KiB"],
    ["mnt", "4.0 KiB"],
  ]));
  expect(fetcher.mock.calls.filter(([input]) => String(input).startsWith(`/api/v1/machines/${devbox.id}/usage`))).toEqual([]);
  // The header and the Overview's strip say whose total it is: not the machine's.
  expect(within(await treeHeader()).getByLabelText("Path facts").textContent).toBe("On the filesystem at / · 10.0 KiB on disk in 12 files · refreshed 3d ago · 3 filesystems");
  expect(screen.getByTestId("scope-strip").textContent).toMatch(/^On the filesystem at \/ of devbox · — in 12 files · /);
});

it("shows the Overview of its Filesystem at / failing as any read, under the header", async () => {
  renderMachine(devbox, { ...treeAnswers(), [`/api/v1/storage/${rootFS.id}/usage`]: new Failure(501, "NOT_IMPLEMENTED") }, "/s/devbox?view=overview");

  expect(await screen.findByTitle("NOT_IMPLEMENTED")).toBeTruthy();
  expect(screen.getByRole("heading", { level: 1, name: "devbox" })).toBeTruthy();
});

it("dashes a volume whose Overview cannot be read", async () => {
  renderMachine(devbox, { ...treeAnswers(), [`/api/v1/storage/${dataFS.id}/usage`]: new Failure(409, "INVENTORY_REQUIRED") }, "/s/devbox?view=overview");

  await waitFor(() => expect(folderRows()[0]).toEqual(["data", "—"]));
});

/** machineAnswers are treeAnswers with devbox's own Overview: one tree from /, its volume /data a folder, work left out. */
function machineAnswers(): Record<string, unknown> {
  const { storage_id: _storage, inventory_id: _inventory, ...figures } = workUsage;
  const inputs = [
    { storage_id: rootFS.id, inventory_id: rootFS.inventory_id, path: "/", observed_at: workUsage.observed_at },
    { storage_id: dataFS.id, inventory_id: dataFS.inventory_id, path: "/data", observed_at: workUsage.observed_at },
  ];
  return {
    ...treeAnswers(),
    [`/api/v1/machines/${devbox.id}/usage`]: {
      ...figures,
      machine_id: devbox.id,
      path: "/",
      inputs,
      observed_from: { storage_id: rootFS.id, inventory_id: rootFS.inventory_id },
      subtree: measure(19, 5 * 1024 ** 3 + 12288),
      direct: measure(0, 0),
      children: [
        { path: "/home", kind: "directory", subtree: measure(10, 10240, 6144) },
        { path: "/data", kind: "directory", subtree: measure(7, 5 * 1024 ** 3, 4 * 1024 ** 3) },
        { path: "/mnt", kind: "directory", subtree: measure(2, 2048, 4096) },
      ],
      uncounted_filesystems: [{ storage_id: work.id, path: "/mnt/work", reason: "no_inventory" }],
    },
  };
}

it("reads the machine's own Overview where the server has one, each volume an ordinary folder row of its figures that opens it", async () => {
  const { fetcher } = renderMachine(devbox, machineAnswers(), "/s/devbox?view=overview");

  await waitFor(() => expect(folderRows()).toEqual([
    ["data", "4.0 GiB"],
    ["home", "6.0 KiB"],
    ["mnt", "4.0 KiB"],
  ]));
  // One total of the machine, the volume counted in it, and no volume row apart.
  expect(screen.getByRole("region", { name: "Totals" }).textContent).toBe("—on disk19files");
  expect(screen.getByRole("region", { name: "Totals" }).querySelector(".overview-total")?.getAttribute("title")).toBe("On disk: unavailable · Apparent size: 5.0 GiB");
  expect(screen.queryByText("Separate volume · excluded from this total")).toBeNull();
  const folders = within(screen.getByRole("region", { name: "Folders" }));
  expect(folders.getByRole("link", { name: "data" }).getAttribute("href")).toBe("/s/bulk?view=overview");
  expect(folders.getByRole("link", { name: "home" }).getAttribute("href")).toBe("/s/devroot/home?view=overview");
  const requests = fetcher.mock.calls.map((call) => String(call[0]));
  expect(requests).toContain(`/api/v1/machines/${devbox.id}/usage?${pageQuery}`);
  expect(requests).not.toContain(`/api/v1/storage/${dataFS.id}/usage?path=`);
});

it.each(["overview", "inside", "paths"])("heads the machine's %s with the total of its Filesystems that its Overview gives, and how many it does not count", async (view) => {
  const answers = withMachineRead(machineAnswers(), { subtree: measure(19, 5 * 1024 ** 3 + 12288, 4 * 1024 ** 3 + 10240) });
  renderMachine(devbox, { ...answers, [`/api/v1/storage/${rootFS.id}/path`]: measuredRoot(rootFS.id, 12288) }, `/s/devbox?view=${view}`);

  const header = await treeHeader();
  await waitFor(() => expect(within(header).getByLabelText("Path facts").textContent).toBe("4.0 GiB on disk in 19 files · inventory of 24 Nov 2026 · 3 filesystems, 1 not counted"));
  expect(header.textContent).not.toContain("This path's last measurement");
  if (view === "overview") expect(screen.getByTestId("scope-strip").textContent).toBe("On machine devbox · 4.0 GiB in 19 files · inventory of 24 Nov 2026, 03:10 UTC");
});

it("says the machine's total could not be read, and whose figures the header gives instead", async () => {
  renderMachine(devbox, { ...treeAnswers(), [`/api/v1/storage/${rootFS.id}/path`]: measuredRoot(rootFS.id, 12288), [`/api/v1/machines/${devbox.id}/usage`]: new Failure(409, "INVENTORY_NOT_USABLE") }, "/s/devbox?view=overview");

  const header = await treeHeader();
  expect(await within(header).findByText("The total of this machine could not be read.")).toBeTruthy();
  expect((await within(header).findByLabelText("Path facts")).textContent).toMatch(/^On the filesystem at \/ · /);
  await waitFor(() => expect(screen.getByTestId("scope-strip").textContent).toBe("On machine devbox"));
});

it("gives no figure, not one Filesystem's either, while the machine's total is being read", async () => {
  const { fetcher } = renderMachine(devbox, { ...treeAnswers(), [`/api/v1/storage/${rootFS.id}/path`]: measuredRoot(rootFS.id, 12288), [`/api/v1/machines/${devbox.id}/usage`]: () => new Promise(() => undefined) }, "/s/devbox?view=inside");

  const header = await treeHeader();
  await waitFor(() => expect(fetcher.mock.calls.filter(([input]) => String(input).startsWith(`/api/v1/storage/${rootFS.id}/path`))).toHaveLength(1));
  await act(async () => undefined);
  expect(within(header).getByLabelText("Path facts").textContent).toBe(" · 3 filesystems");
});

it("opens, from the date of the machine's total, the inventory that has that date", async () => {
  const user = userEvent.setup();
  const inventory = (storage: Storage, finished: string) => ({ ...archiveInUse, id: storage.inventory_id, storage_id: storage.id, result: { ...archiveInUse.result, listing_finished_at: finished } });
  renderMachine(devbox, {
    ...withMachineRead(machineAnswers(), { observed_at: "2026-10-02T00:00:00Z", observed_from: { storage_id: dataFS.id, inventory_id: dataFS.inventory_id } }),
    [`/api/v1/storage/${dataFS.id}`]: dataFS,
    [`/api/v1/storage/${rootFS.id}`]: rootFS,
    [`/api/v1/inventories/${rootFS.inventory_id}`]: inventory(rootFS, "2026-11-24T03:10:00Z"),
    [`/api/v1/inventories/${dataFS.inventory_id}`]: inventory(dataFS, "2026-10-02T00:00:00Z"),
  }, "/s/devbox?view=inside");

  await user.click(await screen.findByRole("button", { name: "inventory of 2 Oct 2026" }));
  const details = await screen.findByRole("region", { name: "Inventory in use" });
  expect(within(details).getByRole("link", { name: "All inventories" }).getAttribute("href")).toBe(`/inventories/bulk?inventory=${dataFS.inventory_id}`);
});

it("names each Filesystem the machine's Overview left out, and why, in the Folders panel", async () => {
  renderMachine(devbox, machineAnswers(), "/s/devbox?view=overview");

  const folders = within(await screen.findByRole("region", { name: "Folders" }));
  await waitFor(() => expect(folders.getByText(/^Not counted:/).textContent).toBe("Not counted: work, no inventory."));
  expect(folders.getByRole("link", { name: "work" }).getAttribute("href")).toBe("/s/work");
});

/** machineRead is machineAnswers's Overview of devbox, changed by `change`. */
function withMachineRead(answers: Record<string, unknown>, change: Record<string, unknown>) {
  const address = `/api/v1/machines/${devbox.id}/usage`;
  return { ...answers, [address]: { ...(answers[address] as Record<string, unknown>), ...change } };
}

it("gives a volume's folder no description or last write from the entries of the Filesystem at /", async () => {
  const listed = { ...workUsage, inventory_id: rootFS.inventory_id };
  const entries = entryPage(listed, [
    folder("home", "directory", 10, 10240, "2026-11-21T00:00:00Z", "Home folders"),
    folder("data", "directory", 0, 0, "2026-11-20T00:00:00Z", "Empty mount point"),
  ]);
  renderMachine(devbox, { ...machineAnswers(), [`/api/v1/storage/${rootFS.id}/entries`]: entries }, "/s/devbox?view=overview");

  const folders = await screen.findByRole("region", { name: "Folders" });
  await waitFor(() => expect(within(folders).getByText("Home folders")).toBeTruthy());
  const data = within(folders).getByRole("link", { name: "data" }).closest("tr") as HTMLElement;
  expect(data.querySelector(".overview-description")).toBeNull();
  expect(data.querySelectorAll(".overview-number")[2]?.textContent).toBe("—");
});

it("shows the machine's own Overview although the read of its Filesystem at / fails", async () => {
  renderMachine(devbox, { ...machineAnswers(), [`/api/v1/storage/${rootFS.id}/usage`]: new Failure(500, "INTERNAL") }, "/s/devbox?view=overview");

  await waitFor(() => expect(screen.getByRole("region", { name: "Totals" }).textContent).toBe("—on disk19files"));
  expect(screen.getByRole("region", { name: "Totals" }).querySelector(".overview-total")?.getAttribute("title")).toBe("On disk: unavailable · Apparent size: 5.0 GiB");
});

it("shows the machine's Overview failing before its Filesystem at / having no inventory", async () => {
  renderMachine(devbox, {
    ...machineAnswers(),
    [`/api/v1/storage/${rootFS.id}/usage`]: new Failure(409, "INVENTORY_REQUIRED"),
    [`/api/v1/machines/${devbox.id}/usage`]: new Failure(500, "INTERNAL"),
  }, "/s/devbox?view=overview");
  expect(await screen.findByTitle("INTERNAL")).toBeTruthy();
  expect(document.body.textContent).not.toContain("has no inventory in use");
});

it("counts the Tags of the machine's Overview over every Filesystem of the machine, each value opening its Registered paths", async () => {
  const value = { value: "ml", path_count: 1, file_count: 7, size_bytes: 5 * 1024 ** 3, allocated_bytes: null, estimated_storage_cost: null, cost_unknown_count: 0, last_modified_at: null, unobserved_count: 0, truncated_count: 0, oldest_observed_at: null, newest_observed_at: null };
  const { fetcher } = renderMachine(devbox, {
    ...machineAnswers(),
    "/api/v1/tag-keys": page([{ key: "team", path_count: 1, value_count: 1 }]),
    "/api/v1/paths/query": { items: [], total: 1, next_cursor: null, groups: { team: { basis: "subtree", storages: [], overlaps: false, total_values: 1, values: [value] } } },
  }, "/s/devbox?view=overview");

  await screen.findByRole("region", { name: "Folders" });
  // The machine's header has its own Tags; the Overview's panel is the last.
  const tags = within(screen.getByRole("region", { name: "Tags by size" }));
  await waitFor(() => expect(tags.getByRole("link", { name: "team ml" }).getAttribute("href")).toMatch(/^\/s\/devbox\?view=paths&/));
  const query = (fetcher.mock.calls as unknown as [string, RequestInit][]).find((call) => call[0].startsWith("/api/v1/paths/query"));
  expect(JSON.parse(String(query?.[1].body)).filter.storage_ids.sort()).toEqual([dataFS.id, rootFS.id, work.id].sort());
});

it("counts the tag of the root of a machine's only Filesystem in the machine's Tags, as its Registered paths lists it", async () => {
  const value = { value: "ml", path_count: 1, file_count: 12, size_bytes: 12288, allocated_bytes: null, estimated_storage_cost: null, cost_unknown_count: 0, last_modified_at: null, unobserved_count: 0, truncated_count: 0, oldest_observed_at: null, newest_observed_at: null };
  const root = { ...archiveRoot, storage_id: rootFS.id, tags: { team: "ml" }, effective_tags: { team: { value: "ml", inherited: false, inherited_from: null } } };
  const answers = withMachineRead({
    ...machineAnswers(),
    "/api/v1/storage": page([archive, rootFS]),
    "/api/v1/tag-keys": page([{ key: "team", path_count: 1, value_count: 1 }]),
    "/api/v1/paths/query": { items: [root], total: 1, next_cursor: null, groups: { team: { basis: "subtree", storages: [], overlaps: false, total_values: 1, values: [value] } } },
  }, { inputs: [{ storage_id: rootFS.id, inventory_id: rootFS.inventory_id, path: "/", observed_at: workUsage.observed_at }], uncounted_filesystems: [] });
  renderMachine(devbox, answers, "/s/devbox?view=overview");

  await screen.findByRole("region", { name: "Folders" });
  const tags = within(screen.getByRole("region", { name: "Tags by size" }));
  await waitFor(() => expect(tags.getByRole("link", { name: "team ml" }).getAttribute("href")).toMatch(/^\/s\/devbox\?view=paths&/));
  expect(tags.queryByText("No tags on the registered paths below here yet.")).toBeNull();
});

it("offers no folder lists read from entries on the machine's own Overview", async () => {
  renderMachine(devbox, machineAnswers(), "/s/devbox?view=overview");

  // With nothing else to look at, Worth a look is left out; the registered paths are in the record.
  expect(await screen.findByRole("region", { name: "Own size of registered paths" })).toBeTruthy();
  expect(screen.queryByRole("region", { name: "Worth a look" })).toBeNull();
});

it("never folds a volume's folder into the smaller folders on the machine's own Overview", async () => {
  const folders = Array.from({ length: 11 }, (_, index) => ({ path: `/f${String(index).padStart(2, "0")}`, kind: "directory", subtree: measure(2, 2048) }));
  renderMachine(devbox, withMachineRead(machineAnswers(), { children: [...folders, { path: "/data", kind: "directory", subtree: measure(1, 1) }] }), "/s/devbox?view=overview");

  const panel = within(await screen.findByRole("region", { name: "Folders" }));
  await waitFor(() => expect(panel.getByRole("link", { name: "data" }).getAttribute("href")).toBe("/s/bulk?view=overview"));
  expect(panel.getByText("+ 1 smaller folder")).toBeTruthy();
});

it("opens a bare address on Files where its Filesystem at / has no inventory, and offers every view in its own address", async () => {
  const answers = { ...treeAnswers(), "/api/v1/storage": page([{ ...rootFS, inventory_id: null }, work]) };
  const { router } = renderMachine(devbox, answers);

  expect(await screen.findByText(`browse ${rootFS.id} at /s/devbox`)).toBeTruthy();
  expect(router.state.location.search).toEqual({ view: "inside" });
  const views = screen.getByRole("navigation", { name: "Machine views" });
  expect(within(views).getAllByRole("link").map((link) => [link.textContent, link.getAttribute("href")])).toEqual([
    ["Registered paths", "/s/devbox?view=paths"],
    ["Files", "/s/devbox?view=inside"],
    ["Overview", "/s/devbox?view=overview"],
  ]);
  // Away from Overview the header's line is the count of the machine's Filesystems alone.
  expect(screen.getByRole("link", { name: "2 filesystems" }).closest("p")?.textContent).toBe("2 filesystems");
});

it("narrows Registered paths to the machine's own Filesystems", async () => {
  renderMachine(devbox, treeAnswers(), "/s/devbox?view=paths");

  expect(await screen.findByText(`paths of ${dataFS.id} ${rootFS.id} ${work.id}`)).toBeTruthy();
});

it("lists the Filesystems under view=filesystems, under the machine in the breadcrumb", async () => {
  renderMachine(devbox, treeAnswers(), "/s/devbox?view=filesystems");

  await waitFor(() => expect(lines().map((line) => line[0])).toEqual(["devroot", "bulk", "work"]));
  const crumbs = screen.getByRole("navigation", { name: "Path location" });
  expect(within(crumbs).getByRole("link", { name: "devbox" }).getAttribute("href")).toBe("/s/devbox");
  expect(crumbs.textContent).toContain("Filesystems");
  expect(screen.queryByRole("navigation", { name: "Machine views" })).toBeNull();
});

/** renderStory renders the machine page of `machine` at `address` over the machine story of v1-machine. */
function renderStory(address: string, story: MachineStory = {}, machine: Machine = { ...devbox, filesystem_count: 7 }) {
  const api = serveMachine(story);
  const root = createRootRoute({ component: () => <MachinePage machine={machine} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [address] }) });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);
  return { ...api, client, router };
}

/** titleRow is the row of the machine's heading in its tree's header, where its actions are. */
async function titleRow() {
  return within(await treeHeader()).getByRole("heading", { level: 1, name: "devbox" }).closest(".location-title-row") as HTMLElement;
}

/** treeHeader is the machine's header once its tree is shown, which replaces the header shown while the page loads. */
async function treeHeader() {
  await screen.findByRole("navigation", { name: "Machine views" });
  return screen.getByRole("region", { name: "About this machine" });
}

/** everyRoot gives each Filesystem's root 2.0 KiB in 3 files from its listing, with unknown allocation. */
const everyRoot = Object.fromEntries(machineStorage.map((storage) => [storage.id, measuredRoot(storage.id, 2048, { subtree: { file_count: 3, size_bytes: 2048, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 4, last_modified_at: null } })]));

/** refreshing is the record that lists a whole storage itself, so the machine's Refresh is offered. */
const refreshing = ["inventory.create"];

it("gives the root's line the totals of the strip on the Overview, with the inventory's details, and the refresh's figures under it", async () => {
  const user = userEvent.setup();
  const inventory = { ...rootInventory, result: { ...rootInventory.result, file_count: 6, size_bytes: 6042 } };
  renderStory("/s/devbox?view=overview", { inventory, overview: { subtree: measure(6, 6042) } });

  const about = await treeHeader();
  await waitFor(() => expect(within(about).getByLabelText("Path facts").textContent).toBe("On the filesystem at / · — on disk in 6 files · inventory of 24 Nov 2026 · 7 filesystems"));
  expect(within(about).getByText(/^This path's last measurement/).textContent).toBe("This path's last measurement in the record is — on disk in 3 files, taken 3d ago.");
  expect(screen.getByTestId("scope-strip").textContent).toMatch(/^On the filesystem at \/ of devbox · — in 6 files · inventory of \d+ \w{3} \d{4}, \d\d:\d\d UTC$/);
  // The strip has the totals of the Filesystem at /.
  const strip = await screen.findByRole("region", { name: "Totals" });
  await waitFor(() => expect([...strip.querySelectorAll(".overview-total-value")].slice(0, 2).map((cell) => cell.textContent)).toEqual(["—", "6"]));
  expect(strip.querySelector(".overview-total")?.getAttribute("title")).toBe("On disk: unavailable · Apparent size: 5.9 KiB");
  await user.click(within(about).getByRole("button", { name: /^inventory of/ }));
  const details = within(about).getByRole("region", { name: "Inventory in use" });
  await waitFor(() => expect(details.textContent).toContain(rootInventory.id));
  // The details count the inventory's files and give their space on disk, unknown here, with their apparent size in hover.
  await waitFor(() => expect([...details.querySelectorAll(".inventory-chip-fact-row")].map((row) => row.textContent)).toEqual(expect.arrayContaining(["Files6", "On disk—"])));
  expect(within(details).getByTitle("On disk: unavailable · Apparent size: 5.9 KiB").textContent).toBe("—");
});

it("keeps the root's line of the Filesystem at / in the header, ending with the count, and Refresh in the title row", async () => {
  const user = userEvent.setup();
  const { posts } = renderStory("/s/devbox?view=inside");

  const about = await treeHeader();
  await waitFor(() => expect(within(about).getByLabelText("Path facts").textContent).toMatch(/^On the filesystem at \/ · 8\.0 KiB on disk in 40 files · inventory of .+ · 7 filesystems$/));
  const line = within(about).getByLabelText("Path facts");
  expect(within(line).getByRole("link", { name: "7 filesystems" }).getAttribute("href")).toBe("/s/devbox?view=filesystems");
  // It follows the description and tags, and comes before the tree.
  expect(within(about).getByRole("region", { name: "Tags" }).compareDocumentPosition(line) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(line.compareDocumentPosition(screen.getByText(`browse ${ROOT} at /s/devbox`)) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  // Its words naming the inventory open the inventory's details, which end with its inventories page.
  await user.click(within(line).getByRole("button", { name: /inventory of/ }));
  const details = within(about).getByRole("region", { name: "Inventory in use" });
  expect(within(details).getByRole("link", { name: "All inventories" }).getAttribute("href")).toBe(`/inventories/root?inventory=${rootInventory.id}`);
  // Refresh sits at the title row's right, lists the Filesystem at / again, and says what came of it under the line.
  const refresh = within(await titleRow()).getByRole("button", { name: "Refresh" });
  expect(refresh.closest(".location-actions")).toBeTruthy();
  await user.click(refresh);
  expect(await within(about).findByText(/^Inventory started/)).toBeTruthy();
  const result = await within(about).findByText(/^Refreshed from a new inventory\./, {}, { timeout: 6000 });
  expect(line.compareDocumentPosition(result) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(within(about).queryByText(/^Inventory started/)).toBeNull();
  expect(posts).toContainEqual({ path: `/storage/${ROOT}/inventories`, at: null });
  // Its title, Details and tags stay on its own page.
  expect(within(about).queryByRole("button", { name: "Details" })).toBeNull();
  expect(within(about).getAllByRole("heading").map((heading) => heading.textContent)).toEqual(["devbox"]);
}, 15_000);

it("shows an inventory that needs attention although the root's own read failed", async () => {
  const failed = { ...archiveFailed, id: "inv_00000000000000000003", storage_id: ROOT };
  renderStory("/s/devbox?view=inside", { roots: { [ROOT]: new Failure(503, "UNAVAILABLE", "the record is busy") }, listed: [failed] });

  const about = await treeHeader();
  const strip = await within(about).findByRole("region", { name: "Inventory needing attention" });
  expect(strip.textContent).toContain("Failed");
  // The root's line is the count alone, with no Refresh.
  expect(within(about).queryByLabelText("Path facts")).toBeNull();
  expect(within(about).getByRole("link", { name: "7 filesystems" })).toBeTruthy();
  expect(within(await titleRow()).queryByRole("button", { name: /Refresh/ })).toBeNull();
});

it("opens the Overview of the Filesystem at / from the root's line", async () => {
  renderStory("/s/devbox?view=inside", { roots: { [ROOT]: unmeasuredRoot(ROOT) } });

  expect((await screen.findByRole("link", { name: "See sizes in Overview" })).getAttribute("href")).toBe("/s/root?view=overview");
});

it("keeps the root line's figures plain, and leaves what the listing could not read to Files' own line", async () => {
  browse.real = true;
  const exclusions = { permission_denied: 0, nested_mount: 5, symlink: 0, over_budget: 0, io_error: 6 };
  const listing = { source: "inventory", inventory_id: rootInventory.id, observed_at: rootInventory.result.listing_finished_at, current_through: rootInventory.result.current_through, coverage: "truncated" } as const;
  renderStory("/s/devbox?view=inside", {
    roots: { [ROOT]: measuredRoot(ROOT, 2048, { source: "inventory", inventory_id: rootInventory.id, coverage: "truncated", exclusions }) },
    entries: { [ROOT]: { path: "", items: [], total: 0, next_cursor: null, hidden_automatic_count: 0, listing, warnings: [{ code: "unread_entries", count: 5 }] } },
  });

  const line = await treeHeader();
  await waitFor(() => expect(within(line).getByLabelText("Path facts").textContent).toMatch(/^On the filesystem at \/ · — on disk in 3 files · inventory of \d+ \w{3} \d{4} · 7 filesystems$/));
  // The figure's hover is its two sizes, plain, with nothing of the coverage; the date's is its time.
  expect([...within(line).getByLabelText("Path facts").querySelectorAll("[title]:not(time)")].map((node) => node.getAttribute("title"))).toEqual(["On disk: unavailable · Apparent size: 2.0 KiB"]);
  // Files' own line names what its listing could not read; nothing else does until a read says so.
  expect(await screen.findByText("5 entries could not be read in this inventory.")).toBeTruthy();
  expect(screen.queryByText(/could not open|not counting|Couldn't open/)).toBeNull();
});

it("names the saved root's mount exclusions once on its Filesystem row", async () => {
  const exclusions = { permission_denied: 0, nested_mount: 2, symlink: 0, over_budget: 0, io_error: 0 };
  renderStory("/s/devbox?view=filesystems", {
    roots: { [ROOT]: measuredRoot(ROOT, 2048, { exclusions }) },
  });

  const note = await screen.findByText("2 folders here are on other disks and are not counted");
  expect(note.closest(".machine-filesystem")?.querySelector(".machine-filesystem-size")).toBeTruthy();
  expect(screen.getAllByText(note.textContent!)).toHaveLength(1);
});

it("has no root line or Refresh where the page is the list", async () => {
  renderStory("/s/labbox", { features: refreshing }, labbox);

  await waitFor(() => expect(screen.getByRole("list", { name: "Filesystems on labbox" }).textContent).toContain("/data"));
  expect(screen.queryByLabelText("Path facts")).toBeNull();
  expect(screen.queryByRole("button", { name: /Refresh/ })).toBeNull();
  // The same compact header: the name with its copy button, then the description and tags.
  expect(screen.getByRole("button", { name: `Copy machine ID ${labbox.id}` })).toBeTruthy();
  const header = screen.getByRole("region", { name: "About this machine" });
  expect(screen.getByRole("region", { name: "Description" }).parentElement).toBe(header);
  expect(within(header).getByRole("region", { name: "Tags" })).toBeTruthy();

  cleanup();
  renderStory("/s/devbox?view=filesystems", { features: refreshing });
  await waitFor(() => expect(lines()).toHaveLength(7));
  expect(screen.queryByLabelText("Path facts")).toBeNull();
  expect(screen.queryByRole("button", { name: /Refresh/ })).toBeNull();
});

it("refreshes the whole machine: a new listing of each Filesystem with first run's progress without measured allocation, then each measured from its listing", async () => {
  const user = userEvent.setup();
  const running = { status: "running", progress: { entry_count: 412_318, size_bytes: 38 * 1024 ** 3, allocated_bytes: null, updated_at: "2026-11-25T10:00:00Z" } } as const;
  const { posts, fetcher } = renderStory("/s/devbox?view=inside", {
    features: refreshing,
    roots: everyRoot,
    scripts: { [HOME]: [running, {}] },
    refused: { [SRV]: new Failure(409, "ON_OTHER_MACHINE", "the Filesystem is on another machine") },
  });

  const title = await titleRow();
  const refresh = await within(title).findByRole("button", { name: "Refresh this machine" });
  expect(refresh.getAttribute("title")).toBe("Lists each Filesystem of this machine again. When a new inventory is put in use, eligible registered paths are refreshed from it. Newer observations are kept. It never runs on page load.");
  expect(within(title).queryByRole("button", { name: "Refresh" })).toBeNull();
  await user.click(refresh);

  // While it runs: first run's strip and one row per Filesystem in path order, the one on another machine left out.
  const about = screen.getByRole("region", { name: "About this machine" });
  const rows = await within(about).findByRole("list", { name: "Refreshing" });
  await waitFor(() => expect([...rows.querySelectorAll(".setup-title")].map((row) => row.textContent)).toEqual(["/", "/home", "/home/u/.cache", "/mnt/usb", "/workspaces", "/workspaces/app/node_modules"]));
  expect(within(about).getByRole("region", { name: "Refresh progress" })).toBeTruthy();
  expect(within(about).getByText("Refresh details")).toBeTruthy();
  expect(screen.queryByText(/scan/i)).toBeNull();
  await waitFor(() => expect(within(rows).getByText(/^Reading · 412,318 items · — on disk so far · \d:\d\d$/)).toBeTruthy());
  expect(within(title).getByRole("button", { name: "Refresh this machine" }).hasAttribute("disabled")).toBe(true);

  // Done: each row its result line, and the result's sentences, the skipped one said once.
  expect(await within(about).findByText(/^Varve refreshed 6 places in /, {}, { timeout: 6000 })).toBeTruthy();
  expect(within(about).getByText("1 filesystem is on another machine and was not read.")).toBeTruthy();
  expect(within(rows).getAllByText("Done")).toHaveLength(6);
  expect(within(rows).getAllByText("3 files · — on disk")).toHaveLength(6);
  expect(within(about).getByText("6 of 6 places done")).toBeTruthy();

  expect(posts.map((post) => post.path)).toEqual([ROOT, HOME, HOME_CACHE, USB, SRV, WORK, NODE_MODULES].map((id) => `/storage/${id}/inventories`));
  // Each Filesystem's listing is followed by its own ID.
  const followed = fetcher.mock.calls.map(([input]) => String(input)).filter((url) => url.startsWith("/api/v1/inventories/inv_"));
  for (const id of [ROOT, HOME, HOME_CACHE, USB, WORK, NODE_MODULES]) expect(followed).toContain(`/api/v1/inventories/${inventoryOf(id)}`);
}, 15_000);

it("reads the Overview again once a machine refresh has listed and refreshed its Filesystems", async () => {
  const user = userEvent.setup();
  const { fetcher } = renderStory("/s/devbox?view=overview", { features: refreshing, roots: everyRoot });
  const overviewReads = () => fetcher.mock.calls.filter(([input]) => String(input).startsWith(`/api/v1/storage/${ROOT}/usage?`)).length;

  await waitFor(() => expect(overviewReads()).toBeGreaterThan(0));
  const before = overviewReads();
  await user.click(await screen.findByRole("button", { name: "Refresh this machine" }));
  await screen.findByText(/^Varve refreshed \d+ places in /, {}, { timeout: 6000 });
  await waitFor(() => expect(overviewReads()).toBeGreaterThan(before));
}, 15_000);

it("counts a listing the server refuses to refresh from as a failure, never as refreshed", async () => {
  const user = userEvent.setup();
  const refused = (code: "INVALID_REQUEST" | "INVENTORY_NOT_USABLE", message: string, details = {}) => [{ in_use: false, use_error: { code, message, details, request_id: null } }] as const;
  renderStory("/s/devbox?view=inside", {
    features: refreshing,
    roots: everyRoot,
    scripts: {
      [HOME]: [...refused("INVALID_REQUEST", "attached Swath inventory cannot feed a refresh: coverage.unreadable: 17 entries could not be read")],
      [WORK]: [...refused("INVENTORY_NOT_USABLE", "the inventory in use is not the one this refresh must read", { reason: "unreadable" })],
    },
  });

  await user.click(await screen.findByRole("button", { name: "Refresh this machine" }));
  const about = screen.getByRole("region", { name: "About this machine" });
  expect(await within(about).findByText(/^Varve refreshed 5 places in /, {}, { timeout: 6000 })).toBeTruthy();
  expect(within(about).getByText("2 could not be refreshed.")).toBeTruthy();
  const rows = within(about).getByRole("list", { name: "Refreshing" });
  expect(within(rows).queryByText("Listed")).toBeNull();
  // Each row says its own why in the inventory model's sentence, by code or reason; the server's message is never shown.
  const rowOf = (path: string) => within(rows).getByText(path, { selector: ".setup-title" }).closest("li")!;
  expect(within(rowOf("/home")).getByText(/refreshing it from its listing failed: Varve could not put this inventory in use\. \(INVALID_REQUEST\)/)).toBeTruthy();
  const workFailure = within(rowOf("/workspaces")).getByRole("link", { name: "its inventories" }).closest("p");
  expect(workFailure?.textContent).toBe("refreshing it from its listing failed: Varve could not put this inventory in use. This listing cannot be used as it is. Try another listing for this storage. (its inventories)");
  expect(rows.textContent).not.toMatch(/attached Swath inventory|the inventory in use is not the one/);
}, 15_000);

it("says why a listing did not start in a fixed sentence, never the server's message", async () => {
  const user = userEvent.setup();
  renderStory("/s/devbox?view=inside", {
    features: refreshing,
    roots: everyRoot,
    refused: { [HOME]: new Failure(503, "STORAGE_UNREACHABLE", "provider said: AccessDenied for arn:aws:iam::123") },
  });

  await user.click(await screen.findByRole("button", { name: "Refresh this machine" }));
  const about = screen.getByRole("region", { name: "About this machine" });
  await within(about).findByText(/^Varve refreshed \d+ places in /, {}, { timeout: 6000 });
  const rows = within(about).getByRole("list", { name: "Refreshing" });
  const home = within(rows).getByText("/home", { selector: ".setup-title" }).closest("li")!;
  expect(within(home).getByText(/its listing did not start: Varve could not reach it\. \(STORAGE_UNREACHABLE\)/)).toBeTruthy();
  expect(rows.textContent).not.toMatch(/AccessDenied|arn:aws/);
}, 15_000);

it("never refreshes a Filesystem from an older inventory when its new listing is not in use", async () => {
  const user = userEvent.setup();
  const { posts } = renderStory("/s/devbox?view=inside", {
    features: refreshing,
    roots: everyRoot,
    scripts: {
      [ROOT]: [{ in_use: false, use_error: { code: "INVALID_REQUEST", message: "the listing was not kept to one filesystem", details: {}, request_id: null } }],
      [HOME]: [{ status: "failed", in_use: false, error: { code: "LISTING_FAILED", message: "the disk went away", details: {}, request_id: null } }],
      // HOME_CACHE's listing completed but is not reported in use, which is not taken as in use.
      [HOME_CACHE]: [{ in_use: false }],
    },
  });

  await user.click(await screen.findByRole("button", { name: "Refresh this machine" }));
  const about = screen.getByRole("region", { name: "About this machine" });
  await within(about).findByText(/^Varve refreshed 4 places in /, {}, { timeout: 6000 });
  expect(within(about).getByText("3 could not be refreshed.")).toBeTruthy();
  const rows = within(about).getByRole("list", { name: "Refreshing" });
  expect(within(rows).getByText(/refreshing it from its listing failed: Varve could not put this inventory in use\. \(INVALID_REQUEST\)/)).toBeTruthy();
  expect(within(rows).getByText(/its listing did not finish: The listing failed\. \(LISTING_FAILED\)/)).toBeTruthy();
  expect(rows.textContent).not.toMatch(/the listing was not kept|the disk went away/);
  expect(within(rows).queryByText(/Added/)).toBeNull();
  // Nothing is refreshed from an inventory other than the new listing: only the listings were asked for.
  expect(posts.every((post) => post.path.endsWith("/inventories"))).toBe(true);
}, 15_000);

it("keeps the Filesystem at /'s Refresh where the record cannot list a whole storage, and none on another machine's page", async () => {
  renderStory("/s/devbox?view=inside");
  const title = await titleRow();
  expect(await within(title).findByRole("button", { name: "Refresh" })).toBeTruthy();
  expect(within(title).queryByRole("button", { name: "Refresh this machine" })).toBeNull();

  // labbox is another machine: nothing of it can be listed from here.
  cleanup();
  renderStory("/s/labbox", { features: refreshing }, labbox);
  await waitFor(() => expect(screen.getByRole("list", { name: "Filesystems on labbox" }).textContent).toContain("/data"));
  expect(screen.queryByRole("button", { name: /Refresh/ })).toBeNull();
});

it("offers a new machine refresh only while the latest read of the record does, and keeps the last result shown", async () => {
  const user = userEvent.setup();
  const story: MachineStory = { features: refreshing, roots: everyRoot };
  const { client, posts } = renderStory("/s/devbox?view=inside", story);
  const title = await titleRow();
  const offered = () => within(title).queryByRole("button", { name: "Refresh this machine" });

  await user.click(await within(title).findByRole("button", { name: "Refresh this machine" }));
  const about = screen.getByRole("region", { name: "About this machine" });
  await within(about).findByText(/^Varve refreshed 7 places in /, {}, { timeout: 6000 });
  const pressed = posts.length;

  // The record no longer lists a whole storage itself.
  story.features = [];
  await client.invalidateQueries({ queryKey: machineKeys.record });
  await waitFor(() => expect(offered()).toBeNull());
  expect(within(about).getByText(/^Varve refreshed 7 places in /)).toBeTruthy();

  // It does again, then its own machine is another.
  story.features = refreshing;
  await client.invalidateQueries({ queryKey: machineKeys.record });
  await waitFor(() => expect(offered()).toBeTruthy());
  story.machine = labbox;
  await client.invalidateQueries({ queryKey: machineKeys.record });
  await waitFor(() => expect(offered()).toBeNull());
  expect(within(about).getByText(/^Varve refreshed 7 places in /)).toBeTruthy();
  expect(posts).toHaveLength(pressed);
}, 15_000);

it("shows allocated space in a Filesystem row, both labeled sizes and the source in hover, and the length on its phone line", async () => {
  const sparse = measuredRoot(HOME, 10_100_000, { coverage: "truncated", subtree: { file_count: 3, size_bytes: 10_100_000, allocated_bytes: 3_260_416, unsized_files: 0, unmeasured_entries: 0, last_modified_at: null } });
  renderStory("/s/devbox?view=filesystems", { roots: { [HOME]: sparse } });

  await waitFor(() => expect(lines().slice(0, 2)).toEqual([
    ["root", "/", "—"],
    ["home", "/home", "≥3.1 MiB"],
  ]));
  const root = screen.getByRole("link", { name: "Open filesystem root" }).closest("li")!;
  expect(root.querySelector(".machine-filesystem-size [title]")?.getAttribute("title")).toMatch(/^On disk: unavailable · Apparent size: 2\.0 KiB · From the filesystem root · observed /);
  const home = screen.getByRole("link", { name: "Open filesystem home" }).closest("li")!;
  expect(home.querySelector(".machine-filesystem-size [title]")?.getAttribute("title")).toMatch(/^On disk: ≥3\.1 MiB · Apparent size: ≥9\.6 MiB · From the filesystem home · observed /);
  expect(home.querySelector(".overview-mobile-facts")?.textContent).toBe("Apparent size: ≥9.6 MiB");
  expect(home.querySelector("details")).toBeNull();
});
