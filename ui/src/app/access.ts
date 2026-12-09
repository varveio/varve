import { useQuery } from "@tanstack/react-query";
import { recordQuery } from "../api/v1/machines";
import { site } from "../api/site";

/**
 * ServerAccess is what the record's read (`getRecord`) says the browser may offer on this server:
 * `writes` once a read succeeded and says it is not read-only, `read-only` once one says it is,
 * `pending` until the read answers and `failed` when it could not be read.
 */
export type ServerAccess = "pending" | "failed" | "read-only" | "writes";

/** useServerAccess is the one place the browser decides, from the record's read, whether it may offer writes. */
export function useServerAccess(): ServerAccess {
  const record = useQuery(recordQuery);
  // A read that succeeded once still says which server this is when a later one fails.
  if (record.data) return record.data.server?.read_only ? "read-only" : "writes";
  return record.isError ? "failed" : "pending";
}

/*
 * The one rule for which controls a page offers. A control that edits what the record says about a
 * path or a machine (a description, tags, attributes, registering a path, a pinned view, a featured
 * key) asks useCanEdit. Every other control a read-only server withholds asks useCanWrite: what
 * reads a storage or this machine as it is now, what makes or changes storage, inventories and
 * cloud accounts, Settings and setup, and where the server keeps its files. A control does nothing
 * else about a read-only server: a write it sends there is refused, and the page says so in one
 * place (RefusedSave).
 */

/**
 * useCanWrite is true only once the record's read says the server writes: while that read is
 * pending, after it failed and on a read-only server, the pages offer none of what it gates, so
 * none shows and then goes.
 */
export function useCanWrite(): boolean {
  return useServerAccess() === "writes";
}

/** useCanEdit is true on a server that writes, and on a read-only one whose site file says `read_only.controls: "show"`. */
export function useCanEdit(): boolean {
  const access = useServerAccess();
  return access === "writes" || (access === "read-only" && site().read_only?.controls === "show");
}
