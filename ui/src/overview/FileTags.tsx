import { useState } from "react";
import type { PathUsage } from "../api/v1/usage";
import { LocationLink } from "../components/LocationLink";
import { Button } from "../components/ui/button";
import { useCanEdit } from "../app/access";
import { useAddTag } from "../paths/addTag";
import { savedSizeBound, type SizeBasis, sizeBasisFor } from "../paths/metrics";
import { measureText, Panel, shareLabel, Strip, type StripPart } from "./charts";
import { filesLabel, descending, bounded, costFact, micros, type OverviewMeasure, sizeLabel, tagsTitle, UsdText } from "./cost";
import { tagField, valueTerms } from "../record/query";
import { type FilterLinks, NO_VALUE } from "./filters";

const TAG_KEYS = 3;
const TAG_ROWS = 3;

type FileTag = NonNullable<PathUsage["tags"]>[number];

/** Amount is some of the files a key divides, with their monthly estimate. */
type Amount = FileTag["none"];

type Kind = "filesystem" | "bucket";

/** bytesOf is a part's size according to its SizeBasis. */
function bytesOf(part: Amount, sizeBasis: SizeBasis) {
  return sizeBasis === "allocated" ? part.subtree.allocated_bytes : part.subtree.size_bytes;
}

/** amount is a part's figure in the measure, null where it has none, as a value with no price. */
function amount(part: Amount, measure: OverviewMeasure, sizeBasis: SizeBasis) {
  if (measure === "cost") {
    const cost = micros(part.estimated_storage_cost);
    return cost === undefined ? null : Number(cost) / 1e6;
  }

  return measure === "bytes" ? bytesOf(part, sizeBasis) : part.subtree.file_count;
}

/** AmountText is a part's figure in the measure, a dash where it has none, "≥" before a lower bound under a truncated listing. */
function AmountText({ measure, part, sizeBasis, truncated }: { measure: OverviewMeasure; part: Amount; sizeBasis: SizeBasis; truncated: boolean }) {
  if (measure === "bytes") return <>{sizeLabel(bytesOf(part, sizeBasis), truncated)}</>;
  if (measure === "objects") return <>{part.subtree.file_count === null ? "—" : `${truncated ? "≥" : ""}${part.subtree.file_count.toLocaleString()}`}</>;

  return <UsdText bounded={bounded(part.estimated_storage_cost, truncated)} cost={part.estimated_storage_cost} />;
}

/** otherTitle is a part's figures in the measures other than the one shown, as its hover. */
function otherTitle(part: Amount, measure: OverviewMeasure, truncated: boolean, sizeBasis: SizeBasis) {
  return [
    measure === "bytes" ? undefined : sizeLabel(bytesOf(part, sizeBasis), truncated),
    measure === "objects" ? undefined : filesLabel(part.subtree.file_count, truncated),
    measure === "cost" ? undefined : costFact(part.estimated_storage_cost, bounded(part.estimated_storage_cost, truncated)),
  ].filter((fact) => fact !== undefined).join(" · ");
}

/** shareText is a part's share of the files here in the measure. */
function shareText(part: Amount, overview: PathUsage, measure: OverviewMeasure, sizeBasis: SizeBasis) {
  return shareLabel(amount(part, measure, sizeBasis), amount({ subtree: overview.subtree, estimated_storage_cost: overview.estimated_storage_cost }, measure, sizeBasis));
}

/**
 * noValueText names what a share of no value is of, as In the record's share is of registered
 * paths: "10% of the size has no value", or of space on disk for allocated storage.
 */
function noValueText(share: string, measure: OverviewMeasure, sizeBasis: SizeBasis) {
  if (measure === "objects") return `${share} of the files have no value`;
  return `${share} of the ${measure === "cost" ? "cost" : sizeBasis === "allocated" ? "space on disk" : "size"} has no value`;
}

/**
 * TagBlock is one key's values in the measure: a strip of the whole, then the leading values, each
 * with its share and amount and a link that filters the Overview by it; the other measures are a
 * value's hover. The analysis lists a key's leading values by size, so under Files or Cost they are
 * ordered by their own totals among those listed, and with more values the note says so.
 */
