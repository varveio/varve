import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useCanWrite } from "../app/access";
import { Fragment, type ReactNode, useState } from "react";
import type { components } from "../api/v1.gen";
import { vocabulary } from "../api/vocabulary.gen";
import { APIFailure, get, route } from "../api/v1/request";
import { AppError } from "../app/App";
import { withoutStoredTotals, withoutStoredTotalsText, type PathUsage } from "../api/v1/usage";
import { LocationLink } from "../components/LocationLink";
import { CommandStrip } from "../components/CommandLine";
import { pathSelector } from "../components/PathRowParts";
import { Button } from "../components/ui/button";
import { Skeleton } from "../components/ui/skeleton";
import type { StorageResource } from "../explorer/StorageExplorer";
import { outsideInventoryScope, scopeAddress } from "../inventories/scope";
import { varveCommand } from "../lib/command";
import { resourceHref } from "../navigation";
import { isBigOverview } from "../overview/analysis";
import { amount, type Amount, bucketRemainder, filesText, type FoldersView, summaryView } from "../overview/patternNotation";
import { savedSizeBound, formatBytes, shareLabel, sizeBasisFor, unsizedNote } from "../paths/metrics";
import { aboutShare, Coverage, PatternMap } from "./PatternMap";
import { RelativeTime } from "../paths/RelativeTime";
import { linkAddress, rowAddress } from "../storage/addresses";
import { printablePath } from "../lib/printable";

type PathPatterns = components["schemas"]["PathPatterns"];
type StorageKind = "filesystem" | "bucket";

/** CAP_SENTENCES say what a limit the answer met (`caps`) left out. */
const CAP_SENTENCES: Record<string, string> = {
  depth_limit: vocabulary["depth-limit"].sentence,
  field_limit: vocabulary["field-limit"].sentence,
  key_length: vocabulary["key-length"].sentence,
};

/**
 * tooLittle says which share of a folder its patterns fall short in, as the summary weighs them:
 * they sum a folder up only where they hold half of its files and a quarter of its bytes. A
 * pattern of a few large files holds nearly all the bytes and still too few of the files.
 */
function tooLittle(covered: Amount, total: Amount) {
  const files = covered.files * 2 < total.files;
  const bytes = covered.bytes !== null && total.bytes !== null && covered.bytes * 4 < total.bytes;
  return files && !bytes ? "too few of the files" : bytes && !files ? "too few of the bytes" : "too little";
}

/**
 * pathPatternsQuery reads a path's summary (`getPathPatterns`) from the inventory `inventoryID`, which its key names.
 * With readLarge it asks for the read of a path the server does not read on request (`read_large`), which can take
 * the operation's whole 30 seconds: it is asked once a person says so, and never again on its own.
 */
export function pathPatternsQuery(storageID: string, path: string, inventoryID: string | null | undefined, readLarge = false) {
  return {
    queryKey: readLarge ? ["patterns", storageID, path, inventoryID, "read_large"] as const : ["patterns", storageID, path, inventoryID] as const,
    queryFn: ({ signal }: { signal: AbortSignal }) => get<PathPatterns>(route`/storage/${storageID}/path-patterns`, readLarge ? { path, read_large: true } : { path }, signal),
    retry: false,
    // Its answer is the person's, while the card shows: it is neither read again nor kept.
    ...(readLarge ? { staleTime: Infinity, gcTime: 0, refetchOnWindowFocus: false, refetchOnReconnect: false } : {}),
  };
}

/** largeRefusal is a summary's refusal of a path of a Bucket it does not read on request (`PATH_PATTERNS_READ_LIMIT` with a `reason`): the count, null where unknown, and why no patterns are stored. */
export function largeRefusal(error: unknown) {
  if (!(error instanceof APIFailure) || error.code !== "PATH_PATTERNS_READ_LIMIT" || typeof error.body.details.reason !== "string") return undefined;
  return { files: Number(error.body.details.file_count ?? 0), reason: error.body.details.reason };
}

