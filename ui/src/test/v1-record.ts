import { vi } from "vitest";
import type { Machine } from "../api/v1/machines";
import type { Path } from "../api/v1/paths";
import type { PathQuery, PathQueryResult } from "../api/v1/query";
import { type Storage } from "../api/v1/storage";
import type { components } from "../api/v1.gen";
import { readsAutomatic, termValues, tokenizeQuery } from "../record/query";
import { archive, devbox, Failure, labbox, page, storyAnswers, work } from "./v1";

type PathGroup = components["schemas"]["PathGroup"];

/** lab is a Filesystem of labbox, the record's other machine. */
export const lab = {
  ...work,
  id: "fs_d6jc2s8fctc5g3p2m7k0",
  slug: "lab",
  uri: "file:///srv/lab",
  description: null,
  tags: {},
  filesystem: { machine_id: labbox.id, path: "/srv/lab", marker_required: false, boot_volume_group: null },
} satisfies Storage;

const machines = [devbox, { ...labbox, filesystem_count: 1 }] satisfies Machine[];

const unobserved = { observation: null };

/** registered makes a registered path, with its tags set on itself unless `inherited` names where. */
export function registered(storage: Storage, path: string, fields: Partial<Path> & { inherited?: Record<string, { value: string; from: string }> } = {}): Path {
  const { inherited = {}, ...rest } = fields;
  const tags = rest.tags ?? {};
  const effective = {
    ...Object.fromEntries(Object.entries(inherited).map(([key, tag]) => [key, { value: tag.value, inherited: true, inherited_from: tag.from }])),
    ...Object.fromEntries(Object.entries(tags).map(([key, value]) => [key, { value, inherited: false, inherited_from: null }])),
  };

  return {
    storage_id: storage.id,
    path,
    registered_at: "2026-11-18T10:02:11.482019334Z",
    updated_at: "2026-11-18T10:02:11.482019334Z",
    description: null,
    attributes: {},
    registration_method: "manual",
    ...unobserved,
    ...rest,
    tags,
    effective_tags: effective,
  };
}

type Observation = components["schemas"]["Observation"];

/** directory is what a full refresh of a folder found. */
export function directory(sizeBytes: number, fileCount: number): Observation {
  return {
    observed_at: "2026-11-25T16:48:41.192735911Z", current_through: "2026-11-25T16:48:41.192735911Z",
    source: "live",
    inventory_id: null,
    kind: "directory",
    coverage: "full",
    entry: null,
    subtree: { file_count: fileCount, size_bytes: sizeBytes, allocated_bytes: sizeBytes, unsized_files: 0, unmeasured_entries: 0, last_modified_at: "2026-11-24T22:15:03.000000000Z" },
    exclusions: { permission_denied: 0, nested_mount: 0, symlink: 0, over_budget: 0, io_error: 0 },
  };
}

/** recordStory is the record page's story: four registered paths on three storages of two machines. */
export const recordStory = [
  registered(work, "atlas", { description: "Atlas: retrieval experiments", tags: { project: "atlas", kind: "run" }, observation: directory(214748364800, 5310) }),
  registered(work, "atlas/runs/42", { tags: { kind: "checkpoint" }, inherited: { project: { value: "atlas", from: "atlas" } }, registered_at: "2026-11-20T09:00:00.000000000Z" }),
  registered(archive, "atlas/2026/", { tags: { project: "atlas", kind: "run" }, observation: directory(8246337208, 310) }),
  registered(lab, "scratch", { tags: { project: "beta" }, observation: { ...directory(0, 0), kind: "absent", subtree: null, exclusions: null } }),
];

function effective(path: Path, key: string) {
  return path.effective_tags[key]?.value ?? null;
}

function observationStatus(path: Path) {
  if (!path.observation || !("kind" in path.observation)) return "never";
  if (path.observation.kind === "absent") return "absent";
  return path.observation.coverage;
}

function sizeOf(path: Path) {
  const observation = path.observation && "kind" in path.observation ? path.observation : null;
  const subtree = observation?.subtree && "size_bytes" in observation.subtree ? observation.subtree : null;
  return subtree?.size_bytes ?? null;
}

/** unsizedOf is how many files of no recorded length a path's measurement leaves out. */
function unsizedOf(path: Path) {
  const observation = path.observation && "kind" in path.observation ? path.observation : null;
  return observation?.subtree?.unsized_files ?? 0;
}

/**
 * lowered is a query's free text, tag values, direct tag values, missing tags, refresh states and
 * registration methods, the parts the fake applies; it ignores every other condition.
 */
