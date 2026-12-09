import { Columns3, Download } from "lucide-react";
import { useRef } from "react";
import { columnLabels, type ListColumn, type ListDisplay } from "../components/ListDisplay";
import { Button } from "../components/ui/button";
import { BELOW_TRIGGER, Popover, PopoverContent, PopoverTrigger } from "../components/ui/popover";
import type { Field } from "./fields";
import { KeyPicker, type KeyOption, type KeySection } from "./KeyPicker";
import { useKeys } from "./useKeys";
import type { RecordFilters } from "./model";

/** ROW_LINES are the details shown as lines of a row rather than as columns. */
const ROW_LINES: ListColumn[] = ["descriptions", "showTags"];

/** section offers built-in details under a heading. */
function section(label: string, columns: ListColumn[]): KeySection {
  return { label, items: columns.map((column) => ({ kind: "field", key: column, label: columnLabels[column] })) };
}

/**
 * ColumnsMenu chooses the list's columns in one searchable list: the built-in details, kept per
 * browser, as the lines a row shows and its columns, then any tag or attribute key, kept in the URL (`cols`) in the order chosen. Its foot
 * clears the key columns and downloads the loaded rows as CSV.
 */
export function ColumnsMenu(props: ColumnsProps) {
  // Choosing a column changes the URL and the list under the popup, so focus is returned by hand.
  const trigger = useRef<HTMLButtonElement>(null);
  return <Popover>
    <PopoverTrigger ref={trigger} render={<Button size="sm" variant="ghost" />}><Columns3 />Columns</PopoverTrigger>
    <PopoverContent align="end" aria-label="Columns" className="filter-picker" collisionAvoidance={BELOW_TRIGGER} finalFocus={trigger}>
      <ColumnsPicker {...props} />
    </PopoverContent>
  </Popover>;
}

type ColumnsProps = {
  builtins: ListColumn[];
  display: ListDisplay;
  fields: Field[];
  /** The list's filters, whose scope's keys are offered. */
  filters: RecordFilters;
  onDisplayChange(next: Partial<ListDisplay>): void;
  /** Downloads the loaded rows; absent while there are none. */
  onExport?(): void;
  onFieldsChange(next: Field[]): void;
};

/** ColumnsPicker is the Columns popup's content, which reads the keys only while it is open. */
function ColumnsPicker({ builtins, display, fields, filters, onDisplayChange, onExport, onFieldsChange }: ColumnsProps) {
  const keys = useKeys(filters);
  // Tag keys are counted over the whole record and attribute keys over this scope, so a scoped list says which is which.
  const scoped = Boolean(filters.storageIDs || filters.machineID || filters.pathPrefix);
  const value: KeyOption[] = [
    ...builtins.filter((column) => display[column]).map((column) => ({ kind: "field" as const, key: column, label: columnLabels[column] })),
    ...fields,
  ];

  function change(next: KeyOption[]) {
    const chosen = new Set(next.filter((option) => option.kind === "field").map((option) => option.key));
    const changed = builtins.filter((column) => chosen.has(column) !== display[column]);
    if (changed.length) onDisplayChange(Object.fromEntries(changed.map((column) => [column, chosen.has(column)])));

    // A key keeps its place; a newly chosen one goes last.
    const picked = next.filter((option): option is Field & KeyOption => option.kind !== "field");
    const same = (left: Field, right: Field) => left.kind === right.kind && left.key === right.key;
    const kept = fields.filter((field) => picked.some((option) => same(option, field)));
    const added = picked.filter((option) => !fields.some((field) => same(option, field))).map(({ kind, key }) => ({ kind, key }));
    if (kept.length !== fields.length || added.length) onFieldsChange([...kept, ...added]);
  }

  return <>
    <KeyPicker
      fields={[section("Show", builtins.filter((column) => ROW_LINES.includes(column))), section("Columns", builtins.filter((column) => !ROW_LINES.includes(column)))]}
      include={fields}
      keys={keys}
      listLabel="Columns"
      multiple
      onValueChange={change}
      placeholder="Find a column…"
      labels={scoped ? { tag: "Tags, paths in the whole record", attribute: "Attributes, paths here" } : undefined}
      trailing={(option) => {
        const count = option.kind === "field" ? undefined : keys[option.kind === "tag" ? "tags" : "attributes"].find((entry) => entry.key === option.key)?.pathCount;
        return count === undefined ? null : <>{count.toLocaleString()}<span className="visually-hidden">{` ${count === 1 ? "path" : "paths"}${scoped ? option.kind === "tag" ? " in the whole record" : " here" : ""}`}</span></>;
      }}
      value={value}
    />
    <div className="columns-foot">
      <Button disabled={fields.length === 0} onClick={() => onFieldsChange([])} size="sm" variant="ghost">Reset key columns</Button>
      <Button disabled={!onExport} onClick={onExport} size="sm" variant="ghost"><Download />CSV of loaded rows</Button>
    </div>
  </>;
}
