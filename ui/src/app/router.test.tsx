import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Outlet, RouterProvider, createMemoryHistory } from "@tanstack/react-router";
import { act, cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { initializeSession, resetSessionForTest } from "../api/session";
import { archive, devbox, Failure, fakeAPI, page, readOnlyRecord, record } from "../test/v1";
import { createAppRouter } from "./router";

vi.mock("./App", () => ({ App: () => <Outlet />, AppError: () => null }));
vi.mock("../location/LocationPage", () => ({ HomePage: () => <p>record</p> }));
vi.mock("../inventories/AllInventoriesPage", () => ({ AllInventoriesPage: () => <p>every inventory</p> }));
vi.mock("../inventories/InventoriesPage", () => ({ InventoriesPage: ({ slug }: { slug: string }) => <p>{`inventories of ${slug}`}</p> }));
vi.mock("../storage/AddStorage", () => ({ AddStoragePage: () => <p>add storage</p> }));
vi.mock("../storage/MachineSetup", () => ({ MachineSetupPage: () => <p>setup</p> }));
// Settings reads the record itself, as the real page does, so a failed read would start over if it mounted.
vi.mock("../settings/SettingsPage", async () => {
  const { useQuery } = await import("@tanstack/react-query");
  const { recordQuery } = await import("../api/v1/machines");
  return { SettingsPage: () => { useQuery(recordQuery); return <p>settings</p>; } };
});
vi.mock("../storage/StoragePage", () => ({ StoragePage: ({ pathname, slug }: { pathname: string; slug: string }) => <p>{`storage ${slug} at ${pathname}`}</p> }));

afterEach(() => {
  cleanup();
  resetSessionForTest();
  window.sessionStorage.clear();
  window.history.replaceState(null, "", "/");
  vi.restoreAllMocks();
});

it.each([
  ["/", "record"],
  ["/setup", "setup"],
  ["/settings", "settings"],
  ["/settings/x", "Page not found."],
  ["/add-storage", "add storage"],
  ["/inventories", "every inventory"],
  ["/inventories/work", "inventories of work"],
  ["/inventories/work/x", "Page not found."],
  ["/s/work", "storage work at /s/work"],
  ["/s/work/a/b", "storage work at /s/work/a/b"],
  ["/s/fs_00000000000000000010/runs", "storage fs_00000000000000000010 at /s/fs_00000000000000000010/runs"],
  ["/s/archive/runs/", "storage archive at /s/archive/runs/"],
  ["/s/devbox", "storage devbox at /s/devbox"],
  ["/s/devbox/", "storage devbox at /s/devbox/"],
  ["/s/laptop/C%3A/data", "storage laptop at /s/laptop/C%3A/data"],
  ["/m/devbox", "Page not found."],
  // The browser's own pages are outside `/s/`, so every other slug opens its storage.
  ["/s/id", "storage id at /s/id"],
  ["/s/id/secret", "storage id at /s/id/secret"],
  ["/elsewhere", "Page not found."],
])("opens %s as %s", async (pathname, shown) => {
  // The storage page reads the address as the browser holds it.
  window.history.replaceState(null, "", pathname);
  fakeAPI({ "/api/v1/record": record });
  render(<QueryClientProvider client={new QueryClient()}><RouterProvider router={createAppRouter(createMemoryHistory({ initialEntries: [pathname] }))} /></QueryClientProvider>);

  expect(await screen.findByText(shown)).toBeTruthy();
});

it.each(["/setup", "/settings", "/add-storage"])("opens %s on a read-only server as the one page that says so", async (pathname) => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  fakeAPI({ "/api/v1/record": readOnlyRecord });
  render(<QueryClientProvider client={new QueryClient()}><RouterProvider router={createAppRouter(createMemoryHistory({ initialEntries: [pathname] }))} /></QueryClientProvider>);

  expect(await screen.findByRole("heading", { level: 1, name: "This server is read-only" })).toBeTruthy();
  expect(screen.getByRole("link", { name: "Open the record" }).getAttribute("href")).toBe("/");
  expect(screen.queryByText(pathname.slice(1).replace("-", " "))).toBeNull();
});

it.each([["/setup", "setup"], ["/settings", "settings"], ["/add-storage", "add storage"]])("says on %s that the record could not be read, and reads it again only when asked", async (pathname, shown) => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const answers: Record<string, unknown> = { "/api/v1/record": new Failure(500, "INTERNAL") };
  const { fetcher } = fakeAPI(answers);
  const reads = () => fetcher.mock.calls.filter(([input]) => String(input).startsWith("/api/v1/record")).length;
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><RouterProvider router={createAppRouter(createMemoryHistory({ initialEntries: [pathname] }))} /></QueryClientProvider>);

  const again = await screen.findByRole("button", { name: "Try again" });
  await act(() => new Promise((resolve) => setTimeout(resolve, 100)));
  expect(reads()).toBe(1);
  expect(screen.queryByText(shown)).toBeNull();

  answers["/api/v1/record"] = record;
  await userEvent.click(again);
  expect(await screen.findByText(shown)).toBeTruthy();
});

/** openOld opens an old address with the record holding `storage`, and gives the router. */
function openOld(address: string, storage: unknown[]) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  vi.stubGlobal("fetch", vi.fn(async (input: string | URL | Request) => {
    const path = String(input).split("?", 1)[0];
    if (path === "/api/v1/storage") return Response.json(page(storage));
    if (path === "/api/v1/machines") return Response.json(page([devbox]));
    if (path === "/api/v1/record") return Response.json(record);
    throw new Error(`unexpected request ${String(input)}`);
  }));
  window.history.replaceState(null, "", address);
  const router = createAppRouter();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);
  return router;
}

