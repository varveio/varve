import { ChevronDown, Ellipsis, History, ListFilter, Plus, X } from "lucide-react";
import { Button } from "../components/ui/button";
import { Hint } from "../components/ui/hint";
import { type ReactNode, useState } from "react";
import { DropdownMenu, DropdownMenuContent, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuTrigger } from "../components/ui/dropdown-menu";
import { Popover, PopoverContent, PopoverTrigger } from "../components/ui/popover";
import { useMediaQuery } from "../lib/use-mobile";
import { recordDirectTagFilters, recordTagFilters, withRecordDirectTags, withRecordTags, type RecordSearch } from "../navigation";
import { FilterPicker, type FilterStep } from "./FilterPicker";
import { ValueRows } from "./RecordShortcuts";
import { activeRecordFilterCount, modifiedWindowLabel, refreshChoices, refreshedWindowLabel, registeredWindowLabel, sizeRangeLabel, type RecordFilters, type RefreshState, type ScopeRow } from "./model";

/** MachineChoice is one choice of the Machine filter: its words and its `machine` URL value. */
export type MachineChoice = { label: string; token: string };

type RecordFilterBarProps = {
  filters: RecordFilters;
  /** machineGroups are the Machine filter's choices; the filter is hidden without them. */
  machineGroups?: MachineChoice[];
  onNavigate(next: RecordSearch, focusList?: boolean): void;
  previousVisitAt?: string;
  scopeRow?: ScopeRow;
  search: RecordSearch;
  searchField: ReactNode;
  columnsMenu: ReactNode;
  /** The Sort menu, beside Columns. */
  sortMenu?: ReactNode;
  /** Tag keys that get a row of values above the list; undefined while they are chosen. */
  valueRowKeys?: string[];
};

function cutoffLabel(value: string) {
  const date = new Date(value);
  if (Number.isNaN(date.valueOf())) return value;

  return date.toLocaleDateString("en-GB", { day: "numeric", month: "short", timeZone: "UTC" });
}

/** FilterChip is one active filter: a button that edits it, when it can be edited, and its remove control. */
function FilterChip({ label, onDelete, onClick, "aria-label": name, title }: { label: string; onDelete(): void; onClick?(): void; "aria-label"?: string; title?: string }) {
  return <span className="active-filter" title={title}>{onClick ? <button type="button" aria-label={name} onClick={onClick}>{label}</button> : <span aria-label={name}>{label}</span>}<button type="button" aria-label={`Remove filter ${label}`} onClick={onDelete}><X size={14} aria-hidden /></button></span>;
}

/** WindowChip is one range filter's chip. */
function WindowChip({ label, onDelete, onEdit }: { label: string; onDelete(): void; onEdit(): void }) {
  return <FilterChip aria-label={`Edit filter ${label}`} label={label} onClick={onEdit} onDelete={onDelete} />;
}

function capitalize(text: string) {
  return text.slice(0, 1).toUpperCase() + text.slice(1);
}

type TagEntry = { key: string; direct: boolean; label: string; summary: string; onDelete(): void };

/** machineSummary names the selected machine filter, or its raw URL value when no group matches it. */
function machineSummary(groups: MachineChoice[], machine: string) {
  return groups.find((group) => group.token === machine)?.label ?? machine;
}

/**
 * MachineSelect is the Machine toolbar control: one machine's Filesystems, or every Bucket,
 * chosen by the `machine` URL value. An active one carries its own remove button.
 */
function MachineSelect({ groups, onNavigate, search }: { groups: MachineChoice[]; onNavigate(next: RecordSearch, focusList?: boolean): void; search: RecordSearch }) {
  const summary = search.machine ? machineSummary(groups, search.machine) : "All";

  return <span className="filter-select" data-active={search.machine ? "" : undefined}>
    <DropdownMenu>
      <DropdownMenuTrigger render={<Button aria-label={search.machine ? `Edit filter machine: ${summary}` : "Filter by machine"} className="filter-select-trigger" variant="outline" />}>
        <span className="filter-select-label">Machine</span>
        <span className="filter-select-value">{summary}</span>
        {!search.machine && <ChevronDown aria-hidden />}
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" aria-label="Machine">
        <DropdownMenuRadioGroup aria-label="Machine" value={search.machine ?? ""} onValueChange={(value) => onNavigate({ ...search, machine: value || undefined }, true)}>
          <DropdownMenuRadioItem value="">All</DropdownMenuRadioItem>
          {groups.map((group) => <DropdownMenuRadioItem key={group.token} value={group.token}>{group.label}</DropdownMenuRadioItem>)}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
    {search.machine && <button type="button" aria-label={`Remove filter machine: ${summary}`} className="filter-select-clear" onClick={() => onNavigate({ ...search, machine: undefined })}><X size={14} aria-hidden /></button>}
  </span>;
}

