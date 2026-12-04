import type { components } from "../v1.gen";
import { every, post, route } from "./request";

/** PathQuery is a question about the registered paths of the record, on any storage. */
export type PathQuery = components["schemas"]["PathQuery"];

/** PathQueryResult is one page of matching paths and the groups the query asked for. */
export type PathQueryResult = components["schemas"]["PathQueryResult"];

/**
 * queryPaths asks one page of a query, which reads the record only. The next page is the same
 * query with the answer's `next_cursor` as its `cursor`.
 */
export async function queryPaths(query: PathQuery, signal?: AbortSignal) {
  return post<PathQueryResult>(route`/paths/query`, query, signal);
}

export type TagKeySummary = components["schemas"]["TagKeySummary"];

/**
 * listTagKeys reads every tag key set on a registered path, in key order, comparing bytes. Varve's
 * own paths are not counted, so its `varve.` keys are not listed.
 */
export async function listTagKeys(signal?: AbortSignal) {
  return every<TagKeySummary>(route`/tag-keys`, {}, signal);
}
