import { InfiniteQueryObserver, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Inventory } from "../api/v1/inventories";
import { machineKeys } from "../api/v1/machines";
import { storageKeys } from "../api/v1/storage";
import { rowKeys } from "../explorer/legacyRows";
import { FilesView, type StorageResource } from "../explorer/StorageExplorer";
import { parseRecordSearch } from "../navigation";
import { MachinePage } from "../storage/MachinePage";
import { answerRecord, archive, archiveRoot, devbox, fakeAPI, page, storyAnswers, work } from "../test/v1";
import { v1Entry } from "../test/v1-explorer";
import { archiveCanceling, archiveExternal, archiveFailed, archiveInterrupted, archiveInUse, archivePending, archiveRefused, archiveResumed, archiveRunning, workInUse } from "../test/v1-inventories";
import { InventoryPanel, ProgressLine } from "./InventoryPanel";

const resource: StorageResource = { id: archive.id, provider: "s3", slug: "archive" };
const collection = "/api/v1/inventories";
const create = `/api/v1/storage/${archive.id}/inventories`;

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

type Call = { method: string; url: string; body?: string };
type Reply = { status?: number; body: unknown };

/**
 * serve answers the panel's reads from `items`, newest first, and its writes from `writes`, keyed
 * by method and path. The storage names `inUse` as its inventory in use, or else the served
 * inventory that says it is; list reads wait for `listed`, and the storage's read for
 * `storageRead`. Every request is recorded.
 */
function serve(items: Inventory[], writes: Record<string, Reply> = {}, listed: Promise<void> = Promise.resolve(), inUse?: string | null, storageRead: Promise<number> = Promise.resolve(200)) {
  const calls: Call[] = [];
  const current = new Map(items.map((item) => [item.id, item]));
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const method = init?.method ?? "GET";
    calls.push({ method, url, body: typeof init?.body === "string" ? init.body : undefined });
    const path = url.split("?", 1)[0];
    const reply = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });

    const write = writes[`${method} ${path}`];
    if (write) {
      const body = write.body as { inventory?: Inventory } & Partial<Inventory>;
      const answered = body.inventory ?? (body.id ? body as Inventory : undefined);
      if (answered) current.set(answered.id, answered);
      return reply(write.status ?? 200, write.body);
    }
    if (method === "GET" && path === "/api/v1/report-formats") {
      return reply(200, { items: [] });
    }
    if (method === "GET" && path === `/api/v1/storage/${archive.id}`) {
      const status = await storageRead;
      if (status !== 200) return reply(status, { error: { code: "UNAVAILABLE", message: "storage read failed", details: {}, request_id: null } });
      const named = inUse === undefined ? [...current.values()].find((item) => item.in_use)?.id ?? null : inUse;
      return reply(200, { ...archive, inventory_id: named });
    }
    if (method === "GET" && path === collection) {
      await listed;
      const query = new URLSearchParams(url.split("?")[1] ?? "");
      const status = query.get("status");
      const limit = Number(query.get("limit") ?? 100);
      const matching = [...current.values()].filter((item) => item.storage_id === query.get("storage") && (!status || item.status === status));
      return reply(200, { items: matching.slice(0, limit), total: matching.length, next_cursor: null });
    }
    if (method === "GET" && path.startsWith(`${collection}/`)) {
      const found = current.get(decodeURIComponent(path.slice(collection.length + 1)));
      return found ? reply(200, found) : reply(404, { error: { code: "INVENTORY_NOT_FOUND", message: "no inventory has this ID", details: {}, request_id: null } });
    }
    throw new Error(`unexpected ${method} ${url}`);
  }));
  return { calls, current };
}

async function renderPanel(entry = "/", client = new QueryClient({ defaultOptions: { queries: { retry: false } } }), shown = resource) {
  answerRecord(client);
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const rootRoute = createRootRoute({
    validateSearch: parseRecordSearch,
    component: () => <InventoryPanel base="/" browseHref="/s/archive" kind="bucket" resource={shown} search={rootRoute.useSearch()} />,
  });
  const router = createRouter({ routeTree: rootRoute, history: createMemoryHistory({ initialEntries: [entry] }) });
  render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);
  await screen.findByRole("heading", { name: "Inventory" });
  await waitFor(() => expect(screen.queryByRole("status", { name: "Loading inventories" })).toBeNull());
  return router;
}

/** text reads one region of the panel by its class, so a value repeated in the recent list does not match twice. */
function text(selector: string) {
  return document.querySelector(selector)?.textContent ?? null;
}

/** collapsedProgress reads the whole progress line with the disclosure and sampling clock removed. */
function collapsedProgress() {
  const copy = document.querySelector(".inventory-progress")?.cloneNode(true) as HTMLElement | undefined;
  copy?.querySelectorAll(":scope > .meta").forEach((node) => node.remove());
  return copy?.textContent;
}

function buttonNames() {
  return screen.queryAllByRole("button").map((button) => button.textContent);
}

const listOf = (status: string) => `${collection}?storage=${archive.id}&status=${status}&limit=1000`;

