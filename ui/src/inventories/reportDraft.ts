import type { CreateInventoryRequest } from "../api/v1/inventories";
import type { ReportFormat, ReportFormatOption } from "../api/v1/reportFormats";
import type { Storage } from "../api/v1/storage";
import type { StorageResource } from "../explorer/StorageExplorer";
import { commandWord } from "../storage/bucketDraft";
import { clientSystem, shellWord, type ShellSystem } from "../storage/marker";
import { resourceCapabilities } from "../storage/resources";
import type { StorageKind } from "./model";

/** ReportOptionValues holds option values typed into a report import form, keyed by option name. */
export type ReportOptionValues = Record<string, string | boolean>;

/** ReportDraft is a native provider report import as typed into the UI; values are never trimmed. */
export type ReportDraft = {
  /** Format identifier from `listReportFormats`, empty to default to the first compatible format. */
  format: string;
  /** Source location as typed (remote URI or local path). */
  location: string;
  /** Format-specific options by name; absent or empty means the option's default. */
  options: ReportOptionValues;
};

/** ReportErrors holds client-side validation messages for a server-side report conversion request. */
export type ReportErrors = {
  location?: string;
  options: Record<string, string>;
};

/** ReportTarget describes the target storage capabilities that gate report compatibility and execution mode. */
export type ReportTarget = {
  kind: StorageKind;
  /** Canonical protocol name (`s3`, `gcs`, `hdfs`, `external`, ...), or null for a local disk Filesystem. */
  protocol: string | null;
  /** Effective reader for this session: `"server"`, `"client"`, or `null` (import-only / local disk). */
  reader: "server" | "client" | null;
  /** Whether this server can create an inventory for the storage. */
  canCreateInventory: boolean;
  /** Whether this server accepts writes (`useCanWrite`). */
  canWrite: boolean;
  /** Storage slug or ID placed into CLI commands. */
  storageRef: string;
};

/** ReportCliReason names why a report conversion runs from the command line instead of the browser form. */
export type ReportCliReason =
  | "read_only"
  | "client_reader"
  | "import_only"
  | "not_server_supported"
  | "tool_unavailable"
  | "local_location"
  | "client_only_option"
  | "user_cli_mode";

/** ReportMode says whether a report conversion submits to the server or emits a CLI command. */
export type ReportMode =
  | { mode: "server" }
  | { mode: "cli"; reason: ReportCliReason };

/**
 * Legacy fallback for storage-implied options before servers populate `option.derived_from_storage`.
 * Keyed by exact `(format.name, option.name)` pair so future formats on the same protocol with a
 * non-derived option of the same name are never hidden.
 */
const LEGACY_IMPLIED_OPTIONS: Readonly<Record<string, ReadonlySet<string>>> = {
  "gcs-insights": new Set(["bucket"]),
  "hdfs-fsimage": new Set(["hdfs_nameservice"]),
  listing: new Set(["source_uri"]),
};

const VALID_OPTION_NAME = /^[a-z0-9_]+$/;

/** emptyReportDraft returns a clean report draft. */
export function emptyReportDraft(format = ""): ReportDraft {
  return { format, location: "", options: {} };
}

/**
 * reportTargetFromResource builds a ReportTarget using the single capability derivation in
 * `storage/resources.ts`.
 */
export function reportTargetFromResource(
  kind: StorageKind,
  resource: Pick<StorageResource, "id" | "slug" | "protocol" | "provider" | "clientOnly" | "canCreateInventory" | "inventorySource">,
  storage: Pick<Storage, "protocol" | "reader" | "filesystem"> | undefined,
  canWrite: boolean,
): ReportTarget {
  return {
    kind,
    ...resourceCapabilities(kind, resource, storage),
    canWrite,
    storageRef: resource.slug ?? resource.id,
  };
}

/**
 * formatMatchesTarget reports whether `format` can be imported into `target`.
 * A format with `target_protocol === null` targets an external Filesystem (`protocol === "external"`),
 * never a local disk Filesystem (`protocol === null`).
 */
