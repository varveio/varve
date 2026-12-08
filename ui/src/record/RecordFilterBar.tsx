import { ChevronDown, Ellipsis, History, ListFilter, Plus, X } from "lucide-react";
import { Button } from "../components/ui/button";
import { Hint } from "../components/ui/hint";
import { type ReactNode, useState } from "react";
import { DropdownMenu, DropdownMenuContent, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuTrigger } from "../components/ui/dropdown-menu";
import { BELOW_TRIGGER, Popover, PopoverContent, PopoverTrigger } from "../components/ui/popover";
import { useMediaQuery } from "../lib/use-mobile";
import { recordDirectTagFilters, withoutFilters, withQuery, withRecordDirectTags, type RecordSearch } from "../navigation";
import { formatBytes } from "../paths/metrics";
import { FilterPicker, type FilterStep } from "./FilterPicker";
import { ValueRows } from "./RecordShortcuts";
import { activeRecordFilterCount, refreshChoices, type RecordFilters, type RefreshState, type ScopeRow } from "./model";
import { sizeBytes, fieldTerms, plainTerm, presenceTerm, tagField, termValues, tokenizeQuery, withoutToken, withTerms, type QueryToken } from "./query";

/** MachineChoice is one choice of the Machine filter: its words and its `machine` URL value. */
export type MachineChoice = { label: string; token: string };

type RecordFilterBarProps = {
  filters: RecordFilters;
  /** machineGroups are the Machine filter's choices; the filter is hidden without them. */
  machineGroups?: MachineChoice[];
  onNavigate(next: RecordSearch, focusList?: boolean): void;
  /** onSelectQuery focuses the search bar with part of its text selected. */
  onSelectQuery(start: number, end: number): void;
  previousVisitAt?: string;
  /** The server's message about the query, shown under the bar. */
  queryProblem?: ReactNode;
  scopeRow?: ScopeRow;
  search: RecordSearch;
  searchField: ReactNode;
  columnsMenu: ReactNode;
  /** The Sort menu, beside Columns. */
  sortMenu?: ReactNode;
  /** Tag keys that get a row of values above the list; undefined while they are chosen. */
  valueRowKeys?: string[];
};

/** FilterChip is one active filter: a button that edits it, when it can be edited, and its remove control. */
function FilterChip({ label, onDelete, onClick, "aria-label": name, title }: { label: string; onDelete(): void; onClick?(): void; "aria-label"?: string; title?: string }) {
  return <span className="active-filter" title={title}>{onClick ? <button type="button" aria-label={name} onClick={onClick}>{label}</button> : <span aria-label={name}>{label}</span>}<button type="button" aria-label={`Remove filter ${label}`} onClick={onDelete}><X size={14} aria-hidden /></button></span>;
}

