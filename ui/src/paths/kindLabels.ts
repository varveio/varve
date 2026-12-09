import type { PathRow } from "../explorer/legacyRows";

/**
 * kindLabels gives observed contract kinds the same reader-facing name on every page; where the
 * name is not the contract's word, that word is the name's title.
 */
export const kindLabels: Record<NonNullable<PathRow["kind"]>, string> = {
  absent: "absent",
  directory: "folder",
  file: "file",
  // A Bucket's objects are called files, and a key prefix holds them the way a directory holds
  // files, so it reads as a folder, an object at a prefix too.
  object: "file",
  object_and_prefix: "folder",
  other: "other",
  prefix: "folder",
  symlink: "symlink",
};