function TagBlock({ groupHref, links, measure, overview, sizeBasis, tag }: { groupHref?(key: string): string; links: FilterLinks; measure: OverviewMeasure; overview: PathUsage; sizeBasis: SizeBasis; tag: FileTag }) {
  const values = [...tag.values].sort((left, right) => descending(amount(left, measure, sizeBasis) ?? undefined, amount(right, measure, sizeBasis) ?? undefined));
  const truncated = savedSizeBound(overview);
  const parts: StripPart[] = values.slice(0, 4).flatMap((value, step) => {
    const figure = amount(value, measure, sizeBasis);
    return figure === null ? [] : [{ key: value.value, label: `${value.value}: ${measureText(value.subtree, sizeBasis, truncated)}`, step, value: figure }];
  });
  const remaining = [...values.slice(4), tag.other].map((value) => amount(value, measure, sizeBasis));
  const unlisted = remaining.every((value) => value !== null) ? remaining.reduce((sum, value) => sum + value, 0) : null;
  const withoutTag = amount(tag.none, measure, sizeBasis);

  if (unlisted !== null && unlisted > 0) parts.push({ key: "other", label: "Other values", muted: true, step: 3, value: unlisted });
  if (withoutTag !== null && withoutTag > 0) parts.push({ key: "none", label: `${NO_VALUE}: ${measureText(tag.none.subtree, sizeBasis, truncated)}`, muted: true, step: 0, value: withoutTag });
  const more = tag.distinct - TAG_ROWS;
  const moreText = `${more.toLocaleString()} more ${more === 1 ? "value" : "values"}`;
  const shortlist = measure !== "bytes" && tag.distinct > tag.values.length;
  const untagged = tag.none.subtree.file_count !== null && tag.none.subtree.file_count > 0;

  return <section aria-label={`Tag ${tag.key}`} className="overview-tag">
    <h3 className="overview-tag-key">{groupHref ? <LocationLink className="overview-link" href={groupHref(tag.key)} title={`Group the registered paths by ${tag.key}`}>{tag.key}</LocationLink> : tag.key}</h3>
    <Strip parts={parts} />
    <ul className="overview-tag-values">
      {values.slice(0, TAG_ROWS).map((value, step) => <li className="overview-tag-value" key={value.value} title={otherTitle(value, measure, truncated, sizeBasis)}>
        <span aria-hidden className="overview-key" data-step={step || undefined} />
        <LocationLink className="overview-link" href={links.filter(tagField(tag.key), valueTerms(tagField(tag.key), value.value))} title={value.value}>{value.value}</LocationLink>
        <span className="overview-number">{shareText(value, overview, measure, sizeBasis)}</span>
        <span className="overview-number overview-dim"><AmountText measure={measure} part={value} sizeBasis={sizeBasis} truncated={truncated} /></span>
      </li>)}
    </ul>
    {(more > 0 || untagged) && <p className="overview-note">
      {more > 0 && <>{groupHref ? <LocationLink className="overview-link" href={groupHref(tag.key)}>{moreText}</LocationLink> : moreText}{shortlist ? `, ordered among the ${tag.values.length.toLocaleString()} largest by size` : ""}</>}
      {more > 0 && untagged && " · "}
      {untagged && <LocationLink className="overview-link" href={links.filter(tagField(tag.key), valueTerms(tagField(tag.key), ""))}>{noValueText(shareText(tag.none, overview, measure, sizeBasis), measure, sizeBasis)}</LocationLink>}
    </p>}
  </section>;
}

/**
 * NoTags is the Tags panel when no file here carries a tag: it says so and offers the tag editor
 * of the page's About, or, where About has no tag action, this location's Registered paths, when
 * the server lets the browser tag them (`tags.direct`).
 */
function NoTags({ paths }: { paths: string }) {
  const addTag = useAddTag();
  const canTag = useCanEdit();

  return <>
    <p className="secondary">No tags on files here yet.</p>
    {addTag
      ? <Button className="self-start" onClick={(event) => addTag(event.currentTarget)} size="sm" variant="outline">Add a tag</Button>
      : canTag && <LocationLink className="overview-more" href={paths}>Tag a registered path</LocationLink>}
  </>;
}

/**
 * FileTags is the whole Tags breakdown of the files the Overview counts, by each key's effective
 * value (`Overview.tags`): it leads with the keys that split the files and folds those every
 * file shares into one line, or, when no file carries a tag, offers to add one. `paths` is this
 * location's Registered paths.
 */
export function FileTags({ featured = [], filtered = false, groupHref, kind, links, measure, overview, paths, sizeBasis: givenBasis, tags: listed }: {
  /** Keys the storage's owner features, which lead in their order. */
  featured?: string[];
  /** Whether the files are those of a filter, which says no tag is on them rather than offering one. */
  filtered?: boolean;
  /** Opens Registered paths grouped by a key's values. */
  groupHref?(key: string): string;
  kind: Kind; links: FilterLinks; measure: OverviewMeasure; overview: PathUsage; paths: string; sizeBasis?: SizeBasis; tags: FileTag[];
}) {
  const basis = givenBasis ?? sizeBasisFor(kind);
  const [expanded, setExpanded] = useState(false);
  const rank = (tag: FileTag) => featured.includes(tag.key) ? featured.indexOf(tag.key) : featured.length;
  const tags = [...listed].sort((left, right) => rank(left) - rank(right));
  const splitting = tags.filter((tag) => tag.distinct > 1 || tag.none.subtree.file_count !== null && tag.none.subtree.file_count > 0);
  const uniform = tags.filter((tag) => tag.distinct === 1 && tag.none.subtree.file_count === 0);
  const shown = expanded ? splitting : splitting.slice(0, TAG_KEYS);
  const hidden = splitting.length - TAG_KEYS;
  const tagged = tags.some((tag) => tag.values.some((value) => value.subtree.file_count !== null && value.subtree.file_count > 0));

  if (!tagged) return <Panel id="overview-tags" title={tagsTitle(measure)}>{filtered ? <p className="secondary">No file that matches the filter has a tag.</p> : <NoTags paths={paths} />}</Panel>;

  return <Panel id="overview-tags" title={tagsTitle(measure)}>
    {shown.map((tag) => <TagBlock groupHref={groupHref} key={tag.key} links={links} measure={measure} overview={overview} sizeBasis={basis} tag={tag} />)}
    {hidden > 0 && <button className="overview-more" onClick={() => setExpanded(!expanded)} type="button">
      {expanded ? "Show fewer" : `Show ${hidden} more ${hidden === 1 ? "tag" : "tags"}`}
    </button>}
    {uniform.length > 0 && <p className="overview-every">
      Every file: {uniform.map((tag, index) => <span key={tag.key}>{index > 0 && " · "}{tag.key} <strong>{tag.values[0].value}</strong></span>)}
    </p>}
    {shown.length > 0 && measure === "cost" && <p className="overview-note">Amounts are estimated storage per month, at list price.</p>}
  </Panel>;
}
