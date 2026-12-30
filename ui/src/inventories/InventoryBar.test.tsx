import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Inventory } from "../api/v1/inventories";
import type { PathUsage } from "../api/v1/usage";
import { overviewPartsQuery } from "../overview/analysis";
import { type Storage, storageQuery } from "../api/v1/storage";
import { rowKeys } from "../explorer/legacyRows";
import type { StorageResource } from "../explorer/StorageExplorer";
import { answerRecord, archive, work } from "../test/v1";
import { archiveCanceling, archiveFailed, archiveInterrupted, archiveInUse, archiveRefused, archiveRunning, workInUse } from "../test/v1-inventories";
import { attention, InventoryChipDetails, InventoryStrip } from "./InventoryBar";

const resource: StorageResource = { id: archive.id, provider: "s3", slug: "archive" };
const collection = "/api/v1/inventories";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

/**
 * serve answers the storage's read with `inUse` as its inventory in use, and the inventory reads
 * from `items`, newest first. It returns the paths every POST was sent to.
 */
function serve(items: Inventory[], inUse: string | null, storage: Storage = archive) {
  const posts: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const path = url.split("?", 1)[0];
    const reply = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
    if (init?.method === "POST") {
      posts.push(path);
      return reply({ inventory: archiveCanceling, changed: true });
    }
    if (path === `/api/v1/storage/${storage.id}`) return reply({ ...storage, inventory_id: inUse });
    if (path === collection) {
      const query = new URLSearchParams(url.split("?")[1] ?? "");
      const status = query.get("status");
      const matching = items.filter((item) => !status || item.status === status);
      return reply({ items: matching.slice(0, Number(query.get("limit") ?? 100)), total: matching.length, next_cursor: null });
    }
    const found = items.find((item) => path === `${collection}/${item.id}`);
    return found ? reply(found) : reply({ error: { code: "INVENTORY_NOT_FOUND", message: "no inventory has this ID", details: {}, request_id: null } }, 404);
  }));
  return posts;
}

// The header line's words open the details; LocationAddress.test.tsx presses them on a page.
function Bar({ kind, shown }: { kind: "bucket" | "filesystem"; shown: StorageResource }) {
  return <>
    <InventoryChipDetails kind={kind} resource={shown} />
    <InventoryStrip kind={kind} resource={shown} />
  </>;
}

