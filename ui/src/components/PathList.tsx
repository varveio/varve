import { vocabulary } from "../api/vocabulary.gen";
import { LocationLink } from "./LocationLink";
import { ArrowDown, ArrowUp, PanelRight } from "lucide-react";
import { type CSSProperties, Fragment, type MouseEvent, type ReactNode, type Ref, useId, useRef, useState } from "react";
import type { Filesystem } from "../storage/machines";
import type { PathRow } from "../explorer/legacyRows";
import { resourceHref, type RecordSearch, type StorageAddress } from "../navigation";
import { sizeLabel } from "../overview/cost";
import { APPARENT_SIZE, apparentSizeFact, formatBytes, onDiskText, savedSizeBound, sizeFacts, sizeHeading, swathRunSuffix } from "../paths/metrics";
import { compactAge, exactTime } from "../paths/RelativeTime";
import { factLabel, formatAttribute, type LinkResolver } from "../attributes/format";
import { ValueLink } from "../attributes/AttributeValue";
import { keyLeaf, type Field } from "../record/fields";
import { kindLabels } from "../paths/kindLabels";
import { matchRanges, rowFiles, rowModifiedAt, rowSize, rowDisplaySize, rowTags, type RecordListSort } from "../record/model";
import { useMediaQuery } from "../lib/use-mobile";
import { PathKindIcon } from "./Icons";
import type { ListColumn, ListDisplay } from "./ListDisplay";
import { CopySelector, LocationPrefix, ObservationMarker, PathText, pathSelector, SizeText } from "./PathRowParts";
import { TagChip, TagChipRow, TagOverflow, type TagEntry } from "./TagChip";
import { Button } from "./ui/button";
import { Hint } from "./ui/hint";
import { Skeleton } from "./ui/skeleton";

export type RowColumns = {
  /** apparentSize is a Filesystem row's length beside its space on disk, chosen in Columns where Filesystems are listed. */
  apparentSize: boolean;
  kind: boolean;
  kindTag: boolean;
  /** location is true for a list across storages, whose path column names each row's location. */
  location: boolean;
  modified: boolean;
  project: boolean;
  refreshed: boolean;
  registered: boolean;
  /** Tag and attribute keys shown as columns, in order, after the promoted tags. */
  fields: Field[];
};

/** PromotedTags says which promoted tag keys any row sets on itself. */
export type PromotedTags = { kind: boolean; project: boolean };

/** promotedTags finds the promoted tag keys set on rows themselves; an inherited one shows at its own row. */
export function promotedTags(rows: Pick<PathRow, "tags">[]): PromotedTags {
  const present = (key: "kind" | "project") => rows.some((row) => row.tags?.[key]?.inherited_from === null);

  return { kind: present("kind"), project: present("project") };
}

/**
 * rowColumns picks the tracks from the list display choices; a list across storages names its path
 * column Location, and only a list holding Filesystems (`filesystems`) has an Apparent size column.
 */
export function rowColumns(display: ListDisplay, crossStorage: boolean, promoted: PromotedTags, filesystems: boolean, fields: Field[] = []): RowColumns {
  return {
    apparentSize: filesystems && display.apparentSize,
    kind: display.kind,
    kindTag: promoted.kind && display.kindTag,
    location: crossStorage,
    modified: display.modified,
    project: promoted.project && display.project,
    refreshed: display.refreshed,
    registered: display.registered,
    fields,
  };
}

/**
 * listColumnChoices lists the Columns menu entries, offering a promoted tag column only when its
 * key is present, and Apparent size only where the list holds Filesystems (`filesystems`).
 */
export function listColumnChoices(promoted: PromotedTags, filesystems: boolean): ListColumn[] {
  return [
    "descriptions",
    "showTags",
    ...(promoted.kind ? ["kindTag" as const] : []),
    ...(promoted.project ? ["project" as const] : []),
    ...(filesystems ? ["apparentSize" as const] : []),
    "kind",
    "registered",
    "modified",
    "refreshed",
  ];
}

export type HeaderSortField = "path" | "size" | "files" | "observed" | "registered" | "modified";

