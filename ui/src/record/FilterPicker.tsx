import { ArrowLeft, Check } from "lucide-react";
import { vocabulary } from "../api/vocabulary.gen";
import { Combobox } from "@base-ui/react/combobox";
import { Button } from "../components/ui/button";
import { LabeledInput } from "../components/ui/field";
import { Popover, PopoverContent } from "../components/ui/popover";
import { useQuery } from "@tanstack/react-query";
import { type ReactNode, useId, useState } from "react";
import { descending, sizeLabel } from "../overview/cost";
import { parseSizeRange, parseTimeWindow, recordDirectTagFilters, recordTagFilters, sizeRangeValue, timeWindowValue, withRecordDirectTags, withRecordTags, withRecordTagSource, type RecordSearch, type SizeRange } from "../navigation";
import { formatSizeInput, modifiedPresetChoices, parseSizeInput, rankTagKeys, refreshChoices, refreshedPresetChoices, registeredPresetChoices, sizePresetChoices, withoutScopeRow, type PathGroupValue, type RecordFilters, type RefreshState, type ScopeRow } from "./model";
import { tagGroupReadQuery, tagKeysQuery } from "./reads";

/** FilterStep is the picker's page: the key list, one tag key's values, or one path filter. */
export type FilterStep = { kind: "keys" } | { kind: "tag"; key: string; direct?: boolean } | { kind: PathFilterKind };

type PathFilterKind = "registered" | "refreshed" | "modified" | "refresh" | "size";

type KeyOption = { kind: "tag"; key: string; selected: number } | { kind: PathFilterKind; selected: number };

type KeyGroup = { label: string; items: KeyOption[] };

const keyOptionLabels = { registered: "Registered", refreshed: "Observed", modified: "Modified", refresh: "Refresh state", size: "Size" } as const satisfies Record<PathFilterKind, string>;

type ValueOption = { count?: number; disabledReason?: string; label: string; size?: string; value: string | null };

type FacetSort = "count" | "size";

/** VALUE_LIMIT is how many of a key's values the picker asks for. */
const VALUE_LIMIT = 1000;

/** facetSize labels the group's size with the group's own coverage. */
function facetSize(value: PathGroupValue, filesystem: boolean) {
  if (filesystem) return sizeLabel(value.allocated_bytes ?? null, value.truncated_count > 0);

  return value.path_count > value.unobserved_count ? sizeLabel(value.size_bytes, value.truncated_count > 0) : undefined;
}

type FilterPickerProps = {
  anchorEl: HTMLElement | null;
  filters: RecordFilters;
  onClose(): void;
  /** Called once the popover has finished closing; the caller places focus. */
  onClosed(): void;
  onNavigate(next: RecordSearch): void;
  onStepChange(step: FilterStep): void;
  /** This browser's previous visit to the record home, when known. */
  previousVisitAt?: string;
  /** The location's own registration, when the server population includes it. */
  scopeRow?: ScopeRow;
  search: RecordSearch;
  step: FilterStep | null;
};

function countLabel(count: number | undefined, size?: string) {
  if (count === undefined) return "";
  return `, ${count.toLocaleString()} registered ${count === 1 ? "path" : "paths"}${size ? `, ${size}` : ""}`;
}

