import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Inventory } from "../api/v1/inventories";
import { setClientsRead } from "../api/clientsRead";
import type { ReportFormat, ReportFormatOption } from "../api/v1/reportFormats";
import type { Storage } from "../api/v1/storage";
import type { StorageResource } from "../explorer/StorageExplorer";
import { parseRecordSearch } from "../navigation";
import { AddStoragePage } from "../storage/AddStorage";
import { toStorageResource } from "../storage/resources";
import { answerRecord, archive, protocols, record, reportFormats, work } from "../test/v1";
import { archiveFailed, archivePending } from "../test/v1-inventories";
import { InventoryPanel } from "./InventoryPanel";
import type { StorageKind } from "./model";

afterEach(() => {
  cleanup();
  setClientsRead(false);
  window.sessionStorage.clear();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const serverS3: Storage = { ...archive, reader: "server", inventory_id: null };
const serverGCS: Storage = { ...serverS3, id: "bk_0000000000000000000g", slug: "lake", uri: "gs://example-lake", protocol: "gcs", options: {} };
const hdfsFS: Storage = { ...work, id: "fs_0000000000000000000g", slug: "analytics", uri: "hdfs://analytics-ns", filesystem: null, protocol: "hdfs", reader: "client", inventory_id: null };
const externalFS: Storage = { ...work, id: "fs_00000000000000000000", slug: "dwd", uri: "https://opendata.dwd.de/", filesystem: null, protocol: "external", reader: null, inventory_id: null };

const opt = (overrides: Partial<ReportFormatOption>): ReportFormatOption => ({
  name: "opt",
  flag: "opt",
  type: "string",
  label: "Option",
  help: "Option help",
  class: "plain",
  required: false,
  destination: false,
  costs: false,
  writes_staging: false,
  server_settable: true,
  derived_from_storage: false,
  ...overrides,
});

const syntheticFormat: ReportFormat = {
  name: "acme-snapshot",
  label: "Acme Cloud Snapshot",
  summary: "an Acme Cloud snapshot manifest",
  target_protocol: "s3",
  schema: "swath/s3-objects/v1",
  location: {
    schemes: ["acme"],
    accepts_local_path: true,
    local_only: false,
    label: "Snapshot manifest",
    placeholder: "acme://corp/latest.json",
    help: "An acme:// snapshot address or a local file",
  },
  options: [
    opt({ name: "tenant_id", flag: "tenant-id", label: "Tenant ID", help: "Acme tenant identifier", required: true }),
    opt({ name: "tier", type: "enum", values: ["hot", "cold"], default: "hot", label: "Storage tier", help: "Which tier to include" }),
    opt({ name: "include_archived", flag: "include-archived", type: "bool", label: "Include archived", help: "Include archived entries" }),
    opt({ name: "acme_token_file", flag: "acme-token-file", label: "Token file", help: "Local path to an Acme token", class: "local", server_settable: false }),
  ],
  tool: { name: null, requirement: "none", note: null },
  server_supported: true,
  server_available: true,
};

type Answer = { status?: number; body: unknown };

function renderAddStorage({
  answers = {},
  formats = reportFormats,
  formatsReplies,
  reader = "server",
}: {
  answers?: Record<string, Answer[]>;
  formats?: ReportFormat[];
  formatsReplies?: Answer[];
  reader?: "server" | "client";
} = {}) {
  const posts: { path: string; body: unknown }[] = [];
  const queue = formatsReplies ? [...formatsReplies] : undefined;
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = String(input).replace("/api/v1", "");
    if (init?.method === "POST") {
      posts.push({ path, body: JSON.parse(String(init.body)) });
      const { status = 200, body } = answers[path]?.shift() ?? { status: 500, body: {} };
      return Response.json(body, { status });
    }
    if (path === "/protocols") return Response.json({ items: protocols });
    if (path === "/report-formats") {
      if (queue && queue.length > 0) {
        const next = queue.shift()!;
        return Response.json(next.body, { status: next.status ?? 200 });
      }
      return Response.json({ items: formats });
    }
    if (path === "/record") return Response.json({ ...record, server: { ...record.server, default_bucket_reader: reader } });
    return Response.json({ items: [], total: 0, next_cursor: null });
  }));
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const router = createRouter({
    routeTree: createRootRoute({ component: AddStoragePage }),
    history: createMemoryHistory({ initialEntries: ["/add-storage"] }),
  });
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return { posts, router };
}

