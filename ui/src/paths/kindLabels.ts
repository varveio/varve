import type { PathRow } from "../explorer/legacyRows";

/** kindLabels gives observed contract kinds the same reader-facing name on every page. */
export const kindLabels: Record<NonNullable<PathRow["kind"]>, string> = {
  absent: "missing",
  directory: "folder",
  file: "file",
  object: "object",
  object_and_prefix: "object + folder",
  other: "other",
  // A bucket prefix holds objects the way a directory holds files, so both read as folders.
  prefix: "folder",
  symlink: "symlink",
};
