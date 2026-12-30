import { vocabulary } from "../api/vocabulary.gen";
import { useLocation } from "@tanstack/react-router";
import { LocationLink } from "./LocationLink";
import { ArrowDown, ArrowUp, ArrowUpDown, PanelRight } from "lucide-react";
import { type CSSProperties, Fragment, type MouseEvent, type ReactNode, type Ref, useContext, useEffect, useId, useRef, useState } from "react";
import type { Filesystem } from "../storage/machines";
import { registeredAutomatically, type PathRow } from "../explorer/legacyRows";
import { resourceHref, type RecordSearch, type StorageAddress } from "../navigation";
import { sizeLabel } from "../overview/cost";
import { APPARENT_SIZE, apparentSizeFact, formatBytes, onDiskText, savedSizeBound, type SizeBasis, sizeFacts, sizeHeading, swathRunSuffix } from "../paths/metrics";
import { compactAge, relativeTime, utcTime } from "../paths/RelativeTime";
import { factLabel, formatAttribute, type LinkResolver } from "../attributes/format";
import { ValueLink } from "../attributes/AttributeValue";
import { keyLeaf, type Field } from "../record/fields";
import { FeaturedKeys } from "../record/keyOrder";
import { directionWord, nextSort, PATH_SORT, sameSort, sortTagField, type Sort } from "../record/sort";
import { kindLabels } from "../paths/kindLabels";
import { matchRanges, rowFiles, rowModifiedAt, rowSize, rowDisplaySize, rowSizeBasis, rowTags } from "../record/model";
import { useMediaQuery } from "../lib/use-mobile";
import { PathKindIcon } from "./Icons";
import type { ListColumn, ListDisplay } from "./ListDisplay";
import { CopySelector, LocationPrefix, ObservationMarker, PathText, pathSelector, SizeText } from "./PathRowParts";
import { TagChip, TagChipRow, TagOverflow, type TagEntry } from "./TagChip";
import { Button } from "./ui/button";
import { Hint } from "./ui/hint";
import { Skeleton } from "./ui/skeleton";
import { printablePath } from "../lib/printable";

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
    "kind",
    ...(filesystems ? ["apparentSize" as const] : []),
    "registered",
    "modified",
    "refreshed",
  ];
}

/** HeadingSort is a list's order and how a heading changes it; `undefined` asks the path ascending. */
export type HeadingSort = { onSelect(sort: Sort | undefined): void; selected: Sort | undefined };

/**
 * sortWords says an order in words for a heading's button. The path order across storages is by
 * storage, then path inside it (`byLocation`), so it is not called A to Z.
 */
function sortWords(sort: Sort, byLocation: boolean) {
  if (sort.field === "path" && byLocation) return sort.dir === "desc" ? "by storage, then path, reversed" : "by storage, then path";
  // A heading's words run on from its name: "Sort by size, largest first", "Sort by project, A to Z".
  return directionWord(sort).replace(/^[A-Z](?=[a-z])/, (letter) => letter.toLowerCase());
}

/** ariaSort is a table heading's `aria-sort`: how the table is sorted by its field, if it is. */
export function ariaSort(selected: Sort | undefined, field: string) {
  const current = selected ?? PATH_SORT;
  return current.field === field ? current.dir === "asc" ? "ascending" as const : "descending" as const : undefined;
}

/**
 * SortHeading is a column heading that sorts by its field: first in the field's first direction,
 * then the other, then back to the path. The active heading carries its arrow, and its button is
 * described by the order; the others show a dim arrow on hover, in a slot kept so headings do not
 * move. In a table, the cell around it carries `aria-sort`.
 */