/** HeaderSort is a header field in ascending or `-desc` order. */
export type HeaderSort = HeaderSortField | `${HeaderSortField}-desc`;

function sortField(sort: HeaderSort) {
  return sort.replace(/-desc$/, "") as HeaderSortField;
}

function sortDescending(sort: HeaderSort) {
  return sort.endsWith("-desc");
}

/** nextHeaderSort toggles an active field's direction; a newly chosen field starts A to Z or largest/newest first. */
function nextHeaderSort<S extends HeaderSort>(field: HeaderSortField, selected: S): S {
  if (sortField(selected) === field) return (sortDescending(selected) ? field : `${field}-desc`) as S;
  return (field === "path" ? "path" : `${field}-desc`) as S;
}

/**
 * sortActionName says an order in words. The path order across storages is by storage, then
 * path inside it (`byLocation`), so it is not called A to Z.
 */
function sortActionName(field: HeaderSortField, descending: boolean, byLocation = false) {
  if (field === "path" && byLocation) return descending ? "by storage, then path, reversed" : "by storage, then path";
  if (field === "path") return descending ? "Z to A" : "A to Z";
  if (field === "size") return descending ? "largest first" : "smallest first";
  if (field === "files") return descending ? "most first" : "fewest first";
  return descending ? "newest first" : "oldest first";
}

/** SortHeader keeps both sort direction and unavailable explanations accessible; `byLocation` marks the path header of a list across storages. */
export function SortHeader<S extends HeaderSort>({ byLocation = false, disabled, field, hint, label, onSelect, selected }: {
  byLocation?: boolean; disabled: boolean; field: HeaderSortField; hint?: string; label: string; onSelect(sort: S): void; selected: S;
}) {
  const id = useId();
  const active = sortField(selected) === field;
  const next = nextHeaderSort(field, selected);
  const reason = disabled ? `Sorting by ${label.toLowerCase()} needs the whole record; narrow the filters or load more` : "";
  const order = active ? `Sorted by ${label.toLowerCase()}, ${sortActionName(field, sortDescending(selected), byLocation)}` : undefined;
  return <span className="sort-header" data-field={field}>
    {(order || reason || hint) && <span className="visually-hidden" id={id}>{[order, reason || hint].filter(Boolean).join(". ")}</span>}
    <button type="button" className={active ? "sort-control active" : "sort-control"} aria-label={`Sort by ${label.toLowerCase()}, ${sortActionName(field, sortDescending(next), byLocation)}`} aria-describedby={order || reason || hint ? id : undefined} aria-disabled={disabled || undefined} title={reason || hint} onClick={() => { if (!disabled) onSelect(next); }}>
      {label}{active && (sortDescending(selected) ? <ArrowDown size={14} aria-hidden /> : <ArrowUp size={14} aria-hidden />)}
    </button>
  </span>;
}

/** highlighted marks the parts of value that a search term matched. */
export function highlighted(value: string, terms: string[]): ReactNode {
  const ranges = matchRanges(value, terms);
  if (!ranges.length) return value;
  const parts: ReactNode[] = [];
  let cursor = 0;

  for (const [start, end] of ranges) {
    if (cursor < start) parts.push(value.slice(cursor, start));
    parts.push(<mark key={`${start}:${end}`}>{value.slice(start, end)}</mark>);
    cursor = end;
  }
  if (cursor < value.length) parts.push(value.slice(cursor));

  return parts;
}

/**
 * FilesystemSizeText is a Filesystem's one figure, its space on disk, a dash where that is unknown,
 * with its apparent size in the hover.
 */
export function FilesystemSizeText({ length, onDisk }: { length: number | null; onDisk: number | null }) {
  return <span title={sizeFacts("filesystem", formatBytes(length), formatBytes(onDisk))}>{onDiskText(formatBytes(onDisk))}</span>;
}

/** otherDiskNote describes the verified boundaries in one answer's scope. */
export function otherDiskNote(count: number) {
  if (!(count > 0)) return undefined;

  return count === 1 ? "1 folder here is on another disk and is not counted"
    : `${count} folders here are on other disks and are not counted`;
}

