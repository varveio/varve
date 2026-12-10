import { vocabulary } from "../api/vocabulary.gen";
import { Check, Copy, CornerLeftUp } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { pathKeys } from "../api/v1/paths";
import { useId, useState, type ReactNode } from "react";
import { absoluteAddress } from "../basePath";
import { ValueLink } from "../attributes/AttributeValue";
import { formatAttribute, middle, useLinkResolver } from "../attributes/format";
import { LocationLink } from "../components/LocationLink";
import { CopySelector, locationName, PathText } from "../components/PathRowParts";
import { Button } from "../components/ui/button";
import type { PathRow, Tags } from "../explorer/legacyRows";
import { copyText } from "../lib/clipboard";
import { cn } from "../lib/utils";
import type { RecordSearch } from "../navigation";
import { isReservedKey } from "../record/keyOrder";
import { tagField, valuesTerm } from "../record/query";
import type { BucketProvider, Filesystem } from "../storage/machines";
import { FilesystemsBelowLine } from "../storage/NestedFilesystems";
import { retentionCommand, RetentionValue } from "../storage/InventoryRetentionNote";
import { storageLabel } from "../storage/storageLabels";
import { useStorageDisplay } from "../views/model";
import { AttributesField } from "./AttributesField";
import { DescriptionField, useClamp } from "./DescriptionField";
import { kindLabels } from "./kindLabels";
import { type EditSwitch, useEditSwitch } from "./MetadataForm";
import { lengthLabel, ON_DISK } from "./metrics";
import { Detail, observationFacts, RefreshDetails } from "./Observation";
import { useOfferAddTag } from "./addTag";
import { attributeLead, GROUP_FOLD, GROUP_LEAD, isCategorical, isLong, namespace, prefixRows, recordRows, type RecordRows, tagLead } from "./recordRows";
import { ExactTime, RelativeTime } from "./RelativeTime";
import { TagsEditor, tagsSave } from "./TagsField";

/** PathStorage identifies the Filesystem or Bucket that holds a path, and addresses its paths. */
export type PathStorage = {
  id: string;
  kind: "filesystem" | "bucket";
  /** name is how the storage is shown: its slug, or a Filesystem's path when it has none. */
  name: string;
  provider?: BucketProvider;
  /** machine names the machine a Filesystem lives on, where it is not this one. */
  machine?: string;
  /** href addresses a path of this storage, with a search. */
  href(path: string, search?: RecordSearch): string;
};

/**
 * valueFilter is where a click on a tag's or an attribute's value goes: the storage's Registered
 * paths with the same value, across the whole storage, and the words that say so in the link's
 * hover and accessible name. `field` is the key as the query names it, `KEY` or `@KEY`.
 */
function valueFilter(storage: PathStorage, field: string, value: string) {
  const attribute = field.startsWith("@");
  return {
    href: storage.href("", { q: valuesTerm(attribute ? field : tagField(field), [value]), view: "paths" }),
    hint: attribute ? `Show paths in ${storage.name} where ${field.slice(1)} is ${value}` : `Show paths in ${storage.name} tagged ${field}:${value}`,
  };
}

/** RecordExtras are what a caller knows of a path beyond its read, which Refresh details lead with. */
type RecordExtras = {
  /**
   * At a root, the inventory date, if available, its inventories page, and how many inventories it
   * keeps, with the command that changes that where `storageRef` is given.
   */
  inventory?: { publishedAt?: string; href: string; retention?: { value: string; storageRef?: string } };
  /**
   * At the root of a Mac's boot Data volume, where its machine shows it and where it is scanned:
   * its boot volume group's root and its locator's path.
   */
  placement?: { machinePath: string; scanLocation: string };
  /** stableHref is the same place by its storage's ID, where the page is addressed otherwise. */
  stableHref?: string;
};

