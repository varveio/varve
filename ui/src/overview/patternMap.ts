import type { components } from "../api/v1.gen";
import { amount, type Amount, type PatternGroup, patternGroups } from "./patternNotation";
import { templateParts } from "./patternTemplate";

/**
 * The patterns of a path as the Patterns tab lays them out: by the folder that holds them, each
 * folder with what it holds in all and what of it fits no pattern. The answer (`getPathPatterns`)
 * gives one flat list; everything here is read from its rows and its `immediate_folders`.
 */

type Summary = components["schemas"]["PathPatterns"];
type Row = components["schemas"]["PathPatternRow"];
export type Field = components["schemas"]["PathPatternField"];

/** Piece is a run of a pattern: text every file has, or a part that varies. A part spelled as an earlier one in every file is `same`. */
export type Piece = { text: string } | { field: Field; same: boolean };

/** Component is one name of a pattern's path, between two slashes. */
export type Component = Piece[];

/** PatternLine is one pattern, or the patterns of one name that differ only in their ending: the folder its files are in, and the shape of their names. */
export type PatternLine = {
  key: string;
  group: PatternGroup;
  name: Component;
  /** amount is what its files hold; share the estimated share of the path's files, in an estimate alone. */
  amount: Amount;
  share?: number;
};

/** PatternFolder is the lines whose files are in folders of one shape, `data/{sample}/alignment/` below its section. */
export type PatternFolder = { key: string; path: Component[]; lines: PatternLine[] };

/** PatternSection is one folder of the map. */
export type PatternSection = {
  key: string;
  /** name is the folder's name; undefined for the files directly in the place the map starts from. */
  name?: Component;
  /** folder is that name where it is one folder directly under the path, which the answer sizes. */
  folder?: string;
  total?: Amount;
  /** outside is the files the folder holds that fit none of the answer's patterns, where its total is known; their size is null where the answer does not give it. */
  outside?: Amount;
  folders: PatternFolder[];
  /** smaller are the lines that each hold under 1% of the path, folded away. */
  smaller: PatternFolder[];
  amount: Amount;
  share?: number;
};

/** PatternMap is the whole layout. `within` is the folders every pattern is in, which the sections stand below. */
export type PatternMap = {
  within: Component[];
  sections: PatternSection[];
  /** bare are the folders directly under the path that no pattern is in, largest first; undefined where the answer cannot say. */
  bare?: { name: string; amount: Amount }[];
  /** outside is what fits no pattern and is in none of the folders above; undefined in an estimate. */
  outside?: Amount;
};

const isText = (piece: Piece): piece is { text: string } => "text" in piece;

/** pathComponents splits a row's pattern into the components of its path, their text as the names have it. */
export function pathComponents(row: Row): Component[] {
  const path: Component[] = [[]];
  for (const part of templateParts(row.pattern)) {
    if ("placeholder" in part) {
      const field = row.fields[part.placeholder - 1];
      path.at(-1)!.push(field ? { field, same: field.same_as_field !== null } : { text: `{${part.placeholder}}` });
      continue;
    }
    part.text.split("/").forEach((run, index) => {
      if (index > 0) path.push([]);
      if (run) path.at(-1)!.push({ text: run });
    });
  }
  return path;
}

/**
 * shape is what two folder names must share to be drawn as one: the same text, and the same kind of
 * varying part in the same places. A short list of values is part of it, a range is not: two
 * patterns of the same folders rarely see the very same first and last number.
 */
function shape(component: Component): string {
  return JSON.stringify(component.map((piece) => {
    if (isText(piece)) return piece.text;
    const { distinct, fixed_width: width, max, min, name, top_values: top, type } = piece.field;
    if (min !== null && max !== null && (type === "counter" || type === "year" || type.startsWith("date"))) return [type, name, width];
    return [type, name, distinct, distinct !== null && distinct <= top.length ? top.map((value) => value.value).sort() : null];
  }));
}

/** widened is a folder name with each range made as wide as another of the same shape needs, so a merged name covers both. */
function widened(component: Component, other: Component): Component {
  return component.map((piece, index) => {
    const twin = other[index];
    if (isText(piece) || isText(twin)) return piece;
    const [a, b] = [piece.field, twin.field];
    if (a.min === null || a.max === null || b.min === null || b.max === null || a.min.length !== b.min.length || a.max.length !== b.max.length) return piece;
    if (b.min >= a.min && b.max <= a.max) return piece;
    return { ...piece, field: { ...a, min: b.min < a.min ? b.min : a.min, max: b.max > a.max ? b.max : a.max } };
  });
}

function add(left: Amount, right: Amount): Amount {
  return { files: left.files + right.files, bytes: left.bytes === null ? right.bytes : right.bytes === null ? left.bytes : left.bytes + right.bytes };
}

const sum = (parts: Amount[]) => parts.length === 0 ? { files: 0, bytes: 0 } : parts.reduce(add);

