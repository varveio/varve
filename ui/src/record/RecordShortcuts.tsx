import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, ChevronDown, X } from "lucide-react";
import { useRef, useState } from "react";
import { updatePath } from "../api/v1/paths";
import { useFirstLine } from "../lib/useFirstLine";
import { Button } from "../components/ui/button";
import { BELOW_TRIGGER, Popover, PopoverContent, PopoverTrigger } from "../components/ui/popover";
import { Skeleton } from "../components/ui/skeleton";
import { withQuery, type RecordSearch } from "../navigation";
import { applyPathWrite } from "../paths/pathMetadataCache";
import { KeyPicker } from "./KeyPicker";
import { keyOrder } from "./keyOrder";
import { fieldValues, tagField, withFieldValues } from "./query";
import type { PathGroupValue, RecordFilters } from "./model";
import { tagGroupReadQuery, tagGroupsQuery, tagKeysQuery } from "./reads";
import { useKeys } from "./useKeys";

/** CANDIDATE_KEYS is how many keys of the key order are weighed for the row, so choosing one costs a bounded number of reads. */
const CANDIDATE_KEYS = 6;

/** TOP_SHARE is the share of the paths one value may hold before its key is no choice for the row. */
const TOP_SHARE = 0.9;

/** ROW_VALUES is how many of a key's values one read asks for; a row shows as many as fit on its line. */
const ROW_VALUES = 20;

/** SKELETON_VALUES is how many placeholder values stand in while the row's values are read. */
const SKELETON_VALUES = 6;

function namedValues(values: PathGroupValue[] | undefined) {
  return (values ?? []).filter((value): value is PathGroupValue & { value: string } => value.value !== null);
}

/**
 * RowKey is the value row's key: the URL's `row`, else `fallback`, the first key of the key order
 * with two or more values here. Either is undefined while it is chosen, and null when no key has a
 * choice here, so the row is not shown.
 */
export type RowKey = { key: string | null | undefined; fallback: string | null | undefined; scope: RecordFilters };

/**
 * useRowKey chooses the value row's key. It weighs the location's whole population, not the
 * filtered one, so the row stays put while values are picked.
 */
export function useRowKey(scopeFilters: RecordFilters, row: string | undefined, featured: string[], enabled: boolean): RowKey {
  const tagKeys = useQuery({ ...tagKeysQuery, enabled });
  const candidates = keyOrder(featured, (tagKeys.data ?? []).map((item) => ({ key: item.key, pathCount: item.path_count }))).slice(0, CANDIDATE_KEYS);
  // The candidates' values are one request.
  const groups = useQuery({ ...tagGroupsQuery(scopeFilters, candidates, "count", ROW_VALUES), enabled: enabled && candidates.length > 0 });
  // One value is not a choice, nor is a key whose top value holds nine paths in ten; the first key
  // with two or more values stands in where none other is a choice.
  const choices = (key: string) => namedValues(groups.data?.[key]?.values).length >= 2;
  const even = (key: string) => {
    const counts = (groups.data?.[key]?.values ?? []).map((value) => value.path_count);
    return Math.max(...counts) < TOP_SHARE * counts.reduce((sum, count) => sum + count, 0);
  };
  const fallback = !enabled || tagKeys.isPending || (candidates.length > 0 && groups.isPending) ? undefined
    : candidates.find((key) => choices(key) && even(key)) ?? candidates.find(choices) ?? null;
  return { key: row ?? fallback, fallback, scope: scopeFilters };
}

/** FeatureKey features `key`, and calls `done` once the server has kept it. */
export type FeatureKey = (key: string, done: () => void) => void;

/**
 * useFeatureKey makes a key the storage's first featured key (`ui.featured-tags` on its root),
 * the others after it in their order.
 */
export function useFeatureKey(storageID: string, featured: string[]) {
  const queryClient = useQueryClient();
  const write = useMutation({
    mutationFn: (key: string) => updatePath(storageID, "", { attributes: { "ui.featured-tags": JSON.stringify([key, ...featured.filter((item) => item !== key)]) } }),
    onSuccess: (result) => void applyPathWrite(queryClient, storageID, result),
  });
  return ((key, done) => write.mutate(key, { onSuccess: done })) satisfies FeatureKey;
}

/**
 * RowKeyPicker is the value row's label, `my-core.pipeline ▾`: it lists the tag keys in the key
 * order to show another key's values, and on a storage's pages can feature the shown key.
 */
function RowKeyPicker({ fallback, feature, filters, onNavigate, search, tagKey }: {
  fallback: string | null | undefined;
  feature?: FeatureKey;
  filters: RecordFilters;
  onNavigate(next: RecordSearch): void;
  search: RecordSearch;
  tagKey: string;
}) {
  const [open, setOpen] = useState(false);
  const keys = useKeys(filters);

  return <Popover open={open} onOpenChange={setOpen}>
    <PopoverTrigger render={<Button aria-label={`Row of ${tagKey} values; choose another key`} className="value-row-key" size="sm" title={tagKey} variant="ghost" />}>
      <span>{tagKey}</span><ChevronDown aria-hidden />
    </PopoverTrigger>
    <PopoverContent align="start" aria-label="Row key" className="filter-picker" collisionAvoidance={BELOW_TRIGGER}>
      <KeyPicker
        keys={{ ...keys, attributes: [] }}
        listLabel="Row keys"
        onEscape={() => setOpen(false)}
        onSelect={(option) => {
          setOpen(false);
          onNavigate({ ...search, row: option.key === fallback ? undefined : option.key });
        }}
        placeholder="Show the values of…"
        // A count is the whole record's (`listTagKeys`), so a list of one place shows none.
        trailing={(option) => option.key === tagKey ? <Check size={16} /> : filters.storageIDs || filters.machineID || filters.pathPrefix ? null : keys.tags.find((entry) => entry.key === option.key)?.pathCount.toLocaleString()}
      />
      {feature && <div className="columns-foot">
        <Button onClick={() => {
          setOpen(false);
          // The row follows the featured keys once the record holds this one; a refused press leaves the row as it is.
          feature(tagKey, () => onNavigate({ ...search, row: undefined }));
        }} size="sm" variant="ghost">Feature this key</Button>
      </div>}
    </PopoverContent>
  </Popover>;
}