export function formatMatchesTarget(format: ReportFormat, target: Pick<ReportTarget, "kind" | "protocol">): boolean {
  if (format.target_protocol === null) {
    return target.kind === "filesystem" && target.protocol === "external";
  }
  return target.protocol !== null && target.protocol === format.target_protocol;
}

/** formatsForStorage returns the report formats compatible with `target`, hiding incompatible ones completely. */
export function formatsForStorage(formats: readonly ReportFormat[] | undefined, target: Pick<ReportTarget, "kind" | "protocol">): ReportFormat[] {
  return (formats ?? []).filter((format) => formatMatchesTarget(format, target));
}

/** selectedReportFormat resolves the chosen format from compatible formats, defaulting to the first. */
export function selectedReportFormat(formats: readonly ReportFormat[], draft: Pick<ReportDraft, "format">): ReportFormat | undefined {
  return formats.find((format) => format.name === draft.format) ?? formats[0];
}

/**
 * isAutoDerivedOption reports whether Varve derives `option` from the target storage automatically.
 * Prefers the server-advertised `derived_from_storage` boolean when present and falls back only to
 * the exact legacy `(format.name, option.name)` pairs.
 */
export function isAutoDerivedOption(format: ReportFormat, option: ReportFormatOption): boolean {
  const withDerived = option as ReportFormatOption & { derived_from_storage?: boolean };
  if (typeof withDerived.derived_from_storage === "boolean") {
    return withDerived.derived_from_storage;
  }
  return LEGACY_IMPLIED_OPTIONS[format.name]?.has(option.name) ?? false;
}

/**
 * splitReportOptions partitions a format's user-facing options (omitting storage-implied ones) into
 * required server options, optional server options, and command-line-only options.
 */
export function splitReportOptions(format: ReportFormat) {
  const userOptions = format.options.filter((option) => !isAutoDerivedOption(format, option));
  return {
    serverRequired: userOptions.filter((option) => option.server_settable && option.required),
    serverOptional: userOptions.filter((option) => option.server_settable && !option.required),
    clientOnly: userOptions.filter((option) => !option.server_settable),
  };
}

/** isDefaultOptionValue reports whether `value` is unset, empty, or identical to the option's default. */
export function isDefaultOptionValue(option: ReportFormatOption, value: string | boolean | undefined): boolean {
  if (value === undefined || value === "") return true;
  if (option.default !== undefined && String(value) === option.default) return true;
  if (option.type === "bool" && option.default === undefined && value === false) return true;
  return false;
}

/**
 * isLocalLocation reports whether `location` looks like a local filesystem path rather than a
 * remote URI. Plain incomplete text without a leading path prefix is left for scheme validation so
 * typing a remote URI such as `s3://...` never flickers into CLI mode mid-keystroke.
 */
export function isLocalLocation(location: string): boolean {
  if (!location || location.includes("://")) return false;
  return /^(\/|\.\.?\/|~\/|\\\\|[A-Za-z]:[\\/])/.test(location);
}

/**
 * hasAllowedRemoteScheme reports whether `location` has a permitted remote scheme, a non-empty
 * authority without userinfo (`@`), and no query (`?`), fragment (`#`), or control characters —
 * matching the browser bridge's admission rules.
 */
export function hasAllowedRemoteScheme(format: ReportFormat, location: string): boolean {
  const separator = location.indexOf("://");
  if (separator < 0) return false;
  const scheme = location.slice(0, separator);
  if (!format.location.schemes.includes(scheme)) return false;
  const rest = location.slice(separator + 3);
  const slash = rest.indexOf("/");
  const authority = slash === -1 ? rest : rest.slice(0, slash);
  if (authority === "" || authority.includes("@")) return false;
  if (location.includes("?") || location.includes("#") || /\p{Cc}/u.test(location)) return false;
  return true;
}

/**
 * serverEligibility checks runtime capabilities (server write access, storage reader, format
 * server support and tool availability) independent of what the user has typed so far.
 */
