import { vocabulary } from "../api/vocabulary.gen";
import { Check, Copy, CornerLeftUp } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { pathKeys } from "../api/v1/paths";
import { Fragment, useId, useState, type ReactNode } from "react";
import { absoluteAddress } from "../basePath";
import { ValueLink } from "../attributes/AttributeValue";
import { formatAttribute, middle, useLinkResolver } from "../attributes/format";
import { LocationLink } from "../components/LocationLink";
import { AUTOMATIC_TITLE } from "../components/PathList";
import { CopySelector, locationName, PathText } from "../components/PathRowParts";
import { Button } from "../components/ui/button";
import { registeredAutomatically, type PathRow, type Tags } from "../explorer/legacyRows";
import { copyText } from "../lib/clipboard";
import { cn } from "../lib/utils";
import type { RecordSearch } from "../navigation";
import { isReservedKey } from "../record/keyOrder";
import { tagField, valuesTerm } from "../record/query";
import type { BucketProvider, Filesystem } from "../storage/machines";
import { FactsLine } from "../location/FactsLine";
import { FilesystemsBelowLine } from "../storage/NestedFilesystems";
import { retentionCommand, RetentionValue } from "../storage/InventoryRetentionNote";
import { storageLabel } from "../storage/storageLabels";
import { useStorageDisplay } from "../views/model";
import { AttributesField } from "./AttributesField";
import { DescriptionField, useClamp } from "./DescriptionField";
import { kindLabels } from "./kindLabels";
import { useEditSwitch } from "./MetadataForm";
import { lengthLabel, ON_DISK, type SizeBasis, sizeBasisFor } from "./metrics";
import { Detail, observationFacts, RefreshDetails } from "./Observation";
import { useOfferAddTag } from "./addTag";
import { bylineKeys, foldLayout, isCategorical, isLong, keyPrefix, recordLayout, shortKey, tagLayout } from "./recordRows";
import { ExactTime, RelativeTime } from "./RelativeTime";
import { TagsEditor, tagsSave } from "./TagsField";
import { printable, printablePath } from "../lib/printable";