describe("finding work again", () => {
  it("reads the active inventories and the five newest, and shows the live one", async () => {
    const { calls } = serve([archiveRunning, archiveInUse], {}, Promise.resolve(), archiveInUse.id);

    await renderPanel();

    expect(calls.map((call) => call.url).filter((url) => url.startsWith(`${collection}?`))).toEqual([
      listOf("pending"),
      listOf("running"),
      listOf("canceling"),
      `${collection}?storage=${archive.id}&limit=5`,
    ]);
    expect(text(".inventory-facts")).toContain(archiveRunning.id);
    expect(text('[data-slot="badge"]')).toBe("Listing");
    expect(screen.getByRole("link", { name: `In use, ${archiveInUse.id}` })).toBeTruthy();
  });

  it("shows the inventory the URL names and switches with the recent list", async () => {
    const network = { ...archiveFailed, error: { ...archiveFailed.error, details: { reason: "network" } } };
    serve([network, archiveInUse], {}, Promise.resolve(), archiveInUse.id);

    const router = await renderPanel(`/?inventory=${archiveInUse.id}`);

    expect(text('[data-slot="badge"]')).toBe("In use");
    expect(text(".inventory-facts")).toContain(archiveInUse.id);

    await userEvent.click(screen.getByRole("link", { name: `Failed, ${network.id}` }));
    await waitFor(() => expect(router.state.location.search).toMatchObject({ inventory: network.id }));
    expect(await screen.findByText("The listing failed with a network error.")).toBeTruthy();
  });

  it("reads an inventory the lists do not hold, and offers the latest when it is gone", async () => {
    const { calls } = serve([archiveExternal]);
    await renderPanel("/?inventory=inv_d6jd41gfctc5g3p2m7j8");

    expect(calls.some((call) => call.url === `${collection}/inv_d6jd41gfctc5g3p2m7j8`)).toBe(true);
    expect(screen.getByRole("alert").querySelector("[data-code]")?.getAttribute("data-code")).toBe("INVENTORY_NOT_FOUND");
    expect(screen.getByRole("link", { name: "Show the latest inventory" }).getAttribute("href")).toBe("/");
  });

  it("shows, follows and offers nothing for an inventory of other storage the URL names", async () => {
    const foreign = { ...archiveRunning, id: "inv_d6jf8q0fctc5g3p2m7m0", storage_id: work.id };
    const { calls } = serve([foreign]);
    await renderPanel(`/?inventory=${foreign.id}`);

    expect(calls.some((call) => call.url === `${collection}/${foreign.id}`)).toBe(true);
    expect(screen.getByText("This inventory is of other storage.")).toBeTruthy();
    expect(screen.getByRole("link", { name: "Show the latest inventory" }).getAttribute("href")).toBe("/");
    expect(document.querySelector('[data-slot="badge"]')).toBeNull();
    expect(document.body.textContent).not.toContain(foreign.id);
    expect(buttonNames()).toEqual([]);
  });
});

describe("an inventory in use that no listed inventory accounts for", () => {
  const older = "inv_d6jc0000fctc5g3p2m70";

  it("shows it as in use when no listed inventory is, links to it, and offers a new listing", async () => {
    serve([], {}, Promise.resolve(), older);
    await renderPanel();

    await waitFor(() => expect(text('[data-slot="badge"]')).toBe("In use"));
    expect(screen.getByText(/Files and Overview read the inventory in use/)).toBeTruthy();
    expect(screen.getByRole("link", { name: older }).getAttribute("href")).toBe(`/?inventory=${older}`);
    expect(text(".inventory-facts")).toBe(`In use: ${older}`);
    expect(screen.queryByText(/This storage has no inventory yet/)).toBeNull();
    expect(buttonNames()).toEqual(["Start", "Import"]);
  });

  it("promises a new listing replaces it only if varve can put the new one in use", async () => {
    serve([], {}, Promise.resolve(), older);
    await renderPanel();

    await waitFor(() => expect(text('[data-slot="badge"]')).toBe("In use"));
    expect(screen.getByText(/Files and Overview read the inventory in use/).textContent).toBe(
      "Files and Overview read the inventory in use. Start lists it again; the new inventory replaces this one once it completes, if varve can put it in use.",
    );
  });

  it("takes the inventory in use from the storage's read, not from an inventory's own read", async () => {
    // The listed inventory's read still says it is in use; the storage names an older one.
    serve([archiveInUse], {}, Promise.resolve(), older);
    await renderPanel();

    await waitFor(() => expect(text('[data-slot="badge"]')).toBe("Complete"));
    expect(screen.getByText(/In use instead:/)).toBeTruthy();
    expect(screen.getByRole("link", { name: older })).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Files" })).toBeNull();
  });

  it("rereads the storage as it opens rather than trust a cached read that names none in use", async () => {
    // The app's client keeps a read fresh for 15 seconds; the storage was read before the
    // inventory came into use elsewhere.
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 15_000 } } });
    client.setQueryData(storageKeys.one(archive.id), { ...archive, inventory_id: null });
    serve([archiveInUse], {}, Promise.resolve(), archiveInUse.id);
    await renderPanel("/", client);

    expect(text('[data-slot="badge"]')).toBe("In use");
    expect(screen.getByRole("link", { name: "Files" })).toBeTruthy();
  });

  it("says it is in use instead of a listed inventory that is not", async () => {
    serve([archiveFailed], {}, Promise.resolve(), older);
    await renderPanel();

    expect(await screen.findByText(/In use instead:/)).toBeTruthy();
    expect(screen.getByRole("link", { name: older })).toBeTruthy();
  });

  it("waits for the storage's read before saying there is no inventory", async () => {
    let answer = (_: number) => {};
    serve([], {}, Promise.resolve(), older, new Promise<number>((resolve) => { answer = resolve; }));
    const rendered = renderPanel();

    await screen.findByRole("status", { name: "Loading inventories" });
    expect(screen.queryByText(/This storage has no inventory yet/)).toBeNull();
    answer(200);
    await rendered;
    expect(screen.getByText(/Files and Overview read the inventory in use/)).toBeTruthy();
  });

  it("shows a failed storage read as an error, never as no inventory", async () => {
    serve([], {}, Promise.resolve(), null, Promise.resolve(503));
    const rendered = renderPanel();

    expect(await screen.findByText(/storage read failed/)).toBeTruthy();
    expect(screen.queryByText(/This storage has no inventory yet/)).toBeNull();
    await rendered.catch(() => undefined);
  });

  it("is not shown when a listed inventory is the one in use", async () => {
    serve([archiveInUse], {}, Promise.resolve(), archiveInUse.id);
    await renderPanel();

    await waitFor(() => expect(text('[data-slot="badge"]')).toBe("In use"));
    expect(screen.queryByText(/In use instead:/)).toBeNull();
  });
});

