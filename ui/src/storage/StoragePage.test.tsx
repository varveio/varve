import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider, useRouterState } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { type Machine, machineListQuery } from "../api/v1/machines";
import type { Storage } from "../api/v1/storage";
import { archive, devbox, Failure, fakeAPI, labbox, page, storyAnswers, work } from "../test/v1";
import { rememberMarker } from "./marker";
import { StoragePage } from "./StoragePage";

vi.mock("../location/LocationPage", () => ({
  StorageLocationPage: ({ location }: { location: { kind: string; relativePath: string; resource: { id: string; machine?: string | null; mountedAt?: { machine: string; path: string }; slug: string | null } } }) =>
    <p data-machine={location.resource.machine ?? "this machine"} data-mounted={location.resource.mountedAt ? `${location.resource.mountedAt.machine}:${location.resource.mountedAt.path}` : ""}>{`${location.kind} ${location.resource.slug} [${location.relativePath}]`}</p>,
}));
vi.mock("../explorer/StorageExplorer", () => ({ StorageNotFound: ({ slug }: { slug: string }) => <p>{`not found ${slug}`}</p> }));
vi.mock("./MachinePage", () => ({ MachinePage: ({ machine }: { machine: Machine }) => <p>{`machine ${machine.slug}`}</p> }));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

/** renderPage renders the page for `pathname` inside a router at that address, and returns the router. */
function renderPage(pathname: string, answers: Record<string, unknown> = storyAnswers()) {
  return renderPageWithAPI(pathname, fakeAPI(answers));
}

function renderPageWithAPI(pathname: string, api: ReturnType<typeof fakeAPI>, client = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
  const slug = pathname.split("/")[2];
  const root = createRootRoute({ component: () => <StoragePage pathname={pathname} search={{}} slug={decodeURIComponent(slug)} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [pathname] }) });
  render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);
  return Object.assign(router, { api });
}

/** requested is every path the page asked the server for, without its query. */
function requested(router: ReturnType<typeof renderPage>) {
  return router.api.fetcher.mock.calls.map((call) => String(call[0]).split("?")[0]);
}

const notStorage = (slug: string) => ({ [`/api/v1/storage/${slug}`]: new Failure(404, "STORAGE_NOT_FOUND") });

/** filesystem is a Filesystem of `machine` mounted at `path`. */
function filesystem(id: string, slug: string, path: string, machine: Machine = devbox, firmlinks?: { machine_path: string; filesystem_path: string }[]): Storage {
  return { ...work, id, slug, uri: `file://${path}`, settings: { ...work.settings, machine_id: machine.id, path, boot_volume_group: firmlinks ? { firmlinks } : null } };
}

/** machineAnswers has Filesystems at /, /a/b and /data on devbox, and at /data, C:/ and /srv/archive on labbox. */
function machineAnswers(): Record<string, unknown> {
  const items = [
    filesystem("fs_d6jc2s8fctc5g3p2m710", "root", "/"),
    filesystem("fs_d6jc2s8fctc5g3p2m720", "ab", "/a/b"),
    filesystem("fs_d6jc2s8fctc5g3p2m730", "data", "/data"),
    filesystem("fs_d6jc2s8fctc5g3p2m740", "lab-data", "/data", labbox),
    filesystem("fs_d6jc2s8fctc5g3p2m750", "lab-c", "C:/", labbox),
    filesystem("fs_d6jc2s8fctc5g3p2m760", "vault", "/srv/archive", labbox),
  ];
  return { ...storyAnswers(), ...notStorage("devbox"), ...notStorage("labbox"), "/api/v1/storage": page([archive, ...items]) };
}

it("opens a Filesystem by its slug, naming where it is mounted, after checking for a machine slug", async () => {
  const router = renderPage("/s/work/runs");

  const shown = await screen.findByText("filesystem work [runs]");
  expect(shown.dataset.machine).toBe("this machine");
  expect(shown.dataset.mounted).toBe("devbox:/mnt/work");
  expect(requested(router)).not.toContain("/api/v1/machines/work");
  expect(router.api.unexpected).toEqual([]);
});

it("opens a Filesystem of another machine as one on that machine", async () => {
  renderPage("/s/work", { ...storyAnswers(), "/api/v1/record": { home_path: "/h", own_machine: labbox, default_machine_slug: null, server: { features: [] } } });

  expect((await screen.findByText("filesystem work []")).dataset.machine).toBe("devbox");
});

it("opens a storage by its ID in any case, and keeps linking by it", async () => {
  const router = renderPage(`/s/${work.id.toUpperCase()}/runs`, { ...storyAnswers(), [`/api/v1/storage/${work.id}`]: work });

  expect(await screen.findByText("filesystem work [runs]")).toBeTruthy();
  expect(requested(router)).toContain(`/api/v1/storage/${work.id}`);
});

it("reads a Bucket suffix as literal key bytes", async () => {
  renderPage("/s/archive/runs/;/42/");

  expect(await screen.findByText("bucket archive [runs//42/]")).toBeTruthy();
});

