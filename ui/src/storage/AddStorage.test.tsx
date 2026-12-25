import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider, useRouterState } from "@tanstack/react-router";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { StorageGroups } from "../test/StorageGroups";
import { AddStoragePage, bucketRequest, compatibleCommands, filesystemRequest, type StorageDraft, typedPathMarker } from "./AddStorage";
import { MarkerNotice } from "./marker";
import { type Mount, recordQuery } from "../api/v1/machines";
import { pathKeys } from "../api/v1/paths";
import { get, route } from "../api/v1/request";
import { recordKeys } from "../record/reads";
import type { MarkerOutcome } from "../api/v1/storage";
import { devbox, devboxMounts, legacyWire, page, record, work } from "../test/v1";

/** stubFetch fakes the server with `old`, its old routes, which legacyWire answers the v1 calls through. */
const stubFetch = (old: Parameters<typeof legacyWire>[0]) => vi.stubGlobal("fetch", legacyWire(old));

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const draft = (overrides: Partial<StorageDraft>): StorageDraft => ({ kind: "bucket", path: "", provider: "s3", name: "", region: "", pathStyle: false, slug: "", contents: "none", inventoryLocation: "", anonymous: false, ...overrides });

describe("bucketRequest", () => {
  it("requires a name, and a region for S3", () => {
    expect(bucketRequest(draft({}))).toEqual({ errors: { name: "Enter the bucket's name.", region: "S3 needs the bucket's region." } });
    expect(bucketRequest(draft({ name: "logs" }))).toEqual({ errors: { region: "S3 needs the bucket's region." } });
    expect(bucketRequest(draft({ provider: "gcs" }))).toEqual({ errors: { name: "Enter the bucket's name." } });
  });

  it("sends S3's optional path style and slug only when given", () => {
    expect(bucketRequest(draft({ name: "logs", region: "us-east-1" }))).toEqual({ request: { kind: "bucket", protocol: "s3", settings: { bucket: "logs", region: "us-east-1" } } });
    expect(bucketRequest(draft({ name: "logs", region: "auto", pathStyle: true, slug: "edge-logs" }))).toEqual({
      request: { kind: "bucket", protocol: "s3", settings: { bucket: "logs", region: "auto", path_style: true }, slug: "edge-logs" },
    });
  });

  it("sends GCS the name and slug alone, whatever the S3 fields hold", () => {
    expect(bucketRequest(draft({ provider: "gcs", name: "archive", region: "us-east-1", pathStyle: true }))).toEqual({ request: { kind: "bucket", protocol: "gcs", settings: { bucket: "archive" } } });
    expect(bucketRequest(draft({ provider: "gcs", name: "archive", slug: "photos" }))).toEqual({ request: { kind: "bucket", protocol: "gcs", settings: { bucket: "archive" }, slug: "photos" } });
  });

  it("keeps the name and region exactly as typed", () => {
    expect(bucketRequest(draft({ name: " logs ", region: "us-east-1 " }))).toEqual({ request: { kind: "bucket", protocol: "s3", settings: { bucket: " logs ", region: "us-east-1 " } } });
  });
});

describe("compatibleCommands", () => {
  it("gives the add the slug its second command names, so a Bucket recorded under another slug stops the line", () => {
    const draft = { name: "logs", region: "auto", pathStyle: false, slug: "", contents: "none" as const, inventoryLocation: "s3://listings/run/", anonymous: false };
    expect([compatibleCommands(draft, "none", "posix"), compatibleCommands(draft, "list", "posix"), compatibleCommands(draft, "existing", "posix")]).toEqual([
      "varve storage add s3://logs --s3-region auto --endpoint-url URL",
      "varve storage add s3://logs --s3-region auto --endpoint-url URL --slug logs && varve inventory create logs",
      "varve storage add s3://logs --s3-region auto --endpoint-url URL --slug logs && varve inventory import logs s3://listings/run/",
    ]);
  });
});

describe("filesystemRequest", () => {
  it("sends an absolute path as typed, with the slug and the marker only when given", () => {
    expect(filesystemRequest(draft({ kind: "filesystem", path: "/data/my work/100%" }))).toEqual({ request: { kind: "filesystem", settings: { path: "/data/my work/100%" } } });
    expect(filesystemRequest(draft({ kind: "filesystem", path: "/data/work", slug: "work" }), true)).toEqual({ request: { kind: "filesystem", settings: { path: "/data/work", write_marker: true }, slug: "work" } });
  });

  it("refuses a relative or empty path", () => {
    for (const path of ["", "data/work", "~/work"]) {
      expect(filesystemRequest(draft({ kind: "filesystem", path }))).toEqual({ errors: { path: "Enter the folder's full path, starting with /." } });
    }
  });
});

