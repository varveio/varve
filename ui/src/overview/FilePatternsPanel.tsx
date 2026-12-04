import { Fragment, useId, useState } from "react";
import { vocabulary } from "../api/vocabulary.gen";
import { useQuery } from "@tanstack/react-query";
import type { components } from "../api/v1.gen";
import { get, route } from "../api/v1/request";
import { LocationLink } from "../components/LocationLink";
import { LoadingRegion, Notice } from "../components/ui/region";
import type { StorageResource } from "../explorer/StorageExplorer";
import { outsideInventoryScope } from "../inventories/scope";
import type { StorageKind } from "../inventories/model";
import { askedOverviewFilters, browseState, overviewState, resourceHref, type RecordSearch } from "../navigation";
import { formatBytes } from "../paths/metrics";
import { linkAddress } from "../storage/addresses";
import { useRecordMachine } from "../storage/machines";
import type { PathUsage } from "../api/v1/usage";
import { isBigOverview } from "./analysis";
import { shareLabel } from "./charts";
import { middleShortened, templateSegments, type Segment } from "./summaryTemplate";

type FilePatternSummary = components["schemas"]["FilePatternSummary"];
type Row = components["schemas"]["FilePatternSummaryRow"];
type Field = components["schemas"]["FilePatternSummaryField"];
type Measure = components["schemas"]["Measure"];

/** Noun is what the panel calls one of the things it counts: a Bucket's object, a Filesystem's file. */
type Noun = "object" | "file";

const FIRST_LINES = 6;

function getFilePatterns(storageID: string, path: string, signal: AbortSignal) {
  return get<FilePatternSummary>(route`/storage/${storageID}/file-patterns`, { path }, signal);
}

/**
 * FilePatternsPanel shows the repeating layouts of a folder or a Bucket prefix when the record offers them. It is
 * open on Bucket Overview. Elsewhere the disclosure starts closed. It reads the answer only once open.
 * It counts objects on a Bucket and files on a Filesystem, as the rest of the product does. On a
 * big Overview it shows a notice without reading patterns. Other filtered Overviews hide the panel.
 */
export function FilePatternsPanel({ kind, overview, plain, relativePath, resource, search }: { kind: StorageKind; overview: boolean; plain?: PathUsage; relativePath: string; resource: StorageResource; search: RecordSearch }) {
  const { features } = useRecordMachine();
  const [open, setOpen] = useState(overview && kind === "bucket");
  const bodyID = useId();
  const big = overview && isBigOverview(plain);
  const enabled = features.includes("file-patterns") && (!overview || big || askedOverviewFilters(search).length === 0);
  const noun: Noun = kind === "bucket" ? "object" : "file";
  const summary = useQuery({
    queryKey: ["file-patterns", resource.id, relativePath, plain?.inventory_id],
    queryFn: ({ signal }) => getFilePatterns(resource.id, relativePath, signal),
    enabled: enabled && open && !big && (!overview || plain !== undefined),
  });
  if (!enabled || (overview && !plain) || (!big && outsideInventoryScope(summary.error, resource.id))) return null;

  if (big) return <section aria-label="File patterns" className="panel overview-panel summary-panel">
    <div className="overview-panel-head"><h2 className="section-title">File patterns</h2></div>
    <div className="summary-body">
      <p>Too many {noun}s here to look for patterns. Open a {noun === "object" ? "prefix" : "folder"} to see its patterns.</p>
    </div>
  </section>;

  const folderHref = (name: string) => {
    const path = kind === "filesystem" ? [relativePath, name].filter(Boolean).join("/") : `${relativePath}${name}/`;
    return resourceHref(kind, linkAddress(resource, path), path, overview ? overviewState(search) : browseState(search));
  };

  return <section aria-label="File patterns" className="panel overview-panel summary-panel">
    <div className="overview-panel-head">
      <h2 className="section-title">
        <button aria-controls={bodyID} aria-expanded={open} className="summary-toggle" onClick={() => setOpen(!open)} type="button">File patterns</button>
      </h2>
    </div>
    {open && <div className="summary-body" id={bodyID}>
      {summary.isPending && <LoadingRegion label="Reading layouts" />}
      {summary.error && <Notice kind="error">{summary.error.message}</Notice>}
      {summary.data && (!overview || summary.data.inventory_id === plain?.inventory_id) && <FilePatternsContents folderHref={folderHref} noun={noun} report={summary.data} />}
    </div>}
  </section>;
}

