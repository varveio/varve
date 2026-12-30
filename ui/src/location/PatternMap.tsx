import { ChevronRight, Folder } from "lucide-react";
import { Fragment, type ReactNode, useId, useState } from "react";
import type { components } from "../api/v1.gen";
import { vocabulary } from "../api/vocabulary.gen";
import { LocationLink } from "../components/LocationLink";
import { Popover, PopoverContent, PopoverTrigger } from "../components/ui/popover";
import { type Component, type Field, type PartLabel, partLabel, patternMap, type PatternFolder, type PatternLine, type PatternSection, type Piece } from "../overview/patternMap";
import { type Amount, fieldDisplay, fieldLines, filesText, rowDisplay } from "../overview/patternNotation";
import { printable, printablePart, printablePath } from "../lib/printable";
import { formatBytes, shareLabel } from "../paths/metrics";
import { bytesOf } from "../overview/cost";

type Summary = components["schemas"]["PathPatterns"];

/** BARE_SHOWN is how many folders without a pattern are named before the button for the rest. */
const BARE_SHOWN = 6;

/** UNSIZED is why unmatched files of a Filesystem folder have no size: its total also holds its folders' own blocks. */
const UNSIZED = "Not measured apart from the space the folders themselves take. Open the folder's own patterns for its size.";

/** partTitle says what a part's few characters mean. */
function partTitle({ more, text }: PartLabel) {
  if (more?.startsWith("+")) return `${text} and ${more.slice(1)} other values`;
  if (text.includes(" | ")) return `One of: ${text.replaceAll(" | ", ", ")}`;
  return text.includes(" – ") ? `Between ${text.replace(" – ", " and ")}, with possible gaps` : undefined;
}

/** Part is a varying part of a name, drawn as what stands there; one that repeats an earlier part says so. */
function Part({ field, repeated = false, same }: { field: Field; repeated?: boolean; same: boolean }) {
  const raw = partLabel(field);
  const label = { ...raw, text: printable(raw.text) };
  if (same) return <span className="pattern-part" data-same title={`Repeats an earlier part of the path: ${label.text}${label.more ? ` ${label.more}` : ""}`}>same</span>;
  return <span className="pattern-part" data-repeated={repeated || undefined} title={partTitle(label)}>{label.text}{label.more && <span className="pattern-more"> {label.more}</span>}</span>;
}

/** Pieces draws a run of a pattern. Parts that repeat earlier ones side by side are drawn once; `repeated` are the placeholders a line below repeats, marked while that line is pointed at. */
export function Pieces({ pieces, repeated }: { pieces: Piece[]; repeated?: Set<number> }) {
  return <>{pieces.map((piece, index) => {
    // A long name breaks at its dots, and inside a word only where nothing else fits.
    if ("text" in piece) return <Fragment key={index}>{piece.text.split(/(?=\.[^.])/).map((run, at) => <Fragment key={at}>{(at > 0 || (index > 0 && run.startsWith("."))) && <wbr />}{printable(run)}</Fragment>)}{piece.text.endsWith(".") && <wbr />}</Fragment>;
    const before = pieces[index - 1];
    if (piece.same && before && "field" in before && before.same) return null;
    return <Part field={piece.field} key={index} repeated={repeated?.has(piece.field.placeholder)} same={piece.same} />;
  })}</>;
}

/** repeatedBy are the placeholders that lines repeat later in their names. */
function repeatedBy(lines: PatternLine[]) {
  return new Set(lines.flatMap((line) => line.group.rows[0].fields.flatMap((field) => field.same_as_field ?? [])));
}

/** FolderPath draws folder names, each with its slash. */
function FolderPath({ path, repeated }: { path: Component[]; repeated?: Set<number> }) {
  return <>{path.map((component, index) => <Fragment key={index}><Pieces pieces={component} repeated={repeated} />/<wbr /></Fragment>)}</>;
}

/** aboutShare is an estimated share, `~41%`. */
export function aboutShare(value: number) {
  return value > 0 && value < 0.005 ? "<1%" : `~${Math.round(value * 100)}%`;
}