const bucketID = "bk_00000000000000000001";

type Reply = { status?: number; body: unknown };

/** stubAPI answers the page's reads and records each POST by path. */
function stubAPI(replies: Record<string, Reply>) {
  const posts: { path: string; body: unknown }[] = [];
  stubFetch(vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (init?.method === "POST" && replies[url]) {
      posts.push({ path: url, body: JSON.parse(String(init.body)) });
      return new Response(JSON.stringify(replies[url].body), { status: replies[url].status ?? 200 });
    }
    return new Response(JSON.stringify({ items: [], total: 0, next_cursor: null }), { status: 200 });
  }));
  return posts;
}

function renderPage(component = AddStoragePage, client = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const rootRoute = createRootRoute({ component });
  const router = createRouter({ routeTree: rootRoute, history: createMemoryHistory({ initialEntries: ["/add-storage"] }) });
  render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);
  return router;
}

/** readClient is a cache that has read the record once, as the app has before it shows this page. */
function readClient() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(recordQuery.queryKey, record);
  return client;
}

function bucket(overrides: Record<string, unknown>) {
  return {
    id: bucketID,
    slug: "logs",
    name: "logs",
    provider: "s3",
    region: "us-east-1",
    endpoint_url: null,
    use_path_style: false,
    cloud_account_id: null,
    aws_profile: null,
    live_listing: false,
    locator: "s3://logs",
    created_at: "2026-11-19T10:00:00Z",
    updated_at: "2026-11-19T10:00:00Z",
    ...overrides,
  };
}

const refusal = (code: string, message: string) => ({ error: { code, message, details: {} } });