describe("states and actions", () => {
  it("offers Start when there is no inventory, and follows the new one in the URL", async () => {
    const { calls } = serve([], { [`POST ${create}`]: { status: 201, body: { inventory: archivePending, created: true } } });
    const router = await renderPanel();

    expect(screen.getByText(/This storage has no inventory yet/)).toBeTruthy();
    expect(buttonNames()).toEqual(["Start", "Import"]);

    await userEvent.click(screen.getByRole("button", { name: "Start" }));

    expect(calls.find((call) => call.method === "POST")).toMatchObject({ url: create, body: "{}" });
    await waitFor(() => expect(router.state.location.search).toMatchObject({ inventory: archivePending.id }));
    expect(await screen.findByText("Waiting to start.")).toBeTruthy();
    expect(buttonNames()).toEqual(["Stop", "Import"]);
  });

  it.each([
    ["pending", archivePending, "Requested", "Waiting to start.", ["Stop"]],
    ["requested", { ...archivePending, stage: "requested" as const }, "Requested", "Waiting to start.", ["Stop"]],
    ["starting", { ...archivePending, stage: "starting" as const }, "Starting", "Checking access and starting.", ["Stop"]],
    ["importing", { ...archiveRunning, stage: "importing" as const, progress: { ...archiveRunning.progress, phase: "finished" as const } }, "Listed", "The listing finished.", ["Stop"]],
    ["canceling", archiveCanceling, "Stopping", "Stopping.", []],
  ] as const)("shows %s with its words and actions", async (_, shown, badge, words, actions) => {
    serve([shown]);
    await renderPanel();

    expect(text('[data-slot="badge"]')).toBe(badge);
    expect(screen.getByText(words)).toBeTruthy();
    expect(buttonNames()).toEqual([...actions, "Import"]);
  });

  it("shows a running listing's progress and stops it with no body", async () => {
    const { calls } = serve([archiveRunning], { [`POST ${collection}/${archiveRunning.id}/cancel`]: { body: { inventory: archiveCanceling, changed: true } } });
    await renderPanel();

    expect(text(".inventory-progress")).toContain("31,200 objects listed · 786.1 GiB");
    expect(buttonNames()).toEqual(["Stop", "Import"]);

    await userEvent.click(screen.getByRole("button", { name: "Stop" }));

    expect(calls.find((call) => call.method === "POST")).toMatchObject({ url: `${collection}/${archiveRunning.id}/cancel`, body: undefined });
    expect(await screen.findByText("Stopping.")).toBeTruthy();
    expect(buttonNames()).toEqual(["Import"]);
  });

  it("says a running listing that publishes its result is checking and publishing, not listing", async () => {
    serve([{ ...archiveRunning, progress: { ...archiveRunning.progress, phase: "publishing" } }]);
    await renderPanel();

    expect(text('[data-slot="badge"]')).toBe("Publishing");
    expect(screen.getByText("Checking and publishing.")).toBeTruthy();
    expect(text(".inventory-progress")).toContain("31,200 objects listed");
    expect(buttonNames()).toEqual(["Stop", "Import"]);
  });

  it("says a running listing whose lister finished is listed", async () => {
    serve([{ ...archiveRunning, progress: { ...archiveRunning.progress, phase: "finished" } }]);
    await renderPanel();

    expect(text('[data-slot="badge"]')).toBe("Listed");
    expect(screen.getByText("The listing finished.")).toBeTruthy();
    expect(buttonNames()).toEqual(["Stop", "Import"]);
  });

  it("says a running listing whose lister writes what it listed to its files is writing, not listing", async () => {
    serve([{ ...archiveRunning, progress: { ...archiveRunning.progress, phase: "draining" } }]);
    await renderPanel();

    expect(text('[data-slot="badge"]')).toBe("Writing");
    expect(screen.getByText("Writing what was listed to the lister's files.")).toBeTruthy();
    expect(text(".inventory-progress")).toContain("31,200 objects listed");
    expect(buttonNames()).toEqual(["Stop", "Import"]);
  });

  it("says Stop only records the wish when no varve process supervises the listing", async () => {
    serve([{ ...archiveRunning, supervised: false }]);
    await renderPanel();

    expect(screen.getByText("Still listing; no varve process supervises it.")).toBeTruthy();
    const stop = screen.getByRole("button", { name: "Stop" });
    expect(stop.getAttribute("aria-describedby")).toBe("inventory-stop-note");
    expect(document.getElementById("inventory-stop-note")?.textContent).toBe("Stop records your wish to stop; Varve cannot stop this process.");
  });

  it("says an unsupervised pending inventory whose lister starts is starting, with Stop's reach", async () => {
    serve([{ ...archivePending, stage: "starting", supervised: false }]);
    await renderPanel();

    expect(text('[data-slot="badge"]')).toBe("Starting");
    expect(screen.getByText("Checking access and starting.")).toBeTruthy();
    expect(screen.queryByText(/Still listing/)).toBeNull();
    expect(screen.getByRole("button", { name: "Stop" }).getAttribute("aria-describedby")).toBe("inventory-stop-note");
    expect(document.getElementById("inventory-stop-note")?.textContent).toBe("Stop records your wish to stop; Varve cannot stop this process.");
  });

  it("says an unsupervised running listing that publishes its result is publishing, with Stop's reach", async () => {
    serve([{ ...archiveRunning, progress: { ...archiveRunning.progress, phase: "publishing" }, supervised: false }]);
    await renderPanel();

    expect(text('[data-slot="badge"]')).toBe("Publishing");
    expect(screen.getByText("Checking and publishing.")).toBeTruthy();
    expect(screen.queryByText(/Still listing/)).toBeNull();
    expect(screen.getByRole("button", { name: "Stop" }).getAttribute("aria-describedby")).toBe("inventory-stop-note");
    expect(document.getElementById("inventory-stop-note")?.textContent).toBe("Stop records your wish to stop; Varve cannot stop this process.");
  });

  it("says an unsupervised running listing whose lister finished is listed, not still listing, with Stop's reach", async () => {
    serve([{ ...archiveRunning, progress: { ...archiveRunning.progress, phase: "finished" }, supervised: false }]);
    await renderPanel();

    expect(text('[data-slot="badge"]')).toBe("Listed");
    expect(screen.getByText("The listing finished; no varve process supervises it to publish the result.")).toBeTruthy();
    expect(screen.queryByText(/Still listing/)).toBeNull();
    expect(text(".inventory-progress")).toContain("31,200 objects listed");
    expect(screen.getByRole("button", { name: "Stop" }).getAttribute("aria-describedby")).toBe("inventory-stop-note");
    expect(document.getElementById("inventory-stop-note")?.textContent).toBe("Stop records your wish to stop; Varve cannot stop this process.");
  });

  it("says an unsupervised running listing whose lister writes what it listed is still writing, not still listing", async () => {
    serve([{ ...archiveRunning, progress: { ...archiveRunning.progress, phase: "draining" }, supervised: false }]);
    await renderPanel();

    expect(text('[data-slot="badge"]')).toBe("Writing");
    expect(screen.getByText("Still writing what was listed to the lister's files; no varve process supervises it.")).toBeTruthy();
    expect(screen.queryByText(/Still listing/)).toBeNull();
    expect(screen.getByRole("button", { name: "Stop" }).getAttribute("aria-describedby")).toBe("inventory-stop-note");
  });

  it("keeps saying an unsupervised listing may go on after Stop records the wish", async () => {
    const running = { ...archiveRunning, supervised: false };
    const canceling = { ...archiveCanceling, supervised: false };
    serve([running], { [`POST ${collection}/${running.id}/cancel`]: { body: { inventory: canceling, changed: false } } });
    await renderPanel();

    await userEvent.click(screen.getByRole("button", { name: "Stop" }));

    expect(await screen.findByText("Your wish to stop is recorded, but no varve process supervises this listing, so it may keep listing.")).toBeTruthy();
    expect(text('[data-slot="badge"]')).toBe("Listing");
    expect(screen.queryByText("Stopping.")).toBeNull();
    expect(buttonNames()).toEqual(["Import"]);
  });

  it("says nothing of Stop's reach while a varve process supervises the listing", async () => {
    serve([{ ...archiveRunning, supervised: true }]);
    await renderPanel();

    expect(text('[data-slot="badge"]')).toBe("Listing");
    expect(screen.getByRole("button", { name: "Stop" }).hasAttribute("aria-describedby")).toBe(false);
    expect(screen.queryByText(/Varve cannot stop this process/)).toBeNull();
  });

  it("shows one running Filesystem size and labels both measurements in hover", () => {
    const progress = { ...archiveRunning.progress, size_bytes: 5 * 1024 ** 2, allocated_bytes: 6 * 1024 ** 2 };
    render(<ProgressLine basis="allocated" inventory={{ ...archiveRunning, storage_id: work.id, progress }} kind="filesystem" />);

    expect.soft(collapsedProgress()).toBe("31,200 entries listed · 6.0 MiB · Apparent size: 5.0 MiB");
    expect.soft(document.querySelector(".inventory-progress .phone-facts")?.textContent).toBe(" · Apparent size: 5.0 MiB");
    expect.soft(document.querySelector(".inventory-progress [title]")?.getAttribute("title")).toBe("On disk: 6.0 MiB · Apparent size: 5.0 MiB");
    expect(document.querySelector(".inventory-progress details")).toBeNull();
  });

  it.each([undefined, 1])("formats a completed Bucket listing with unread-only qualifier %s", async (unread) => {
    serve([{ ...archiveInUse, result: { ...archiveInUse.result, coverage: "truncated", unread_entries_only: unread } }]);
    await renderPanel();

    const size = unread ? "1.2 TiB" : "≥1.2 TiB";
    expect.soft(collapsedProgress()).toBe(`48,210 objects · ${size} · partial listing`);
    expect(document.querySelector(".inventory-progress [title]")?.getAttribute("title")).toBe(`Size: ${size}`);
    expect(document.querySelector(".inventory-progress details")).toBeNull();
  });

  it("resumes an interrupted inventory whose folder is there", async () => {
    const { calls } = serve([archiveInterrupted], { [`POST ${collection}/${archiveInterrupted.id}/resume`]: { body: { inventory: archiveResumed, changed: true } } });
    await renderPanel();

    expect(screen.getByText("The listing stopped before it finished. Resume carries on where it stopped when it can.")).toBeTruthy();
    expect(buttonNames()).toEqual(["Resume", "List again", "Import"]);

    await userEvent.click(screen.getByRole("button", { name: "Resume" }));

    expect(calls.find((call) => call.method === "POST")).toMatchObject({ url: `${collection}/${archiveInterrupted.id}/resume`, body: undefined });
    expect(await screen.findByText("Waiting to start.")).toBeTruthy();
    expect(text(".inventory-facts")).toContain("attempt 2");
  });

  it("says what Resume would do with an interrupted inventory, by its resume reason", async () => {
    serve([{ ...archiveInterrupted, interruption_reason: "stopped", resume_reason: "checkpoint_available" }]);
    await renderPanel();

    expect(screen.getByText("It was stopped.")).toBeTruthy();
    expect(screen.getByText("The listing stopped before it finished. It can resume where it stopped.")).toBeTruthy();
    expect(buttonNames()).toEqual(["Resume", "List again", "Import"]);

    for (const [reason, words] of [
      ["not_started", "The listing stopped before it started."],
      ["restart_required", "The listing stopped and cannot resume from where it stopped."],
    ] as const) {
      cleanup();
      serve([{ ...archiveInterrupted, resume_reason: reason }]);
      await renderPanel();
      expect(screen.getByText(words)).toBeTruthy();
      expect(buttonNames()).toEqual(["Resume", "List again", "Import"]);
    }
  });

  it("offers only List again where the interrupted listing's working files are gone", async () => {
    serve([{ ...archiveInterrupted, resumable: false, resume_reason: "workspace_missing" }]);
    await renderPanel();

    expect(screen.getByText("The listing's working files are gone, so it cannot resume.")).toBeTruthy();
    expect(buttonNames()).toEqual(["List again", "Import"]);
  });

  it("says whether a completed inventory's files are there to read", async () => {
    for (const state of ["available", "archived", "deleted"] as const) {
      serve([{ ...archiveInUse, result: { ...archiveInUse.result, artifact_state: state } }], {}, Promise.resolve(), archiveInUse.id);
      await renderPanel();
      expect(text(".inventory-facts")).toContain(`files ${state}`);
      cleanup();
    }

    serve([archiveInUse], {}, Promise.resolve(), archiveInUse.id);
    await renderPanel();
    expect(text(".inventory-facts")).not.toContain("files ");
  });

  it("offers only List again for an interrupted inventory that cannot resume", async () => {
    serve([{ ...archiveInterrupted, resumable: false }]);
    await renderPanel();

    expect(screen.getByText("The listing stopped before it finished, and its folder is gone, so it cannot resume.")).toBeTruthy();
    expect(buttonNames()).toEqual(["List again", "Import"]);
  });

  it("explains a failure by its reason, never its message, and starts again", async () => {
    const { calls } = serve([archiveFailed], { [`POST ${create}`]: { status: 201, body: { inventory: archivePending, created: true } } });
    const router = await renderPanel();

    expect(text('[data-slot="badge"]')).toBe("Failed");
    expect(screen.getByText("The provider refused access or no credentials were found on the server.")).toBeTruthy();
    expect(screen.queryByText(/the listing failed/)).toBeNull();
    expect(buttonNames()).toEqual(["List again", "Import"]);

    await userEvent.click(screen.getByRole("button", { name: "List again" }));

    expect(calls.find((call) => call.method === "POST")).toMatchObject({ url: create, body: "{}" });
    await waitFor(() => expect(router.state.location.search).toMatchObject({ inventory: archivePending.id }));
  });

  it("names the code of a failure it has no sentence for", async () => {
    serve([{ ...archiveFailed, error: { ...archiveFailed.error, details: { reason: "solar_flare" } } }]);
    await renderPanel();

    expect(screen.getByText("The listing failed.")).toBeTruthy();
    expect(text(".inventory-detail")).toBe("LISTING_FAILED");
  });

  it("starts a listing without credentials when the person asks for it", async () => {
    const anonymous = { ...archivePending, anonymous: true };
    const { calls } = serve([], { [`POST ${create}`]: { status: 201, body: { inventory: anonymous, created: true } } });
    await renderPanel();

    const choice = screen.getByRole("checkbox", { name: "List without credentials (public bucket)" }) as HTMLInputElement;
    expect(choice.checked).toBe(false);
    await userEvent.click(choice);
    await userEvent.click(screen.getByRole("button", { name: "Start" }));

    expect(calls.find((call) => call.method === "POST")).toMatchObject({ url: create, body: JSON.stringify({ anonymous: true }) });
    expect(await screen.findByText(/without credentials/, { selector: ".inventory-facts" })).toBeTruthy();
  });

  it("calls an Azure container a public container where it offers to list one without credentials", async () => {
    serve([]);
    await renderPanel("/", undefined, { ...resource, provider: "azblob" });

    expect(screen.getByRole("checkbox", { name: "List without credentials (public container)" })).toBeTruthy();
    expect(screen.queryByText(/public bucket/)).toBeNull();
  });

  it("starts again with the shown inventory's access unless the person changes it", async () => {
    const { calls } = serve([{ ...archiveFailed, anonymous: true }], { [`POST ${create}`]: { status: 201, body: { inventory: archivePending, created: true } } });
    await renderPanel();

    expect(text(".inventory-facts")).toContain("without credentials");
    const choice = screen.getByRole("checkbox", { name: "List without credentials (public bucket)" }) as HTMLInputElement;
    expect(choice.checked).toBe(true);
    await userEvent.click(choice);
    await userEvent.click(screen.getByRole("button", { name: "List again" }));

    expect(calls.find((call) => call.method === "POST")).toMatchObject({ url: create, body: "{}" });
  });

  it("lists a Bucket recorded as public without credentials after an import, and offers no other access", async () => {
    const { calls } = serve([{ ...archiveInUse, origin: "imported", anonymous: false }], {
      [`GET /api/v1/storage/${archive.id}`]: { body: { ...archive, anonymous: true, inventory_id: archiveInUse.id } },
      [`POST ${create}`]: { status: 201, body: { inventory: archivePending, created: true } },
    });
    await renderPanel();

    const choice = screen.getByRole("checkbox", { name: "List without credentials (recorded as a public bucket)" }) as HTMLInputElement;
    expect(choice.checked).toBe(true);
    expect(choice.disabled).toBe(true);
    await userEvent.click(screen.getByRole("button", { name: "List again" }));

    expect(calls.find((call) => call.method === "POST")).toMatchObject({ url: create, body: JSON.stringify({ anonymous: true }) });
  });

  it("says which one prefix the inventory shown covers", async () => {
    serve([{ ...archiveInUse, origin: "imported", scope_prefix: "atlas/2026/" }]);
    await renderPanel();

    const covered = screen.getByText(/^This inventory covers only/);
    expect(covered.textContent).toBe("This inventory covers only archive:atlas/2026/, not the whole bucket.");
    expect(covered.querySelector("a")?.getAttribute("href")).toBe("/s/archive/atlas/2026");
  });

  it("offers List again for a stopped inventory", async () => {
    serve([{ ...archiveCanceling, status: "canceled", finished_at: "2026-11-26T09:22:00.000000000Z", progress: null }]);
    await renderPanel();

    expect(text('[data-slot="badge"]')).toBe("Stopped");
    expect(buttonNames()).toEqual(["List again", "Import"]);
  });

  it("browses a completed inventory in use", async () => {
    serve([archiveInUse], {}, Promise.resolve(), archiveInUse.id);
    await renderPanel();

    expect(text('[data-slot="badge"]')).toBe("In use");
    expect(text(".inventory-progress")).toContain("48,210 objects · 1.2 TiB");
    expect(buttonNames()).toEqual(["List again", "Import"]);
    expect(screen.getByRole("link", { name: "Files" }).getAttribute("href")).toBe("/s/archive?view=inside");
  });

  it.each([
    { name: "managed whole listing", notInUse: { ...archiveInUse, in_use: false } },
    { name: "imported prefix listing", notInUse: { ...archiveExternal, scope_prefix: "photos/" } },
  ])("puts a completed $name in use with a merge patch of its ID alone", async ({ notInUse }) => {
    const { calls } = serve([notInUse], { [`PATCH /api/v1/storage/${archive.id}`]: { body: { ...archive, inventory_id: notInUse.id } } }, Promise.resolve(), null);
    await renderPanel();

    expect(text('[data-slot="badge"]')).toBe("Complete");
    expect(buttonNames()).toEqual(["Use this one", "List again", "Import"]);
    await userEvent.click(screen.getByRole("button", { name: "Use this one" }));

    await waitFor(() => expect(calls.filter((call) => call.method === "PATCH")).toEqual([{ method: "PATCH", url: `/api/v1/storage/${archive.id}`, body: `{"inventory_id":"${notInUse.id}"}` }]));
  });

  it("says why a completed inventory was not put in use, by its reason", async () => {
    serve([archiveRefused]);
    await renderPanel();

    expect(text('[data-slot="badge"]')).toBe("Not in use");
    expect(screen.getByText("Varve could not put this inventory in use.")).toBeTruthy();
    expect(text(".inventory-detail")).toBe("Its listing is of other storage.");
    expect(buttonNames()).toEqual(["List again", "Import"]);
  });

  it("names an imported inventory's origin, location, import time and when its listing ended", async () => {
    serve([archiveExternal, archiveInUse], {}, Promise.resolve(), archiveInUse.id);
    await renderPanel(`/?inventory=${archiveExternal.id}`);

    const facts = text(".inventory-facts") ?? "";
    expect(text('[data-slot="badge"]')).toBe("Complete");
    expect(facts).toContain("imported · kept in place");
    expect(facts).toContain("s3://example-inventories/archive/2026-11-20/");
    expect(facts).toContain("imported");
    expect(facts).not.toContain("requested");
    // The listing's own end, from its result, stands beside the import time; finished_at is not repeated.
    expect(facts).toContain("listing ended");
    expect(facts.match(/ended/g)).toHaveLength(1);
    expect(document.querySelectorAll(".inventory-recent li .meta")).toHaveLength(2);
  });

  it("imports an existing dataset by its location alone and follows its inventory until it is in use", async () => {
    const reading = { ...archiveRunning, id: archiveExternal.id, origin: "imported", files_kept: "in_place", attempt: null, attempt_started_at: null } satisfies Inventory;
    const imported = { ...archiveExternal, in_use: true };
    const { calls, current } = serve([], { [`POST ${create}/commit`]: { status: 201, body: { inventory: reading, created: true } } });
    const router = await renderPanel();

    expect((screen.getByRole("button", { name: "Import" }) as HTMLButtonElement).disabled).toBe(true);
    await userEvent.type(screen.getByLabelText("Dataset location"), "s3://example-inventories/archive/2026-11-20/");
    await userEvent.click(screen.getByRole("button", { name: "Import" }));

    await waitFor(() => expect(calls.find((call) => call.method === "POST")).toMatchObject({ url: `${create}/commit`, body: JSON.stringify({ location: "s3://example-inventories/archive/2026-11-20/" }) }));
    await waitFor(() => expect(router.state.location.search.inventory).toBe(imported.id));
    await waitFor(() => expect(text('[data-slot="badge"]')).toBe("Reading"));
    expect(text(".inventory-progress")).toContain("31,200 objects read");
    expect(buttonNames()).toEqual(["Stop", "Import"]);

    current.set(imported.id, imported);
    await waitFor(() => expect(text('[data-slot="badge"]')).toBe("In use"), { timeout: 5000 });
  });

  it.each([
    ["a listing it refuses", { status: "failed", error: { code: "INVALID_INVENTORY", message: "no listing that Varve can read is at s3://listings/run/", details: { reason: "not_a_listing" }, request_id: null } }, "Failed", "Varve could not take the listing.", "No listing that Varve can read is there."],
    ["one it could not read then", { status: "failed", error: { code: "UNAVAILABLE", message: "the server could not copy or read the listing then; commit it again", details: {}, request_id: null } }, "Failed", "Varve could not take the listing.", "The server could not copy or read it then. The same import can succeed later."],
    ["one cut short by a restart", { status: "interrupted", interruption_reason: "process_lost" }, "Interrupted", "Varve stopped before it had read the listing. Import it or send it again.", "The process that made it ended."],
  ] as const)("says why an import of %s ended, and offers no Resume", async (_, end, badge, words, detail) => {
    serve([{ ...archiveExternal, result: null, ...end } as Inventory]);
    await renderPanel();

    expect(text('[data-slot="badge"]')).toBe(badge);
    expect(screen.getByText(words)).toBeTruthy();
    expect(text(".inventory-detail")).toBe(detail);
    expect(buttonNames()).toEqual(["List again", "Import"]);
  });

  it("offers an Azure container Start, Resume and Import as any Bucket", async () => {
    const container: StorageResource = { id: archive.id, provider: "azblob", slug: "photos", storage_account: "mediastore" };
    serve([]);
    await renderPanel("/", undefined, container);

    expect(buttonNames()).toEqual(["Start", "Import"]);
    expect(screen.queryByText(/cannot list|does not list/)).toBeNull();

    cleanup();
    serve([archiveInterrupted]);
    await renderPanel("/", undefined, container);

    expect(buttonNames()).toContain("Resume");
  });

  it("shows a value the server sent as text, never as markup", async () => {
    serve([{ ...archiveExternal, location: "<img src=x onerror=alert(1)>" }]);
    await renderPanel();

    expect(text(".inventory-facts")).toContain("<img src=x onerror=alert(1)>");
    expect(document.querySelector(".inventory-panel img")).toBeNull();
  });
});

