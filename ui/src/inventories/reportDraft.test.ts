import { describe, expect, it } from "vitest";
import type { ReportFormat, ReportFormatOption } from "../api/v1/reportFormats";
import { reportFormats } from "../test/v1";
import {
  emptyReportDraft,
  formatMatchesTarget,
  formatsForStorage,
  hasAllowedRemoteScheme,
  isAutoDerivedOption,
  isLocalLocation,
  reportCliExplanation,
  reportErrors,
  reportExecutionMode,
  reportImportCommand,
  reportRequest,
  type ReportTarget,
  reportTargetFromResource,
  selectedReportFormat,
  serverEligibility,
  splitReportOptions,
} from "./reportDraft";

const formatNamed = (name: string) => {
  const found = reportFormats.find((format) => format.name === name);
  if (!found) throw new Error(`missing fixture format ${name}`);
  return found;
};

const s3Inventory = formatNamed("s3-inventory");
const s3Metadata = formatNamed("s3-metadata");
const gcsInsights = formatNamed("gcs-insights");
const hdfsFsimage = formatNamed("hdfs-fsimage");
const externalListing = formatNamed("listing");

const target = (overrides: Partial<ReportTarget> = {}): ReportTarget => ({
  kind: "bucket",
  protocol: "s3",
  reader: "server",
  canCreateInventory: true,
  canWrite: true,
  storageRef: "archive",
  ...overrides,
});

const option = (overrides: Partial<ReportFormatOption> & { derived_from_storage?: boolean }): ReportFormatOption & { derived_from_storage?: boolean } => ({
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
  ...overrides,
});

const customFormat = (overrides: Partial<ReportFormat> = {}): ReportFormat => ({
  name: "acme-snapshot",
  label: "Acme Snapshot",
  summary: "an Acme snapshot export",
  target_protocol: "s3",
  schema: "swath/s3-objects/v1",
  location: {
    schemes: ["acme"],
    accepts_local_path: true,
    local_only: false,
    label: "Snapshot URL",
    placeholder: "acme://org/snapshot.json",
    help: "An acme:// snapshot address or local file",
  },
  options: [
    option({ name: "tenant_id", flag: "tenant-id", label: "Tenant ID", required: true }),
    option({ name: "tier", type: "enum", values: ["hot", "cold"], default: "hot", label: "Tier" }),
    option({ name: "acme_key", flag: "acme-key", label: "Acme key file", class: "local", server_settable: false }),
  ],
  tool: { name: null, requirement: "none", note: null },
  server_supported: true,
  server_available: true,
  ...overrides,
});

describe("protocol filtering", () => {
  it("shows only formats matching the target storage protocol and hides incompatible ones completely", () => {
    expect(formatsForStorage(reportFormats, { kind: "bucket", protocol: "s3" }).map((f) => f.name)).toEqual(["s3-inventory", "s3-metadata"]);
    expect(formatsForStorage(reportFormats, { kind: "bucket", protocol: "gcs" }).map((f) => f.name)).toEqual(["gcs-insights", "gcs-inventory"]);
    expect(formatsForStorage(reportFormats, { kind: "bucket", protocol: "azure_blob" })).toEqual([]);
    expect(formatsForStorage(reportFormats, { kind: "bucket", protocol: "vercel" })).toEqual([]);
    expect(formatsForStorage(reportFormats, { kind: "filesystem", protocol: "hdfs" }).map((f) => f.name)).toEqual(["hdfs-fsimage"]);
    expect(formatsForStorage(reportFormats, { kind: "filesystem", protocol: "external" }).map((f) => f.name)).toEqual(["listing"]);
    // Local disk Filesystems have protocol: null and must never match `listing` (target_protocol: null).
    expect(formatsForStorage(reportFormats, { kind: "filesystem", protocol: null })).toEqual([]);
    expect(formatMatchesTarget(externalListing, { kind: "bucket", protocol: null })).toBe(false);
  });

  it("falls back to the first compatible format when draft.format is empty or stale", () => {
    const s3Formats = formatsForStorage(reportFormats, target());
    expect(selectedReportFormat(s3Formats, { format: "" })?.name).toBe("s3-inventory");
    expect(selectedReportFormat(s3Formats, { format: "gcs-insights" })?.name).toBe("s3-inventory");
    expect(selectedReportFormat(s3Formats, { format: "s3-metadata" })?.name).toBe("s3-metadata");
  });
});