function KeyStep({ onEscape, onSelect, search }: { onEscape(): void; onSelect(step: FilterStep): void; search: RecordSearch }) {
  const tagKeys = useQuery(tagKeysQuery);
  const selectedTags = recordTagFilters(search);
  const selectedDirectTags = recordDirectTagFilters(search);
  const selectedRefresh = search.refresh?.split(",").filter(Boolean) ?? [];
  const keys = rankTagKeys([...new Set([
    ...(tagKeys.data?.map((item) => item.key) ?? []),
    ...Object.keys(selectedTags),
    ...Object.keys(selectedDirectTags),
    ...(search.missing ? [search.missing] : []),
  ])]);
  // Path filters lead: their list is short and fixed, while tag keys can run long.
  const options: KeyOption[] = [
    { kind: "registered", selected: search.since || search.registered ? 1 : 0 },
    { kind: "refreshed", selected: search.refreshed ? 1 : 0 },
    { kind: "modified", selected: search.modified ? 1 : 0 },
    { kind: "refresh", selected: selectedRefresh.length },
    { kind: "size", selected: search.size ? 1 : 0 },
    ...keys.map((key) => ({
      kind: "tag" as const,
      key,
      selected: (selectedTags[key]?.length ?? 0) + (selectedDirectTags[key]?.length ?? 0) + (search.missing === key ? 1 : 0),
    })),
  ];

  const groups: KeyGroup[] = [
    { label: "Fields", items: options.filter((option) => option.kind !== "tag") },
    { label: "Tags", items: options.filter((option) => option.kind === "tag") },
  ].filter((group) => group.items.length > 0);

  return <>
    <Combobox.Root<KeyOption> inline open items={groups} value={null} itemToStringLabel={(option) => option.kind === "tag" ? option.key : keyOptionLabels[option.kind]} onValueChange={(option) => { if (option) onSelect(option.kind === "tag" ? { kind: "tag", key: option.key } : { kind: option.kind }); }}>
      <Combobox.Input aria-label="Filter by…" placeholder="Filter by…" className="filter-search" autoFocus onKeyDown={(event) => { if (event.key === "Escape") onEscape(); }} />
      <Combobox.Empty className="filter-note">No matching filters</Combobox.Empty>
      <Combobox.List aria-label="Filter keys" className="filter-options">{(group: KeyGroup) => <Combobox.Group key={group.label} items={group.items} className="filter-group">
        <Combobox.GroupLabel className="filter-group-label">{group.label}</Combobox.GroupLabel>
        <Combobox.Collection>{(option: KeyOption) => <Combobox.Item key={option.kind === "tag" ? `tag:${option.key}` : option.kind} value={option} className="filter-option"><span>{option.kind === "tag" ? option.key : keyOptionLabels[option.kind]}</span>{option.selected > 0 && <span className="filter-trailing">{option.selected} selected</span>}</Combobox.Item>}</Combobox.Collection>
      </Combobox.Group>}</Combobox.List>
    </Combobox.Root>
    {tagKeys.isPending && <p role="status" className="filter-note">Loading tag keys…</p>}
    {tagKeys.isError && <p role="alert" className="filter-note">Tag keys could not be loaded.</p>}
  </>;
}

function ValueList({ header, label, loading, note, onChange, onEscape, options, selected }: {
  header?: ReactNode; label: string; loading?: boolean; note?: string; onChange(values: ValueOption[]): void; onEscape(): void; options: ValueOption[]; selected: ValueOption[];
}) {
  return <>{header}<Combobox.Root<ValueOption, true> inline open multiple items={options} value={selected} isItemEqualToValue={(left, right) => left.value === right.value} itemToStringLabel={(option) => option.label} onValueChange={onChange}>
    <Combobox.Input aria-label={`Filter ${label} values`} placeholder={`Filter ${label} values`} className="filter-search" autoFocus onKeyDown={(event) => { if (event.key === "Escape") onEscape(); }} />
    <Combobox.Empty className="filter-note">{loading ? "Loading values…" : "No matching values"}</Combobox.Empty>
    <Combobox.List aria-label={`${label} values`} className="filter-options">{(option: ValueOption) => {
      const checked = selected.some((item) => item.value === option.value);
      return <Combobox.Item key={JSON.stringify(option.value)} value={option} disabled={Boolean(option.disabledReason)} className="filter-option" aria-label={`${checked ? "Remove filter" : "Filter to"} ${label}: ${option.label}${countLabel(option.count, option.size)}${option.disabledReason ? `; unavailable: ${option.disabledReason}` : ""}`}>
        <span className="min-w-0 flex-1">{option.label}{option.disabledReason && <span className="block meta">{option.disabledReason}</span>}</span>{option.size && <span className="filter-trailing whitespace-nowrap">{option.size}</span>}{option.count !== undefined && <span className="filter-trailing">{option.count.toLocaleString()}</span>}<span className="filter-check" aria-hidden>{checked && <Check size={16} />}</span>
      </Combobox.Item>;
    }}</Combobox.List>
  </Combobox.Root>{note && <p className="filter-note" role={note === "Values could not be loaded." ? "alert" : undefined}>{note}</p>}</>;
}