describe("AddStoragePage", () => {
  it("shows S3's fields, refuses a missing region, and adds the bucket", async () => {
    const posts = stubAPI({ "/api/buckets": { body: { bucket: bucket({}), created: true } } });
    const router = renderPage();

    await userEvent.type(await screen.findByLabelText("Bucket name"), "logs");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    expect(screen.getByText("S3 needs the bucket's region.")).toBeTruthy();
    expect(posts).toEqual([]);

    await userEvent.type(screen.getByLabelText("Region"), "us-east-1");
    expect(screen.queryByLabelText("Endpoint URL (optional)")).toBeNull();
    await userEvent.click(screen.getByLabelText("Use path-style addressing"));
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    await waitFor(() => expect(posts).toEqual([{ path: "/api/buckets", body: { provider: "s3", name: "logs", region: "us-east-1", use_path_style: true } }]));
    await waitFor(() => expect(router.state.location.pathname).toBe("/s/logs"));
  });

  it("hands S3-compatible setup off to the CLI before any browser submission", async () => {
    stubAPI({});
    const requests = vi.spyOn(globalThis, "fetch");
    renderPage();

    await userEvent.click(await screen.findByRole("radio", { name: /S3.*compatible/i }));

    // The sentence says why first, then the command, with a word in capitals for what is missing.
    const note = () => screen.getAllByRole("note").find((item) => item.textContent?.includes("custom endpoint")) as HTMLElement;
    expect(note().querySelector("p")?.textContent).toBe(
      "A custom endpoint is set from the command line, not from the browser, so that a browser session cannot point Varve at another host with your credentials. Run this in a terminal that uses the same Varve record, with the service's endpoint in place of URL.",
    );
    expect(note().querySelector("pre code")?.textContent).toBe("varve storage add s3://BUCKET --s3-region REGION --endpoint-url URL");
    expect(screen.queryByRole("button", { name: "Add" })).toBeNull();

    // What the person types fills the command in, quoted as one word each; the box adds path style.
    await userEvent.type(screen.getByLabelText("Bucket name"), "lab data");
    await userEvent.type(screen.getByLabelText("Region"), "auto");
    await userEvent.click(screen.getByLabelText("Use path-style addressing"));
    await userEvent.type(screen.getByLabelText("Slug (optional)"), "lab");
    await userEvent.click(screen.getByLabelText(/List it now/));
    expect(note().querySelector("pre code")?.textContent).toBe("varve storage add 's3://lab data' --s3-region auto --endpoint-url URL --s3-path-style --slug lab && varve inventory create lab");
    await userEvent.click(screen.getByLabelText(/Use an existing inventory/));
    await userEvent.type(screen.getByLabelText("Inventory location"), "s3://listings/run/");
    expect(note().querySelector("pre code")?.textContent).toBe("varve storage add 's3://lab data' --s3-region auto --endpoint-url URL --s3-path-style --slug lab && varve inventory import lab s3://listings/run/");

    // Copy takes exactly that line; once the region changes, "Copied." no longer stands beside it.
    const writeText = vi.fn(async () => undefined);
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    await userEvent.click(within(note()).getByRole("button", { name: "Copy command" }));
    expect(writeText).toHaveBeenCalledWith("varve storage add 's3://lab data' --s3-region auto --endpoint-url URL --s3-path-style --slug lab && varve inventory import lab s3://listings/run/");
    expect(within(note()).getByText("Copied.")).toBeTruthy();
    await userEvent.type(screen.getByLabelText("Region"), "-2");
    expect(note().querySelector("pre code")?.textContent).toMatch(/--s3-region auto-2 /);
    expect(within(note()).queryByText("Copied.")).toBeNull();

    // Enter in a field sends nothing: this tab has no Add.
    await userEvent.type(screen.getByLabelText("Region"), "{Enter}");
    expect(requests.mock.calls.filter(([, init]) => init?.method === "POST")).toEqual([]);
  });

  it("leaves an AWS profile and a cloud account to the command line, with the typed Bucket in the command", async () => {
    stubAPI({});
    renderPage();

    await userEvent.type(await screen.findByLabelText("Bucket name"), "archive");
    await userEvent.type(screen.getByLabelText("Region"), "eu-west-1");
    await userEvent.click(screen.getByText("Read it with an AWS profile or a cloud account"));
    expect(screen.getByRole("note").querySelector("p")?.textContent).toMatch(/^An AWS profile or a cloud account is chosen from the command line, not from the browser/);
    expect(screen.getByRole("note").querySelector("pre code")?.textContent).toBe("varve storage add s3://archive --s3-region eu-west-1 --s3-profile NAME");

    await userEvent.click(screen.getByLabelText("Google Cloud Storage"));
    await userEvent.click(screen.getByText("Link it to a cloud account"));
    expect(screen.getByRole("note").querySelector("pre code")?.textContent).toBe("varve storage add gs://archive --cloud-account CLOUD_ACCOUNT");
  });

  it("carries the typed slug into both credential commands, and the path style into the AWS one", async () => {
    stubAPI({});
    renderPage();

    await userEvent.type(await screen.findByLabelText("Bucket name"), "archive");
    await userEvent.type(screen.getByLabelText("Region"), "eu-west-1");
    await userEvent.click(screen.getByLabelText("Use path-style addressing"));
    await userEvent.type(screen.getByLabelText("Slug (optional)"), "old logs");
    await userEvent.click(screen.getByText("Read it with an AWS profile or a cloud account"));
    expect(screen.getByRole("note").querySelector("pre code")?.textContent).toBe("varve storage add s3://archive --s3-region eu-west-1 --s3-path-style --s3-profile NAME --slug 'old logs'");

    await userEvent.click(screen.getByLabelText("Google Cloud Storage"));
    await userEvent.click(screen.getByText("Link it to a cloud account"));
    expect(screen.getByRole("note").querySelector("pre code")?.textContent).toBe("varve storage add gs://archive --cloud-account CLOUD_ACCOUNT --slug 'old logs'");
  });

  it("asks GCS for the name alone", async () => {
    const posts = stubAPI({ "/api/buckets": { body: { bucket: bucket({ provider: "gcs", slug: "archive", name: "archive", region: null, use_path_style: null }), created: true } } });
    renderPage();

    await userEvent.click(await screen.findByLabelText("Google Cloud Storage"));

    expect(screen.queryByLabelText("Region")).toBeNull();
    expect(screen.queryByLabelText("Endpoint URL (optional)")).toBeNull();

    await userEvent.type(screen.getByLabelText("Bucket name"), "archive");
    await userEvent.type(screen.getByLabelText("Slug (optional)"), "photos");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    await waitFor(() => expect(posts).toEqual([{ path: "/api/buckets", body: { provider: "gcs", name: "archive", slug: "photos" } }]));
  });

  it("opens the existing bucket the server returns", async () => {
    stubAPI({ "/api/buckets": { body: { bucket: bucket({ slug: "old-logs" }), created: false } } });
    const router = renderPage();

    await userEvent.type(await screen.findByLabelText("Bucket name"), "logs");
    await userEvent.type(screen.getByLabelText("Region"), "us-east-1");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    await waitFor(() => expect(router.state.location.pathname).toBe("/s/old-logs"));
  });

  it("stays on the form with the server's refusal", async () => {
    stubAPI({ "/api/buckets": { status: 409, body: refusal("SLUG_REQUIRED", "a slug is required") } });
    const router = renderPage();

    await userEvent.type(await screen.findByLabelText("Bucket name"), "new");
    await userEvent.type(screen.getByLabelText("Region"), "us-east-1");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    expect((await screen.findByRole("alert")).textContent).toContain("Enter a slug");
    expect(router.state.location.pathname).toBe("/add-storage");
  });

  it("adds / with no slug and opens it", async () => {
    const adds: unknown[] = [];
    const root = { ...work, slug: null, settings: { ...work.settings, path: "/" } };
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/v1/storage" && init?.method === "POST") {
        adds.push(JSON.parse(String(init.body)));
        return Response.json({ storage: root, created: true, registration_result: null, marker: null });
      }
      return Response.json({ items: [], total: 0, next_cursor: null });
    }));
    const router = renderPage();

    await userEvent.click(await screen.findByLabelText("Filesystem"));
    await userEvent.type(screen.getByLabelText("Folder path"), "/");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    await waitFor(() => expect(router.state.location.pathname).toBe(`/s/${work.id}`));
    expect(adds).toEqual([{ kind: "filesystem", settings: { path: "/" } }]);
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("names the command that moves a Filesystem recorded at another path to this disk, which the server's sentence does not", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (String(input) === "/api/v1/storage" && init?.method === "POST") {
        const details = { reason: "recorded_elsewhere", marker_path: "/mnt/my disk/.varveio-fs", marker_id: work.id, found_path: "/mnt/my disk", storage_id: work.id, slug: "work", machine_id: devbox.id, recorded_path: "/mnt/work" };
        const error = { code: "MARKER_CONFLICT", message: "the marker /mnt/my disk/.varveio-fs names the Filesystem work, which is recorded at /mnt/work", details, request_id: null };
        return Response.json({ error }, { status: 409 });
      }
      return Response.json({ items: [], total: 0, next_cursor: null });
    }));
    renderPage();

    await userEvent.click(await screen.findByLabelText("Filesystem"));
    await userEvent.type(screen.getByLabelText("Folder path"), "/mnt/my disk/lab");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    expect((await screen.findByRole("alert")).textContent).toBe("the marker /mnt/my disk/.varveio-fs names the Filesystem work, which is recorded at /mnt/work");
    expect(screen.getByText("If this is that disk, move it: varve storage edit work --path '/mnt/my disk'")).toBeTruthy();
  });

  it("sends the person to name the machine, not to give a slug, when the machine needs a name", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/v1/storage" && init?.method === "POST") {
        const error = { code: "SLUG_REQUIRED", message: "a slug is required", details: { resource: "machine", candidate: "c0ffee_01", reason: "invalid" }, request_id: null };
        return Response.json({ error }, { status: 400 });
      }
      return Response.json({ items: [], total: 0, next_cursor: null });
    }));
    const router = renderPage();

    await userEvent.click(await screen.findByLabelText("Filesystem"));
    await userEvent.type(screen.getByLabelText("Folder path"), "/mnt/work");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toBe("This machine has no name yet, and Varve cannot make one from its host name. Name it in Settings or in setup, then add the folder again.");
    expect(within(alert).getByRole("link", { name: "Settings" }).getAttribute("href")).toBe("/settings");
    expect(within(alert).getByRole("link", { name: "setup" }).getAttribute("href")).toBe("/setup");
    expect(within(alert).queryByRole("button")).toBeNull();
    expect(router.state.location.pathname).toBe("/add-storage");
  });

  it("marks the storage's path reads stale when a folder is added, so Record shows the registered folder", async () => {
    stubFetch(vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/filesystems" && init?.method === "POST") return Response.json({ filesystem: { id: work.id, slug: "work", locator: "file:///mnt/work" }, created: false });
      return Response.json({ items: [], total: 0, next_cursor: null });
    }));
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryData(pathKeys.pathsForStorage(work.id), { items: [] });
    const recordPage = [...recordKeys.all, "page", {}];
    client.setQueryData(recordPage, { items: [] });
    const router = renderPage(AddStoragePage, client);

    await userEvent.click(await screen.findByLabelText("Filesystem"));
    await userEvent.type(screen.getByLabelText("Folder path"), "/mnt/work/atlas");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/s/work"));
    expect(client.getQueryState(pathKeys.pathsForStorage(work.id))?.isInvalidated).toBe(true);
    expect(client.getQueryState(recordPage)?.isInvalidated).toBe(true);
  });

  it("opens the folder it registered inside a disk, and says it does so", async () => {
    const folder = { storage_id: work.id, path: "atlas", registered_at: work.created_at, updated_at: work.created_at, description: null, tags: {}, attributes: {}, observation: null };
    // The old routes had no folder inside a disk, so this answers the v1 routes themselves.
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input).split("?", 1)[0];
      if (url === "/api/v1/storage" && init?.method === "POST") return Response.json({ storage: work, created: false, registration_result: { registration: folder, created: true, changed: true, refresh: { outcome: "succeeded" } }, marker: null });
      if (url === "/api/v1/storage") return Response.json({ items: [work], total: 1, next_cursor: null });
      if (url === "/api/v1/machines") return Response.json({ items: [devbox], total: 1, next_cursor: null });
      return Response.json({ items: [], total: 0, next_cursor: null });
    }));
    const router = renderPage();

    expect(await screen.findByText("Adding a Bucket writes the record. An optional GCS location lookup also reads Bucket metadata. Adding a Filesystem reads the mount table and the marker at the mount top, and takes a first observation of the folder.")).toBeTruthy();
    await userEvent.click(await screen.findByLabelText("Filesystem"));
    expect(screen.getByText("A folder on the server’s machine. A Filesystem starts at the top of a mount. Varve registers a folder inside it as a path and takes its first observation.")).toBeTruthy();
    await userEvent.type(screen.getByLabelText("Folder path"), "/mnt/work/atlas");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    await waitFor(() => expect(router.state.location.pathname).toBe("/s/work/atlas"));
  });

  it("says once, for the page, that the server cannot be reached, keeps the form, and sends Add again when asked", async () => {
    const offline = vi.fn(async (_input: RequestInfo | URL, _init?: RequestInit): Promise<Response> => { throw new TypeError("Failed to fetch"); });
    vi.stubGlobal("fetch", offline);
    renderPage(AddStoragePage, readClient());
    // Another part of the app found the server unreachable before this page sent anything.
    await act(async () => { await expect(get(route`/record`)).rejects.toMatchObject({ code: "UNAVAILABLE" }); });
    expect(await screen.findByText(/The Varve API could not be reached/)).toBeTruthy();

    // The server answers again: the page's error goes.
    vi.stubGlobal("fetch", vi.fn(async () => Response.json(record)));
    await act(async () => { await get(route`/record`); });
    expect(screen.queryByText(/The Varve API could not be reached/)).toBeNull();

    // Add, sent while the server cannot be reached, says so once, for the page, and keeps what was typed.
    vi.stubGlobal("fetch", offline);
    await userEvent.type(screen.getByLabelText("Bucket name"), "logs");
    await userEvent.type(screen.getByLabelText("Region"), "us-east-1");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    await waitFor(() => expect(offline.mock.calls.some(([, init]) => init?.method === "POST")).toBe(true));
    expect(await screen.findByText(/The Varve API could not be reached/)).toBeTruthy();
    expect(await screen.findByRole("button", { name: "Add" })).toBeTruthy();
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect((screen.getByLabelText("Bucket name") as HTMLInputElement).value).toBe("logs");

    // A later request that reaches the server takes the page's error away, though Add failed;
    // the connection state is the module's own, so later tests start connected too.
    vi.stubGlobal("fetch", vi.fn(async () => Response.json(record)));
    await act(async () => { await get(route`/record`); });
    await waitFor(() => expect(screen.queryByText(/The Varve API could not be reached/)).toBeNull());
    expect(screen.queryAllByRole("alert")).toHaveLength(0);
    expect((screen.getByLabelText("Bucket name") as HTMLInputElement).value).toBe("logs");
  });

  it("takes the browser's bridge answering 502 UNAVAILABLE for Add as the server not reached, said once for the page", async () => {
    // The bridge's own answer when Varve does not answer it (ui/proxy-policy.mjs).
    const bridge = { error: { code: "UNAVAILABLE", message: "Varve API is unavailable", details: {}, request_id: null } };
    const posts: string[] = [];
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (init?.method === "POST") posts.push(String(input));
      return new Response(JSON.stringify(bridge), { status: 502, headers: { "content-type": "application/json" } });
    }));
    renderPage(AddStoragePage, readClient());

    await userEvent.type(await screen.findByLabelText("Bucket name"), "logs");
    await userEvent.type(screen.getByLabelText("Region"), "us-east-1");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(await screen.findByText(/The Varve API could not be reached/)).toBeTruthy();
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect(screen.queryByText(/Varve API is unavailable/)).toBeNull();
    expect(await screen.findByRole("button", { name: "Add" })).toBeTruthy();
    expect((screen.getByLabelText("Bucket name") as HTMLInputElement).value).toBe("logs");
  });

  it("adds a Filesystem by a path on the machine running varve", async () => {
    const posts = stubAPI({ "/api/filesystems": { body: { filesystem: { id: "fs_00000000000000000001", slug: "work" }, created: true } } });
    const router = renderPage();

    await userEvent.click(await screen.findByLabelText("Filesystem"));
    expect(screen.getByText("A folder on the server’s machine. A Filesystem starts at the top of a mount. Varve registers a folder inside it as a path and takes its first observation.")).toBeTruthy();
    // A Filesystem's contents are offered as a Bucket's are; nothing is listed unless chosen.
    expect((screen.getByLabelText(/Nothing yet/) as HTMLInputElement).checked).toBe(true);

    await userEvent.type(screen.getByLabelText("Folder path"), "data/work");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(screen.getByText("Enter the folder's full path, starting with /.")).toBeTruthy();
    expect(posts).toEqual([]);

    await userEvent.clear(screen.getByLabelText("Folder path"));
    await userEvent.type(screen.getByLabelText("Folder path"), "/data/work");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    await waitFor(() => expect(posts).toEqual([{ path: "/api/filesystems", body: { locator: "file:///data/work" } }]));
    await waitFor(() => expect(router.state.location.pathname).toBe("/s/work"));
  });

  it("places the first Filesystem on this machine, though the record had no machine until it was added", async () => {
    const filesystemID = "fs_00000000000000000001";
    const storage = { ...work, id: filesystemID, settings: { ...work.settings, path: "/data/work" } };
    let added = false;
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input).split("?", 1)[0];
      if (url === "/api/v1/storage" && init?.method === "POST") {
        added = true;
        return Response.json({ storage, created: true, registration_result: null, marker: null });
      }
      if (url === "/api/v1/storage") return Response.json(page(added ? [storage] : []));
      if (url === "/api/v1/machines") return Response.json(page(added ? [devbox] : []));
      if (url === "/api/v1/record") return Response.json({ ...record, own_machine: added ? devbox : null });
      throw new Error(`unexpected request ${url}`);
    }));
    renderPage(() => <><AddStoragePage /><StorageGroups /></>);

    await userEvent.click(await screen.findByLabelText("Filesystem"));
    await userEvent.type(screen.getByLabelText("Folder path"), "/data/work");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    expect(within(await screen.findByRole("list", { name: "devbox (this machine)" })).getByText(filesystemID)).toBeTruthy();
    expect(screen.queryByRole("list", { name: "devbox" })).toBeNull();
  });

  it("lists a new Filesystem at once, and never offers to leave out credentials", async () => {
    const filesystemID = "fs_00000000000000000001";
    const posts = stubAPI({
      "/api/filesystems": { body: { filesystem: { id: filesystemID, slug: "work" }, created: true } },
      [`/api/storage/id/${filesystemID}/inventories`]: { body: { inventory: { id: "inv_1" }, created: true } },
    });
    const router = renderPage();

    // The box is ticked for a bucket first: a Filesystem's listing must not carry it over.
    await userEvent.click(await screen.findByLabelText(/List it now/));
    await userEvent.click(screen.getByLabelText(/List without credentials/));
    await userEvent.click(screen.getByLabelText("Filesystem"));
    expect((screen.getByLabelText(/List it now/) as HTMLInputElement).checked).toBe(true);
    expect(screen.queryByLabelText(/List without credentials/)).toBeNull();
    expect(screen.getByLabelText(/Use an existing inventory/)).toBeTruthy();

    await userEvent.type(screen.getByLabelText("Folder path"), "/data/work");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    await waitFor(() => expect(posts).toEqual([
      { path: "/api/filesystems", body: { locator: "file:///data/work" } },
      { path: `/api/storage/id/${filesystemID}/inventories`, body: {} },
    ]));
    await waitFor(() => expect(router.state.location.pathname).toBe("/s/work"));
  });

  it("lists a new bucket at once, without credentials when asked", async () => {
    const posts = stubAPI({
      "/api/buckets": { body: { bucket: bucket({}), created: true } },
      [`/api/storage/id/${bucketID}/inventories`]: { body: { inventory: { id: "inv_1" }, created: true } },
    });
    const router = renderPage();

    await userEvent.type(await screen.findByLabelText("Bucket name"), "logs");
    await userEvent.type(screen.getByLabelText("Region"), "us-east-1");
    await userEvent.click(screen.getByLabelText(/List it now/));
    await userEvent.click(screen.getByLabelText("List without credentials (public bucket)"));
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    await waitFor(() => expect(posts.map((post) => post.path)).toEqual(["/api/buckets", `/api/storage/id/${bucketID}/inventories`]));
    expect(posts[1].body).toEqual({ anonymous: true });
    await waitFor(() => expect(router.state.location.pathname).toBe("/s/logs"));
  });

  it("imports an existing inventory, and says the bucket was added when the import is refused", async () => {
    const posts = stubAPI({
      "/api/buckets": { body: { bucket: bucket({}), created: true } },
      [`/api/storage/id/${bucketID}/inventories/commit`]: { status: 400, body: refusal("INVALID_REQUEST", "Swath inventory is invalid") },
    });
    const router = renderPage();

    await userEvent.type(await screen.findByLabelText("Bucket name"), "logs");
    await userEvent.type(screen.getByLabelText("Region"), "us-east-1");
    await userEvent.click(screen.getByLabelText(/Use an existing inventory/));
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(screen.getByText("Enter where the inventory is.")).toBeTruthy();
    expect(posts).toEqual([]);

    await userEvent.type(screen.getByLabelText("Inventory location"), "s3://listings/run/");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    await waitFor(() => expect(posts.map((post) => post.path)).toEqual(["/api/buckets", `/api/storage/id/${bucketID}/inventories/commit`]));
    expect(posts[1].body).toEqual({ location: "s3://listings/run/" });
    expect(await screen.findByText(/logs was added, but the inventory was not imported/)).toBeTruthy();
    expect(screen.getByRole("link", { name: "Open logs" }).getAttribute("href")).toBe("/s/logs");
    expect(router.state.location.pathname).toBe("/add-storage");
  });

  it("cannot be edited while an add is running", async () => {
    let release: (response: Response) => void = () => undefined;
    const pending = new Promise<Response>((resolve) => { release = resolve; });
    stubFetch(vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (init?.method === "POST") return pending;
      return new Response(JSON.stringify({ items: [], total: 0, next_cursor: null }), { status: 200 });
    }));
    renderPage();

    await userEvent.type(await screen.findByLabelText("Bucket name"), "logs");
    await userEvent.type(screen.getByLabelText("Region"), "us-east-1");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    await waitFor(() => expect((screen.getByLabelText("Bucket name") as HTMLInputElement).matches(":disabled")).toBe(true));
    expect((screen.getByRole("button", { name: "Adding…" }) as HTMLButtonElement).disabled).toBe(true);
    release(new Response(JSON.stringify(refusal("UNAVAILABLE", "the record is busy")), { status: 503 }));
    await waitFor(() => expect((screen.getByLabelText("Bucket name") as HTMLInputElement).matches(":disabled")).toBe(false));
  });

  it("links to this machine's filesystems where the server lists its mounts", async () => {
    stubAPI({});
    renderPage();

    expect((await screen.findByRole("link", { name: "Find this machine's filesystems" })).getAttribute("href")).toBe("/setup");
  });
});