/** valuesLabel says a term's values for a chip: a value with a comma, a quote or spaces at its ends is quoted, so `succ,eeded` never reads as two values. */
export function valuesLabel(values: string[]) {
  return values.map((value) => /[,"]|^\s|\s$|^$/.test(value) ? JSON.stringify(value) : value).join(", ");
}

const comparisons: Record<string, string> = { ">": ">", ">=": "≥", "<": "<", "<=": "≤" };

/**
 * tokenLabel says one item of the query in a chip's words: `env: prod, dev`, `not stage: tmp`,
 * `has @error`, `size ≥ 1.0 GiB`, `modified < now-90d`; free text in quotes and a group as typed.
 */
export function tokenLabel(text: string, token: QueryToken) {
  if (token.kind === "group") return text.slice(token.start, token.end);
  if (token.kind === "word") return JSON.stringify(token.text);
  const { field, match } = token;
  if (match === "*") return `${token.negated ? "no" : "has"} ${field}`;
  const shown = (value: string) => field === "size" && sizeBytes(value) !== undefined ? formatBytes(sizeBytes(value)!) : value;
  const not = token.negated ? "not " : "";
  const comparison = /^([<>]=?)(.+)$/.exec(match);
  if (comparison) return `${not}${field} ${comparisons[comparison[1]]} ${shown(comparison[2])}`;
  const values = termValues(match);
  const range = values ? undefined : /^([^"*\\]+?)\.\.([^"*\\]+)$/.exec(match);
  if (range) return `${not}${field} ${shown(range[1])} – ${shown(range[2])}`;
  return `${not}${field}: ${values ? valuesLabel(values) : match}`;
}

/**
 * tokenStep is the picker step that edits a term, where one can show it: a tag's values or its
 * absence, an attribute's values, bounds or presence, and a size or time window. Anything else is
 * edited in the bar.
 */
function tokenStep(token: QueryToken): FilterStep | undefined {
  // A direct tag's term is edited in the bar until the tag step can show one.
  if (token.kind !== "term" || token.direct) return undefined;
  const { key, match, negated, on } = token;
  if (on === "builtin") return (key === "size" || key === "registered" || key === "refreshed" || key === "modified") && !negated ? { kind: key } : undefined;
  if (on === "attribute") return plainTerm(token) || match === "*" || (!negated && /^(?:>=|<)[^=]/.test(match)) ? { kind: "attribute", key } : undefined;
  return plainTerm(token) || presenceTerm(token, true) ? { kind: "tag", key } : undefined;
}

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
      <DropdownMenuContent align="start" aria-label="Machine" collisionAvoidance={BELOW_TRIGGER}>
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
 * RecordFilterBar renders the search bar, Filter picker, since-last-visit, Sort and Columns
 * controls; the server's message about the query; from 768 px a row of values of the most useful
 * tag key; and one line of removable, editable chips: one for each item of the query, and one
 * for each filter outside it. Each filter shows once, where it is changed: a value picked in a row
 * shows pressed there, not again as a chip.
 */
export function RecordFilterBar({ columnsMenu, filters, machineGroups, onNavigate, onSelectQuery, previousVisitAt, queryProblem, scopeRow, search, searchField, sortMenu, valueRowKeys }: RecordFilterBarProps) {
  const [filterButton, setFilterButton] = useState<HTMLButtonElement | null>(null);
  // The picker anchors to the control that opened it; a chip opens it from the Filter button, since a chip unmounts when its last value is cleared.
  const [opener, setOpener] = useState<HTMLElement | null>(null);
  const [step, setStep] = useState<FilterStep | null>(null);
  const compact = useMediaQuery("(max-width: 599px)");
  const rowsHidden = useMediaQuery("(max-width: 767px)");
  const rowKeys = !rowsHidden ? valueRowKeys ?? [] : [];
  const directTags = recordDirectTagFilters(search);
  const anchor = opener?.isConnected ? opener : filterButton;
  const query = search.q ?? "";
  const { tokens } = tokenizeQuery(query);

  function openStep(next: FilterStep, from: HTMLElement | null = filterButton) {
    setOpener(from);
    setStep(next);
  }

  const selectedRefresh = (search.refresh?.split(",").filter(Boolean) ?? []) as RefreshState[];

  function removeDirectTagKey(key: string) {
    const nextTags = { ...directTags };
    delete nextTags[key];
    onNavigate(withRecordDirectTags(search, nextTags));
  }

  function clearAll() {
    setStep(null);
    onNavigate(withoutFilters(search), true);
  }

  // A value picked in a row shows pressed there, so its term is not repeated as a chip.
  const rowFields = rowKeys.map(tagField);
  const chipTokens = tokens.filter((token) => !(plainTerm(token) && rowFields.includes(token.field)));
  const directEntries = Object.entries(directTags).map(([key, values]) => ({ key, label: `${key} (direct): ${valuesLabel(values)}` }));

  // Since last visit is the registration time of this browser's previous visit, `registered:>=INSTANT`.
  const since = fieldTerms(tokens, "registered", (token) => !token.negated && /^>=\d{4}-\d\d-\d\dT/.test(token.match));
  const sinceDisabled = !since.length && !previousVisitAt;
  const sinceExplanation = sinceDisabled ? "Since last visit is unavailable until this browser has visited the record home once." : undefined;
  const activeFilterCount = activeRecordFilterCount({ ...search, path: undefined, storage: undefined });
  // A real toggle button: pressed shows the selected fill; unavailable stays focusable with its reason.
  const sinceControl = <Button
    aria-describedby={sinceDisabled ? "since-last-visit-help" : undefined}
    aria-disabled={sinceDisabled || undefined}
    aria-label={since.length ? "Remove since last visit filter" : "Filter to paths registered since last visit"}
    aria-pressed={since.length > 0}
    onClick={() => {
      if (sinceDisabled) return;
      if (since.length) onNavigate(withQuery(search, withTerms(query, since, [])), true);
      else if (previousVisitAt) onNavigate(withQuery(search, withTerms(query, fieldTerms(tokens, "registered", (token) => !token.negated), [`registered:>=${previousVisitAt}`])), true);
    }}
    className={sinceDisabled ? "since-unavailable" : undefined}
    variant="outline"
  ><History />Since last visit</Button>;
  // Below 600 px the Machine control sits in More options, so an active machine also shows as a chip.
  const machineChip = compact && machineGroups && search.machine ? machineSummary(machineGroups, search.machine) : undefined;
  const showChips = Boolean(machineChip) || chipTokens.length > 0 || directEntries.length > 0 || activeFilterCount >= 2 || selectedRefresh.length > 0;
  const refreshLabel = selectedRefresh.map((value) => refreshChoices.find((choice) => choice.value === value)?.label ?? value).join(", ");

  return <section aria-label="Record filters" className="record-filters">
    <div className="record-controls">
      {searchField}
      {compact
        ? <>
          <Button aria-expanded={Boolean(step)} aria-haspopup="dialog" aria-label="Filter" onClick={(event) => openStep({ kind: "keys" }, event.currentTarget)} ref={setFilterButton} size="icon" variant="outline"><ListFilter /></Button>
          <Popover>
            <PopoverTrigger render={<Button aria-label="More options" size="icon" variant="outline" />}><Ellipsis /></PopoverTrigger>
            <PopoverContent align="end" aria-label="More options" className="record-overflow" collisionAvoidance={BELOW_TRIGGER}>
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
    {queryProblem}
    {rowKeys.length > 0 && <ValueRows filters={filters} keys={rowKeys} onMore={(key, from) => openStep({ kind: "tag", key }, from)} onNavigate={onNavigate} search={search} />}
    {showChips && <div className="active-filters" aria-label="Active record filters">
      {machineChip && <FilterChip label={`Machine: ${machineChip}`} onDelete={() => onNavigate({ ...search, machine: undefined })} />}
      {chipTokens.map((token) => {
        const label = token.kind === "term" && since.includes(token) && token.match === `>=${previousVisitAt}` ? "registered since last visit" : tokenLabel(query, token);
        const edit = tokenStep(token);
        return <FilterChip
          aria-label={`Edit filter ${label}`}
          key={`${token.start}:${token.end}`}
          label={label}
          onClick={() => edit ? openStep(edit) : onSelectQuery(token.start, token.end)}
          onDelete={() => onNavigate(withQuery(search, withoutToken(query, token)))}
          title={query.slice(token.start, token.end)}
        />;
      })}
      {directEntries.map((entry) => <FilterChip
        aria-label={`Edit filter ${entry.label}`}
        key={`direct:${entry.key}`}
        label={entry.label}
        onClick={() => openStep({ kind: "tag", key: entry.key, direct: true })}
        onDelete={() => removeDirectTagKey(entry.key)}
      />)}
      {selectedRefresh.length > 0 && <FilterChip
        aria-label={`Edit filter refresh state: ${refreshLabel}`}
        label={refreshLabel}
        onClick={() => openStep({ kind: "refresh" })}
        onDelete={() => onNavigate({ ...search, refresh: undefined })}
      />}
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