function TagValueStep({ direct, filters, onEscape, onNavigate, onSourceChange, scopeRow, search, tagKey }: {
  direct: boolean;
  filters: RecordFilters;
  onEscape(): void;
  onNavigate(next: RecordSearch): void;
  onSourceChange(direct: boolean): void;
  scopeRow?: ScopeRow;
  search: RecordSearch;
  tagKey: string;
}) {
  const [sort, setSort] = useState<FacetSort>("count");
  // Effective facets already omit their own effective key. Suggestions for direct
  // values also omit the edited direct key so another value can be selected.
  const facetFilters = direct && filters.directTags?.[tagKey]
    ? { ...filters, directTags: Object.fromEntries(Object.entries(filters.directTags).filter(([key]) => key !== tagKey)) }
    : filters;
  const facet = useQuery(tagGroupReadQuery(facetFilters, tagKey, direct ? "count" : sort, VALUE_LIMIT));
  const served = facet.data?.values ?? [];
  const values = scopeRow && facet.data ? withoutScopeRow(facet.data, scopeRow, facetFilters, tagKey) : served;
  const storageIDs = facet.data?.storages?.map((storage) => storage.storage_id);
  const contributingIDs = storageIDs?.length ? storageIDs : filters.storageIDs;
  const filesystem = contributingIDs?.length ? contributingIDs.every((id) => id.startsWith("fs_")) : Boolean(filters.machineID);
  const totalValues = facet.data?.total_values;
  const tags = direct ? recordDirectTagFilters(search) : recordTagFilters(search);
  const selectedValues = tags[tagKey] ?? [];
  const missingBlockedReason = search.missing && search.missing !== tagKey
    ? `only one "no tag" filter at a time; no ${search.missing} tag is active`
    : undefined;
  const options: ValueOption[] = [
    ...selectedValues
      .filter((value) => !values.some((facetValue) => facetValue.value === value))
      .map((value) => ({ label: value, value })),
    // "No key tag" is a different kind of answer from a value, so it closes the list.
    ...[...values].filter((facetValue) => !direct || facetValue.value !== null).sort((left, right) => Number(left.value === null) - Number(right.value === null)
      || (!direct && filesystem && sort === "size" ? descending(left.allocated_bytes ?? undefined, right.allocated_bytes ?? undefined) : 0)).map((facetValue) => ({
      count: direct ? undefined : facetValue.path_count,
      disabledReason: facetValue.value === null ? missingBlockedReason : undefined,
      label: facetValue.value ?? `no ${tagKey} tag`,
      size: direct ? undefined : facetSize(facetValue, filesystem),
      value: facetValue.value,
    })),
  ];
  const selected = options.filter((option) => option.value === null ? !direct && search.missing === tagKey : selectedValues.includes(option.value));
  const note = facet.isError
    ? "Values could not be loaded."
    : totalValues !== undefined && totalValues > served.length
      ? direct
        ? `Showing ${served.length.toLocaleString()} suggested values of ${totalValues.toLocaleString()}.`
        : `Showing the ${served.length.toLocaleString()} ${sort === "size" ? "largest" : "most common"} of ${totalValues.toLocaleString()} values.`
      : undefined;

  // "No key tag" and a value of that key cannot both hold, so choosing one clears the other.
  function apply(next: ValueOption[]) {
    if (direct) {
      const directValues = next.flatMap((option) => option.value === null ? [] : [option.value]);
      const missing = search.missing === tagKey && directValues.length ? undefined : search.missing;
      onNavigate({ ...withRecordDirectTags(search, { ...tags, [tagKey]: directValues }), missing });
      return;
    }

    const wasMissing = search.missing === tagKey;
    const pickedMissing = next.some((option) => option.value === null);
    const pickedValues = next.flatMap((option) => option.value === null ? [] : [option.value]);
    const missingNow = pickedMissing && (!wasMissing || pickedValues.length === 0);
    const nextValues = missingNow ? [] : pickedValues;
    const missing = missingNow ? tagKey : wasMissing ? undefined : search.missing;
    onNavigate({ ...withRecordTags(search, { ...tags, [tagKey]: nextValues }), missing });
  }

  const header = <>
    <div className="filter-sort tag-source" role="group" aria-label={`Tag source for ${tagKey}`}>
      <Button size="sm" variant="ghost" aria-pressed={!direct} onClick={() => onSourceChange(false)}>Including inherited</Button>
      <Button size="sm" variant="ghost" aria-pressed={direct} onClick={() => onSourceChange(true)}>Direct only</Button>
    </div>
    {!direct && <div className="filter-sort"><span className="meta">Order by</span><div role="group" aria-label={`Order ${tagKey} values`}><Button size="sm" variant="ghost" aria-pressed={sort === "count"} onClick={() => setSort("count")}>Paths</Button><Button size="sm" variant="ghost" aria-pressed={sort === "size"} onClick={() => setSort("size")}>Size</Button></div></div>}
    {direct && <p className="filter-note">Matches only tags set on the path itself. Suggestions include inherited values.</p>}
    {/* The one place on the record page that adds sizes, so the one place that says how. */}
    {!direct && options.some((option) => option.size) && <p className="filter-note">{sizeNote(facet.data?.basis)}</p>}
  </>;

  return <ValueList header={header} label={direct ? `${tagKey} (direct)` : tagKey} loading={facet.isPending} note={note} onChange={apply} onEscape={onEscape} options={options} selected={selected} />;
}