/**
 * PathRecord draws a registered path's record, in a list's card and on the path's own page: its
 * description and its figures (in a card; a page says both under its title), when it was
 * registered, its tags, its attributes, and Refresh details. Values read as
 * text and links; each part the person may edit has one Edit control that swaps it for its
 * editor. On a page (`layout` "page") the tags are chips, the inherited ones dashed with their
 * source named under them, and the attributes are grouped by key prefix, a long group folded
 * behind "+ N more"; a card shows rows, and everything.
 */
export function PathRecord({ canEdit, detailsID, extras, filesystems, layout, offersAdd = false, path, row, storage }: {
  /** canEdit lets the person edit the description, the tags and the attributes (useCanEdit). */
  canEdit: boolean;
  /** detailsID names Refresh details, so the page can open it. */
  detailsID?: string;
  extras?: RecordExtras;
  /** filesystems is the Filesystem list the page holds, which names the Filesystems a folder's tags do not reach. */
  filesystems?: Filesystem[];
  layout: "card" | "page";
  /** offersAdd lets the page's other regions open the tag editor (AddTagProvider). */
  offersAdd?: boolean;
  path: string;
  row: PathRow;
  storage: PathStorage;
}) {
  const tags = row.tags ?? {};
  const attributes = row.attributes ?? {};
  const recorded = Boolean(row.description) || [...Object.keys(tags), ...Object.keys(attributes)].some((key) => !isReservedKey(key));

  return <>
    {/* A page says the path's description under its title and its figures in its header line. */}
    {layout === "card" && (row.description || canEdit) && <DescriptionField canEdit={canEdit} description={row.description} heading path={path} storageID={storage.id} />}
    {/* A page's Registered card says when the path was registered in its head. */}
    {layout === "card" && <RecordFacts figures kind={storage.kind} row={row} />}
    {!recorded && !canEdit
      ? <p className="secondary">Nothing is recorded about this path beyond its figures.</p>
      : <>
        <TagsPart canEdit={canEdit} entryNote={storage.kind === "filesystem" && <FilesystemsBelowLine filesystems={filesystems} path={path} storageID={storage.id} />} layout={layout} offersAdd={offersAdd} path={path} storage={storage} tags={tags} />
        <AttributesPart attributes={attributes} canEdit={canEdit} layout={layout} path={path} storage={storage} />
      </>}
    <RefreshDetails id={detailsID} row={row}>
      <Detail label="Storage" value={<>{storage.name} <span className="secondary">· {storageLabel(storage.kind, storage.provider)}{storage.machine && ` on ${storage.machine}`}</span></>} />
      <Detail contractLabel="kind" label="Found as" value={row.kind === null ? "never refreshed" : <span title={row.kind}>{kindLabels[row.kind]}</span>} />
      {extras?.placement && <Detail label="Machine path" value={<PathText value={extras.placement.machinePath} />} />}
      {extras?.placement && <Detail label="Scan location" value={<PathText value={extras.placement.scanLocation} />} />}
      {extras?.inventory && <Detail label={extras.inventory.publishedAt ? vocabulary["inventory-date"].term : vocabulary["inventory"].term} value={<>{extras.inventory.publishedAt ? <RelativeTime value={extras.inventory.publishedAt} /> : "None"} · <LocationLink href={extras.inventory.href}>All inventories</LocationLink></>} />}
      {extras?.inventory?.retention && <Detail label="Inventory retention" value={<><RetentionValue value={extras.inventory.retention.value} />.{extras.inventory.retention.storageRef && <> Change it with <code>{retentionCommand(extras.inventory.retention.storageRef)}</code>.</>}</>} />}
      {extras?.stableHref && <Detail label="Stable link" value={<StableLink href={extras.stableHref} />} />}
    </RefreshDetails>
  </>;
}