/**
 * ownSplit divides what a path holds between the registered paths below it and the rest, where
 * the usage read already says so: for a path that is not registered, the files no registered path
 * holds (`unregistered`); for a registered one, its own figure when it is among the few the read
 * names (`registered`). Undefined where the read does not say, or where nothing is registered below.
 */
export function ownSplit(usage: PathUsage, onDisk: boolean, selfRegistered: boolean): { below: Amount; here: Amount } | undefined {
  const self = usage.registered.find((path) => path.path === usage.path);
  const own = self?.own ?? (!selfRegistered && usage.registered.length > 0 ? usage.unregistered : undefined);
  if (own?.file_count == null || usage.subtree.file_count === null || own.file_count >= usage.subtree.file_count) return undefined;

  const here = amount(own, onDisk);
  if (!onDisk) return { here, below: bucketRemainder(usage.subtree, [own]) };
  const total = amount(usage.subtree, true);
  return { here, below: { files: total.files - here.files, bytes: total.bytes === null || here.bytes === null ? null : total.bytes - here.bytes } };
}

/**
 * PatternsLens is the Patterns tab: the shapes the file names under a folder or key prefix repeat,
 * the answer `varve patterns` prints, laid out by folder (PatternMap) under how much of the path
 * they describe. It names the command that prints the same. It reads the inventory in use, and
 * says so plainly where the inventory does not cover the path, where the path holds more files
 * than a summary reads, and where reading took too long. A folder of a Bucket that the server does
 * not read on request it says so of in one line, with Read anyway, which reads it within the
 * operation's time limit, once asked.
 */