/** measuredFacts formats the row’s saved size and file count. */
function measuredFacts(row: PathRow) {
  const size = rowSize(row);
  const kind = resourceKind(row.storage_id);
  const displayed = rowDisplaySize(row);
  const allocated = kind === "filesystem" ? displayed : null;
  const files = rowFiles(row);
  const bound = row.kind !== "file" && row.kind !== "object" && savedSizeBound(row);

  return {
    files: files === null ? null : files.toLocaleString(),
    filesTitle: Number.isSafeInteger(files) ? `${files!.toLocaleString()} files or objects, not counting folders` : undefined,
    filesValue: files,
    size: sizeLabel(displayed, bound),
    sizeTitle: size === null && allocated === null ? undefined : sizeFacts(kind, sizeLabel(size, bound), sizeLabel(allocated, bound)),
    /** A Filesystem row's length, for its optional Apparent size column; null for a Bucket's, whose size is its length. */
    apparentSize: kind === "filesystem" ? sizeLabel(size, bound) : null,
  };
}

/** resourceKind names the storage resource a storage ID belongs to. */
export function resourceKind(storageID: string) {
  return storageID.toLowerCase().startsWith("bk_") ? "bucket" as const : "filesystem" as const;
}

/**
 * PathListRowData is one retained PathRow plus its storage's identity: storageRef addresses it in
 * links, which follow the page's own form, and selectorRef in its copied CLI selector, which does
 * not depend on how the page was opened (its slug, a Filesystem's machine and path, or its ID);
 * storageName names it. location, in a list across storages, is where the storage is
 * (`locationParts`), which leads the path line.
 */
export type PathListRowData = PathRow & { location?: string[]; selectorRef: StorageAddress; storageName: string; storageRef: StorageAddress };

// A press on one of these is the control's own action, not a request for the row's details.
/** ROW_CONTROLS are the elements inside a row that keep their own click instead of opening the row. */
export const ROW_CONTROLS = "a, button, input, select, textarea, label, summary, [role='button']";

/** tagCountLabel is the description line's count of a row's tags while Show tags is off. */
export function tagCountLabel(count: number) {
  return `+${count} ${count === 1 ? "tag" : "tags"}`;
}

/**
 * PathListRow leads with meaning and preserves mandatory facts in every layout. With onOpen,
 * pressing the row outside its controls, or its Details button, opens the row's details;
 * the path link still opens the location. A row shows only the tags set on it: an inherited tag
 * shows once, at the row it is set on. Tags never take a column of their own: beyond the
 * promoted Kind and Project columns, Show tags off counts them as "+N tags" on the description
 * line, and Show tags on adds a third line of chips that fit, the rest in "+N".
 * A row with a location leads its path with it, dim, and a storage's root row is its location
 * alone, the last part in bold. The DOM follows the visual order, so Tab walks path, copy, tags,
 * the cells, then Details.
 */
