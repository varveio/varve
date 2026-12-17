import { queryOptions } from "@tanstack/react-query";
import { listTagKeys, queryPaths, type PathQuery, type PathQueryResult } from "../api/v1/query";
import { insideFilter, recordPathQuery, tagGroupQuery, type RecordFilters, type RecordQuerySort, type PathGroup } from "./model";

/** noPaths is the answer to filters that match nothing, which are not asked. */
const noPaths: PathQueryResult = { items: [], total: 0, omitted_automatic_count: 0, next_cursor: null, groups: {} };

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

/**
 * tagGroupsRequest asks several tag keys' values at once (`group_by`). It holds for a scope with no
 * query only, where leaving out a key's own filters leaves the same filter for every key.
 */
function tagGroupsRequest(scope: RecordFilters, keys: string[], sort: "size" | "count", limit: number): PathQuery | null {
  const query = keys.length ? tagGroupQuery(scope, keys[0], sort, limit) : null;
  return query && { ...query, group_by: keys };
}

/**
 * tagGroupsQuery reads the values of each of `keys` among the paths of `scope`, which has no
 * query, in one request (`queryPaths` with `group_by`). Each key's group is also kept where
 * `tagGroupReadQuery` reads it, so the value row's own read of its key asks nothing more.
 */
export const tagGroupsQuery = (scope: RecordFilters, keys: string[], sort: "size" | "count", limit: number) => queryOptions({
  queryKey: [...recordKeys.all, "groups", tagGroupsRequest(scope, keys, sort, limit)] as const,
  queryFn: async ({ client, signal }): Promise<Record<string, PathGroup>> => {
    const query = tagGroupsRequest(scope, keys, sort, limit);
    const answer = query ? await queryPaths(query, signal) : noPaths;
    const groups = Object.fromEntries(keys.map((key) => [key, answer.groups?.[key] ?? noGroup]));
    for (const key of keys) client.setQueryData(recordKeys.group(scope, key, sort, limit), groups[key]);
    return groups;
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

/**
 * scopeOmittedQuery counts the automatic registrations of a scope, with no query, that its list
 * leaves out (`PathQueryResult.omitted_automatic_count`), as Nested shows no page to read it from.
 */
export const scopeOmittedQuery = (scope: RecordFilters) => queryOptions({
  queryKey: [...recordKeys.all, "scope-omitted", insideFilter(scope)] as const,
  queryFn: async ({ signal }) => {
    const filter = insideFilter(scope);
    return filter ? (await queryPaths({ filter, limit: 1 }, signal)).omitted_automatic_count : 0;
  },
});

/** tagKeysQuery reads every tag key set on a registered path (`listTagKeys`). */
export const tagKeysQuery = queryOptions({ queryKey: recordKeys.tagKeys, queryFn: ({ signal }) => listTagKeys(signal) });