/** rest is what a total holds beyond a part of it, never below nothing. */
function rest(total: Amount, part: Amount): Amount {
  return { files: Math.max(0, total.files - part.files), bytes: total.bytes === null || part.bytes === null ? null : Math.max(0, total.bytes - part.bytes) };
}

/**
 * unmatchedIn is the files of one folder that no pattern holds. A Bucket folder's total is its files alone,
 * so what is left of it is theirs. On a Filesystem the total also holds the folders' own blocks
 * (`other_entries`), so their size is read where the answer gives it: the folder's `unexplained_bytes`, or
 * `outside_examples` when it names every one of them. Elsewhere it is null: what is left is not theirs alone.
 */
function unmatchedIn(report: Summary, folder: string, left: Amount, onDisk: boolean): Amount {
  if (!onDisk) return left;
  // The branches of an abstained answer are measured against one row at most, not against every pattern.
  const branch = report.abstained === false ? report.uncovered_branches.find((each) => each.name === folder) : undefined;
  if (branch) return { files: left.files, bytes: branch.unexplained_bytes };

  const examples = report.outside_examples.filter((file) => file.path?.startsWith(`${folder}/`));
  const named = examples.length === left.files && examples.every((file) => file.allocated_bytes !== null);
  return { files: left.files, bytes: named ? examples.reduce((bytes, file) => bytes + file.allocated_bytes!, 0) : null };
}

/**
 * unmatchedElsewhere is the files no pattern holds that are in none of the folders accounted for. A Filesystem's
 * folders hold their own blocks too, so there it is not outside less theirs: it is all of outside where they hold
 * none of its files, or the files directly in the path less what the patterns directly there hold (`own`).
 */
function unmatchedElsewhere(report: Summary, accounted: Amount[], own: Amount, onDisk: boolean): Amount {
  const outside = amount(report.outside, onDisk);
  const left = rest(outside, sum(accounted));
  if (!onDisk) return left;
  if (left.files === outside.files) return outside;

  const direct = rest(amount(report.direct, true), own);
  return direct.files === left.files ? direct : { files: left.files, bytes: null };
}

type Placed = { dir: Component[]; line: PatternLine };

/** placed reads one group of rows as a line and the folder it is in. The endings of a folded group are told apart, so its name leaves the ending out. */
function placed(group: PatternGroup, estimated: boolean): Placed {
  const row = group.rows[0];
  const suffix = group.members[0]?.suffix;
  let path: Component[];
  if (row.matched.file_count === 1 && row.examples.length === 1 && group.rows.length === 1) path = row.examples[0].split("/").map((text) => [{ text }]);
  else path = pathComponents(suffix && row.pattern.endsWith(suffix) ? { ...row, pattern: row.pattern.slice(0, -suffix.length) } : row);
  const share = estimated ? group.rows.reduce((total, each) => total + (each.estimated_file_share ?? 0), 0) : undefined;
  return { dir: path.slice(0, -1), line: { key: row.pattern, group, name: path.at(-1)!, amount: group.amount, share } };
}

/** bySize orders larger first: by bytes where both are known, else by files, and an estimate by its share. */
function bySize(left: { amount: Amount; share?: number }, right: { amount: Amount; share?: number }) {
  return (right.share ?? 0) - (left.share ?? 0) || (right.amount.bytes ?? 0) - (left.amount.bytes ?? 0) || right.amount.files - left.amount.files;
}

function byFolder(lines: Placed[], from: number): PatternFolder[] {
  const folders = new Map<string, PatternFolder>();
  for (const { dir, line } of lines) {
    const path = dir.slice(from);
    const key = path.map(shape).join("/");
    const folder = folders.get(key);
    if (!folder) {
      folders.set(key, { key, path, lines: [line] });
      continue;
    }
    folder.path = folder.path.map((component, index) => widened(component, path[index]));
    folder.lines.push(line);
  }
  return [...folders.values()];
}