type Scale = {
  onDisk: boolean;
  estimated: boolean;
  /** by is what the bars measure: bytes, or files where no size is known. */
  by: "bytes" | "files" | "share";
  /** max is what a full bar holds: the largest folder of the map, so that its bars compare. */
  max: number;
};

type Sized = { amount: Amount; share?: number };

const measured = (part: Sized, by: Scale["by"]) => by === "share" ? part.share ?? 0 : by === "bytes" ? part.amount.bytes ?? 0 : part.amount.files;

/** Bar is a line's part of the largest folder; a folder's own bar sets what its patterns hold (`held`) apart from the rest of it. */
function Bar({ held, part, scale }: { held?: Sized; part: Sized; scale: Scale }) {
  const width = (of: Sized) => `${Math.min(100, (100 * measured(of, scale.by)) / (scale.max || 1))}%`;
  return <span aria-hidden className="pattern-bar" data-held={held ? "" : undefined}><span style={{ width: width(part) }} />{held && <span style={{ width: width(held) }} />}</span>;
}

/** Figures are a line's columns: its bar, its size and its files; an estimate has its share alone. */
function Figures({ held, part, scale, unsized }: { held?: Sized; part: Sized; scale: Scale; /** unsized says why the size is unknown, where it is. */ unsized?: string }) {
  return <>
    <Bar held={held} part={part} scale={scale} />
    {scale.estimated
      ? <span className="pattern-size">{aboutShare(part.share ?? 0)}<span className="visually-hidden"> of the files</span></span>
      : <><span className="pattern-size" title={part.amount.bytes === null ? unsized : undefined}>{formatBytes(part.amount.bytes, "unknown")}</span><span className="pattern-files">{part.amount.files.toLocaleString("en-US")}<span className="pattern-unit"> {part.amount.files === 1 ? "file" : "files"}</span></span></>}
  </>;
}

/** Values is what a pattern's varying parts hold, a line each: its kind, how many values and their range, and the commonest with their files. */
function Values({ line }: { line: PatternLine }) {
  const { group } = line;
  const row = group.rows[0];
  // Each part is named by the chip the line shows it as; one spelled as an earlier part is said once.
  const fields = fieldLines(row).map((detail) => ({ ...detail, kind: detail.kind.startsWith("date") ? "date" : detail.kind === "short code" ? "code" : detail.kind, detail: detail.detail.replace(/([^\s,]+)\.\.([^\s,]+)/, "$1 – $2").replace(/([\d,]+) missing(?=$|[:,])/, "$1 absent from the range") }));
  const varying = row.fields.filter((field) => field.same_as_field === null && fieldDisplay(field).startsWith("{"));
  if (fields.length === 0) return null;
  return <div className="pattern-values">
    <h4>What varies{group.members.length > 0 && <> in the <code>{group.members[0].suffix}</code> files</>}</h4>
    <dl>{fields.map((field, index) => <div key={index}>
      <dt title={field.detail.includes(", none missing") ? vocabulary["range-complete"].sentence : undefined}><Part field={varying[index]} same={false} /></dt>
      <dd><span className="pattern-kind">{field.kind}</span> {field.detail}</dd>
      <dd className="pattern-common">{field.values.map((value) => <span key={value.value} title={filesText(value.files)}><code>{printable(value.value)}</code> {value.files.toLocaleString("en-US")}</span>)}</dd>
    </div>)}</dl>
  </div>;
}

/** Example is a file of a pattern, its folder quieter than its name. */
function Example({ href, path }: { href: string; path: string }) {
  const slash = path.lastIndexOf("/") + 1;
  return <LocationLink href={href}><span>{printablePart(path, 0, slash)}</span>{printablePart(path, slash, path.length)}</LocationLink>;
}