/**
 * sizeNote says how the sizes of a key's values were added up, by the rule the answer says they
 * were counted under: once, under the nearest registered path's value, or by each path's subtree.
 */
function sizeNote(basis: "partition" | "subtree" | "mixed" | undefined) {
  const partition = vocabulary["basis-partition"].sentence;
  const subtree = `${vocabulary["basis-subtree"].sentence} A registered file or object adds itself under the same rule. Different values can overlap.`;
  if (basis === "partition") return partition;
  if (basis === "mixed") return `On some storage: ${partition} On the rest: ${subtree}`;

  return subtree;
}

function WindowChoice({ checked, label, name, onClick }: { checked: boolean; label: string; name: string; onClick(): void }) {
  return <label className="filter-option window-choice"><input type="radio" name={name} checked={checked} autoFocus={checked} onChange={onClick} /><span>{label}</span></label>;
}

/** LeadingChoice is an extra choice before the presets, such as Since last visit. */
type LeadingChoice = { checked: boolean; label: string; onSelect(): void };

/**
 * TimeWindowStep chooses one time window: Any time, an optional leading choice,
 * relative presets, or a custom range of inclusive local dates.
 */
function TimeWindowStep({ choices, label, leading, onChange, value }: {
  choices: Array<{ label: string; value: string }>;
  label: string;
  leading?: LeadingChoice;
  onChange(value: string | undefined): void;
  /** The window URL value; undefined while no window, or only the leading choice, applies. */
  value: string | undefined;
}) {
  const groupName = useId();
  const chosen = parseTimeWindow(value, choices.map((choice) => choice.value));
  const range = chosen?.kind === "range" ? chosen : undefined;
  const [customOpen, setCustomOpen] = useState(Boolean(range));
  const [from, setFrom] = useState(range?.from ?? "");
  const [to, setTo] = useState(range?.to ?? "");
  const outOfOrder = Boolean(from && to && from > to);
  const custom = customOpen || Boolean(range);

  function choose(next: string | undefined) {
    setCustomOpen(false);
    setFrom("");
    setTo("");
    onChange(next);
  }

  // Custom starts with no bounds, so an active choice is cleared rather than left applied unseen.
  function openCustom() {
    setCustomOpen(true);
    if (leading?.checked || chosen?.kind === "preset") onChange(undefined);
  }

  function applyRange(nextFrom: string, nextTo: string) {
    setFrom(nextFrom);
    setTo(nextTo);
    if (nextFrom && nextTo && nextFrom > nextTo) return;
    onChange(timeWindowValue({ kind: "range", from: nextFrom || undefined, to: nextTo || undefined }));
  }

  return <div aria-label={label} role="radiogroup" className="filter-options">
    <WindowChoice name={groupName} checked={!leading?.checked && !chosen && !custom} label="Any time" onClick={() => choose(undefined)} />
    {leading && <WindowChoice name={groupName} checked={leading.checked && !custom} label={leading.label} onClick={() => {
      choose(undefined);
      leading.onSelect();
    }} />}
    {choices.map((choice) => <WindowChoice name={groupName}
      checked={chosen?.kind === "preset" && chosen.preset === choice.value && !custom}
      key={choice.value}
      label={choice.label}
      onClick={() => choose(choice.value)}
    />)}
    <WindowChoice name={groupName} checked={custom} label="Custom range…" onClick={openCustom} />
    {custom && <div className="filter-range">
      <LabeledInput label="From" type="date" value={from} max={to || undefined} onChange={(event) => applyRange(event.target.value, to)} />
      <LabeledInput label="To" type="date" value={to} min={from || undefined} error={outOfOrder ? "Ends before From" : undefined} onChange={(event) => applyRange(from, event.target.value)} />
    </div>}
  </div>;
}