/** patternMap lays out an answer. `onDisk` reads space on disk, a Filesystem's size, in place of lengths. */
export function patternMap(report: Summary, onDisk: boolean): PatternMap {
  const estimated = report.estimate !== undefined;
  const total = amount(report.subtree, onDisk);
  // A folded group whose first ending is no plain text is drawn a row a line: its name could not leave the ending out.
  const groups = patternGroups(report.rows, onDisk).flatMap((group) => group.members.length > 0 && !group.rows[0].pattern.endsWith(group.members[0].suffix)
    ? group.rows.map((row) => ({ title: row.pattern, amount: amount(row.matched, onDisk), rows: [row], members: [] })) : [group]);
  const lines = groups.map((group) => placed(group, estimated)).sort((left, right) => bySize(left.line, right.line));

  // The folders every pattern shares are said once, above the map.
  let depth = 0;
  while (lines.length > 0 && lines.every(({ dir }) => dir.length > depth && shape(dir[depth]) === shape(lines[0].dir[depth]))) depth++;
  // At the path itself one literal folder is a section, which the answer sizes, not a place above the map.
  if (lines.length > 0 && depth > 0 && lines[0].dir[0].every(isText)) depth = 0;
  // One pattern alone is its own whole path, with nothing to stand above it.
  const alone = lines.length === 1 && lines[0].dir.length > 0 && !lines[0].dir[0].every(isText);
  if (alone) depth = 0;
  const within = lines.length === 0 ? [] : lines.slice(1).reduce((path, { dir }) => path.map((component, index) => widened(component, dir[index])), lines[0].dir.slice(0, depth));

  const bySection = new Map<string, Placed[]>();
  for (const line of lines) {
    const key = line.dir.length > depth && !alone ? shape(line.dir[depth]) : "";
    bySection.set(key, [...(bySection.get(key) ?? []), line]);
  }

  const small = (line: PatternLine) => !estimated && line.amount.files * 100 < total.files && (line.amount.bytes ?? 0) * 100 < (total.bytes ?? 0);
  const sizes = new Map(report.immediate_folders.map((folder) => [folder.name, amount(folder.subtree, onDisk)]));
  const sections = [...bySection].map(([key, held]): PatternSection => {
    const name = key === "" ? undefined : held.slice(1).reduce((merged, { dir }) => widened(merged, dir[depth]), held[0].dir[depth]);
    const folder = depth === 0 && name?.every(isText) ? name.map((piece) => (piece as { text: string }).text).join("") : undefined;
    const whole = folder === undefined ? undefined : sizes.get(folder);
    const holds = sum(held.map(({ line }) => line.amount));
    const from = name ? depth + 1 : depth;
    // A section of small patterns alone shows them: folded, it would be a heading over nothing.
    const allSmall = held.every(({ line }) => small(line));
    return {
      key, name, folder, total: whole,
      outside: folder !== undefined && whole && !estimated ? unmatchedIn(report, folder, rest(whole, holds), onDisk) : undefined,
      folders: byFolder(held.filter(({ line }) => allSmall || !small(line)), from),
      smaller: byFolder(held.filter(({ line }) => !allSmall && small(line)), from),
      amount: holds,
      share: estimated ? held.reduce((share, { line }) => share + (line.share ?? 0), 0) : undefined,
    };
  });
  sections.sort((left, right) => estimated ? (right.share ?? 0) - (left.share ?? 0) : bySize({ amount: left.total ?? left.amount }, { amount: right.total ?? right.amount }));

  // Where a top folder's name varies, any folder can be one of its files' folders, so none is said to have no pattern.
  const named = depth === 0 && !alone && sections.every((section) => section.name === undefined || section.folder !== undefined);
  const holding = new Set(sections.map((section) => section.folder));
  const bare = named ? report.immediate_folders.filter((folder) => !holding.has(folder.name)).map((folder) => ({ name: folder.name, amount: amount(folder.subtree, onDisk) })).sort((left, right) => bySize({ amount: left.amount }, { amount: right.amount })) : undefined;
  const accounted = [...sections.flatMap((section) => section.outside ?? []), ...(bare ?? []).map((folder) => folder.amount)];
  const own = sum(sections.filter((section) => section.name === undefined).map((section) => section.amount));
  return { within, sections, bare, outside: estimated ? undefined : unmatchedElsewhere(report, accounted, own, onDisk) };
}

/** PartLabel is a varying part in a few characters: a short list, a range, or a value and how many others there are. */
export type PartLabel = { text: string; more?: string };

/** partLabel says what stands in a varying part as briefly as it can, always with a value that was seen where the answer names one. */
export function partLabel(field: Field): PartLabel {
  const { distinct, distinct_more_than: over, max, min, top_values: top, type, values } = field;
  if (type === "uuid") return { text: "uuid" };
  if (type === "relative_path") return { text: "any path" };
  const list = distinct !== null && distinct > 0 && distinct === top.length ? top.map((value) => value.value).sort((left, right) => left.localeCompare(right, "en", { numeric: true }))
    : distinct === null && over === null && values ? values : undefined;
  if (list && list.length <= 4 && list.join("").length <= 24 && list.every(Boolean)) return { text: list.join(" | ") };
  if (type.startsWith("hex")) return { text: "hash" };
  if (min !== null && max !== null && min !== max && min.length + max.length <= 40 && !["short_code", "categorical", "var"].includes(type)) return { text: `${min} – ${max}` };
  const count = over !== null ? `+${over.toLocaleString("en-US")} or more` : distinct !== null && distinct > 1 ? `+${(distinct - 1).toLocaleString("en-US")}` : undefined;
  if (top[0]?.value && top[0].value.length <= 28) return { text: top[0].value, more: count };
  return { text: type === "counter" ? "number" : type === "short_code" ? "code" : type.startsWith("date") || type.includes("time") ? "date" : "name", more: over !== null ? `>${over}` : distinct !== null ? `×${distinct}` : undefined };
}