describe("a refused action", () => {
  it("shows the server's error, a 501 as any other", async () => {
    serve([], { [`POST ${create}`]: { status: 501, body: { error: { code: "NOT_IMPLEMENTED", message: "operation is not implemented", details: {}, request_id: null } } } });
    await renderPanel();

    await userEvent.click(screen.getByRole("button", { name: "Start" }));

    expect((await screen.findByRole("alert")).querySelector("[data-code]")?.getAttribute("data-code")).toBe("NOT_IMPLEMENTED");
  });
});

describe("an inventory put in use elsewhere", () => {
  const contents = [...rowKeys.level(archive.id, ""), "contents"];
  const earlier = "inv_d6jd41gfctc5g3p2m7j0";
  const later = "inv_d6jd41gfctc5g3p2m7k0";
  const inUse = (id: string) => ({ ...archiveInUse, id });

  /** readEarlier caches a Browse page and the record's machines as if read a minute before the panel opened. */
  function readEarlier(client: QueryClient) {
    client.setQueryData(contents, { pages: [], pageParams: [null] }, { updatedAt: Date.now() - 60_000 });
    client.setQueryData(machineKeys.list, [], { updatedAt: Date.now() - 60_000 });
  }

  /** sawEarlier opens the panel once while the earlier inventory is in use, so the client has seen it. */
  async function sawEarlier(client: QueryClient) {
    serve([inUse(earlier)]);
    await renderPanel("/", client);
    cleanup();
  }

  it("remembers the first inventory it sees in use, and cancels and rereads nothing", async () => {
    serve([inUse(earlier)]);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    readEarlier(client);
    const cancel = vi.spyOn(client, "cancelQueries");

    await renderPanel("/", client);

    expect(cancel).not.toHaveBeenCalled();
    expect(client.getQueryState(contents)?.isInvalidated).toBe(false);
    expect(client.getQueryState(machineKeys.list)?.isInvalidated).toBe(false);
  });

  it("rereads what Browse read while the panel was loading, once it sees another inventory in use", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    await sawEarlier(client);
    let release = () => {};
    const listed = new Promise<void>((resolve) => { release = resolve; });
    serve([inUse(later), { ...inUse(earlier), in_use: false }], {}, listed);
    let reads = 0;
    const browse = new InfiniteQueryObserver(client, {
      queryKey: contents,
      queryFn: async () => { reads += 1; return { items: [] }; },
      initialPageParam: null,
      getNextPageParam: () => undefined,
    });

    const rendered = renderPanel("/", client);
    await screen.findByRole("status", { name: "Loading inventories" });
    // Browse reads the storage through the earlier inventory after the panel opened.
    const unsubscribe = browse.subscribe(() => undefined);
    await waitFor(() => expect(reads).toBe(1));
    release();
    await rendered;

    await waitFor(() => expect(reads).toBe(2));
    unsubscribe();
  });

  it("rereads a Browse read still in flight when it sees another inventory in use, and leaves other reads alone", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    await sawEarlier(client);
    client.setQueryData(machineKeys.list, []);
    let release = () => {};
    const listed = new Promise<void>((resolve) => { release = resolve; });
    serve([inUse(later), { ...inUse(earlier), in_use: false }], {}, listed);
    let reads = 0;
    let answerFirst = (_: { items: string[] }) => {};
    const browse = new InfiniteQueryObserver(client, {
      queryKey: contents,
      queryFn: () => {
        reads += 1;
        if (reads === 1) {
          // The first read lists through the earlier inventory and is still in flight.
          return new Promise<{ items: string[] }>((resolve) => { answerFirst = resolve; });
        }
        return Promise.resolve({ items: ["from the inventory in use"] });
      },
      initialPageParam: null,
      getNextPageParam: () => undefined,
    });

    const rendered = renderPanel("/", client);
    await screen.findByRole("status", { name: "Loading inventories" });
    const unsubscribe = browse.subscribe(() => undefined);
    await waitFor(() => expect(reads).toBe(1));
    release();
    await rendered;

    await waitFor(() => expect(reads).toBe(2));
    answerFirst({ items: ["from the earlier inventory"] });
    await new Promise((resolve) => setTimeout(resolve, 20));
    const cached = client.getQueryData<{ pages: { items: string[] }[] }>(contents);
    expect(cached?.pages[0].items).toEqual(["from the inventory in use"]);
    expect(client.getQueryState(machineKeys.list)?.isInvalidated).toBe(false);
    unsubscribe();
  });

  it("keeps what Browse read while the same inventory stays in use, and rereads when another replaces it", async () => {
    const { current } = serve([inUse(earlier)]);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    await renderPanel("/", client);
    cleanup();

    readEarlier(client);
    await renderPanel("/", client);
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(client.getQueryState(contents)?.isInvalidated).toBe(false);
    cleanup();

    current.set(earlier, { ...inUse(earlier), in_use: false });
    current.set(later, inUse(later));
    await renderPanel("/", client);
    await waitFor(() => expect(client.getQueryState(contents)?.isInvalidated).toBe(true));
  });

  it("rereads a level Browse read before the panel opened, once the panel sees another inventory in use", async () => {
    const { current } = serve([inUse(earlier)]);
    serveBrowse(() => [...current.values()].find((item) => item.in_use)!.id, { [earlier]: 1_536, [later]: 3_072 });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    renderBrowse(client);
    expect((await screen.findByRole("row", { name: /log/ })).textContent).toContain("1.5 KiB");
    cleanup();

    current.set(earlier, { ...inUse(earlier), in_use: false });
    current.set(later, inUse(later));
    await renderPanel("/", client);
    cleanup();

    renderBrowse(client);
    await waitFor(() => expect(screen.getByRole("row", { name: /log/ }).textContent).toContain("3.0 KiB"));
  });
});