export function PathListRow({ columns, compact = false, detailsRef, display, linkSearch = {}, links, note, onOpen, onTag, row, selected, terms, visiblePath }: {
  columns: RowColumns; compact?: boolean; detailsRef?: Ref<HTMLButtonElement>; display: ListDisplay; linkSearch?: RecordSearch;
  /** Places storage URLs in attribute cells; a path in one is placed in the row's own storage. */
  links?: LinkResolver;
  /** One quiet line under the description, such as what lies in volumes inside the path. */
  note?: ReactNode;
  onOpen?(): void; onTag(key: string, value: string): void; row: PathListRowData; selected?: boolean; terms: string[]; visiblePath: string;
}) {
  const facts = measuredFacts(row);
  const diskNote = otherDiskNote(row.exclusions?.nested_mount ?? 0);
  const kind = resourceKind(row.storage_id);
  const tags = rowTags(row).filter((tag) => !tag.inherited);
  const selector = pathSelector(kind, row.selectorRef, row.path, row.storage_id);
  const pathName = row.path ? selector : `${selector} (storage root)`;
  const href = resourceHref(kind, row.storageRef, row.path, linkSearch);
  const kindTag = columns.kindTag ? tags.find((tag) => tag.key === "kind") : undefined;
  const projectTag = columns.project ? tags.find((tag) => tag.key === "project") : undefined;
  // Below 768 px the Project column is dropped, so the project rejoins the row's other tags.
  const projectColumn = columns.project && !compact;
  const rest = tags.filter((tag) => !(columns.kindTag && tag.key === "kind") && !(projectColumn && tag.key === "project"));
  const description = display.descriptions ? row.description : null;
  // The tags a search matched lead the tag line, so the row shows why it matched.
  const matched = terms.length ? rest.filter((tag) => matchRanges(tag.key, terms).length || matchRanges(tag.value, terms).length) : [];
  const lineTags = [...matched, ...rest.filter((tag) => !matched.includes(tag))];
  const tagLine = display.showTags && rest.length > 0;
  const tagCount = !display.showTags && rest.length > 0;
  const filterTag = (tag: TagEntry) => onTag(tag.key, tag.value);
  const tagLabel = (tag: TagEntry) => `Filter to ${tag.key}: ${tag.value}`;
  const registered = registeredAge(row);
  const modified = modifiedAge(row);
  const observed = observedAge(row);
  const phoneFacts: ReactNode[] = [
    kindTag?.value ?? null,
    projectTag?.value ?? null,
    facts.files !== null ? <span title={facts.filesTitle}>{facts.files} {facts.filesValue === 1 ? "file" : "files"}</span> : null,
    columns.apparentSize && facts.apparentSize !== null && row.kind !== null ? apparentSizeFact(facts.apparentSize) : null,
    columns.kind && row.kind !== null ? kindLabels[row.kind] : null,
    columns.registered && registered ? <PhoneAge age={registered} /> : null,
    columns.modified && modified ? <PhoneAge age={modified} /> : null,
    columns.refreshed && observed ? <PhoneAge age={observed} /> : null,
  ].filter(Boolean);
  const hasDetail = Boolean(description) || tagCount;
  // A root row's path is its location, so only the parts before the last lead it.
  const locationLead = row.location ? row.path ? row.location : row.location.slice(0, -1) : [];

  function openFromRow(event: MouseEvent<HTMLLIElement>) {
    const target = event.target as Element;
    // Portalled popups bubble through the row in React; a drag that selected text is not a press.
    if (!event.currentTarget.contains(target) || target.closest(ROW_CONTROLS) || !(window.getSelection()?.isCollapsed ?? true)) return;
    onOpen?.();
  }

  return <li className="path-subgrid path-list-row" data-inspectable={onOpen ? true : undefined} data-selected={selected || undefined} aria-label={row.registered_at ? undefined : `${row.description ?? (row.path || "/")}; registered_at is null`} onClick={onOpen ? openFromRow : undefined}>
    <div className="path-identity">
      <div className="path-name"><PathKindIcon kind={row.kind} />
        {/* The name and its status badge share one inline flow, so the badge follows the name and wraps after it, never squeezing it. */}
        <span className="path-flow">
          {locationLead.length > 0 && <LocationPrefix parts={locationLead} />}
          <LocationLink className="path-link" aria-label={pathName} href={href}><bdi dir="ltr"><PathText value={visiblePath} ranges={matchRanges(visiblePath, terms)} /></bdi></LocationLink>
          {/* A space, not a margin, separates the badge, so it starts flush when it wraps. */}
          {" "}<ObservationMarker kind={row.kind} />
        </span>
        <CopySelector value={selector} />
      </div>
      {hasDetail && <div className="path-detail">
        {description && <span data-description className="path-description" title={description}>{highlighted(description, terms)}</span>}
        {tagCount && <TagOverflow count={rest.length} label={tagCountLabel(rest.length)} tags={tags} />}
      </div>}
      {note && <div className="path-detail">{note}</div>}
      {diskNote && <div className="path-detail">{diskNote}</div>}
      {tagLine && <TagChipRow allTags={tags} className="path-tag-line" fit maxVisible={3} onTagClick={filterTag} tagAriaLabel={tagLabel} tags={lineTags} />}
      {phoneFacts.length > 0 && <div className="mobile-facts">{phoneFacts.map((fact, index) => <Fragment key={index}>{index > 0 && " · "}{fact}</Fragment>)}</div>}
    </div>
    {columns.kindTag && <div className="tag-cell kind-tag-cell">{kindTag && <TagChip tagKey={kindTag.key} showKey={false} value={kindTag.value} onClick={() => filterTag(kindTag)} ariaLabel={tagLabel(kindTag)} />}</div>}
    {columns.project && <div className="tag-cell project-cell">{projectTag && <ProjectValue tag={projectTag} onClick={() => filterTag(projectTag)} />}</div>}
    {columns.fields.map((field) => <KeyCell field={field} key={`${field.kind}:${field.key}`} links={{ ...links, path: (value) => resourceHref(kind, row.storageRef, value) }} onTag={onTag} row={row} />)}
    {columns.kind && <span className="optional-cell" data-label="Observed kind" aria-label={row.kind === null ? "not refreshed yet" : `kind ${row.kind}`}>{row.kind === null ? "—" : kindLabels[row.kind]}</span>}
    <span className="numeric-cell" data-label="Size"><span aria-label={`${facts.size}; subtree or entry size`} title={facts.sizeTitle}><SizeText value={facts.size} /></span></span>
    {columns.apparentSize && <span className="numeric-cell" data-label={APPARENT_SIZE}>{facts.apparentSize !== null && <SizeText value={facts.apparentSize} />}</span>}
    <span className="numeric-cell" data-label="Files">{facts.files !== null ? <span aria-label={`${facts.files} files in the subtree`} title={facts.filesTitle}>{facts.files}</span> : "—"}</span>
    {columns.registered && (registered ? <AgeCell age={registered} href={href} /> : <span className="numeric-cell dim" data-label="Registered" aria-label="registration time unknown">—</span>)}
    {columns.modified && (modified ? <AgeCell age={modified} href={href} /> : <span className="numeric-cell dim" data-label="Modified" aria-label="modification time unknown">—</span>)}
    {columns.refreshed && (observed ? <AgeCell age={observed} href={href} /> : <span className="numeric-cell dim" data-label="Observed" aria-label="not refreshed yet">—</span>)}
    {onOpen && <Button ref={detailsRef} variant="ghost" size="icon-xs" className="row-details" aria-haspopup="dialog" aria-label={`Details for ${pathName}`} title="Details" onClick={onOpen}><PanelRight /></Button>}
  </li>;
}