function Line({ fileHref, line, scale }: { fileHref(path: string): string; line: PatternLine; scale: Scale }) {
  const [open, setOpen] = useState(false);
  const detailID = useId();
  const { group } = line;
  const examples = group.rows[0].examples.slice(0, 2);
  const title = printablePath(scale.estimated ? group.rows[0].pattern : rowDisplay(group.rows[0]));
  return <li className="pattern-line" data-open={open || undefined}>
    <button aria-controls={open ? detailID : undefined} aria-expanded={open} className="pattern-row" onClick={() => setOpen(!open)} type="button">
      <ChevronRight aria-hidden />
      <span className="pattern-name"><Pieces pieces={line.name} />{group.members.length > 0 && <span className="pattern-suffixes">{group.members.map((member) => <span key={member.suffix}>{member.suffix}</span>)}</span>}</span>
      <Figures part={line} scale={scale} />
    </button>
    {open && <div className="pattern-detail" id={detailID}>
      {examples.length > 0 && <div className="pattern-examples">
        <h4>{examples.length === 1 ? "Example" : "Examples"}</h4>
        <ul aria-label="Example files">{examples.map((example) => <li key={example}><Example href={fileHref(example)} path={example} /></li>)}</ul>
      </div>}
      {group.members.length > 0 && <div className="pattern-endings">
        <h4>Endings</h4>
        <ul>{group.members.map((member) => <li key={member.suffix}><code>{member.suffix}</code><span>{formatBytes(member.amount.bytes, "unknown")}</span><span>{filesText(member.amount.files)}</span></li>)}</ul>
      </div>}
      {scale.estimated ? <p className="pattern-aside">Which values vary, and how often, is not known from a sample.</p> : <Values line={line} />}
      <details className="pattern-whole"><summary>Pattern as the command prints it</summary><code>{title}</code></details>
    </div>}
  </li>;
}

function Folders({ fileHref, folders, scale }: { fileHref(path: string): string; folders: PatternFolder[]; scale: Scale }) {
  return <>{folders.map((folder) => <div className="pattern-folder" key={folder.key}>
    {folder.path.length > 0 && <p className="pattern-path"><FolderPath path={folder.path} repeated={repeatedBy(folder.lines)} /></p>}
    <ul>{folder.lines.map((line) => <Line fileHref={fileHref} key={line.key} line={line} scale={scale} />)}</ul>
  </div>)}</>;
}

function Section({ alone, fileHref, inside, patterns, scale, section }: {
  /** alone says it is the map's one section, whose heading would only repeat what stands above it. */
  alone: boolean;
  fileHref(path: string): string;
  /** inside addresses a folder on Inside, patterns on this tab. */
  inside(folder: string): string;
  patterns(folder: string): string;
  scale: Scale;
  section: PatternSection;
}) {
  const [smaller, setSmaller] = useState(false);
  const headingID = useId();
  const count = section.smaller.reduce((lines, folder) => lines + folder.lines.length, 0);
  const whole = { amount: section.total ?? section.amount, share: section.share };
  const left = section.outside && section.outside.files > 0 ? section.outside : undefined;
  const bareHead = alone && !section.name;
  return <section aria-label={bareHead ? "Files" : undefined} aria-labelledby={bareHead ? undefined : headingID} className="pattern-section">
    {!bareHead && <div className="pattern-head">
      <h3 id={headingID}><Folder aria-hidden />{section.folder !== undefined
        ? <LocationLink href={patterns(section.folder)} title="See this folder's own patterns">{printablePath(section.folder)}/</LocationLink>
        : section.name ? <span><Pieces pieces={section.name} />/</span> : <span className="pattern-here">Files directly here</span>}</h3>
      <Figures held={section.total && { amount: section.amount }} part={whole} scale={scale} />
    </div>}
    <Folders fileHref={fileHref} folders={section.folders} scale={scale} />
    {smaller && <Folders fileHref={fileHref} folders={section.smaller} scale={scale} />}
    {count > 0 && <button aria-expanded={smaller} className="pattern-toggle" onClick={() => setSmaller(!smaller)} type="button">{smaller ? "Hide" : "Show"} {count} smaller {count === 1 ? "pattern" : "patterns"}</button>}
    {left && section.folder !== undefined && <div className="pattern-left">
      <LocationLink href={inside(section.folder)} title="Browse this folder on Inside">Unmatched files</LocationLink>
      <Figures part={{ amount: left }} scale={scale} unsized={scale.onDisk ? UNSIZED : undefined} />
    </div>}
  </section>;
}