function FilePatternsContents({ folderHref, noun, report }: { folderHref(name: string): string; noun: Noun; report: FilePatternSummary }) {
  const truncated = report.coverage === "truncated" && <p className="overview-note">The inventory is incomplete, so known sizes and counts are lower bounds and shares are of the {noun}s and bytes it lists.</p>;
  if (report.subtree.file_count === 0) {
    return <>{truncated}<p className="overview-takeaway">
      {truncated && noun === "file"
        ? "This inventory lists no file under this folder that the summary could count."
        : `This inventory lists no ${noun}s under this folder.`}
    </p></>;
  }

  if (report.abstained) {
    const confirmed = report.immediate_folders.filter((folder) => folder.layout_confirmed === true);
    return <>
      {truncated}
      <p className="overview-takeaway">
        No one layout describes this folder{confirmed.length === 0 ? "." : "; "}
        {confirmed.map((folder, i) => <Fragment key={folder.name}>
          {i > 0 && (i === confirmed.length - 1 ? " and " : ", ")}
          <LocationLink className="font-mono" href={folderHref(folder.name)}>{folder.name}/</LocationLink>
        </Fragment>)}
        {confirmed.length > 0 && (confirmed.length === 1 ? " has its own." : " have their own.")}
      </p>
    </>;
  }

  return <>
    {truncated}
    <Coverage layouts={report.rows.length} noun={noun} report={report} />
    <LayoutList noun={noun} rows={report.rows} />
    <Remainder folderHref={folderHref} noun={noun} report={report} />
  </>;
}

/** Coverage says in one sentence how much of the folder the layouts hold, and how to read them. */
function Coverage({ layouts, noun, report }: { layouts: number; noun: Noun; report: FilePatternSummary }) {
  const files = shareLabel(report.covered.file_count, report.subtree.file_count);
  const covered = shownBytes(report.covered, noun);
  const whole = shownBytes(report.subtree, noun);
  const bytes = covered === null || whole === null ? null : shareLabel(covered, whole);

  return <div>
    <p className="overview-takeaway">
      {layouts === 1 ? "1 layout holds" : `${layouts} layouts hold`} {files} of the {noun}s{bytes !== null && ` and ${bytes} of the bytes`} here.
    </p>
    <p className="overview-note">Shown relative to this folder; open a layout for example {noun}s and what each numbered part holds.</p>
  </div>;
}

/** LayoutList is one outlined list, a line for each row of the answer in its order: a disclosure that opens on the row's details. */
function LayoutList({ noun, rows }: { noun: Noun; rows: Row[] }) {
  const [all, setAll] = useState(false);
  const shown = all ? rows : rows.slice(0, FIRST_LINES);

  return <>
    <ul aria-label="Layouts" className="summary-layouts">
      {shown.map((row) => <LayoutLine key={row.template} noun={noun} row={row} />)}
    </ul>
    {rows.length > FIRST_LINES && <button className="summary-more" onClick={() => setAll(!all)} type="button">
      {all ? "Show fewer layouts" : `Show all ${rows.length} layouts`}
    </button>}
  </>;
}

/** LayoutLine is one row's line, a native disclosure whose details are drawn only while it is open. */
function LayoutLine({ noun, row }: { noun: Noun; row: Row }) {
  const [open, setOpen] = useState(false);

  return <li className="summary-layout">
    <details onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary title={row.template}>
        <span aria-hidden className="summary-chevron" />
        <span className="summary-template font-mono"><Segments segments={templateSegments(row.template, row.fields)} /></span>
        <span className="summary-layout-value font-mono">{measureText(row.matched, noun)}</span>
      </summary>
      {open && <div className="summary-layout-details">
        <RowDetails noun={noun} row={row} />
      </div>}
    </details>
  </li>;
}

/** Segments are a template's text, breaking after a `/`, each placeholder in the accent colour with its field on hover. */
function Segments({ segments }: { segments: Segment[] }) {
  return <>{segments.map((segment, i) => segment.placeholder === undefined
    ? <Fragment key={i}>{segment.text.split("/").map((part, j, parts) => <Fragment key={j}>{part}{j < parts.length - 1 && <>/<wbr /></>}</Fragment>)}</Fragment>
    : <span className="summary-field" key={i} title={fieldTitle(segment.placeholder, segment.field)}>{segment.text}</span>)}</>;
}

/** fieldTitle is a placeholder's hover: its number, its type and its key, as `Field 2: counter (day)`. */
function fieldTitle(placeholder: number, field: Field | undefined) {
  if (!field) return `Field ${placeholder}`;

  const same = field.same_as_field === null ? "" : `, same as field ${field.same_as_field}`;
  return `Field ${placeholder}: ${field.type}${field.name === null ? "" : ` (${field.name})`}${same}`;
}

function countText(count: number | null, noun: Noun) {
  if (count === null) return DASH;

  return count === 1 ? `1 ${noun}` : `${count.toLocaleString()} ${noun}s`;
}

/** shownBytes is the size the answer compares a measure by: a Filesystem's space on disk, a Bucket's length. */
function shownBytes(m: Measure, noun: Noun) {
  return noun === "file" ? m.allocated_bytes : m.size_bytes;
}

function measureText(m: Measure, noun: Noun) {
  const bytes = shownBytes(m, noun);
  return bytes === null ? countText(m.file_count, noun) : `${countText(m.file_count, noun)} · ${formatBytes(bytes)}`;
}