it("opens a cold Bucket slug while the machine list is pending", async () => {
  const api = fakeAPI(storyAnswers());
  const answer = api.fetcher.getMockImplementation()!;
  const machines = new Promise<Response>(() => {});
  api.fetcher.mockImplementation((input) => String(input).split("?")[0] === "/api/v1/machines" ? machines : answer(input));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  // The app shell starts this request alongside the route.
  void client.prefetchQuery(machineListQuery);
  const router = renderPageWithAPI("/s/archive/runs", api, client);

  expect(requested(router)).toContain("/api/v1/machines");
  await waitFor(() => expect(requested(router)).toContain("/api/v1/storage/archive"));
  expect(await screen.findByText("bucket archive [runs]")).toBeTruthy();
});

it.each(["id", "inventories", "new"])("opens a Bucket with the slug %s, which no page of the browser takes", async (slug) => {
  renderPage(`/s/${slug}/runs`, { ...storyAnswers(), [`/api/v1/storage/${slug}`]: { ...archive, slug } });

  expect(await screen.findByText(`bucket ${slug} [runs]`)).toBeTruthy();
});

// lab-box_0123456789abcdefghij looks like an ID, but an ID's type code has no hyphen, so it is a slug.
it.each(["nowhere", "lab-box_0123456789abcdefghij"])("reads %s, a slug no storage has, as a machine's, and says nothing has it when no machine does either", async (slug) => {
  const router = renderPage(`/s/${slug}`, { ...storyAnswers(), ...notStorage(slug), [`/api/v1/machines/${slug}`]: new Failure(404, "MACHINE_NOT_FOUND") });

  expect(await screen.findByText(`not found ${slug}`)).toBeTruthy();
  expect(requested(router)).toEqual(expect.arrayContaining([`/api/v1/storage/${slug}`, `/api/v1/machines/${slug}`]));
});

it.each([
  ["not built", new Failure(501, "NOT_IMPLEMENTED")],
  ["forbidden", new Failure(403, "FORBIDDEN")],
  ["failing", new Failure(500, "INTERNAL")],
])("says why when the storage read is %s, and never takes it for a machine", async (_, failure) => {
  const router = renderPage("/s/work", { ...storyAnswers(), "/api/v1/storage/work": failure });

  expect(await screen.findByText(`${failure.code}:`)).toBeTruthy();
  expect(requested(router)).not.toContain("/api/v1/machines/work");
});

it("says why when the machine read fails", async () => {
  renderPage("/s/devbox", { ...machineAnswers(), "/api/v1/machines": page([labbox]), "/api/v1/machines/devbox": new Failure(501, "NOT_IMPLEMENTED") });

  expect(await screen.findByText("NOT_IMPLEMENTED:")).toBeTruthy();
});

it("opens a listed machine by slug without requesting it as storage", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(machineListQuery.queryKey, [devbox, labbox]);
  const router = renderPageWithAPI("/s/devbox", fakeAPI(machineAnswers()), client);

  expect(await screen.findByText("machine devbox")).toBeTruthy();
  expect(requested(router)).not.toContain("/api/v1/storage/devbox");
});

it("reads a machine's ID as a machine's without asking for a storage", async () => {
  const router = renderPage(`/s/${devbox.id}`, { ...machineAnswers(), [`/api/v1/machines/${devbox.id}`]: devbox });

  expect(await screen.findByText("machine devbox")).toBeTruthy();
  expect(requested(router).some((path) => path.startsWith("/api/v1/storage/"))).toBe(false);
});

it.each([
  ["a segment no handle can be", "/s/Not%20A%20Slug", "not found Not A Slug"],
  ["a reserved slug", "/s/file", "not found file"],
  ["a segment shaped like another type's ID", "/s/inv_d6jd41gfctc5g3p2m7j0", "not found inv_d6jd41gfctc5g3p2m7j0"],
  ["a storage ID whose payload is not canonical", "/s/fs_d6jc2s8fctc5g3p2m7g1", "not found fs_d6jc2s8fctc5g3p2m7g1"],
])("asks for nothing at %s", async (_, pathname, shown) => {
  const router = renderPage(pathname, { ...storyAnswers(), "/api/v1/machines/inv_d6jd41gfctc5g3p2m7j0": new Failure(404, "MACHINE_NOT_FOUND") });

  expect(await screen.findByText(shown)).toBeTruthy();
  expect(requested(router).filter((path) => path.startsWith("/api/v1/storage/") || path.startsWith("/api/v1/machines/"))).toEqual([]);
});

it.each([
  ["/s/devbox/a", "root [a]"],
  ["/s/devbox/a/bc", "root [a/bc]"],
  ["/s/devbox/a/b", "ab []"],
  ["/s/devbox/a/b/c/d", "ab [c/d]"],
  ["/s/devbox/data/runs", "data [runs]"],
  ["/s/labbox/data/runs", "lab-data [runs]"],
  ["/s/labbox/srv/archive/2026", "vault [2026]"],
])("opens %s in the deepest Filesystem of that machine containing it", async (pathname, shown) => {
  renderPage(pathname, machineAnswers());

  expect(await screen.findByText(`filesystem ${shown}`)).toBeTruthy();
});

