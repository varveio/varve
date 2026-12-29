import { describe, expect, it } from "vitest";
import type { ReportFormat } from "../api/v1/reportFormats";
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

const byName = (name: string) => {
  const found = reportFormats.find((format) => format.name === name);
  if (!found) throw new Error(`missing fixture format ${name}`);
  return found;
};

const s3Inventory = byName("s3-inventory");
const s3Metadata = byName("s3-metadata");
const gcsInsights = byName("gcs-insights");
const gcsInventory = byName("gcs-inventory");
const hdfsFsimage = byName("hdfs-fsimage");
const externalListing = byName("listing");

const s3ServerTarget: ReportTarget = {
  kind: "bucket",
  protocol: "s3",
  reader: "server",
  canCreateInventory: true,
  canWrite: true,
  storageRef: "archive",
};

const gcsServerTarget: ReportTarget = {
  kind: "bucket",
  protocol: "gcs",
  reader: "server",
  canCreateInventory: true,
  canWrite: true,
  storageRef: "lake",
};

const syntheticFormat: ReportFormat = {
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
      label: "Tier",
      help: "Storage tier filter",
      class: "plain",
      required: false,
      destination: false,
      costs: false,
      writes_staging: false,
      server_settable: true,
    },
    {
      name: "acme_key",
      flag: "acme-key",
      type: "string",
      label: "Acme key file",
      help: "Local key file for Acme",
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

describe("protocol filtering", () => {
  it("shows only formats matching the target storage protocol and hides incompatible ones completely", () => {
    expect(formatsForStorage(reportFormats, { kind: "bucket", protocol: "s3" }).map((f) => f.name)).toEqual([
      "s3-inventory",
      "s3-metadata",
    ]);
    expect(formatsForStorage(reportFormats, { kind: "bucket", protocol: "gcs" }).map((f) => f.name)).toEqual([
      "gcs-insights",
      "gcs-inventory",
    ]);
    expect(formatsForStorage(reportFormats, { kind: "bucket", protocol: "azure_blob" })).toEqual([]);
    expect(formatsForStorage(reportFormats, { kind: "bucket", protocol: "vercel" })).toEqual([]);
    expect(formatsForStorage(reportFormats, { kind: "filesystem", protocol: "hdfs" }).map((f) => f.name)).toEqual([
      "hdfs-fsimage",
    ]);
    expect(formatsForStorage(reportFormats, { kind: "filesystem", protocol: "external" }).map((f) => f.name)).toEqual([
      "listing",
    ]);
    // Local disk Filesystems have protocol: null and must never match `listing` (target_protocol: null).
    expect(formatsForStorage(reportFormats, { kind: "filesystem", protocol: null })).toEqual([]);
  });

  it("never matches an external-only format against a Bucket even if its protocol is null", () => {
    expect(formatMatchesTarget(externalListing, { kind: "bucket", protocol: null })).toBe(false);
    expect(formatMatchesTarget(externalListing, { kind: "filesystem", protocol: "external" })).toBe(true);
    expect(formatMatchesTarget(externalListing, { kind: "filesystem", protocol: null })).toBe(false);
  });

  it("falls back to the first compatible format when draft.format is empty or stale", () => {
    const s3Formats = formatsForStorage(reportFormats, s3ServerTarget);
    expect(selectedReportFormat(s3Formats, { format: "" })?.name).toBe("s3-inventory");
    expect(selectedReportFormat(s3Formats, { format: "gcs-insights" })?.name).toBe("s3-inventory");
    expect(selectedReportFormat(s3Formats, { format: "s3-metadata" })?.name).toBe("s3-metadata");
  });
});

describe("execution mode gating", () => {
  it("allows server mode only when writable, server-readable, server-supported, server-available, remote, and server-settable", () => {
    expect(reportExecutionMode(s3Inventory, s3ServerTarget, {
      location: "s3://inv/manifest.json",
      options: { s3_region: "us-east-1", anonymous: true },
    })).toEqual({ mode: "server" });
  });

  it("falls back to CLI on read-only server, client reader, import-only storage, local-only format, or missing tool", () => {
    expect(serverEligibility(s3Inventory, { ...s3ServerTarget, canWrite: false })).toEqual({ eligible: false, reason: "read_only" });
    expect(serverEligibility(s3Inventory, { ...s3ServerTarget, reader: "client", canCreateInventory: false })).toEqual({ eligible: false, reason: "client_reader" });
    expect(serverEligibility(s3Inventory, { ...s3ServerTarget, reader: null, canCreateInventory: false })).toEqual({ eligible: false, reason: "import_only" });
    expect(serverEligibility(hdfsFsimage, { ...s3ServerTarget, reader: "server", canCreateInventory: true })).toEqual({ eligible: false, reason: "not_server_supported" });
    expect(serverEligibility(externalListing, { ...s3ServerTarget, reader: null, canCreateInventory: false })).toEqual({ eligible: false, reason: "import_only" });
    expect(serverEligibility(s3Metadata, s3ServerTarget)).toEqual({ eligible: false, reason: "tool_unavailable" });

    // When DuckDB is installed on the server, s3-metadata becomes eligible.
    expect(serverEligibility({ ...s3Metadata, server_available: true }, s3ServerTarget)).toEqual({ eligible: true });
  });

  it("falls back to CLI when the user picks CLI mode, sets a client-only option, or types a local path", () => {
    expect(reportExecutionMode(s3Inventory, s3ServerTarget, emptyReportDraft(), true)).toEqual({ mode: "cli", reason: "user_cli_mode" });
    expect(reportExecutionMode(s3Inventory, s3ServerTarget, {
      location: "s3://inv/manifest.json",
      options: { s3_profile: "prod" },
    })).toEqual({ mode: "cli", reason: "client_only_option" });
    expect(reportExecutionMode(gcsInsights, gcsServerTarget, {
      location: "bq://proj.ds",
      options: { staging: "gs://temp/stage" },
    })).toEqual({ mode: "cli", reason: "client_only_option" });
    // Default value on a client-only option (duckdb="duckdb") does not force CLI mode.
    expect(reportExecutionMode(s3Inventory, s3ServerTarget, {
      location: "s3://inv/manifest.json",
      options: { duckdb: "duckdb" },
    })).toEqual({ mode: "server" });

    expect(reportExecutionMode(s3Inventory, s3ServerTarget, { location: "/var/data/manifest.json", options: {} })).toEqual({ mode: "cli", reason: "local_location" });
    expect(reportExecutionMode(s3Inventory, s3ServerTarget, { location: "./manifest.json", options: {} })).toEqual({ mode: "cli", reason: "local_location" });
    expect(reportExecutionMode(s3Inventory, s3ServerTarget, { location: "C:\\reports\\manifest.json", options: {} })).toEqual({ mode: "cli", reason: "local_location" });
    // Typing the beginning of `s3://...` stays in server mode instead of flickering.
    expect(reportExecutionMode(s3Inventory, s3ServerTarget, { location: "s3", options: {} })).toEqual({ mode: "server" });
    // Formats that do not accept local paths stay in server mode so validation explains the required scheme.
    expect(reportExecutionMode(gcsInsights, gcsServerTarget, { location: "/tmp/file", options: {} })).toEqual({ mode: "server" });
  });

  it("explains clearly why DuckDB-required and local-only formats run on the CLI", () => {
    const explanation = reportCliExplanation(s3Metadata, "tool_unavailable", "bucket");
    expect(explanation).toContain("Amazon S3 Metadata");
    expect(explanation).toContain("duckdb");
    expect(explanation).toContain("not available on the server");

    expect(reportCliExplanation(hdfsFsimage, "not_server_supported", "filesystem")).toContain("local file");
    expect(reportCliExplanation(s3Inventory, "client_reader", "bucket")).toContain("client that runs a command");
  });
});

describe("auto-derived options and option partitioning", () => {
  it("omits storage-implied options (bucket, hdfs_nameservice, source_uri) while keeping non-implied required options", () => {
    expect(isAutoDerivedOption(gcsInsights, gcsInsights.options.find((o) => o.name === "bucket")!)).toBe(true);
    expect(isAutoDerivedOption(hdfsFsimage, hdfsFsimage.options.find((o) => o.name === "hdfs_nameservice")!)).toBe(true);
    expect(isAutoDerivedOption(externalListing, externalListing.options.find((o) => o.name === "source_uri")!)).toBe(true);

    expect(splitReportOptions(gcsInsights).serverRequired).toEqual([]);
    expect(splitReportOptions(gcsInsights).serverOptional.map((o) => o.name)).toEqual([
      "billing_project",
      "location",
      "max_bytes_billed",
    ]);
    expect(splitReportOptions(gcsInsights).clientOnly.map((o) => o.name)).toEqual([
      "duckdb",
      "endpoint_url",
      "gcs_credentials_file",
      "staging",
    ]);

    expect(splitReportOptions(hdfsFsimage).serverRequired).toEqual([]);
    expect(splitReportOptions(externalListing).serverRequired).toEqual([]);
    expect(splitReportOptions(syntheticFormat).serverRequired.map((o) => o.name)).toEqual(["tenant_id"]);
  });
});

describe("request serialization and validation", () => {
  it("validates required location, scheme prefix, and required options before POST", () => {
    expect(reportErrors(s3Inventory, { location: "", options: {} })).toEqual({
      location: "Manifest or directory is required.",
      options: {},
    });
    expect(reportErrors(s3Inventory, { location: "gs://wrong/manifest.json", options: {} })).toEqual({
      location: "Manifest or directory must start with s3://.",
      options: {},
    });
    expect(reportErrors(s3Inventory, { location: "s3://", options: {} })).toEqual({
      location: "Manifest or directory must start with s3://.",
      options: {},
    });
    expect(reportErrors(gcsInsights, { location: "gs://bucket/path", options: {} })).toEqual({
      location: "BigQuery dataset must start with bq://.",
      options: {},
    });
    expect(reportErrors(syntheticFormat, { location: "acme://org/snap", options: {} })).toEqual({
      options: { tenant_id: "Tenant ID is required." },
    });
    expect(hasAllowedRemoteScheme(s3Inventory, "s3://bucket/manifest.json")).toBe(true);
    expect(isLocalLocation("/tmp/manifest.json")).toBe(true);
    expect(isLocalLocation("s3://bucket/manifest.json")).toBe(false);
  });

  it("builds CreateInventoryRequest cleanly, stripping empty, default, auto-derived, and client-only options", () => {
    expect(reportRequest(s3Inventory, {
      location: "s3://inv-bucket/2026/manifest.json",
      options: {
        anonymous: false,
        mode: "auto",
        s3_region: "",
        s3_profile: "ignored-client-only",
      },
    })).toEqual({
      request: {
        report: {
          format: "s3-inventory",
          location: "s3://inv-bucket/2026/manifest.json",
        },
      },
    });

    expect(reportRequest(s3Inventory, {
      location: "s3://inv-bucket/2026/manifest.json",
      options: {
        anonymous: true,
        mode: "stream",
        s3_region: "eu-west-1",
      },
    })).toEqual({
      request: {
        report: {
          format: "s3-inventory",
          location: "s3://inv-bucket/2026/manifest.json",
          options: {
            anonymous: true,
            mode: "stream",
            s3_region: "eu-west-1",
          },
        },
      },
    });

    // GCS Insights omits auto-derived `bucket` and default `max_bytes_billed`.
    expect(reportRequest(gcsInsights, {
      location: "bq://proj.insights",
      options: {
        bucket: "should-not-send",
        max_bytes_billed: "20GiB",
        billing_project: "lab-billing",
      },
    })).toEqual({
      request: {
        report: {
          format: "gcs-insights",
          location: "bq://proj.insights",
          options: {
            billing_project: "lab-billing",
          },
        },
      },
    });
  });
});

describe("shell-quoted CLI commands (POSIX and Windows)", () => {
  it("builds clean commands omitting auto-derived and default options", () => {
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

    expect(reportImportCommand(externalListing, "dwd", {
      location: "/data/listing.parquet",
      options: { source_uri: "https://ignored", partial: true, listed_at: "2026-11-20T00:00:00Z" },
    }, "posix")).toBe(
      "varve inventory import dwd /data/listing.parquet --format listing --option listed_at=2026-11-20T00:00:00Z --option partial=true",
    );
  });

  it("quotes spaces, quotes, and hostile characters safely for POSIX and Windows shells", () => {
    expect(reportImportCommand(s3Metadata, "my archive", {
      location: "/tmp/it's here/table",
      options: { s3_profile: "team prod", seed_from: "/tmp/prior seed" },
    }, "posix")).toBe(
      "varve inventory import 'my archive' '/tmp/it'\\''s here/table' --format s3-metadata --option 's3_profile=team prod' --option 'seed_from=/tmp/prior seed'",
    );

    expect(reportImportCommand(s3Metadata, "my archive", {
      location: "C:\\data\\my table",
      options: { s3_profile: "team prod", duckdb: "C:\\tools\\duckdb.exe" },
    }, "windows")).toBe(
      'varve inventory import "my archive" "C:\\data\\my table" --format s3-metadata --option duckdb=C:\\tools\\duckdb.exe --option "s3_profile=team prod"',
    );

    // Control characters use POSIX $'...' quoting and fall back to placeholders on Windows.
    expect(reportImportCommand(hdfsFsimage, "analytics", {
      location: "/tmp/line\nbreak",
      options: {},
    }, "posix")).toBe(
      "varve inventory import analytics $'/tmp/line\\nbreak' --format hdfs-fsimage",
    );
    expect(reportImportCommand(hdfsFsimage, "analytics", {
      location: "/tmp/line\nbreak",
      options: { hdfs_version_file: "$HOME/VERSION" },
    }, "windows")).toBe(
      "varve inventory import analytics LOCATION --format hdfs-fsimage --option hdfs_version_file=HDFS_VERSION_FILE",
    );
  });

  it("uses placeholders for missing storage, location, and required non-implied options", () => {
    expect(reportImportCommand(syntheticFormat, "", emptyReportDraft(), "posix", "SLUG")).toBe(
      "varve inventory import SLUG LOCATION --format acme-snapshot --option tenant_id=TENANT_ID",
    );
  });
});

describe("reportTargetFromResource", () => {
  it("maps StorageResource capabilities cleanly for server buckets, client buckets, HDFS, external, and local disks", () => {
    expect(reportTargetFromResource("bucket", { id: "bk_1", slug: "archive", protocol: "s3", canCreateInventory: true, inventorySource: "server" }, undefined, true)).toEqual({
      kind: "bucket",
      protocol: "s3",
      reader: "server",
      canCreateInventory: true,
      canWrite: true,
      storageRef: "archive",
    });

    expect(reportTargetFromResource("bucket", { id: "bk_1", slug: "archive", protocol: "s3", clientOnly: true, canCreateInventory: false, inventorySource: "client" }, undefined, true)).toMatchObject({
      protocol: "s3",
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
      storageRef: "work",
    });
  });
});
