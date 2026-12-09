import type { PathUsage } from "../api/v1/usage";
import { FilesystemSizeText } from "../components/PathList";
import { SizeText } from "../components/PathRowParts";
import { headerCost, sizeLabel } from "../overview/cost";
import { savedSizeBound } from "../paths/metrics";
import { unnamedPart } from "../paths/Observation";
import { RelativeTime } from "../paths/RelativeTime";

/**
 * InventoryFigures is the header line of a path that is not registered, and so has no figures of
 * its own in the record: what the inventory in use counts under it (the path's usage read), and
 * when that inventory was taken. It shows nothing until the read answers, and nothing where it
 * fails; Inside says why.
 */
export function InventoryFigures({ kind, unnamed, usage }: {
  kind: "filesystem" | "bucket";
  /** unnamed is the summary's count of empty, invalid or folder-marker names among these files; the line sets them apart. */
  unnamed?: number;
  usage: PathUsage | undefined;
}) {
  if (!usage?.subtree) return null;

  // An inventory that left entries out counts from below, as a registered path's own line says.
  const bound = savedSizeBound(usage);
  const cost = headerCost(null, usage);
  const files = usage.subtree.file_count ?? 0;
  const apart = unnamedPart(files, unnamed);
  return <p aria-label="Path facts" className="header-line">
    <span className="header-figure">{kind === "filesystem"
      ? <FilesystemSizeText length={usage.subtree.size_bytes} onDisk={usage.subtree.allocated_bytes} />
      : <SizeText value={sizeLabel(usage.subtree.size_bytes, bound)} />}</span> in <span className="header-figure">{bound ? "≥" : ""}{files.toLocaleString()}</span> {files === 1 ? "file" : "files"}
    {" · "}inventory of <RelativeTime value={usage.observed_at} />
    {cost && <>{" · "}{cost}</>}
    {apart && <>{" · "}{apart}</>}
  </p>;
}
