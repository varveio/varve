import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import type { InventoryPage } from "../api/v1/inventories";
import { analytics, archive, devbox, page, work } from "../test/v1";
import { archiveExternal, archiveInUse, archiveRunning, inventoryPage, workInUse } from "../test/v1-inventories";
import { AllInventoriesPage } from "./AllInventoriesPage";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

/** serve answers the page's reads; `pages` are the inventory pages in order, each after the cursor of the one before. */
function serve(pages: InventoryPage[], storage: unknown[] = [archive]) {
  const listed: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    const path = url.split("?", 1)[0];
    if (path === "/api/v1/storage") return Response.json(page(storage));
    if (path === "/api/v1/machines") return Response.json(page([devbox]));
    if (path === "/api/v1/inventories") {
      listed.push(url);
      const cursor = new URLSearchParams(url.split("?")[1] ?? "").get("cursor");
      return Response.json(cursor ? pages[Number(cursor)] : pages[0]);
    }
    throw new Error(`unexpected request ${url}`);
  }));
  return listed;
}

function renderPage() {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const root = createRootRoute({ component: AllInventoriesPage });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/inventories"] }) });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);
}

it("lists every storage's inventories with their storage, state, sizes and count, reading no capability document", async () => {
  // work is not in the storage list, so its row names it by ID.
  const listed = serve([inventoryPage([archiveRunning, archiveInUse, archiveExternal, workInUse])]);

  renderPage();
  const table = await screen.findByRole("table", { name: "Inventories" });
  expect(listed).toEqual(["/api/v1/inventories?limit=50"]);

  const rows = within(table).getAllByRole("row").slice(1);
  expect(rows).toHaveLength(4);
  expect(within(rows[0]).getByRole("link").getAttribute("href")).toBe(`/inventories/archive?inventory=${archiveRunning.id}`);
  expect(within(rows[0]).getByText("Listing")).toBeTruthy();
  expect(rows[0].textContent).toContain("—");
  expect(within(rows[1]).getByRole("link", { name: `archive: inventory ${archiveInUse.id}` })).toBeTruthy();
  expect(rows[1].textContent).toContain("In use");
  expect(rows[1].textContent).toContain("48,210");
  expect(rows[1].textContent).toContain("1.2 TiB");
  expect(rows[2].textContent).toContain("imported");
  expect(rows[2].textContent).toContain("Complete");
  expect(within(rows[2]).getByText(archiveExternal.id).tagName).toBe("CODE");
  expect(within(rows[3]).queryByRole("link")).toBeNull();
  expect(within(rows[3]).getByText(work.id).tagName).toBe("CODE");

  expect(within(table).getByRole("columnheader", { name: "On disk" })).toBeTruthy();
  // None of these inventories says what its files take, so no row has a footprint and no sum is made.
  expect(rows.map((row) => row.querySelectorAll("td")[4].textContent)).toEqual(["—", "—", "—", "—"]);
  expect(document.querySelector(".inventories-summary")?.textContent).toBe("4 inventories");
  expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
});

it("says under its storage which one prefix an inventory covers", async () => {
  serve([inventoryPage([{ ...archiveExternal, scope_prefix: "atlas/2026/" }, archiveInUse])]);

  renderPage();
  const rows = within(await screen.findByRole("table", { name: "Inventories" })).getAllByRole("row").slice(1);
  expect(rows.map((row) => row.querySelector("td")?.textContent)).toEqual(["archiveonly atlas/2026/", "archive"]);
});

it("shows a Filesystem without a slug by its machine and path, and links it by its ID", async () => {
  serve([inventoryPage([workInUse])], [archive, { ...work, slug: null }]);

  renderPage();
  const table = await screen.findByRole("table", { name: "Inventories" });
  const link = await within(table).findByRole("link", { name: `devbox:/mnt/work: inventory ${workInUse.id}` });

  expect(link.textContent).toBe("devbox:/mnt/work");
  expect(link.getAttribute("href")).toBe(`/inventories/${work.id}?inventory=${workInUse.id}`);
});

it("loads another page only when asked, by the cursor of the one before", async () => {
  const listed = serve([
    inventoryPage([archiveInUse], 2, "1"),
    inventoryPage([archiveExternal], 2),
  ]);

  renderPage();
  await screen.findByRole("table", { name: "Inventories" });
  expect(document.querySelector(".inventories-summary")?.textContent).toBe("2 inventories");
  expect(screen.getByText("1 of 2 shown")).toBeTruthy();

  await userEvent.click(screen.getByRole("button", { name: "Load more" }));
  await waitFor(() => expect(within(screen.getByRole("table", { name: "Inventories" })).getAllByRole("row")).toHaveLength(3));
  expect(listed).toEqual(["/api/v1/inventories?limit=50", "/api/v1/inventories?limit=50&cursor=1"]);
  expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
});

