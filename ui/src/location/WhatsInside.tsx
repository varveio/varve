import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useCanWrite } from "../app/access";
import { ChevronRight } from "lucide-react";
import { Fragment, type ReactNode, useId, useState } from "react";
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
import { amount, type Amount, bucketRemainder, fieldLines, filesText, type FoldersView, type PatternGroup, type PatternsView, plainWords, share, sizeText, summaryView, titleParts } from "../overview/patternNotation";
import { savedSizeBound } from "../paths/metrics";
import { RelativeTime } from "../paths/RelativeTime";
import { linkAddress, rowAddress } from "../storage/addresses";

type PathPatterns = components["schemas"]["PathPatterns"];
type StorageKind = "filesystem" | "bucket";

/** CAP_SENTENCES say what a limit the answer met (`caps`) left out. */
const CAP_SENTENCES: Record<string, string> = {
  depth_limit: vocabulary["depth-limit"].sentence,
  field_limit: vocabulary["field-limit"].sentence,
  key_length: vocabulary["key-length"].sentence,
};

/** FIRST_LINES is how many patterns the table shows before its button for the rest, the largest ones, so the folder's own list stays on the first screen. */
const FIRST_LINES = 3;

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
function largeRefusal(error: unknown) {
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

// A refresh can change the listing under one inventory ID between the two reads.
// A read that stopped early describes only the first objects, while usage counts the whole path.
function canSplit(summary: PathPatterns, usage: PathUsage) {
  const { subtree } = summary;
  return !summary.read_stopped && summary.path === usage.path && summary.observed_at === usage.observed_at
    && summary.coverage === usage.coverage && summary.unread_entries_only === usage.unread_entries_only
    && subtree.file_count === usage.subtree.file_count && subtree.size_bytes === usage.subtree.size_bytes
    && subtree.allocated_bytes === usage.subtree.allocated_bytes && subtree.unsized_files === usage.subtree.unsized_files
    && subtree.unmeasured_entries === usage.subtree.unmeasured_entries;
}

/**
 * WhatsInside is Varve's answer about what a folder or key prefix holds, the answer `varve summary`
 * prints, at the head of Inside: the patterns its file names repeat, with the files and bytes each
 * holds, or the sentence that no pattern sums the folder up, and its largest files. The folders
 * directly under the path and the files directly in it are the list under this card, so the card
 * leaves them out. It names the command that prints the same. It reads the inventory in use, and
 * says so plainly where there is none, where the inventory does not cover the path, where the
 * path holds more files than a summary reads, and where reading took too long. A folder of a Bucket
 * that the server does not read on request it says so of in one line, with Read anyway, which reads it
 * within the operation's time limit, once asked.
 */
export function WhatsInside({ inventoryID, kind, offered, patterns, relativePath, resource, rootSize, selfRegistered, usage }: {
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
  const onDisk = kind === "filesystem";
  // An answer without its figures is no answer.
  const counted = usage.data?.subtree ? usage.data : undefined;
  const big = isBigOverview(counted) || rootSize === "over";
  const target = pathSelector(kind, rowAddress(resource, relativePath), relativePath, resource.id);

  const folderPath = (name: string) => kind === "filesystem" ? [relativePath, name].filter(Boolean).join("/") : `${relativePath}${name}/`;
  const folderHref = (name: string) => resourceHref(kind, linkAddress(resource, folderPath(name)), folderPath(name));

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
    ? ["summary", target, ...(tried ? ["--read-large"] : [])]
    : [!summary && (big || limit?.code === "PATH_PATTERNS_READ_LIMIT") ? "du" : "summary", target]);
  const failed = patterns.error && !limit && !large ? patterns.error : !summary && !counted ? usage.error : undefined;

  let body: ReactNode;
  if (outside !== null) {
    body = <p className="inside-lead">The inventory in use covers <code>{scopeAddress(kind, resource, outside)}</code> only, and this path is outside it.</p>;
  } else if (summary?.estimate) {
    body = <>
      {savedSizeBound(summary) && <p className="inside-note">The inventory is incomplete, so every count and size here is a lower bound.</p>}
      <Estimate canWrite={canWrite} resource={resource} summary={summary} />
    </>;
  } else if (summary) {
    // A summary of a path of any size is shown: one over the files a summary reads is the record's, or the one a person asked for.
    const view = summaryView(summary, onDisk);
    const missing = onDisk ? summary.subtree.unmeasured_entries : summary.subtree.unsized_files;
    body = <>
      {summary.read_stopped
        ? <p className="inside-note">{stoppedText(summary)}</p>
        : savedSizeBound(summary) && <p className="inside-note">The inventory is incomplete, so every count and size here is a lower bound.</p>}
      {missing > 0 && <p className="inside-note">{onDisk
        ? `Disk usage excludes ${missing.toLocaleString("en-US")} ${missing === 1 ? "entry" : "entries"} with no recorded allocation.`
        : `Sizes exclude ${filesText(missing)} with no recorded length.`}</p>}
      {view.view === "empty" && <p className="inside-lead">{summary.coverage === "truncated" ? "No files observed." : "No files here."}</p>}
      {view.view === "patterns" && <Patterns ambiguous={summary.caps.includes("ambiguous_title")} folderHref={folderHref} onDisk={onDisk} view={view} total={view.total} />}
      {view.view === "folders" && <>
        {/* One rule: a summary leads Inside with a headline only where its patterns sum the folder up.
            Where they do not, that is no finding: it is said in the quiet line, and the list below leads. */}
        <p className="inside-note"><span>{view.found === 0
          ? "No pattern repeats here."
          : `${view.found === 1 ? "1 pattern repeats" : `${view.found} patterns repeat`} here, holding ${share(view.covered.files, view.total.files)} of the files and ${share(view.covered.bytes, view.total.bytes)} of the bytes: ${tooLittle(view.covered, view.total)} to sum this folder up.`}</span>
          {" "}{view.allDirect ? "Its files are listed below."
            : view.direct && view.direct.bytes !== null && view.total.bytes !== null && view.direct.bytes > view.total.bytes - view.direct.bytes
            ? `${sizeText(view.direct.bytes)} of its ${sizeText(view.total.bytes)} is in files directly in this folder.`
            : "Its folders and files are listed below."}
          {summary.outside_unnamed_count > 0 && ` ${summary.outside_unnamed_count === 1 ? "1 of its files is an empty, invalid or folder-marker name" : `${summary.outside_unnamed_count.toLocaleString("en-US")} of its files are empty, invalid or folder-marker names`}.`}</p>
        <Folders view={view} />
      </>}
      {view.view === "patterns" && summary.caps.some((cap) => Object.hasOwn(CAP_SENTENCES, cap)) && <div className="inside-foot">
        {summary.caps.flatMap((cap) => Object.hasOwn(CAP_SENTENCES, cap) ? [<p key={cap}>{CAP_SENTENCES[cap]}</p>] : [])}
      </div>}
      {counted && canSplit(summary, counted) && <OwnSplit onDisk={onDisk} selfRegistered={selfRegistered} usage={counted} />}
    </>;
  } else if (large) {
    // A folder of a Bucket, or its root, that the server reads only when asked.
    body = <LargeFolder anyway={anyway} large={large} root={relativePath === ""} onTry={() => setTriedFor({ inventoryID: inventoryID ?? null })} resource={resource} target={target} tried={tried} />;
  } else if (relativePath === "" && (big || limit?.code === "PATH_PATTERNS_READ_LIMIT")) {
    // A storage's root over the summary's limit says nothing: the command over the list is its whole card.
    body = null;
  } else if (big || limit || (!offered && counted)) {
    // No summary is no finding: it is said in the quiet line, under the command that lists the folders.
    body = <>
      <p className="inside-note">
        {limit?.code === "PATH_PATTERNS_TIME_LIMIT"
          ? `Reading this folder took longer than ${String(limit.body.details.limit_seconds ?? 30)} seconds, so no patterns are shown.`
          : limit ? `This folder holds more than the ${Number(limit.body.details.limit_entries ?? 1_000_000).toLocaleString("en-US")} entries a summary reads, so no patterns are looked for. Open a folder to see its patterns.`
          : big && counted ? `${filesText(counted.subtree.file_count ?? 0)} here, more than the 1,000,000 a summary reads, so no patterns are looked for. Open a folder to see its patterns.`
          : "This server does not look for patterns."}
        {" "}Its folders are listed below.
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

  return <section aria-label="What’s inside" className="inside">
    <div className="inside-card panel">
      {outside === null && rootSize === "pending" && <div aria-hidden className="command-strip inside-command"><Skeleton className="inside-skeleton-command" /></div>}
      {outside === null && rootSize !== "pending" && <CommandStrip className="inside-command" command={command}>
        {(summary ?? patterns.data ?? counted) && <span className="inside-source">inventory of <RelativeTime value={(summary ?? patterns.data ?? counted)!.observed_at} /></span>}
      </CommandStrip>}
      {body !== null && <div className="inside-body">{body}</div>}
    </div>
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
  const count = varveCommand(["inventory", "analyze", resource.slug ?? resource.id]).shown;
  const register = varveCommand(["register", target]).shown;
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
    return <p className="inside-note">Gave up reading after {String(gaveUp.body.details.limit_seconds ?? 30)} seconds, having read {read} objects, before any pattern was found.{ready} Its folders are listed below.</p>;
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

/** Title is a pattern's title in monospace, breaking after a `/`, each brace tinted. */
function Title({ title }: { title: string }) {
  return <>{titleParts(title).map((part, index) => part.brace
    ? <span className="inside-brace" key={index}>{part.text}</span>
    : <Fragment key={index}>{part.text.split("/").map((piece, at, pieces) => <Fragment key={at}>{piece}{at < pieces.length - 1 && <>/<wbr /></>}</Fragment>)}</Fragment>)}</>;
}

/** Patterns is the patterns view: the sentence of what all patterns hold, the table, the smaller patterns, and what is outside. */
function Patterns({ ambiguous, folderHref, onDisk, total, view }: {
  /** ambiguous says some patterns would read the same and one of them was shown, which the CLI says with `--all` alone: a footnote of the smaller patterns, once they are shown. */
  ambiguous: boolean;
  /** folderHref addresses a folder directly under the path. */
  folderHref(name: string): string;
  onDisk: boolean;
  total: Amount;
  view: PatternsView;
}) {
  const [all, setAll] = useState(false);
  const [smaller, setSmaller] = useState(false);
  // Collapsed, the table keeps the patterns that hold the most bytes, in the order the command prints
  // them, which is by files: the command on the card still prints these rows, in this order, among its own.
  const largest = [...view.shown].sort((left, right) => (right.amount.bytes ?? 0) - (left.amount.bytes ?? 0) || right.amount.files - left.amount.files).slice(0, FIRST_LINES);
  const shown = all ? [...view.shown, ...(smaller ? view.smaller : [])] : view.shown.filter((group) => largest.includes(group));
  const more = view.shown.length - shown.length;

  return <>
    <p className="inside-lead">
      <Figure>{view.count === 1 ? "1 pattern holds" : `${view.count} patterns hold`} {filesText(view.covered.files)}</Figure> ({share(view.covered.files, total.files)})
      {view.covered.bytes !== null && <> · <Figure>{sizeText(view.covered.bytes)}</Figure> ({share(view.covered.bytes, total.bytes)})</>}
      <span className="inside-aside"> · from {view.sampled.toLocaleString("en-US")} sampled names</span>
      {!all && more > 0 && <span className="inside-aside"> · the {FIRST_LINES} largest shown</span>}
    </p>
    <table aria-label="Patterns" className="inside-table">
      <thead>
        <tr><th className="inside-number" scope="col">Files</th><th className="inside-number" scope="col">{onDisk ? "On disk" : "Size"}</th><th className="inside-pattern-head" scope="col">Pattern</th></tr>
      </thead>
      <tbody>
        {shown.map((group) => <PathPatternRow group={group} key={group.rows[0].pattern} />)}
      </tbody>
    </table>
    {/* Collapsed, the card is its headline and first patterns, so the folder's own list stays on the first screen; the button opens the other patterns and what lies outside them. */}
    {/* One control folds the card back, whatever was opened inside it. */}
    <button aria-expanded={all} className="inside-more" onClick={() => { setAll(!all); setSmaller(false); }} type="button">{all ? "Show less" : more > 0 ? `Show ${more} more ${more === 1 ? "pattern" : "patterns"}` : "Show more"}</button>
    {all && <div className="inside-foot">
      {/* The example is a file of the first pattern, so it stands before what is outside every pattern. */}
      {view.example && <p>The first pattern holds, for example, <span className="font-mono inside-path">{view.example}</span></p>}
      {view.smaller.length > 0 && <p>
        + {view.smaller.length} smaller {view.smaller.length === 1 ? "pattern" : "patterns"} · {filesText(view.smallerAmount.files)} · {sizeText(view.smallerAmount.bytes)}
        {view.morePast !== undefined && ` · more past the limit of ${view.morePast}`}
        {" · "}<button aria-expanded={smaller} className="inside-inline" onClick={() => setSmaller(!smaller)} type="button">{smaller ? "hide them" : "show them"}</button>
      </p>}
      <p>
        Outside {view.count === 1 ? "the pattern" : `all ${view.count} patterns`}: {filesText(view.outside.files)} · {sizeText(view.outside.bytes)}
        {view.outsideUnnamed > 0 && ` · ${view.outsideUnnamed.toLocaleString("en-US")} empty, invalid or folder-marker ${view.outsideUnnamed === 1 ? "name" : "names"}`}
        {view.branches.length > 0 && <> · largest share in {view.branches.map((branch, index) => <Fragment key={branch.name}>
          {index > 0 && ", "}<LocationLink className="inside-folder font-mono" href={folderHref(branch.name)}>{branch.name}/</LocationLink> ({sizeText(branch.bytes)})
        </Fragment>)}</>}
      </p>
      {view.dominant && <p>One file is {share(view.dominant.bytes, total.bytes)} of the bytes: <span className="font-mono inside-path">{view.dominant.path}</span> ({sizeText(view.dominant.bytes)})</p>}
      {ambiguous && smaller && <p className="inside-footnote">{vocabulary["ambiguous-title"].sentence}</p>}
    </div>}
  </>;
}

/** PathPatternRow is one line of the patterns table; it opens on its varying parts, as `--fields` details them, and its example files. */
function PathPatternRow({ group }: { group: PatternGroup }) {
  const [open, setOpen] = useState(false);
  const detailsID = useId();

  return <>
    <tr className="inside-row" data-open={open || undefined}>
      <td className="inside-number">{group.amount.files.toLocaleString("en-US")}</td>
      <td className="inside-number">{sizeText(group.amount.bytes)}</td>
      <td>
        <button aria-controls={detailsID} aria-expanded={open} aria-label={group.title} className="inside-pattern font-mono" onClick={() => setOpen(!open)} title={open ? "Hide its values and examples" : "Show its values and examples"} type="button">
          <ChevronRight aria-hidden /><span><Title title={group.title} /></span>
        </button>
        {plainWords(group.title) && <p className="inside-members inside-plain">{plainWords(group.title)}</p>}
        {group.members.length > 0 && <p className="inside-members">{group.members.map((member, index) => <Fragment key={member.suffix}>
          {index > 0 && " | "}<span className="font-mono">{member.suffix}</span> {filesText(member.amount.files)} · {sizeText(member.amount.bytes)}
        </Fragment>)}</p>}
      </td>
    </tr>
    {open && <tr className="inside-details" id={detailsID}>
      <td colSpan={2} />
      <td>
        {group.rows.map((row, index) => {
          const fields = fieldLines(row);
          return <div className="inside-detail" key={row.pattern}>
            {group.members.length > 0 && <p className="inside-detail-head">in the <span className="font-mono">{group.members[index].suffix}</span> files</p>}
            {fields.length > 0 && <dl className="inside-fields">
              {fields.map((field, at) => <div key={at}>
                <dt><span className="inside-brace font-mono" title={field.detail.includes(", none missing") ? vocabulary["range-complete"].sentence : undefined}>{field.brace}</span></dt>
                <dd>
                  <span className="inside-kind">{field.kind}</span> {field.detail}
                  {field.values.length > 0 && <> · commonest {field.values.map((value, n) => <Fragment key={value.value}>{n > 0 && ", "}<span className="font-mono inside-path">{value.value}</span> ({filesText(value.files)})</Fragment>)}</>}
                </dd>
              </div>)}
            </dl>}
            <ul aria-label="Example files" className="inside-examples">
              {row.examples.map((example) => <li className="font-mono inside-path" key={example}>{example}</li>)}
            </ul>
          </div>;
        })}
      </td>
    </tr>}
  </>;
}

/**
 * Estimate is a stored summary whose patterns were estimated from a sample (`estimate`): each pattern
 * with its estimated share of the files and no size, never through the counted patterns view, the
 * sentence that whether they sum the folder up is not decided, and, but on a read-only server, the
 * command that counts them.
 */
function Estimate({ canWrite, resource, summary }: { canWrite: boolean; resource: StorageResource; summary: PathPatterns }) {
  const estimate = summary.estimate!;
  const about = (share: number) => share > 0 && share < 0.005 ? "<1%" : `~${Math.round(share * 100)}%`;
  const count = varveCommand(["inventory", "analyze", resource.slug ?? resource.id, "--pattern-counts", "fresh"]);
  return <>
    <p className="inside-lead">
      {summary.rows.length === 0 ? "A sample of the names shows no pattern here."
        : <><Figure>{`${summary.rows.length === 1 ? "1 pattern holds" : `${summary.rows.length} patterns hold`} ${about(estimate.covered_file_share) === "<1%" ? "under 1%" : `about ${about(estimate.covered_file_share).replace("~", "")}`}`}</Figure> of the {filesText(summary.subtree.file_count ?? 0)}</>}
      <span className="inside-aside"> · estimated from {(estimate.largest_file_count + estimate.uniform_sample_size).toLocaleString("en-US")} sampled names</span>
    </p>
    {summary.rows.length > 0 && <table aria-label="Estimated patterns" className="inside-table">
      <thead>
        <tr><th className="inside-number" scope="col">Files</th><th className="inside-pattern-head" scope="col">Pattern</th></tr>
      </thead>
      <tbody>
        {summary.rows.map((row) => <tr className="inside-row" key={row.pattern}>
          <td className="inside-number">{about(row.estimated_file_share ?? 0)}</td>
          <td className="font-mono"><Title title={row.pattern} /></td>
        </tr>)}
      </tbody>
    </table>}
    {/* A read-only server analyzes nothing: it offers no analysis. */}
    <p className="inside-note">No file was counted and no share of the bytes is estimated, so whether these patterns sum this folder up is not decided.{canWrite && <> To count them exactly: <code className="font-mono">{count.shown}</code></>}</p>
  </>;
}

/** Folders is what the folders view says that the list under the card does not: that every file is directly here, and the largest files. */
function Folders({ view }: { view: FoldersView }) {
  return <div className="inside-foot">
    {view.allDirect && view.direct && <p>All {filesText(view.direct.files)} {view.direct.files === 1 ? "is" : "are"} directly in this folder, in no folder under it.</p>}
    {view.largest.length > 0 && <p>Largest files: {view.largest.map((file, index) => <Fragment key={file.path}>
      {index > 0 && ", "}<span className="font-mono inside-path">{file.path}</span> ({sizeText(file.bytes)})
    </Fragment>)}</p>}
  </div>;
}

/** OwnSplit says how much of the path its registered paths below hold and how much is under none of them. */
function OwnSplit({ onDisk, selfRegistered, usage }: { onDisk: boolean; selfRegistered: boolean | undefined; usage: PathUsage | undefined }) {
  const split = usage && selfRegistered !== undefined ? ownSplit(usage, onDisk, selfRegistered) : undefined;
  if (!split) return null;

  return <p className="inside-foot inside-split">
    In registered paths below: <Figure>{filesText(split.below.files)}</Figure> · {sizeText(split.below.bytes)}
    <span aria-hidden> — </span>
    in none of them: <Figure>{filesText(split.here.files)}</Figure> · {sizeText(split.here.bytes)}
  </p>;
}
