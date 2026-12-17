import type { UseQueryResult } from "@tanstack/react-query";
import { useCanWrite } from "../app/access";
import { ChevronRight } from "lucide-react";
import { Fragment, type ReactNode, useId, useState } from "react";
import type { components } from "../api/v1.gen";
import { vocabulary } from "../api/vocabulary.gen";
import { APIFailure, get, route } from "../api/v1/request";
import { AppError } from "../app/App";
import { notSized, notSizedText, type PathUsage } from "../api/v1/usage";
import { LocationLink } from "../components/LocationLink";
import { CommandStrip } from "../components/CommandLine";
import { pathSelector } from "../components/PathRowParts";
import { Skeleton } from "../components/ui/skeleton";
import type { StorageResource } from "../explorer/StorageExplorer";
import { outsideInventoryScope, scopeAddress } from "../inventories/scope";
import { varveCommand } from "../lib/command";
import { resourceHref } from "../navigation";
import { isBigOverview } from "../overview/analysis";
import { amount, type Amount, fieldLines, filesText, type FoldersView, type LayoutGroup, type LayoutsView, plainWords, share, sizeText, summaryView, titleParts } from "../overview/layoutNotation";
import { RelativeTime } from "../paths/RelativeTime";
import { linkAddress, rowAddress } from "../storage/addresses";

type PathLayouts = components["schemas"]["PathLayouts"];
type StorageKind = "filesystem" | "bucket";

/** CAP_SENTENCES say what a limit the answer met (`caps`) left out. */
const CAP_SENTENCES: Record<string, string> = {
  depth_limit: vocabulary["depth-limit"].sentence,
  field_limit: vocabulary["field-limit"].sentence,
  key_length: vocabulary["key-length"].sentence,
};

/** FIRST_LINES is how many layouts the table shows before its button for the rest, the largest ones, so the folder's own list stays on the first screen. */
const FIRST_LINES = 3;

/**
 * tooLittle says which share of a folder its layouts fall short in, as the summary weighs them:
 * they sum a folder up only where they hold half of its files and a quarter of its bytes. A
 * layout of a few large files holds nearly all the bytes and still too few of the files.
 */
function tooLittle(covered: Amount, total: Amount) {
  const files = covered.files * 2 < total.files;
  const bytes = covered.bytes !== null && total.bytes !== null && covered.bytes * 4 < total.bytes;
  return files && !bytes ? "too few of the files" : bytes && !files ? "too few of the bytes" : "too little";
}

/** filePatternsQuery reads a path's summary (`getLayouts`) from the inventory `inventoryID`, which its key names. */
export function filePatternsQuery(storageID: string, path: string, inventoryID: string | null | undefined) {
  return {
    queryKey: ["layouts", storageID, path, inventoryID] as const,
    queryFn: ({ signal }: { signal: AbortSignal }) => get<PathLayouts>(route`/storage/${storageID}/layouts`, { path }, signal),
    retry: false,
  };
}

/**
 * ownSplit divides what a path holds between the registered paths below it and the rest, where
 * the usage read already says so: for a path that is not registered, the files no registered path
 * holds (`unregistered`); for a registered one, its own figure when it is among the few the read
 * names (`registered`). Undefined where the read does not say, or where nothing is registered below.
 */
export function ownSplit(usage: PathUsage, onDisk: boolean, selfRegistered: boolean): { below: Amount; here: Amount } | undefined {
  const total = amount(usage.subtree, onDisk);
  const self = usage.registered.find((path) => path.path === usage.path);
  const here = self ? amount(self.own, onDisk) : !selfRegistered && usage.registered.length > 0 ? amount(usage.unregistered, onDisk) : undefined;
  if (!here || here.files >= total.files) return undefined;

  return { here, below: { files: total.files - here.files, bytes: total.bytes === null || here.bytes === null ? null : total.bytes - here.bytes } };
}