describe("execution mode gating", () => {
  const s3Server = target();
  const gcsServer = target({ protocol: "gcs", storageRef: "lake" });

  it("allows server mode only when writable, server-readable, server-supported, server-available, remote, and server-settable", () => {
    expect(reportExecutionMode(s3Inventory, s3Server, {
      location: "s3://inv/manifest.json",
      options: { s3_region: "us-east-1", anonymous: true },
    })).toEqual({ mode: "server" });
  });

  it("falls back to CLI on read-only server, client reader, import-only storage, local-only format, or missing tool", () => {
    expect(serverEligibility(s3Inventory, target({ canWrite: false }))).toEqual({ eligible: false, reason: "read_only" });
    expect(serverEligibility(s3Inventory, target({ reader: "client", canCreateInventory: false }))).toEqual({ eligible: false, reason: "client_reader" });
    expect(serverEligibility(s3Inventory, target({ reader: null, canCreateInventory: false }))).toEqual({ eligible: false, reason: "import_only" });
    expect(serverEligibility(hdfsFsimage, s3Server)).toEqual({ eligible: false, reason: "not_server_supported" });
    expect(serverEligibility(externalListing, target({ reader: null, canCreateInventory: false }))).toEqual({ eligible: false, reason: "import_only" });
    expect(serverEligibility(s3Metadata, s3Server)).toEqual({ eligible: false, reason: "tool_unavailable" });
    expect(serverEligibility({ ...s3Metadata, server_available: true }, s3Server)).toEqual({ eligible: true });
  });

  it("falls back to CLI when the user picks CLI mode, sets a client-only option, or types a local path", () => {
    expect(reportExecutionMode(s3Inventory, s3Server, emptyReportDraft(), true)).toEqual({ mode: "cli", reason: "user_cli_mode" });
    expect(reportExecutionMode(s3Inventory, s3Server, { location: "s3://inv/manifest.json", options: { s3_profile: "prod" } })).toEqual({ mode: "cli", reason: "client_only_option" });
    expect(reportExecutionMode(gcsInsights, gcsServer, { location: "bq://proj.ds", options: { staging: "gs://temp/stage" } })).toEqual({ mode: "cli", reason: "client_only_option" });
    // Default value on a client-only option (duckdb="duckdb") does not force CLI mode.
    expect(reportExecutionMode(s3Inventory, s3Server, { location: "s3://inv/manifest.json", options: { duckdb: "duckdb" } })).toEqual({ mode: "server" });

    expect(reportExecutionMode(s3Inventory, s3Server, { location: "/var/data/manifest.json", options: {} })).toEqual({ mode: "cli", reason: "local_location" });
    expect(reportExecutionMode(s3Inventory, s3Server, { location: "C:\\reports\\manifest.json", options: {} })).toEqual({ mode: "cli", reason: "local_location" });
    // Typing the beginning of `s3://...` stays in server mode instead of flickering.
    expect(reportExecutionMode(s3Inventory, s3Server, { location: "s3", options: {} })).toEqual({ mode: "server" });
    expect(reportExecutionMode(gcsInsights, gcsServer, { location: "/tmp/file", options: {} })).toEqual({ mode: "server" });
  });

  it("explains local conversion + upload when a required tool is missing on the server, and defers commands pre-add", () => {
    const immediate = reportCliExplanation(s3Metadata, "tool_unavailable", "bucket");
    expect(immediate).toContain("duckdb is not available on the server");
    expect(immediate).toContain("convert locally and upload to the server");

    const deferred = reportCliExplanation(s3Metadata, "tool_unavailable", "bucket", { deferred: true });
    expect(deferred).toContain("Add the bucket first");
    expect(deferred).toContain("Inventories page");
    expect(deferred).toContain("convert locally and upload to the server");
    expect(deferred.endsWith(":")).toBe(false);
  });
});

