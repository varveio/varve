import type { components } from "../api/v1.gen";

/**
 * The notation of `varve patterns`, made from the same answer (`getPathPatterns`) by the same
 * rules as the command's table (internal/pathsummary: render.go, output.go, as the command reads
 * the answer back in internal/cli/summary.go). A pattern's numbered placeholder is written as
 * what was seen there: `{hex}`, `{name · 18 values}`, `{map_a,map_b}`, `{001..030}`.
 */

type Summary = components["schemas"]["PathPatterns"];
type Row = components["schemas"]["PathPatternRow"];
type Field = components["schemas"]["PathPatternField"];
type WireMeasure = components["schemas"]["Measure"];

/** Amount is a count of files and their size as the table prints it; a null size is unknown. */
export type Amount = { files: number; bytes: number | null };

/** amount reads a measure by the size the table prints: space on disk on a Filesystem, length on a Bucket. */
export function amount(measure: WireMeasure, onDisk: boolean): Amount {
  return { files: measure.file_count ?? 0, bytes: onDisk ? measure.allocated_bytes : measure.size_bytes };
}

/** Subtract disjoint, counted parts of a Bucket. A zero sum can mean every remaining length is missing. */
export function bucketRemainder(total: WireMeasure, parts: WireMeasure[]): Amount {
  let files = total.file_count ?? 0;
  let bytes = total.size_bytes;
  let unsized = total.unsized_files;
  for (const part of parts) {
    files -= part.file_count ?? 0;
    if (bytes !== null) bytes -= part.size_bytes ?? 0;
    unsized -= part.unsized_files;
  }
  return { files, bytes: files > 0 && files === unsized ? null : bytes };
}

/** As in Measure, add the known sizes. A nonempty set with none recorded has no size. */
function sumAmounts(parts: Amount[]): Amount {
  let files = 0;
  let bytes: number | null = parts.length === 0 ? 0 : null;
  for (const part of parts) {
    files += part.files;
    if (part.bytes !== null) bytes = (bytes ?? 0) + part.bytes;
  }
  return { files, bytes };
}

/** filesText is a count of files: `1 file`, `2,402 files`. */
export function filesText(count: number) {
  return count === 1 ? "1 file" : `${count.toLocaleString("en-US")} files`;
}

/** sizeText writes a size in powers of 1024 with one decimal, as the command does: `105.8 GiB`. */
export function sizeText(bytes: number | null) {
  if (bytes === null || bytes < 0) return "unknown";
  if (bytes < 1024) return `${bytes} B`;

  const prefixes = "KMGTPE";
  let unit = 1024;
  let exponent = 0;
  while (exponent < prefixes.length - 1 && bytes >= unit * 1024) {
    unit *= 1024;
    exponent++;
  }
  let tenths = Math.floor((bytes * 10) / unit + 0.5);
  if (tenths === 10240) {
    tenths = 10;
    exponent++;
  }
  return `${Math.floor(tenths / 10).toLocaleString("en-US")}.${tenths % 10} ${prefixes[exponent]}iB`;
}

/** share is a whole percentage; one that rounds to 100% and is not all of it is `>99%`, one above nothing that rounds to 0% is `<1%`. */
export function share(part: number | null, whole: number | null) {
  if (part === null || whole === null || whole <= 0 || part < 0) return "n/a";

  const percent = Math.floor((100 * part) / whole + 0.5);
  if (part < whole && percent === 100) return ">99%";
  if (part > 0 && percent === 0) return "<1%";
  return `${percent}%`;
}

/** atLeast reports whether `part` is at least `whole`/`parts`, rounded up. */
function atLeast(part: number, whole: number, parts: number) {
  return part >= Math.floor(whole / parts) + Math.min(whole % parts, 1);
}

const knownBytes = (total: Amount) => total.bytes !== null && total.bytes > 0;

/** holdsOnePercent reports whether a part holds at least 1% of the files or of the bytes of `total`: the table prints it on a line of its own. */
function holdsOnePercent(part: Amount, total: Amount) {
  return atLeast(part.files, total.files, 100) || (knownBytes(total) && part.bytes !== null && atLeast(part.bytes, total.bytes!, 100));
}

