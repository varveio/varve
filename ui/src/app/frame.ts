import { useQuery } from "@tanstack/react-query";
import { recordQuery } from "../api/v1/machines";
import { isBucket, type Storage, storageListQuery } from "../api/v1/storage";
import { type RecordSearch, resourceHref } from "../navigation";
import { useServerAccess } from "./access";

/**
 * Frame is what surrounds the pages: `sidebar`, the record's navigation beside them; `only`, a
 * read-only server whose record holds exactly one storage, which has nowhere else to go and so no
 * sidebar; and `pending` until the reads that decide between the two have answered.
 */
type Frame = { kind: "pending" } | { kind: "sidebar" } | { kind: "only"; storage: Storage };

const PENDING: Frame = { kind: "pending" };
const SIDEBAR: Frame = { kind: "sidebar" };

/**
 * useFrame decides the frame from the record's read and, on a read-only server, the storage list.
 * A server that writes keeps its sidebar whatever it holds, since storage is added from it, and so
 * does a read-only one with no storage or several, or whose storage list could not be read.
 */
export function useFrame(): Frame {
  const access = useServerAccess();
  const storage = useQuery({ ...storageListQuery, enabled: access === "read-only" });

  if (access === "pending") return PENDING;
  if (access !== "read-only") return SIDEBAR;
  if (storage.data) return storage.data.length === 1 ? { kind: "only", storage: storage.data[0] } : SIDEBAR;
  return storage.isError ? SIDEBAR : PENDING;
}

/** storageHref addresses a storage's own page, keeping `search`. */
export function storageHref(storage: Storage, search?: RecordSearch): string {
  return resourceHref(isBucket(storage) ? "bucket" : "filesystem", storage.slug ?? storage.id, "", search);
}

/**
 * useHomeHref is where the whole record is: `/`, or, in the frame without a sidebar, the page of
 * its one storage, which home would only open again. It follows the reads useFrame made and sends
 * none of its own, so any part of a page may ask.
 */
export function useHomeHref(): string {
  const readOnly = useQuery({ ...recordQuery, enabled: false }).data?.server?.read_only;
  const storage = useQuery({ ...storageListQuery, enabled: false }).data;
  return readOnly && storage?.length === 1 ? storageHref(storage[0]) : "/";
}
