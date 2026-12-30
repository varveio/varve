import { Select } from "@base-ui/react/select";
import { ToggleGroup } from "@base-ui/react/toggle-group";
import { Toggle } from "@base-ui/react/toggle";
import { Check, ChevronDown, Rows3, Sigma } from "lucide-react";
import { useState } from "react";
import { naturalOp, TOTAL_OP_WORDS, type TotalOp } from "../attributes/format";
import { Button } from "../components/ui/button";
import { BELOW_TRIGGER, Popover, PopoverContent, PopoverTrigger } from "../components/ui/popover";
import { type Grouping, groupingLabel, type ListBasis, type Measure, measureLabel, parseMeasure } from "./group";
import { keyLeaf } from "./fields";
import { KeyPicker } from "./KeyPicker";
import type { RecordFilters } from "./model";
import { useKeys } from "./useKeys";

/**
 * GroupByMenu chooses the tag key whose values group the list, and in the same popup a second key
 * that splits the table's columns. Its trigger names the keys in use: `pipeline × area`.
 */
export function GroupByMenu({ filters, group, onChange }: { filters: RecordFilters; group?: Grouping; onChange(rows: string | undefined, columns?: string): void }) {
  const [open, setOpen] = useState(false);
  const [slot, setSlot] = useState<"rows" | "columns">("rows");
  const keys = useKeys(filters);
  const label = group ? groupingLabel(group) : undefined;
  const columns = group && slot === "columns";
  // Tag keys are counted over the whole record (`listTagKeys`), which is not this list's scope: no count is shown where the two differ.
  const scoped = Boolean(filters.storageIDs || filters.machineID || filters.pathPrefix);

  return <Popover open={open} onOpenChange={(next) => { setOpen(next); if (next) setSlot("rows"); }}>
    <PopoverTrigger render={<Button aria-label={label ? `Group by: ${label}` : "Group by"} className="filter-select-trigger" size="sm" variant="ghost" />}>
      <Rows3 aria-hidden />
      <span className="filter-select-label">Group by</span>
      {label && <span className="filter-select-value">{label}</span>}
    </PopoverTrigger>
    <PopoverContent align="start" aria-label="Group by" className="filter-picker" collisionAvoidance={BELOW_TRIGGER}>
      {group && <ToggleGroup aria-label="Choose the key of" className="segmented group-slot" value={[slot]} onValueChange={(value) => { if (value[0]) setSlot(value[0] as "rows" | "columns"); }}>
        <Toggle className="segment" value="rows">Rows</Toggle>
        <Toggle className="segment" value="columns">Split columns by…</Toggle>
      </ToggleGroup>}
      <KeyPicker
        key={slot}
        fields={[{ label: columns ? "Columns" : "Rows", items: [{ kind: "field", key: "", label: columns ? "No columns" : "None (list the paths)" }] }]}
        keys={{ ...keys, attributes: [] }}
        listLabel={columns ? "Split columns by" : "Group by"}
        onEscape={() => setOpen(false)}
        onSelect={(option) => {
          setOpen(false);
          const key = option.key || undefined;
          if (columns) onChange(group.rows, key);
          else onChange(key, key === group?.columns ? undefined : group?.columns);
        }}
        placeholder={columns ? "Split columns by…" : "Group by…"}
        trailing={(option) => option.kind === "field" ? (option.key === "" && (columns ? !group.columns : !group) ? <Check size={16} /> : null)
          : option.key === (columns ? group.columns : group?.rows) ? <Check size={16} /> : scoped ? null : keys.tags.find((entry) => entry.key === option.key)?.pathCount.toLocaleString()}
      />
    </PopoverContent>
  </Popover>;
}

/** MeasureChoice is one item of a Measure select: its URL token and its words. */
type MeasureChoice = { value: string; label: string };

/** ChoiceGroup is one labeled group of a select's items. */
type ChoiceGroup = { label?: string; items: MeasureChoice[] };

