import { useQueries, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { queryPaths } from "../api/v1/query";
import { LocationLink } from "../components/LocationLink";
import { Button } from "../components/ui/button";
import { LoadingRegion, Notice } from "../components/ui/region";
import type { StorageResource } from "../explorer/StorageExplorer";
import { resourceHref, type RecordSearch } from "../navigation";
import { tagField, valuesTerm } from "../record/query";
import { useCanEdit } from "../app/access";
import { useAddTag } from "../paths/addTag";
import { type SizeBasis, sizeBasisFor } from "../paths/metrics";
import { keyOrder } from "../record/keyOrder";
import { pathFilter, type PathGroupValue } from "../record/model";
import { recordKeys, tagKeysQuery } from "../record/reads";
import { linkAddress } from "../storage/addresses";
import { useStorageDisplay } from "../views/model";
import { Panel } from "./charts";
import { bounded, costFact, descending, filesLabel, micros, type OverviewMeasure, sizeLabel, tagsTitle, UsdText } from "./cost";
import { sentence } from "../lib/utils";

type PathQueryResult = Awaited<ReturnType<typeof queryPaths>>;
type PathGroup = NonNullable<PathQueryResult["groups"]>[string];

/** TagGroup is one key's values below here; `unresolved` where the location's own value was not returned, so `total_values` is a lower bound. */
type TagGroup = PathGroup & {
  unresolved?: boolean;
  /** The value whose inventory figures included the location before it was removed. */
  adjustedValue?: string | null;
};

/** TAG_KEYS is how many keys that split the paths here show before *Show more*. */
const TAG_KEYS = 3;

/** TAG_ROWS is how many of a key's values show. */
const TAG_ROWS = 3;

/** KEYS_PER_READ is the most keys one grouped query asks (`group_by`). */
const KEYS_PER_READ = 16;

/** groupBytes is the size used by the storage's SizeBasis. */
function groupBytes(value: PathGroupValue, sizeBasis: SizeBasis) {
  return (sizeBasis === "allocated" ? value.allocated_bytes : value.size_bytes) ?? null;
}

/** amount is a value's figure in the measure, or undefined where it has none. */
function amount(value: PathGroupValue, measure: OverviewMeasure, sizeBasis: SizeBasis) {
  if (measure === "cost") return micros(value.estimated_storage_cost);

  return (measure === "bytes" ? groupBytes(value, sizeBasis) : value.file_count) ?? undefined;
}

/** AmountText is a value's figure in the measure, "≥" before a lower bound and a dash where it has none. */
function AmountText({ measure, sizeBasis, value }: { measure: OverviewMeasure; sizeBasis: SizeBasis; value: PathGroupValue }) {
  if (measure === "cost") return <UsdText bounded={costBounded(value)} cost={value.estimated_storage_cost} />;
  if (measure === "bytes") return <>{sizeLabel(groupBytes(value, sizeBasis), value.truncated_count > 0)}</>;

  return <>{value.file_count === null ? "—" : `${value.truncated_count > 0 ? "≥" : ""}${value.file_count.toLocaleString()}`}</>;
}

/** costBounded says whether a value's cost is a lower bound: some of its paths or files were not priced, or not wholly counted. */
function costBounded(value: PathGroupValue) {
  return bounded(value.estimated_storage_cost, value.truncated_count > 0 || value.cost_unknown_count > 0);
}

/** count writes a number of things in words. */
function count(value: number, one: string) {
  return `${value.toLocaleString()} ${one}${value === 1 ? "" : "s"}`;
}

/** valueTitle is a value's hover: its registered paths, its other figures and what they leave out. */
function valueTitle(value: PathGroupValue, sizeBasis: SizeBasis) {
  return [
    count(value.path_count, "registered path"),
    sizeLabel(groupBytes(value, sizeBasis), value.truncated_count > 0),
    value.file_count === null ? undefined : filesLabel(value.file_count, value.truncated_count > 0),
    costFact(value.estimated_storage_cost, costBounded(value)),
    value.unobserved_count > 0 ? `${count(value.unobserved_count, "path")} without stored totals of their own` : undefined,
    value.truncated_count > 0 ? `${count(value.truncated_count, "path")} partly counted` : undefined,
    value.cost_unknown_count > 0 ? `${count(value.cost_unknown_count, "path")} with no known cost` : undefined,
  ].filter((fact) => fact !== undefined).join(" · ");
}

/**
 * Hrefs opens this location's Registered paths, filtered by one key's value or by its absence, or
 * grouped by the key's values.
 */
type Hrefs = { paths: string; value(key: string, value: string | null): string; group(key: string): string };

/**
 * TagBlock is one key's values among the registered paths here, the leading ones by the measure,
 * each linking to the Registered paths that have it. The server ranks values by size, so under
 * Files or Cost a key with more values than it returned is ordered among those only.
 */
function TagBlock({ group, hrefs, measure, sizeBasis, tagKey }: { group: TagGroup; hrefs: Hrefs; measure: OverviewMeasure; sizeBasis: SizeBasis; tagKey: string }) {
  const values = group.values.filter((value) => value.value !== null).sort((left, right) => descending(amount(left, measure, sizeBasis), amount(right, measure, sizeBasis)));
  const none = group.values.find((value) => value.value === null);
  const more = group.total_values - (none ? 1 : 0) - TAG_ROWS;
  const shortlist = (measure !== "bytes" || sizeBasis === "allocated") && (group.unresolved || group.values.length < group.total_values);

  return <section aria-label={`Tag ${tagKey}`} className="overview-tag">
    <h3 className="overview-tag-key"><LocationLink className="overview-link" href={hrefs.group(tagKey)} title={`Group the registered paths by ${tagKey}`}>{tagKey}</LocationLink></h3>
    <ul className="overview-tag-values">
      {values.slice(0, TAG_ROWS).map((value, step) => <li className="overview-tag-value" key={value.value} title={valueTitle(value, sizeBasis)}>
        <span aria-hidden className="overview-key" data-step={step || undefined} />
        <LocationLink className="overview-link" href={hrefs.value(tagKey, value.value)}>{value.value}</LocationLink>
        <span className="overview-number"><AmountText measure={measure} sizeBasis={sizeBasis} value={value} /></span>
      </li>)}
    </ul>
    {(more > 0 || none) && <p className="overview-note">
      {more > 0 && <><LocationLink className="overview-link" href={hrefs.group(tagKey)}>{`${group.unresolved ? "at least " : ""}${count(more, "more value")}`}</LocationLink>{shortlist ? `, ordered among the ${group.values.length.toLocaleString()} largest` : ""}</>}
      {more > 0 && none && " · "}
      {none && <LocationLink className="overview-link" href={hrefs.value(tagKey, null)} title={valueTitle(none, sizeBasis)}>No value: <AmountText measure={measure} sizeBasis={sizeBasis} value={none} /></LocationLink>}
    </p>}
  </section>;
}

/**
 * NoTags offers the tag editor of the page's About or, where it has none, this location's
 * Registered paths, when the server lets the browser tag them (`tags.direct`).
 */
function NoTags({ hrefs }: { hrefs: Hrefs }) {
  const addTag = useAddTag();
  const canTag = useCanEdit();

  return <>
    <p className="secondary">No tags on the registered paths below here yet.</p>
    {addTag
      ? <Button className="self-start" onClick={(event) => addTag(event.currentTarget)} size="sm" variant="outline">Add a tag</Button>
      : canTag && <LocationLink className="overview-more" href={hrefs.paths}>Tag a registered path</LocationLink>}
  </>;
}

/**
 * withoutLocation leaves the location's own registered path, `own`, out of one key's values, as
 * Registered paths leaves it out of its list: a value only it has goes, and a value it shares loses
 * its figures and its counts of partly counted, uncounted and unpriced paths, which may hold the
 * location's own and cannot be told apart from the rest. A fully counted zero partition size
 * stays zero. Where its value was not returned, whether it shares it is unknown, so the count
 * of values is a lower bound.
 */
function withoutLocation(group: PathGroup, own: PathQueryResult["items"][number] | undefined, key: string): TagGroup {
  if (!own) return group;

  const ownValue = own.effective_tags[key]?.value ?? null;
  if (!group.values.some((value) => value.value === ownValue)) {
    return group.values.length < group.total_values ? { ...group, total_values: group.total_values - 1, unresolved: true } : group;
  }

  const values = group.values.flatMap((value) => {
    if (value.value !== ownValue) return [value];
    if (value.path_count <= 1) return [];

    const fullyCountedPartition = group.basis === "partition" && value.unobserved_count === 0 && value.truncated_count === 0;
    return [{
      ...value,
      path_count: value.path_count - 1,
      file_count: null,
      size_bytes: fullyCountedPartition && value.size_bytes === 0 ? 0 : null,
      allocated_bytes: fullyCountedPartition && value.allocated_bytes === 0 ? 0 : null,
      estimated_storage_cost: null,
      unobserved_count: 0,
      truncated_count: 0,
      cost_unknown_count: 0,
    }];
  });
  return {
    ...group,
    adjustedValue: group.basis === "partition" ? ownValue : undefined,
    total_values: group.total_values - (group.values.length - values.length),
    values,
  };
}

/**
 * useTagGroups reads every tag key's values among the registered paths below `path`, up to 16 keys
 * a read (`listTagKeys`, then `queryPaths` with `group_by`), in the key order (`record/keyOrder.ts`). Each read
 * also asks the first path by name, which is `path`'s own where it is registered, to leave it out
 * where `location` is one storage's; across a machine's storages none is the location's own.
 */
export function useTagGroups(storageIDs: string[], path: string, location: boolean, featured: string[]) {
  const tagKeys = useQuery(tagKeysQuery);
  const keys = keyOrder(featured, (tagKeys.data ?? []).map((item) => ({ key: item.key, pathCount: item.path_count })));
  const filter = pathFilter({ storageIDs, pathPrefix: path || undefined })!;
  const chunks = Array.from({ length: Math.ceil(keys.length / KEYS_PER_READ) }, (_, index) => keys.slice(index * KEYS_PER_READ, (index + 1) * KEYS_PER_READ));
  const reads = useQueries({
    queries: chunks.map((chunk) => {
      const query = { filter, include: ["groups" as const, "items" as const], sort: "path" as const, direction: "asc" as const, limit: 1, group_by: chunk };
      return { queryKey: [...recordKeys.all, "overview-tags", query], queryFn: ({ signal }: { signal: AbortSignal }) => queryPaths(query, signal) };
    }),
  });
  const failed = tagKeys.error ?? reads.find((read) => read.error)?.error;
  const own = location ? reads[0]?.data?.items.find((item) => item.path === path) : undefined;
  const groups = reads.every((read) => read.isSuccess) && tagKeys.isSuccess
    ? keys.map((key) => ({ group: reads.flatMap((read) => read.data?.groups?.[key] ?? [])[0], key }))
      .filter((item) => item.group !== undefined)
      .map(({ group, key }) => ({ group: withoutLocation(group, own, key), key }))
    : undefined;

  return { failed, groups };
}

/** groupMeasure is the Group lens's measure for the Overview's: files or cost, else its default. */
export function groupMeasure(measure: OverviewMeasure) {
  return measure === "objects" ? "files" : measure === "cost" ? "cost" : undefined;
}

/**
 * TagScope widens the Tags to the registered paths of several storages, as a machine's Overview
 * counts its Filesystems: `paths` opens their own Registered paths with a filter.
 */
export type TagScope = { paths(state: RecordSearch): string; storageIDs: string[] };

/**
 * TagsPanel is the Tags of the registered paths below here, those Registered paths lists, or of
 * every registered path of `scope`: a key whose paths have several values, or that some have no
 * value for, leads with its values; a key every one of them has with one value folds into one
 * line. Its figures are those of the registered paths only, so it gives no share of the files here.
 */
export function TagsPanel({ kind, measure, path, resource, scope, search, sizeBasis: givenBasis }: { kind: "filesystem" | "bucket"; measure: OverviewMeasure; path: string; resource: StorageResource; scope?: TagScope; search: RecordSearch; sizeBasis?: SizeBasis }) {
  const basis = givenBasis ?? sizeBasisFor(kind, resource);
  const [expanded, setExpanded] = useState(false);
  const { featuredTags } = useStorageDisplay(scope ? undefined : resource.id);
  const { failed, groups } = useTagGroups(scope?.storageIDs ?? [resource.id], path, !scope, featuredTags);
  const location = (state: RecordSearch) => scope ? scope.paths(state) : resourceHref(kind, linkAddress(resource, path), path, { inventory: search.inventory, view: "paths", ...state });
  const hrefs: Hrefs = {
    paths: location({}),
    value: (key, value) => location({ q: value === null ? `-${tagField(key)}:*` : valuesTerm(tagField(key), [value]) }),
    group: (key) => location({ group: `t:${key}`, measure: groupMeasure(measure) }),
  };

  if (failed) return <Panel id="overview-tags" title={tagsTitle(measure)}><Notice kind="error">{sentence(failed.message)}</Notice></Panel>;
  if (!groups) return <Panel id="overview-tags" title={tagsTitle(measure)}><LoadingRegion label="Reading tags" /></Panel>;

  const used = groups.filter(({ group }) => group.total_values > 1 || group.values[0]?.value != null);
  const splitting = used.filter(({ group }) => group.total_values > 1);
  const uniform = used.filter(({ group }) => group.total_values === 1);
  const shown = expanded ? splitting : splitting.slice(0, TAG_KEYS);
  const hidden = splitting.length - TAG_KEYS;
  if (used.length === 0) return <Panel id="overview-tags" title={tagsTitle(measure)}><NoTags hrefs={hrefs} /></Panel>;

  return <Panel id="overview-tags" title={tagsTitle(measure)}>
    {shown.map(({ group, key }) => <TagBlock group={group} hrefs={hrefs} key={key} measure={measure} sizeBasis={basis} tagKey={key} />)}
    {hidden > 0 && <button className="overview-more" onClick={() => setExpanded(!expanded)} type="button">
      {expanded ? "Show fewer" : `Show ${count(hidden, "more tag")}`}
    </button>}
    {uniform.length > 0 && <p className="overview-every">
      Every registered path below here: {uniform.map(({ group, key }, index) => {
        const [value] = group.values;
        return <span key={key}>
          {index > 0 && " · "}
          <LocationLink className="overview-link" href={hrefs.value(key, value.value)}>{key} <strong>{value.value}</strong></LocationLink>
          {value.value === group.adjustedValue && <> <AmountText measure={measure} sizeBasis={basis} value={value} /></>}
        </span>;
      })}
    </p>}
    <p className="overview-note">
      Of the registered paths below here{used.every(({ group }) => group.basis === "partition") ? ", each file counted once, under the nearest one" : ""}.
      {used.some(({ group }) => group.overlaps) && " Registered paths with different values nest here, so a file can count under two values."}
    </p>
  </Panel>;
}
