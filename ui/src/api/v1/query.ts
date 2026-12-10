import { withBase } from "../../basePath";
import type { components } from "../v1.gen";
import { every, get, post, route, withQuery, type Query } from "./request";

/** PathQuery is a question about the registered paths of the record, on any storage. */
export type PathQuery = components["schemas"]["PathQuery"];

/** PathQueryResult is one page of matching paths and the groups the query asked for. */
export type PathQueryResult = components["schemas"]["PathQueryResult"];

/**
 * queryPaths asks one page of a query, which reads the record only. The next page is the same
 * query with the answer's `next_cursor` as its `cursor`. A query whose address is short enough is
 * asked with `GET /api/v1/paths`, and any other with `POST /api/v1/paths/query`: the answer is the
 * same, and a cursor of either reads the next page in both.
 */
export async function queryPaths(query: PathQuery, signal?: AbortSignal) {
  const parameters = pathQueryParameters(query);
  if (parameters) {
    const address = withBase(withQuery(route`/paths`, parameters));
    if (address.length <= getAddressLimit) return get<PathQueryResult>(route`/paths`, parameters, signal);
  }

  return post<PathQueryResult>(route`/paths/query`, query, signal);
}

/**
 * MAX_GET_ADDRESS is the longest request target, in bytes, at which `queryPaths` asks with GET: the
 * base path, the path and the encoded query string, all ASCII once encoded.
 */
export const MAX_GET_ADDRESS = 2000;

let getAddressLimit = MAX_GET_ADDRESS;

/**
 * setGetAddressLimitForTest sets the longest address `queryPaths` asks with GET. The test setup sets
 * 0, so that a page's tests see every query as the body they were written for; the tests of
 * `queryPaths` set MAX_GET_ADDRESS.
 */
export function setGetAddressLimitForTest(limit: number) {
  getAddressLimit = limit;
}

/**
 * pathQueryParameters is `query` as the parameters of `GET /api/v1/paths`: each member under its
 * own name, the filter's without the prefix, its machine as `machine` and `machine_path`, and a
 * list as its parameter once per element, the empty list as one empty value. A query with a list
 * that is exactly `[""]`, which every list refuses, has no such parameters, since its one empty
 * value would be read as the empty list: it is null, and is posted.
 */
export function pathQueryParameters(query: PathQuery): Query | null {
  const { filter, ...rest } = query;
  const { machine, ...where } = filter ?? {};
  const parameters: Query = {};
  for (const [name, value] of Object.entries({ ...where, machine: machine?.id, machine_path: machine?.path, ...rest })) {
    if (value === undefined || value === null) continue;
    if (Array.isArray(value) && value.length === 1 && value[0] === "") return null;
    parameters[name] = Array.isArray(value) ? value.length === 0 ? [""] : value.map(String) : String(value);
  }

  return parameters;
}

export type TagKeySummary = components["schemas"]["TagKeySummary"];

/**
 * listTagKeys reads every tag key set on a registered path, in key order, comparing bytes. Varve's
 * own paths are not counted, so its `varve.` keys are not listed.
 */
export async function listTagKeys(signal?: AbortSignal) {
  return every<TagKeySummary>(route`/tag-keys`, {}, signal);
}