const isDigits = (text: string) => /^[0-9]+$/.test(text);

/** compactTimestamp reads the compact spellings of a time, `20240101T1200Z`, `20240101-120000` and `20240101T120000Z`, as its parts. */
function compactTimestamp(text: string) {
  const match = /^(\d{4})(\d{2})(\d{2})T(\d{2})(\d{2})Z$/.exec(text) ?? /^(\d{4})(\d{2})(\d{2})-(\d{2})(\d{2})(\d{2})$/.exec(text) ?? /^(\d{4})(\d{2})(\d{2})T(\d{2})(\d{2})(\d{2})Z$/.exec(text);
  return match ? `${match[1]}-${match[2]}-${match[3]}T${match[4]}:${match[5]}:${match[6] ?? "00"}` : undefined;
}

function displayValue(field: Field, value: string) {
  if ((field.type === "iso_timestamp" || field.type === "local_timestamp") && value.length < 20) {
    const time = compactTimestamp(value);
    if (time) return field.type === "local_timestamp" ? time : `${time}Z`;
  }
  return value;
}

/** lessValue orders the values of a short list: numbers by value, then text. */
function lessValue(left: string, right: string) {
  const [leftDigits, rightDigits] = [isDigits(left), isDigits(right)];
  if (leftDigits !== rightDigits) return leftDigits ? -1 : 1;
  if (leftDigits) {
    const [a, b] = [left.replace(/^0+/, ""), right.replace(/^0+/, "")];
    if (a.length !== b.length) return a.length - b.length;
    if (a !== b) return a < b ? -1 : 1;
  }
  return left < right ? -1 : left > right ? 1 : 0;
}

const hasDetails = (field: Field) => field.distinct !== null || field.distinct_more_than !== null;
const moreThan = (field: Field) => field.distinct_more_than ?? 0;
const distinct = (field: Field) => field.distinct ?? 0;

/** shortList spells every value of a small vocabulary, `{a,b,c}`, or the one value alone; empty where it cannot. */
function shortList(field: Field) {
  if (distinct(field) === 0 || distinct(field) !== field.top_values.length) return "";

  const values: string[] = [];
  for (const { value } of field.top_values) {
    if (value === "" || /[,{} \t\r\n]/.test(value) || value.includes("..")) break;
    values.push(displayValue(field, value));
  }
  values.sort(lessValue);
  // Numbers and text together read as the command reads them, in byte order.
  if (values.length > 0 && isDigits(values[0]) && !isDigits(values[values.length - 1])) values.sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  const list = values.join(",");
  if (values.length === 1 && distinct(field) === 1 && list.length <= 32) return list;
  return values.length === distinct(field) && list.length <= 32 ? `{${list}}` : "";
}

/** observedValues is a complete short vocabulary, or how many values were seen. */
function observedValues(field: Field) {
  const list = shortList(field);
  if (list) return list;

  const label = field.name !== null ? "" : field.type === "short_code" ? "code · " : field.type === "hex_shard" ? "shard · " : field.type === "timestamp_text" ? "timestamp · "
    : field.type === "var" || field.type === "categorical" ? "name · " : "";
  if (moreThan(field) > 0) return `{${label}>${moreThan(field)} values}`;
  return distinct(field) === 1 ? `{${label}1 value}` : `{${label}${distinct(field)} values}`;
}

/** rangeQualifier follows a range whose ends alone do not say that every value between was seen. */
function rangeQualifier(field: Field) {
  if (!hasDetails(field)) return " · endpoints";
  if (distinct(field) > 4 || moreThan(field) > 0) {
    if (field.type === "counter" || field.type === "year") {
      if (field.range_status === "complete") return "";
    } else if (field.type !== "date_compact" && field.type !== "date_iso") {
      return "";
    }
  }
  if (moreThan(field) > 0) return ` · >${moreThan(field)} values`;
  return distinct(field) > 0 ? ` · ${distinct(field)} values` : " · endpoints";
}