/** RecordFacts are a path's figures from its last refresh, unless `figures` is false, and when it was registered. */
function RecordFacts({ figures, kind, row }: { figures: boolean; kind: PathStorage["kind"]; row: PathRow }) {
  const facts = new Map(observationFacts(row).map((fact) => [fact.label, fact]));
  const size = facts.get(lengthLabel(kind));
  const onDisk = facts.get(ON_DISK);
  const files = facts.get("Files")?.value;
  const filesText = typeof files === "string" && `${files} ${files === "1" ? "file" : "files"}`;

  return <dl aria-label="Facts" className="facts-grid">
    {figures && <>
      {onDisk?.value && <Detail contractLabel={onDisk.contractLabel} label={ON_DISK} value={onDisk.value} />}
      {size?.value && <Detail contractLabel={size.contractLabel} label={size.label} value={<>{size.value}{filesText && <> in {filesText}</>}</>} />}
      {!size?.value && filesText && <Detail contractLabel="subtree.file_count" label="Files" value={filesText} />}
      <Detail contractLabel="observed_at" label="Refreshed" value={row.observed_at ? facts.get("Refreshed")?.value : "Not refreshed yet"} />
    </>}
    <Detail contractLabel="registered_at" label="Registered" value={row.registered_at ? <ExactTime value={row.registered_at} /> : "unknown"} />
  </dl>;
}

/**
 * ShownRow is one row of a record section: its key, its value as the reader sees it (`content`),
 * that value's text, which says whether it is long, and what its copy button copies.
 */
type ShownRow = { key: string; content: ReactNode; copy: string; mono?: boolean; note?: ReactNode; shortened?: boolean; text: string };

/**
 * TagsPart is a path's effective tags: each value a link to the paths with the same value across
 * the storage, an inherited one marked by an icon on its row and its source named once above.
 * The storage's featured keys lead. Without `canEdit` it is read only; with nothing to show it
 * offers "+ Add tag".
 */
export function TagsPart({ canEdit, entryNote, layout, offersAdd = false, path, storage, tags }: {
  canEdit: boolean;
  /** entryNote shows under the editor, and never at rest. */
  entryNote?: ReactNode;
  layout: "card" | "page";
  offersAdd?: boolean;
  path: string;
  storage: PathStorage;
  tags: Tags;
}) {
  const queryClient = useQueryClient();
  const { featuredTags } = useStorageDisplay(storage.id);
  const edit = useEditSwitch(canEdit, [...pathKeys.path(storage.id, path), "tags"]);
  useOfferAddTag(offersAdd && canEdit ? edit.open : undefined);
  const shown: (ShownRow & { source: string | null })[] = Object.entries(tags).filter(([key]) => !isReservedKey(key)).map(([key, tag]) => ({
    key,
    content: <LocationLink aria-label={valueFilter(storage, key, tag.value).hint} className="record-filter" href={valueFilter(storage, key, tag.value).href} title={valueFilter(storage, key, tag.value).hint}>{breakable(tag.value)}</LocationLink>,
    copy: tag.value,
    note: tag.inherited_from !== null && <InheritedMark source={tag.inherited_from} />,
    source: tag.inherited_from,
    text: tag.value,
  }));

  const editor = (close: () => void) => <>
    <TagsEditor effective={tags} onClose={close} write={tagsSave(queryClient, storage.id, path)} />
    {entryNote}
  </>;
  // A page's chips say where an inherited tag comes from in their own hover, so no legend stands under them.
  if (layout === "page") return <TagChips edit={edit} editor={editor} featured={featuredTags} storage={storage} tags={tags} />;

  return <RecordSection
    edit={edit}
    editor={editor}
    layout={layout}
    legend={<InheritedLegend rows={shown} storage={storage} />}
    noun="tag"
    rows={recordRows(shown, tagLead(featuredTags, tags))}
    title="Tags"
  />;
}

/**
 * TagChips is a page's tags as chips: the keys the storage features first, then the tags set on
 * the path, then the inherited ones, dashed and ending in the inherited mark, each a link to the
 * registered paths with the same value; its hover names where an inherited one comes from.
 */
