import { queryOptions, useQuery } from "@tanstack/react-query";
import { queryPaths } from "../api/v1/query";
import type { components } from "../api/v1.gen";
import { formatAttribute, naturalOp, TOTAL_OP_WORDS, type TotalOp } from "../attributes/format";
import type { RowColumns } from "../components/PathList";
import { Skeleton } from "../components/ui/skeleton";
import { sizeLabel, bytesOf } from "../overview/cost";
import type { Field } from "./fields";
import { type SizeBasis, unsizedNote } from "../paths/metrics";
import { insideFilter, type PathSummary, type RecordFilters, type RecordRow, rowAllocated, rowFiles, rowSize } from "./model";
import { recordKeys } from "./reads";

type GroupAttribute = components["schemas"]["PathGroupAttribute"];

/** GROUP_ATTRIBUTES_MAX is the most attribute keys one request adds up (`group_attributes`). */
const GROUP_ATTRIBUTES_MAX = 4;

/** Totals are the figures of every matching path: sizes from the record alone, and each key's numbers. */
export type Totals = { value: PathSummary | null; attributes: Record<string, GroupAttribute> };

/**
 * totalsQuery adds up the matching paths the list shows from the record alone (`summary` with
 * `group_figures: record`): each object once, under the outermost of them whose last refresh
 * measured it, and the numbers of each key in `keys` on every path, four keys a request.
 */
function totalsQuery(filters: RecordFilters, keys: string[]) {
  const filter = insideFilter(filters);
  return queryOptions({
    queryKey: [...recordKeys.all, "totals", filter, keys] as const,
    queryFn: async ({ signal }): Promise<Totals> => {
      if (!filter) return { value: null, attributes: {} };
      const chunks = keys.length ? Array.from({ length: Math.ceil(keys.length / GROUP_ATTRIBUTES_MAX) }, (_, index) => keys.slice(index * GROUP_ATTRIBUTES_MAX, (index + 1) * GROUP_ATTRIBUTES_MAX)) : [[]];
      const answers = await Promise.all(chunks.map((chunk) => queryPaths({
        filter, include: ["summary"], group_figures: "record", ...(chunk.length ? { group_attributes: chunk } : {}),
      }, signal)));
      const values = answers.map((answer) => answer.summary ?? null);
      return { value: values[0], attributes: Object.assign({}, ...values.map((value) => value?.attributes ?? {})) };
    },
  });
}

/** opMarks are the short marks before a total that say how it was taken. */
const opMarks: Record<TotalOp, string> = { sum: "\u03a3", avg: "avg", max: "max", min: "min" };

/** keyTotal is one key's total by its natural operation over the paths that carry a number of it. */
export function keyTotal(key: string, figures: GroupAttribute | undefined): { value: number | null; count: number; op?: TotalOp } {
  const op = naturalOp(key);
  const count = figures?.count ?? 0;
  if (!op || !figures || figures.sum === null || count === 0) return { value: null, count, op };
  return { value: op === "max" ? figures.max : op === "min" ? figures.min : op === "sum" ? figures.sum : figures.sum / count, count, op };
}

/**
 * AllRow is the list's first row, pinned above the paths: how many match, the objects under them
 * each counted once, and each attribute column's total by its key's natural operation. Its figures
 * hold every row's, so a line under it says what the sizes here leave out.
 */