it.each([
  ["/s/new", "add storage", "/add-storage", "", ""],
  ["/s/inventories", "every inventory", "/inventories", "", ""],
  ["/s/inventories/work?inventory=inv_d6jf9a8fctc5g3p2m7kg", "inventories of work", "/inventories/work", "?inventory=inv_d6jf9a8fctc5g3p2m7kg", ""],
  // An old Import inventory bookmark still lands on the import form.
  ["/s/inventories/work#inventory-import-title", "inventories of work", "/inventories/work", "", "#inventory-import-title"],
])("opens the old bookmark %s at the page's address now, where nothing is named like it", async (address, shown, pathname, search, hash) => {
  openOld(address, [archive]);

  expect(await screen.findByText(shown)).toBeTruthy();
  expect(window.location.pathname).toBe(pathname);
  expect(window.location.search).toBe(search);
  expect(window.location.hash).toBe(hash);
});

it.each([
  ["/s/new", "new", "storage new at /s/new", "/add-storage", "Open Add storage"],
  ["/s/inventories", "inventories", "storage inventories at /s/inventories", "/inventories", "Open Inventories"],
  ["/s/inventories/work", "inventories", "storage inventories at /s/inventories/work", "/inventories/work", "Open Inventories"],
])("offers, at %s, both the storage named %s and the page that was there, and opens the storage only when chosen", async (address, slug, shown, moved, offered) => {
  openOld(address, [archive, { ...archive, id: "bk_00000000000000000009", slug }]);

  const storage = await screen.findByRole("button", { name: `Open the storage ${slug}` });
  expect(screen.getByRole("link", { name: offered }).getAttribute("href")).toBe(moved);
  await settled();
  expect(screen.queryByText(shown)).toBeNull();
  expect(window.location.pathname).toBe(address);

  await userEvent.click(storage);
  expect(await screen.findByText(shown)).toBeTruthy();
  expect(window.location.pathname).toBe(address);
});

it("offers both when the lists cannot be read to tell, and opens neither by itself", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ error: { code: "INTERNAL", message: "no", details: {}, request_id: null } }, { status: 500 })));
  window.history.replaceState(null, "", "/s/inventories");
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><RouterProvider router={createAppRouter()} /></QueryClientProvider>);

  const storage = await screen.findByRole("button", { name: "Open the storage or machine named inventories" });
  expect(screen.getByRole("link", { name: "Open Inventories" }).getAttribute("href")).toBe("/inventories");
  await settled();
  expect(screen.queryByText("storage inventories at /s/inventories")).toBeNull();
  expect(screen.queryByText("every inventory")).toBeNull();
  expect(window.location.pathname).toBe("/s/inventories");

  await userEvent.click(storage);
  expect(await screen.findByText("storage inventories at /s/inventories")).toBeTruthy();
});

/** settled waits for the router's own rewrites of the address, which it makes after its first render. */
async function settled() {
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, 50)); });
}

it("starts after the session bootstrap removes the launch fragment from the address", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  window.history.replaceState(null, "", "/s/work#bootstrap=launch");
  const router = createAppRouter();
  const exchange = vi.fn(async (input: string | URL | Request) => String(input) === "/ui/config"
    ? Response.json({ auth_required: true })
    : Response.json({ token: "session" }));
  await initializeSession(undefined, exchange as typeof fetch);
  expect(window.location.hash).toBe("");

  render(<RouterProvider router={router} />);
  expect(await screen.findByText("storage work at /s/work")).toBeTruthy();
});

it("hands the storage page an address with an empty segment as the router collapses it", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  window.history.replaceState(null, "", "/s/devbox/a//b?view=inside");
  render(<RouterProvider router={createAppRouter()} />);

  expect(await screen.findByText("storage devbox at /s/devbox/a/b")).toBeTruthy();
  expect(window.location.pathname).toBe("/s/devbox/a/b");
});


it.each(["/s/devbox/%00", "/s/devbox/%00?view=contents"])("hands %s to the storage page unchanged, after the router's own rewrites, so it is refused and never becomes the machine's folder /", async (address) => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  window.history.replaceState(null, "", address);
  render(<RouterProvider router={createAppRouter()} />);

  expect(await screen.findByText("storage devbox at /s/devbox/%00")).toBeTruthy();
  await settled();
  expect(window.location.pathname).toBe("/s/devbox/%00");
  expect(screen.queryByText("storage devbox at /s/devbox")).toBeNull();
  expect(screen.queryByText("storage devbox at /s/devbox/")).toBeNull();
});

it("reads and writes an address's parameters as their text, never as JSON", async () => {
  fakeAPI({ "/api/v1/record": record });
  const router = createAppRouter(createMemoryHistory({ initialEntries: ["/?q=2024&cols=true&nest=1"] }));
  render(<QueryClientProvider client={new QueryClient()}><RouterProvider router={router} /></QueryClientProvider>);
  await screen.findByText("record");

  expect(router.state.location.search).toMatchObject({ q: "2024", cols: "true", nest: "1" });
  for (const q of ["2024", "true", "\"exit code\"", "null"]) {
    await act(() => router.navigate({ to: "/", search: { q } }));
    expect(router.state.location.search.q).toBe(q);
    expect(new URLSearchParams(router.state.location.searchStr).get("q")).toBe(q);
  }
});