/**
 * KeyCell is one key column's cell: a tag's effective value, dim when inherited, which filters to
 * it; or an attribute set on the path, formatted by its key, numbers at the end.
 */
function KeyCell({ field, links, onTag, row }: { field: Field; links: LinkResolver; onTag(key: string, value: string): void; row: PathListRowData }) {
  if (field.kind === "tag") {
    const tag = row.tags?.[field.key];
    return <div className="tag-cell key-cell" data-label={field.key}>{tag && <button type="button" className={tag.inherited_from === null ? "project-value" : "project-value dim"} aria-label={`Filter to ${field.key}: ${tag.value}`} title={tag.inherited_from === null ? tag.value : `${tag.value}, from ${tag.inherited_from || "the storage root"}`} onClick={() => onTag(field.key, tag.value)}>{tag.value}</button>}</div>;
  }

  const value = formatAttribute(field.key, row.attributes?.[field.key], links);
  return <span className={value.numeric ? "numeric-cell key-cell" : "optional-cell key-cell"} data-label={field.key} title={value.title ?? value.text}><ValueLink value={value} /></span>;
}

/**
 * KeyHeading is a key column's heading: the key's last part, less a unit its cells already show
 * (`realtime`, not `realtime-s`), the whole key in its title, sorting by an attribute.
 */
