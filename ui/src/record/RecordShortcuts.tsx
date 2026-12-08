import { useQueries, useQuery } from "@tanstack/react-query";
import { ArrowDownUp, X } from "lucide-react";
import { useLayoutEffect, useRef, useState } from "react";
import { Button } from "../components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuTrigger } from "../components/ui/dropdown-menu";
import { BELOW_TRIGGER } from "../components/ui/popover";
import { withQuery, type RecordSearch } from "../navigation";
import { fieldValues, tagField, withFieldValues } from "./query";
import type { PathGroupValue, RecordFilters, RecordListSort } from "./model";
import { tagGroupRowQuery, tagKeysQuery } from "./reads";

/** VALUE_ROWS is how many tag keys get a row of values above the list: one, so the list starts high. */
const VALUE_ROWS = 1;

/** CANDIDATE_KEYS is how many keys are weighed for the row, so choosing them costs a bounded number of reads. */
const CANDIDATE_KEYS = 6;

/** ROW_VALUES is how many of a key's values one read asks for; a row shows as many as fit on its line. */
const ROW_VALUES = 20;

const LEADING_KEYS = ["project", "kind"];

function namedValues(values: PathGroupValue[] | undefined) {
  return (values ?? []).filter((value): value is PathGroupValue & { value: string } => value.value !== null);
}

/**
 * useValueRowKeys chooses which tag key gets the row: project or kind when it has two or
 * more values here, else the key on the most paths here. It weighs the location's whole
 * population, not the filtered one, so the rows stay put while values are picked.
 */
export function useValueRowKeys(scopeFilters: RecordFilters, enabled: boolean): string[] | undefined {
  const tagKeys = useQuery({ ...tagKeysQuery, enabled });
  const ranked = [...(tagKeys.data ?? [])].sort((left, right) => right.path_count - left.path_count).map((item) => item.key);
  const candidates = [...LEADING_KEYS.filter((key) => ranked.includes(key)), ...ranked.filter((key) => !LEADING_KEYS.includes(key))].slice(0, CANDIDATE_KEYS);
  const facets = useQueries({ queries: candidates.map((key) => ({ ...tagGroupRowQuery(scopeFilters, key, "count", ROW_VALUES), enabled })) });

  if (!enabled || tagKeys.isPending || facets.some((facet) => facet.isPending)) return undefined;

  const usable = candidates
    .map((key, index) => {
      const values = namedValues(facets[index].data?.values);
      return { key, leading: LEADING_KEYS.indexOf(key), paths: values.reduce((sum, value) => sum + value.path_count, 0), values: values.length };
    })
    // One value is not a choice.
    .filter((candidate) => candidate.values >= 2);
  // Project, then kind, then the rest by how many paths here carry them.
  const rank = (leading: number) => leading < 0 ? LEADING_KEYS.length : leading;
  usable.sort((left, right) => rank(left.leading) - rank(right.leading) || right.paths - left.paths);

  return usable.slice(0, VALUE_ROWS).map((candidate) => candidate.key);
}

/**
 * ValueRow is one tag key's values on one line, most common first, each a toggle filter with
 * its count of registered paths here. A chosen value leads the row so it never falls past
 * the line's end, and carries a visible × that says pressing it again clears it; the values
 * that do not fit are behind More, which opens the key's full list.
 * Sizes stay in that list, where they are qualified: nested registered paths overlap, so a
 * row of sizes would read as a breakdown it is not.
 */