export function SortHeading({ byLocation = false, className, field, hint, label, sort, title }: {
  byLocation?: boolean; className?: string; field: string; hint?: string; label: ReactNode; sort: HeadingSort; title?: string;
}) {
  const id = useId();
  const current = sort.selected ?? PATH_SORT;
  const active = current.field === field;
  const next = nextSort(sort.selected, field);
  const name = title ?? (typeof label === "string" ? label.toLowerCase() : field);
  const order = active ? `Sorted by ${name}, ${sortWords(current, byLocation)}` : undefined;
  const Arrow = !active ? ArrowUpDown : current.dir === "desc" ? ArrowDown : ArrowUp;
  return <span className={["sort-header", className].filter(Boolean).join(" ")} data-field={field}>
    {(order || hint) && <span className="visually-hidden" id={id}>{[order, hint].filter(Boolean).join(". ")}</span>}
    <button type="button" className={active ? "sort-control active" : "sort-control"} aria-label={`Sort by ${name}, ${sortWords(next, byLocation)}`} aria-describedby={order || hint ? id : undefined} title={hint} onClick={() => sort.onSelect(sameSort(next, PATH_SORT) ? undefined : next)}>
      {label}<Arrow aria-hidden className="sort-arrow" size={14} />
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
  const basis = rowSizeBasis(row);
  const displayed = rowDisplaySize(row);
  const allocated = basis === "allocated" ? displayed : null;
  const files = rowFiles(row);
  const bound = row.kind !== "file" && row.kind !== "object" && savedSizeBound(row);

  return {
    files: files === null ? null : files.toLocaleString(),
    filesTitle: Number.isSafeInteger(files) ? `${files!.toLocaleString()} files or objects, not counting folders` : undefined,
    filesValue: files,
    size: sizeLabel(displayed, bound),
    sizeTitle: size === null && allocated === null ? undefined : sizeFacts(basis, sizeLabel(size, bound), sizeLabel(allocated, bound)),
    /** The length of a row that shows space on disk, for its optional Apparent size column; null for a row whose size is its length. */
    apparentSize: basis === "allocated" ? sizeLabel(size, bound) : null,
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
 * (`locationParts`), which leads the path line. sizeBasis is the size the storage shows; without
 * it, the kind in the storage's ID says.
 */
export type PathListRowData = PathRow & { location?: string[]; sizeBasis?: SizeBasis; selectorRef: StorageAddress; storageName: string; storageRef: StorageAddress };

/** AUTOMATIC_TITLE says what an automatic registration is, wherever one is marked. */
export const AUTOMATIC_TITLE = "Registered automatically: Varve registered this folder to keep its totals. A description, tag or attribute makes the registration yours.";

// A press on one of these is the control's own action, not a request for the row's details.
/** ROW_CONTROLS are the elements inside a row that keep their own click instead of opening the row. */
export const ROW_CONTROLS = "a, button, input, select, textarea, label, summary, [role='button']";

/** tagCountLabel is the description line's count of a row's tags while Show tags is off. */
export function tagCountLabel(count: number) {
  return `+${count} ${count === 1 ? "tag" : "tags"}`;
}

/**
 * PathListRow leads with meaning and preserves mandatory facts in every layout. With onOpen,
 * pressing the row outside its controls, or its Details button at the end of the path's line,
 * opens the row's card; the path link still opens the path's page. A row shows only the tags set on it: an inherited tag
 * shows once, at the row it is set on. Tags never take a column of their own: beyond the
 * promoted Kind and Project columns, Show tags off counts them as "+N tags" on the description
 * line, and Show tags on adds a third line of chips that fit, the rest in "+N".
 * A row with a location leads its path with it, dim, and a storage's root row is its location
 * alone, the last part in bold. The DOM follows the visual order, so Tab walks path, copy,
 * Details, tags, then the cells.
 */
export function PathListRow({ columns, compact = false, detailsRef, display, kindIcon = false, linkSearch = {}, links, nest, note, onOpen, onTag, row, selected, structure = false, terms, visiblePath }: {
  columns: RowColumns; compact?: boolean; detailsRef?: Ref<HTMLButtonElement>; display: ListDisplay; linkSearch?: RecordSearch;
  /** Leads the row with its folder or file icon, as Files' rows are; a list of registered paths has none. */
  kindIcon?: boolean;
  /** Places storage URLs in attribute cells; a path in one is placed in the row's own storage. */
  links?: LinkResolver;
  /**
   * A nested list's row: its depth, which indents it and is its level; its disclosure, or the
   * empty slot of one, before the path; how many registered paths lie under it, after the path
   * and its copy button, before Details; and its path from the location, the path's tooltip.
   */
  nest?: { below?: ReactNode; depth: number; disclosure: ReactNode; title: string };
  /** Quiet text after the description, such as what lies in volumes inside the path. */
  note?: ReactNode;
  onOpen?(event: MouseEvent): void; onTag(key: string, value: string): void; row: PathListRowData; selected?: boolean;
  /** A folder a nested list shows only to hold the registered paths under it: an automatic registration it leaves out, shown as a plain folder. */
  structure?: boolean;
  terms: string[]; visiblePath: string;
}) {
  const facts = measuredFacts(row);
  const diskNote = otherDiskNote(row.exclusions?.nested_mount ?? 0);
  const kind = resourceKind(row.storage_id);
  const tags = rowTags(row, useContext(FeaturedKeys)).filter((tag) => !tag.inherited);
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
  // A phone's row has no columns: the first key columns the list was asked for are labeled facts
  // under its path, each where the row has a value, so a view's own columns are still read there.
  const phoneKeys = columns.fields.slice(0, PHONE_KEYS).flatMap((field) => {
    if (field.kind === "tag") return row.tags?.[field.key] ? [{ field, text: row.tags[field.key].value, title: row.tags[field.key].value }] : [];
    const value = row.attributes?.[field.key];
    if (value === undefined || value === null) return [];
    const shown = formatAttribute(field.key, value, links);
    return [{ field, text: shown.text, title: shown.title ?? shown.text }];
  });
  // The description line is held while descriptions are shown, so every row is one height; notes trail it.
  const hasDetail = display.descriptions || tagCount || Boolean(note) || Boolean(diskNote);
  // A root row's path is its location, so only the parts before the last lead it.
  const locationLead = row.location ? row.path ? row.location : row.location.slice(0, -1) : [];

  function openFromRow(event: MouseEvent<HTMLLIElement>) {
    const target = event.target as Element;
    // Portaled popups bubble through the row in React; a drag that selected text is not a press.
    if (!event.currentTarget.contains(target) || target.closest(ROW_CONTROLS) || !(window.getSelection()?.isCollapsed ?? true)) return;
    onOpen?.(event);
  }

  return <li className="path-subgrid path-list-row" data-structure={structure || undefined} data-reveal aria-level={nest && nest.depth + 1} data-depth={nest?.depth} style={nest && { "--nest-depth": nest.depth } as CSSProperties} data-inspectable={onOpen ? true : undefined} data-selected={selected || undefined} aria-label={row.registered_at ? undefined : `${row.description ?? (row.path || "/")}; registered_at is null`} onClick={onOpen ? openFromRow : undefined}>
    <div className="path-identity">
      <div className="path-name">{kindIcon && <PathKindIcon kind={row.kind} />}{nest?.disclosure}
        {/* The path and its marker share one line; the path is cut in its middle, never wrapped. */}
        <span className="path-flow">
          {locationLead.length > 0 && <LocationPrefix parts={locationLead} />}
          <LocationLink className="path-link" aria-label={pathName} href={href} title={`Open ${printablePath(nest?.title ?? visiblePath)}`}><bdi dir="ltr"><PathText value={visiblePath} ranges={matchRanges(visiblePath, terms)} /></bdi></LocationLink>
          <ObservationMarker kind={row.kind} />
          {registeredAutomatically(row) && (structure
            ? <span className="path-automatic" title="A folder that holds registered paths; an inventory analysis registered it automatically">automatic</span>
            : <span className="path-automatic" title={AUTOMATIC_TITLE}>automatic</span>)}
        </span>
        <CopySelector value={selector} />
        {nest?.below}
        {onOpen && <Button ref={detailsRef} variant="ghost" size="icon-xs" className="row-details" aria-haspopup="dialog" aria-label={`Details for ${pathName}`} title="Details" onClick={onOpen}><PanelRight /></Button>}
      </div>
      {hasDetail && <div className="path-detail">
        {description && <span data-description className="path-description" title={description}>{highlighted(description, terms)}</span>}
        {tagCount && <TagOverflow count={rest.length} label={tagCountLabel(rest.length)} tags={tags} />}
        {note && <span className="path-note">{note}</span>}
        {diskNote && <span className="path-note">{diskNote}</span>}
      </div>}
      {display.showTags && (tagLine ? <TagChipRow allTags={tags} className="path-tag-line" fit maxVisible={3} onTagClick={filterTag} tagAriaLabel={tagLabel} tags={lineTags} /> : <div aria-hidden className="path-tag-line" />)}
      {phoneKeys.length > 0 && <dl className="mobile-keys">{phoneKeys.map(({ field, text, title }) => <div key={`${field.kind}:${field.key}`} title={`${field.key}: ${title}`}><dt>{field.kind === "attribute" ? factLabel(field.key) : keyLeaf(field.key)}</dt><dd>{text}</dd></div>)}</dl>}
      {phoneFacts.length > 0 && <div className="mobile-facts">{phoneFacts.map((fact, index) => <Fragment key={index}>{index > 0 && " · "}{fact}</Fragment>)}</div>}
    </div>
    {columns.kindTag && <div className="tag-cell kind-tag-cell">{kindTag && <TagChip tagKey={kindTag.key} showKey={false} value={kindTag.value} onClick={() => filterTag(kindTag)} ariaLabel={tagLabel(kindTag)} />}</div>}
    {columns.project && <div className="tag-cell project-cell">{projectTag && <ProjectValue tag={projectTag} onClick={() => filterTag(projectTag)} />}</div>}
    {columns.fields.map((field) => <KeyCell field={field} key={`${field.kind}:${field.key}`} links={{ ...links, path: (value) => resourceHref(kind, row.storageRef, value) }} onTag={onTag} row={row} />)}
    {columns.kind && <span className="optional-cell" data-label="Found as" aria-label={row.kind === null ? "never refreshed" : `found as ${kindLabels[row.kind]}`} title={row.kind ?? undefined}>{row.kind === null ? "—" : kindLabels[row.kind]}</span>}
    <span className="numeric-cell" data-label="Size"><span aria-label={`${facts.size}; subtree or entry size`} title={facts.sizeTitle}><SizeText value={facts.size} /></span></span>
    {columns.apparentSize && <span className="numeric-cell" data-label={APPARENT_SIZE}>{facts.apparentSize !== null && <SizeText value={facts.apparentSize} />}</span>}
    <span className="numeric-cell" data-label="Files">{facts.files !== null ? <span aria-label={`${facts.files} files in the subtree`} title={facts.filesTitle}>{facts.files}</span> : "—"}</span>
    {columns.registered && (registered ? <AgeCell age={registered} href={href} /> : <span className="numeric-cell dim" data-label="Registered" aria-label="registration time unknown">—</span>)}
    {columns.modified && (modified ? <AgeCell age={modified} href={href} /> : <span className="numeric-cell dim" data-label="Modified" aria-label="modification time unknown">—</span>)}
    {columns.refreshed && (observed ? <AgeCell age={observed} href={href} /> : <span className="numeric-cell dim" data-label="Refreshed" aria-label="never refreshed">—</span>)}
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
 * (`realtime`, not `realtime-s`), the whole key in its title, sorting by the key.
 */
function KeyHeading({ field, phone, sort }: { field: Field; phone: boolean; sort?: HeadingSort }) {
  const leaf = field.kind === "attribute" ? factLabel(field.key) : keyLeaf(field.key);
  const label = <span>{leaf.split(/(?<=-)/).map((part, index) => <Fragment key={index}>{index > 0 && <wbr />}{part}</Fragment>)}</span>;
  // A phone's rows show the first few key columns alone, so its header names no other.
  const className = [field.kind === "tag" ? "tag-cell key-heading" : "key-heading", phone ? undefined : "key-heading-extra"].filter(Boolean).join(" ");
  if (!sort) return <span className={className} title={field.key}>{label}</span>;

  const sortField = field.kind === "tag" ? sortTagField(field.key) : `@${field.key}`;
  return <SortHeading className={className} field={sortField} hint={field.kind === "tag" ? `${field.key} · paths with no value come last` : field.key} label={label} sort={sort} title={field.key} />;
}

/** ProjectValue is a project tag as plain text that filters to it. */
function ProjectValue({ onClick, tag }: { onClick(): void; tag: TagEntry }) {
  return <Hint title={tag.value}><button type="button" className="project-value" aria-label={`Filter to ${tag.key}: ${tag.value}`} onClick={onClick}>{tag.value}</button></Hint>;
}

/** RowAge is one row time with the qualifications every layout keeps: a bound, its source, and the exact time. */
type RowAge = { column: string; details?: string; label: string; phrase: string; text: string; value: string };

function registeredAge(row: PathListRowData): RowAge | null {
  if (!row.registered_at) return null;
  const phrase = `registered ${relativeTime(row.registered_at)}`;
  return { column: "Registered", label: phrase, phrase, text: compactAge(row.registered_at), value: row.registered_at };
}

function modifiedAge(row: PathListRowData): RowAge | null {
  const value = rowModifiedAt(row);
  if (!value) return null;
  const refreshed = row.observed_at ? `, as observed ${relativeTime(row.observed_at)}` : "";
  const phrase = `modified ${relativeTime(value)}`;
  return {
    column: "Modified",
    details: `Newest file or object${refreshed}`,
    label: `${phrase}${refreshed}`,
    phrase,
    text: compactAge(value),
    value,
  };
}

function observedAge(row: PathListRowData): RowAge | null {
  if (!row.observed_at) return null;
  const age = compactAge(row.observed_at);
  const observed = `refreshed ${relativeTime(row.observed_at)}${swathRunSuffix(row.observation_source)}`;
  return {
    column: "Refreshed",
    details: row.observation_source === "inventory" ? vocabulary["inventory-date"].sentence : undefined,
    label: observed,
    phrase: observed,
    text: age,
    value: row.observed_at,
  };
}

function AgeCell({ age, href }: { age: RowAge; href?: string }) {
  const exact = utcTime(age.value) ?? age.value;
  const time = <time dateTime={age.value}>{age.text}</time>;
  return <Hint title={age.details ? <>{exact}<br />{age.details}</> : exact}>{href ? <LocationLink className="numeric-cell age-cell" data-label={age.column} aria-label={`${age.label}, ${exact}`} href={href} tabIndex={-1}>{time}</LocationLink> : <span className="numeric-cell" data-label={age.column} aria-label={`${age.label}, ${exact}`}>{time}</span>}</Hint>;
}

/** PhoneAge is a row time in the phone facts line, keeping the desktop cell's bound and source in its text and the exact time in its title. */
function PhoneAge({ age }: { age: RowAge }) {
  const exact = utcTime(age.value) ?? age.value;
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
      {facts.columns.kind && <span className="optional-cell" data-label="Found as" />}
      <span className="numeric-cell" data-label="Size">{facts.size}</span>
      {facts.columns.apparentSize && <span className="numeric-cell" data-label={APPARENT_SIZE}>{facts.apparentSize}</span>}
      <span className="numeric-cell" data-label="Files">{facts.files}</span>
      {facts.columns.registered && <span className="numeric-cell" data-label="Registered" />}
      {facts.columns.modified && <span className="numeric-cell dim" data-label="Modified" aria-label="modification time unknown">—</span>}
      {facts.columns.refreshed && <span className="numeric-cell" data-label="Refreshed" />}
    </>}
  </li>;
}

/** LoadingRows holds the final row height while the initial population is pending, so nothing shifts. */
export function LoadingRows({ display }: { display: ListDisplay }) {
  const lines = 1 + (display.descriptions ? 1 : 0) + (display.showTags ? 1 : 0);
  return <div role="status" aria-label="Loading registered paths" className="loading-paths">{[0, 1, 2, 3, 4].map((index) => <div key={index} className="loading-row" data-lines={lines}>
    <div className="loading-line"><Skeleton className="h-3 w-3/5" /><Skeleton className="loading-figure" /><Skeleton className="loading-figure" /></div>
    {display.descriptions && <div className="loading-line detail"><Skeleton className="h-3 w-2/5" /></div>}
    {display.showTags && <div className="loading-line detail"><Skeleton className="h-3 w-1/4" /></div>}
  </div>)}</div>;
}

/** pathListStyle supplies only dynamic grid tracks; the shared stylesheet owns presentation. */
export function pathListStyle(columns: RowColumns): CSSProperties {
  // Wide (1200 px and up) gives the path the most room; compact (600-767 px) also drops Project.
  const tracks = (width: "wide" | "narrow" | "compact") => [
    width === "wide" ? "minmax(320px, 1fr)" : width === "narrow" ? "minmax(200px, 1fr)" : "minmax(160px, 1fr)",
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

/** RETURN_ROW names, in a history entry's state, the row whose page its card opened. */
const RETURN_ROW = "varve.row";

declare module "@tanstack/history" {
  interface HistoryState {
    /** The key of the row whose page this entry's card opened (RETURN_ROW). */
    [RETURN_ROW]?: string;
  }
}

/**
 * useRowInspector keeps which visible row the inspector shows. The row stays chosen after the
 * sheet closes, so its Details button is still mounted to take focus back; stepping walks the
 * rows as currently shown, and a row that leaves the list stays inspected without stepping.
 */
export function useRowInspector<T>(rows: T[], keyOf: (row: T) => string) {
  const [state, setState] = useState<{ keyboard?: boolean; open: boolean; refocus?: boolean; row: T } | null>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const chosenKey = state ? keyOf(state.row) : undefined;
  const index = chosenKey === undefined ? -1 : rows.findIndex((row) => keyOf(row) === chosenKey);
  const row = index >= 0 ? rows[index] : state?.row;
  const step = (offset: number) => {
    const next = rows[index + offset];
    return index >= 0 && next !== undefined ? () => setState({ open: true, row: next }) : null;
  };
  // The chosen row stays in view while ↑ and ↓ step through the list beside the sheet.
  const open = Boolean(state?.open);
  useEffect(() => {
    if (open) trigger.current?.scrollIntoView?.({ block: "nearest" });
  }, [chosenKey, open]);

  // Back from the page a card opened finds that page's row once it is listed: chosen, in view and focused.
  // A list can stay mounted while the address changes, so the row is read from the state of the
  // entry the router is on. The router reads a state the browser's own history replaces, so the
  // note is written and dropped there, which keeps the entry's other state as it is.
  const returning = useLocation({ select: (location) => location.state[RETURN_ROW] });
  useEffect(() => {
    const back = rows.find((candidate) => keyOf(candidate) === returning);
    if (!back) return;
    const { [RETURN_ROW]: _, ...kept } = (window.history.state ?? {}) as Record<string, unknown>;
    window.history.replaceState(kept, "");
    setState({ open: false, refocus: true, row: back });
  }, [keyOf, returning, rows]);
  useEffect(() => {
    if (!state?.refocus) return;
    trigger.current?.scrollIntoView?.({ block: "center" });
    trigger.current?.focus({ preventScroll: true });
  }, [state]);

  return {
    /** detailsRef is the trigger ref for the chosen row, which receives focus when the sheet closes. */
    detailsRef: (candidate: T) => keyOf(candidate) === chosenKey ? trigger : undefined,
    isSelected: (candidate: T) => open && keyOf(candidate) === chosenKey,
    /** open shows a row; a click with no pointer (`detail` 0) is a key's press. */
    open: (candidate: T, event?: { detail: number }) => setState({ keyboard: event?.detail === 0, open: true, row: candidate }),
    row,
    sheet: {
      finalFocus: trigger,
      keyboard: Boolean(state?.keyboard),
      onNext: step(1),
      onOpenChange: (open: boolean) => setState((current) => current && { ...current, open, refocus: false }),
      /** onOpenPage notes the row in this history entry before its card opens the row's page. */
      onOpenPage: () => window.history.replaceState({ ...window.history.state, [RETURN_ROW]: chosenKey }, ""),
      onPrevious: step(-1),
      open,
    },
  };
}


/** PHONE_KEYS is how many key columns a phone's row shows as labeled facts, and so how many its header names. */
const PHONE_KEYS = 5;

export function useCompactList() { return useMediaQuery("(max-width: 767px)"); }

/** PathListHeader keeps every mandatory fact sortable even when phone rows fold vertically. */
export function PathListHeader({ bandProps, basis, columns, sort }: { /** The one size the rows show; undefined for a list of both. */ basis?: SizeBasis; bandProps?: Record<string, unknown>; columns: RowColumns; sort?: HeadingSort }) {
  const column = (field: string, label: string, hint?: string) => sort ? <SortHeading byLocation={field === "path" && columns.location} field={field} label={label} hint={hint} sort={sort} /> : <span title={hint}>{label}</span>;
  return <div {...bandProps} className="path-subgrid path-list-header">
    {column("path", columns.location ? "Location" : "Path")}
    {columns.kindTag && <span className="tag-cell" title="The kind tag">Kind</span>}
    {columns.project && <span className="tag-cell project-cell" title="The project tag">Project</span>}
    {columns.fields.map((field, index) => <KeyHeading field={field} key={`${field.kind}:${field.key}`} phone={index < PHONE_KEYS} sort={sort} />)}
    {columns.kind && <span className="optional-cell" title="What the last refresh found at this path">Found as</span>}
    {column("size", sizeHeading(basis), basis === undefined ? "Space on disk for a machine’s Filesystems, size for other storage" : undefined)}
    {columns.apparentSize && <span title="The length of a Filesystem's files, which `varve du -o wide` calls apparent size">{APPARENT_SIZE}</span>}
    {column("files", "Files", "Files or objects, not counting folders")}
    {columns.registered && column("registered", "Registered")}{columns.modified && column("modified", "Modified", "Newest file or object modification, as of the last refresh")}{columns.refreshed && column("refreshed", "Refreshed")}
  </div>;
}
