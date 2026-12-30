import { Toggle } from "@base-ui/react/toggle";
import { ToggleGroup } from "@base-ui/react/toggle-group";
import { ArrowLeft, Check } from "lucide-react";
import { vocabulary } from "../api/vocabulary.gen";
import { Combobox } from "@base-ui/react/combobox";
import { Button } from "../components/ui/button";
import { focusOnMount } from "../lib/utils";
import { LabeledInput } from "../components/ui/field";
import { BELOW_TRIGGER, Popover, PopoverContent } from "../components/ui/popover";
import { useQuery } from "@tanstack/react-query";
import { type ReactNode, useEffect, useId, useState } from "react";
import { storageListQuery, storageSizeBasis } from "../api/v1/storage";
import { descending, sizeLabel } from "../overview/cost";
import { idSizeBasis } from "../paths/metrics";
import { withQuery, type RecordSearch } from "../navigation";
import { modifiedPresetChoices, refreshChoices, refreshedPresetChoices, registeredPresetChoices, sizePresetChoices, type PathGroupValue, type RecordFilters, type SizeRange, type WindowChoice } from "./model";
import { KeyPicker, type KeyOption } from "./KeyPicker";
import { recordKeys, tagGroupReadQuery } from "./reads";
import { withoutFigures } from "./group";
import { attributeKeysQuery, useKeys } from "./useKeys";
import { queryPaths } from "../api/v1/query";
import { formatAttribute, formatAttributeBound, parseAttributeBound, type BoundInput } from "../attributes/format";
import { numberText } from "./fields";
import { utcTime } from "../paths/RelativeTime";
import { pathFilter } from "./model";
import { fieldTerms, fieldValues, hasMissing, literal, plainTerm, presenceTerm, quoteValue, sizeBytes, sizeProblem, sizeText, tagField, termValues, tokenizeQuery, withFieldValues, withMissing, withoutField, withTerm, withTerms, type TermToken } from "./query";

/** FilterStep is the picker's page: the key list, one tag key's values, or one path filter. */
export type FilterStep = { kind: "keys" } | { kind: "tag"; key: string; direct?: boolean } | { kind: "attribute"; key: string } | { kind: PathFilterKind };

type PathFilterKind = "registered" | "refreshed" | "modified" | "refresh" | "size";

// In the Sort menu's order of the same fields; Refresh state follows Refreshed.
const pathFilterKinds: PathFilterKind[] = ["size", "modified", "registered", "refreshed", "refresh"];

const keyOptionLabels = { registered: "Registered", refreshed: "Refreshed", modified: "Modified", refresh: "Refresh state", size: "Size" } as const satisfies Record<PathFilterKind, string>;

type ValueOption = { count?: number; disabledReason?: string; label: string; size?: string; value: string | null };

type FacetSort = "count" | "size";

/** VALUE_LIMIT is how many of a key's values the picker asks for. */
const VALUE_LIMIT = 1000;

/** facetSize labels the group's size with the group's own coverage. */
function facetSize(value: PathGroupValue, onDisk: boolean) {
  if (onDisk) return sizeLabel(value.allocated_bytes ?? null, value.truncated_count > 0);

  return value.path_count > withoutFigures(value) ? sizeLabel(value.size_bytes, value.truncated_count > 0) : undefined;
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
  search: RecordSearch;
  step: FilterStep | null;
};

function countLabel(count: number | undefined, size?: string) {
  if (count === undefined) return "";
  return `, ${count.toLocaleString()} registered ${count === 1 ? "path" : "paths"}${size ? `, ${size}` : ""}`;
}