export function serverEligibility(
  format: ReportFormat,
  target: Pick<ReportTarget, "canWrite" | "reader" | "canCreateInventory">,
): { eligible: true } | { eligible: false; reason: ReportCliReason } {
  if (!target.canWrite) return { eligible: false, reason: "read_only" };
  if (target.reader === "client") return { eligible: false, reason: "client_reader" };
  if (target.reader === null || !target.canCreateInventory) return { eligible: false, reason: "import_only" };
  if (!format.server_supported) return { eligible: false, reason: "not_server_supported" };
  if (!format.server_available) return { eligible: false, reason: "tool_unavailable" };
  return { eligible: true };
}

/**
 * reportExecutionMode decides whether converting `format` for `target` with `draft` can run on the
 * server or must fall back to the CLI command.
 */
export function reportExecutionMode(
  format: ReportFormat,
  target: Pick<ReportTarget, "canWrite" | "reader" | "canCreateInventory">,
  draft: Pick<ReportDraft, "location" | "options">,
  forceCli = false,
): ReportMode {
  const base = serverEligibility(format, target);
  if (!base.eligible) return { mode: "cli", reason: base.reason };
  if (forceCli) return { mode: "cli", reason: "user_cli_mode" };

  const hasClientOnlyOption = format.options.some(
    (option) => !isAutoDerivedOption(format, option) && !option.server_settable && !isDefaultOptionValue(option, draft.options[option.name]),
  );
  if (hasClientOnlyOption) return { mode: "cli", reason: "client_only_option" };
  if (format.location.accepts_local_path && isLocalLocation(draft.location)) return { mode: "cli", reason: "local_location" };

  return { mode: "server" };
}

/** reportErrors validates a server-side report conversion draft before POSTing `createInventory`. */
export function reportErrors(format: ReportFormat, draft: Pick<ReportDraft, "location" | "options">): ReportErrors | undefined {
  const errors: ReportErrors = { options: {} };
  if (!draft.location) {
    errors.location = `${format.location.label} is required.`;
  } else if (!hasAllowedRemoteScheme(format, draft.location)) {
    const schemes = format.location.schemes.map((scheme) => `${scheme}://`).join(" or ");
    errors.location = schemes
      ? `${format.location.label} must start with ${schemes} without credentials, query parameters or fragments.`
      : `${format.location.label} cannot be read from the server.`;
  }

  for (const option of format.options) {
    if (isAutoDerivedOption(format, option) || !option.server_settable) continue;
    const value = draft.options[option.name];
    if (option.required && (value === undefined || value === "")) {
      errors.options[option.name] = `${option.label} is required.`;
      continue;
    }
    if (option.type === "enum" && option.values && value !== undefined && value !== "" && !option.values.includes(String(value))) {
      errors.options[option.name] = `${option.label} is not valid.`;
    }
  }

  return errors.location || Object.keys(errors.options).length > 0 ? errors : undefined;
}

/**
 * reportRequest builds the `CreateInventoryRequest` body for a server-side report conversion,
 * stripping empty, default, non-server-settable, and auto-derived options.
 */
export function reportRequest(
  format: ReportFormat,
  draft: Pick<ReportDraft, "location" | "options">,
): { request: CreateInventoryRequest } | { errors: ReportErrors } {
  const errors = reportErrors(format, draft);
  if (errors) return { errors };

  const options: Record<string, string | boolean> = {};
  for (const option of format.options) {
    if (isAutoDerivedOption(format, option) || !option.server_settable) continue;
    const value = draft.options[option.name];
    if (isDefaultOptionValue(option, value)) continue;
    options[option.name] = option.type === "bool" ? Boolean(value) : String(value);
  }

  return {
    request: {
      report: {
        format: format.name,
        location: draft.location,
        ...(Object.keys(options).length > 0 ? { options } : {}),
      },
    },
  };
}

/**
 * reportImportCommand builds a safely shell-quoted `varve inventory import` command for `format`,
 * omitting storage-implied options that Varve derives automatically, stripping empty/default
 * options, rejecting invalid option names, and quoting every pair through `shellWord`.
 */