async function renderInventoryPanel({
  formats = reportFormats,
  formatsReplies,
  kind = "bucket",
  inventory,
  postHandler,
  resource,
  storage,
}: {
  formats?: ReportFormat[];
  formatsReplies?: Answer[];
  kind?: StorageKind;
  /** The inventory every read of one inventory answers, archivePending unless given. */
  inventory?: Inventory;
  postHandler?: (path: string, body: unknown) => Promise<Response> | Response;
  resource: StorageResource;
  storage: Storage;
}) {
  const posts: { path: string; body: unknown }[] = [];
  const queue = formatsReplies ? [...formatsReplies] : undefined;
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const path = url.split("?", 1)[0];
    if (init?.method === "POST") {
      const body = init.body ? JSON.parse(String(init.body)) : undefined;
      posts.push({ path, body });
      if (postHandler) return postHandler(path, body);
      return Response.json({ inventory: { ...archivePending, storage_id: storage.id }, created: true }, { status: 201 });
    }
    if (path === `/api/v1/storage/${storage.id}`) return Response.json(storage);
    if (path === "/api/v1/inventories") return Response.json({ items: [], total: 0, next_cursor: null });
    if (path.startsWith("/api/v1/inventories/")) return Response.json(inventory ?? { ...archivePending, storage_id: storage.id });
    if (path === "/api/v1/report-formats") {
      if (queue && queue.length > 0) {
        const next = queue.shift()!;
        return Response.json(next.body, { status: next.status ?? 200 });
      }
      return Response.json({ items: formats });
    }
    throw new Error(`unexpected ${init?.method ?? "GET"} ${url}`);
  }));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  answerRecord(client);
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const rootRoute = createRootRoute({
    validateSearch: parseRecordSearch,
    component: () => <InventoryPanel base="/" browseHref={`/s/${storage.slug ?? storage.id}`} kind={kind} resource={resource} search={rootRoute.useSearch()} />,
  });
  const router = createRouter({ routeTree: rootRoute, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);
  await screen.findByRole("heading", { name: "Inventory" });
  await waitFor(() => expect(screen.queryByRole("status", { name: "Loading inventories" })).toBeNull());
  return { posts, router };
}

