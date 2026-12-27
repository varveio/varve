import { keepPreviousData, type QueryClient, queryOptions, useQuery, useQueryClient } from "@tanstack/react-query";
import { useContext, useEffect } from "react";
import { queryPaths } from "../api/v1/query";
import { FeaturedKeys, isReservedKey, keyOrder } from "./keyOrder";
import { insideFilter, type RecordFilters } from "./model";
import { recordKeys, tagKeysQuery } from "./reads";

/** KEYS_STALE_TIME is how long a read key list is offered again without asking the server. */
const KEYS_STALE_TIME = 60_000;

/** KeyKind is where a key is written: as a tag, or as an attribute. */
export type KeyKind = "tag" | "attribute";

/**
 * KeyEntry is one key the pickers offer, with how many registered paths carry it; an attribute
 * key also says how many hold a number, a string or a string array, and the range of its numbers.
 */
type KeyEntry = { kind: KeyKind; key: string; pathCount: number; numbers?: number; strings?: number; arrays?: number; min?: number | null; max?: number | null };

/**
 * Keys is the key list as every picker reads it. `status` is pending until the first answer,
 * and an error only while no answer is held; `retry` asks again.
 */
export type Keys = {
  status: "pending" | "error" | "success";
  tags: KeyEntry[];
  /** Attribute keys among the paths of the page's scope (`queryPaths` with `include: attribute_keys`). */
  attributes: KeyEntry[];
  retry(): void;
};

/**
 * keysQuery is the one read behind every key picker: the tag keys set on any registered path
 * (`listTagKeys`), under the query key the Overview's tags and the value rows share.
 */
const keysQuery = { ...tagKeysQuery, staleTime: KEYS_STALE_TIME };

/**
 * attributeKeysQuery lists the attribute keys of the paths in the filters' scope: their storage,
 * machine and the paths inside their location, not the location itself nor their other filters. Listing them takes about a second over a large
 * storage, under any filter, so one list per scope serves every filter there.
 */
export function attributeKeysQuery(filters: RecordFilters) {
  const scope = insideFilter({ machineID: filters.machineID, pathPrefix: filters.pathPrefix, storageIDs: filters.storageIDs });
  return queryOptions({
    queryKey: [...recordKeys.all, "attribute-keys", scope] as const,
    queryFn: async ({ signal }): Promise<KeyEntry[]> => {
      const answer = scope ? await queryPaths({ filter: scope, include: ["attribute_keys"] }, signal) : { attribute_keys: [] };
      return (answer.attribute_keys ?? []).filter((item) => !isReservedKey(item.key)).map((item) => ({
        kind: "attribute", key: item.key, pathCount: item.path_count, numbers: item.number_count, strings: item.string_count, arrays: item.array_count, min: item.min, max: item.max,
      }));
    },
    staleTime: KEYS_STALE_TIME,
  });
}

/**
 * useKeys reads the keys a picker offers for `filters`. Tag keys are record-wide, in the key order
 * with the page's featured keys first (`record/keyOrder.ts`), and attribute keys are those of the
 * filters' scope; the keys are offered once both are read, and a failure of
 * either is the list's failure.
 */
export function useKeys(filters: RecordFilters): Keys {
  const tags = useQuery({ ...keysQuery, placeholderData: keepPreviousData });
  const attributes = useQuery({ ...attributeKeysQuery(filters), placeholderData: keepPreviousData });
  const featured = useContext(FeaturedKeys);
  const tagEntries = new Map((tags.data ?? []).map((item) => [item.key, { kind: "tag", key: item.key, pathCount: item.path_count } satisfies KeyEntry]));

  return {
    status: tags.data && attributes.data ? "success" : tags.isError || attributes.isError ? "error" : "pending",
    tags: keyOrder(featured, [...tagEntries.values()]).map((key) => tagEntries.get(key)!),
    attributes: attributes.data ?? [],
    retry: () => {
      if (tags.isError) void tags.refetch();
      if (attributes.isError) void attributes.refetch();
    },
  };
}

/** prefetchKeys starts reading what `useKeys` reads for `filters`, so a picker opens on an answer. */
export function prefetchKeys(queryClient: QueryClient, filters: RecordFilters) {
  return Promise.all([queryClient.prefetchQuery(keysQuery), queryClient.prefetchQuery(attributeKeysQuery(filters))]);
}

/** usePrefetchKeys prefetches the key list of a scope once a list of its registered paths is shown. */
export function usePrefetchKeys(scope: RecordFilters, enabled = true) {
  const queryClient = useQueryClient();
  useEffect(() => {
    if (enabled) void prefetchKeys(queryClient, scope);
  }, [enabled, queryClient, scope]);
}