function KeyStep({ filters, onEscape, onSelect, search }: { filters: RecordFilters; onEscape(): void; onSelect(step: FilterStep): void; search: RecordSearch }) {
  const keys = useKeys(filters);
  const terms = tokenizeQuery(search.q ?? "").tokens.filter((token) => token.kind === "term");
  const count = (field: string) => fieldTerms(terms, field).length;
  const selected = (option: KeyOption) => option.kind === "field" ? count(option.key)
    : option.kind === "attribute" ? count(`@${option.key}`)
    : count(tagField(option.key)) + count(`direct:${tagField(option.key)}`);
  // The keys the query names are offered even when the keys read do not hold them.
  const named = terms.flatMap((token): Array<{ kind: "tag" | "attribute"; key: string }> => token.on === "builtin" ? [] : [{ kind: token.on, key: token.key }]);

  // Path filters lead: their list is short and fixed, while tag keys can run long.
  return <KeyPicker
    fields={[{ label: "Fields", items: pathFilterKinds.map((kind) => ({ kind: "field", key: kind, label: keyOptionLabels[kind] })) }]}
    include={named}
    keys={keys}
    listLabel="Filter keys"
    onEscape={onEscape}
    onSelect={(option) => onSelect(option.kind === "field" ? { kind: option.key as PathFilterKind } : { kind: option.kind, key: option.key })}
    placeholder="Filter by…"
    trailing={(option) => selected(option) > 0 ? `${selected(option)} selected` : null}
  />;
}

function ValueList({ header, label, loading, note, onChange, onEscape, options, selected }: {
  header?: ReactNode; label: string; loading?: boolean; note?: string; onChange(values: ValueOption[]): void; onEscape(): void; options: ValueOption[]; selected: ValueOption[];
}) {
  return <>{header}<Combobox.Root<ValueOption, true> autoHighlight inline open multiple items={options} value={selected} isItemEqualToValue={(left, right) => left.value === right.value} itemToStringLabel={(option) => option.label} onValueChange={onChange}>
    <Combobox.Input aria-label={`Filter ${label} values`} placeholder={`Filter ${label} values`} className="filter-search" ref={focusOnMount} onKeyDown={(event) => { if (event.key === "Escape") onEscape(); }} />
    <Combobox.Empty className="filter-note">{loading ? "Loading values…" : "No matching values"}</Combobox.Empty>
    <Combobox.List aria-label={`${label} values`} className="filter-options">{(option: ValueOption) => {
      const checked = selected.some((item) => item.value === option.value);
      return <Combobox.Item key={JSON.stringify(option.value)} value={option} disabled={Boolean(option.disabledReason)} className="filter-option" aria-label={`${checked ? "Remove filter" : "Filter to"} ${label}: ${option.label}${countLabel(option.count, option.size)}${option.disabledReason ? `; unavailable: ${option.disabledReason}` : ""}`}>
        <span className="min-w-0 flex-1">{option.label}{option.disabledReason && <span className="block meta">{option.disabledReason}</span>}</span>{option.size && <span className="filter-trailing whitespace-nowrap">{option.size}</span>}{option.count !== undefined && <span className="filter-trailing">{option.count.toLocaleString()}</span>}<span className="filter-check" aria-hidden>{checked && <Check size={16} />}</span>
      </Combobox.Item>;
    }}</Combobox.List>
  </Combobox.Root>{note && <p className="filter-note" role={note === "Values could not be loaded." ? "alert" : undefined}>{note}</p>}</>;
}