describe("a Filesystem whose machine page was read before another inventory came into use", () => {
  const before = workInUse.id;
  const after = "inv_d6jf9a8fctc5g3p2m7m0";
  const filesystem: StorageResource = { id: work.id, slug: "work" };

  /**
   * serveWork answers the reads of work as if the inventory `current()` names were in use: its
   * root and Browse's `runs/log` carry that inventory's size in `sizes`. The contract's story
   * answers every other read.
   */
  function serveWork(current: () => string, sizes: Record<string, { logical: number; rootAllocated: number; fileAllocated: number }>) {
    const story = fakeAPI({ ...storyAnswers(), "/api/v1/storage": page([work]) }).fetcher;
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      const path = url.split("?", 1)[0];
      const id = current();
      const observation = { ...archiveRoot.observation, inventory_id: id, subtree: { ...archiveRoot.observation.subtree, size_bytes: sizes[id].logical, allocated_bytes: sizes[id].rootAllocated } };
      if (path === `/api/v1/storage/${work.id}`) return Response.json({ ...work, inventory_id: id });
      if (path === `/api/v1/storage/${work.id}/path`) return Response.json({ ...archiveRoot, storage_id: work.id, observation });
      if (path === `/api/v1/storage/${work.id}/paths`) return Response.json(page([]));
      if (path === `/api/v1/storage/${work.id}/entries`) {
        const entry = v1Entry({ path: "runs/log", type: "file", listing_exact: { bytes: sizes[id].logical, allocated_bytes: sizes[id].fileAllocated, modified_at: null } }, "runs/");
        return Response.json({ items: [entry], total: 1, next_cursor: null, listing: { source: "inventory", inventory_id: id, observed_at: "2026-11-26T09:30:00.000000000Z", current_through: "2026-11-26T09:30:00.000000000Z", coverage: "full" }, warnings: [] });
      }
      if (path === collection) return Response.json(page(new URLSearchParams(url.split("?")[1]).has("status") ? [] : [{ ...workInUse, id }]));
      if (path.startsWith(`${collection}/`)) return Response.json({ ...workInUse, id });
      return story(input);
    }));
  }

  function renderAt(client: QueryClient, component: () => React.ReactNode, entry = "/") {
    answerRecord(client);
    vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
    const rootRoute = createRootRoute({ component });
    const router = createRouter({ routeTree: rootRoute, history: createMemoryHistory({ initialEntries: [entry] }) });
    render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);
  }

  /** size is the machine page's size of work, once its line is on screen. */
  async function size() {
    const line = (await screen.findByRole("link", { name: "Open filesystem work" })).closest("li")!;
    return line.querySelector(".machine-filesystem-size")?.textContent;
  }

  it("shows the root size of the inventory the panel confirms, after Browse below the root first read through it", async () => {
    let current = before;
    serveWork(() => current, {
      [before]: { logical: 1_536, rootAllocated: 4_096, fileAllocated: 2_048 },
      [after]: { logical: 3_072, rootAllocated: 12_288, fileAllocated: 8_192 },
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const machinePage = () => renderAt(client, () => <MachinePage machine={devbox} />, "/s/devbox?view=filesystems");

    machinePage();
    await waitFor(async () => expect(await size()).toBe("4.0 KiB"));
    cleanup();

    current = after;
    renderAt(client, () => <FilesView hasRun kind="filesystem" relativePath="runs/" resource={filesystem} search={{}} />);
    expect((await screen.findByRole("row", { name: /log/ })).textContent).toContain("8.0 KiB");
    cleanup();

    renderAt(client, () => <InventoryPanel base="/" browseHref="/s/work" kind="filesystem" resource={filesystem} search={{}} />);
    await waitFor(() => expect(text('[data-slot="badge"]')).toBe("In use"));
    cleanup();

    machinePage();
    await waitFor(async () => expect(await size()).toBe("12.0 KiB"));
  });

  it("does not offer Start for import-only external or client-read remote filesystems", async () => {
    const extResource: StorageResource = { canCreateInventory: false, id: "fs_ck000000041061050o3g", inventorySource: "import_only", protocol: "external", sizeBasis: "logical", slug: "dwd" };
    const hdfsClientResource: StorageResource = { canCreateInventory: false, clientOnly: true, id: "fs_ck000000041061050o40", inventorySource: "client", protocol: "hdfs", sizeBasis: "logical", slug: "analytics" };
    fakeAPI({
      ...storyAnswers(),
      "/api/v1/report-formats": { items: [] },
      [collection]: { items: [], next_cursor: null, total: 0 },
      [`/api/v1/storage/${extResource.id}`]: { ...work, filesystem: null, id: extResource.id, inventory_id: null, protocol: "external", reader: null, slug: "dwd", uri: "https://opendata.dwd.de/" },
      [`/api/v1/storage/${hdfsClientResource.id}`]: { ...work, filesystem: null, id: hdfsClientResource.id, inventory_id: null, protocol: "hdfs", reader: "client", slug: "analytics", uri: "hdfs://analytics" },
    });

    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    answerRecord(client);
    renderAt(client, () => <InventoryPanel base="/" browseHref="/s/dwd" kind="filesystem" resource={extResource} search={{}} />);
    expect(await screen.findByText(/import-only/i)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Start" })).toBeNull();
    cleanup();

    renderAt(client, () => <InventoryPanel base="/" browseHref="/s/analytics" kind="filesystem" resource={hdfsClientResource} search={{}} />);
    expect(await screen.findByText(/read by the client/i)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Start" })).toBeNull();
  });
});

/**
 * serveBrowse answers Browse's reads of `runs/` with one object listed through the inventory
 * `inUse` names, whose size is that inventory's in `sizes`, and leaves every other read to the
 * fetch stubbed before it.
 */
function serveBrowse(inUse: () => string, sizes: Record<string, number>) {
  const panel = globalThis.fetch;
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = String(input).split("?", 1)[0];
    if (path === `/api/v1/storage/${archive.id}/paths`) return Response.json({ items: [], total: 0, next_cursor: null });
    if (path !== `/api/v1/storage/${archive.id}/entries`) return panel(input, init);

    const id = inUse();
    const entry = v1Entry({ path: "runs/log", type: "object", listing_exact: { bytes: sizes[id], modified_at: null } }, "runs/");
    return Response.json({ items: [entry], total: 1, next_cursor: null, listing: { source: "inventory", inventory_id: id, observed_at: "2026-11-26T09:30:00.000000000Z", current_through: "2026-11-26T09:30:00.000000000Z", coverage: "full" }, warnings: [] });
  }));
}