/**
 * WhatsInside is Varve's answer about what a folder or key prefix holds, the answer `varve summary`
 * prints, at the head of Inside: the layouts its file names repeat, with the files and bytes each
 * holds, or the sentence that no layout sums the folder up, and its largest files. The folders
 * directly under the path and the files directly in it are the list under this card, so the card
 * leaves them out. It names the command that prints the same. It reads the inventory in use, and
 * says so plainly where there is none, where the inventory does not cover the path, where the
 * path holds more files than a summary reads, and where reading took too long.
 */
export function WhatsInside({ kind, offered, patterns, relativePath, resource, rootSize, selfRegistered, usage }: {
  kind: StorageKind;
  /** offered says the server looks for layouts (its `layouts` feature). */
  offered: boolean;
  /** patterns is the path's summary read (filePatternsQuery), which the page asks beside its usage and its listing. */
  patterns: UseQueryResult<PathLayouts>;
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
  const limit = patterns.error instanceof APIFailure && (patterns.error.code === "LAYOUTS_TIME_LIMIT" || patterns.error.code === "LAYOUTS_ROW_LIMIT") ? patterns.error : undefined;
  // The command that prints this answer: the folders by size where a summary reads too many files.
  const command = varveCommand([big || limit?.code === "LAYOUTS_ROW_LIMIT" ? "du" : "summary", target]);

  // A summary of another inventory than the one the usage counts is not this page's: it waits for its own.
  const summary = patterns.data && (!counted || patterns.data.inventory_id === counted.inventory_id) ? patterns.data : undefined;
  const failed = patterns.error && !limit ? patterns.error : !summary && !counted ? usage.error : undefined;

  let body: ReactNode;
  if (outside !== null) {
    body = <p className="inside-lead">The inventory in use covers <code>{scopeAddress(kind, resource, outside)}</code> only, and this path is outside it.</p>;
  } else if (summary && !big) {
    const view = summaryView(summary, onDisk);
    body = <>
      {summary.coverage === "truncated" && counted?.unread_entries_only == null && <p className="inside-note">The inventory is incomplete, so every count and size here is a lower bound.</p>}
      {view.view === "empty" && <p className="inside-lead">No files here.</p>}
      {view.view === "layouts" && <Layouts ambiguous={summary.caps.includes("ambiguous_title")} folderHref={folderHref} onDisk={onDisk} view={view} total={view.total} />}
      {view.view === "folders" && <>
        {/* One rule: a summary leads Inside with a headline only where its layouts sum the folder up.
            Where they do not, that is no finding: it is said in the quiet line, and the list below leads. */}
        <p className="inside-note"><span>{view.found === 0
          ? "No layout repeats here."
          : `${view.found === 1 ? "1 layout repeats" : `${view.found} layouts repeat`} here, holding ${share(view.covered.files, view.total.files)} of the files and ${share(view.covered.bytes, view.total.bytes)} of the bytes: ${tooLittle(view.covered, view.total)} to sum this folder up.`}</span>
          {" "}{view.allDirect ? "Its files are listed below."
            : view.direct && view.direct.bytes !== null && view.total.bytes !== null && view.direct.bytes > view.total.bytes - view.direct.bytes
            ? `${sizeText(view.direct.bytes)} of its ${sizeText(view.total.bytes)} is in files directly in this folder.`
            : "Its folders and files are listed below."}
          {summary.outside_unnamed_count > 0 && ` ${summary.outside_unnamed_count === 1 ? "1 of its files is an empty, invalid or folder-marker name" : `${summary.outside_unnamed_count.toLocaleString("en-US")} of its files are empty, invalid or folder-marker names`}.`}</p>
        <Folders view={view} />
      </>}
      {view.view === "layouts" && summary.caps.some((cap) => Object.hasOwn(CAP_SENTENCES, cap)) && <div className="inside-foot">
        {summary.caps.flatMap((cap) => Object.hasOwn(CAP_SENTENCES, cap) ? [<p key={cap}>{CAP_SENTENCES[cap]}</p>] : [])}
      </div>}
      <OwnSplit onDisk={onDisk} selfRegistered={selfRegistered} usage={counted} />
    </>;
  } else if (relativePath === "" && (big || limit?.code === "LAYOUTS_ROW_LIMIT")) {
    // A storage's root over the summary's limit says nothing: the command over the list is its whole card.
    body = null;
  } else if (big || limit || (!offered && counted)) {
    // No summary is no finding: it is said in the quiet line, under the command that lists the folders.
    body = <>
      <p className="inside-note">
        {limit?.code === "LAYOUTS_TIME_LIMIT"
          ? `Reading this folder took longer than ${String(limit.body.details.limit_seconds ?? 30)} seconds, so no layouts are shown.`
          : limit ? `This folder holds more than the ${Number(limit.body.details.limit_rows ?? 1_000_000).toLocaleString("en-US")} entries a summary reads, so no layouts are looked for. Open a folder to see its layouts.`
          : big && counted ? `${filesText(counted.subtree.file_count ?? 0)} here, more than the 1,000,000 a summary reads, so no layouts are looked for. Open a folder to see its layouts.`
          : "This server does not look for layouts."}
        {" "}Its folders are listed below.
      </p>
      <OwnSplit onDisk={onDisk} selfRegistered={selfRegistered} usage={counted} />
    </>;
  } else if (failed && notSized(failed)) {
    body = <p className="inside-lead">{notSizedText(notSized(failed)!, canWrite)}</p>;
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
        {(patterns.data ?? counted) && <span className="inside-source">inventory of <RelativeTime value={(patterns.data ?? counted)!.observed_at} /></span>}
      </CommandStrip>}
      {body !== null && <div className="inside-body">{body}</div>}
    </div>
  </section>;
}

function Figure({ children }: { children: ReactNode }) {
  return <span className="inside-figure">{children}</span>;
}

/** InsideSkeleton holds the answer's place while it is read, which can take seconds under a big folder. */
function InsideSkeleton() {
  return <div aria-label="Reading what is inside" className="inside-skeleton" role="status">
    <Skeleton className="inside-skeleton-lead" />
    {[72, 88, 64, 80].map((width) => <Skeleton className="inside-skeleton-row" key={width} style={{ width: `${width}%` }} />)}
    <span className="inside-note">Reading the inventory…</span>
  </div>;
}

/** Title is a layout's title in monospace, breaking after a `/`, each brace tinted. */
function Title({ title }: { title: string }) {
  return <>{titleParts(title).map((part, index) => part.brace
    ? <span className="inside-brace" key={index}>{part.text}</span>
    : <Fragment key={index}>{part.text.split("/").map((piece, at, pieces) => <Fragment key={at}>{piece}{at < pieces.length - 1 && <>/<wbr /></>}</Fragment>)}</Fragment>)}</>;
}

/** Layouts is the layouts view: the sentence of what all layouts hold, the table, the smaller layouts, and what is outside. */
function Layouts({ ambiguous, folderHref, onDisk, total, view }: {
  /** ambiguous says some layouts would read the same and one of them was shown, which the CLI says with `--all` alone: a footnote of the smaller layouts, once they are shown. */
  ambiguous: boolean;
  /** folderHref addresses a folder directly under the path. */
  folderHref(name: string): string;
  onDisk: boolean;
  total: Amount;
  view: LayoutsView;
}) {
  const [all, setAll] = useState(false);
  const [smaller, setSmaller] = useState(false);
  // Collapsed, the table keeps the layouts that hold the most bytes, in the order the command prints
  // them, which is by files: the command on the card still prints these rows, in this order, among its own.
  const largest = [...view.shown].sort((left, right) => (right.amount.bytes ?? 0) - (left.amount.bytes ?? 0) || right.amount.files - left.amount.files).slice(0, FIRST_LINES);
  const shown = all ? [...view.shown, ...(smaller ? view.smaller : [])] : view.shown.filter((group) => largest.includes(group));
  const more = view.shown.length - shown.length;

  return <>
    <p className="inside-lead">
      <Figure>{view.count === 1 ? "1 layout holds" : `${view.count} layouts hold`} {filesText(view.covered.files)}</Figure> ({share(view.covered.files, total.files)})
      {view.covered.bytes !== null && <> · <Figure>{sizeText(view.covered.bytes)}</Figure> ({share(view.covered.bytes, total.bytes)})</>}
      <span className="inside-aside"> · from {view.sampled.toLocaleString("en-US")} sampled names</span>
      {!all && more > 0 && <span className="inside-aside"> · the {FIRST_LINES} largest shown</span>}
    </p>
    <table aria-label="Layouts" className="inside-table">
      <thead>
        <tr><th className="inside-number" scope="col">Files</th><th className="inside-number" scope="col">{onDisk ? "On disk" : "Size"}</th><th className="inside-layout-head" scope="col">Layout</th></tr>
      </thead>
      <tbody>
        {shown.map((group) => <LayoutRow group={group} key={group.rows[0].template} />)}
      </tbody>
    </table>
    {/* Collapsed, the card is its headline and first layouts, so the folder's own list stays on the first screen; the button opens the other layouts and what lies outside them. */}
    {/* One control folds the card back, whatever was opened inside it. */}
    <button aria-expanded={all} className="inside-more" onClick={() => { setAll(!all); setSmaller(false); }} type="button">{all ? "Show less" : more > 0 ? `Show ${more} more ${more === 1 ? "layout" : "layouts"}` : "Show more"}</button>
    {all && <div className="inside-foot">
      {/* The example is a file of the first layout, so it stands before what is outside every layout. */}
      {view.example && <p>The first layout holds, for example, <span className="font-mono inside-path">{view.example}</span></p>}
      {view.smaller.length > 0 && <p>
        + {view.smaller.length} smaller {view.smaller.length === 1 ? "layout" : "layouts"} · {filesText(view.smallerAmount.files)} · {sizeText(view.smallerAmount.bytes)}
        {view.morePast !== undefined && ` · more past the limit of ${view.morePast}`}
        {" · "}<button aria-expanded={smaller} className="inside-inline" onClick={() => setSmaller(!smaller)} type="button">{smaller ? "hide them" : "show them"}</button>
      </p>}
      <p>
        Outside {view.count === 1 ? "the layout" : `all ${view.count} layouts`}: {filesText(view.outside.files)} · {sizeText(view.outside.bytes)}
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

/** LayoutRow is one line of the layouts table; it opens on its varying parts, as `--fields` profiles them, and its example files. */
function LayoutRow({ group }: { group: LayoutGroup }) {
  const [open, setOpen] = useState(false);
  const detailsID = useId();

  return <>
    <tr className="inside-row" data-open={open || undefined}>
      <td className="inside-number">{group.amount.files.toLocaleString("en-US")}</td>
      <td className="inside-number">{sizeText(group.amount.bytes)}</td>
      <td>
        <button aria-controls={detailsID} aria-expanded={open} aria-label={group.title} className="inside-layout font-mono" onClick={() => setOpen(!open)} title={open ? "Hide its values and examples" : "Show its values and examples"} type="button">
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
          return <div className="inside-detail" key={row.template}>
            {group.members.length > 0 && <p className="inside-detail-head">in the <span className="font-mono">{group.members[index].suffix}</span> files</p>}
            {fields.length > 0 && <dl className="inside-fields">
              {fields.map((field, at) => <div key={at}>
                <dt><span className="inside-brace font-mono" title={field.detail.includes("every one of") ? vocabulary["range-complete"].sentence : undefined}>{field.brace}</span></dt>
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
