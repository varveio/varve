import type { components } from "./wire";

export const FIXTURE_CLOCK = "2026-08-26T17:00:00Z";

type BucketPage = components["schemas"]["BucketPage"];
type Capabilities = components["schemas"]["Capabilities"];
type FacetValue = components["schemas"]["FacetValue"];
type FilesystemPage = components["schemas"]["FilesystemPage"];
type RecordMachine = components["schemas"]["RecordMachine"];
type PathRow = components["schemas"]["PathRow"];
type StorageQueryResult = components["schemas"]["StorageQueryResult"];
type TagKeyListResponse = components["schemas"]["TagKeyListResponse"];

export type RecordFixture = {
  capabilities: Capabilities;
  facetResponses: Record<string, StorageQueryResult>;
  filesystems: FilesystemPage;
  /** machine is this record's own machine, for fixtures that advertise `machine.name`. */
  machine?: RecordMachine;
  queryResponse: StorageQueryResult;
  storageQueryResponses: Record<string, StorageQueryResult>;
  tagKeysResponse: TagKeyListResponse;
  buckets: BucketPage;
};

type RowOptions = {
  description?: string | null;
  ephemeral?: boolean;
  kind?: PathRow["kind"];
  observedAt?: string | null;
  path?: string;
  project?: string;
  registeredAt?: string | null;
  tags?: Record<string, string>;
  tagKind?: string;
};

type FixtureOptions = {
  filesystemCount?: number;
  includeFacets?: boolean;
  includeRegisteredAt?: boolean;
  longSlug?: boolean;
  /** machines places each Filesystem by index on another machine of that name; a missing entry or null is this machine. */
  machines?: Array<string | null>;
  /**
   * machineName is this record's own machine name; giving it advertises `machine.name`. Null is
   * a record whose own machine does not exist yet, so every Filesystem is on another machine.
   */
  machineName?: string | null;
  rows: PathRow[];
};

/** OWN_MACHINE_ID is the fixture record's own machine. */
export const OWN_MACHINE_ID = "mch_00000000000000000000";

/** OWN_MACHINE_NAME names the own machine of a fixture that does not advertise `machine.name`. */
const OWN_MACHINE_NAME = "fixture-host";

/** otherMachineID is a stable ID for another machine, from its name. */
function otherMachineID(name: string) {
  let hash = 0;
  for (const character of name) hash = (hash * 31 + character.charCodeAt(0)) % 1_000_000_000;
  return `mch_${String(hash).padStart(19, "1")}0`;
}

/** machineOf is a Filesystem's parent: the named other machine, or else the record's own. */
function machineOf(other: string | null | undefined, ownName: string | null | undefined) {
  return other ? { id: otherMachineID(other), name: other } : { id: OWN_MACHINE_ID, name: ownName ?? OWN_MACHINE_NAME };
}

function filesystemID(index: number) {
  return `fs_${String(index).padStart(19, "0")}0`;
}

function filesystemSlug(index: number, count: number, longSlug: boolean) {
  if (longSlug && count > 1 && index === count - 1) return `machine-${"s".repeat(92)}`;
  return `machine-${String(index + 1).padStart(2, "0")}`;
}

function dateMinutesAgo(minutes: number) {
  return new Date(Date.parse(FIXTURE_CLOCK) - minutes * 60_000).toISOString();
}

function stats(index: number): NonNullable<PathRow["stats"]> {
  return {
    bytes: (index + 1) * 4_096,
    count: (index % 23) + 1,
    modified_at: dateMinutesAgo(30 + index),
  };
}

export function row(index: number, options: RowOptions = {}): PathRow {
  const kind = options.kind === undefined ? "directory" : options.kind;
  const observedAt = options.observedAt === undefined ? dateMinutesAgo(20 + index) : options.observedAt;
  const observed = kind !== null;
  const path = options.path ?? `project-${String(index % 14 + 1).padStart(2, "0")}/kind-${String(index % 10 + 1).padStart(2, "0")}/entry-${String(index + 1).padStart(3, "0")}`;
  const lifecycle = options.ephemeral ? "ephemeral" : "durable";

  return {
    storage_id: filesystemID(index % 6),
    path,
    registered: true,
    registered_at: options.registeredAt === undefined ? dateMinutesAgo(10 + index) : options.registeredAt,
    description: options.description === undefined ? `Synthetic record entry ${String(index + 1).padStart(3, "0")}` : options.description,
    attributes: {},
    tags: {
      project: { value: options.project ?? `project-${String(index % 14 + 1).padStart(2, "0")}`, inherited_from: null },
      kind: { value: options.tagKind ?? `kind-${String(index % 10 + 1).padStart(2, "0")}`, inherited_from: null },
      lifecycle: { value: lifecycle, inherited_from: null },
      ...Object.fromEntries(Object.entries(options.tags ?? {}).map(([key, value]) => [key, { value, inherited_from: null }])),
    },
    kind,
    exact: null,
    coverage: observed ? index % 17 === 0 ? "truncated" : "full" : null,
    stats: observed ? stats(index) : null,
    observed_at: observed ? observedAt : null,
    current_through: observed ? observedAt : null,
    observation_source: observed ? "live" : null,
    observation_run: null,
    exclusions: observed && index % 17 === 0 ? { permission_denied: 0, nested_mount: 0, symlink: 0, budget: 1, io_error: 0 } : null,
  };
}

export function rootRow(index = 0): PathRow {
  return {
    ...row(index, { path: "", description: null, registeredAt: "2026-08-01T00:00:00Z" }),
    tags: {},
  };
}