function renderBar(client = new QueryClient({ defaultOptions: { queries: { retry: false } } }), kind: "bucket" | "filesystem" = "bucket", shown = resource) {
  answerRecord(client);
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const rootRoute = createRootRoute({ component: () => <Bar kind={kind} shown={shown} /> });
  const router = createRouter({ routeTree: rootRoute, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);
}

/** factTime is the time a fact of the details names, by its label, as its machine-readable value. */
function factTime(details: HTMLElement, label: string) {
  const term = [...details.querySelectorAll("dt")].find((item) => item.textContent === label);
  return term?.nextElementSibling?.querySelector("time")?.getAttribute("datetime") ?? null;
}

function strip() {
  return screen.findByRole("region", { name: "Inventory needing attention" });
}

describe("the inventory details", () => {
  it("states the inventory in use from the storage's read and the inventory's own", async () => {
    serve([archiveInUse], archiveInUse.id);
    renderBar();

    const details = await screen.findByRole("region", { name: "Inventory in use" });
    await waitFor(() => expect(details.textContent).toContain("In record: Varve's own files"));
    expect(details.textContent).toContain("OriginServer: listed by the server");
    expect(screen.queryByRole("region", { name: "Inventory needing attention" })).toBeNull();
    expect(details.textContent).toContain(`Inventory${archiveInUse.id}`);
    expect(details.textContent).toContain(`Location${archiveInUse.location}`);
    expect(details.textContent).toContain("Objects48,210");
    expect(details.textContent).toContain("Size1.2 TiB");
    expect(within(details).getByText("Access").parentElement?.textContent).toBe("AccessListed with the credentials found on the server");
    expect(details.textContent).toContain("Overview countsCurrent files only");
    expect(screen.getByRole("link", { name: "All inventories" }).getAttribute("href")).toBe(`/inventories/archive?inventory=${archiveInUse.id}`);
  });

  it("names the inventory in use while its details cannot be read", async () => {
    serve([], "inv_d6jd41gfctc5g3p2m7j8");
    renderBar();

    const details = await screen.findByRole("region", { name: "Inventory in use" });
    expect(details.textContent).toContain("inv_d6jd41gfctc5g3p2m7j8");
    expect(screen.getByRole("link", { name: "All inventories" }).getAttribute("href")).toBe("/inventories/archive?inventory=inv_d6jd41gfctc5g3p2m7j8");
    await waitFor(() => expect(details.querySelector("[data-code]")?.getAttribute("data-code")).toBe("INVENTORY_NOT_FOUND"));
    expect(details.textContent).not.toContain("Origin");
  });

  it("states when the inventory in use was published and since when it is in use, each by its own clock", async () => {
    const receipt = { location: archiveInUse.location, manifest_digest: archiveInUse.result.manifest_digest, published_at: "2026-11-24T03:10:04.000000000Z", put_in_use_at: "2026-11-25T08:00:00.000000000Z" };
    serve([archiveInUse], archiveInUse.id, { ...archive, inventory_use: receipt });
    renderBar();

    const details = await screen.findByRole("region", { name: "Inventory in use" });
    await waitFor(() => expect(factTime(details, "Published")).toBe(receipt.published_at));
    expect(factTime(details, "In use since")).toBe(receipt.put_in_use_at);
    // Neither is the inventory's own clock: its listing's end and when it was completed differ from both.
    expect(factTime(details, "Current through")).toBe(archiveInUse.result.listing_finished_at);
  });

  it("leaves out the publication time a receipt does not record, and both times without a receipt", async () => {
    const receipt = { location: archiveInUse.location, manifest_digest: archiveInUse.result.manifest_digest, published_at: null, put_in_use_at: "2026-11-25T08:00:00.000000000Z" };
    serve([archiveInUse], archiveInUse.id, { ...archive, inventory_use: receipt });
    renderBar();

    const details = await screen.findByRole("region", { name: "Inventory in use" });
    await waitFor(() => expect(factTime(details, "In use since")).toBe(receipt.put_in_use_at));
    expect(details.textContent).not.toContain("Published");

    cleanup();
    serve([archiveInUse], archiveInUse.id);
    renderBar();
    const without = await screen.findByRole("region", { name: "Inventory in use" });
    await waitFor(() => expect(without.textContent).toContain("In record: Varve's own files"));
    expect(without.textContent).not.toContain("Published");
    expect(without.textContent).not.toContain("In use since");
  });

  it("is not shown while the storage has no inventory in use", async () => {
    serve([], null);
    renderBar();

    await waitFor(() => expect(vi.mocked(fetch).mock.calls.length).toBeGreaterThan(0));
    expect(screen.queryByRole("region", { name: "Inventory in use" })).toBeNull();
  });

  it("names a Filesystem's files and apparent size, and no access", async () => {
    const folder: StorageResource = { id: work.id, slug: "work", machine: null };
    serve([workInUse], workInUse.id, work);
    renderBar(undefined, "filesystem", folder);

    const details = await screen.findByRole("region", { name: "Inventory in use" });
    await waitFor(() => expect(details.textContent).toContain("Files1,204"));
    // A Filesystem's one size is its space on disk; its files' apparent size is that figure's hover.
    expect(details.textContent).toContain("On disk51.0 MiB");
    expect(details.textContent).not.toContain("Apparent size");
    expect(within(details).getByText("51.0 MiB").getAttribute("title")).toBe("On disk: 51.0 MiB · Apparent size: 50.0 MiB");
    expect(details.textContent).not.toContain("Access");
    expect(details.textContent).not.toContain("Overview counts");
  });
});

describe("a Filesystem's inventory details", () => {
  // The details show volume space from the storage's receipt and clear it when a fresh receipt has no measurement.
  it("shows in the same details the volume space its listing measured, and none once the storage's receipt has none", async () => {
    const used = { ...workInUse, result: { ...workInUse.result, coverage: "truncated" as const, size_bytes: 5 * 1024 * 1024, allocated_bytes: 6 * 1024 * 1024 } };
    const space = { total_bytes: 926 * 1024 ** 3, free_bytes: 110 * 1024 ** 3, available_bytes: 60 * 1024 ** 3, measured_at: "2026-11-09T10:00:00Z" };
    const receipt = { location: used.location, manifest_digest: used.result.manifest_digest, published_at: "2026-11-09T10:05:00Z", put_in_use_at: "2026-11-09T10:06:00Z" };
    serve([used], used.id, { ...work, inventory_use: { ...receipt, space } });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderBar(client, "filesystem", { id: work.id, slug: "work", machine: null, mountedAt: { machine: "devbox", path: "/workspaces" } });

    const details = await screen.findByRole("region", { name: "Inventory in use" });
    // A Filesystem shows one size, its space on disk, with the apparent size of its files in hover.
    await waitFor(() => expect(details.textContent).toContain("On disk6.0 MiB"));
    expect(within(details).getByText("6.0 MiB").getAttribute("title")).toBe("On disk: 6.0 MiB · Apparent size: 5.0 MiB");
    expect(details.textContent).toContain(used.id);
    expect(details.textContent).toContain("Volume spaceVolume mounted at /workspaces · 60.0 GiB available of 926.0 GiB");
    expect(details.textContent).not.toMatch(/used|%/);
    expect(details.textContent).not.toContain("Access");
    expect(screen.getByRole("link", { name: "All inventories" }).getAttribute("href")).toBe(`/inventories/work?inventory=${used.id}`);

    // The same inventory read again with a receipt that records no space shows none: no stale measurement stays.
    serve([used], used.id, { ...work, inventory_use: receipt });
    await client.invalidateQueries({ queryKey: storageQuery(work.id).queryKey });
    await waitFor(() => expect(details.textContent).not.toContain("Volume space"));
    expect(details.textContent).toContain("On disk6.0 MiB");
  });

  // The details show entry counts by kind only when the root's read of them reads the inventory in use.
  const kinds = [{ kind: "directory", entry_count: 80113 }, { kind: "file", entry_count: 1261692 }, { kind: "symlink", entry_count: 12 }] as const;
  const analysisURL = `/api/v1/storage/${work.id}/usage?include=kinds&path=`;

  function renderRootDetails(client: QueryClient) {
    answerRecord(client);
    vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
    const rootRoute = createRootRoute({ component: () => <InventoryChipDetails kind="filesystem" resource={{ id: work.id, slug: "work", machine: null }} /> });
    render(<QueryClientProvider client={client}><RouterProvider router={createRouter({ routeTree: rootRoute, history: createMemoryHistory({ initialEntries: ["/"] }) })} /></QueryClientProvider>);
  }

  it("shows in the same details its entries by kind where the root's analysis reads the inventory in use", async () => {
    serve([workInUse], workInUse.id, work);
    const served = vi.mocked(fetch).getMockImplementation()!;
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => String(input).startsWith(analysisURL) ? Response.json({ path: "", inventory_id: workInUse.id, kinds }) : served(input, init)));
    renderRootDetails(new QueryClient({ defaultOptions: { queries: { retry: false } } }));

    const details = await screen.findByRole("region", { name: "Inventory in use" });
    await waitFor(() => expect(details.textContent).toContain("Entries1,261,692 files, 80,113 directories, 12 symlinks"));
  });

  it("counts no entries where the root's analysis reads another inventory", async () => {
    serve([workInUse], workInUse.id, work);
    const served = vi.mocked(fetch).getMockImplementation()!;
    // The analysis read is held, so the details only ever have the seeded analysis of another inventory.
    let analysisAsked = false;
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (!String(input).startsWith(analysisURL)) return served(input, init);
      analysisAsked = true;
      return new Promise<Response>(() => undefined);
    }));
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const other = { path: "", inventory_id: archiveInUse.id, kinds } as unknown as PathUsage;
    client.setQueryData(overviewPartsQuery(work.id, "", ["kinds"]).queryKey, other);
    renderRootDetails(client);

    const details = await screen.findByRole("region", { name: "Inventory in use" });
    await waitFor(() => expect(details.textContent).toContain("Files1,204"));
    await waitFor(() => expect(analysisAsked).toBe(true));
    expect(client.getQueryData(overviewPartsQuery(work.id, "", ["kinds"]).queryKey)?.inventory_id).toBe(archiveInUse.id);
    expect(details.textContent).not.toContain("Entries");
  });
});