function KeyHeading({ field, sort }: { field: Field; sort?: PathListSort }) {
  const leaf = field.kind === "attribute" ? factLabel(field.key) : keyLeaf(field.key);
  const label = <>{leaf.split(/(?<=-)/).map((part, index) => <Fragment key={index}>{index > 0 && <wbr />}{part}</Fragment>)}</>;
  if (field.kind === "tag" || !sort) return <span className={field.kind === "tag" ? "tag-cell key-heading" : "key-heading"} title={field.key}>{label}</span>;

  const descending = sort.selected === `a:${field.key}:desc`;
  const active = descending || sort.selected === `a:${field.key}:asc`;
  return <span className="sort-header key-heading" data-field={field.key}>
    <button type="button" className={active ? "sort-control active" : "sort-control"} aria-label={`Sort by ${field.key}, ${active && descending ? "ascending" : "descending"}`} title={field.key} onClick={() => sort.onSelect(`a:${field.key}:${active && descending ? "asc" : "desc"}`)}>
      <span>{label}</span>{active && (descending ? <ArrowDown size={14} aria-hidden /> : <ArrowUp size={14} aria-hidden />)}
    </button>
  </span>;
}

/** ProjectValue is a project tag as plain text that filters to it. */
function ProjectValue({ onClick, tag }: { onClick(): void; tag: TagEntry }) {
  return <Hint title={tag.value}><button type="button" className="project-value" aria-label={`Filter to ${tag.key}: ${tag.value}`} onClick={onClick}>{tag.value}</button></Hint>;
}

/** RowAge is one row time with the qualifications every layout keeps: a bound, its source, and the exact time. */
type RowAge = { column: string; details?: string; label: string; phrase: string; text: string; value: string };

function registeredAge(row: PathListRowData): RowAge | null {
  if (!row.registered_at) return null;
  const age = compactAge(row.registered_at);
  return { column: "Registered", label: `registered ${age} ago`, phrase: `registered ${age} ago`, text: age, value: row.registered_at };
}

function modifiedAge(row: PathListRowData): RowAge | null {
  const value = rowModifiedAt(row);
  if (!value) return null;
  const refreshed = row.observed_at ? `, as observed ${compactAge(row.observed_at)} ago` : "";
  const text = compactAge(value);
  return {
    column: "Modified",
    details: `Newest file or object${refreshed}`,
    label: `modified ${text} ago${refreshed}`,
    phrase: `modified ${text} ago`,
    text,
    value,
  };
}

function observedAge(row: PathListRowData): RowAge | null {
  if (!row.observed_at) return null;
  const age = compactAge(row.observed_at);
  const observed = `observed ${age} ago${swathRunSuffix(row.observation_source)}`;
  return {
    column: "Observed",
    details: row.observation_source === "inventory" ? vocabulary["inventory-date"].sentence : undefined,
    label: observed,
    phrase: observed,
    text: age,
    value: row.observed_at,
  };
}

function AgeCell({ age, href }: { age: RowAge; href?: string }) {
  const exact = exactTime(age.value) ?? age.value;
  const time = <time dateTime={age.value}>{age.text}</time>;
  return <Hint title={age.details ? <>{exact}<br />{age.details}</> : exact}>{href ? <LocationLink className="numeric-cell age-cell" data-label={age.column} aria-label={`${age.label}, ${exact}`} href={href} tabIndex={-1}>{time}</LocationLink> : <span className="numeric-cell" data-label={age.column} aria-label={`${age.label}, ${exact}`}>{time}</span>}</Hint>;
}

/** PhoneAge is a row time in the phone facts line, keeping the desktop cell's bound and source in its text and the exact time in its title. */
function PhoneAge({ age }: { age: RowAge }) {
  const exact = exactTime(age.value) ?? age.value;
  return <time dateTime={age.value} title={age.details ? `${exact}\n${age.details}` : exact}>{age.phrase}</time>;
}

/**
 * Boundary is a folder where another Filesystem of the same machine starts: that Filesystem, how
 * it is named, and its link.
 */
export type Boundary = { filesystem: Filesystem; href: string; name: string };

/** BoundaryNote marks a row as where another Filesystem starts: a separate volume, met while browsing, in `text`'s words where a page says more. */
export function BoundaryNote({ boundary, text = "separate volume" }: { boundary: Boundary; text?: string }) {
  return <span className="path-description" title={`The filesystem ${boundary.name} starts here; its size and files are its own, never added to this folder's`}>{text}</span>;
}

/**
 * VolumeFacts are a boundary row's Size, Apparent size and Files, the other Filesystem's own, in
 * the list's columns; `filesLine` is its file count as the phone's facts line says it, absent while
 * unmeasured.
 */