export function reportImportCommand(
  format: ReportFormat,
  storageRef: string,
  draft: Pick<ReportDraft, "location" | "options">,
  system: ShellSystem = clientSystem() ?? "posix",
  missingStorage = "STORAGE",
): string {
  const words = [
    "varve inventory import",
    commandWord(storageRef, missingStorage, system),
    commandWord(draft.location, "LOCATION", system),
    "--format",
    commandWord(format.name, "FORMAT", system),
  ];

  for (const option of format.options) {
    if (isAutoDerivedOption(format, option)) continue;
    if (!VALID_OPTION_NAME.test(option.name)) continue;

    const placeholderPair = shellWord(`${option.name}=${option.name.toUpperCase()}`, system);
    const value = draft.options[option.name];
    if (isDefaultOptionValue(option, value)) {
      if (option.required && placeholderPair) {
        words.push("--option", placeholderPair);
      }
      continue;
    }
    const serialized = typeof value === "boolean" ? (value ? "true" : "false") : String(value);
    const quoted = shellWord(`${option.name}=${serialized}`, system) ?? placeholderPair;
    if (quoted) {
      words.push("--option", quoted);
    }
  }

  return words.join(" ");
}

/**
 * reportCliExplanation returns a clear, human-readable sentence explaining why the report runs on
 * the CLI. Pass `deferred: true` when the storage is not yet saved (so no command is shown yet).
 */
export function reportCliExplanation(
  format: ReportFormat,
  reason: ReportCliReason,
  kind: StorageKind,
  { deferred = false }: { deferred?: boolean } = {},
): string {
  const deferTail = "Add the bucket first, then import the report from its Inventories page using its recorded slug.";
  switch (reason) {
    case "tool_unavailable":
      if (format.tool.name) {
        const note = format.tool.note ? ` ${format.tool.note}` : "";
        return deferred
          ? `This server cannot convert ${format.label} reports because ${format.tool.name} is not available on the server.${note} Add the bucket first, then run the command from its Inventories page on a machine with ${format.tool.name} installed to convert locally and upload to the server.`
          : `This server cannot convert ${format.label} reports because ${format.tool.name} is not available on the server.${note} Run this on a machine with ${format.tool.name} installed to convert locally and upload to the server:`;
      }
      return deferred
        ? `This server cannot convert ${format.label} reports right now. ${deferTail}`
        : `This server cannot convert ${format.label} reports right now. Run this in a terminal:`;
    case "not_server_supported":
      return deferred
        ? `${format.label} reports are converted from the command line. ${deferTail}`
        : format.location.local_only
        ? `${format.label} reads a local file, so Varve converts it from the command line. Run this in a terminal:`
        : `${format.label} reports are converted from the command line. Run this in a terminal:`;
    case "client_reader":
      return deferred
        ? `This ${kind === "bucket" ? "bucket" : "filesystem"} is read by the client that runs a command, so Varve cannot convert reports on the server. ${deferTail}`
        : `This ${kind === "bucket" ? "bucket" : "filesystem"} is read by the client that runs a command, so Varve cannot convert reports on the server. Run this in a terminal:`;
    case "import_only":
      return deferred
        ? `This storage is import-only, so Varve converts reports from the command line. ${deferTail}`
        : "This storage is import-only, so Varve converts reports from the command line. Run this in a terminal:";
    case "local_location":
      return deferred
        ? `The server cannot read a local path. ${deferTail}`
        : "The server cannot read a local path. Run this in a terminal on the machine that holds the report:";
    case "client_only_option":
      return deferred
        ? `A browser session cannot send local paths, endpoints, staging prefixes or named credentials. ${deferTail}`
        : "A browser session cannot send local paths, endpoints, staging prefixes or named credentials. Run this in a terminal:";
    case "read_only":
      return deferred
        ? `This server is read-only. ${deferTail}`
        : "This server is read-only. Run this in a terminal against a writable record:";
    case "user_cli_mode":
      return deferred
        ? deferTail
        : "Run this in a terminal that uses the same Varve record:";
  }
}