describe("a Bucket's inventory details", () => {
  it("say what its Overview counts: current files only, and no storage class where the inventory in use records none", async () => {
    const unclassified = [{ storage_class: null }];
    for (const [classes, inventoryID, says] of [[unclassified, archiveInUse.id, true], [[{ storage_class: "STANDARD" }], archiveInUse.id, false], [unclassified, archiveRunning.id, false]] as const) {
      serve([archiveInUse], archiveInUse.id);
      const served = vi.mocked(fetch).getMockImplementation()!;
      vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => String(input).startsWith(`/api/v1/storage/${archive.id}/usage?`) ? Response.json({ path: "", inventory_id: inventoryID, classes }) : served(input, init)));
      vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
      const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      answerRecord(client);
      const rootRoute = createRootRoute({ component: () => <InventoryChipDetails kind="bucket" resource={resource} /> });
      render(<QueryClientProvider client={client}><RouterProvider router={createRouter({ routeTree: rootRoute, history: createMemoryHistory({ initialEntries: ["/"] }) })} /></QueryClientProvider>);

      const details = await screen.findByRole("region", { name: "Inventory in use" });
      const expected = says ? "Overview countsCurrent files only · no storage class in this run" : "Overview countsCurrent files only";
      await waitFor(() => expect(details.textContent).toContain(expected));
      if (says) expect(vi.mocked(fetch).mock.calls.some(([input]) => String(input).startsWith(`/api/v1/storage/${archive.id}/usage?`))).toBe(true);
      // An Overview read from another inventory says nothing of the classes of the one in use.
      if (!says) {
        await waitFor(() => expect(vi.mocked(fetch).mock.calls.some(([input]) => String(input).includes("/usage?"))).toBe(true));
        expect(details.textContent).not.toContain("no storage class");
      }
      cleanup();
    }
  });
});