it("shows how much disk each inventory itself takes, and adds up those that say", async () => {
  const kept = { ...archiveInUse, stored_bytes: 3 * 1024 * 1024 };
  // An imported inventory's files stay where they were imported from, yet it may say what they take.
  const imported = { ...archiveExternal, stored_bytes: 1024 * 1024 };
  const unmeasured = { ...workInUse, stored_bytes: null, result: { ...workInUse.result, size_bytes: 8192, allocated_bytes: 4096 } };
  serve([inventoryPage([archiveRunning, kept, imported, unmeasured])]);

  renderPage();
  const table = await screen.findByRole("table", { name: "Inventories" });
  const rows = within(table).getAllByRole("row").slice(1);
  const onDisk = (row: HTMLElement) => row.querySelectorAll("td")[4];
  expect(onDisk(rows[1]).textContent).toBe("3.0 MiB");
  expect(onDisk(rows[1]).dataset.label).toBe("On disk");
  // The inventory's own footprint is not the size of what it listed.
  expect(rows[1].querySelectorAll("td")[3].textContent).toBe("1.2 TiB");
  expect(onDisk(rows[2]).textContent).toBe("1.0 MiB");
  expect(onDisk(rows[0]).textContent).toBe("—");
  expect(onDisk(rows[3]).textContent).toBe("—");
  expect(rows[3].querySelectorAll("td")[3].textContent).toBe("4.0 KiB · Apparent size: 8.0 KiB");
  expect(rows[3].querySelector("td .phone-facts")?.textContent).toBe(" · Apparent size: 8.0 KiB");
  expect(rows[3].querySelectorAll("td")[3].getAttribute("title")).toBe("On disk: 4.0 KiB · Apparent size: 8.0 KiB");
  expect(rows[3].querySelector("details")).toBeNull();
  expect(document.querySelector(".inventories-summary")?.textContent).toBe("4 inventories · 4.0 MiB on disk across 2 measured inventories");
});

it("loads another page only when asked, and says the sum covers the rows shown", async () => {
  serve([
    inventoryPage([{ ...archiveInUse, stored_bytes: 1024 }], 2, "1"),
    inventoryPage([{ ...workInUse, stored_bytes: 2048 }], 2),
  ]);

  renderPage();
  await screen.findByRole("table", { name: "Inventories" });
  expect(document.querySelector(".inventories-summary")?.textContent).toBe("2 inventories · 1.0 KiB on disk across 1 measured inventory, of those shown");

  await userEvent.click(screen.getByRole("button", { name: "Load more" }));
  await waitFor(() => expect(within(screen.getByRole("table", { name: "Inventories" })).getAllByRole("row")).toHaveLength(3));
  expect(document.querySelector(".inventories-summary")?.textContent).toBe("2 inventories · 3.0 KiB on disk across 2 measured inventories");
});

it("says why the inventories could not be read", async () => {
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => String(input).startsWith("/api/v1/inventories")
    ? Response.json({ error: { code: "NOT_IMPLEMENTED", message: "operation is not implemented", details: {}, request_id: null } }, { status: 501 })
    : Response.json(page([archive]))));

  renderPage();
  expect((await screen.findByRole("alert")).querySelector("[data-code]")?.getAttribute("data-code")).toBe("NOT_IMPLEMENTED");
});

it("counts a Filesystem's files and a Bucket's objects, and marks a partial listing's count and size", async () => {
  const partial = { ...archiveExternal, result: { ...archiveExternal.result, coverage: "truncated" as const } };
  const qualified = {
    ...workInUse,
    id: "inv_d6jf9a8fctc5g3p2m7km",
    result: { ...workInUse.result, coverage: "truncated" as const, unread_entries_only: 1 },
  };
  // An HDFS listing records no space on disk: its size is the length of its files.
  const remote = { ...workInUse, id: "inv_d6jf9a8fctc5g3p2m7k0", storage_id: analytics.id, result: { ...workInUse.result, allocated_bytes: null } };
  serve([inventoryPage([archiveInUse, partial, workInUse, qualified, remote])], [archive, analytics]);
  renderPage();

  const table = await screen.findByRole("table", { name: "Inventories" });
  const rows = within(table).getAllByRole("row").slice(1);
  const count = (row: HTMLElement) => row.querySelectorAll("td")[2];
  const size = (row: HTMLElement) => row.querySelectorAll("td")[3];
  expect(within(table).getByRole("columnheader", { name: "Files / objects" })).toBeTruthy();
  expect(count(rows[0]).textContent).toBe("48,210 objects");
  expect(count(rows[0]).dataset.label).toBe("Objects");
  expect(size(rows[0]).textContent).toBe("1.2 TiB");
  expect(count(rows[1]).textContent).toBe("47,950 objects (partial)");
  expect.soft(size(rows[1]).textContent).toBe("≥1.2 TiB");
  expect.soft(size(rows[1]).getAttribute("title")).toBe("Size: ≥1.2 TiB");
  expect(count(rows[2]).textContent).toBe("1,204 files");
  expect(count(rows[2]).dataset.label).toBe("Files");
  expect(count(rows[3]).textContent).toBe("1,204 files (partial)");
  expect.soft(size(rows[3]).textContent).toBe("51.0 MiB · Apparent size: 50.0 MiB");
  expect.soft(size(rows[1]).querySelector(".phone-facts")).toBeNull();
  expect.soft(size(rows[3]).getAttribute("title")).toBe("On disk: 51.0 MiB · Apparent size: 50.0 MiB");
  expect(count(rows[3]).dataset.label).toBe("Files");
  expect(count(rows[4]).textContent).toBe("1,204 files");
  expect(size(rows[4]).textContent).toBe("50.0 MiB");
  expect(size(rows[4]).getAttribute("title")).toBe("Size: 50.0 MiB");
});