function TagChips({ edit, editor, featured, storage, tags }: {
  edit: EditSwitch;
  editor(close: () => void): ReactNode;
  featured: string[];
  storage: PathStorage;
  tags: Tags;
}) {
  const headingID = useId();
  const keys = Object.keys(tags).filter((key) => !isReservedKey(key));
  const rank = (key: string) => tags[key].inherited_from !== null ? 2 : featured.includes(key) ? 0 : 1;
  const ordered = [...keys].sort((left, right) => rank(left) - rank(right) || (rank(left) === 0 ? featured.indexOf(left) - featured.indexOf(right) : 0));

  return <section aria-labelledby={headingID} className="record-section" data-reveal data-section="tags">
    <div className="record-section-head">
      <h3 id={headingID}>Tags{keys.length > 0 && <> <span className="record-tally">{keys.length.toLocaleString()}</span></>}</h3>
      {keys.length > 0 && edit.edit("Edit tags")}
    </div>
    {edit.editing ? editor(edit.close) : keys.length === 0 ? edit.canEdit ? edit.add("+ Add tag") : <p className="secondary">No tags.</p> : <>
      <ul aria-label="Tags" className="record-chips">
        {ordered.map((key) => {
          const tag = tags[key];
          const inherited = tag.inherited_from !== null;
          return <li key={key}>
            <LocationLink aria-label={`${valueFilter(storage, key, tag.value).hint}${inherited ? `. ${inheritedWords(tag.inherited_from!)}` : ""}`} className={cn("tag-chip", inherited && "inherited")} href={valueFilter(storage, key, tag.value).href} title={`${valueFilter(storage, key, tag.value).hint}${inherited ? `. ${inheritedWords(tag.inherited_from!)}` : ""}`}>
              <span className="tag-content"><span className="tag-key">{key}</span><span className="tag-value">{tag.value}</span>{inherited && <><CornerLeftUp aria-hidden className="record-chip-mark" /><span className="visually-hidden">{inheritedWords(tag.inherited_from!)}</span></>}</span>
            </LocationLink>
          </li>;
        })}
      </ul>
    </>}
  </section>;
}

/**
 * AttributesPart is a path's own attributes, each shown by its key's unit, the storage's header
 * attributes leading; with none and no edit rights it is left out.
 */
function AttributesPart({ attributes, canEdit, layout, path, storage }: {
  attributes: Record<string, unknown>;
  canEdit: boolean;
  layout: "card" | "page";
  path: string;
  storage: PathStorage;
}) {
  const { headerAttributes } = useStorageDisplay(storage.id);
  const edit = useEditSwitch(canEdit, [...pathKeys.path(storage.id, path), "attributes"]);
  const links = useLinkResolver(storage.id);
  const shown: ShownRow[] = Object.entries(attributes).map(([key, value]) => {
    const formatted = formatAttribute(key, value, links);
    // A link shortened in its middle is shortened again to fit a page's column on one line.
    const shortened = formatted.text.includes("…") && Boolean(formatted.href);
    const text = shortened && layout === "page" ? middle(formatted.text, 40) : formatted.text;
    // A categorical value, a word or a short phrase shown as it is stored, filters as a tag chip does;
    // a number, a duration, a size or a date is a figure to read, and a long value is text to copy.
    const categorical = layout === "page" && !formatted.numeric && formatted.text === value && isCategorical(value);
    const filter = categorical ? valueFilter(storage, `@${key}`, value) : undefined;
    return {
      key,
      content: formatted.href ? <ValueLink value={{ ...formatted, text, title: `Open ${formatted.title ?? formatted.text}${formatted.external ? " in a new tab" : ""}` }} />
        : filter ? <LocationLink aria-label={filter.hint} className="record-filter" href={filter.href} title={filter.hint}>{breakable(formatted.text)}</LocationLink>
        : <span title={formatted.title}>{breakable(formatted.text)}</span>,
      shortened,
      copy: typeof value === "string" ? value : formatted.text,
      mono: /(?:command|script)$/.test(key) || formatted.text.includes("\n"),
      text: formatted.text,
    };
  });
  const lead = attributeLead(headerAttributes, attributes);
  const rows = layout === "page" ? prefixRows(shown, lead) : recordRows(shown, lead);
  if (rows.total === 0 && !canEdit) return null;

  return <RecordSection
    edit={edit}
    editor={(close) => <AttributesField attributes={attributes} onClose={close} path={path} storageID={storage.id} />}
    layout={layout}
    noun="attribute"
    rows={rows}
    title="Attributes"
  />;
}