/**
 * PatternMap draws a path's patterns by the folder that holds them. A folder directly under the
 * path is given with all it holds, then each of its patterns, then its files that fit none, so the
 * parts of a folder add up to it, but for a Filesystem folder's own blocks; the folders no pattern is in follow.
 */
export function PatternMap({ fileHref, here, inside, onDisk, patterns, summary }: {
  fileHref(path: string): string;
  /** here is the path itself on Inside. */
  here: string;
  inside(folder: string): string;
  onDisk: boolean;
  patterns(folder: string): string;
  summary: Summary;
}): ReactNode {
  const [all, setAll] = useState(false);
  const map = patternMap(summary, onDisk);
  const total: Amount = { files: summary.subtree.file_count ?? 0, bytes: bytesOf(summary.subtree, onDisk ? "allocated" : "length") };
  const estimated = summary.estimate !== undefined;
  const by = estimated ? "share" : total.bytes ? "bytes" : "files";
  const bare = map.bare ?? [];
  // An estimate is a share of the whole, and its bars are too; a size is drawn beside the largest folder's.
  const max = estimated ? 1 : Math.max(...map.sections.map((section) => measured({ amount: section.total ?? section.amount, share: section.share }, by)), ...bare.map((folder) => measured(folder, by)));
  const scale: Scale = { by, estimated, max, onDisk };
  const shown = all ? bare : bare.slice(0, BARE_SHOWN);

  const lines = map.sections.flatMap((section) => [...section.folders, ...section.smaller]).flatMap((folder) => folder.lines);
  // Two of the folders a repeated one stands for, read from files of the patterns.
  const named = [...new Set(summary.rows.flatMap((row) => row.examples).map((example) => `${example.split("/").slice(0, map.within.length).join("/")}/`))].slice(0, 2);

  return <div className="pattern-map" data-estimated={estimated || undefined}>
    {map.within.length > 0 && <div className="pattern-within">
      <h3>Combined across every folder like <code><FolderPath path={map.within} repeated={repeatedBy(lines)} /></code></h3>
      {!estimated && <p>Each row adds up the matching files of all of them{named.length > 0 && <>, such as {named.map((name, index) => <Fragment key={name}>{index > 0 && " and "}<code>{name}</code></Fragment>)}</>}.</p>}
    </div>}
    <div className="pattern-columns">
      <span>{map.within.length > 0 ? "Repeated folder and file names" : "Folder and file names"} <Legend /></span>
      {estimated ? <><span /><span>Est. files</span></> : <><span title="Beside the largest folder here. In a folder's bar, the colored part is what its patterns match.">Relative size</span><span>{onDisk ? "On disk" : "Size"}</span><span>Files</span></>}
    </div>
    {map.sections.map((section) => <Section alone={map.sections.length === 1} fileHref={fileHref} inside={inside} key={section.key} patterns={patterns} scale={scale} section={section} />)}
    {bare.length > 0 && <section aria-label="Folders with no matches" className="pattern-section pattern-bare">
      <h3>Folders with no matches</h3>
      <ul>{shown.map((folder) => <li key={folder.name}>
        <LocationLink href={patterns(folder.name)}><Folder aria-hidden />{printablePath(folder.name)}/</LocationLink>
        {estimated ? <span className="pattern-files">{filesText(folder.amount.files)}</span> : <Figures part={{ amount: folder.amount }} scale={scale} />}
      </li>)}</ul>
      {bare.length > BARE_SHOWN && <button aria-expanded={all} className="pattern-toggle" onClick={() => setAll(!all)} type="button">{all ? "Show fewer" : `Show ${bare.length - BARE_SHOWN} more ${bare.length - BARE_SHOWN === 1 ? "folder" : "folders"}`}</button>}
    </section>}
    {map.outside && map.outside.files > 0 && <div className="pattern-section pattern-rest"><div className="pattern-left">
      <LocationLink href={here} title="Browse this folder on Inside">{map.sections.some((section) => section.outside) || bare.length > 0 ? "Other unmatched files" : "Unmatched files"}</LocationLink>
      <Figures part={{ amount: map.outside }} scale={scale} unsized={onDisk ? UNSIZED : undefined} />
    </div></div>}
  </div>;
}