export function PatternsLens({ headerNote, inventoryID, kind, offered, patterns, relativePath, resource, rootSize, selfRegistered, usage }: {
  /** headerNote is what the page's header already says its size leaves out (unsizedNote): it is said again here only of another count. */
  headerNote?: string;
  /** inventoryID is the inventory in use, which the page's own summary read names in its key. */
  inventoryID?: string | null;
  kind: StorageKind;
  /** offered says the server looks for patterns (its `path-patterns` feature). */
  offered: boolean;
  /** patterns is the path's summary read (pathPatternsQuery), which the page asks beside its usage and its listing. */
  patterns: UseQueryResult<PathPatterns>;
  relativePath: string;
  resource: StorageResource;
  /**
   * rootSize is what the inventory's own read says of a storage's root, which is as large as the
   * inventory: `over` the files a summary reads, `under`, or `pending` until that read answers.
   * The card then names its command once, and draws nothing it would take back.
   */
  rootSize?: "over" | "under" | "pending";
  /** selfRegistered says the path is itself a registered path; undefined until its own read answers. */
  selfRegistered: boolean | undefined;
  /** usage is the path's usage read (pageQuery). */
  usage: UseQueryResult<PathUsage>;
}) {
  const canWrite = useCanWrite();
  const onDisk = sizeBasisFor(kind, resource) === "allocated";
  // An answer without its figures is no answer.
  const counted = usage.data?.subtree ? usage.data : undefined;
  const big = isBigOverview(counted) || rootSize === "over";
  const target = pathSelector(kind, rowAddress(resource, relativePath), relativePath, resource.id);

  const folderPath = (name: string) => kind === "filesystem" ? [relativePath, name].filter(Boolean).join("/") : `${relativePath}${name}/`;
  const at = (path: string, view: "files" | "patterns") => resourceHref(kind, linkAddress(resource, path), path, { view });
  const listed = <LocationLink className="pattern-listed" href={at(relativePath, "files")}>See what it holds on Inside</LocationLink>;
  const map = (summary: PathPatterns) => summary.rows.length > 0 && <PatternMap
    fileHref={(name) => { const path = [relativePath.replace(/\/$/, ""), name].filter(Boolean).join("/"); return resourceHref(kind, linkAddress(resource, path), path); }}
    here={at(relativePath, "files")}
    inside={(name) => at(folderPath(name), "files")}
    onDisk={onDisk}
    patterns={(name) => at(folderPath(name), "patterns")}
    summary={summary}
  />;

  const outside = outsideInventoryScope(usage.error, resource.id) ?? outsideInventoryScope(patterns.error, resource.id);
  // A folder of a Bucket the server does not read on request is read only once the person asks: Read anyway.
  const large = largeRefusal(patterns.error);
  // Read anyway is asked of one inventory: another one in use is asked again only by a person.
  const [triedFor, setTriedFor] = useState<{ inventoryID: string | null } | undefined>();
  const tried = triedFor !== undefined && triedFor.inventoryID === (inventoryID ?? null);
  const anyway = useQuery({ ...pathPatternsQuery(resource.id, relativePath, inventoryID, true), enabled: tried && large !== undefined });
  const limit = !large && patterns.error instanceof APIFailure && (patterns.error.code === "PATH_PATTERNS_TIME_LIMIT" || patterns.error.code === "PATH_PATTERNS_READ_LIMIT") ? patterns.error : undefined;
  // A summary of another inventory than the one the usage counts is not this page's: it waits for its own.
  const answered = patterns.data ?? (tried ? anyway.data : undefined);
  const summary = answered && (!counted || answered.inventory_id === counted.inventory_id) ? answered : undefined;
  // The command that prints this answer: the folders by size where a summary reads too many files and none was stored.
  const command = varveCommand(large
    ? ["patterns", target, ...(tried ? ["--read-large"] : [])]
    : [!summary && (big || limit?.code === "PATH_PATTERNS_READ_LIMIT") ? "du" : "patterns", target]);
  const failed = patterns.error && !limit && !large ? patterns.error : !summary && !counted ? usage.error : undefined;

  let body: ReactNode;
  if (outside !== null) {
    body = <p className="inside-lead">The inventory in use covers <code>{scopeAddress(kind, resource, outside)}</code> only, and this path is outside it.</p>;
  } else if (summary?.estimate) {
    body = <>
      {savedSizeBound(summary) && <p className="inside-note">The inventory is incomplete, so every count and size here is a lower bound.</p>}
      {summary.outdated_algorithm && <Outdated canWrite={canWrite} resource={resource} />}
      <Estimate canWrite={canWrite} resource={resource} summary={summary} />
      {map(summary)}
    </>;
  } else if (summary) {
    // A summary of a path of any size is shown: one over the files a summary reads is the record's, or the one a person asked for.
    const view = summaryView(summary, onDisk);
    const unmeasured = onDisk ? summary.subtree.unmeasured_entries : 0;
    const unsized = unsizedNote(sizeBasisFor(kind, resource), summary.subtree);
    body = <>
      {summary.read_stopped
        ? <p className="inside-note">{stoppedText(summary)}</p>
        : savedSizeBound(summary) && <p className="inside-note">The inventory is incomplete, so every count and size here is a lower bound.</p>}
      {unmeasured > 0 && <p className="inside-note">{`Disk usage excludes ${unmeasured.toLocaleString("en-US")} ${unmeasured === 1 ? "entry" : "entries"} with no recorded allocation.`}</p>}
      {unsized && unsized !== headerNote && <p className="inside-note">{unsized}</p>}
      {summary.outdated_algorithm && <Outdated canWrite={canWrite} resource={resource} />}
      {view.view === "empty" && <p className="inside-lead">{summary.coverage === "truncated" ? "No files observed." : "No files here."}</p>}
      {view.view === "patterns" && <Coverage branch={view.branches[0] && { ...view.branches[0], href: at(folderPath(view.branches[0].name), "patterns") }} count={view.count} covered={view.covered} onDisk={onDisk} others={summary.other_entries} outside={view.outside} total={view.total}>
        {view.morePast !== undefined && <p className="inside-note">At most {view.morePast} patterns are shown. More exist, so some unmatched files have a pattern too: open a folder to see its own.</p>}
      </Coverage>}
      {view.view === "folders" && <>
        {/* A headline says how far patterns sum the path up; where they do not, that is said first. */}
        <p className="inside-lead">{view.found === 0
          ? "No pattern repeats here."
          : `${view.found === 1 ? "1 pattern repeats" : `${view.found} patterns repeat`} here, holding ${shareLabel(view.covered.files, view.total.files, "n/a")} of the files and ${shareLabel(view.covered.bytes, view.total.bytes, "n/a")} of the bytes: ${tooLittle(view.covered, view.total)} to sum this folder up.`}</p>
        <p className="inside-note">{!view.allDirect && view.direct && view.direct.bytes !== null && view.total.bytes !== null && view.direct.bytes > view.total.bytes - view.direct.bytes
            && `${formatBytes(view.direct.bytes, "unknown")} of its ${formatBytes(view.total.bytes, "unknown")} is in files directly in this folder. `}
          {summary.outside_unnamed_count > 0 && `${summary.outside_unnamed_count === 1 ? "1 of its files is an empty, invalid or folder-marker name" : `${summary.outside_unnamed_count.toLocaleString("en-US")} of its files are empty, invalid or folder-marker names`}. `}
          {listed}</p>
        <Folders view={view} />
      </>}
      {map(summary)}
      {view.view === "patterns" && <div className="inside-foot">
        {view.dominant && <p>One file is {shareLabel(view.dominant.bytes, view.total.bytes, "n/a")} of the bytes: <LocationLink className="font-mono inside-path" href={at([relativePath.replace(/\/$/, ""), view.dominant.path].filter(Boolean).join("/"), "files")}>{printablePath(view.dominant.path)}</LocationLink> ({formatBytes(view.dominant.bytes, "unknown")})</p>}
        {view.outsideUnnamed > 0 && <p>{view.outsideUnnamed.toLocaleString("en-US")} of the unmatched files {view.outsideUnnamed === 1 ? "has an empty, invalid or folder-marker name" : "have empty, invalid or folder-marker names"}.</p>}
        {summary.caps.includes("ambiguous_title") && <p>{vocabulary["ambiguous-title"].sentence}</p>}
        {summary.caps.flatMap((cap) => Object.hasOwn(CAP_SENTENCES, cap) ? [<p key={cap}>{CAP_SENTENCES[cap]}</p>] : [])}
      </div>}
      {/* No ownership split here: the usage read and the summary are two reads, and a refresh
          between them can move files without changing the inventory ID or a total. */}
    </>;
  } else if (large) {
    // A folder of a Bucket, or its root, that the server reads only when asked.
    body = <LargeFolder anyway={anyway} large={large} root={relativePath === ""} onTry={() => setTriedFor({ inventoryID: inventoryID ?? null })} resource={resource} target={target} tried={tried} />;
  } else if (relativePath === "" && (big || limit?.code === "PATH_PATTERNS_READ_LIMIT")) {
    // A Filesystem's root over the summary's limit has no patterns to give; its folders may.
    body = <p className="inside-lead">This storage holds more files than Varve reads to find patterns. Open a folder to see its patterns. {listed}</p>;
  } else if (big || limit || (!offered && counted)) {
    // No summary is no finding: it is said in the quiet line, under the command that lists the folders.
    body = <>
      <p className="inside-note">
        {limit?.code === "PATH_PATTERNS_TIME_LIMIT"
          ? `Reading this folder took longer than ${String(limit.body.details.limit_seconds ?? 30)} seconds, so no patterns are shown.`
          : limit ? `This folder holds more than the ${Number(limit.body.details.limit_entries ?? 1_000_000).toLocaleString("en-US")} entries Varve reads to find patterns, so it does not look for them. Open a folder to see its patterns.`
          : big && counted ? `${filesText(counted.subtree.file_count ?? 0)} here, more than the 1,000,000 Varve reads to find patterns, so it does not look for them. Open a folder to see its patterns.`
          : "This server does not look for patterns."}
        {" "}{listed}
      </p>
      <OwnSplit onDisk={onDisk} selfRegistered={selfRegistered} usage={counted} />
    </>;
  } else if (failed && withoutStoredTotals(failed)) {
    body = <p className="inside-lead">{withoutStoredTotalsText(withoutStoredTotals(failed)!, canWrite)}</p>;
  } else if (failed) {
    body = <AppError error={failed} />;
  } else if (rootSize === "pending") {
    // A root's card may be its command alone: nothing stands under it until that is known.
    body = null;
  } else {
    body = <InsideSkeleton />;
  }

  return <section aria-label="Patterns" className="inside patterns-lens">
    {body !== null && <div className="patterns-body">{body}</div>}
    {outside === null && rootSize !== "pending" && <div className="pattern-source">
      <CommandStrip className="pattern-command" command={command}>{null}</CommandStrip>
      {(summary ?? patterns.data ?? counted) && <span className="inside-source">inventory of <RelativeTime value={(summary ?? patterns.data ?? counted)!.observed_at} />{summary && !summary.estimate && summary.rows.length > 0 && <> · patterns learned from {summary.sampled_file_count.toLocaleString("en-US")} names</>}</span>}
    </div>}
  </section>;
}