describe("storage-implied options", () => {
  it("omits legacy exact (format, option) pairs and respects explicit derived_from_storage without blanket protocol hiding", () => {
    expect(isAutoDerivedOption(gcsInsights, gcsInsights.options.find((o) => o.name === "bucket")!)).toBe(true);
    expect(isAutoDerivedOption(hdfsFsimage, hdfsFsimage.options.find((o) => o.name === "hdfs_nameservice")!)).toBe(true);
    expect(isAutoDerivedOption(externalListing, externalListing.options.find((o) => o.name === "source_uri")!)).toBe(true);
    expect(splitReportOptions(gcsInsights).serverRequired).toEqual([]);

    // A future GCS format with a non-derived `bucket` option must NOT be hidden by protocol.
    const futureGcs = customFormat({
      name: "gcs-future",
      target_protocol: "gcs",
      location: { ...gcsInsights.location, schemes: ["gs"] },
      options: [
        option({ name: "bucket", label: "Target bucket", required: true }),
        option({ name: "auto_project", label: "Project", required: true, derived_from_storage: true }),
      ],
    });
    expect(splitReportOptions(futureGcs).serverRequired.map((o) => o.name)).toEqual(["bucket"]);
    expect(reportRequest(futureGcs, { location: "gs://inv/r.json", options: { bucket: "explicit-bucket" } })).toEqual({
      request: { report: { format: "gcs-future", location: "gs://inv/r.json", options: { bucket: "explicit-bucket" } } },
    });

    // Explicit `derived_from_storage: false` overrides legacy fallback too.
    expect(isAutoDerivedOption(gcsInsights, option({ name: "bucket", derived_from_storage: false }))).toBe(false);
  });
});

describe("request serialization and validation", () => {
  it("validates location scheme, authority, userinfo, query, fragment, control chars, and required options", () => {
    expect(reportErrors(s3Inventory, { location: "", options: {} })).toEqual({
      location: "Manifest or directory is required.",
      options: {},
    });
    for (const bad of [
      "gs://wrong/manifest.json",
      "s3://",
      "s3:///manifest.json",
      "s3://user:pass@bucket/manifest.json",
      "s3://bucket/manifest.json?X-Amz-Signature=abc",
      "s3://bucket/manifest.json#frag",
      "s3://bucket/manifest\n.json",
    ]) {
      expect(hasAllowedRemoteScheme(s3Inventory, bad), bad).toBe(false);
      expect(reportErrors(s3Inventory, { location: bad, options: {} })?.location, bad).toContain("must start with s3://");
    }
    expect(hasAllowedRemoteScheme(s3Inventory, "s3://bucket/@dir/manifest.json")).toBe(true);
    expect(reportErrors(customFormat(), { location: "acme://org/snap", options: {} })).toEqual({
      options: { tenant_id: "Tenant ID is required." },
    });
    expect(isLocalLocation("/tmp/manifest.json")).toBe(true);
    expect(isLocalLocation("s3://bucket/manifest.json")).toBe(false);
  });

  it("strips empty, default, implied, and client-only options when building CreateInventoryRequest", () => {
    expect(reportRequest(s3Inventory, {
      location: "s3://inv-bucket/2026/manifest.json",
      options: { anonymous: false, mode: "auto", s3_region: "", s3_profile: "ignored" },
    })).toEqual({
      request: { report: { format: "s3-inventory", location: "s3://inv-bucket/2026/manifest.json" } },
    });

    expect(reportRequest(s3Inventory, {
      location: "s3://inv-bucket/2026/manifest.json",
      options: { anonymous: true, mode: "stream", s3_region: "eu-west-1" },
    })).toEqual({
      request: {
        report: {
          format: "s3-inventory",
          location: "s3://inv-bucket/2026/manifest.json",
          options: { anonymous: true, mode: "stream", s3_region: "eu-west-1" },
        },
      },
    });

    expect(reportRequest(gcsInsights, {
      location: "bq://proj.insights",
      options: { bucket: "ignored", max_bytes_billed: "20GiB", billing_project: "lab-billing" },
    })).toEqual({
      request: {
        report: {
          format: "gcs-insights",
          location: "bq://proj.insights",
          options: { billing_project: "lab-billing" },
        },
      },
    });
  });
});