/** mount is a v1 mounts entry at `path`, otherwise devbox's root disk. */
const mount = (path: string, overrides: Partial<Mount> = {}): Mount => ({ ...devboxMounts.mounts[0], path, ...overrides });

describe("typedPathMarker", () => {
  const proposal = [
    mount("/media/usb", { marker_recommended: true }),
    mount("/data", { marker_recommended: false }),
    mount("/mnt/nas", { kind: "network", marker_recommended: true }),
    mount("/tmp", { kind: "memory", marker_recommended: null }),
  ];

  it("follows the proposal's entry at exactly the typed path, and starts any other path unticked", () => {
    expect(typedPathMarker("/media/usb", proposal)).toEqual({ offered: true, ticked: true, share: false });
    expect(typedPathMarker("/media/usb/", proposal)).toEqual({ offered: true, ticked: true, share: false });
    expect(typedPathMarker("/data", proposal)).toEqual({ offered: true, ticked: false, share: false });
    expect(typedPathMarker("/mnt/nas", proposal)).toEqual({ offered: true, ticked: true, share: true });
    expect(typedPathMarker("/tmp", proposal)).toEqual({ offered: false });
    expect(typedPathMarker("/media/usb/photos", proposal)).toEqual({ offered: true, ticked: false, share: false });
    expect(typedPathMarker("/media/usb", undefined)).toEqual({ offered: true, ticked: false, share: false });
  });
});