/** fieldDisplay writes one varying part as the command does. A part with one short value is that value, without braces. */
export function fieldDisplay(field: Field): string {
  const known = hasDetails(field);
  const type: string = field.type;
  const ranged = field.min !== null && field.max !== null;
  if (type === "relative_path") {
    if (known && moreThan(field) > 0) return `{>${moreThan(field)} paths}`;
    if (known && distinct(field) === 1) return "{1 path}";
    return known && distinct(field) > 0 ? `{${distinct(field)} paths}` : "{path}";
  }
  if (type === "uuid") return "{id}";
  if (type === "hex_id" || (type === "hex_shard" && (!known || distinct(field) > 5 || moreThan(field) > 0))) return "{hex}";
  if (known && distinct(field) > 0 && (distinct(field) <= 4 || (distinct(field) === 5 && field.range_status === "incomplete"))) {
    const list = shortList(field);
    if (list) return list;
  }
  if (known && (field.name !== null || type === "categorical")) return observedValues(field);
  if (type === "short_code" && field.values && field.values.length > 0) return `{${field.values.join(",")}}`;
  if (type === "short_code") return known ? observedValues(field) : "{code}";
  if (ranged && type === "counter" && known && (field.fixed_width ?? 0) >= 12) {
    if (field.calendar_timestamp && field.min!.length === 14 && field.max!.length === 14) {
      const date = (text: string) => `${text.slice(0, 4)}-${text.slice(4, 6)}-${text.slice(6, 8)}T${text.slice(8, 10)}:${text.slice(10, 12)}:${text.slice(12)}`;
      return `{times ${date(field.min!)}..${date(field.max!)}${rangeQualifier(field)}}`;
    }
    return `{${field.fixed_width} digits}`;
  }
  const dated = type === "date_compact" || (type === "date_iso" && field.min?.length === 10 && field.max?.length === 10);
  if (ranged && (type === "counter" || type === "year" || type === "iso_timestamp" || type === "local_timestamp" || dated)) {
    return `{${displayValue(field, field.min!)}..${displayValue(field, field.max!)}${rangeQualifier(field)}}`;
  }
  if (known) return observedValues(field);
  if (type === "categorical" || type === "var") return "{name}";
  if (type === "timestamp_text") return "{timestamp}";
  return type === "" ? "{field}" : `{${type}}`;
}

/**
 * rowDisplay is a row's pattern with each numbered placeholder written as its field. A field
 * spelled as an earlier one in every file is `{=A}`, and that earlier one `{A=…}`.
 */
export function rowDisplay(row: Row): string {
  const same = (field: Field, index: number) => field.same_as_field !== null && field.same_as_field > 0 && field.same_as_field <= index ? field.same_as_field : undefined;
  const letters = new Map<number, string>();
  const referred = new Set(row.fields.flatMap((field, index) => same(field, index) ?? []));
  [...referred].sort((a, b) => a - b).forEach((placeholder, index) => letters.set(placeholder, String.fromCharCode(65 + index)));

  let rest = row.pattern;
  let shown = "";
  row.fields.forEach((field, index) => {
    const marker = `{${index + 1}}`;
    const at = rest.indexOf(marker);
    if (at < 0) return;

    shown += rest.slice(0, at);
    rest = rest.slice(at + marker.length);
    const earlier = same(field, index);
    if (earlier !== undefined) {
      shown += `{=${letters.get(earlier)}}`;
      return;
    }
    const value = fieldDisplay(field);
    const letter = letters.get(index + 1);
    shown += letter ? `{${letter}=${value.replace(/^\{/, "").replace(/\}$/, "")}}` : value;
  });
  return shown + rest;
}

function lexicalExt(leaf: string): string {
  const dot = leaf.lastIndexOf(".");
  if (dot <= 0 || dot + 1 >= leaf.length) return "";
  const ext = leaf.slice(dot + 1);
  return /^[a-z][A-Za-z0-9]*$/.test(ext) ? leaf.slice(dot) : "";
}

function allHaveDotPrefix(displays: string[], prefix: string): boolean {
  return displays.every((d) => d.length > prefix.length + 1 && d.startsWith(prefix) && d[prefix.length] === ".");
}

/**
 * groupFolded returns the shared stem prefix and per-member suffix labels for rows of one group,
 * mirroring Go's pathsummary.groupFolded, or undefined when the rows share no valid suffix stem.
 */