function ValueRow({ filters, onMore, onNavigate, search, tagKey }: {
  filters: RecordFilters;
  onMore(anchor: HTMLElement): void;
  onNavigate(next: RecordSearch, focusList?: boolean): void;
  search: RecordSearch;
  tagKey: string;
}) {
  const facet = useQuery(tagGroupRowQuery(filters, tagKey, "count", ROW_VALUES));
  const query = search.q ?? "";
  const chosen = fieldValues(query, tagField(tagKey));
  const values = namedValues(facet.data?.values);
  const counts = new Map(values.map((value) => [value.value, value.path_count]));
  const ordered = [...chosen, ...values.map((value) => value.value).filter((value) => !chosen.includes(value))];
  const totalValues = facet.data?.total_values;
  const lineRef = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(ordered.length);

  // Count the values that fit on the first line; the rest are reached through More.
  useLayoutEffect(() => {
    const line = lineRef.current;
    if (!line) return;

    const measure = () => {
      const items = [...line.children] as HTMLElement[];
      const top = items[0]?.offsetTop;
      setVisible(items.filter((item) => item.offsetTop === top).length);
    };
    measure();
    // Without ResizeObserver the first measurement stands.
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(line);
    return () => observer.disconnect();
  }, [ordered.join("\u0000")]);

  const toggle = (value: string) => {
    const next = chosen.includes(value) ? chosen.filter((item) => item !== value) : [...chosen, value];
    onNavigate(withQuery(search, withFieldValues(query, tagField(tagKey), next)), true);
  };
  // Every value is known only when one read returned them all; otherwise More has no count.
  const complete = typeof totalValues === "number" && values.length === totalValues - (facet.data?.values.some((value) => value.value === null) ? 1 : 0);
  const hidden = ordered.length - visible;
  const moreLabel = facet.isPending ? undefined : complete ? hidden > 0 ? `+${hidden} more` : undefined : "More";

  if (!facet.isPending && ordered.length === 0 && !moreLabel) return null;

  return <div aria-label={`Filter by ${tagKey}`} className="value-row" role="group">
    <span className="value-row-key">{tagKey}</span>
    <div className="value-row-values" ref={lineRef}>
      {ordered.map((value) => {
        const picked = chosen.includes(value);
        const count = counts.has(value) ? `${counts.get(value)!.toLocaleString()} registered ${counts.get(value) === 1 ? "path" : "paths"} tagged ${tagKey}=${value}` : undefined;

        return <Button
          aria-pressed={picked}
          key={value}
          onClick={() => toggle(value)}
          size="sm"
          title={picked ? [count, `Press to remove the filter ${tagKey}: ${value}`].filter(Boolean).join("\n") : count}
          variant="outline"
        >{value}{counts.has(value) && <span className="value-row-count">{counts.get(value)!.toLocaleString()}</span>}{picked && <X aria-hidden className="value-row-clear" />}</Button>;
      })}
    </div>
    {moreLabel && <Button aria-label={`More ${tagKey} values`} className="value-row-more" onClick={(event) => onMore(event.currentTarget)} size="sm" variant="ghost">{moreLabel}</Button>}
  </div>;
}

/** ValueRows renders the chosen keys' rows; it renders nothing until the keys are chosen. */
export function ValueRows({ filters, keys, onMore, onNavigate, search }: {
  filters: RecordFilters;
  keys: string[];
  onMore(key: string, anchor: HTMLElement): void;
  onNavigate(next: RecordSearch, focusList?: boolean): void;
  search: RecordSearch;
}) {
  if (keys.length === 0) return null;

  return <div className="value-rows">
    {keys.map((key) => <ValueRow filters={filters} key={key} onMore={(anchor) => onMore(key, anchor)} onNavigate={onNavigate} search={search} tagKey={key} />)}
  </div>;
}

/** SortChoice is one order the Sort menu offers and whether this server can apply it now. */
export type SortChoice = { available: boolean; label: string; sort: RecordListSort };

/**
 * SortMenu chooses the list's order by name, and names the order in use, `current`, which a
 * column header may have set to one the menu does not offer. The column headers sort too; this
 * menu also reaches orders without a visible column, such as newest write first.
 */
export function SortMenu({ choices, current, currentWords = current, onSelect, selected }: { choices: SortChoice[]; current: string; currentWords?: string; onSelect(sort: RecordListSort): void; selected: RecordListSort }) {
  return <DropdownMenu>
    <DropdownMenuTrigger render={<Button aria-label={`Sort: ${currentWords}`} className="filter-select-trigger" title={currentWords} variant="outline" />}>
      <ArrowDownUp aria-hidden />
      <span className="filter-select-label">Sort</span>
      <span className="filter-select-value">{current}</span>
    </DropdownMenuTrigger>
    <DropdownMenuContent align="end" aria-label="Sort" collisionAvoidance={BELOW_TRIGGER}>
      <DropdownMenuRadioGroup aria-label="Sort" value={selected} onValueChange={(value) => onSelect(value as RecordListSort)}>
        {choices.filter((choice) => choice.available).map((choice) => <DropdownMenuRadioItem key={choice.sort} value={choice.sort}>{choice.label}</DropdownMenuRadioItem>)}
      </DropdownMenuRadioGroup>
    </DropdownMenuContent>
  </DropdownMenu>;
}