function Figure({ children }: { children: ReactNode }) {
  return <span className="inside-figure">{children}</span>;
}

/** InsideSkeleton holds the answer's place while it is read, which can take seconds under a big folder. */
function InsideSkeleton({ note = "Reading the inventory…" }: { note?: string }) {
  return <div aria-label="Reading what is inside" className="inside-skeleton" role="status">
    <Skeleton className="inside-skeleton-lead" />
    {[72, 88, 64, 80].map((width) => <Skeleton className="inside-skeleton-row" key={width} style={{ width: `${width}%` }} />)}
    <span className="inside-note">{note}</span>
  </div>;
}

/** stoppedText says that a read asked for with Read anyway stopped early, and which objects its patterns are of (`read_stopped`). */
function stoppedText(summary: PathPatterns) {
  const stopped = summary.read_stopped!;
  const read = (summary.subtree.file_count ?? 0).toLocaleString("en-US");
  const of = stopped.file_count === null ? `the first ${read} objects` : `the first ${read} of ${stopped.file_count.toLocaleString("en-US")} objects`;
  return `Stopped reading early to answer within ${stopped.limit_seconds} seconds: what follows is of ${of} by name, so every count and size is a lower bound.`;
}

/**
 * LargeFolder is what Inside says of a folder of a Bucket the server does not read on request
 * (`getPathPatterns`, *A large path*): one line with its count and Read anyway, and what keeps its
 * patterns ready; once tried, the read while it lasts, or that it gave up without an answer.
 */