function lowered(query: string | undefined) {
  const result = { terms: [] as string[], tags: {} as Record<string, string[]>, direct: {} as Record<string, string[]>, missing: [] as string[], refresh: undefined as string[] | undefined, automatic: undefined as boolean[] | undefined };
  for (const token of tokenizeQuery(query ?? "").tokens) {
    if (token.kind === "word") result.terms.push(token.text);
    if (token.kind !== "term" || token.on === "attribute") continue;
    const values = token.negated ? undefined : termValues(token.match);
    if (token.on === "builtin") {
      if (token.key === "refresh") result.refresh = values;
      if (token.key === "automatic") result.automatic = values?.map((value) => value === "true");
      continue;
    }
    if (token.negated && token.match === "*" && !token.direct) result.missing.push(token.key);
    if (values) (token.direct ? result.direct : result.tags)[token.key] = values;
  }
  return result;
}

/** matching applies the filter the record page sends, as the contract defines it. */
function matching(paths: Path[], storage: Storage[], filter: NonNullable<PathQuery["filter"]> = {}) {
  // Every query leaves the automatic registrations out unless it asks for them.
  const automaticToo = Boolean(filter.include_automatic) || readsAutomatic(filter.query ?? "");
  const query = lowered(filter.query);
  const machineStorage = filter.machine ? storage.filter((item) => item.filesystem?.machine_id === filter.machine?.id).map((item) => item.id) : undefined;
  return paths.filter((path) => {
    if (filter.storage_ids && !filter.storage_ids.includes(path.storage_id)) return false;
    if (machineStorage && !machineStorage.includes(path.storage_id)) return false;
    if (filter.under_path && path.path !== filter.under_path && !path.path.startsWith(`${filter.under_path}/`)) return false;
    if (filter.strictly_under && path.path === filter.under_path) return false;
    if (!automaticToo && path.registration_method !== "manual") return false;
    if (!query.terms.every((term) => `${path.path} ${path.description ?? ""}`.toLowerCase().includes(term.toLowerCase()))) return false;
    if (query.missing.some((key) => effective(path, key) !== null)) return false;
    if (query.refresh && !query.refresh.includes(observationStatus(path))) return false;
    if (query.automatic && !query.automatic.includes(path.registration_method !== "manual")) return false;
    if (Object.entries(query.tags).some(([key, values]) => !values.includes(effective(path, key) ?? ""))) return false;
    return Object.entries(query.direct).every(([key, values]) => values.includes(path.tags[key] ?? ""));
  });
}

/** groupOf counts one key's values among the matching paths: a path count each, the sizes of the measured ones. */
function groupOf(paths: Path[], key: string, sort: PathQuery["group_sort"], limit: number): PathGroup {
  const values = new Map<string | null, Path[]>();
  for (const path of paths) values.set(effective(path, key), [...(values.get(effective(path, key)) ?? []), path]);
  const counted = [...values].map(([value, members]) => ({
    value,
    path_count: members.length,
    file_count: 0,
    size_bytes: members.reduce((sum, member) => sum + (sizeOf(member) ?? 0), 0),
    allocated_bytes: null,
    unsized_files: members.reduce((sum, member) => sum + unsizedOf(member), 0),
    unmeasured_entries: 0,
    size_unknown_count: members.filter((member) => !member.observation).length,
    allocation_unknown_count: members.length,
    estimated_storage_cost: null,
    cost_unknown_count: members.length,
    last_modified_at: null,
    unobserved_count: members.filter((member) => !member.observation).length,
    without_stored_totals_count: 0,
    totals_in_ancestor_count: 0,
    truncated_count: 0,
    oldest_observed_at: null,
    newest_observed_at: null,
  }));
  counted.sort((left, right) => (sort === "file_size" ? right.size_bytes - left.size_bytes : right.path_count - left.path_count) || String(left.value).localeCompare(String(right.value)));

  return { basis: "subtree", storages: [], overlaps: false, total_values: counted.length, values: counted.slice(0, limit) };
}

/** above says whether registered path `a` is above `b` in one storage of `kind` (spec/api/wire-rules.md, "Above and under"). */
function above(kind: Storage["kind"], a: string, b: string) {
  if (a === "") return b !== "";
  return kind === "bucket" ? a.endsWith("/") && b.startsWith(a) && b.length > a.length : b.startsWith(`${a}/`);
}

/** listedPaths answers listPaths: one storage's paths at or under `under_path`, with `nearest_descendants` the first on each branch, a page at a time. */
function listedPaths(paths: Path[], storage: Storage | undefined, parameters: URLSearchParams, pageSize?: number) {
  const under = parameters.get("under_path") ?? "";
  const own = paths.filter((path) => path.storage_id === storage?.id && (path.path === under || above(storage.kind, under, path.path)))
    .sort((left, right) => left.path < right.path ? -1 : left.path > right.path ? 1 : 0);
  const selected = parameters.get("nearest_descendants") === "true"
    ? own.filter((path) => path.path !== under).filter((path, _, rest) => !rest.some((other) => above(storage!.kind, other.path, path.path)))
    : own;
  const start = Number(parameters.get("cursor")?.slice("c-".length) ?? 0);
  const size = pageSize ?? Number(parameters.get("limit") ?? 100);
  return { items: selected.slice(start, start + size), total: selected.length, next_cursor: start + size < selected.length ? `c-${start + size}` : null };
}