/**
 * ValueRow is one tag key's values on one line, most common first, each a toggle filter with
 * its count of registered paths here. Its label names the key and lists the others. A chosen
 * value leads the row so it never falls past the line's end, and carries a visible × that says
 * pressing it again clears it; the values that do not fit are behind More, which opens the key's
 * full list. Its line is held from the first paint, with placeholders until the key and its
 * values are read.
 * Sizes stay in that list, where they are qualified: nested registered paths overlap, so a
 * row of sizes would read as a breakdown it is not.
 */
export function ValueRow({ feature, filters, onMore, onNavigate, rowKey, search }: {
  /** Features the row's key on the storage's root; absent where it cannot be, or already leads. */
  feature?: FeatureKey;
  filters: RecordFilters;
  onMore(key: string, anchor: HTMLElement): void;
  onNavigate(next: RecordSearch, focusList?: boolean): void;
  rowKey: RowKey;
  search: RecordSearch;
}) {
  const tagKey = rowKey.key ?? "";
  const matched = useQuery({ ...tagGroupReadQuery(filters, tagKey, "count", ROW_VALUES), enabled: Boolean(tagKey) });
  // Under a refused query or one that matches nothing, the row shows the values here, dimmed and uncounted.
  const unmatched = matched.isError || (matched.isSuccess && namedValues(matched.data.values).length === 0);
  const population = useQuery({ ...tagGroupReadQuery(rowKey.scope, tagKey, "count", ROW_VALUES), enabled: Boolean(tagKey) && unmatched });
  const facet = unmatched ? population : matched;
  const query = search.q ?? "";
  const chosen = tagKey ? fieldValues(query, tagField(tagKey)) : [];
  const values = namedValues(facet.data?.values);
  const counts = new Map(unmatched ? [] : values.map((value) => [value.value, value.path_count]));
  const ordered = [...chosen, ...values.map((value) => value.value).filter((value) => !chosen.includes(value))];
  const totalValues = facet.data?.total_values;
  const lineRef = useRef<HTMLDivElement>(null);
  // Count the values that fit on the first line; the rest are reached through More.
  const visible = useFirstLine(lineRef, ordered.length, ordered.join("\u0000"));

  const toggle = (value: string) => {
    const next = chosen.includes(value) ? chosen.filter((item) => item !== value) : [...chosen, value];
    onNavigate(withQuery(search, withFieldValues(query, tagField(tagKey), next)), true);
  };
  // Every value is known only when one read returned them all; otherwise More has no count.
  const complete = typeof totalValues === "number" && values.length === totalValues - (facet.data?.values.some((value) => value.value === null) ? 1 : 0);
  const hidden = ordered.length - visible;
  const pending = !tagKey || facet.isPending;
  const moreLabel = pending ? undefined : complete ? hidden > 0 ? `+${hidden} more` : undefined : "More";

  return <div aria-busy={pending || undefined} aria-label={tagKey ? `Filter by ${tagKey}` : "Filter by a tag"} className="value-row" data-testid="value-row" role="group">
    {tagKey
      ? <RowKeyPicker fallback={rowKey.fallback} feature={feature} filters={filters} onNavigate={onNavigate} search={search} tagKey={tagKey} />
      : <Skeleton className="value-row-key-skeleton" />}
    <div className="value-row-values" data-stale={unmatched || undefined} ref={lineRef}>
      {pending && ordered.length === 0 && Array.from({ length: SKELETON_VALUES }, (_, index) => <Skeleton className="value-row-skeleton" key={index} />)}
      {ordered.map((value) => {
        const picked = chosen.includes(value);
        const count = counts.has(value) ? `${counts.get(value)!.toLocaleString()} registered ${counts.get(value) === 1 ? "path" : "paths"} tagged ${tagKey}=${value}` : undefined;

        return <Button
          aria-label={counts.has(value) ? `${value}, ${counts.get(value)!.toLocaleString()}` : undefined}
          aria-pressed={picked}
          key={value}
          onClick={() => toggle(value)}
          size="sm"
          title={picked ? [count, `Press to remove the filter ${tagKey}: ${value}`].filter(Boolean).join("\n") : count}
          variant="outline"
        >{value}{counts.has(value) && <span className="value-row-count">{counts.get(value)!.toLocaleString()}</span>}{picked && <X aria-hidden className="value-row-clear" />}</Button>;
      })}
    </div>
    {moreLabel && <Button aria-label={`More ${tagKey} values`} className="value-row-more" onClick={(event) => onMore(tagKey, event.currentTarget)} size="sm" variant="ghost">{moreLabel}</Button>}
  </div>;
}