/** RegisteredStep keeps Since last visit's absolute `since` cutoff beside the `registered` windows. */
function RegisteredStep({ onNavigate, previousVisitAt, search }: { onNavigate(next: RecordSearch): void; previousVisitAt?: string; search: RecordSearch }) {
  const sinceLabel = !search.since || search.since === previousVisitAt
    ? "Since last visit"
    : `Since ${new Date(search.since).toLocaleString("en-GB", { dateStyle: "medium", timeStyle: "short" })}`;
  const cutoff = search.since ?? previousVisitAt;

  return <TimeWindowStep
    choices={registeredPresetChoices}
    label="Registered"
    leading={cutoff ? { checked: Boolean(search.since), label: sinceLabel, onSelect: () => onNavigate({ ...search, registered: undefined, since: cutoff }) } : undefined}
    onChange={(registered) => onNavigate({ ...search, registered, since: undefined })}
    value={search.since ? undefined : search.registered}
  />;
}

/** SizeStep chooses one observed-size bound; custom bounds accept the CLI's size forms. */
function SizeStep({ onNavigate, search }: { onNavigate(next: RecordSearch): void; search: RecordSearch }) {
  const groupName = useId();
  const range = parseSizeRange(search.size);
  const preset = sizePresetChoices.find((choice) => range && choice.range.gte === range.gte && choice.range.lt === range.lt);
  const [customOpen, setCustomOpen] = useState(Boolean(range && !preset));
  const [atLeast, setAtLeast] = useState(range?.gte === undefined ? "" : formatSizeInput(range.gte));
  const [under, setUnder] = useState(range?.lt === undefined ? "" : formatSizeInput(range.lt));
  const custom = customOpen || Boolean(range && !preset);
  const gte = atLeast.trim() ? parseSizeInput(atLeast) : undefined;
  const lt = under.trim() ? parseSizeInput(under) : undefined;
  const invalidAtLeast = Boolean(atLeast.trim()) && gte === undefined;
  const invalidUnder = Boolean(under.trim()) && lt === undefined;
  const outOfOrder = gte !== undefined && lt !== undefined && gte >= lt;

  function choose(next: SizeRange | undefined) {
    setCustomOpen(false);
    setAtLeast("");
    setUnder("");
    onNavigate({ ...search, size: next ? sizeRangeValue(next) : undefined });
  }

  function openCustom() {
    setCustomOpen(true);
    if (preset) onNavigate({ ...search, size: undefined });
  }

  // Typed sizes apply when the field is left or Enter is pressed, never mid-word.
  function applyCustom() {
    if (invalidAtLeast || invalidUnder || outOfOrder) return;
    onNavigate({ ...search, size: sizeRangeValue({ gte, lt }) });
  }

  const sizeField = (fieldLabel: string, value: string, setValue: (next: string) => void, invalid: boolean, placeholder: string) => <LabeledInput label={fieldLabel} error={invalid ? "Use a size such as 500M or 10G" : fieldLabel === "Under" && outOfOrder ? "Must be above At least" : undefined} onBlur={applyCustom} onChange={(event) => setValue(event.target.value)} onKeyDown={(event) => { if (event.key === "Enter") applyCustom(); }} placeholder={placeholder} value={value} />;

  return <div aria-label="Size" role="radiogroup" className="filter-options">
    <WindowChoice name={groupName} checked={!range && !custom} label="Any size" onClick={() => choose(undefined)} />
    {sizePresetChoices.map((choice) => <WindowChoice name={groupName}
      checked={preset === choice && !custom}
      key={choice.label}
      label={choice.label}
      onClick={() => choose(choice.range)}
    />)}
    <WindowChoice name={groupName} checked={custom} label="Custom range…" onClick={openCustom} />
    {custom && <>
      <div className="filter-range">
        {sizeField("At least", atLeast, setAtLeast, invalidAtLeast, "e.g. 10G")}
        {sizeField("Under", under, setUnder, invalidUnder, "e.g. 1T")}
      </div>
      <p className="filter-note">K, M, G, T are powers of 1024; KB, MB, GB, TB of 1000.</p>
    </>}
  </div>;
}

