import { withoutStoredTotals, withoutStoredTotalsText, type PathUsage } from "../api/v1/usage";
import { useCanWrite } from "../app/access";
import { FilesystemSizeText } from "../components/PathList";
import { SizeText } from "../components/PathRowParts";
import { headerCost, sizeLabel } from "../overview/cost";
import { savedSizeBound, type SizeBasis, unsizedNote } from "../paths/metrics";
import { RelativeTime } from "../paths/RelativeTime";

/**
 * InventoryFigures is the header line of a path that is not registered, and so has no figures of
 * its own in the record: what the inventory in use counts under it (the path's usage read), and
 * when that inventory was taken, and under it what its size leaves out (unsizedNote); for a file,
 * the file's own size and time. It shows nothing until the read answers, and nothing where it
 * fails; Inside says why.
 */
export function InventoryFigures({ basis, usage, error }: {
  /** basis is the size the storage shows. */
  basis: SizeBasis;
  usage: PathUsage | undefined;
  /** error is the usage read's failure: a folder too large to size is said here. */
  error?: unknown;
}) {
  const canWrite = useCanWrite();
  const unsized = withoutStoredTotals(error);
  if (unsized) return <p aria-label="Path facts" className="header-line">{withoutStoredTotalsText(unsized, canWrite)}</p>;
  if (!usage?.subtree) return null;

  // A file is counted in no figure of its usage: its own entry says its size and its time.
  if ((usage.kind === "file" || usage.kind === "object") && usage.entry) {
    const { allocated_bytes: onDisk, last_modified_at: modified, size_bytes: length } = usage.entry;
    return <p aria-label="Path facts" className="header-line">
      <span className="header-figure">{basis === "allocated" ? <FilesystemSizeText length={length} onDisk={onDisk} /> : <SizeText value={sizeLabel(length, false)} />}</span>
      {modified && <>{" · "}modified <RelativeTime value={modified} /></>}
      {" · "}inventory of <RelativeTime value={usage.observed_at} />
    </p>;
  }

  // An inventory that left entries out counts from below, as a registered path's own line says.
  const bound = savedSizeBound(usage);
  const cost = headerCost(null, usage);
  const files = usage.subtree.file_count ?? 0;
  const leftOut = unsizedNote(basis, usage.subtree);
  return <>
    <p aria-label="Path facts" className="header-line">
      <span className="header-figure">{basis === "allocated"
        ? <FilesystemSizeText length={usage.subtree.size_bytes} onDisk={usage.subtree.allocated_bytes} />
        : <SizeText value={sizeLabel(usage.subtree.size_bytes, bound)} />}</span> in <span className="header-figure">{bound ? "≥" : ""}{files.toLocaleString()}</span> {files === 1 ? "file" : "files"}
      {" · "}inventory of <RelativeTime value={usage.observed_at} />
      {cost && <>{" · "}{cost}</>}
    </p>
    {leftOut && <p className="meta mt-1">{leftOut}</p>}
  </>;
}