/**
 * RecordFilterBar renders the search, Filter picker, since-last-visit, Sort and Columns
 * controls; from 768 px a row of values for each of the most useful tag keys; and one line
 * of removable, editable chips for every other active filter. Each filter shows once, where
 * it is changed: a value picked in a row shows pressed there, not again as a chip.
 */
export function RecordFilterBar({ columnsMenu, filters, machineGroups, onNavigate, previousVisitAt, scopeRow, search, searchField, sortMenu, valueRowKeys }: RecordFilterBarProps) {
  const [filterButton, setFilterButton] = useState<HTMLButtonElement | null>(null);
  // The picker anchors to the control that opened it; a chip opens it from the Filter button, since a chip unmounts when its last value is cleared.
  const [opener, setOpener] = useState<HTMLElement | null>(null);
  const [step, setStep] = useState<FilterStep | null>(null);
  const compact = useMediaQuery("(max-width: 599px)");
  const rowsHidden = useMediaQuery("(max-width: 767px)");
  const rowKeys = !rowsHidden ? valueRowKeys ?? [] : [];
  const tags = recordTagFilters(search);
  const directTags = recordDirectTagFilters(search);
  const anchor = opener?.isConnected ? opener : filterButton;

  function openStep(next: FilterStep, from: HTMLElement | null = filterButton) {
    setOpener(from);
    setStep(next);
  }

  const selectedRefresh = (search.refresh?.split(",").filter(Boolean) ?? []) as RefreshState[];

  function removeTagKey(key: string) {
    const nextTags = { ...tags };
    delete nextTags[key];
    onNavigate(withRecordTags(search, nextTags));
  }

  function removeDirectTagKey(key: string) {
    const nextTags = { ...directTags };
    delete nextTags[key];
    onNavigate(withRecordDirectTags(search, nextTags));
  }

  function clearAll() {
    setStep(null);
    onNavigate({ q: search.q, sort: search.sort, view: search.view }, true);
  }

  const tagEntries: Array<TagEntry & { missing?: boolean }> = [
    ...Object.entries(tags).map(([key, values]) => ({ key, direct: false, label: `${key}: ${values.join(", ")}`, summary: values.length > 1 ? `${values[0]} +${values.length - 1}` : values[0], onDelete: () => removeTagKey(key) })),
    ...Object.entries(directTags).map(([key, values]) => ({ key, direct: true, label: `${key} (direct): ${values.join(", ")}`, summary: `Direct ${values.length > 1 ? `${values[0]} +${values.length - 1}` : values[0]}`, onDelete: () => removeDirectTagKey(key) })),
    ...(search.missing ? [{ key: search.missing, direct: false, missing: true, label: `${search.missing}: not tagged`, summary: "none", onDelete: () => onNavigate({ ...search, missing: undefined }) }] : []),
  ];
  // A value picked in a row shows pressed there, so it is not repeated as a chip.
  const chipEntries = tagEntries.filter((entry) => entry.direct || entry.missing || !rowKeys.includes(entry.key));

  const sinceDisabled = !search.since && !previousVisitAt;
  const sinceExplanation = sinceDisabled ? "Since last visit is unavailable until this browser has visited the record home once." : undefined;
  const activeFilterCount = activeRecordFilterCount({ ...search, path: undefined, storage: undefined });
  // A real toggle button: pressed shows the selected fill; unavailable stays focusable with its reason.
  const sinceControl = <Button
    aria-describedby={sinceDisabled ? "since-last-visit-help" : undefined}
    aria-disabled={sinceDisabled || undefined}
    aria-label={search.since ? "Remove since last visit filter" : "Filter to paths registered since last visit"}
    aria-pressed={Boolean(search.since)}
    onClick={() => {
      if (sinceDisabled) return;
      if (search.since) onNavigate({ ...search, since: undefined }, true);
      else if (previousVisitAt) onNavigate({ ...search, registered: undefined, since: previousVisitAt }, true);
    }}
    className={sinceDisabled ? "since-unavailable" : undefined}
    variant="outline"
  ><History />Since last visit</Button>;
  const registeredLabel = search.since
    ? search.since === previousVisitAt ? "Registered since last visit" : `Registered since ${cutoffLabel(search.since)}`
    : registeredWindowLabel(search.registered);
  const refreshedLabel = refreshedWindowLabel(search.refreshed);
  const modifiedLabel = modifiedWindowLabel(search.modified);
  const sizeLabel = sizeRangeLabel(search.size);
  // Below 600 px the Machine control sits in More options, so an active machine also shows as a chip.
  const machineChip = compact && machineGroups && search.machine ? machineSummary(machineGroups, search.machine) : undefined;
  const showChips = Boolean(machineChip) || chipEntries.length > 0 || activeFilterCount >= 2 || Boolean(registeredLabel || refreshedLabel || modifiedLabel || sizeLabel) || selectedRefresh.length > 0;
  const refreshLabel = selectedRefresh.map((value) => refreshChoices.find((choice) => choice.value === value)?.label ?? value).join(", ");

  return <section aria-label="Record filters" className="record-filters">
    <div className="record-controls">
      {searchField}
      {compact
        ? <>
          <Button aria-expanded={Boolean(step)} aria-haspopup="dialog" aria-label="Filter" onClick={(event) => openStep({ kind: "keys" }, event.currentTarget)} ref={setFilterButton} size="icon" variant="outline"><ListFilter /></Button>
          <Popover>
            <PopoverTrigger render={<Button aria-label="More options" size="icon" variant="outline" />}><Ellipsis /></PopoverTrigger>
            <PopoverContent align="end" aria-label="More options" className="record-overflow">
              {machineGroups && <MachineSelect groups={machineGroups} onNavigate={onNavigate} search={search} />}
              {sinceExplanation ? <Hint title={sinceExplanation}>{sinceControl}</Hint> : sinceControl}
              {columnsMenu}
            </PopoverContent>
          </Popover>
        </>
        : <>
          {machineGroups && <MachineSelect groups={machineGroups} onNavigate={onNavigate} search={search} />}
          <Button aria-expanded={Boolean(step)} aria-haspopup="dialog" onClick={(event) => openStep({ kind: "keys" }, event.currentTarget)} ref={setFilterButton} variant="outline"><Plus />Filter</Button>
          {sinceExplanation ? <Hint title={sinceExplanation}>{sinceControl}</Hint> : sinceControl}
          <div className="columns-control">{sortMenu}{columnsMenu}</div>
        </>}
      {sinceExplanation && <span className="visually-hidden" id="since-last-visit-help">{sinceExplanation}</span>}
    </div>
    {rowKeys.length > 0 && <ValueRows filters={filters} keys={rowKeys} onMore={(key, from) => openStep({ kind: "tag", key }, from)} onNavigate={onNavigate} search={search} />}
    {showChips && <div className="active-filters" aria-label="Active record filters">
      {machineChip && <FilterChip label={`Machine: ${machineChip}`} onDelete={() => onNavigate({ ...search, machine: undefined })} />}
      {chipEntries.map((entry) => <FilterChip
        aria-label={`Edit filter ${entry.label}`}
        key={`${entry.direct ? "direct" : "tag"}:${entry.key}`}
        label={entry.label}
        onClick={() => openStep({ kind: "tag", key: entry.key, direct: entry.direct })}
        onDelete={entry.onDelete}
      />)}
      {selectedRefresh.length > 0 && <FilterChip
        aria-label={`Edit filter refresh state: ${refreshLabel}`}
        label={refreshLabel}
        onClick={() => openStep({ kind: "refresh" })}
        onDelete={() => onNavigate({ ...search, refresh: undefined })}
      />}
      {registeredLabel && <WindowChip label={registeredLabel} onDelete={() => onNavigate({ ...search, registered: undefined, since: undefined })} onEdit={() => openStep({ kind: "registered" })} />}
      {refreshedLabel && <WindowChip label={refreshedLabel} onDelete={() => onNavigate({ ...search, refreshed: undefined })} onEdit={() => openStep({ kind: "refreshed" })} />}
      {modifiedLabel && <WindowChip label={modifiedLabel} onDelete={() => onNavigate({ ...search, modified: undefined })} onEdit={() => openStep({ kind: "modified" })} />}
      {sizeLabel && <WindowChip label={sizeLabel} onDelete={() => onNavigate({ ...search, size: undefined })} onEdit={() => openStep({ kind: "size" })} />}
      {activeFilterCount >= 2 && <Button className="active-filters-clear" onClick={clearAll} variant="ghost">Clear all</Button>}
    </div>}

    <FilterPicker
      anchorEl={anchor}
      filters={filters}
      onClose={() => setStep(null)}
      // Focus returns to Filter even when a chip opened the picker and has since unmounted.
      onClosed={() => anchor?.focus()}
      onNavigate={(next) => onNavigate(next)}
      onStepChange={setStep}
      previousVisitAt={previousVisitAt}
      scopeRow={scopeRow}
      search={search}
      step={step}
    />
  </section>;
}