function facetValues(rows: PathRow[], key: string): FacetValue[] {
  const values = new Map<string | null, PathRow[]>();
  for (const item of rows) {
    const value = item.tags?.[key]?.value ?? null;
    values.set(value, [...(values.get(value) ?? []), item]);
  }

  return [...values.entries()]
    .map(([value, items]) => {
      const observed = items.filter((item) => item.kind !== null);
      const timestamps = observed.flatMap((item) => item.observed_at ? [item.observed_at] : []).sort();
      return {
        value,
        registered_count: items.length,
        stats: {
          bytes: observed.reduce((total, item) => total + (item.stats?.bytes ?? item.exact?.bytes ?? 0), 0),
          count: observed.reduce((total, item) => total + (item.stats?.count ?? 0), 0),
          modified_at: observed.map((item) => item.stats?.modified_at ?? item.exact?.modified_at).filter((time): time is string => time !== null && time !== undefined).sort().at(-1) ?? null,
        },
        truncated_count: items.filter((item) => item.coverage === "truncated").length,
        unobserved_count: items.filter((item) => item.kind === null).length,
        oldest_observed_at: timestamps.at(0) ?? null,
        newest_observed_at: timestamps.at(-1) ?? null,
      };
    })
    .sort((left, right) => right.registered_count - left.registered_count || (left.value === null ? 1 : right.value === null ? -1 : left.value.localeCompare(right.value)));
}

export function fixture({ filesystemCount = 0, includeFacets = true, includeRegisteredAt = true, longSlug = false, machines = [], machineName, rows }: FixtureOptions): RecordFixture {
  const fixtureRows = filesystemCount === 0 ? rows : rows.map((item, index) => ({
    ...item,
    storage_id: filesystemID(index % filesystemCount),
  }));
  const filesystems: FilesystemPage = {
    items: Array.from({ length: filesystemCount }, (_, index) => ({
      id: filesystemID(index),
      slug: filesystemSlug(index, filesystemCount, longSlug),
      locator: `file:///synthetic/machine-${String(index + 1).padStart(2, "0")}`,
      machine: machineOf(machines[index], machineName),
      marker_expected: false,
      boot_volume_group: null,
      live_listing: true,
      created_at: "2026-08-01T00:00:00Z",
      updated_at: FIXTURE_CLOCK,
    })),
    total: filesystemCount,
    next_cursor: null,
  };
  const buckets: BucketPage = { items: [], total: 0, next_cursor: null };
  const tagKeys = [...new Set(fixtureRows.flatMap((item) => Object.entries(item.tags ?? {}).filter(([, tag]) => tag.inherited_from === null).map(([key]) => key)))];
  const tagKeysResponse: TagKeyListResponse = {
    items: tagKeys.map((key) => ({ key, registered_count: fixtureRows.filter((item) => item.tags?.[key]?.inherited_from === null).length })),
  };
  const queryResponse: StorageQueryResult = { items: fixtureRows, total: fixtureRows.length, next_cursor: null };
  const facetResponses = includeFacets ? Object.fromEntries(tagKeysResponse.items.map(({ key }) => {
    const dimension = `tag.${key}`;
    return [dimension, {
      items: [],
      total: 0,
      next_cursor: null,
      facets: { [dimension]: facetValues(fixtureRows, key) },
      facet_metadata: { [dimension]: { total_values: facetValues(fixtureRows, key).length } },
    } satisfies StorageQueryResult];
  })) : {};
  const storageQueryResponses = Object.fromEntries(filesystems.items.map((item) => [item.id, {
    items: [],
    total: fixtureRows.filter((row) => row.storage_id === item.id).length,
    next_cursor: null,
  } satisfies StorageQueryResult]));

  return {
    capabilities: {
      api_version: "0.2",
      implementation: { name: "varve", version: "fixture", commit: "synthetic" },
      capabilities: ["record.home", "inventories.all", "paths.sparse", "children", "filesystems.read", "buckets.read", ...(includeFacets ? ["tags.effective-read", "tags.facets", "query.direct_tags"] : []), ...(includeRegisteredAt ? ["query.registered_at"] : []), ...(machineName === undefined ? [] : ["machine.name"])],
    },
    facetResponses,
    filesystems,
    ...(machineName === undefined ? {} : { machine: machineName === null ? { id: null, name: null } : { id: OWN_MACHINE_ID, name: machineName } }),
    queryResponse,
    storageQueryResponses,
    tagKeysResponse,
    buckets,
  };
}

export function matureRows(rowCount = 205, ephemeralCount = 68, neverObservedCount = 4, projectCount = 14, kindCount = 10): PathRow[] {
  return Array.from({ length: rowCount }, (_, index) => row(index, {
    ephemeral: index < ephemeralCount,
    kind: index >= rowCount - neverObservedCount ? null : undefined,
    path: index === 0 ? "catalog" : index === 6 ? "catalog/segment-001" : undefined,
    project: `project-${String(index % projectCount + 1).padStart(2, "0")}`,
    registeredAt: index % 9 === 0 ? null : dateMinutesAgo(10 + index),
    tagKind: `kind-${String(index % kindCount + 1).padStart(2, "0")}`,
  }));
}

export function matureFixture(options: { ephemeralCount?: number; filesystemCount?: number; kindCount?: number; neverObservedCount?: number; projectCount?: number; rowCount?: number } = {}) {
  return fixture({
    filesystemCount: options.filesystemCount ?? 6,
    longSlug: true,
    rows: matureRows(options.rowCount ?? 205, options.ephemeralCount ?? 68, options.neverObservedCount ?? 4, options.projectCount ?? 14, options.kindCount ?? 10),
  });
}