/**
 * RecordSection is one titled section of a record: one `dl` of the lead rows and the loose rows,
 * then each namespace's group, its own `dl` under its heading. On a page a section of more than
 * FLAT_ROWS rows shows its lead rows and a button that opens the rest in place. Where the person
 * may edit it, one Edit (or, while empty, "+ Add") swaps the rows for `editor`.
 */
function RecordSection({ edit, editor, layout, legend, noun, rows, title }: {
  edit: EditSwitch;
  editor(close: () => void): ReactNode;
  layout: "card" | "page";
  legend?: ReactNode;
  noun: "attribute" | "tag";
  rows: RecordRows<ShownRow>;
  title: string;
}) {
  const headingID = useId();
  const row = (item: ShownRow, label: ReactNode, labelText: string) => <RecordRow key={item.key} label={label} long={isLong(item.text, labelText, layout)} noun={noun} row={item} />;

  return <section aria-labelledby={headingID} className="record-section" data-reveal data-section={`${noun}s`}>
    <div className="record-section-head">
      <h3 id={headingID}>{title}{rows.total > 0 && <> <span className="record-tally">{rows.total.toLocaleString()}</span></>}</h3>
      {rows.total > 0 && edit.edit(`Edit ${noun}s`)}
    </div>
    {edit.editing ? editor(edit.close) : <>
      {legend}
      {rows.total === 0 ? edit.canEdit ? edit.add(`+ Add ${noun}`) : <p className="secondary">No {noun}s.</p> : <div className="record-list">
        <dl className="record-rows">
          {rows.lead.map((item) => row(item, <WholeKey value={item.key} />, item.key))}
          {rows.loose.map((item) => row(item, <WholeKey value={item.key} />, item.key))}
        </dl>
        {rows.groups.map((group) => <RecordGroup folds={layout === "page"} headingID={`${headingID}-${group.namespace}`} key={group.namespace} namespace={group.namespace} noun={noun} rows={group.rows}>
          {/* A group's key is indented about two characters. */}
          {/* A unit suffix the value already shows is dropped from the label, as a column heading drops it (factLabel). */}
          {(item) => { const label = item.key.slice(group.namespace.length + 1).replace(/-(?:s|ms|bytes)$/, ""); return row(item, label, `  ${label}`); }}
        </RecordGroup>)}
      </div>}
    </>}
  </section>;
}

/**
 * RecordGroup is one prefix's rows under its heading, `nextflow.` on a page. Where it `folds`, a
 * group of more than GROUP_FOLD rows shows its first GROUP_LEAD and "+ N more", which opens the
 * rest in place.
 */
function RecordGroup({ children, folds, headingID, namespace: space, noun, rows }: {
  children(row: ShownRow): ReactNode;
  folds: boolean;
  headingID: string;
  namespace: string;
  noun: string;
  rows: ShownRow[];
}) {
  const [all, setAll] = useState(false);
  const rowsID = useId();
  const long = folds && rows.length > GROUP_FOLD;
  const shown = long && !all ? rows.slice(0, GROUP_LEAD) : rows;

  return <div aria-labelledby={headingID} className="record-group" role="group">
    <h4 className="record-group-head" id={headingID}>{folds ? <code>{space}.</code> : space} <span className="record-tally">{rows.length}</span></h4>
    <dl className="record-rows" id={rowsID}>{shown.map(children)}</dl>
    {long && <button aria-controls={rowsID} aria-expanded={all} aria-label={all ? `Show fewer ${space} ${noun}s` : `Show ${rows.length - GROUP_LEAD} more ${space} ${noun}s`} className="record-group-more" onClick={() => setAll(!all)} type="button">{all ? "Show fewer" : `+ ${rows.length - GROUP_LEAD} more`}</button>}
  </div>;
}