export function AllRow({ basis, columns, filters, headerNote, total }: {
  /** The one size the listed storages show; undefined where they show both. */
  basis?: SizeBasis;
  columns: RowColumns;
  filters: RecordFilters;
  /** What the page's header already says its size leaves out: it is said again here only of another count. */
  headerNote?: string;
  total: number;
}) {
  const keys = columns.fields.filter((field) => field.kind === "attribute").map((field) => field.key);
  const totals = useQuery({ ...totalsQuery(filters, keys), placeholderData: (previous) => previous });
  const value = totals.data?.value;
  const size = !value || !basis ? null : bytesOf(value, basis);
  const unmeasured = value ? Math.max(value.truncated_count, value.size_unknown_count) : 0;
  const bound = unmeasured > 0;
  const unsized = unsizedNote(basis, value);
  const sizeTitle = !basis ? "Some storage here shows space on disk and some shows size, so they are not added together"
    : `Objects under these paths, each counted once, under the outermost path its last refresh measured${size !== null ? `: ${size.toLocaleString()} bytes` : ""}${bound ? `, at least, since ${unmeasured.toLocaleString()} ${unmeasured === 1 ? "path is" : "paths are"} not fully measured` : ""}`;
  // Placeholders stand in until the first totals arrive; totals of the filters before are dimmed while the new ones are read.
  const loading = (width: string) => <Skeleton className="ml-auto h-3" style={{ width }} />;
  const cell = (field: Field) => {
    if (field.kind === "tag") return <span key={`t:${field.key}`} />;
    const figure = keyTotal(field.key, totals.data?.attributes[field.key]);
    const shown = figure.value === null ? undefined : formatAttribute(field.key, figure.value);
    const title = !figure.op ? `${field.key} has no total`
      : figure.count === 0 ? `No path here carries a number for ${field.key}`
      : `${TOTAL_OP_WORDS[figure.op]} of ${field.key} over the ${figure.count.toLocaleString()} ${figure.count === 1 ? "path" : "paths"} that carry a number${shown?.title ? `: ${shown.title}` : ""}`;
    const text = !figure.op ? "" : figure.count === 0 ? "—" : shown ? <><span className="all-row-op">{opMarks[figure.op]}</span> {shown.text}</> : "unknown";
    return <span key={`a:${field.key}`} className="numeric-cell key-cell" data-label={field.key} title={title}>{totals.isPending ? figure.op && loading("3.5em") : text}</span>;
  };

  return <><div aria-label="Totals of the matching paths" className="path-subgrid path-list-row all-row" data-stale={totals.isPlaceholderData || undefined} data-testid="all-row" role="group">
    <div className="path-identity"><span className="all-row-name">All</span> <span className="secondary">{total.toLocaleString()} registered {total === 1 ? "path" : "paths"}</span></div>
    {columns.kindTag && <span />}
    {columns.project && <span className="project-cell" />}
    {columns.fields.map(cell)}
    {columns.kind && <span />}
    <span className="numeric-cell" data-label="Size" title={sizeTitle}>{totals.isPending ? loading("4em") : value ? sizeLabel(size, bound) : ""}</span>
    {columns.apparentSize && <span />}
    <span className="numeric-cell" data-label="Files">{totals.isPending ? loading("3em") : value?.file_count != null ? `${bound ? "≥" : ""}${value.file_count.toLocaleString()}` : ""}</span>
    {columns.registered && <span />}
    {columns.modified && <span />}
    {columns.refreshed && <span />}
  </div>
  {unsized && unsized !== headerNote && <p className="all-row-note meta px-3 py-2" data-stale={totals.isPlaceholderData || undefined}>{unsized}</p>}</>;
}

/**
 * csvCell writes one value for CSV: text quoted where it holds a comma, quote or line break, and
 * led by `'` where a spreadsheet would read it as a formula, since paths and attributes are untrusted.
 */
function csvCell(value: unknown) {
  if (value === null || value === undefined) return "";
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  let text = Array.isArray(value) ? value.join(", ") : String(value);
  if (/^[=+\-@\t\r]/.test(text)) text = `'${text}`;
  return /[",\r\n]/.test(text) ? `"${text.replaceAll("\"", "\"\"")}"` : text;
}

/**
 * rowsCSV writes the loaded rows with raw values: sizes in bytes, times in RFC 3339, each key
 * column's value. The size columns, what each size leaves out and the coverage have the names and
 * values of `varve paths -o tsv`, whichever size the list shows; an unknown value is an empty cell.
 * Every header is unique: a key that an earlier column is headed by is written `KIND:KEY`, which no
 * key can be, since `:` is outside the key grammar.
 */
export function rowsCSV(rows: RecordRow[], fields: Field[]) {
  const head = ["storage", "path", "description", "size_bytes", "allocated_bytes", "unsized_files", "unmeasured_entries", "coverage", "files", "registered_at"];
  for (const { kind, key } of fields) head.push(head.includes(key) ? `${kind}:${key}` : key);
  const lines = rows.map((row) => [row.storageName, row.path, row.description, rowSize(row), rowAllocated(row), row.stats?.unsized_files, row.stats?.unmeasured_entries, row.coverage,
    rowFiles(row), row.registered_at,
    ...fields.map((field) => field.kind === "tag" ? row.tags?.[field.key]?.value : row.attributes?.[field.key])]);
  return [head, ...lines].map((line) => line.map(csvCell).join(",")).join("\r\n") + "\r\n";
}

/**
 * downloadText saves text as a file the browser downloads. The link's address is released a moment
 * after the click, since a browser may start the download after the click returns.
 */
export function downloadText(name: string, text: string, type = "text/csv") {
  const url = URL.createObjectURL(new Blob([text], { type }));
  const link = Object.assign(document.createElement("a"), { href: url, download: name });
  document.body.append(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}