function LargeFolder({ anyway, large, onTry, resource, root, target, tried }: {
  anyway: UseQueryResult<PathPatterns>;
  large: NonNullable<ReturnType<typeof largeRefusal>>;
  onTry(): void;
  resource: StorageResource;
  /** root says the path is the Bucket's root, which the line names so. */
  root: boolean;
  /** target is the path as a command names it. */
  target: string;
  tried: boolean;
}) {
  const count = varveCommand(["inventory", "analyze", resource.slug ?? resource.id]).full;
  const register = varveCommand(["register", target]).full;
  // An analysis stores the patterns of a folder this large, registering it where it is not: not on a
  // read-only server. An analysis of a truncated inventory registers no folder by its objects, so a
  // folder that is not registered may need registering first.
  const canWrite = useCanWrite();
  const ready = canWrite && (large.reason === "not_registered" || large.reason === "not_analyzed")
    ? <> Running <code className="font-mono">{count}</code> keeps its patterns ready.{large.reason === "not_registered" && <> If they are still not stored, register it with <code className="font-mono">{register}</code> and analyze again.</>}</>
    : null;
  // An answer of another inventory than the page's is not this page's: it waits for its own.
  if (tried && (anyway.isFetching || anyway.data)) return <InsideSkeleton note="Reading the inventory, for up to 30 seconds…" />;

  const gaveUp = tried && anyway.error instanceof APIFailure && anyway.error.code === "PATH_PATTERNS_TIME_LIMIT" ? anyway.error : undefined;
  if (gaveUp) {
    const read = Number(gaveUp.body.details.entries_read ?? 0).toLocaleString("en-US");
    return <p className="inside-note">Gave up reading after {String(gaveUp.body.details.limit_seconds ?? 30)} seconds, having read {read} objects, before any pattern was found.{ready}</p>;
  }
  if (tried && anyway.error) return <AppError error={anyway.error} />;

  return <div className="inside-large">
    <p className="inside-note">
      {`${root ? "This Bucket" : "This folder"} holds ${large.files.toLocaleString("en-US")} objects, too many to describe on the spot.`}
      {ready}
    </p>
    <Button onClick={onTry} size="xs" variant="outline">Read anyway (up to 30 seconds)</Button>
  </div>;
}