function TagValueStep({ direct, filters, onEscape, onNavigate, onSourceChange, search, tagKey }: {
  direct: boolean;
  filters: RecordFilters;
  onEscape(): void;
  onNavigate(next: RecordSearch): void;
  onSourceChange(direct: boolean): void;
  search: RecordSearch;
  tagKey: string;
}) {
  const [sort, setSort] = useState<FacetSort>("count");
  const query = search.q ?? "";
  const field = tagField(tagKey);
  const directField = `direct:${field}`;
  // Effective facets already omit their own effective key. Suggestions for direct
  // values also omit the edited direct key so another value can be selected.
  const facetFilters = direct && filters.query ? { ...filters, query: withoutField(filters.query, directField) } : filters;
  const facet = useQuery(tagGroupReadQuery(facetFilters, tagKey, direct ? "count" : sort, VALUE_LIMIT));
  const values = facet.data?.values ?? [];
  const storageIDs = facet.data?.storages?.map((storage) => storage.storage_id);
  const contributingIDs = storageIDs?.length ? storageIDs : filters.storageIDs;
  const storage = useQuery(storageListQuery);
  const basisOf = (id: string) => { const item = storage.data?.find((candidate) => candidate.id === id); return item ? storageSizeBasis(item) : idSizeBasis(id); };
  const onDisk = contributingIDs?.length ? contributingIDs.every((id) => basisOf(id) === "allocated") : Boolean(filters.machineID);
  const totalValues = facet.data?.total_values;
  const selectedValues = fieldValues(query, direct ? directField : field);
  const options: ValueOption[] = [
    ...selectedValues
      .filter((value) => !values.some((facetValue) => facetValue.value === value))
      .map((value) => ({ label: value, value })),
    // "No key tag" is a different kind of answer from a value, so it closes the list.
    ...[...values].filter((facetValue) => !direct || facetValue.value !== null).sort((left, right) => Number(left.value === null) - Number(right.value === null)
      || (!direct && onDisk && sort === "size" ? descending(left.allocated_bytes ?? undefined, right.allocated_bytes ?? undefined) : 0)).map((facetValue) => ({
      count: direct ? undefined : facetValue.path_count,
      label: facetValue.value ?? `no ${tagKey} tag`,
      size: direct ? undefined : facetSize(facetValue, onDisk),
      value: facetValue.value,
    })),
  ];
  const wasMissing = hasMissing(query, field);
  const selected = options.filter((option) => option.value === null ? !direct && wasMissing : selectedValues.includes(option.value));
  const note = facet.isError
    ? "Values could not be loaded."
    : totalValues !== undefined && totalValues > values.length
      ? direct
        ? `Showing ${values.length.toLocaleString()} suggested values of ${totalValues.toLocaleString()}.`
        : `Showing the ${values.length.toLocaleString()} ${sort === "size" ? "largest" : "most common"} of ${totalValues.toLocaleString()} values.`
      : undefined;

  // "No key tag" (`-KEY:*`) and a value of that key cannot both hold, so choosing one clears the other.
  function apply(next: ValueOption[]) {
    if (direct) {
      const directValues = next.flatMap((option) => option.value === null ? [] : [option.value]);
      const written = withFieldValues(query, directField, directValues);
      onNavigate(withQuery(search, wasMissing && directValues.length ? withMissing(written, field, false) : written));
      return;
    }

    const pickedMissing = next.some((option) => option.value === null);
    const pickedValues = next.flatMap((option) => option.value === null ? [] : [option.value]);
    const missingNow = pickedMissing && (!wasMissing || pickedValues.length === 0);
    onNavigate(withQuery(search, withMissing(withFieldValues(query, field, missingNow ? [] : pickedValues), field, missingNow)));
  }

  const header = <>
    <ToggleGroup className="filter-sort tag-source" aria-label={`Tag source for ${tagKey}`} value={[direct ? "direct" : "inherited"]} onValueChange={(value) => { if (value[0]) onSourceChange(value[0] === "direct"); }}>
      <Toggle render={<Button size="sm" variant="ghost" />} value="inherited">Including inherited</Toggle>
      <Toggle render={<Button size="sm" variant="ghost" />} value="direct">Only where it is set directly</Toggle>
    </ToggleGroup>
    {!direct && <div className="filter-sort"><span className="meta">Order by</span><ToggleGroup aria-label={`Order ${tagKey} values`} value={[sort]} onValueChange={(value) => { if (value[0]) setSort(value[0] as typeof sort); }}><Toggle render={<Button size="sm" variant="ghost" />} value="count">Paths</Toggle><Toggle render={<Button size="sm" variant="ghost" />} value="size">Size</Toggle></ToggleGroup></div>}
    {direct && <p className="filter-note">Matches only tags set on the path itself. Suggestions include inherited values.</p>}
    {/* The one place on the record page that adds sizes, so the one place that says how. */}
    {!direct && options.some((option) => option.size) && <p className="filter-note">{sizeNote(facet.data?.basis)}</p>}
  </>;

  return <ValueList header={header} label={direct ? `${tagKey} (direct)` : tagKey} loading={facet.isPending} note={note} onChange={apply} onEscape={onEscape} options={options} selected={selected} />;
}

/** SAMPLE_PATHS is how many paths carrying a text attribute are read for its suggested values. */
const SAMPLE_PATHS = 200;

/** boundText is the value of a comparison's match, `>=VALUE` or `<VALUE`, read to the letter. */
function boundText(token: TermToken | undefined, operator: ">=" | "<") {
  const rest = token?.match.slice(operator.length);
  return rest === undefined ? undefined : termValues(rest)?.[0] ?? rest;
}