describe("AddStoragePage's marker", () => {
  const filesystemID = "fs_00000000000000000001";
  const label = "Write .varveio-fs so this volume is recognized elsewhere";

  /** stubMarker answers the proposal and a Filesystem add, `usb`, whose marker is `marker`, recording each add's body. */
  function stubMarker(marker: Omit<MarkerOutcome, "path">) {
    const adds: unknown[] = [];
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/v1/machines/-/mounts?all=true") {
        return Response.json({ machine_id: null, mounts: [mount("/media/usb", { marker_recommended: true }), mount("/tmp", { kind: "memory", marker_recommended: null })] });
      }
      if (url === "/api/v1/storage" && init?.method === "POST") {
        adds.push(JSON.parse(String(init.body)));
        const storage = { ...work, id: filesystemID, slug: "usb", settings: { ...work.settings, path: "/media/usb" } };
        return Response.json({ storage, created: true, registration_result: null, marker: { path: "/media/usb/.varveio-fs", ...marker } });
      }
      return Response.json({ items: [], total: 0, next_cursor: null });
    }));
    return adds;
  }

  const written = { outcome: "written", error: null } as const;

  /**
   * Opened is Add storage, then the page it opens: the marker notice of the Filesystem the
   * address names, `usb` by its ID, kept mounted across addresses as a page is.
   */
  function Opened() {
    const pathname = useRouterState({ select: (state) => state.location.pathname });
    if (pathname === "/add-storage") return <AddStoragePage />;

    const address = pathname.split("/")[2];
    return <><MarkerNotice id={address === "usb" ? filesystemID : address} /><p>{pathname}</p></>;
  }

  it("is offered for a Filesystem, never for a Bucket, and says a new filesystem starts at the top of a mount", async () => {
    stubMarker(written);
    renderPage();

    await screen.findByLabelText("Bucket name");
    expect(screen.queryByRole("checkbox", { name: label })).toBeNull();
    await userEvent.click(screen.getByLabelText("Filesystem"));
    expect(screen.getByRole("checkbox", { name: label })).toBeTruthy();
    expect(screen.getByText("A folder on the server’s machine. A Filesystem starts at the top of a mount. Varve registers a folder inside it as a path and takes its first observation.")).toBeTruthy();
  });

  it("starts again from the proposal whenever the path changes, and hides the box where the entry takes none", async () => {
    const adds = stubMarker(written);
    renderPage();

    await userEvent.click(await screen.findByLabelText("Filesystem"));
    const path = screen.getByLabelText("Folder path");
    await userEvent.type(path, "/media/usb");
    const box = () => screen.queryByRole("checkbox", { name: label }) as HTMLInputElement | null;
    await waitFor(() => expect(box()?.checked).toBe(true));
    await userEvent.click(box()!);
    expect(box()?.checked).toBe(false);

    // A choice belongs to the path it was made for; another path starts from its own default.
    await userEvent.type(path, "2");
    expect(box()?.checked).toBe(false);
    await userEvent.click(box()!);
    expect(box()?.checked).toBe(true);
    await userEvent.type(path, "{Backspace}3");
    expect(box()?.checked).toBe(false);

    // Changing away and back does not bring an earlier choice back.
    await userEvent.clear(path);
    await userEvent.type(path, "/data");
    await userEvent.click(box()!);
    expect(box()?.checked).toBe(true);
    await userEvent.type(path, "2{Backspace}");
    expect(box()?.checked).toBe(false);

    await userEvent.clear(path);
    await userEvent.type(path, "/tmp");
    expect(box()).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    await waitFor(() => expect(adds).toEqual([{ kind: "filesystem", settings: { path: "/tmp" } }]));
  });

  it("sends write_marker for a ticked box, opens the Filesystem whatever became of the marker, and says so there once", async () => {
    const error = { code: "MARKER_CONFLICT", message: "marker not writable", details: { reason: "not_writable" }, request_id: null } as const;
    const adds = stubMarker({ outcome: "failed", error });
    const router = renderPage(Opened);

    await userEvent.click(await screen.findByLabelText("Filesystem"));
    await userEvent.type(screen.getByLabelText("Folder path"), "/media/usb");
    await waitFor(() => expect((screen.getByRole("checkbox", { name: label }) as HTMLInputElement).checked).toBe(true));
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    expect((await screen.findByRole("status")).textContent).toBe("Marker not written: the mount is read-only, or Varve may not write there");
    expect(adds).toEqual([{ kind: "filesystem", settings: { path: "/media/usb", write_marker: true } }]);
    expect(router.state.location.pathname).toBe("/s/usb");

    // Another Filesystem's page does not take it, and its own page shows it only once.
    const other = "fs_00000000000000000002";
    await router.navigate({ href: `/s/${other}` });
    await screen.findByText(`/s/${other}`);
    expect(screen.queryByText(/Marker not written/)).toBeNull();
    await router.navigate({ href: "/s/usb" });
    await screen.findByText("/s/usb");
    expect(screen.queryByText(/Marker not written/)).toBeNull();
  });
});
