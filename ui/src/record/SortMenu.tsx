import { useQuery } from "@tanstack/react-query";
import { Toggle } from "@base-ui/react/toggle";
import { ToggleGroup } from "@base-ui/react/toggle-group";
import { ArrowDownUp, ArrowLeft, ChevronRight } from "lucide-react";
import { useId, useRef, useState } from "react";
import { factLabel } from "../attributes/format";
import { Button } from "../components/ui/button";
import { BELOW_TRIGGER, Popover, PopoverContent, PopoverTrigger } from "../components/ui/popover";
import { ChoiceRadio } from "./FilterPicker";
import { keyLeaf, type Field } from "./fields";
import { KeyPicker } from "./KeyPicker";
import type { RecordFilters } from "./model";
import { directionWords, firstDirection, PATH_SORT, sameSort, sortKey, sortOn, sortTagField, type Sort } from "./sort";
import { attributeKeysQuery, useKeys } from "./useKeys";

/** BUILTIN_LABELS name the built-in fields the menu offers, the path's name aside. */
const BUILTIN_LABELS = { size: "Size", files: "Files", modified: "Modified", registered: "Registered", refreshed: "Refreshed" };

/** fieldOf is the sort field of a key column. */
function fieldOf(field: Field) {
  return field.kind === "tag" ? sortTagField(field.key) : `@${field.key}`;
}

/** sortLabel names a sort's field short: a built-in's name, or a key's last part. */
function sortLabel(field: string, pathName: string) {
  if (field === "path") return pathName;
  const on = sortOn(field);
  if (on === "builtin") return BUILTIN_LABELS[field as keyof typeof BUILTIN_LABELS];
  return on === "attribute" ? factLabel(sortKey(field)) : keyLeaf(sortKey(field));
}

type SortMenuProps = {
  /** The key columns shown, which the menu offers after the built-in fields. */
  fields: Field[];
  /** The list's filters, whose scope's keys are offered. */
  filters: RecordFilters;
  onSort(sort: Sort | undefined): void;
  /** The path field's name: Path, or Location across storages. */
  pathName: string;
  sort: Sort | undefined;
};

/**
 * SortMenu chooses the list's order as a field and a direction: the built-in fields, the key
 * columns shown, or any tag or attribute. Each choice applies at once and the menu stays open;
 * its trigger names the order in use, `Sort: Size ↓`, which a heading may have set.
 */
export function SortMenu(props: SortMenuProps) {
  const current = props.sort ?? PATH_SORT;
  const key = sortOn(current.field) === "builtin" ? undefined : sortKey(current.field);
  const name = key ?? sortLabel(current.field, props.pathName);
  const trigger = useRef<HTMLButtonElement>(null);
  const numeric = useNumeric(props.filters, current.field);

  return <Popover>
    <PopoverTrigger ref={trigger} render={<Button aria-label={`Sort: ${name}, ${directionWords(current.field, numeric)[current.dir === "asc" ? 0 : 1]}`} className="filter-select-trigger" size="sm" title={key} variant="ghost" />}>
      <ArrowDownUp aria-hidden />
      {/* The value sits inside the label, so its colon follows "Sort" without the button's gap. */}
      <span className="filter-select-label">Sort<span className="filter-select-value">: {sortLabel(current.field, props.pathName)}</span></span>
      {` ${current.dir === "asc" ? "↑" : "↓"}`}
    </PopoverTrigger>
    <PopoverContent align="start" aria-label="Sort" className="filter-picker" collisionAvoidance={BELOW_TRIGGER} finalFocus={trigger}>
      <SortPicker {...props} numeric={numeric} />
    </PopoverContent>
  </Popover>;
}

/**
 * useNumeric says whether an attribute field reads as numbers, as its scope's keys say: when as
 * many of its paths hold a number as a string. The keys are read only for an attribute.
 */
function useNumeric(filters: RecordFilters, field: string) {
  const attribute = sortOn(field) === "attribute";
  const entry = useQuery({ ...attributeKeysQuery(filters), enabled: attribute }).data?.find((item) => item.key === sortKey(field));
  return !entry || (entry.numbers ?? 0) >= (entry.strings ?? 0);
}

/** SortPicker is the Sort popup's content: the fields, then the direction, or the key list. */
function SortPicker({ fields, filters, numeric, onSort, pathName, sort }: SortMenuProps & { numeric: boolean }) {
  const name = useId();
  const [picking, setPicking] = useState(false);
  const keys = useKeys(filters);
  const current = sort ?? PATH_SORT;
  const words = directionWords(current.field, numeric);
  const apply = (next: Sort) => onSort(sameSort(next, PATH_SORT) ? undefined : next);
  const choose = (field: string) => apply({ field, dir: field === current.field ? current.dir : firstDirection(field) });
  const columns = [...fields.filter((field) => field.kind === "tag"), ...fields.filter((field) => field.kind === "attribute")];

  if (picking) {
    return <>
      <div className="filter-title"><Button variant="ghost" size="icon-sm" aria-label="Back to sort" onClick={() => setPicking(false)}><ArrowLeft /></Button><h2>Tag or attribute</h2></div>
      <KeyPicker keys={keys} listLabel="Sort keys" onEscape={() => setPicking(false)} onSelect={(option) => {
        if (option.kind !== "field") choose(fieldOf(option));
        setPicking(false);
      }} placeholder="Sort by…" />
    </>;
  }

  return <div className="filter-options">
    <div aria-label="Sort by" role="radiogroup">
      {["path", ...Object.keys(BUILTIN_LABELS)].map((field) => <ChoiceRadio checked={current.field === field} key={field} label={sortLabel(field, pathName)} name={name} onClick={() => choose(field)} />)}
      {columns.length > 0 && <div className="filter-group-label">Columns</div>}
      {columns.map((field) => <ChoiceRadio checked={current.field === fieldOf(field)} key={fieldOf(field)} label={field.key} name={name} onClick={() => choose(fieldOf(field))} />)}
    </div>
    <button className="filter-option" onClick={() => setPicking(true)} type="button"><span>Tag or attribute…</span><ChevronRight aria-hidden size={16} /></button>
    <ToggleGroup aria-label="Direction" className="segmented sort-direction" value={[current.dir]} onValueChange={(value) => { if (value[0]) apply({ ...current, dir: value[0] as "asc" | "desc" }); }}>
      {(["asc", "desc"] as const).map((dir, index) => <Toggle className="segment" key={dir} value={dir}>{`${dir === "asc" ? "↑" : "↓"} ${words[index]}`}</Toggle>)}
    </ToggleGroup>
  </div>;
}
