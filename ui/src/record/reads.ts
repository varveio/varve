import { queryOptions } from "@tanstack/react-query";
import { listTagKeys, queryPaths, type PathQuery, type PathQueryResult } from "../api/v1/query";
import { insideFilter, recordPathQuery, tagGroupQuery, type RecordFilters, type RecordQuerySort, type PathGroup } from "./model";

/** noPaths is the answer to filters that match nothing, which are not asked. */
const noPaths: PathQueryResult = { items: [], total: 0, next_cursor: null, groups: {} };

/** noGroup is a key's group when no path matches, as the contract gives it. */
const noGroup: PathGroup = { basis: "subtree", storages: [], overlaps: false, total_values: 0, values: [] };

/**
 * recordKeys are the record page's query keys. `all` leads the list's and each key's values,
 * which a path write invalidates; the query each asks is the key's last member.
 */
export const recordKeys = {
  all: ["v1", "record"] as const,
  page: (filters: RecordFilters, sort: RecordQuerySort) => ["v1", "record", "page", recordPathQuery(filters, sort)] as const,
  group: (filters: RecordFilters, key: string, sort: "size" | "count", limit: number) => ["v1", "record", "group", tagGroupQuery(filters, key, sort, limit)] as const,
  tagKeys: ["v1", "tag-keys"] as const,
};

/** recordPage reads one page of the list, the first unless a cursor is given (`queryPaths`). */
export async function recordPage(filters: RecordFilters, sort: RecordQuerySort, signal?: AbortSignal, cursor?: string) {
  const query = recordPathQuery(filters, sort, cursor);
  return query ? queryPaths(query, signal) : noPaths;
}

/**
 * tagGroupReadQuery reads one tag key's values among the filtered paths, leaving out that key's own
 * filters, with their path counts and sizes and the first path of the same answer (`queryPaths`
 * with `group_by`).
 */
export const tagGroupReadQuery = (filters: RecordFilters, key: string, sort: "size" | "count", limit: number) => queryOptions({
  queryKey: recordKeys.group(filters, key, sort, limit),
  queryFn: async ({ signal }): Promise<PathGroup> => {
    const query = tagGroupQuery(filters, key, sort, limit);
    if (!query) return noGroup;

    const answer = await queryPaths(query, signal);
    return answer.groups?.[key] ?? noGroup;
  },
});

/** GROUP_KEYS_MAX is the most keys one grouped request may carry (`group_by`). */
const GROUP_KEYS_MAX = 16;

/** GroupBatch is the row reads waiting to be asked together: one request, each read's own key. */
type GroupBatch = {
  query: PathQuery;
  reads: Array<{ key: string; signal: AbortSignal; resolve(group: PathGroup): void; reject(reason: unknown): void }>;
};

/** waitingGroups are the batches not yet asked, by their request without its keys. */
const waitingGroups = new Map<string, GroupBatch>();

/**
 * askGroupBatch asks a batch's keys in one request and gives each read its own key's group. The
 * request is cancelled only when every read in it is.
 */
async function askGroupBatch({ query, reads }: GroupBatch) {
  const controller = new AbortController();
  let open = reads.length;
  const cancelOne = () => {
    open -= 1;
    if (open === 0) controller.abort();
  };
  for (const read of reads) {
    if (read.signal.aborted) cancelOne();
    else read.signal.addEventListener("abort", cancelOne, { once: true });
  }

  try {
    const answer = await queryPaths({ ...query, group_by: [...new Set(reads.map((read) => read.key))] }, controller.signal);
    for (const read of reads) read.resolve(answer.groups?.[read.key] ?? noGroup);
  } catch (error) {
    for (const read of reads) read.reject(error);
  }
}

/**
 * askGroupTogether waits for the other row reads started in this task and asks with them the ones
 * whose request differs only in its key, as `group_by` takes several keys over one filter.
 */
function askGroupTogether(query: PathQuery, key: string, signal: AbortSignal) {
  const { group_by: _, ...shared } = query;
  const batchKey = JSON.stringify(shared);
  let batch = waitingGroups.get(batchKey);
  if (!batch) {
    const created: GroupBatch = { query, reads: [] };
    waitingGroups.set(batchKey, created);
    setTimeout(() => {
      if (waitingGroups.get(batchKey) === created) waitingGroups.delete(batchKey);
      void askGroupBatch(created);
    }, 0);
    batch = created;
  }

  const answer = new Promise<PathGroup>((resolve, reject) => batch.reads.push({ key, signal, resolve, reject }));
  if (batch.reads.length === GROUP_KEYS_MAX) waitingGroups.delete(batchKey);
  return answer;
}

/**
 * tagGroupRowQuery reads what `tagGroupReadQuery` reads, under the same query key, but asks it
 * together with the other value-row reads started at the same time whose filters agree, so the
 * rows' keys cost one request, not one each.
 */
export const tagGroupRowQuery = (filters: RecordFilters, key: string, sort: "size" | "count", limit: number) => queryOptions({
  queryKey: recordKeys.group(filters, key, sort, limit),
  queryFn: async ({ signal }): Promise<PathGroup> => {
    const query = tagGroupQuery(filters, key, sort, limit);
    return query ? askGroupTogether(query, key, signal) : noGroup;
  },
});

/**
 * scopeCountQuery counts the registered paths of a scope, with no query: inside a location, never
 * the location itself, as its list shows them. The total of a one-path page is the count. It is
 * keyed under the record's reads, which every registration marks stale.
 */
export const scopeCountQuery = (scope: RecordFilters) => queryOptions({
  queryKey: [...recordKeys.all, "scope-count", insideFilter(scope)] as const,
  queryFn: async ({ signal }) => {
    const filter = insideFilter(scope);
    return filter ? (await queryPaths({ filter, limit: 1 }, signal)).total : 0;
  },
});

/** tagKeysQuery reads every tag key set on a registered path (`listTagKeys`). */
export const tagKeysQuery = queryOptions({ queryKey: recordKeys.tagKeys, queryFn: ({ signal }) => listTagKeys(signal) });