function groupFolded(members: Row[]): { prefix: string; suffixes: string[] } | undefined {
  if (members.length < 2) return undefined;
  const displays = members.map(rowDisplay);
  let prefix = "";
  for (const d of displays) {
    const slash = d.lastIndexOf("/");
    const [dir, leaf] = slash < 0 ? ["", d] : [d.slice(0, slash + 1), d.slice(slash + 1)];
    const ext = lexicalExt(leaf);
    if (!ext) continue;
    const stem = `${dir}${leaf.slice(0, leaf.length - ext.length)}`;
    if (!prefix || stem.length < prefix.length) prefix = stem;
  }
  if (!prefix) return undefined;
  while (!allHaveDotPrefix(displays, prefix)) {
    const dot = prefix.lastIndexOf(".");
    const bound = Math.max(prefix.lastIndexOf("/") + 1, prefix.lastIndexOf("}"));
    if (dot <= bound) break;
    prefix = prefix.slice(0, dot);
  }
  if (!allHaveDotPrefix(displays, prefix)) return undefined;
  return { prefix, suffixes: displays.map((d) => d.slice(prefix.length)) };
}

/** PatternMember is one row of a suffix group, by its ending. */
export type PatternMember = { suffix: string; amount: Amount };

/**
 * PatternGroup is one line of the patterns table: a row alone, or the rows of one `group` of the
 * answer, whose patterns differ only in an ending of the name.
 */
export type PatternGroup = { title: string; amount: Amount; rows: Row[]; members: PatternMember[] };

/** patternGroups gathers the answer's rows by their `group`, each group where its first row stands. */
export function patternGroups(rows: Row[], onDisk: boolean): PatternGroup[] {
  const byGroup = new Map<number, Row[]>();
  for (const row of rows) byGroup.set(row.group, [...(byGroup.get(row.group) ?? []), row]);

  return [...byGroup.values()].flatMap((members) => {
    const folded = groupFolded(members);
    if (folded) {
      return [{
        title: `per suffix: ${folded.prefix}{${folded.suffixes.join(",")}}`,
        amount: sumAmounts(members.map((row) => amount(row.matched, onDisk))),
        rows: members,
        members: members.map((row, index) => ({ suffix: folded.suffixes[index], amount: amount(row.matched, onDisk) })),
      }];
    }
    // Single rows, or legacy stored groups that share no suffix stem, render one line per row with its own measure.
    return members.map((row) => ({
      title: row.matched.file_count === 1 && row.examples.length === 1 ? row.examples[0] : rowDisplay(row),
      amount: amount(row.matched, onDisk),
      rows: [row],
      members: [],
    }));
  });
}

/** TitlePart is a run of a title: fixed text, or one brace, which the table tints. */
export type TitlePart = { text: string; brace: boolean };

/** titleParts splits a shown title into its fixed text and its braces. */
export function titleParts(title: string): TitlePart[] {
  const parts: TitlePart[] = [];
  let at = 0;
  for (const match of title.matchAll(/\{[^{}]*\}/g)) {
    if (match.index > at) parts.push({ text: title.slice(at, match.index), brace: false });
    parts.push({ text: match[0], brace: true });
    at = match.index + match[0].length;
  }
  if (at < title.length) parts.push({ text: title.slice(at), brace: false });
  return parts;
}

/**
 * plainWords says a cryptic pattern in a sentence, under its title: one that ends in a level of
 * too many different paths to spell out, `{name · 18 values}/{>256 paths}`. Any other title says
 * itself, and has none.
 */
export function plainWords(title: string): string | undefined {
  const braces = titleParts(title).filter((part) => part.brace).map((part) => part.text);
  const paths = /^\{(>?)(\d+) paths\}$/.exec(braces.at(-1) ?? "");
  if (!paths || !title.endsWith(braces.at(-1)!)) return undefined;

  const many = `${paths[1] ? "more than " : ""}${Number(paths[2]).toLocaleString("en-US")} different paths`;
  const names = /^\{(?:[^{}]* · )?(>?)(\d+) values?\}$/.exec(braces.at(-2) ?? "");
  const tail = paths[1] ? " — too varied to spell out" : "";
  if (!names || !title.endsWith(`${braces.at(-2)}/${braces.at(-1)}`)) return `${many.charAt(0).toUpperCase()}${many.slice(1)} at this level${tail}`;
  return `${names[1] ? "More than " : ""}${Number(names[2]).toLocaleString("en-US")} different names at this level, with ${many} across them${tail}`;
}