export type VolumeFacts = { apparentSize?: ReactNode; columns: RowColumns; files: ReactNode; filesLine?: ReactNode; size: ReactNode };

/**
 * FolderRow names an intermediate registered layer without fabricating observation facts. Where
 * another Filesystem starts at the folder (`boundary`), the row says so, shows that Filesystem's
 * own size and files (`facts`) and opens it. `note` says what lies in volumes deeper inside.
 */
export function FolderRow({ boundary, count, facts, href, name, note, path, rowRef }: {
  boundary?: Boundary;
  count: number;
  facts?: VolumeFacts;
  href?: string;
  name: string;
  note?: ReactNode;
  path: string;
  rowRef?: Ref<HTMLLIElement>;
}) {
  const target = boundary?.href ?? href;
  const label = boundary ? `Open filesystem ${boundary.name}` : `Open folder ${path}`;
  const registered = count > 0 || !note ? <span title="Not registered itself; nearest registered paths beneath it">{count.toLocaleString()} registered {count === 1 ? "path" : "paths"} inside</span> : null;
  const detail = boundary
    ? <><BoundaryNote boundary={boundary} />{note && <span className="path-description"> · <span>{note}</span></span>}</>
    : <div className="path-description">{registered}{registered && note && " · "}{note}</div>;

  return <li className={facts ? "path-subgrid path-list-row folder-row volume-row" : "path-subgrid path-list-row folder-row"} ref={rowRef}>
    <div className="path-identity">
      <div className="path-name"><PathKindIcon kind="directory" />{target ? <LocationLink className="path-link" aria-label={label} href={target}><PathText value={name} /></LocationLink> : <span className="path-link" title="A . or .. component cannot be opened in the browser; use the CLI"><PathText value={name} /></span>}</div>
      <div className="path-detail">{detail}</div>
      {/* Below 600 px the Files cell folds under the name, as an ordinary row's does. */}
      {facts?.filesLine && <div className="mobile-facts">{facts.filesLine}</div>}
    </div>
    {facts && <>
      {facts.columns.kindTag && <div className="tag-cell kind-tag-cell" />}
      {facts.columns.project && <div className="tag-cell project-cell" />}
      {facts.columns.kind && <span className="optional-cell" data-label="Observed kind" />}
      <span className="numeric-cell" data-label="Size">{facts.size}</span>
      {facts.columns.apparentSize && <span className="numeric-cell" data-label={APPARENT_SIZE}>{facts.apparentSize}</span>}
      <span className="numeric-cell" data-label="Files">{facts.files}</span>
      {facts.columns.registered && <span className="numeric-cell" data-label="Registered" />}
      {facts.columns.modified && <span className="numeric-cell dim" data-label="Modified" aria-label="modification time unknown">—</span>}
      {facts.columns.refreshed && <span className="numeric-cell" data-label="Observed" />}
    </>}
  </li>;
}

/** LoadingRows holds the final row height while the initial population is pending, so nothing shifts. */
export function LoadingRows({ display }: { display: ListDisplay }) {
  return <div role="status" aria-label="Loading registered paths" className="loading-paths">{[0, 1, 2, 3, 4].map((index) => <div key={index} className="loading-row">
    <div className="loading-line"><Skeleton className="h-3 w-3/5" /></div>
    {display.descriptions && <div className="loading-line detail"><Skeleton className="h-3 w-2/5" /></div>}
  </div>)}</div>;
}

