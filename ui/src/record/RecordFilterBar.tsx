import { ChevronDown, Ellipsis, History, ListFilter, Plus, X } from "lucide-react";
import { Button } from "../components/ui/button";
import { Hint } from "../components/ui/hint";
import { type ReactNode, useState } from "react";
import { DropdownMenu, DropdownMenuContent, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuTrigger } from "../components/ui/dropdown-menu";
import { BELOW_TRIGGER, Popover, PopoverContent, PopoverTrigger } from "../components/ui/popover";
import { useMediaQuery } from "../lib/use-mobile";
import { withQuery, type RecordSearch } from "../navigation";
import { utcTime } from "../paths/RelativeTime";
import { FilterPicker, type FilterStep } from "./FilterPicker";
import { tokenStep } from "./pills";
import { type FeatureKey, ValueRow, type RowKey } from "./RecordShortcuts";
import type { RecordFilters } from "./model";
import { fieldTerms, tokenizeQuery, withTerms, type QueryToken } from "./query";

/** MachineChoice is one choice of the Machine filter: its words and its `machine` URL value. */
export type MachineChoice = { label: string; token: string };

type RecordFilterBarProps = {
  filters: RecordFilters;
  onNavigate(next: RecordSearch, focusList?: boolean): void;
  previousVisitAt?: string;
  /** The server's message about the query, shown under the bar. */
  queryProblem?: ReactNode;
  search: RecordSearch;
  /** The search bar, given what opens a term's picker step from its pill, and whether that step is open. */
  searchField(edit: { editing: boolean; onEditTerm(token: QueryToken, anchor: HTMLElement): void }): ReactNode;
  columnsMenu: ReactNode;
  /** Group by and Sort, or Measure, beside Columns, and in More options on a phone. */
  viewControls?: ReactNode;
  /** List or Nested, at the end of the controls row before Since last visit, on a location's page. */
  layout?: ReactNode;
  /**
   * A line under the controls row on how the list is shown, as when a query turns Nested into a
   * list. Its live region is held, empty, wherever there is a `layout`, so a line that comes is read out.
   */
  layoutNote?: ReactNode;
  /** The value row's key, absent where the row is not shown, as on a grouped table. */
  rowKey?: RowKey;
  /** Features the row's key on the storage's root, where it can be. */
  featureRowKey?: FeatureKey;
};

/** machineSummary names the selected machine filter, or its raw URL value when no group matches it. */
function machineSummary(groups: MachineChoice[], machine: string) {
  return groups.find((group) => group.token === machine)?.label ?? machine;
}

/**
 * MachineSelect is the record home's Machine control, in its scope strip: one machine's
 * Filesystems, or every Bucket, chosen by the `machine` URL value. An active one carries its own
 * remove button.
 */
export function MachineSelect({ groups, onNavigate, search }: { groups: MachineChoice[]; onNavigate(next: RecordSearch, focusList?: boolean): void; search: RecordSearch }) {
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
 * RecordFilterBar renders the toolbar's rows: the search bar alone, whose pills are the query's
 * items; the message about a refused query; Filter, Group by, Sort and Columns, with List or
 * Nested and Since last visit at the end; and from 768 px a row of values of one tag key, which its label changes. A value picked
 * in the row shows pressed there and as its pill.
 */
export function RecordFilterBar({ columnsMenu, filters, layout, layoutNote, onNavigate, previousVisitAt, queryProblem, search, searchField, viewControls, rowKey, featureRowKey }: RecordFilterBarProps) {
  const [filterButton, setFilterButton] = useState<HTMLButtonElement | null>(null);
  // The picker anchors to the control that opened it, a pill or Filter; Filter stands in once that pill is gone.
  const [opener, setOpener] = useState<HTMLElement | null>(null);
  const [step, setStep] = useState<FilterStep | null>(null);
  const compact = useMediaQuery("(max-width: 599px)");
  const rowsHidden = useMediaQuery("(max-width: 767px)");
  const anchor = opener?.isConnected ? opener : filterButton;
  const query = search.q ?? "";
  const { tokens } = tokenizeQuery(query);

  function openStep(next: FilterStep, from: HTMLElement | null = filterButton) {
    setOpener(from);
    setStep(next);
  }

  // Since last visit is the registration time of this browser's previous visit, `registered:>=INSTANT`.
  const since = fieldTerms(tokens, "registered", (token) => !token.negated && /^>=\d{4}-\d\d-\d\dT/.test(token.match));
  // An icon toggle, shown once this browser has visited before: pressed while its term is in the query.
  const sinceControl = previousVisitAt && <Hint title={`Registered since your last visit, ${utcTime(previousVisitAt)}`}>
    <Button
      aria-label={since.length ? "Remove since last visit filter" : "Filter to paths registered since last visit"}
      aria-pressed={since.length > 0}
      onClick={() => {
        if (since.length) onNavigate(withQuery(search, withTerms(query, since, [])), true);
        else onNavigate(withQuery(search, withTerms(query, fieldTerms(tokens, "registered", (token) => !token.negated), [`registered:>=${previousVisitAt}`])), true);
      }}
      size="icon-sm"
      variant="ghost"
    ><History /></Button>
  </Hint>;

  return <section aria-label="Record filters" className="record-filters">
    <div className="record-bar-row">{searchField({
      editing: step !== null,
      onEditTerm: (token, from) => {
        const edit = tokenStep(token);
        if (edit) openStep(edit, from);
      },
    })}</div>
    {queryProblem}
    <div className="record-controls" data-testid="controls-row">
      {compact
        ? <>
          <Button aria-expanded={Boolean(step)} aria-haspopup="dialog" aria-label="Filter" onClick={(event) => openStep({ kind: "keys" }, event.currentTarget)} ref={setFilterButton} size="icon-sm" variant="outline"><ListFilter /></Button>
          <Popover>
            <PopoverTrigger render={<Button aria-label="More options" size="icon-sm" variant="outline" />}><Ellipsis /></PopoverTrigger>
            <PopoverContent align="end" aria-label="More options" className="record-overflow" collisionAvoidance={BELOW_TRIGGER}>
              {viewControls}
              {columnsMenu}
            </PopoverContent>
          </Popover>
        </>
        : <>
          <Button aria-expanded={Boolean(step)} aria-haspopup="dialog" onClick={(event) => openStep({ kind: "keys" }, event.currentTarget)} ref={setFilterButton} size="sm" variant="outline"><Plus />Filter</Button>
          {viewControls}
          {columnsMenu}
        </>}
      <span className="record-controls-end">{layout}{sinceControl}</span>
    </div>
    {layout && <p className="nest-note" role="status">{layoutNote}</p>}
    {!rowsHidden && rowKey && rowKey.key !== null && <ValueRow feature={featureRowKey} filters={filters} onMore={(key, from) => openStep({ kind: "tag", key }, from)} onNavigate={onNavigate} rowKey={rowKey} search={search} />}

    <FilterPicker
      anchorEl={anchor}
      filters={filters}
      onClose={() => setStep(null)}
      // Focus returns to Filter even when a chip opened the picker and has since unmounted.
      onClosed={() => anchor?.focus()}
      onNavigate={(next) => onNavigate(next)}
      onStepChange={setStep}
      previousVisitAt={previousVisitAt}
      search={search}
      step={step}
    />
  </section>;
}
