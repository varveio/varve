import type { UseQueryResult } from "@tanstack/react-query";
import { ArrowDown, ArrowUp } from "lucide-react";
import { useState } from "react";
import { LocationLink } from "../components/LocationLink";
import { Skeleton } from "../components/ui/skeleton";
import { useOverflowsX } from "../lib/sticky";
import type { RecordSearch } from "../navigation";
import { Bar } from "../overview/charts";
import { keyLeaf } from "./fields";
import { GroupNotes } from "./groupNotes";
import { additive, COLUMN_VALUES_MAX, drilled, GROUP_COLUMNS, type GroupAnswer, groupBasis, type Grouping, type ListBasis, measureLabel, measureText, measureTitle, measureValue, OTHER, otherText, storageMeasure, valueKey } from "./group";
import type { PathGroupValue } from "./model";

/** GroupSort is the table's order: by value, by the measure, or by paths, each either way. */
type GroupSort = { by: "value" | "measure" | "paths"; desc: boolean };

/** SKELETON_ROWS is how many placeholder rows stand in for a table being read. */
const SKELETON_ROWS = 8;

/** NO_VALUE names the row and column of the paths without the key. */
const NO_VALUE = "No value";

/** ordered sorts the values, the null value always last. */
function ordered(values: PathGroupValue[], sort: GroupSort, figure: (value: PathGroupValue) => number | null) {
  const sign = sort.desc ? -1 : 1;
  const compare = (left: PathGroupValue, right: PathGroupValue) => {
    if (sort.by === "value") return sign * left.value!.localeCompare(right.value!);
    const [a, b] = sort.by === "paths" ? [left.path_count, right.path_count] : [figure(left), figure(right)];
    if (a === null || b === null) return (a === null ? 1 : 0) - (b === null ? 1 : 0);
    return sign * (a - b) || left.value!.localeCompare(right.value!);
  };
  return [...values.filter((value) => value.value !== null).sort(compare), ...values.filter((value) => value.value === null)];
}

/** SortButton is a header that orders the table by its column, the other way when pressed again. */
function SortButton({ by, label, onSort, sort }: { by: GroupSort["by"]; label: string; onSort(next: GroupSort): void; sort: GroupSort }) {
  const active = sort.by === by;
  const desc = active ? !sort.desc : by !== "value";
  const order = by === "value" ? desc ? "Z to A" : "A to Z" : desc ? "largest first" : "smallest first";
  return <button type="button" className={active ? "sort-control active" : "sort-control"} aria-label={`Sort by ${label.toLowerCase()}, ${order}`} onClick={() => onSort({ by, desc })}>
    {label}{active && (sort.desc ? <ArrowDown size={14} aria-hidden /> : <ArrowUp size={14} aria-hidden />)}
  </button>;
}

/** ariaSort marks the header of the column the table is ordered by. */
function ariaSort(by: GroupSort["by"], sort: GroupSort) {
  return sort.by === by ? sort.desc ? "descending" : "ascending" : undefined;
}

/**
 * footnote says which population the figures count, and what qualifies them: objects under the
 * paths, each once, for a storage measure; the registered paths themselves otherwise. It names
 * the values a table leaves out, by the order the server chose them in, and the columns.
 */
function footnote(group: Grouping, { columns, omittedAutomatic, rows }: GroupAnswer, shownColumns: number, other: boolean, listBasis: ListBasis) {
  const { measure } = group;
  const parts = [storageMeasure(measure)
    ? `${measureLabel(measure, listBasis)} counts the objects under these paths, each once, ${rows.basis === "partition" ? "under the nearest registered path, from the inventory" : "from each outermost path's last refresh"}; Paths counts registered paths.`
    : measure.kind === "attribute"
    ? `Counts registered paths; ${measure.key} adds each path's own number once, nested or not.`
    : "Counts registered paths, by each one's effective value."];
  if (measure.kind === "size" && listBasis === undefined) parts.push("It is the length of the files, on Filesystems too, whose space on disk can differ.");
  if (rows.overlaps && storageMeasure(measure)) parts.push("Paths with different values nest here, so an object can count under two values.");
  // The figures still hold their objects, so hiding them in Paths changes no total.
  if (omittedAutomatic) parts.push(`Paths hides ${omittedAutomatic.toLocaleString()} automatic ${omittedAutomatic === 1 ? "registration" : "registrations"}; their objects still count in the figures.`);
  // The server keeps the values with the most paths for every measure but size and files.
  const shown = rows.values.length.toLocaleString();
  const total = rows.total_values.toLocaleString();
  if (rows.total_values > rows.values.length) {
    parts.push(measure.kind === "size" ? `Showing the ${shown} largest of ${total} values.` : `Showing the ${shown} values with the most ${measure.kind === "files" ? "files" : "paths"}, of ${total}.`);
  }
  if (columns && columns.total_values > shownColumns) {
    parts.push(`Showing ${shownColumns.toLocaleString()} of ${columns.total_values.toLocaleString()} columns${other ? `; ${OTHER} adds up the rest` : ""}.`);
  }
  return parts.join(" ");
}