/** Legend explains the few marks of a pattern, for a reader who has not met them. */
function Legend() {
  return <Popover>
    <PopoverTrigger className="pattern-key-trigger">How to read these</PopoverTrigger>
    <PopoverContent align="start" className="pattern-key"><dl>
      <div><dt><span className="pattern-part">A | B</span></dt><dd>one of these values</dd></div>
      <div><dt><span className="pattern-part">001 – 250</span></dt><dd>a value in this range, with possible gaps</dd></div>
      <div><dt><span className="pattern-part">abc<span className="pattern-more"> +25</span></span></dt><dd>this value, or one of 25 others</dd></div>
      <div><dt><span className="pattern-part" data-same>same</span></dt><dd>repeats a part from earlier in the path</dd></div>
      <div><dt><span className="pattern-suffixes"><span>.bam</span><span>.bam.bai</span></span></dt><dd>files with the same name and these endings</dd></div>
    </dl></PopoverContent>
  </Popover>;
}

/** Coverage is the head of the tab: how much of the path its patterns match, as a sentence and a bar, and where most of the rest is. */
export function Coverage({ branch, children, count, covered, onDisk, others, outside, total }: {
  /** branch is the folder that holds the most of what no pattern matches, and the way to its own patterns. */
  branch?: { name: string; bytes: number; href: string };
  /** children are notes on how the patterns were found. */
  children?: ReactNode;
  count: number;
  covered: Amount;
  onDisk: boolean;
  /** others is what a Filesystem's folders, links and other entries that are no files take on disk. */
  others?: Summary["other_entries"];
  /** outside is the files no pattern matches. */
  outside: Amount;
  total: Amount;
}) {
  const sized = covered.bytes !== null && total.bytes !== null && total.bytes > 0;
  const portion = sized ? covered.bytes! / total.bytes! : covered.files / (total.files || 1);
  const none: Amount = { files: outside.files, bytes: sized ? outside.bytes : null };
  const figures = (part: Amount) => `${part.bytes === null ? "" : `${formatBytes(part.bytes, "unknown")}${onDisk ? " on disk" : ""} · `}${filesText(part.files)}`;
  return <div className="pattern-coverage">
    <p className="pattern-lead">{count === 1 ? "1 pattern matches" : `${count} patterns match`} {sized && <><strong>{shareLabel(covered.bytes, total.bytes, "n/a")}</strong> of the size and </>}<strong>{shareLabel(covered.files, total.files, "n/a")}</strong> of the files</p>
    <span aria-hidden className="pattern-cover"><span style={{ width: `${portion * 100}%` }} /></span>
    <p className="pattern-legend">
      <span data-tone="held">Matched <b>{figures(covered)}</b></span>
      {none.files > 0 && <span data-tone="none">Unmatched <b>{figures(none)}</b>{branch && <span>{shareLabel(branch.bytes, none.bytes, "n/a")} of it in <LocationLink href={branch.href} title="See this folder's own patterns">{printablePath(branch.name)}/</LocationLink></span>}</span>}
      {onDisk && others && ((others.allocated_bytes ?? 0) > 0 || others.unmeasured_entries > 0) && <span data-tone="others">Folders and other entries <b>{formatBytes(others.allocated_bytes, "unknown")} on disk</b></span>}
    </p>
    {children}
  </div>;
}