describe("Add Storage report import", () => {
  it("submits POST /storage/{id}/inventories with { report } for server-eligible S3 Inventory", async () => {
    const { posts, router } = renderAddStorage({
      answers: {
        "/storage": [{ body: { storage: serverS3, created: true, marker: null, registration_result: null } }],
        [`/storage/${serverS3.id}/inventories`]: [{ status: 201, body: { inventory: archivePending, created: true } }],
      },
    });

    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await userEvent.type(screen.getByLabelText("Region"), "us-east-1");
    await userEvent.click(await screen.findByLabelText(/Import a report/));

    const group = screen.getByRole("radiogroup", { name: "Report format" });
    expect(within(group).getByRole("radio", { name: "Amazon S3 Inventory" })).toBeTruthy();
    expect(within(group).getByRole("radio", { name: "Amazon S3 Metadata" })).toBeTruthy();
    expect(within(group).queryByRole("radio", { name: /GCS|HDFS|External/ })).toBeNull();

    // Client-side validation catches missing, wrong-scheme, and query-bearing locations before POST.
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(screen.getByText("Manifest or directory is required.")).toBeTruthy();
    await userEvent.type(screen.getByLabelText("Manifest or directory"), "s3://inv/manifest.json?sig=1");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(screen.getByText(/must start with s3:\/\//)).toBeTruthy();
    expect(posts).toEqual([]);

    await userEvent.clear(screen.getByLabelText("Manifest or directory"));
    await userEvent.type(screen.getByLabelText("Manifest or directory"), "s3://example-inv/2026/manifest.json");
    await userEvent.click(screen.getByText("Report options"));
    await userEvent.click(screen.getByLabelText("Anonymous access"));
    await userEvent.type(screen.getByLabelText("S3 region"), "eu-west-1");
    await userEvent.selectOptions(screen.getByLabelText("Sort mode"), "stream");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    await waitFor(() => expect(posts).toEqual([
      { path: "/storage", body: { uri: "s3://logs", options: { region: "us-east-1" } } },
      {
        path: `/storage/${serverS3.id}/inventories`,
        body: {
          report: {
            format: "s3-inventory",
            location: "s3://example-inv/2026/manifest.json",
            options: { anonymous: true, mode: "stream", s3_region: "eu-west-1" },
          },
        },
      },
    ]));
    await waitFor(() => expect(router.state.location.pathname).toBe("/s/archive"));
  });

  it("defers CLI commands pre-add in browser mode instead of guessing a slug, and redirects to the returned storage's Inventories view", async () => {
    const existing = { ...serverS3, slug: "old-logs" };
    const { posts, router } = renderAddStorage({
      answers: {
        "/storage": [{ body: { storage: existing, created: false, marker: null, registration_result: null } }],
      },
    });

    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await userEvent.type(screen.getByLabelText("Region"), "us-east-1");
    await userEvent.click(await screen.findByLabelText(/Import a report/));
    await userEvent.click(screen.getByRole("radio", { name: "Amazon S3 Metadata" }));

    // Explains missing DuckDB + local conversion and does NOT emit a speculative `varve inventory import logs ...`.
    const status = screen.getByRole("status");
    expect(status.textContent).toContain("duckdb is not available on the server");
    expect(status.textContent).toContain("Add the bucket first");
    expect(status.textContent).toContain("convert locally and upload to the server");
    expect(screen.queryByText(/varve inventory import/)).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    await waitFor(() => expect(posts).toEqual([{ path: "/storage", body: { uri: "s3://logs", options: { region: "us-east-1" } } }]));
    await waitFor(() => expect(router.state.location.pathname).toBe("/inventories/old-logs"));
  });

  it("keeps location and option inputs editable when a local path or client-only option triggers deferred CLI mode in Add Storage", async () => {
    const { posts, router } = renderAddStorage({
      answers: {
        "/storage": [{ body: { storage: serverS3, created: true, marker: null, registration_result: null } }],
        [`/storage/${serverS3.id}/inventories`]: [{ status: 201, body: { inventory: archivePending, created: true } }],
      },
    });

    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await userEvent.type(screen.getByLabelText("Region"), "us-east-1");
    await userEvent.click(await screen.findByLabelText(/Import a report/));

    // Typing a local path shows the deferred CLI explanation without hiding the location input.
    const location = screen.getByLabelText("Manifest or directory");
    await userEvent.type(location, "./manifest.json");
    expect(screen.getByRole("status").textContent).toContain("The server cannot read a local path");
    expect(screen.getByLabelText("Manifest or directory")).toBeTruthy();

    // Clearing and entering a remote s3:// URI returns cleanly to server mode.
    await userEvent.clear(location);
    await userEvent.type(location, "s3://example-inv/2026/manifest.json");
    expect(screen.queryByRole("status")).toBeNull();

    // Entering a client-only option shows the deferred CLI explanation without hiding the option input.
    const contents = screen.getByRole("group", { name: "Its contents" });
    await userEvent.click(within(contents).getByText("Command-line options"));
    const profile = within(contents).getByLabelText("AWS profile");
    await userEvent.type(profile, "prod");
    expect(screen.getByRole("status").textContent).toContain("A browser session cannot send");
    expect(within(contents).getByLabelText("AWS profile")).toBeTruthy();

    // Clearing the client-only option returns to server mode and submits the report conversion.
    await userEvent.clear(profile);
    expect(screen.queryByRole("status")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    await waitFor(() => expect(posts).toEqual([
      { path: "/storage", body: { uri: "s3://logs", options: { region: "us-east-1" } } },
      {
        path: `/storage/${serverS3.id}/inventories`,
        body: { report: { format: "s3-inventory", location: "s3://example-inv/2026/manifest.json" } },
      },
    ]));
    await waitFor(() => expect(router.state.location.pathname).toBe("/s/archive"));
  });

  it("resets report draft and forceCli on same-protocol preset and alias changes, and emits combined CLI command in cliSetup", async () => {
    renderAddStorage();

    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await userEvent.click(await screen.findByLabelText(/Import a report/));
    await userEvent.type(screen.getByLabelText("Manifest or directory"), "s3://inv/manifest.json");
    await userEvent.click(screen.getByRole("button", { name: "Show command line instead" }));
    expect(screen.getByRole("status").textContent).toContain("Add the bucket first");

    // Switching to an S3 preset resets the report draft and forceCli, and emits combined CLI command.
    await userEvent.click(screen.getByRole("radio", { name: "Cloudflare R2" }));
    expect((screen.getByLabelText("Manifest or directory") as HTMLInputElement).value).toBe("");
    await userEvent.type(screen.getByLabelText("Manifest or directory"), "s3://inv/r2-manifest.json");
    expect(screen.getAllByRole("note").map((n) => n.querySelector("pre code")?.textContent)).toContain(
      "varve storage add s3://logs --endpoint-url https://ACCOUNT_ID.r2.cloudflarestorage.com --s3-region auto --slug logs && varve inventory import logs s3://inv/r2-manifest.json --format s3-inventory",
    );

    // Switching between two S3 presets resets the report draft again.
    await userEvent.click(screen.getByRole("radio", { name: "Backblaze B2" }));
    expect((screen.getByLabelText("Manifest or directory") as HTMLInputElement).value).toBe("");

    // Switching from an S3 alias (`t3://`) back to canonical `s3://` resets the report draft too.
    await userEvent.clear(screen.getByRole("textbox", { name: "Bucket" }));
    await userEvent.click(screen.getByRole("textbox", { name: "Bucket" }));
    await userEvent.paste("t3://alias-logs");
    await userEvent.type(screen.getByLabelText("Manifest or directory"), "s3://inv/alias.json");
    await userEvent.clear(screen.getByRole("textbox", { name: "Bucket" }));
    await userEvent.click(screen.getByRole("textbox", { name: "Bucket" }));
    await userEvent.paste("s3://plain-logs");
    expect((screen.getByLabelText("Manifest or directory") as HTMLInputElement).value).toBe("");
  });

  it("handles 409 INVENTORY_IN_PROGRESS and 503 tool_unavailable bound to the returned storage slug", async () => {
    const returned = { ...serverS3, slug: "recorded-archive" };
    renderAddStorage({
      answers: {
        "/storage": [{ body: { storage: returned, created: false, marker: null, registration_result: null } }],
        [`/storage/${returned.id}/inventories`]: [{
          status: 409,
          body: {
            error: {
              code: "INVENTORY_IN_PROGRESS",
              message: "already has an inventory in progress",
              details: { storage_id: returned.id, inventory_id: archivePending.id },
              request_id: null,
            },
          },
        }],
      },
    });

    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await userEvent.type(screen.getByLabelText("Region"), "us-east-1");
    await userEvent.click(await screen.findByLabelText(/Import a report/));
    await userEvent.type(screen.getByLabelText("Manifest or directory"), "s3://inv/manifest.json");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    expect(await screen.findByText(/recorded-archive was added, but the report import did not start/)).toBeTruthy();
    expect(screen.getByText(/Another inventory is already in progress/)).toBeTruthy();
    expect(screen.getByText(archivePending.id)).toBeTruthy();

    cleanup();

    renderAddStorage({
      answers: {
        "/storage": [{ body: { storage: returned, created: true, marker: null, registration_result: null } }],
        [`/storage/${returned.id}/inventories`]: [{
          status: 503,
          body: {
            error: {
              code: "UNAVAILABLE",
              message: "converting s3-inventory reports requires duckdb",
              details: { reason: "tool_unavailable", tool: "duckdb" },
              request_id: null,
            },
          },
        }],
      },
    });

    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await userEvent.type(screen.getByLabelText("Region"), "us-east-1");
    await userEvent.click(await screen.findByLabelText(/Import a report/));
    await userEvent.type(screen.getByLabelText("Manifest or directory"), "s3://inv/manifest.json");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));

    expect(await screen.findByText(/because duckdb is not available on the server/)).toBeTruthy();
    expect(screen.getByRole("note").textContent).toContain("convert locally and upload to the server");
    // Bound to the server-returned slug (`recorded-archive`), never the typed bucket name (`logs`).
    expect(screen.getByRole("note").querySelector("pre code")?.textContent).toBe(
      "varve inventory import recorded-archive s3://inv/manifest.json --format s3-inventory",
    );
  });

  it("surfaces GET /report-formats failures with a nonblocking retry control", async () => {
    renderAddStorage({
      formatsReplies: [
        { status: 500, body: { error: { code: "INTERNAL", message: "boom", details: {}, request_id: null } } },
        { status: 200, body: { items: reportFormats } },
      ],
    });

    expect(await screen.findByText("Could not load native report formats.")).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByLabelText(/Import a report/)).toBeTruthy();
  });
});

