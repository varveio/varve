import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { setClientsRead } from "../api/clientsRead";
import type { ReportFormat } from "../api/v1/reportFormats";
import type { Storage } from "../api/v1/storage";
import type { StorageResource } from "../explorer/StorageExplorer";
import { parseRecordSearch } from "../navigation";
import { AddStoragePage } from "../storage/AddStorage";
import { toStorageResource } from "../storage/resources";
import { answerRecord, archive, protocols, record, reportFormats, work } from "../test/v1";
import { archivePending } from "../test/v1-inventories";
import { InventoryPanel } from "./InventoryPanel";
import type { StorageKind } from "./model";

afterEach(() => {
  cleanup();
  setClientsRead(false);
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const serverS3: Storage = { ...archive, reader: "server", inventory_id: null };
const serverGCS: Storage = {
  ...archive,
  id: "bk_0000000000000000000g",
  slug: "lake",
  uri: "gs://example-lake",
  protocol: "gcs",
  options: {},
  reader: "server",
  inventory_id: null,
};
const hdfsFS: Storage = {
  ...work,
  id: "fs_0000000000000000000g",
  slug: "analytics",
  uri: "hdfs://analytics-ns",
  filesystem: null,
  protocol: "hdfs",
  reader: "client",
  inventory_id: null,
};
const externalFS: Storage = {
  ...work,
  id: "fs_00000000000000000000",
  slug: "dwd",
  uri: "https://opendata.dwd.de/",
  filesystem: null,
  protocol: "external",
  reader: null,
  inventory_id: null,
};

const syntheticServerFormat: ReportFormat = {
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
    {
      name: "tenant_id",
      flag: "tenant-id",
      type: "string",
      label: "Tenant ID",
      help: "Acme tenant identifier",
      class: "plain",
      required: true,
      destination: false,
      costs: false,
      writes_staging: false,
      server_settable: true,
    },
    {
      name: "tier",
      flag: "tier",
      type: "enum",
      values: ["hot", "cold"],
      default: "hot",
      label: "Storage tier",
      help: "Which tier to include",
      class: "plain",
      required: false,
      destination: false,
      costs: false,
      writes_staging: false,
      server_settable: true,
    },
    {
      name: "include_archived",
      flag: "include-archived",
      type: "bool",
      label: "Include archived",
      help: "Include archived entries in the snapshot",
      class: "plain",
      required: false,
      destination: false,
      costs: false,
      writes_staging: false,
      server_settable: true,
    },
    {
      name: "acme_token_file",
      flag: "acme-token-file",
      type: "string",
      label: "Token file",
      help: "Local path to an Acme token",
      class: "local",
      required: false,
      destination: false,
      costs: false,
      writes_staging: false,
      server_settable: false,
    },
  ],
  tool: { name: null, requirement: "none", note: null },
  server_supported: true,
  server_available: true,
};

const syntheticSimpleFormat: ReportFormat = {
  ...syntheticServerFormat,
  name: "acme-simple",
  label: "Acme Simple Export",
  summary: "an Acme simple export",
  options: [],
};

type Answer = { status?: number; body: unknown };

function renderAddStorage({
  answers = {},
  formats = reportFormats,
  formatsStatus = 200,
  reader = "server",
}: {
  answers?: Record<string, Answer[]>;
  formats?: ReportFormat[];
  formatsStatus?: number;
  reader?: "server" | "client";
} = {}) {
  const posts: { path: string; body: unknown }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = String(input).replace("/api/v1", "");
    if (init?.method === "POST") {
      posts.push({ path, body: JSON.parse(String(init.body)) });
      const { status = 200, body } = answers[path]?.shift() ?? { status: 500, body: {} };
      return Response.json(body, { status });
    }
    if (path === "/protocols") return Response.json({ items: protocols });
    if (path === "/report-formats") {
      if (formatsStatus !== 200) {
        return Response.json({ error: { code: "NOT_FOUND", message: "not found", details: {}, request_id: null } }, { status: formatsStatus });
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
  kind = "bucket",
  postAnswer,
  resource,
  storage,
}: {
  formats?: ReportFormat[];
  kind?: StorageKind;
  postAnswer?: Answer;
  resource: StorageResource;
  storage: Storage;
}) {
  const posts: { path: string; body: unknown }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const path = url.split("?", 1)[0];
    if (init?.method === "POST") {
      posts.push({ path, body: init.body ? JSON.parse(String(init.body)) : undefined });
      const reply = postAnswer ?? { status: 201, body: { inventory: { ...archivePending, storage_id: storage.id }, created: true } };
      return Response.json(reply.body, { status: reply.status ?? 200 });
    }
    if (path === `/api/v1/storage/${storage.id}`) return Response.json(storage);
    if (path === "/api/v1/inventories") return Response.json({ items: [], total: 0, next_cursor: null });
    if (path.startsWith("/api/v1/inventories/")) return Response.json({ ...archivePending, storage_id: storage.id });
    if (path === "/api/v1/report-formats") return Response.json({ items: formats });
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

    // Only S3 formats are offered; GCS/HDFS/external formats are hidden completely.
    const group = screen.getByRole("radiogroup", { name: "Report format" });
    expect(within(group).getByRole("radio", { name: "Amazon S3 Inventory" })).toBeTruthy();
    expect(within(group).getByRole("radio", { name: "Amazon S3 Metadata" })).toBeTruthy();
    expect(within(group).queryByRole("radio", { name: /GCS|HDFS|External/ })).toBeNull();

    // Client-side validation catches an empty or wrong-scheme location before POST.
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(screen.getByText("Manifest or directory is required.")).toBeTruthy();
    expect(posts).toEqual([]);

    await userEvent.type(screen.getByLabelText("Manifest or directory"), "gs://wrong/manifest.json");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(screen.getByText("Manifest or directory must start with s3://.")).toBeTruthy();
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

  it("shows the DuckDB explanation and CLI command for server-unavailable S3 Metadata instead of submitting a report", async () => {
    const { posts, router } = renderAddStorage({
      answers: {
        "/storage": [{ body: { storage: serverS3, created: true, marker: null, registration_result: null } }],
      },
    });

    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await userEvent.type(screen.getByLabelText("Region"), "us-east-1");
    await userEvent.click(await screen.findByLabelText(/Import a report/));
    await userEvent.click(screen.getByRole("radio", { name: "Amazon S3 Metadata" }));

    const note = screen.getByRole("note");
    expect(note.textContent).toContain("duckdb is not available on the server");
    expect(note.querySelector("pre code")?.textContent).toBe("varve inventory import logs LOCATION --format s3-metadata");

    await userEvent.type(screen.getByLabelText("Bucket or local table"), "s3://logs");
    expect(note.querySelector("pre code")?.textContent).toBe("varve inventory import logs s3://logs --format s3-metadata");

    // Clicking Add saves only the bucket and does not POST a broken server report conversion.
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    await waitFor(() => expect(posts).toEqual([{ path: "/storage", body: { uri: "s3://logs", options: { region: "us-east-1" } } }]));
    await waitFor(() => expect(router.state.location.pathname).toBe("/s/archive"));
  });

  it("shows the CLI command for a client-read Bucket and omits auto-derived bucket for GCS Insights", async () => {
    setClientsRead(true);
    renderAddStorage({ reader: "client" });

    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await userEvent.click(await screen.findByLabelText(/Import a report/));

    const commands = screen.getAllByRole("note").map((node) => node.querySelector("pre code")?.textContent);
    expect(commands).toContain("varve inventory import logs LOCATION --format s3-inventory");

    // Switch to GCS: auto-derived `bucket` option is omitted.
    await userEvent.click(screen.getByRole("radio", { name: "Google Cloud Storage" }));
    await userEvent.clear(screen.getByRole("textbox", { name: "Bucket" }));
    await userEvent.type(screen.getByRole("textbox", { name: "Bucket" }), "lake");
    await userEvent.click(screen.getByLabelText(/Import a report/));
    expect(screen.getByRole("radio", { name: "GCS Storage Insights" })).toBeTruthy();
    await userEvent.click(screen.getByText("Report options"));
    // Bucket address input is the only "Bucket" textbox; no duplicate implied bucket option input.
    expect(screen.getAllByRole("textbox", { name: "Bucket" })).toHaveLength(1);
  });

  it("emits a combined storage add + report import CLI command when the Bucket uses a custom endpoint", async () => {
    renderAddStorage();

    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await userEvent.type(screen.getByLabelText("Region"), "auto");
    await userEvent.click(screen.getByText("Another endpoint or named credentials"));
    await userEvent.type(screen.getByLabelText("Endpoint URL"), "https://minio.example");
    await userEvent.click(await screen.findByLabelText(/Import a report/));
    await userEvent.type(screen.getByLabelText("Manifest or directory"), "s3://inv/manifest.json");

    const commands = screen.getAllByRole("note").map((node) => node.querySelector("pre code")?.textContent);
    expect(commands).toContain(
      "varve storage add s3://logs --endpoint-url https://minio.example --s3-region auto --slug logs && varve inventory import logs s3://inv/manifest.json --format s3-inventory",
    );
  });

  it("handles 409 INVENTORY_IN_PROGRESS and 503 tool_unavailable clearly after adding the bucket", async () => {
    renderAddStorage({
      answers: {
        "/storage": [{ body: { storage: serverS3, created: false, marker: null, registration_result: null } }],
        [`/storage/${serverS3.id}/inventories`]: [{
          status: 409,
          body: {
            error: {
              code: "INVENTORY_IN_PROGRESS",
              message: "already has an inventory in progress",
              details: { storage_id: serverS3.id, inventory_id: archivePending.id },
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

    expect(await screen.findByText(/archive was added, but the report import did not start/)).toBeTruthy();
    expect(screen.getByText(/Another inventory is already in progress/)).toBeTruthy();
    expect(screen.getByText(archivePending.id)).toBeTruthy();

    cleanup();

    renderAddStorage({
      answers: {
        "/storage": [{ body: { storage: serverS3, created: true, marker: null, registration_result: null } }],
        [`/storage/${serverS3.id}/inventories`]: [{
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
    expect(screen.getByRole("note").querySelector("pre code")?.textContent).toBe(
      "varve inventory import archive s3://inv/manifest.json --format s3-inventory",
    );
  });

  it("tolerates GET /report-formats errors gracefully without breaking Add Storage", async () => {
    const { posts, router } = renderAddStorage({
      formatsStatus: 404,
      answers: {
        "/storage": [{ body: { storage: serverS3, created: true, marker: null, registration_result: null } }],
      },
    });

    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await userEvent.type(screen.getByLabelText("Region"), "us-east-1");
    expect(screen.queryByLabelText(/Import a report/)).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    await waitFor(() => expect(posts).toHaveLength(1));
    await waitFor(() => expect(router.state.location.pathname).toBe("/s/archive"));
  });
});

describe("InventoryPanel report import", () => {
  it("submits POST /storage/{id}/inventories with { report } for an existing server-readable S3 Bucket", async () => {
    const resource = toStorageResource(serverS3);
    const { posts, router } = await renderInventoryPanel({ resource, storage: serverS3 });

    expect(await screen.findByRole("heading", { name: "Import a report" })).toBeTruthy();
    await userEvent.type(screen.getByLabelText("Manifest or directory"), "s3://example-inv/archive/manifest.json");
    await userEvent.click(screen.getByText("Report options"));
    await userEvent.type(screen.getByLabelText("S3 region"), "us-west-2");
    await userEvent.click(screen.getByRole("button", { name: "Import report" }));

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

  it("shows DuckDB explanation and CLI command for server-unavailable S3 Metadata with no submit button", async () => {
    const resource = toStorageResource(serverS3);
    await renderInventoryPanel({ resource, storage: serverS3 });

    await userEvent.click(await screen.findByRole("radio", { name: "Amazon S3 Metadata" }));

    expect(screen.queryByRole("button", { name: "Import report" })).toBeNull();
    const note = screen.getByRole("note");
    expect(note.textContent).toContain("duckdb is not available on the server");
    expect(note.querySelector("pre code")?.textContent).toBe("varve inventory import archive LOCATION --format s3-metadata");
  });

  it("shows shell-quoted CLI command for a client-read Bucket (reader: client)", async () => {
    setClientsRead(true);
    const resource = toStorageResource(archive);
    await renderInventoryPanel({ resource, storage: archive });

    expect(await screen.findByRole("heading", { name: "Import a report" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Import report" })).toBeNull();
    await userEvent.type(screen.getByLabelText("Manifest or directory"), "/tmp/my reports/manifest.json");

    const note = screen.getByRole("note");
    expect(note.textContent).toContain("read by the client");
    expect(note.querySelector("pre code")?.textContent).toBe(
      "varve inventory import archive '/tmp/my reports/manifest.json' --format s3-inventory",
    );
  });

  it("shows shell-quoted CLI command for an HDFS Filesystem (hdfs-fsimage) omitting hdfs_nameservice", async () => {
    setClientsRead(true);
    const resource = toStorageResource(hdfsFS);
    await renderInventoryPanel({ kind: "filesystem", resource, storage: hdfsFS });

    expect(await screen.findByText("HDFS NameNode Image")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Import report" })).toBeNull();
    expect(screen.queryByLabelText("HDFS nameservice")).toBeNull();

    await userEvent.type(screen.getByLabelText("FSImage file"), "/var/hadoop/my fsimage");
    expect(screen.getByRole("note").querySelector("pre code")?.textContent).toBe(
      "varve inventory import analytics '/var/hadoop/my fsimage' --format hdfs-fsimage",
    );
  });

  it("shows shell-quoted CLI command for an import-only external Filesystem (listing) omitting source_uri", async () => {
    const resource = toStorageResource(externalFS);
    await renderInventoryPanel({ kind: "filesystem", resource, storage: externalFS });

    expect(await screen.findByText("External Parquet Listing")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Import report" })).toBeNull();
    expect(screen.queryByLabelText("Source URI")).toBeNull();

    await userEvent.type(screen.getByLabelText("Parquet file or directory"), "/data/dwd listing.parquet");
    await userEvent.click(screen.getByText("Report options"));
    await userEvent.click(screen.getByLabelText("Partial listing"));

    expect(screen.getByRole("note").querySelector("pre code")?.textContent).toBe(
      "varve inventory import dwd '/data/dwd listing.parquet' --format listing --option partial=true",
    );
  });

  it("submits GCS Insights without auto-derived bucket and handles 409/503 errors cleanly", async () => {
    const resource = toStorageResource(serverGCS);
    const { posts } = await renderInventoryPanel({
      resource,
      storage: serverGCS,
      postAnswer: {
        status: 409,
        body: {
          error: {
            code: "INVENTORY_IN_PROGRESS",
            message: "inventory in progress",
            details: { storage_id: serverGCS.id, inventory_id: archivePending.id },
            request_id: null,
          },
        },
      },
    });

    await userEvent.type(await screen.findByLabelText("BigQuery dataset"), "bq://my-proj.insights_ds");
    expect(screen.queryByLabelText("Bucket")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Import report" }));

    await waitFor(() => expect(posts).toEqual([{
      path: `/api/v1/storage/${serverGCS.id}/inventories`,
      body: { report: { format: "gcs-insights", location: "bq://my-proj.insights_ds" } },
    }]));
    expect(await screen.findByText(/Another inventory is already in progress/)).toBeTruthy();
  });

  it("renders a synthetic report format from GET /report-formats dynamically with no hardcoded format names", async () => {
    const resource = toStorageResource(serverS3);
    const { posts } = await renderInventoryPanel({
      formats: [syntheticServerFormat, syntheticSimpleFormat],
      resource,
      storage: serverS3,
    });

    expect(await screen.findByRole("radio", { name: "Acme Cloud Snapshot" })).toBeTruthy();
    expect(screen.getByText("Convert an Acme Cloud snapshot manifest into an inventory.")).toBeTruthy();
    expect(screen.getByLabelText("Snapshot manifest").getAttribute("placeholder")).toBe("acme://corp/latest.json");
    expect(screen.getByText("An acme:// snapshot address or a local file.")).toBeTruthy();

    // Required non-implied option renders directly and is validated client-side.
    await userEvent.type(screen.getByLabelText("Snapshot manifest"), "acme://corp/snap.json");
    await userEvent.click(screen.getByRole("button", { name: "Import report" }));
    expect(screen.getByText("Tenant ID is required.")).toBeTruthy();
    expect(posts).toEqual([]);

    await userEvent.type(screen.getByLabelText("Tenant ID"), "t-42");
    await userEvent.click(screen.getByText("Report options"));
    await userEvent.selectOptions(screen.getByLabelText("Storage tier"), "cold");
    await userEvent.click(screen.getByLabelText("Include archived"));

    // Switching to CLI mode emits the dynamic format name and every chosen option.
    await userEvent.click(screen.getByRole("button", { name: "Show command line instead" }));
    expect(screen.getByRole("note").querySelector("pre code")?.textContent).toBe(
      "varve inventory import archive acme://corp/snap.json --format acme-snapshot --option tenant_id=t-42 --option tier=cold --option include_archived=true",
    );

    // Switching to the second synthetic format resets inputs and submits through the real bridge.
    await userEvent.click(screen.getByRole("radio", { name: "Acme Simple Export" }));
    await userEvent.type(screen.getByLabelText("Snapshot manifest"), "acme://corp/simple.json");
    await userEvent.click(screen.getByRole("button", { name: "Import report" }));

    await waitFor(() => expect(posts).toEqual([{
      path: `/api/v1/storage/${serverS3.id}/inventories`,
      body: { report: { format: "acme-simple", location: "acme://corp/simple.json" } },
    }]));
  });
});
