import type { components, operations } from "../v1.gen";
import { get, route } from "./request";

/** Entry is one file, folder, object or key prefix directly inside a listed level. */
export type Entry = components["schemas"]["Entry"];

/** EntryPage is one page of a listed level, with where it was read from. */
export type EntryPage = components["schemas"]["EntryPage"];

/** EntryRequest is what `listEntries` asks besides the storage: the level, its source, order and page. */
export type EntryRequest = Pick<NonNullable<operations["listEntries"]["parameters"]["query"]>, "path" | "source" | "sort" | "direction" | "limit" | "cursor" | "include_automatic">;

/**
 * listEntries reads one page of the entries directly inside a Filesystem folder or under a Bucket
 * prefix. The next page is the same request with the answer's `next_cursor` as its `cursor`. With
 * `include_automatic`, an entry that is an automatic registration has it as its `registration`,
 * which a page marks as automatic; without it, the registration is hidden and the entry's is null.
 */
export async function listEntries(storage: string, request: EntryRequest = {}, signal?: AbortSignal) {
  return get<EntryPage>(route`/storage/${storage}/entries`, request, signal);
}