function RefreshStep({ onEscape, onNavigate, search }: { onEscape(): void; onNavigate(next: RecordSearch): void; search: RecordSearch }) {
  const selectedRefresh = (search.refresh?.split(",").filter(Boolean) ?? []) as RefreshState[];
  const options: ValueOption[] = refreshChoices.map((choice) => ({ label: choice.label, value: choice.value }));

  return <ValueList
    label="refresh state"
    onChange={(next) => onNavigate({ ...search, refresh: next.map((option) => option.value).join(",") || undefined })}
    onEscape={onEscape}
    options={options}
    selected={options.filter((option) => selectedRefresh.includes(option.value as RefreshState))}
  />;
}

/**
 * FilterPicker chooses a filter key, then its values, in one popover. Every
 * selection is applied to the URL immediately; the popover stays open so
 * several values can be chosen.
 */
export function FilterPicker({ anchorEl, filters, onClose, onClosed, onNavigate, onStepChange, previousVisitAt, scopeRow, search, step }: FilterPickerProps) {
  const title = step?.kind === "tag" ? step.key : step && step.kind !== "keys" ? keyOptionLabels[step.kind] : undefined;

  return <Popover open={Boolean(anchorEl) && step !== null} onOpenChange={(open) => { if (!open) onClose(); }} onOpenChangeComplete={(open) => { if (!open) onClosed(); }}>
    <PopoverContent anchor={anchorEl} align="start" className="filter-picker" aria-label="Filter registered paths" finalFocus={() => anchorEl}>
    {title && <div className="filter-title"><Button variant="ghost" size="icon-sm" aria-label="Back to filters" onClick={() => onStepChange({ kind: "keys" })}><ArrowLeft /></Button><h2>{title}</h2></div>}

    {step?.kind === "keys" && <KeyStep onEscape={onClose} onSelect={onStepChange} search={search} />}
    {step?.kind === "tag" && <TagValueStep
      direct={step.direct ?? (step.key in recordDirectTagFilters(search) && !(step.key in recordTagFilters(search)))}
      filters={filters}
      key={step.key}
      onEscape={onClose}
      onNavigate={onNavigate}
      onSourceChange={(direct) => {
        const next = withRecordTagSource(search, step.key, direct);
        if (next !== search) onNavigate(next);
        onStepChange({ kind: "tag", key: step.key, direct });
      }}
      scopeRow={scopeRow}
      search={search}
      tagKey={step.key}
    />}
    {step?.kind === "registered" && <RegisteredStep onNavigate={onNavigate} previousVisitAt={previousVisitAt} search={search} />}
    {step?.kind === "refreshed" && <TimeWindowStep
      choices={refreshedPresetChoices}
      label="Observed"
      onChange={(refreshed) => onNavigate({ ...search, refreshed })}
      value={search.refreshed}
    />}
    {step?.kind === "modified" && <TimeWindowStep
      choices={modifiedPresetChoices}
      label="Modified"
      onChange={(modified) => onNavigate({ ...search, modified })}
      value={search.modified}
    />}
    {step?.kind === "size" && <SizeStep onNavigate={onNavigate} search={search} />}
    {step?.kind === "refresh" && <RefreshStep onEscape={onClose} onNavigate={onNavigate} search={search} />}
    </PopoverContent>
  </Popover>;
}
