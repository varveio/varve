import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import type { Machine } from "../api/v1/machines";
import { storageKeys } from "../api/v1/storage";
import { parseRecordSearch } from "../navigation";
import { archive, devbox, Failure, fakeAPI, labbox, page, record, work } from "../test/v1";
import { archiveInUse, archivePending, inventoryPage } from "../test/v1-inventories";
import { InventoriesPage } from "./InventoriesPage";

const create = `/api/v1/storage/${work.id}/inventories`;
const started = { ...archivePending, storage_id: work.id };

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

/**
 * serve answers the page's reads for the Filesystem work with no inventory, on devbox or on
 * `parent`, by its slug and its ID, and answers a start and an import.
 */
function serve(parent: Machine = devbox) {
  const storage = { ...work, filesystem: { ...work.filesystem, machine_id: parent.id } };
  return fakeAPI({
    "/api/v1/record": record,
    "/api/v1/machines": page<Machine>([devbox, labbox]),
    "/api/v1/storage/work": storage,
    [`/api/v1/storage/${work.id}`]: storage,
    "/api/v1/inventories": page([]),
    [create]: { inventory: started, created: true },
    [`${create}/commit`]: { inventory: { ...started, status: "completed" }, created: true },
    [`/api/v1/inventories/${started.id}`]: started,
  });
}

/** posts are the POSTs a fake answered: their path and body. */
function posts(fetcher: ReturnType<typeof fakeAPI>["fetcher"]) {
  const calls = fetcher.mock.calls as unknown as [string, RequestInit | undefined][];
  return calls.flatMap(([input, init]) => init?.method === "POST" ? [{ path: input, body: init.body }] : []);
}

/** renderPage opens `entry` on the route the app serves inventories from. */
async function renderPage(entry = "/inventories/work", client = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const rootRoute = createRootRoute();
  const inventoriesRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/inventories/$slug",
    validateSearch: parseRecordSearch,
    component: () => <InventoriesPage search={inventoriesRoute.useSearch()} slug={inventoriesRoute.useParams().slug} />,
  });
  const router = createRouter({ routeTree: rootRoute.addChildren([inventoriesRoute]), history: createMemoryHistory({ initialEntries: [entry] }) });
  render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);
  return router;
}

it("reads the storage by its slug and links to every inventory, reading no capability document", async () => {
  const { fetcher, unexpected } = serve();
  await renderPage();

  await screen.findByText(/This storage has no inventory yet/);
  expect(screen.getByRole("link", { name: "Every inventory" }).getAttribute("href")).toBe("/inventories");
  expect(fetcher.mock.calls.map(([input]) => String(input)).filter((url) => !url.startsWith("/api/v1/"))).toEqual([]);
  expect(unexpected).toEqual([]);
});

it("shows a Filesystem the panel a Bucket has, and starts a listing with no access choice", async () => {
  const { fetcher } = serve();
  const router = await renderPage();

  await screen.findByText("This storage has no inventory yet. Start reads the storage to make an inventory for Files and Overview. The listing can omit entries it could not read.");
  expect(screen.queryByLabelText(/List without credentials/)).toBeNull();
  expect(screen.getByRole("heading", { name: "Import an existing inventory" })).toBeTruthy();

  await userEvent.click(screen.getByRole("button", { name: "Start" }));

  await waitFor(() => expect(posts(fetcher)).toEqual([{ path: create, body: "{}" }]));
  await waitFor(() => expect(router.state.location.search).toMatchObject({ inventory: started.id }));
});

it("offers a Filesystem on another machine an import, not a listing, and says why", async () => {
  const { fetcher } = serve(labbox);
  await renderPage();

  await screen.findByText(/on another machine, so Varve cannot list it from here/);
  expect(screen.queryByRole("button", { name: "Start" })).toBeNull();

  await userEvent.type(screen.getByLabelText("Dataset location"), "s3://listings/run/");
  await userEvent.click(screen.getByRole("button", { name: "Import" }));

  await waitFor(() => expect(posts(fetcher)).toEqual([{ path: `${create}/commit`, body: JSON.stringify({ location: "s3://listings/run/" }) }]));
});

it("opens the inventories of a Filesystem by its ID in any letter case, linking it by its machine", async () => {
  serve();
  await renderPage(`/inventories/${work.id.toUpperCase()}`);

  await screen.findByText(/This storage has no inventory yet/);
  const trail = screen.getByRole("navigation", { name: "Path location" });
  expect(trail.textContent).toBe("Record/devbox/work/Inventories");
  expect(within(trail).getByRole("link", { name: "devbox" }).getAttribute("href")).toBe("/s/devbox");
});

it("says there is no such storage for a slug that names none", async () => {
  fakeAPI({ "/api/v1/record": record, "/api/v1/storage/scratch": new Failure(404, "STORAGE_NOT_FOUND") });
  await renderPage("/inventories/scratch");

  expect(await screen.findByRole("group", { name: "No filesystem or bucket named scratch" })).toBeTruthy();
});

it("rereads the storage it moves to on the same route, and shows that storage's inventory in use", async () => {
  vi.stubGlobal("fetch", vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    const storage = url.searchParams.get("storage");
    const answers: Record<string, unknown> = {
      "/api/v1/record": record,
      "/api/v1/report-formats": { items: [] },
      "/api/v1/machines": page<Machine>([devbox, labbox]),
      "/api/v1/storage/work": work,
      [`/api/v1/storage/${work.id}`]: work,
      [`/api/v1/storage/${archive.id}`]: archive,
      "/api/v1/inventories": inventoryPage(storage === archive.id && url.searchParams.get("status") === null ? [archiveInUse] : []),
      [`/api/v1/inventories/${archiveInUse.id}`]: archiveInUse,
    };
    if (!(url.pathname in answers)) throw new Error(`unexpected ${url.pathname}`);
    return Response.json(answers[url.pathname]);
  }));
  // The app's client keeps a read fresh for 15 seconds; archive's was read moments ago.
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 15_000 } } });
  const router = await renderPage("/inventories/work", client);
  await screen.findByText(/This storage has no inventory yet/);

  client.setQueryData(storageKeys.one(archive.id), archive);
  await router.navigate({ to: "/inventories/$slug", params: { slug: archive.id } });

  await waitFor(() => expect(screen.queryByRole("status", { name: "Loading inventories" })).toBeNull());
  expect(document.querySelector('[data-slot="badge"]')?.textContent).toBe("In use");
  expect(screen.getByRole("link", { name: "Files" })).toBeTruthy();
});