/**
 * GroupTable is the list's paths grouped by one tag key's values, and with a second key split
 * across the columns: the All row first, a bar per row for the measure, the header ordering the
 * rows. A value, or a cell, opens the list of its paths. Notes under it say what its figures leave out.
 */
export function GroupTable({ answer, basis: listBasis, group, headerNote, hrefFor, loading, search }: {
  /** The page's read of the table, which waits for what the page's filters wait for. */
  answer: UseQueryResult<GroupAnswer | null>;
  /** The one size the paths' storages show, which a size measure adds up. */
  basis: ListBasis;
  group: Grouping;
  /** What the page's header already says its size leaves out: it is said again here only of another count. */
  headerNote?: string;
  hrefFor(next: RecordSearch): string;
  /** The answer is being read and none is held to show: the rows are placeholders. */
  loading: boolean;
  search: RecordSearch;
}) {
  const [scroller, setScroller] = useState<HTMLDivElement | null>(null);
  const scrolls = useOverflowsX(scroller);
  const [chosen, setSort] = useState<GroupSort>({ by: "measure", desc: true });
  const { measure } = group;
  const basis = groupBasis(listBasis);
  // With Paths as the measure there is no Paths column, and the measure's is the same order.
  const sort: GroupSort = chosen.by === "paths" && measure.kind === "paths" ? { ...chosen, by: "measure" } : chosen;
  const figure = (value: PathGroupValue | undefined) => measureValue(value, measure, basis);
  const data = answer.data;
  const stale = answer.isPlaceholderData || (answer.isFetching && !answer.isPending);

  const pivot = Boolean(group.columns);
  // In a pivot, the last of the row's own totals is edged off from the cells that follow.
  const leadEnd = (className: string) => pivot ? `${className} group-lead-end` : className;
  const columnValues = data?.columns
    ? ordered(data.columns.values, { by: "measure", desc: true }, figure).filter((value, index, all) => value.value === null || index < GROUP_COLUMNS || all.length <= GROUP_COLUMNS + 1)
    : [];
  const rows = data ? ordered(data.rows.values, sort, figure) : [];
  const largest = Math.max(0, ...rows.map((row) => figure(row) ?? 0));
  const largestCell = Math.max(0, ...rows.flatMap((row) => row.columns?.values.map((cell) => figure(cell) ?? 0) ?? []));
  const cellOf = (row: PathGroupValue, column: PathGroupValue) => row.columns?.values.find((cell) => cell.value === column.value);
  // The columns left out are added up in one more where the measure adds up across paths.
  const other = Boolean(data?.columns && data.columns.total_values > columnValues.length && additive(measure, data.rows.overlaps || data.columns.overlaps));
  const otherCell = (row: PathGroupValue | null) => {
    const shown = columnValues.map((column) => row ? cellOf(row, column) : column);
    const unread = Boolean(row?.columns && row.columns.total_values > row.columns.values.length && shown.some((value) => !value));
    return <td className="numeric-cell" title={unread ? "Not known: some of this row's values were not read" : undefined}>{otherText(row ?? data?.summary ?? undefined, shown, measure, basis, unread)}</td>;
  };

  const cell = (row: PathGroupValue | null, column: PathGroupValue, value: PathGroupValue | undefined) => {
    const missing = !value && row?.columns && row.columns.total_values > row.columns.values.length;
    const shade = row && value && largestCell > 0 ? Math.round(((figure(value) ?? 0) / largestCell) * 40) : 0;
    return <td key={valueKey(column.value)} className="numeric-cell" style={shade ? { background: `color-mix(in srgb, var(--chart-lead) ${shade}%, transparent)` } : undefined} title={missing ? `Not among the ${COLUMN_VALUES_MAX} values read for this row` : measureTitle(value, measure)}>
      {missing ? "…" : value && <LocationLink className="group-link" href={hrefFor(drilled(search, [...(row ? [[group.rows, row.value] as [string, string | null]] : []), [group.columns!, column.value]]))}>{measureText(value, measure, basis)}</LocationLink>}
    </td>;
  };

  return <section aria-label="Grouped paths" className="group-section" data-stale={stale || undefined}>
    {/* A table that fits clips, so its headings stick under the toolbar; a wider one scrolls sideways with its first column kept. */}
    <div className="group-scroll" data-scrolls={scrolls || undefined} ref={setScroller}>
      <table className="group-table" aria-busy={loading || stale}>
        <thead><tr>
          <th scope="col" aria-sort={ariaSort("value", sort)} title={pivot ? `Rows: ${group.rows}; columns: ${group.columns}` : undefined}><SortButton by="value" label={pivot ? `${keyLeaf(group.rows)} \u2193 · ${keyLeaf(group.columns!)} \u2192` : group.rows} onSort={setSort} sort={sort} /></th>
          <th scope="col" aria-sort={ariaSort("measure", sort)} className={measure.kind === "paths" ? leadEnd("numeric-cell group-total") : "numeric-cell group-total"}><SortButton by="measure" label={pivot ? `All · ${measureLabel(measure, listBasis)}` : measureLabel(measure, listBasis)} onSort={setSort} sort={sort} /></th>
          {!pivot && <th aria-hidden className="group-bar-cell" />}
          {measure.kind !== "paths" && <th scope="col" aria-sort={ariaSort("paths", sort)} className={leadEnd("numeric-cell")}><SortButton by="paths" label="Paths" onSort={setSort} sort={sort} /></th>}
          {columnValues.map((column) => <th key={valueKey(column.value)} scope="col" className="numeric-cell" title={column.value ?? NO_VALUE}>{column.value ?? NO_VALUE}</th>)}
          {other && <th scope="col" className="numeric-cell" title={`The ${(data!.columns!.total_values - columnValues.length).toLocaleString()} values of ${group.columns} without a column`}>{OTHER}</th>}
        </tr></thead>
        <tbody>
          {loading || !data ? Array.from({ length: SKELETON_ROWS }, (_, index) => <tr key={index} aria-hidden><td colSpan={4}><Skeleton className="h-4" style={{ width: `${30 + (index * 17) % 50}%` }} /></td></tr>)
            : <>
              {/* A row's total and paths lead its cells, so they stay in view however many columns follow. */}
              <tr className="group-all">
                <th scope="row">All</th>
                <td className={measure.kind === "paths" ? leadEnd("numeric-cell group-total") : "numeric-cell group-total"} title={measureTitle(data.summary ?? undefined, measure)}>{measureText(data.summary ?? undefined, measure, basis)}</td>
                {!pivot && <td className="group-bar-cell" />}
                {measure.kind !== "paths" && <td className={leadEnd("numeric-cell")}>{data.summary?.path_count.toLocaleString()}</td>}
                {columnValues.map((column) => cell(null, column, column))}
                {other && otherCell(null)}
              </tr>
              {rows.map((row) => {
                const href = hrefFor(drilled(search, [[group.rows, row.value]]));
                return <tr key={valueKey(row.value)}>
                  <th scope="row"><LocationLink className="group-link" href={href} data-none={row.value === null || undefined}>{row.value ?? NO_VALUE}</LocationLink></th>
                  <td className={measure.kind === "paths" ? leadEnd("numeric-cell group-total") : "numeric-cell group-total"} title={measureTitle(row, measure)}>{measureText(row, measure, basis)}</td>
                  {!pivot && <td className="group-bar-cell"><Bar value={figure(row)} whole={largest} /></td>}
                  {measure.kind !== "paths" && <td className={leadEnd("numeric-cell")}>{row.path_count.toLocaleString()}</td>}
                  {columnValues.map((column) => cell(row, column, cellOf(row, column)))}
                  {other && otherCell(row)}
                </tr>;
              })}
            </>}
        </tbody>
      </table>
    </div>
    <p className="group-note">{loading && storageMeasure(measure) ? "Adding up the figures of these paths from the record." : data ? footnote(group, data, columnValues.length, other, listBasis) : ""}</p>
    {!loading && data && <GroupNotes answer={data} basis={listBasis} group={group} headerNote={headerNote} />}
  </section>;
}