describe("InventoryPanel report import", () => {
  it("submits POST /storage/{id}/inventories and disables the entire report panel while in flight", async () => {
    let resolvePost: (res: Response) => void = () => undefined;
    const resource = toStorageResource(serverS3);
    const { posts, router } = await renderInventoryPanel({
      resource,
      storage: serverS3,
      postHandler: () => new Promise<Response>((resolve) => { resolvePost = resolve; }),
    });

    expect(await screen.findByRole("heading", { name: "Import a report" })).toBeTruthy();
    await userEvent.type(screen.getByLabelText("Manifest or directory"), "s3://example-inv/archive/manifest.json");
    await userEvent.click(screen.getByText("Report options"));
    await userEvent.type(screen.getByLabelText("S3 region"), "us-west-2");
    await userEvent.click(screen.getByRole("button", { name: "Import report" }));

    // Format radios, location input, CLI toggle, and submit button are all disabled while pending.
    await waitFor(() => expect((screen.getByRole("button", { name: "Importing…" }) as HTMLButtonElement).disabled).toBe(true));
    expect((screen.getByRole("radio", { name: "Amazon S3 Metadata" }) as HTMLInputElement).disabled).toBe(true);
    expect((screen.getByLabelText("Manifest or directory") as HTMLInputElement).disabled).toBe(true);
    expect((screen.getByRole("button", { name: "Show command line instead" }) as HTMLButtonElement).disabled).toBe(true);

    resolvePost(Response.json({ inventory: archivePending, created: true }, { status: 201 }));
    await waitFor(() => expect(posts).toEqual([{
      path: `/api/v1/storage/${serverS3.id}/inventories`,
      body: {
        report: {
          format: "s3-inventory",
          location: "s3://example-inv/archive/manifest.json",
          options: { s3_region: "us-west-2" },
        },
      },
    }]));
    await waitFor(() => expect(router.state.location.search).toMatchObject({ inventory: archivePending.id }));
  });

  it("says the report of a failed import was not found, and asks for the same import again", async () => {
    const failed = { ...archiveFailed, id: "inv_00000000000000000401", storage_id: serverS3.id, error: { code: "LISTING_FAILED" as const, message: "the storage to list could not be found", details: { reason: "not_found" }, request_id: null } };
    const { posts } = await renderInventoryPanel({
      resource: toStorageResource(serverS3),
      storage: serverS3,
      postHandler: () => Response.json({ inventory: failed, created: true }, { status: 201 }),
      inventory: failed,
    });

    await userEvent.type(await screen.findByLabelText("Manifest or directory"), "s3://example-inv/wrong/manifest.json");
    await userEvent.click(screen.getByText("Report options"));
    await userEvent.type(screen.getByLabelText("S3 region"), "us-west-2");
    await userEvent.click(screen.getByRole("button", { name: "Import report" }));

    expect(await screen.findByText("Varve could not import the report at s3://example-inv/wrong/manifest.json.")).toBeTruthy();
    expect(screen.getByText("The report was not found.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "List again" })).toBeNull();
    expect(screen.queryByRole("checkbox", { name: /List without credentials/ })).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: "Import again" }));

    const report = { format: "s3-inventory", location: "s3://example-inv/wrong/manifest.json", options: { s3_region: "us-west-2" } };
    await waitFor(() => expect(posts.map((post) => post.body)).toEqual([{ report }, { report }]));
  });

  it("shows DuckDB local-conversion explanation and CLI command for server-unavailable S3 Metadata with no submit button", async () => {
    await renderInventoryPanel({ resource: toStorageResource(serverS3), storage: serverS3 });

    await userEvent.click(await screen.findByRole("radio", { name: "Amazon S3 Metadata" }));

    expect(screen.queryByRole("button", { name: "Import report" })).toBeNull();
    const note = screen.getByRole("note");
    expect(note.textContent).toContain("duckdb is not available on the server");
    expect(note.textContent).toContain("convert locally and upload to the server");
    expect(note.querySelector("pre code")?.textContent).toBe("varve inventory import archive LOCATION --format s3-metadata");
  });

  it("shows shell-quoted CLI commands for client-read Bucket, HDFS Filesystem, and import-only external Filesystem", async () => {
    setClientsRead(true);
    await renderInventoryPanel({ resource: toStorageResource(archive), storage: archive });
    await userEvent.type(await screen.findByLabelText("Manifest or directory"), "/tmp/my reports/manifest.json");
    expect(screen.queryByRole("button", { name: "Import report" })).toBeNull();
    expect(screen.getByRole("note").querySelector("pre code")?.textContent).toBe(
      "varve inventory import archive '/tmp/my reports/manifest.json' --format s3-inventory",
    );
    cleanup();

    await renderInventoryPanel({ kind: "filesystem", resource: toStorageResource(hdfsFS), storage: hdfsFS });
    expect(await screen.findByText("HDFS NameNode Image")).toBeTruthy();
    expect(screen.queryByLabelText("HDFS nameservice")).toBeNull();
    await userEvent.type(screen.getByLabelText("FSImage file"), "/var/hadoop/my fsimage");
    expect(screen.getByRole("note").querySelector("pre code")?.textContent).toBe(
      "varve inventory import analytics '/var/hadoop/my fsimage' --format hdfs-fsimage",
    );
    cleanup();

    await renderInventoryPanel({ kind: "filesystem", resource: toStorageResource(externalFS), storage: externalFS });
    expect(await screen.findByText("External Parquet Listing")).toBeTruthy();
    expect(screen.queryByLabelText("Source URI")).toBeNull();
    await userEvent.type(screen.getByLabelText("Parquet file or directory"), "/data/dwd listing.parquet");
    await userEvent.click(screen.getByText("Report options"));
    await userEvent.click(screen.getByLabelText("Partial listing"));
    expect(screen.getByRole("note").querySelector("pre code")?.textContent).toBe(
      "varve inventory import dwd '/data/dwd listing.parquet' --format listing --option partial=true",
    );
  });

  it("surfaces GET /report-formats errors with a nonblocking retry control in InventoryPanel", async () => {
    await renderInventoryPanel({
      resource: toStorageResource(serverS3),
      storage: serverS3,
      formatsReplies: [
        { status: 500, body: { error: { code: "INTERNAL", message: "boom", details: {}, request_id: null } } },
        { status: 200, body: { items: reportFormats } },
      ],
    });

    expect(await screen.findByText("Could not load native report formats.")).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("radio", { name: "Amazon S3 Inventory" })).toBeTruthy();
  });

  it("omits implied bucket for gcs-insights but keeps a non-derived bucket option on a future GCS format", async () => {
    const gcsFuture: ReportFormat = {
      ...syntheticFormat,
      name: "gcs-custom",
      label: "GCS Custom Report",
      target_protocol: "gcs",
      location: { ...syntheticFormat.location, schemes: ["gs"], label: "Report URI", placeholder: "gs://bucket/r.json" },
      options: [opt({ name: "bucket", label: "Source bucket", help: "Bucket inside the custom report", required: true })],
    };
    const { posts } = await renderInventoryPanel({
      formats: [...reportFormats, gcsFuture],
      resource: toStorageResource(serverGCS),
      storage: serverGCS,
      postHandler: () => Response.json({
        error: {
          code: "INVENTORY_IN_PROGRESS",
          message: "inventory in progress",
          details: { storage_id: serverGCS.id, inventory_id: archivePending.id },
          request_id: null,
        },
      }, { status: 409 }),
    });

    // Built-in gcs-insights omits auto-derived bucket.
    await userEvent.type(await screen.findByLabelText("BigQuery dataset"), "bq://my-proj.insights_ds");
    expect(screen.queryByLabelText("Bucket")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Import report" }));
    await waitFor(() => expect(posts).toEqual([{
      path: `/api/v1/storage/${serverGCS.id}/inventories`,
      body: { report: { format: "gcs-insights", location: "bq://my-proj.insights_ds" } },
    }]));
    expect(await screen.findByText(/Another inventory is already in progress/)).toBeTruthy();

    // Future GCS format with a non-derived `bucket` option still displays and validates it.
    await userEvent.click(screen.getByRole("radio", { name: "GCS Custom Report" }));
    expect(screen.getByLabelText("Source bucket")).toBeTruthy();
    await userEvent.type(screen.getByLabelText("Report URI"), "gs://inv/report.json");
    await userEvent.type(screen.getByLabelText("Source bucket"), "explicit-bucket");
    await userEvent.click(screen.getByRole("button", { name: "Show command line instead" }));
    expect(screen.getByRole("note").querySelector("pre code")?.textContent).toBe(
      "varve inventory import lake gs://inv/report.json --format gcs-custom --option bucket=explicit-bucket",
    );
  });

  it("renders a synthetic report format from GET /report-formats dynamically with no hardcoded format names", async () => {
    const { posts } = await renderInventoryPanel({
      formats: [syntheticFormat],
      resource: toStorageResource(serverS3),
      storage: serverS3,
    });

    expect(await screen.findByText("Acme Cloud Snapshot")).toBeTruthy();
    expect(screen.getByText("Convert an Acme Cloud snapshot manifest into an inventory.")).toBeTruthy();
    expect(screen.getByLabelText("Snapshot manifest").getAttribute("placeholder")).toBe("acme://corp/latest.json");
    expect(screen.getByText("An acme:// snapshot address or a local file.")).toBeTruthy();

    await userEvent.type(screen.getByLabelText("Snapshot manifest"), "acme://corp/snap.json");
    await userEvent.click(screen.getByRole("button", { name: "Import report" }));
    expect(screen.getByText("Tenant ID is required.")).toBeTruthy();
    expect(posts).toEqual([]);

    await userEvent.type(screen.getByLabelText("Tenant ID"), "t-42");
    await userEvent.click(screen.getByText("Report options"));
    await userEvent.selectOptions(screen.getByLabelText("Storage tier"), "cold");
    await userEvent.click(screen.getByLabelText("Include archived"));

    await userEvent.click(screen.getByRole("button", { name: "Show command line instead" }));
    expect(screen.getByRole("note").querySelector("pre code")?.textContent).toBe(
      "varve inventory import archive acme://corp/snap.json --format acme-snapshot --option tenant_id=t-42 --option tier=cold --option include_archived=true",
    );
  });
});