describe("shell-quoted CLI commands (POSIX and Windows)", () => {
  it("omits implied and default options and quotes spaces, quotes, @-prefixes, and control characters safely", () => {
    expect(reportImportCommand(s3Inventory, "archive", {
      location: "s3://inv-bucket/manifest.json",
      options: { s3_region: "us-east-1", mode: "auto", anonymous: true },
    }, "posix")).toBe(
      "varve inventory import archive s3://inv-bucket/manifest.json --format s3-inventory --option anonymous=true --option s3_region=us-east-1",
    );

    expect(reportImportCommand(hdfsFsimage, "analytics", {
      location: "/var/hdfs/fsimage_000042",
      options: { hdfs_nameservice: "should-omit", hdfs_version_file: "/var/hdfs/VERSION" },
    }, "posix")).toBe(
      "varve inventory import analytics /var/hdfs/fsimage_000042 --format hdfs-fsimage --option hdfs_version_file=/var/hdfs/VERSION",
    );

    expect(reportImportCommand(s3Metadata, "my archive", {
      location: "/tmp/it's\nhere/table",
      options: { s3_profile: "team prod" },
    }, "posix")).toBe(
      "varve inventory import 'my archive' $'/tmp/it\\'s\\nhere/table' --format s3-metadata --option 's3_profile=team prod'",
    );

    // Leading `@` on Windows is quoted so PowerShell never treats it as splatting.
    expect(reportImportCommand(externalListing, "@dwd", {
      location: "@listing.parquet",
      options: { source_uri: "https://ignored", partial: true },
    }, "windows")).toBe(
      'varve inventory import "@dwd" "@listing.parquet" --format listing --option partial=true',
    );

    // Untypable/PowerShell-active option values fall back to quoted placeholder pairs.
    expect(reportImportCommand(hdfsFsimage, "analytics", {
      location: "/tmp/line\nbreak",
      options: { hdfs_version_file: "$HOME/VERSION" },
    }, "windows")).toBe(
      "varve inventory import analytics LOCATION --format hdfs-fsimage --option hdfs_version_file=HDFS_VERSION_FILE",
    );
  });

  it("ignores invalid option names instead of emitting unquoted shell text", () => {
    const hostileFormat = customFormat({
      options: [
        option({ name: "valid_opt", label: "Valid", required: true }),
        option({ name: "bad-name", label: "Hyphen", required: true }),
        option({ name: "evil;rm -rf /", label: "Hostile", required: true }),
      ],
    });
    expect(reportImportCommand(hostileFormat, "archive", {
      location: "acme://org/snap",
      options: { "bad-name": "x", "evil;rm -rf /": "y" },
    }, "posix")).toBe(
      "varve inventory import archive acme://org/snap --format acme-snapshot --option valid_opt=VALID_OPT",
    );
  });
});

describe("reportTargetFromResource", () => {
  it("delegates capability derivation to resources.ts for buckets, remote filesystems, and local disks", () => {
    expect(reportTargetFromResource("bucket", { id: "bk_1", slug: "archive", protocol: "s3", canCreateInventory: true, inventorySource: "server" }, undefined, true)).toEqual(target());
    expect(reportTargetFromResource("bucket", { id: "bk_1", slug: "archive", protocol: "s3", clientOnly: true, canCreateInventory: false, inventorySource: "client" }, undefined, true)).toMatchObject({
      reader: "client",
      canCreateInventory: false,
    });
    expect(reportTargetFromResource("filesystem", { id: "fs_1", slug: "dwd", protocol: "external", canCreateInventory: false, inventorySource: "import_only" }, undefined, true)).toMatchObject({
      kind: "filesystem",
      protocol: "external",
      reader: null,
      canCreateInventory: false,
    });
    expect(reportTargetFromResource("filesystem", { id: "fs_2", slug: "work", canCreateInventory: true, inventorySource: "server" }, undefined, true)).toMatchObject({
      kind: "filesystem",
      protocol: null,
      reader: null,
    });
  });
});