/**
 * ChoiceSelect is one toolbar select that always opens below its trigger. With `fixed` its popup
 * keeps one height, so items that load after it opens do not resize it; `note` follows the items.
 */
function ChoiceSelect({ fixed, groups, label, note, onChange, shown, value }: { fixed?: boolean; groups: ChoiceGroup[]; label: string; note?: string; onChange(value: string): void; shown?: string; value: string }) {
  const choices = groups.flatMap((group) => group.items);
  return <Select.Root items={choices} value={value} onValueChange={(next) => { if (next) onChange(next); }}>
    <Select.Trigger aria-label={label} render={<Button className="filter-select-trigger" size="sm" variant="ghost" />}>
      <Sigma aria-hidden />
      {!shown && <span className="filter-select-label">{label}</span>}
      <Select.Value className="filter-select-value">{shown ?? ((chosen: string) => choices.find((choice) => choice.value === chosen)?.label)}</Select.Value>
      <ChevronDown aria-hidden />
    </Select.Trigger>
    <Select.Portal>
      <Select.Positioner alignItemWithTrigger={false} align="start" collisionAvoidance={BELOW_TRIGGER} side="bottom" sideOffset={4} className="isolate z-50 outline-none">
        <Select.Popup data-slot="select-content" className="select-popup" data-fixed={fixed || undefined}>
          <Select.List>{groups.map((group, index) => <Select.Group key={group.label ?? index} className="filter-group">
            {group.label && <Select.GroupLabel className="filter-group-label">{group.label}</Select.GroupLabel>}
            {group.items.map((choice) => <Select.Item key={choice.value} value={choice.value} className="filter-option">
              <Select.ItemText>{choice.label}</Select.ItemText>
              <Select.ItemIndicator className="filter-check"><Check size={16} /></Select.ItemIndicator>
            </Select.Item>)}
          </Select.Group>)}</Select.List>
          {note && <p className="filter-note">{note}</p>}
        </Select.Popup>
      </Select.Positioner>
    </Select.Portal>
  </Select.Root>;
}

/**
 * MeasureSelect chooses what a grouped table measures: the objects under the paths (size, files,
 * cost), the paths, or one attribute's numbers on them, added up by the operation beside it.
 */
export function MeasureSelect({ basis, filters, measure, onChange }: { /** The one size the paths' storages show, which the size measure names. */ basis: ListBasis; filters: RecordFilters; measure: Measure; onChange(next: Measure): void }) {
  const keys = useKeys(filters);
  const attribute = measure.kind === "attribute" ? measure : undefined;
  const numeric = keys.attributes.filter((entry) => (entry.numbers ?? 0) > 0).map((entry) => entry.key);
  if (attribute && !numeric.includes(attribute.key)) numeric.unshift(attribute.key);
  const groups: ChoiceGroup[] = [
    { label: "Objects under the paths", items: (["size", "files", "cost"] as const).map((each) => ({ value: each, label: measureLabel({ kind: each }, basis) })) },
    { label: "Registered paths", items: [{ value: "paths", label: "Paths" }, ...numeric.map((key) => ({ value: `a:${key}`, label: key }))] },
  ];
  const value = attribute ? `a:${attribute.key}` : measure.kind;

  return <>
    <ChoiceSelect fixed groups={groups} label="Measure" note={keys.status === "pending" ? "Reading attribute keys…" : keys.status === "error" ? "Attribute keys could not be read." : undefined} shown={attribute ? keyLeaf(attribute.key) : undefined} value={value} onChange={(next) => {
      const key = next.startsWith("a:") ? next.slice(2) : undefined;
      onChange(key ? { kind: "attribute", key, op: naturalOp(key) ?? "sum" } : parseMeasure(next)!);
    }} />
    {attribute && <ChoiceSelect groups={[{ items: Object.entries(TOTAL_OP_WORDS).map(([op, words]) => ({ value: op, label: words })) }]} label="Add up by" shown={TOTAL_OP_WORDS[attribute.op]} value={attribute.op} onChange={(op) => onChange({ ...attribute, op: op as TotalOp })} />}
  </>;
}