/** PathStorage identifies the Filesystem or Bucket that holds a path, and addresses its paths. */
export type PathStorage = {
  id: string;
  kind: "filesystem" | "bucket";
  /** name is how the storage is shown: its slug, or a Filesystem's path when it has none. */
  name: string;
  provider?: BucketProvider;
  /** sizeBasis is the size the storage shows; without it, its kind says. */
  sizeBasis?: SizeBasis;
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
 * registered, its tags, its attributes, and Refresh details. Tags and attributes follow one
 * layout (recordLayout) in both: tags as chips, attributes as rows. Values read as text and
 * links; each part the person may edit has one Edit control that swaps it for its editor. A card
 * opens with the storage's chosen attributes as the page's header does (FactsLine) and shows
 * everything; a page folds a long attribute section behind "Show N more".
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
    {/* A page says the path's chosen attributes, its description and its figures in its header. */}
    {layout === "card" && <FactsLine attributes={attributes} storageID={storage.id} />}
    {layout === "card" && (row.description || canEdit) && <DescriptionField byline={<DescriptionByline attributes={attributes} />} canEdit={canEdit} description={row.description} heading path={path} storageID={storage.id} />}
    {/* A page's Registered card says when the path was registered in its head. */}
    {layout === "card" && <RecordFacts basis={sizeBasisFor(storage.kind, storage)} figures row={row} />}
    {!recorded && !canEdit
      ? <p className="secondary">Nothing is recorded about this path beyond its figures.</p>
      : <>
        <TagsPart canEdit={canEdit} entryNote={storage.kind === "filesystem" && <FilesystemsBelowLine filesystems={filesystems} path={path} storageID={storage.id} />} offersAdd={offersAdd} path={path} storage={storage} tags={tags} />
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

/**
 * DescriptionByline sums up where a path's description came from, by its `description.`
 * attributes (bylineKeys) with a value: "Description from VALUE" for `description.source`, then
 * each other one by its short key and value. Its hover names the whole keys. With none of them it
 * is nothing. Each stays a row of the attributes, link and copy button included.
 */
export function DescriptionByline({ attributes }: { attributes?: Record<string, unknown> | null }) {
  const value = (key: string) => formatAttribute(key, attributes![key]).text;
  const keys = bylineKeys(attributes ?? {}).filter((key) => value(key).trim() !== "");
  if (keys.length === 0) return null;

  const parts = keys.map((key) => key === "description.source" ? `from ${value(key)}` : `${shortKey(key)} ${value(key)}`);
  return <p className="description-byline" title={keys.map((key) => `${key}: ${value(key)}`).join("\n")}>Description {parts.join(" · ")}</p>;
}

/**
 * RecordFacts are a path's figures from its last refresh, unless `figures` is false, and when it
 * was registered: a folder an inventory analysis registered on its own reads as registered
 * automatically, as its location page says.
 */
function RecordFacts({ basis, figures, row }: { basis: SizeBasis; figures: boolean; row: PathRow }) {
  const facts = new Map(observationFacts(row, basis).map((fact) => [fact.label, fact]));
  const size = facts.get(lengthLabel(basis));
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
    {registeredAutomatically(row)
      ? <Detail contractLabel="registration_method" label="Registered" value={<span title={AUTOMATIC_TITLE}>Automatically</span>} />
      : <Detail contractLabel="registered_at" label="Registered" value={row.registered_at ? <ExactTime value={row.registered_at} /> : "unknown"} />}
  </dl>;
}

/**
 * ShownRow is one row of a record section: its key, its value as the reader sees it (`content`),
 * that value's text, which says whether it is long, and what its copy button copies.
 */
type ShownRow = { key: string; content: ReactNode; copy: string; mono?: boolean; shortened?: boolean; text: string };

/** TagRow is one of a path's effective tags, and the path it is inherited from, or null for its own. */
type TagRow = { key: string; value: string; source: string | null };

/**
 * TagsPart is a path's effective tags as chips, laid out by recordLayout: the path's own, then
 * under one caption for each path they come from, the inherited ones, dashed. Each chip is a link
 * to the storage's registered paths with the same value. Without `canEdit` it is read only; with
 * nothing to show it offers "+ Add tag".
 */
export function TagsPart({ canEdit, entryNote, offersAdd = false, path, storage, tags }: {
  canEdit: boolean;
  /** entryNote shows under the editor, and never at rest. */
  entryNote?: ReactNode;
  offersAdd?: boolean;
  path: string;
  storage: PathStorage;
  tags: Tags;
}) {
  const queryClient = useQueryClient();
  const headingID = useId();
  const { featuredTags } = useStorageDisplay(storage.id);
  const edit = useEditSwitch(canEdit, [...pathKeys.path(storage.id, path), "tags"]);
  useOfferAddTag(offersAdd && canEdit ? edit.open : undefined);
  const shown = tagLayout(Object.entries(tags).map(([key, tag]): TagRow => ({ key, value: tag.value, source: tag.inherited_from })), featuredTags);

  return <section aria-labelledby={headingID} className="record-section" data-reveal data-section="tags">
    <div className="record-section-head">
      <h3 id={headingID}>Tags{shown.total > 0 && <> <span className="record-tally">{shown.total.toLocaleString()}</span></>}</h3>
      {shown.total > 0 && edit.edit("Edit tags")}
    </div>
    {edit.editing
      ? <>
        <TagsEditor effective={tags} onClose={edit.close} order={featuredTags} write={tagsSave(queryClient, storage.id, path)} />
        {entryNote}
      </>
      : shown.total === 0 ? edit.canEdit ? edit.add("+ Add tag") : <p className="secondary">No tags.</p>
      : <div className="record-tags">
        {shown.blocks.map((block) => <Fragment key={block.source === null ? "own" : `from ${block.source}`}>
          {block.source !== null && <InheritedCaption source={block.source} storage={storage} />}
          {(shown.flat ? [{ prefix: undefined, rows: block.groups.flatMap((group) => group.rows) }] : block.groups).map((group) => <ul
            aria-label={`${block.source === null ? "Tags" : inheritedWords(block.source)}${group.prefix === undefined ? "" : `: ${group.prefix}.`}`}
            className="record-chips"
            key={group.prefix ?? ""}
          >
            {group.prefix !== undefined && <li aria-hidden className="record-chip-prefix"><code>{group.prefix}.</code></li>}
            {group.rows.map((tag) => <li key={tag.key}><TagChip label={shown.flat ? <WholeKey value={tag.key} /> : shortKey(tag.key)} storage={storage} tag={tag} /></li>)}
          </ul>)}
        </Fragment>)}
      </div>}
  </section>;
}

/** TagChip is one tag: its key as its group shows it, and its value, a link to the registered paths with the same value. */
function TagChip({ label, storage, tag }: { label: ReactNode; storage: PathStorage; tag: TagRow }) {
  const filter = valueFilter(storage, tag.key, tag.value);
  const name = tag.source === null ? filter.hint : `${filter.hint}. ${inheritedWords(tag.source)}`;

  return <LocationLink aria-label={name} className={cn("tag-chip", tag.source !== null && "inherited")} href={filter.href} title={printable(name)}>
    <span className="tag-content"><span className="tag-key">{label}</span><span className="tag-value">{tag.value}</span>{tag.source !== null && <CornerLeftUp aria-hidden className="record-chip-mark" />}</span>
  </LocationLink>;
}

/** InheritedCaption names the path a block of inherited tags comes from, with a link to it. */
function InheritedCaption({ source, storage }: { source: string; storage: PathStorage }) {
  return <p className="record-source">
    <CornerLeftUp aria-hidden />
    <span>Inherited from <LocationLink href={storage.href(source)} title={printablePath(source || storage.name)}>{source ? middle(locationName(source, storage.name), 32) : "the root"}</LocationLink></span>
  </p>;
}

/**
 * AttributesPart is a path's own attributes, each shown by its key's unit and laid out by
 * recordLayout, the storage's header attributes first in their group. A flat section is one `dl`
 * of whole keys; otherwise the keys with no prefix are one `dl` and each prefix's group its own,
 * under its heading. A row sits beside its key, in one key column for its group as wide as its
 * longest key; a row whose value or key is long (isLong) stacks alone, key over value, in the
 * group's order. Its `description.` attributes are rows here too, though the description's byline
 * sums them up. On a page a section of more than FOLD_ABOVE rows shows its first FOLD_SHOWS and a
 * button that says how many more, and of which prefixes where every hidden row has one, which
 * opens the rest in place. Where the person may edit it, one Edit (or, while empty, "+ Add") swaps
 * the rows for the editor. With none and no edit rights it is left out.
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
  const headingID = useId();
  const listID = useId();
  const [all, setAll] = useState(false);
  const shown: ShownRow[] = Object.entries(attributes).map(([key, value]) => {
    const formatted = formatAttribute(key, value, links);
    // A link shortened in its middle is shortened again to fit a page's column on one line.
    const shortened = formatted.text.includes("…") && Boolean(formatted.href);
    const text = shortened && layout === "page" ? middle(formatted.text, 40) : formatted.text;
    const stringList = Array.isArray(value) && value.every((item): item is string => typeof item === "string") ? value : undefined;
    // A categorical value, a word or a short phrase shown as it is stored, filters as a tag chip does;
    // a number, a duration, a size or a date is a figure to read, and a long value is text to copy.
    const categorical = layout === "page" && !formatted.numeric && formatted.text === value && isCategorical(value);
    const filter = categorical ? valueFilter(storage, `@${key}`, value) : undefined;
    return {
      key,
      content: stringList
        ? <span title={formatted.title}>{stringList.length === 0 ? formatted.text : stringList.map((member, index) => {
          const itemFilter = layout === "page" && isCategorical(member) ? valueFilter(storage, `@${key}`, member) : undefined;
          return <Fragment key={member}>{index > 0 && ", "}{itemFilter ? <LocationLink aria-label={itemFilter.hint} className="record-filter" href={itemFilter.href} title={itemFilter.hint}>{breakable(member)}</LocationLink> : breakable(member)}</Fragment>;
        })}</span>
        : formatted.href ? <ValueLink value={{ ...formatted, text, title: `Open ${formatted.title ?? formatted.text}${formatted.external ? " in a new tab" : ""}` }}>{breakable(text)}</ValueLink>
        : filter ? <LocationLink aria-label={filter.hint} className="record-filter" href={filter.href} title={filter.hint}>{breakable(formatted.text)}</LocationLink>
        : <span title={formatted.title}>{breakable(formatted.text)}</span>,
      shortened,
      copy: typeof value === "string" ? value : formatted.text,
      mono: /(?:command|script)$/.test(key) || formatted.text.includes("\n"),
      text: formatted.text,
    };
  });
  const rows = recordLayout(shown, headerAttributes ?? []);
  if (rows.total === 0 && !canEdit) return null;

  const fold = foldLayout(rows);
  const folds = layout === "page" && fold.hidden > 0;
  const groups = folds && !all ? fold.groups : rows.groups;
  const label = (item: ShownRow, prefix?: string) => rows.flat || prefix === undefined ? item.key : shortKey(item.key);
  const row = (item: ShownRow, prefix?: string) => {
    const text = label(item, prefix);
    return <RecordRow key={item.key} label={rows.flat || prefix === undefined ? <WholeKey value={item.key} /> : text} long={isLong(item.text, text, layout)} row={item} />;
  };

  return <section aria-labelledby={headingID} className="record-section" data-reveal data-section="attributes">
    <div className="record-section-head">
      <h3 id={headingID}>Attributes{rows.total > 0 && <> <span className="record-tally">{rows.total.toLocaleString()}</span></>}</h3>
      {rows.total > 0 && edit.edit("Edit attributes")}
    </div>
    {edit.editing ? <AttributesField attributes={attributes} onClose={edit.close} path={path} storageID={storage.id} />
      : rows.total === 0 ? edit.canEdit ? edit.add("+ Add attribute") : <p className="secondary">No attributes.</p> : <>
        <div className="record-list" id={listID}>
          {rows.flat
            ? <dl className="record-rows">{groups.flatMap((group) => group.rows.map((item) => row(item)))}</dl>
            : groups.map((group) => group.prefix === undefined
              ? <dl className="record-rows" key="">{group.rows.map((item) => row(item))}</dl>
              : <RecordGroup key={group.prefix} prefix={group.prefix}>{group.rows.map((item) => row(item, group.prefix))}</RecordGroup>)}
        </div>
        {folds && <button
          aria-controls={listID}
          aria-expanded={all}
          aria-label={all ? "Show fewer attributes" : `Show ${fold.hidden} more attributes${fold.prefixes.length ? `, of ${fold.prefixes.join(", ")}` : ""}`}
          className="record-group-more"
          onClick={() => setAll(!all)}
          type="button"
        >{all ? "Show fewer" : `Show ${fold.hidden} more${fold.prefixes.length ? ` (${fold.prefixes.join(", ")})` : ""}`}</button>}
      </>}
  </section>;
}

/** RecordGroup is one prefix's rows under its heading, the prefix written once as it is typed: `nextflow.`. */
function RecordGroup({ children, prefix }: { children: ReactNode; prefix: string }) {
  const headingID = useId();
  return <div aria-labelledby={headingID} className="record-group" role="group">
    <h4 className="record-group-head" id={headingID}><code>{prefix}.</code></h4>
    <dl className="record-rows">{children}</dl>
  </div>;
}

/** WholeKey is a key as it is typed in the query bar, its prefix dim. */
function WholeKey({ value }: { value: string }) {
  const prefix = keyPrefix(value);
  return prefix === undefined ? value : <><span className="dim">{prefix}.</span>{value.slice(prefix.length + 1)}</>;
}

/**
 * RecordRow is one key and its value. The key keeps one line where it shares the row with its
 * value; its hover and a copy button give the whole key. A `long` row puts the key on its own
 * line and the value under it; a `long` value is clamped to three lines, with a copy button.
 */
function RecordRow({ label, long, row }: { label: ReactNode; long: boolean; row: ShownRow }) {
  return <div className="record-row" data-long={long || undefined} data-reveal>
    <dt title={row.key}><span className="record-key">{label}</span><CopySelector label={`Copy key ${row.key}`} value={row.key} /></dt>
    <dd>{long ? <LongValue name={`attribute ${row.key}`} row={row} /> : row.mono ? <span className="font-mono">{row.content}</span> : row.content}</dd>
  </div>;
}

function LongValue({ name, row }: { name: string; row: ShownRow }) {
  // A middle-shortened link keeps one line; anything else clamps to three.
  const clamp = useClamp(!row.shortened, { lines: 3, less: "Show less", more: "Show more", name });

  return <>
    <span className={cn(clamp.className, "record-long", row.mono && "font-mono", row.shortened && "record-shortened")} id={clamp.id} ref={clamp.ref}>{row.content}</span>
    {clamp.toggle}
    <CopySelector label={`Copy value of ${row.key}`} value={row.copy} />
  </>;
}

/**
 * breakable lets a value wrap after its separators (`/ : , _ .`) rather than inside a word; a dot
 * before a digit is a decimal point, which keeps its number whole. A value keeps its lines, and
 * is otherwise written as printable writes a name.
 */
function breakable(text: string) {
  return text.split("\n").map(printable).join("\n").split(/(?<=[/:,_]|\.(?!\d))/).flatMap((part, index) => index ? [<wbr key={index} />, part] : [part]);
}

/** inheritedWords name where an inherited tag comes from. */
function inheritedWords(source: string) {
  return `Inherited from ${source || "the root"}`;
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