/**
 * RecordAPIOptions changes the fake: a smaller page, a failed query, another storage list, a
 * read-only server (storyAnswers), or more answers.
 */
export type RecordAPIOptions = { answers?: Record<string, unknown>; pageSize?: number; queryFailure?: Failure; readOnly?: boolean; storage?: Storage[] };

/**
 * fakeRecordAPI answers the record page's reads from `paths`: queryPaths by applying its filter,
 * sorting by path or size and paging with a cursor, and grouping by a key; listPaths with
 * `under_path` and `nearest_descendants`; listTagKeys from the
 * keys set; the storage, machine and record reads from the contract's story. `queries` holds
 * each query body sent; a request it has no answer for is listed in `unexpected`.
 */
export function fakeRecordAPI(paths: Path[] = recordStory, options: RecordAPIOptions = {}) {
  const storage = options.storage ?? [archive, lab, work];
  const answers: Record<string, unknown> = {
    ...storyAnswers({ readOnly: options.readOnly }),
    "/api/v1/storage": page(storage),
    "/api/v1/machines": page(machines),
    "/api/v1/tag-keys": page([...new Set(paths.flatMap((path) => Object.keys(path.tags)))].sort().map((key) => ({ key, path_count: paths.filter((path) => key in path.tags).length, value_count: 1 }))),
    ...options.answers,
  };
  const queries: PathQuery[] = [];
  const unexpected: string[] = [];
  const fetcher = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const address = String(input).split("?", 1)[0];
    if (address === "/api/v1/paths/query") {
      const query = JSON.parse(String(init?.body)) as PathQuery;
      queries.push(query);
      if (options.queryFailure) return Response.json({ error: { code: options.queryFailure.code, message: options.queryFailure.message, details: {}, request_id: null } }, { status: options.queryFailure.status });

      const matched = matching(paths, storage, query.filter);
      const omitted = query.filter?.include_automatic ? 0 : matching(paths, storage, { ...query.filter, include_automatic: true }).length - matched.length;
      if (query.sort === "file_size") matched.sort((left, right) => ((sizeOf(right) ?? -1) - (sizeOf(left) ?? -1)) * (query.direction === "desc" ? 1 : -1));
      const start = query.cursor ? Number(query.cursor.slice("c-".length)) : 0;
      const size = options.pageSize ?? query.limit ?? 100;
      const wantsItems = !query.include || query.include.includes("items");
      const result: PathQueryResult = {
        items: wantsItems ? matched.slice(start, start + size).map((path) => ({ ...path, match: null })) : [],
        total: matched.length,
        omitted_automatic_count: omitted,
        next_cursor: wantsItems && start + size < matched.length ? `c-${start + size}` : null,
        groups: Object.fromEntries((query.group_by ?? []).map((key) => [key, groupOf(matched, key, query.group_sort, query.group_limit ?? 100)])),
      };
      // A key no path has puts every matching path in the null value: the summary.
      if (query.include?.includes("summary")) {
        const whole = groupOf(matched, "\u0000", query.group_sort, 1);
        if (whole.values[0]) {
          const { value: _value, columns: _columns, ...figures } = whole.values[0];
          result.summary = { basis: whole.basis, storages: whole.storages, ...figures };
        }
      }
      const across = query.group_columns;
      for (const [key, group] of Object.entries(result.groups ?? {})) {
        if (across && key !== across) group.values.forEach((value) => { value.columns = groupOf(matched.filter((path) => effective(path, key) === value.value), across, query.group_sort, 50); });
      }
      return Response.json(result);
    }
    const listed = /^\/api\/v1\/storage\/([^/]+)\/paths$/.exec(address);
    if (listed) return Response.json(listedPaths(paths, storage.find((item) => item.id === listed[1] || item.slug === listed[1]), new URL(String(input), "http://varve.test").searchParams, options.pageSize));
    if (!(address in answers)) {
      unexpected.push(address);
      return Response.json({ error: { code: "NOT_FOUND", message: `no answer for ${address}`, details: {}, request_id: null } }, { status: 404 });
    }

    const answer = answers[address];
    if (answer instanceof Failure) return Response.json({ error: { code: answer.code, message: answer.message, details: {}, request_id: null } }, { status: answer.status });
    return Response.json(typeof answer === "function" ? answer(new URL(String(input), "http://varve.test")) : answer);
  });
  vi.stubGlobal("fetch", fetcher);

  /** listQueries are the list's own queries, not the scope's count, the grouped counts or the attribute key lists. */
  const listQueries = () => queries.filter((query) => query.sort !== undefined && !query.include?.some((part) => part !== "items"));

  return { fetcher, listQueries, queries, unexpected };
}