describe("InventoryStrip", () => {
  it("follows a running listing and stops it on request", async () => {
    const posts = serve([archiveRunning, archiveInUse], archiveInUse.id);
    renderBar();

    const shown = await strip();
    expect(shown.textContent).toMatch(/Listing · 31,200 objects · 786.1 GiB · [0-9hms. ]+ elapsed · [0-9,]+ objects\/s/);
    expect(shown.querySelector(".scan-progress-bar")?.className).toBe("scan-progress-bar scan-progress-running");
    expect(screen.getByRole("link", { name: "Details" }).getAttribute("href")).toBe(`/inventories/archive?inventory=${archiveRunning.id}`);

    await userEvent.click(screen.getByRole("button", { name: "Stop" }));
    await waitFor(() => expect(posts).toEqual([`${collection}/${archiveRunning.id}/cancel`]));
  });

  it("says in the strip that Stop only records the wish when no varve process supervises the listing", async () => {
    serve([{ ...archiveRunning, supervised: false }, archiveInUse], archiveInUse.id);
    renderBar();

    const shown = await strip();
    expect(shown.textContent).toContain("Still listing; no varve process supervises it.");
    expect(within(shown).getByRole("button", { name: "Stop" }).getAttribute("aria-describedby")).toBe("inventory-stop-note");
    expect(document.getElementById("inventory-stop-note")?.textContent).toBe("Stop records your wish to stop; Varve cannot stop this process.");
  });

  it.each([
    ["publishing", "Publishing", "Checking and publishing."],
    ["finished", "Listed", "The listing finished."],
    ["draining", "Writing", "Writing what was listed to the lister's files."],
  ] as const)("leads the live line during %s with the badge's word, keeping the counts", async (phase, word, says) => {
    serve([{ ...archiveRunning, progress: { ...archiveRunning.progress, phase } }, archiveInUse], archiveInUse.id);
    renderBar();

    const shown = await strip();
    expect(shown.querySelector('[data-slot="badge"]')?.textContent).toBe(word);
    expect(shown.querySelector(".scan-progress-line")?.textContent).toMatch(new RegExp(`^${word} · 31,200 objects · 786.1 GiB · [0-9hms. ]+ elapsed · [0-9,]+ objects/s$`));
    expect(within(shown).getByText(says)).toBeTruthy();
  });

  it("says in the strip that an unsupervised lister is still writing what it listed, not still listing", async () => {
    serve([{ ...archiveRunning, progress: { ...archiveRunning.progress, phase: "draining" }, supervised: false }, archiveInUse], archiveInUse.id);
    renderBar();

    const shown = await strip();
    expect(shown.querySelector('[data-slot="badge"]')?.textContent).toBe("Writing");
    expect(shown.querySelector(".scan-progress-line")?.textContent).toMatch(/^Writing · 31,200 objects · 786.1 GiB · [0-9hms. ]+ elapsed · [0-9,]+ objects\/s$/);
    expect(within(shown).getByText("Still writing what was listed to the lister's files; no varve process supervises it.")).toBeTruthy();
    expect(within(shown).queryByText(/Still listing/)).toBeNull();
  });

  it("follows a Filesystem's running listing with one size and labels both sizes in hover", async () => {
    const running = { ...archiveRunning, storage_id: work.id, progress: { ...archiveRunning.progress, size_bytes: 5 * 1024 ** 2, allocated_bytes: 6 * 1024 ** 2 } };
    serve([running, workInUse], workInUse.id, work);
    renderBar(undefined, "filesystem", { id: work.id, slug: "work", machine: null });

    const shown = await strip();
    expect.soft(shown.querySelector(".scan-progress-line")?.textContent).toMatch(/^Listing · 31,200 entries · 6\.0 MiB · [0-9hms. ]+ elapsed(?: · [0-9,]+ entries\/s)? · Apparent size: 5\.0 MiB$/);
    expect(shown.querySelector(".scan-progress-line .phone-facts")?.textContent).toBe(" · Apparent size: 5.0 MiB");
    expect(shown.querySelector(".scan-progress-line")?.getAttribute("title")).toBe("On disk: 6.0 MiB · Apparent size: 5.0 MiB");
    expect(shown.querySelector("details")).toBeNull();
  });

  it("raises the newest inventory's failure, and offers to start again", async () => {
    serve([archiveFailed, archiveInUse], archiveInUse.id);
    renderBar();

    const shown = await strip();
    expect(shown.textContent).toContain("Failed");
    expect(within(shown).getByText("The provider refused access or no credentials were found on the server.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "List again" })).toBeTruthy();
  });

  it("raises a refused use with its reason, and offers List again", async () => {
    serve([archiveRefused, archiveInUse], archiveInUse.id);
    renderBar();

    const shown = await strip();
    expect(shown.textContent).toContain("Not in use");
    expect(shown.textContent).toContain("Varve could not put this inventory in use. Its listing is of other storage.");
    expect([...shown.querySelectorAll("button")].map((button) => button.textContent)).toEqual(["List again"]);
  });

  it("offers an Azure container the actions of any Bucket", async () => {
    serve([archiveInterrupted], null);
    renderBar(undefined, "bucket", { id: archive.id, provider: "s3", slug: "archive" });
    const bucket = [...(await strip()).querySelectorAll("button")].map((button) => button.textContent);

    cleanup();
    serve([archiveInterrupted], null);
    renderBar(undefined, "bucket", { id: archive.id, provider: "azblob", slug: "photos", storage_account: "mediastore" });
    const shown = await strip();
    expect(shown.textContent).toContain("Interrupted");
    expect(bucket).toContain("Resume");
    expect([...shown.querySelectorAll("button")].map((button) => button.textContent)).toEqual(bucket);
  });
});

describe("InventoryStrip in-use changes", () => {
  it("rereads Browse when a fresh list reports another inventory in use than the storage just read", async () => {
    const earlier = archiveInUse;
    const newer = { ...archiveInUse, id: "inv_d6jd41gfctc5g3p2m7k0" };
    // What the server would answer: the list switches to the newer inventory at once, and the
    // storage's read answers with the earlier one `staleReads` more times.
    let listed: Inventory = earlier;
    let staleReads = Infinity;
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      const path = url.split("?", 1)[0];
      const reply = (body: unknown) => new Response(JSON.stringify(body), { status: 200 });
      if (path === `/api/v1/storage/${archive.id}`) {
        const id = staleReads > 0 ? earlier.id : newer.id;
        staleReads -= 1;
        return reply({ ...archive, inventory_id: id });
      }
      if (path === collection) {
        const active = new URLSearchParams(url.split("?")[1] ?? "").has("status");
        return reply({ items: active ? [] : [listed], total: active ? 0 : 1, next_cursor: null });
      }
      return reply(path.endsWith(newer.id) ? newer : earlier);
    }));

    // The page has been open with the earlier inventory in use, and Browse read through it.
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const browseKey = [...rowKeys.level(archive.id, ""), "contents"];
    renderBar(client);
    await waitFor(() => expect(client.getQueryData(storageQuery(archive.id).queryKey)).toBeTruthy());
    client.setQueryData(browseKey, { items: [] });
    await waitFor(() => expect(client.isFetching()).toBe(0));
    expect(client.getQueryState(browseKey)?.isInvalidated).toBe(false);
    cleanup();

    // A listing completes while the page opens again: the storage read first still names the
    // earlier inventory, and the list read after it names the newer one.
    listed = newer;
    staleReads = 1;
    renderBar(client);

    await waitFor(() => expect(client.getQueryState(browseKey)?.isInvalidated).toBe(true));
  });
});

describe("attention", () => {
  it("prefers live work to the newest inventory", () => {
    expect(attention([archiveRunning], [archiveInUse])?.id).toBe(archiveRunning.id);
  });

  it("raises the newest inventory only when it ended in trouble", () => {
    expect(attention([], [archiveFailed])?.id).toBe(archiveFailed.id);
    expect(attention([], [archiveRefused])?.id).toBe(archiveRefused.id);
    expect(attention([], [archiveInterrupted])?.status).toBe("interrupted");
    expect(attention([], [archiveInUse])).toBeUndefined();
    expect(attention([], [{ ...archiveInterrupted, status: "canceled" }])).toBeUndefined();
    expect(attention([], [])).toBeUndefined();
  });

  it("lets a newer inventory supersede an older one's trouble", () => {
    expect(attention([], [archiveInUse, archiveFailed])).toBeUndefined();
  });
});