it.each([
  ["/s/devbox", "/s/devbox"],
  // The router counts a trailing slash as the same address, so it may stay.
  ["/s/devbox/", "/s/devbox/"],
])("opens %s, the folder / on a machine, as the machine's page", async (pathname, normalized) => {
  const router = renderPage(pathname, machineAnswers());

  expect(await screen.findByText("machine devbox")).toBeTruthy();
  await waitFor(() => expect(router.state.location.pathname).toBe(normalized));
});

it.each([
  ["/s/devbox/a//b", "ab []", "/s/devbox/a/b"],
  ["/s/devbox/a/%2E/b/c", "ab [c]", "/s/devbox/a/b/c"],
  ["/s/devbox/a/b/%2E%2E/x", "root [a/x]", "/s/devbox/a/x"],
])("opens %s as the address normalized, and puts that address in the address bar", async (pathname, shown, normalized) => {
  const router = renderPage(pathname, machineAnswers());

  expect(await screen.findByText(`filesystem ${shown}`)).toBeTruthy();
  await waitFor(() => expect(router.state.location.pathname).toBe(normalized));
});

it.each(["/s/devbox/%00", "/s/devbox/a%2Fb"])("refuses %s, which normalization gives no meaning, and opens nothing", async (pathname) => {
  renderPage(pathname, machineAnswers());

  expect(await screen.findByRole("heading", { name: "Malformed path" })).toBeTruthy();
  expect(screen.queryByText(/^filesystem /)).toBeNull();
});

it("says no Filesystem of a machine contains a path, naming both, with the machine's page", async () => {
  renderPage("/s/labbox/etc/hosts", machineAnswers());

  const notice = await screen.findByRole("group", { name: "No filesystem on labbox contains /etc/hosts" });
  expect(notice.textContent).toContain("/etc/hosts");
  expect(screen.getByRole("button", { name: "Open labbox" }).getAttribute("href")).toBe("/s/labbox");
});

it("says why a path on a machine cannot be opened when the storage list fails", async () => {
  renderPage("/s/devbox/a", { ...machineAnswers(), "/api/v1/storage": new Failure(403, "FORBIDDEN") });

  expect(await screen.findByText("FORBIDDEN:")).toBeTruthy();
});

it.each([
  ["/s/mac/Applications/alice", "mac-data [Applications/alice]"],
  ["/s/mac/System/Volumes/Data/Applications/alice", "mac-data [Applications/alice]"],
  ["/s/mac/Volumes/Media/x", "media [x]"],
])("opens %s on a Mac in its Data spelling", async (pathname, shown) => {
  const mac = { ...labbox, id: "mch_d6jc2rofctc5g3p2m7g8", slug: "mac" };
  const items = [
    filesystem("fs_d6jc2s8fctc5g3p2m810", "mac-data", "/System/Volumes/Data", mac, [{ machine_path: "/Applications", filesystem_path: "Applications" }, { machine_path: "/Volumes", filesystem_path: "Volumes" }]),
    filesystem("fs_d6jc2s8fctc5g3p2m820", "media", "/Volumes/Media", mac),
  ];
  renderPage(pathname, { ...storyAnswers(), ...notStorage("mac"), "/api/v1/machines/mac": mac, "/api/v1/storage": page(items) });

  const opened = await screen.findByText(`filesystem ${shown}`);
  if (shown.startsWith("mac-data")) expect(opened.dataset.mounted).toBe("mac:/");
});

it("shows a kept marker outcome on its own Filesystem's root only, and only once", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  fakeAPI({ ...storyAnswers(), "/api/v1/storage/scratch": { ...work, id: "fs_d6jc2s8fctc5g3p2m7z0", slug: "scratch" } });
  rememberMarker(work.id, { path: "/mnt/work/.varveio-fs", outcome: "failed", error: { code: "MARKER_CONFLICT", message: "marker not writable", details: { reason: "not_writable" }, request_id: null } });
  const Page = () => {
    const pathname = useRouterState({ select: (state) => state.location.pathname });
    return <StoragePage pathname={pathname} search={{}} slug={pathname.split("/")[2]} />;
  };
  const router = createRouter({ routeTree: createRootRoute({ component: Page }), history: createMemoryHistory({ initialEntries: ["/s/work"] }) });
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><RouterProvider router={router} /></QueryClientProvider>);

  expect(await screen.findByText("Marker not written: the mount is read-only, or Varve may not write there")).toBeTruthy();
  await router.navigate({ href: "/s/scratch" });
  expect(await screen.findByText("filesystem scratch []")).toBeTruthy();
  expect(screen.queryByText(/Marker not written/)).toBeNull();
  await router.navigate({ href: "/s/work" });
  expect(await screen.findByText("filesystem work []")).toBeTruthy();
  expect(screen.queryByText(/Marker not written/)).toBeNull();
});