/** WholeKey is a key as it is typed in the query bar, its namespace dim. */
function WholeKey({ value }: { value: string }) {
  const space = namespace(value);
  return space === undefined ? value : <><span className="dim">{space}.</span>{value.slice(space.length + 1)}</>;
}

/**
 * RecordRow is one key and its value. The key keeps one line, whole in its title; a long row
 * (isLong) puts its whole key on its own line and its value under it, clamped to three lines, with
 * a copy button.
 */
function RecordRow({ label, long, noun, row }: { label: ReactNode; long: boolean; noun: string; row: ShownRow }) {
  return <div className="record-row" data-long={long || undefined} data-reveal>
    <dt title={row.key}>{label}</dt>
    <dd>
      {long ? <LongValue name={`${noun} ${row.key}`} row={row} /> : row.mono ? <span className="font-mono">{row.content}</span> : row.content}
      {row.note}
    </dd>
  </div>;
}

function LongValue({ name, row }: { name: string; row: ShownRow }) {
  // A middle-shortened link keeps one line; anything else clamps to three.
  const clamp = useClamp(!row.shortened, { lines: 3, less: "Show less", more: "Show more", name });

  return <>
    <span className={cn(clamp.className, "record-long", row.mono && "font-mono", row.shortened && "record-shortened")} id={clamp.id} ref={clamp.ref}>{row.content}</span>
    {clamp.toggle}
    <CopySelector label={`Copy ${row.key}`} value={row.copy} />
  </>;
}

/** breakable lets a value wrap after its separators (`/ : , _ .`) rather than inside a word. */
function breakable(text: string) {
  return text.split(/(?<=[/:,_.])/).flatMap((part, index) => index ? [<wbr key={index} />, part] : [part]);
}

/** inheritedWords name where an inherited tag comes from. */
function inheritedWords(source: string) {
  return `Inherited from ${source || "the root"}`;
}

/** InheritedMark ends an inherited tag's row: a small icon, its source in its title and to a screen reader. */
function InheritedMark({ source }: { source: string }) {
  return <span className="record-inherited" title={inheritedWords(source)}><CornerLeftUp aria-hidden /><span className="visually-hidden">{inheritedWords(source)}</span></span>;
}

/** InheritedLegend names each source of the inherited tags once, with how many it gives and a link to it. */
function InheritedLegend({ rows, storage }: { rows: { key: string; source: string | null }[]; storage: PathStorage }) {
  const sources = new Map<string, number>();
  for (const row of rows) if (row.source !== null) sources.set(row.source, (sources.get(row.source) ?? 0) + 1);
  if (sources.size === 0) return null;

  return <ul aria-label="Where inherited tags come from" className="record-legend">
    {[...sources].map(([source, count]) => <li key={source}>
      <CornerLeftUp aria-hidden className="record-legend-icon" />
      <span>{count}<span className="visually-hidden"> inherited</span> from <LocationLink href={storage.href(source)} title={source || storage.name}>{source ? middle(locationName(source, storage.name), 24) : "the root"}</LocationLink></span>
    </li>)}
  </ul>;
}

/**
 * StableLink is the same place by its storage's ID, which keeps naming it after a machine or a
 * path is renamed: a real link, with a button that copies its full address.
 */
function StableLink({ href }: { href: string }) {
  const [copied, setCopied] = useState(false);
  return <span className="inline-flex flex-wrap items-center gap-1" data-reveal>
    <LocationLink href={href} title="A registered path is identified by its storage and its path. This link uses the Filesystem ID, which never changes.">{href}</LocationLink>
    <Button aria-label="Copy stable link" className="copy-selector" data-copied={copied || undefined} onClick={() => void copyText(absoluteAddress(href)).then(() => setCopied(true), () => undefined)} size="icon-xs" title={copied ? "Copied!" : "Copy stable link"} variant="ghost">{copied ? <Check aria-hidden /> : <Copy aria-hidden />}</Button>
  </span>;
}