/**
 * Estimate is the head of a stored summary whose patterns were estimated from a sample (`estimate`):
 * the share of the files they hold, that whether they sum the folder up is not decided, and, but
 * on a read-only server, the command that counts them.
 */
function Estimate({ canWrite, resource, summary }: { canWrite: boolean; resource: StorageResource; summary: PathPatterns }) {
  const estimate = summary.estimate!;
  const count = varveCommand(["inventory", "analyze", resource.slug ?? resource.id, "--pattern-counts", "fresh"]);
  return <div className="pattern-coverage">
    <p className="pattern-lead">{summary.rows.length === 0 ? "A sample of the names shows no pattern here"
      : <>{summary.rows.length === 1 ? "1 pattern matches" : `${summary.rows.length} patterns match`} an estimated <strong>{aboutShare(estimate.covered_file_share)}</strong> of the {filesText(summary.subtree.file_count ?? 0)}</>}</p>
    <span aria-hidden className="pattern-cover"><span style={{ width: `${estimate.covered_file_share * 100}%` }} /></span>
    <p className="inside-note">Based on {(estimate.largest_file_count + estimate.uniform_sample_size).toLocaleString("en-US")} sampled names. How much of the size they match is not known.</p>
    {canWrite && <details className="pattern-whole"><summary>Get exact counts</summary><CommandStrip className="pattern-command" command={count}>{null}</CommandStrip></details>}
  </div>;
}

/** Outdated says that another release's analysis found the stored patterns shown (`outdated_algorithm`), and, but on a read-only server, the command that finds them again. */
function Outdated({ canWrite, resource }: { canWrite: boolean; resource: StorageResource }) {
  const again = varveCommand(["inventory", "analyze", resource.slug ?? resource.id, "--pattern-counts", "fresh"]).full;
  return <p className="inside-note">Another release of Varve found these patterns; this one may find others.{canWrite && <> Running <code className="font-mono">{again}</code> finds them again.</>}</p>;
}

/** Folders is what the folders view says that the list under the card does not: that every file is directly here, and the largest files. */
function Folders({ view }: { view: FoldersView }) {
  return <div className="inside-foot">
    {view.allDirect && view.direct && <p>All {filesText(view.direct.files)} {view.direct.files === 1 ? "is" : "are"} directly in this folder, in no folder under it.</p>}
    {view.largest.length > 0 && <p>Largest files: {view.largest.map((file, index) => <Fragment key={file.path}>
      {index > 0 && ", "}<span className="font-mono inside-path">{printablePath(file.path)}</span> ({formatBytes(file.bytes, "unknown")})
    </Fragment>)}</p>}
  </div>;
}

/** OwnSplit says how much of the path its registered paths below hold and how much is under none of them. */
function OwnSplit({ onDisk, selfRegistered, usage }: { onDisk: boolean; selfRegistered: boolean | undefined; usage: PathUsage | undefined }) {
  const split = usage && selfRegistered !== undefined ? ownSplit(usage, onDisk, selfRegistered) : undefined;
  if (!split) return null;

  return <p className="inside-foot inside-split">
    In registered paths below: <Figure>{filesText(split.below.files)}</Figure> · {formatBytes(split.below.bytes, "unknown")}
    <span aria-hidden> — </span>
    in none of them: <Figure>{filesText(split.here.files)}</Figure> · {formatBytes(split.here.bytes, "unknown")}
  </p>;
}
