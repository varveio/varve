import { useQuery } from "@tanstack/react-query";
import { recordQuery } from "../api/v1/machines";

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

/**
 * useCanWrite says whether the pages may offer what a read-only server withholds: every part that
 * changes the record, reads a storage or this machine as it is now (a live listing, the machine's
 * mounts), reads what such a server refuses (a machine's Overview, the cloud accounts) or shows
 * where the server keeps its files. It is true only once the record's read says the server
 * writes: while that read is pending, after it failed and on a read-only server, the pages offer
 * none of these, so none shows and then goes.
 */
export function useCanWrite(): boolean {
  return useServerAccess() === "writes";
}
