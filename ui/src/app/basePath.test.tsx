import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, Outlet, RouterProvider } from "@tanstack/react-router";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { readBasePath } from "../basePath";
import { archive, fakeAPI, page, readOnlyRecord, record } from "../test/v1";

vi.mock("./App", () => ({ App: () => <Outlet />, AppError: () => null }));
vi.mock("../location/LocationPage", async () => {
  const { LocationLink } = await import("../components/LocationLink");
  return { HomePage: () => <LocationLink href="/s/work/runs">open work</LocationLink> };
});
vi.mock("../settings/SettingsPage", () => ({ SettingsPage: () => <p>settings</p> }));
vi.mock("../storage/StoragePage", () => ({ StoragePage: ({ pathname, slug }: { pathname: string; slug: string }) => <p>{`storage ${slug} at ${pathname}`}</p> }));

function serveUnder(base: string | null) {
  document.querySelectorAll('meta[name="varve-base-path"]').forEach((element) => element.remove());
  if (base === null) return;

  const meta = document.createElement("meta");
  meta.name = "varve-base-path";
  meta.content = base;
  document.head.append(meta);
}

afterEach(() => {
  cleanup();
  serveUnder(null);
  window.history.replaceState(null, "", "/");
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  vi.resetModules();
});

it("reads the base path the server wrote into the page, and refuses any other value", () => {
  serveUnder(null);
  expect(readBasePath(document)).toBe("");

  for (const base of ["", "/demo", "/team/demo-1", "/.demo", "/a..b/...", "/demo/.well-known"]) {
    serveUnder(base);
    expect(readBasePath(document)).toBe(base);
  }

  for (const base of ["__VARVE_BASE_PATH__", "demo", "/demo/", "//evil.example", "/demo?x", "/de mo", "/.", "/..", "/demo/.", "/demo/..", "/./demo", "/demo/../x", "https://evil.example/demo"]) {
    serveUnder(base);
    expect(() => readBasePath(document)).toThrow("valid base path");
  }
});

it("names the server's paths under the base, and the app's paths below it", async () => {
  const named = async (base: string, address: string) => {
    serveUnder(base);
    vi.resetModules();
    window.history.replaceState(null, "", address);
    const { absoluteAddress, appPathname, withBase } = await import("../basePath");

    return [withBase("/ui/config"), absoluteAddress("/s/work"), appPathname()];
  };

  const origin = window.location.origin;
  expect(await named("", "/s/work/C%3A")).toEqual(["/ui/config", `${origin}/s/work`, "/s/work/C%3A"]);
  expect(await named("/demo", "/demo/s/work/C%3A")).toEqual(["/demo/ui/config", `${origin}/demo/s/work`, "/s/work/C%3A"]);
  expect((await named("/demo", "/demo/"))[2]).toBe("/");
  expect((await named("/demo", "/demonstration/s/work"))[2]).toBe("/demonstration/s/work");
});

it("sends every request of the session and of the API under the base path", async () => {
  serveUnder("/demo");
  vi.resetModules();
  const { fetcher } = fakeAPI({ "/demo/ui/config": { auth_required: true }, "/demo/ui/session": { token: "session" }, "/demo/api/v1/record": record });
  const { initializeSession } = await import("../api/session");
  const { get, post, route } = await import("../api/v1/request");

  const replaceURL = vi.fn();
  await initializeSession({ hash: "#bootstrap=launch", pathAndQuery: "/demo/s/work", replaceURL, read: () => null, write: vi.fn() });
  await get(route`/record`, { view: "status" });
  await post(route`/paths/query`, { limit: 1 }).catch(() => undefined);

  expect(fetcher.mock.calls.map(([input]) => String(input))).toEqual(["/demo/ui/config", "/demo/ui/session", "/demo/api/v1/record?view=status", "/demo/api/v1/paths/query"]);
  // The address bar keeps its own path, which already holds the base.
  expect(replaceURL).toHaveBeenCalledWith("/demo/s/work");
});

async function openUnderBase(address: string) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  serveUnder("/demo");
  vi.resetModules();
  fakeAPI({ "/demo/api/v1/record": record });
  window.history.replaceState(null, "", address);
  const { createAppRouter } = await import("./router");
  const router = createAppRouter();
  render(<QueryClientProvider client={new QueryClient()}><RouterProvider router={router} /></QueryClientProvider>);

  return router;
}

it.each([
  ["/demo/s/work", "storage work at /s/work"],
  ["/demo/s/laptop/C%3A/data", "storage laptop at /s/laptop/C%3A/data"],
  ["/demo/s/archive/runs/", "storage archive at /s/archive/runs/"],
  // A storage named like the base keeps its own address below it.
  ["/demo/s/demo/demo", "storage demo at /s/demo/demo"],
  ["/demo/settings", "settings"],
  ["/demo/elsewhere", "Page not found."],
])("opens the deep link %s under the base path as %s", async (address, shown) => {
  await openUnderBase(address);

  expect(await screen.findByText(shown)).toBeTruthy();
  expect(window.location.pathname).toBe(address);
});

it.each([
  ["/demo/", "/demo/s/archive"],
  ["/demo/?q=project%3Aatlas", "/demo/s/archive?q=project%3Aatlas"],
  ["/demo/?view=inside", "/demo/s/archive?view=inside"],
  ["/demo/?q=a&storage=bk_other&path=x", "/demo/s/archive?q=a"],
])("opens the one storage of a read-only server from %s at %s", async (address, opened) => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  serveUnder("/demo");
  vi.resetModules();
  fakeAPI({ "/demo/api/v1/record": readOnlyRecord, "/demo/api/v1/storage": page([archive]) });
  window.history.replaceState(null, "", address);
  const { createAppRouter } = await import("./router");
  render(<QueryClientProvider client={new QueryClient()}><RouterProvider router={createAppRouter()} /></QueryClientProvider>);

  expect(await screen.findByText("storage archive at /s/archive")).toBeTruthy();
  expect(`${window.location.pathname}${window.location.search}`).toBe(opened);
});

it("links and navigates under the base path while the routes keep their own addresses", async () => {
  const router = await openUnderBase("/demo/");

  const link = await screen.findByRole("link", { name: "open work" });
  expect(link.getAttribute("href")).toBe("/demo/s/work/runs");
  await userEvent.click(link);
  expect(await screen.findByText("storage work at /s/work/runs")).toBeTruthy();
  expect(window.location.pathname).toBe("/demo/s/work/runs");

  await act(() => router.navigate({ href: "/settings" }));
  expect(await screen.findByText("settings")).toBeTruthy();
  expect(window.location.pathname).toBe("/demo/settings");
  expect(router.state.location.pathname).toBe("/settings");
});

it("copies a storage's stable link as the address the server answers under the base path", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  serveUnder("/demo");
  vi.resetModules();
  fakeAPI({ "/demo/api/v1/record": record });
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  const { LocationDetails } = await import("../explorer/StorageExplorer");
  const root = createRootRoute({ component: () => <LocationDetails kind="filesystem" relativePath="" resource={{ id: "fs_00000000000000000000", slug: null }} stableHref="/s/fs_00000000000000000000" /> });
  render(<QueryClientProvider client={new QueryClient()}><RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} /></QueryClientProvider>);

  await userEvent.click(await screen.findByRole("button", { name: "Copy stable link" }));
  await waitFor(() => expect(writeText).toHaveBeenCalledWith(`${window.location.origin}/demo/s/fs_00000000000000000000`));
});
