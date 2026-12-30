import { Shapes } from "lucide-react";
import type { components } from "../api/v1.gen";
import { LocationLink } from "../components/LocationLink";
import { patternMap } from "../overview/patternMap";
import { summaryView } from "../overview/patternNotation";
import { aboutShare, Pieces } from "./PatternMap";
import { formatBytes, shareLabel } from "../paths/metrics";

type Summary = components["schemas"]["PathPatterns"];

/**
 * PatternsLine is what Inside says of the patterns of the folder it lists: one line over the list,
 * a link to the Patterns tab. One pattern that nearly every file fits is said itself; several, by how much
 * they match and where most of the rest is. A folder of a Bucket the server does not read on request
 * says so, since Read anyway is on that tab. A folder no pattern sums up has no line: its list says more.
 */
export function PatternsLine({ href, large = false, onDisk, pending, summary }: {
  href: string;
  /** large says the server refused the read for the folder's size (largeRefusal). */
  large?: boolean;
  onDisk: boolean;
  pending: boolean;
  summary?: Summary;
}) {
  if (pending) return <span aria-hidden className="patterns-line-skeleton" />;
  if (large) return <LocationLink className="patterns-line" href={href}><Shapes aria-hidden /><span>Too many files to look for <strong>patterns</strong> on the spot</span></LocationLink>;
  if (!summary) return null;

  if (summary.estimate) {
    if (summary.rows.length === 0) return null;
    return <LocationLink className="patterns-line" href={href}><Shapes aria-hidden /><span><strong>{summary.rows.length === 1 ? "1 pattern" : `${summary.rows.length} patterns`}</strong> in {aboutShare(summary.estimate.covered_file_share)} of the files, estimated</span></LocationLink>;
  }

  const view = summaryView(summary, onDisk);
  if (view.view !== "patterns") return null;
  const only = view.count === 1 && view.covered.files * 100 >= view.total.files * 99 ? patternMap(summary, onDisk).sections[0]?.folders[0]?.lines[0] : undefined;
  const sized = view.covered.bytes !== null && view.total.bytes !== null && view.total.bytes > 0;
  const branch = view.branches[0];
  return <LocationLink className="patterns-line" href={href}>
    <Shapes aria-hidden />
    {only ? <span>{view.outside.files === 0 ? "Every file" : `${shareLabel(view.covered.files, view.total.files, "n/a")} of the files`} {view.outside.files === 0 ? "is" : "are"} named <code><Pieces pieces={only.name} /></code></span>
      : <span><strong>{view.count === 1 ? "1 pattern" : `${view.count} patterns`}</strong> {view.count === 1 ? "matches" : "match"} {sized ? `${shareLabel(view.covered.bytes, view.total.bytes, "n/a")} of the size` : `${shareLabel(view.covered.files, view.total.files, "n/a")} of the files`}
        {branch && <span className="patterns-line-rest"> · {formatBytes(branch.bytes, "unknown")} unmatched in <code>{branch.name}/</code></span>}</span>}
  </LocationLink>;
}