/** pathListStyle supplies only dynamic grid tracks; the shared stylesheet owns presentation. */
export function pathListStyle(columns: RowColumns): CSSProperties {
  // Wide (1200 px and up) gives the path the most room; compact (600-767 px) also drops Project.
  const tracks = (width: "wide" | "narrow" | "compact") => [
    width === "wide" ? "minmax(320px, 1fr)" : width === "narrow" ? "minmax(240px, 1fr)" : "minmax(200px, 1fr)",
    columns.kindTag ? width === "wide" ? "minmax(88px, 120px)" : "88px" : null,
    columns.project && width !== "compact" ? width === "wide" ? "minmax(112px, 160px)" : "112px" : null,
    // A key column is as wide as its widest value up to the cell's cap, and never narrower than 64 px.
    ...columns.fields.map(() => "minmax(64px, max-content)"),
    columns.kind ? "max-content" : null,
    // Size and files grow to their widest value, so the gap always parts them.
    "minmax(96px, max-content)",
    columns.apparentSize ? "minmax(96px, max-content)" : null,
    "minmax(80px, max-content)",
    columns.registered ? "88px" : null,
    columns.modified ? "88px" : null,
    columns.refreshed ? "88px" : null,
  ].filter(Boolean).join(" ");

  return { "--path-tracks": tracks("wide"), "--path-tracks-narrow": tracks("narrow"), "--path-tracks-compact": tracks("compact") } as CSSProperties;
}

/**
 * useRowInspector keeps which visible row the inspector shows. The row stays chosen after the
 * sheet closes, so its Details button is still mounted to take focus back; stepping walks the
 * rows as currently shown, and a row that leaves the list stays inspected without stepping.
 */
export function useRowInspector<T>(rows: T[], keyOf: (row: T) => string) {
  const [state, setState] = useState<{ open: boolean; row: T } | null>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const chosenKey = state ? keyOf(state.row) : undefined;
  const index = chosenKey === undefined ? -1 : rows.findIndex((row) => keyOf(row) === chosenKey);
  const row = index >= 0 ? rows[index] : state?.row;
  const step = (offset: number) => {
    const next = rows[index + offset];
    return index >= 0 && next !== undefined ? () => setState({ open: true, row: next }) : null;
  };

  return {
    /** detailsRef is the trigger ref for the chosen row, which receives focus when the sheet closes. */
    detailsRef: (candidate: T) => keyOf(candidate) === chosenKey ? trigger : undefined,
    isSelected: (candidate: T) => Boolean(state?.open) && keyOf(candidate) === chosenKey,
    open: (candidate: T) => setState({ open: true, row: candidate }),
    row,
    sheet: {
      finalFocus: trigger,
      onNext: step(1),
      onOpenChange: (open: boolean) => setState((current) => current && { ...current, open }),
      onPrevious: step(-1),
      open: Boolean(state?.open),
    },
  };
}


export function useCompactList() { return useMediaQuery("(max-width: 767px)"); }
export type PathListSort = { disabled(field: HeaderSortField): boolean; onSelect(sort: RecordListSort): void; selected: RecordListSort };

/** PathListHeader keeps every mandatory fact sortable even when phone rows fold vertically. */
export function PathListHeader({ bandProps, columns, kind, sort }: { kind?: "filesystem" | "bucket"; bandProps?: Record<string, unknown>; columns: RowColumns; sort?: PathListSort }) {
  const column = (field: HeaderSortField, label: string, hint?: string) => sort ? <SortHeader<HeaderSort> byLocation={field === "path" && columns.location} disabled={sort.disabled(field)} field={field} label={label} hint={hint} onSelect={sort.onSelect} selected={sort.selected as HeaderSort} /> : <span title={hint}>{label}</span>;
  return <div {...bandProps} className="path-subgrid path-list-header">
    {column("path", columns.location ? "Location" : "Path")}
    {columns.kindTag && <span className="tag-cell" title="The kind tag">Kind</span>}
    {columns.project && <span className="tag-cell project-cell" title="The project tag">Project</span>}
    {columns.fields.map((field) => <KeyHeading field={field} key={`${field.kind}:${field.key}`} sort={sort} />)}
    {columns.kind && <span className="optional-cell" title="What the last refresh found at this path">Observed kind</span>}
    {column("size", sizeHeading(kind), kind === undefined ? "On-disk space for Filesystems, size for Buckets" : undefined)}
    {columns.apparentSize && <span title="The length of a Filesystem's files, which `varve du -o wide` calls apparent size">{APPARENT_SIZE}</span>}
    {column("files", "Files", "Files or objects, not counting folders")}
    {columns.registered && column("registered", "Registered")}{columns.modified && column("modified", "Modified", "Newest file or object modification, as of the last refresh")}{columns.refreshed && column("observed", "Observed")}
  </div>;
}