/** renderBrowse opens Browse at `runs/`, directly below the root, whose header shows no inventory panel. */
function renderBrowse(client: QueryClient) {
  const rootRoute = createRootRoute({ component: () => <FilesView hasRun kind="bucket" relativePath="runs/" resource={resource} search={{}} /> });
  const router = createRouter({ routeTree: rootRoute, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);
}

it("polls an active inventory every two seconds until it settles", async () => {
  const { calls, current } = serve([archiveRunning]);
  await renderPanel();
  const shows = () => calls.filter((call) => call.url === `${collection}/${archiveRunning.id}`).length;
  expect(shows()).toBe(0);

  current.set(archiveRunning.id, { ...archiveInUse, id: archiveRunning.id });
  await waitFor(() => expect(shows()).toBeGreaterThanOrEqual(1), { timeout: 3_000 });
  await waitFor(() => expect(text('[data-slot="badge"]')).toBe("In use"));

  // Settling reads the lists again, since use changed; a settled inventory is not polled.
  await waitFor(() => expect(calls.filter((call) => call.url.startsWith(`${collection}?`)).length).toBeGreaterThan(4));
  const settledShows = shows();
  await new Promise((resolve) => setTimeout(resolve, 2_500));
  expect(shows()).toBe(settledShows);
}, 10_000);