/**
 * AttributeStep filters by one attribute set on the path itself, writing `@KEY` terms: whether it
 * is there (`@KEY:*`, `-@KEY:*`), a range of its numbers or of ISO dates as text (`@KEY:>=LOW
 * @KEY:<HIGH`), and its text values (`@KEY:a,b`). The server cannot group by an attribute, so
 * suggested values come from the first paths that carry it, and their counts are shown only when
 * those are all of them.
 */
function AttributeStep({ attributeKey, filters, onEscape, onNavigate, search }: { attributeKey: string; filters: RecordFilters; onEscape(): void; onNavigate(next: RecordSearch): void; search: RecordSearch }) {
  const name = useId();
  const entry = useQuery(attributeKeysQuery(filters)).data?.find((item) => item.key === attributeKey);
  const query = search.q ?? "";
  const field = `@${attributeKey}`;
  const terms = fieldTerms(tokenizeQuery(query).tokens, field);
  const has = terms.filter((token) => presenceTerm(token, false));
  const not = terms.filter((token) => presenceTerm(token, true));
  const lows = terms.filter((token) => !token.negated && token.match.startsWith(">="));
  const highs = terms.filter((token) => !token.negated && /^<[^=]/.test(token.match));
  const range = { gte: boundText(lows[0], ">="), lt: boundText(highs[0], "<") };
  const presence = not.length ? "not" : has.length ? "has" : "any";
  const numbers = !entry || (entry.numbers ?? 0) > 0;
  const texts = !entry || (entry.strings ?? 0) > 0 || (entry.arrays ?? 0) > 0 || entry.pathCount > (entry.numbers ?? 0);
  // A key whose paths hold only numbers takes only numbers; another may be bounded by text, as ISO dates are.
  const numbersOnly = Boolean(entry && (entry.strings ?? 0) === 0 && (entry.arrays ?? 0) === 0 && (entry.numbers ?? 0) > 0);
  const shown = (text: string | undefined) => text === undefined ? "" : formatAttributeBound(attributeKey, numberText(text) ?? text);
  const [atLeast, setAtLeast] = useState(shown(range.gte));
  const [under, setUnder] = useState(shown(range.lt));
  // The fields follow the URL: a range cleared or changed elsewhere, such as by Has no, is not applied again.
  useEffect(() => {
    setAtLeast(shown(range.gte));
    setUnder(shown(range.lt));
  }, [range.gte, range.lt]);
  const read = (text: string): BoundInput | undefined => text.trim() ? parseAttributeBound(attributeKey, text, numbersOnly) : undefined;
  const [low, high] = [read(atLeast), read(under)];
  const problem = (bound: BoundInput | undefined) => bound && "problem" in bound ? bound.problem : undefined;
  const value = (bound: BoundInput | undefined) => bound && "value" in bound ? bound.value : undefined;
  const outOfOrder = typeof value(low) === typeof value(high) && value(low) !== undefined && value(low)! >= value(high)!;

  // The values are sampled from the paths the other conditions keep, whatever values of this key are chosen.
  const sampleFilter = texts ? pathFilter({ ...filters, query: withTerm(withFieldValues(query, field, []), `${field}:*`) }) : null;
  const sample = useQuery({
    queryKey: [...recordKeys.all, "attribute-values", sampleFilter, attributeKey],
    queryFn: ({ signal }) => queryPaths({ filter: sampleFilter!, item_attributes: [attributeKey], limit: SAMPLE_PATHS }, signal),
    enabled: Boolean(sampleFilter),
  });
  const counts = new Map<string, number>();
  for (const item of sample.data?.items ?? []) {
    const value = item.attributes[attributeKey];
    if (Array.isArray(value)) {
      for (const member of new Set(value)) {
        if (typeof member === "string") counts.set(member, (counts.get(member) ?? 0) + 1);
      }
    } else if (typeof value === "string" || typeof value === "boolean") {
      counts.set(String(value), (counts.get(String(value)) ?? 0) + 1);
    }
  }
  const complete = sample.data !== undefined && sample.data.next_cursor === null;
  const chosen = fieldValues(query, field);
  const options: ValueOption[] = [...new Set([...chosen, ...[...counts].sort((left, right) => right[1] - left[1]).map(([value]) => value)])]
    .map((value) => ({ label: value, value, count: complete ? counts.get(value) ?? 0 : undefined }));

  // Has no excludes having the key, and so its values and range, which need a value.
  function setPresence(next: "any" | "has" | "not") {
    const replaced = [...has, ...not, ...(next === "not" ? [...terms.filter(plainTerm), ...lows, ...highs] : [])];
    onNavigate(withQuery(search, withTerms(query, replaced, next === "any" ? [] : [next === "has" ? `${field}:*` : `-${field}:*`])));
  }

  // A value or a bound needs the key, so it clears Has no.
  function applyRange() {
    if (problem(low) || problem(high) || outOfOrder) return;
    const text = (bound: BoundInput | undefined) => value(bound) === undefined ? undefined : String(value(bound));
    const [gte, lt] = [text(low), text(high)];
    if (gte === range.gte && lt === range.lt) return;
    const bounds = [gte !== undefined && `${field}:>=${quoteValue(gte)}`, lt !== undefined && `${field}:<${quoteValue(lt)}`].filter((term): term is string => Boolean(term));
    onNavigate(withQuery(search, withMissing(withTerms(query, [...lows, ...highs], bounds), field, false)));
  }

  const bound = (label: string, text: string, setText: (next: string) => void, parsed: BoundInput | undefined, example: number | null | undefined) => <LabeledInput label={label}
    error={problem(parsed) ?? (label === "Under" && outOfOrder ? "Must be above At least" : undefined)}
    onBlur={applyRange} onChange={(event) => setText(event.target.value)} onKeyDown={(event) => { if (event.key === "Enter") applyRange(); }}
    placeholder={example === null || example === undefined ? "" : formatAttributeBound(attributeKey, example)} value={text} />;

  return <div className="filter-options">
    <div role="radiogroup" aria-label={`Whether paths carry ${attributeKey}`}>
      <ChoiceRadio name={name} checked={presence === "any"} label="Any" onClick={() => setPresence("any")} />
      <ChoiceRadio name={name} checked={presence === "has"} label={`Has ${attributeKey}`} onClick={() => setPresence("has")} />
      <ChoiceRadio name={name} checked={presence === "not"} label={`Has no ${attributeKey}`} onClick={() => setPresence("not")} />
    </div>
    {presence !== "not" && numbers && <>
      <div className="filter-range">{bound("At least", atLeast, setAtLeast, low, entry?.min)}{bound("Under", under, setUnder, high, entry?.max)}</div>
      {entry?.min != null && <p className="filter-note">{`Here ${(entry.numbers ?? 0).toLocaleString()} paths hold a number, from ${formatAttribute(attributeKey, entry.min).text} to ${formatAttribute(attributeKey, entry.max).text}.`}</p>}
    </>}
    {presence !== "not" && texts && <ValueList label={attributeKey} loading={sample.isPending} onEscape={onEscape} options={options} selected={options.filter((option) => chosen.includes(option.value!))}
      note={sample.isError ? "Values could not be loaded." : !complete && options.length ? `Values on the first ${SAMPLE_PATHS} paths that carry it.` : undefined}
      onChange={(next) => onNavigate(withQuery(search, withMissing(withFieldValues(query, field, next.map((option) => option.value!)), field, false)))} />}
  </div>;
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

/** ChoiceRadio is one choice of a picker's radio list; the choice checked as it opens takes focus. */
export function ChoiceRadio({ checked, label, name, onClick }: { checked: boolean; label: string; name: string; onClick(): void }) {
  // The choice checked as the step opens takes focus, once.
  const [initial] = useState(checked);
  return <label className="filter-option window-choice"><input type="radio" name={name} checked={checked} ref={initial ? focusOnMount : undefined} onChange={onClick} /><span>{label}</span></label>;
}

/** LeadingChoice is an extra choice before the presets, such as Since last visit. */
type LeadingChoice = { checked: boolean; label: string; onSelect(): void };

const DAY = /^\d{4}-\d{2}-\d{2}$/;

/**
 * TimeWindowStep chooses one window of a time field, written as its terms in the query: Any time,
 * an optional leading choice, relative presets (`modified:<now-90d`), or a custom range of
 * inclusive days (`modified:>=2026-01-01 modified:<=2026-01-31`), which the server reads as UTC
 * days. Choosing replaces the field's positive terms; terms it cannot show stay unchecked here.
 */
function TimeWindowStep({ choices, field, label, leading, onQuery, query }: {
  choices: WindowChoice[];
  field: "registered" | "refreshed" | "modified";
  label: string;
  leading?: LeadingChoice;
  onQuery(text: string): void;
  query: string;
}) {
  const groupName = useId();
  const terms = fieldTerms(tokenizeQuery(query).tokens, field, (token) => !token.negated);
  const matches = terms.map((token) => token.match);
  const preset = matches.length === 1 ? choices.find((choice) => choice.match === matches[0]) : undefined;
  const dayFrom = matches.find((match) => match.startsWith(">=") && DAY.test(match.slice(2)))?.slice(2);
  const dayTo = matches.find((match) => match.startsWith("<=") && DAY.test(match.slice(2)))?.slice(2);
  const range = (dayFrom || dayTo) && matches.length === Number(Boolean(dayFrom)) + Number(Boolean(dayTo)) ? { from: dayFrom, to: dayTo } : undefined;
  const [customOpen, setCustomOpen] = useState(Boolean(range));
  const [from, setFrom] = useState(range?.from ?? "");
  const [to, setTo] = useState(range?.to ?? "");
  const outOfOrder = Boolean(from && to && from > to);
  const custom = customOpen || Boolean(range);

  const write = (nextMatches: string[]) => onQuery(withTerms(query, terms, nextMatches.map((match) => `${field}:${match}`)));

  function choose(next: string | undefined) {
    setCustomOpen(false);
    setFrom("");
    setTo("");
    write(next ? [next] : []);
  }

  // Custom starts with no bounds, so an active choice is cleared rather than left applied unseen.
  function openCustom() {
    setCustomOpen(true);
    if (leading?.checked || preset) write([]);
  }

  function applyRange(nextFrom: string, nextTo: string) {
    setFrom(nextFrom);
    setTo(nextTo);
    if (nextFrom && nextTo && nextFrom > nextTo) return;
    write([...(nextFrom ? [`>=${nextFrom}`] : []), ...(nextTo ? [`<=${nextTo}`] : [])]);
  }

  return <div aria-label={label} role="radiogroup" className="filter-options">
    <ChoiceRadio name={groupName} checked={!leading?.checked && !terms.length && !custom} label="Any time" onClick={() => choose(undefined)} />
    {leading && <ChoiceRadio name={groupName} checked={leading.checked && !custom} label={leading.label} onClick={() => {
      setCustomOpen(false);
      leading.onSelect();
    }} />}
    {choices.map((choice) => <ChoiceRadio name={groupName}
      checked={preset === choice && !custom}
      key={choice.match}
      label={choice.label}
      onClick={() => choose(choice.match)}
    />)}
    <ChoiceRadio name={groupName} checked={custom} label="Custom range…" onClick={openCustom} />
    {custom && <div className="filter-range">
      <LabeledInput label="From" type="date" value={from} max={to || undefined} onChange={(event) => applyRange(event.target.value, to)} />
      <LabeledInput label="To" type="date" value={to} min={from || undefined} error={outOfOrder ? "Ends before From" : undefined} onChange={(event) => applyRange(from, event.target.value)} />
    </div>}
  </div>;
}

/** RegisteredStep offers Since last visit, `registered:>=INSTANT`, before the relative windows. */
function RegisteredStep({ onNavigate, previousVisitAt, search }: { onNavigate(next: RecordSearch): void; previousVisitAt?: string; search: RecordSearch }) {
  const query = search.q ?? "";
  const terms = fieldTerms(tokenizeQuery(query).tokens, "registered", (token) => !token.negated);
  const since = terms.length === 1 && /^>=\d{4}-\d\d-\d\dT/.test(terms[0].match) ? terms[0].match.slice(2) : undefined;
  const sinceLabel = !since || since === previousVisitAt
    ? "Since last visit"
    : `Since ${utcTime(since) ?? since}`;
  const cutoff = since ?? previousVisitAt;

  return <TimeWindowStep
    choices={registeredPresetChoices}
    field="registered"
    label="Registered"
    leading={cutoff ? { checked: Boolean(since), label: sinceLabel, onSelect: () => onNavigate(withQuery(search, withTerms(query, terms, [`registered:>=${cutoff}`]))) } : undefined}
    onQuery={(text) => onNavigate(withQuery(search, text))}
    query={query}
  />;
}

/** SizeStep chooses one observed-size bound, `size:>=10GiB size:<1TiB`; custom bounds are read and written as the query's sizes. */
function SizeStep({ onNavigate, search }: { onNavigate(next: RecordSearch): void; search: RecordSearch }) {
  const groupName = useId();
  const query = search.q ?? "";
  const terms = fieldTerms(tokenizeQuery(query).tokens, "size", (token) => !token.negated);
  const bytes = (token: TermToken | undefined, operator: string) => token ? sizeBytes(literal(token.match.slice(operator.length))) : undefined;
  const lows = terms.filter((token) => /^>=/.test(token.match));
  const highs = terms.filter((token) => /^<[^=]/.test(token.match));
  // Bounds the step cannot show, as `size:>1G`, leave it on Custom with its fields empty.
  const range: SizeRange | undefined = terms.length && terms.length === lows.slice(0, 1).length + highs.slice(0, 1).length ? { gte: bytes(lows[0], ">="), lt: bytes(highs[0], "<") } : undefined;
  const preset = sizePresetChoices.find((choice) => range && choice.range.gte === range.gte && choice.range.lt === range.lt);
  const [customOpen, setCustomOpen] = useState(Boolean(terms.length && !preset));
  const [atLeast, setAtLeast] = useState(range?.gte === undefined ? "" : sizeText(range.gte));
  const [under, setUnder] = useState(range?.lt === undefined ? "" : sizeText(range.lt));
  const custom = customOpen || Boolean(terms.length && !preset);
  const gte = atLeast.trim() ? sizeBytes(atLeast.trim()) : undefined;
  const lt = under.trim() ? sizeBytes(under.trim()) : undefined;
  const invalidAtLeast = atLeast.trim() ? sizeProblem(atLeast.trim()) : undefined;
  const invalidUnder = under.trim() ? sizeProblem(under.trim()) : undefined;
  const outOfOrder = gte !== undefined && lt !== undefined && gte >= lt;

  const write = (next: SizeRange | undefined) => onNavigate(withQuery(search, withTerms(query, terms, [
    ...(next?.gte !== undefined ? [`size:>=${sizeText(next.gte)}`] : []),
    ...(next?.lt !== undefined ? [`size:<${sizeText(next.lt)}`] : []),
  ])));

  function choose(next: SizeRange | undefined) {
    setCustomOpen(false);
    setAtLeast("");
    setUnder("");
    write(next);
  }

  function openCustom() {
    setCustomOpen(true);
    if (preset) write(undefined);
  }

  // Typed sizes apply when the field is left or Enter is pressed, never mid-word.
  function applyCustom() {
    if (invalidAtLeast || invalidUnder || outOfOrder) return;
    if (gte === range?.gte && lt === range?.lt) return;
    write({ gte, lt });
  }

  const sizeField = (fieldLabel: string, value: string, setValue: (next: string) => void, invalid: string | undefined, placeholder: string) => <LabeledInput label={fieldLabel} error={invalid ?? (fieldLabel === "Under" && outOfOrder ? "Must be above At least" : undefined)} onBlur={applyCustom} onChange={(event) => setValue(event.target.value)} onKeyDown={(event) => { if (event.key === "Enter") applyCustom(); }} placeholder={placeholder} value={value} />;

  return <div aria-label="Size" role="radiogroup" className="filter-options">
    <ChoiceRadio name={groupName} checked={!terms.length && !custom} label="Any size" onClick={() => choose(undefined)} />
    {sizePresetChoices.map((choice) => <ChoiceRadio name={groupName}
      checked={preset === choice && !custom}
      key={choice.label}
      label={choice.label}
      onClick={() => choose(choice.range)}
    />)}
    <ChoiceRadio name={groupName} checked={custom} label="Custom range…" onClick={openCustom} />
    {custom && <>
      <div className="filter-range">
        {sizeField("At least", atLeast, setAtLeast, invalidAtLeast, "e.g. 10GiB")}
        {sizeField("Under", under, setUnder, invalidUnder, "e.g. 1TiB")}
      </div>
      <p className="filter-note">K, M, G… and KiB… are powers of 1024; KB, MB… of 1000. Either letter case.</p>
    </>}
  </div>;
}

/** RefreshStep chooses refresh states, one `refresh:never,absent` term, its words in the query's order. */
function RefreshStep({ onEscape, onNavigate, search }: { onEscape(): void; onNavigate(next: RecordSearch): void; search: RecordSearch }) {
  const query = search.q ?? "";
  const chosen = fieldValues(query, "refresh");

  return <ValueList
    label="refresh state"
    onChange={(next) => onNavigate(withQuery(search, withFieldValues(query, "refresh", refreshChoices.flatMap((choice) => next.some((option) => option.value === choice.value) ? [choice.value] : []))))}
    onEscape={onEscape}
    options={refreshChoices}
    selected={refreshChoices.filter((choice) => chosen.includes(choice.value))}
  />;
}

/**
 * withTagSource moves one key's values between its term, `KEY:a`, which matches effective values,
 * and `direct:KEY:a`, which matches values set on the path itself. For one key a direct value is also
 * its path's effective value, so a second condition on the same key can only repeat or empty the first.
 */
function withTagSource(query: string, key: string, direct: boolean) {
  const [field, directField] = [tagField(key), `direct:${tagField(key)}`];
  const moved = [...new Set([...fieldValues(query, field), ...fieldValues(query, directField)])];
  if (!moved.length) return query;

  return withFieldValues(withFieldValues(query, field, direct ? [] : moved), directField, direct ? moved : []);
}

/**
 * FilterPicker chooses a filter key, then its values, in one popover. Every
 * selection is applied to the URL immediately; the popover stays open so
 * several values can be chosen.
 */
export function FilterPicker({ anchorEl, filters, onClose, onClosed, onNavigate, onStepChange, previousVisitAt, search, step }: FilterPickerProps) {
  const title = step?.kind === "tag" || step?.kind === "attribute" ? step.key : step && step.kind !== "keys" ? keyOptionLabels[step.kind] : undefined;

  return <Popover open={Boolean(anchorEl) && step !== null} onOpenChange={(open) => { if (!open) onClose(); }} onOpenChangeComplete={(open) => { if (!open) onClosed(); }}>
    <PopoverContent anchor={anchorEl} align="start" className="filter-picker" collisionAvoidance={BELOW_TRIGGER} aria-label="Filter registered paths" finalFocus={() => anchorEl}>
    {title && <div className="filter-title"><Button variant="ghost" size="icon-sm" aria-label="Back to filters" onClick={() => onStepChange({ kind: "keys" })}><ArrowLeft /></Button><h2>{title}</h2></div>}

    {step?.kind === "keys" && <KeyStep filters={filters} onEscape={onClose} onSelect={onStepChange} search={search} />}
    {step?.kind === "tag" && <TagValueStep
      direct={step.direct ?? (fieldValues(search.q ?? "", `direct:${tagField(step.key)}`).length > 0 && !fieldValues(search.q ?? "", tagField(step.key)).length)}
      filters={filters}
      key={step.key}
      onEscape={onClose}
      onNavigate={onNavigate}
      onSourceChange={(direct) => {
        const query = search.q ?? "";
        const next = withTagSource(query, step.key, direct);
        if (next !== query) onNavigate(withQuery(search, next));
        onStepChange({ kind: "tag", key: step.key, direct });
      }}
      search={search}
      tagKey={step.key}
    />}
    {step?.kind === "attribute" && <AttributeStep attributeKey={step.key} filters={filters} key={step.key} onEscape={onClose} onNavigate={onNavigate} search={search} />}
    {step?.kind === "registered" && <RegisteredStep onNavigate={onNavigate} previousVisitAt={previousVisitAt} search={search} />}
    {step?.kind === "refreshed" && <TimeWindowStep
      choices={refreshedPresetChoices}
      field="refreshed"
      label="Refreshed"
      onQuery={(text) => onNavigate(withQuery(search, text))}
      query={search.q ?? ""}
    />}
    {step?.kind === "modified" && <TimeWindowStep
      choices={modifiedPresetChoices}
      field="modified"
      label="Modified"
      onQuery={(text) => onNavigate(withQuery(search, text))}
      query={search.q ?? ""}
    />}
    {step?.kind === "size" && <SizeStep onNavigate={onNavigate} search={search} />}
    {step?.kind === "refresh" && <RefreshStep onEscape={onClose} onNavigate={onNavigate} search={search} />}
    </PopoverContent>
  </Popover>;
}