/** FieldLine is one varying part as `--fields` details it: its brace, its kind, how many values, and the commonest. */
export type FieldLine = { brace: string; kind: string; detail: string; values: { value: string; files: number }[] };

/** missingText is what a field's line says of the whole numbers of its range no file has: none, how many, some, or that they were not checked. */
function missingText(field: Field) {
  // The wire range counts consecutive integers, even across midnight or a new month.
  if (field.type === "date_compact" || field.calendar_timestamp) return "";
  switch (field.range_status) {
    case "complete": return ", none missing";
    case "incomplete": return field.missing_count ? `, ${field.missing_count.toLocaleString("en-US")} missing` : ", some missing";
    case "unchecked": return ", not checked for gaps";
    default: return "";
  }
}

/** fieldLines details the varying parts a row's title shows in braces, leaving out one spelled as an earlier part. */
export function fieldLines(row: Row): FieldLine[] {
  return row.fields.flatMap((field) => {
    const brace = fieldDisplay(field);
    if (field.same_as_field !== null || !brace.startsWith("{")) return [];

    const kind = field.type === "counter" ? "number" : field.type === "var" || field.type === "categorical" ? "name" : field.type.replaceAll("_", " ");
    if (!hasDetails(field)) return [{ brace, kind, detail: "no details", values: [] }];

    let detail = moreThan(field) > 0 ? `more than ${moreThan(field)} values` : distinct(field) === 1 ? "1 value" : `${distinct(field)} values`;
    if (field.min !== null && field.max !== null) detail += `, ${field.min}..${field.max}${missingText(field)}`;
    const files = row.matched.file_count ?? 0;
    const top = field.top_values;
    const even = top.length > 0 && moreThan(field) === 0 && distinct(field) > 0 && files % distinct(field) === 0 && files / distinct(field) === top[0].file_count
      && top.every((value) => value.file_count === top[0].file_count);
    if (even) return [{ brace, kind, detail: `${detail} · ${filesText(top[0].file_count)} each`, values: [] }];
    return [{ brace, kind, detail, values: top.map((value) => ({ value: value.value, files: value.file_count })) }];
  });
}

/** NamedFile is one file the answer names, with its size. */
export type NamedFile = { path: string; bytes: number };

/** PatternsView is the answer as its patterns: the lines printed, the smaller ones, and what lies outside them all. */
export type PatternsView = {
  view: "patterns";
  /** Every pattern of the answer, and what they hold together. */
  count: number;
  covered: Amount;
  sampled: number;
  shown: PatternGroup[];
  smaller: PatternGroup[];
  smallerAmount: Amount;
  /** morePast is the limit of patterns in one answer, when more exist than it holds. */
  morePast?: number;
  outside: Amount;
  outsideUnnamed: number;
  /** branches are the folders that hold the most of what is outside, each with those bytes. */
  branches: { name: string; bytes: number }[];
  /** dominant is the one file that holds more than half of the bytes. */
  dominant?: NamedFile;
  example?: string;
};

/**
 * FoldersView is the answer where the patterns do not sum the path up. The command then prints
 * the three largest patterns and the folders directly under the path; the page draws every pattern
 * and lists the folders under the card, so the view holds only what the card says.
 */
export type FoldersView = {
  view: "folders";
  /** found is how many patterns there are that do not sum the path up; 0 when none repeats. */
  found: number;
  covered: Amount;
  /** direct is what the files directly in the path hold; undefined where the answer does not list every folder, so it cannot say. */
  direct?: Amount;
  /** allDirect says every file is directly in the folder, in no folder under it. */
  allDirect: boolean;
  largest: NamedFile[];
};

/** SummaryView is what the command prints under its header for one answer. */
export type SummaryView = { total: Amount; onDisk: boolean } & ({ view: "empty" } | PatternsView | FoldersView);

/** MAX_PATTERN_ROWS is the most patterns one answer shows (`getPathPatterns`, *How the rows are made*). */
const MAX_PATTERN_ROWS = 15;