/** RowDetails are a row's example objects or files, then its Fields table. */
function RowDetails({ noun, row }: { noun: Noun; row: Row }) {
  return <div className="summary-row">
    <p className="summary-label">Sample {noun}s</p>
    <ul aria-label={`Sample ${noun}s`} className="summary-examples">
      {row.examples.map((example) => <li className="font-mono" key={example}>{example}</li>)}
    </ul>
    {row.fields.length > 0 && <>
      <p className="summary-label">Fields</p>
      <div className="summary-fields-scroll">
        <table aria-label="Fields" className="summary-fields font-mono">
          <thead>
            <tr>
              <th scope="col">#</th>
              <th scope="col">Name</th>
              <th scope="col">Type</th>
              <th className="summary-number" scope="col" title="A count ending in + is a lower bound: different values are not counted past it.">Distinct</th>
              <th scope="col">Range</th>
              <th scope="col">Top values</th>
            </tr>
          </thead>
          <tbody>
            {row.fields.map((field) => <tr key={field.placeholder}>
              <td className="summary-field-number">{`{${field.placeholder}}`}</td>
              <td>{field.name ?? DASH}</td>
              <td>{field.type}</td>
              <td className="summary-number">{distinctText(field)}</td>
              <td title={field.range_status === "complete" ? vocabulary["range-complete"].sentence : undefined}>{rangeText(field)}</td>
              <td><TopValues field={field} noun={noun} /></td>
            </tr>)}
          </tbody>
        </table>
      </div>
    </>}
  </div>;
}

const DASH = "—";

function distinctText(field: Field) {
  if (field.distinct !== null) return field.distinct.toLocaleString();
  return field.distinct_more_than === null ? DASH : `${field.distinct_more_than.toLocaleString()}+`;
}

/** rangeText is a field's smallest and largest value, each long one shortened in its middle. */
function rangeText(field: Field) {
  if (field.min === null || field.max === null) return DASH;
  if (field.min === field.max) return middleShortened(field.min);
  return `${middleShortened(field.min)} – ${middleShortened(field.max)}`;
}

/** Types whose values are mostly many, so that their most common few say nothing unless they are all. */
const MANY_VALUED = new Set<string>(["counter", "hex_id", "uuid"]);

/**
 * TopValues are a field's first three most common values and how many more there are, or a dash
 * where they say nothing: each value in one file, or a few of a many-valued type.
 */
function TopValues({ field, noun }: { field: Field; noun: Noun }) {
  if (field.same_as_field !== null) return <>same as {`{${field.same_as_field}}`}</>;
  const top = field.top_values;
  const all = field.distinct === top.length;
  if (top.length === 0 || MANY_VALUED.has(field.type) && !all || top.every((value) => value.file_count === 1)) return <>{DASH}</>;

  const more = (field.distinct ?? top.length) - Math.min(top.length, 3);
  return <span className="summary-values">
    {top.slice(0, 3).map(({ value, file_count }) => <span className="summary-value" key={value} title={countText(file_count, noun)}>{value}</span>)}
    {more > 0 && <span className="summary-more-values">+{more.toLocaleString()} more</span>}
  </span>;
}

const CAP_SENTENCES: Record<string, string> = {
  ambiguous_title: vocabulary["ambiguous-title"].sentence,
  depth_limit: vocabulary["depth-limit"].sentence,
  field_limit: vocabulary["field-limit"].sentence,
  key_length: vocabulary["key-length"].sentence,
};

/** Remainder is what lies outside the layouts: a quiet line each, shown only when it applies. */
function Remainder({ folderHref, noun, report }: { folderHref(name: string): string; noun: Noun; report: FilePatternSummary }) {
  const outside = report.outside;
  const outsideBytes = shownBytes(outside, noun);
  const named = report.outside_examples.flatMap((file) => file.path === null ? [] : [file.path]).slice(0, 2);
  const caps = report.caps.flatMap((cap) => cap === "sample_limit"
    ? [`Learned from a sample of ${report.sampled_file_count.toLocaleString()} names.`]
    : cap === "model_limit"
    ? [`More layouts exist than are shown; their ${noun}s count as outside.`]
    : Object.hasOwn(CAP_SENTENCES, cap) ? [CAP_SENTENCES[cap]] : []);

  return <div className="summary-remainder">
    {outside.file_count !== null && outside.file_count > 0 && <p>
      {countText(outside.file_count, noun)} outside these layouts
      {outsideBytes !== null && `, ${formatBytes(outsideBytes)}`}
      {named.length > 0 && <>, such as {named.map((path, i) => <Fragment key={path}>{i > 0 && " and "}<code>{path}</code></Fragment>)}</>}.
    </p>}
    {report.uncovered_branches.map((branch) => <p key={branch.name}>
      <code>{branch.name}/</code> holds {formatBytes(branch.unexplained_bytes)} no layout here describes. <LocationLink href={folderHref(branch.name)}>See its patterns</LocationLink>
    </p>)}
    {caps.map((sentence) => <p key={sentence}>{sentence}</p>)}
  </div>;
}