/** namedFiles are the files the answer names that have a name to show and a size above nothing: an empty placeholder is no largest file. */
function namedFiles(files: Summary["largest_files"], onDisk: boolean): NamedFile[] {
  return files.flatMap((file) => {
    const bytes = onDisk ? file.allocated_bytes : file.size_bytes;
    return file.path !== null && bytes !== null && bytes > 0 ? [{ path: file.path, bytes }] : [];
  });
}

/**
 * filesHoldBytes reports whether the files under the path hold bytes, or may where a size is
 * unknown: the path holds more of them than its other entries, the own blocks of a Filesystem's
 * folders, which a Bucket has none of (`patterns-report`, *Choose patterns or folders*).
 */
function filesHoldBytes(report: Summary, onDisk: boolean) {
  const bytes = (measure: WireMeasure | undefined) => (measure && (onDisk ? measure.allocated_bytes : measure.size_bytes)) ?? 0;
  const unknown = (measure: WireMeasure | undefined) => (measure && (onDisk ? measure.unmeasured_entries : measure.unsized_files)) ?? 0;
  const others = report.other_entries;
  return bytes(report.subtree) > bytes(others) || unknown(report.subtree) > unknown(others);
}

/**
 * summaryView decides what a summary shows, as the command does: the patterns, where those that
 * each hold 1% or more together hold at least half of the files and, where the files hold bytes,
 * a quarter of the bytes; otherwise the three largest patterns, the folders directly under the
 * path by size, the files directly in it and the largest files.
 */
export function summaryView(report: Summary, onDisk: boolean): SummaryView {
  const total = amount(report.subtree, onDisk);
  const covered = amount(report.covered, onDisk);
  const largest = namedFiles(report.largest_files, onDisk);
  const incomplete = report.coverage === "truncated";
  // The largest file as the answer names it, with or without a name: a smaller one is never taken for it.
  const first = report.largest_files[0];
  const top = first && largest[0]?.path === first.path ? largest[0] : undefined;
  const partial = (report.subtree.unsized_files ?? 0) > 0 || (report.subtree.unmeasured_entries ?? 0) > 0;
  const dominant = !incomplete && !partial && knownBytes(total) && top && top.bytes > total.bytes! - top.bytes ? top : undefined;
  if (total.files === 0) return { view: "empty", total, onDisk };

  const groups = patternGroups(report.rows, onDisk);
  const shown = groups.filter((group) => holdsOnePercent(group.amount, total));
  const smaller = groups.filter((group) => !shown.includes(group));
  const shownAmount = sumAmounts(shown.map((group) => group.amount));
  const sumsUp = atLeast(shownAmount.files, total.files, 2)
    && (!knownBytes(total) || !filesHoldBytes(report, onDisk) || (shownAmount.bytes !== null && atLeast(shownAmount.bytes, total.bytes!, 4)));

  if (!report.abstained && sumsUp) {
    return {
      view: "patterns", total, onDisk, dominant,
      count: groups.length,
      covered,
      sampled: report.sampled_file_count,
      shown,
      smaller,
      smallerAmount: sumAmounts(smaller.map((group) => group.amount)),
      morePast: report.caps.includes("model_limit") && groups.length >= MAX_PATTERN_ROWS ? MAX_PATTERN_ROWS : undefined,
      outside: amount(report.outside, onDisk),
      outsideUnnamed: report.outside_unnamed_count,
      branches: report.uncovered_branches.filter((branch) => branch.subtree.file_count !== 1).map((branch) => ({ name: branch.name, bytes: branch.unexplained_bytes })),
      example: shown[0]?.rows[0].examples[0],
    };
  }

  // On a Bucket the files directly in the path are those in no folder listed.
  const folders = report.immediate_folders;
  const direct = report.caps.includes("folder_limit") ? undefined : onDisk ? amount(report.direct, true)
    : bucketRemainder(report.subtree, folders.map((folder) => folder.subtree));

  return {
    view: "folders", total, onDisk,
    found: covered.files === 0 ? 0 : groups.length,
    covered,
    direct,
    allDirect: !incomplete && direct?.files === total.files && !folders.some((folder) => (folder.subtree.file_count ?? 0) > 0),
    largest: largest.slice(0, 2),
  };
}
