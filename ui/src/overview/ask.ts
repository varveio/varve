import type { PathQuery } from "../api/v1/query";
import { parseRecordSearch, parseSearch, type RecordSearch } from "../navigation";
import { type Field, parseColumns, validKey } from "../record/fields";
import { grouping } from "../record/group";
import { varveCommand } from "../lib/command";
import { insideFilter, type RecordFilters } from "../record/model";
import { tagField, tokenizeQuery } from "../record/query";
import { parseSort, type Sort, sortKey, sortOn } from "../record/sort";

/**
 * Ask this record answers a storage's pinned views in place, each as the question it asks. A
 * view's address is read strictly: where any of it is not understood, as an address in an older
 * form is not, the question has no answer here rather than a wrong one, and still opens. This
 * module alone reads a view's stored address; the rest of the Overview takes what it returns.
 */

/** ANSWER_ROWS is how many paths a list's answer shows. */
export const ANSWER_ROWS = 5;

/** ANSWER_GROUPS is how many values a grouping's answer shows. */
export const ANSWER_GROUPS = 6;

/** GroupOrder is what a grouping's values are ordered by, as the query and the command line name it. */
export type GroupOrder = "size" | "files" | "paths";

/**
 * Asked is a view read as a question of the registered paths: a list of the paths that match, in
 * an order, with the view's key columns; or the values of one tag key, the largest first.
 */
export type Asked =
  | { kind: "list"; search: RecordSearch; query: string; sort?: Sort; columns: Field[] }
  | { kind: "group"; search: RecordSearch; query: string; key: string; order: GroupOrder };

/** UNDERSTOOD are the parameters of a view's address this page reads; any other makes the view one it cannot answer. */
const UNDERSTOOD = new Set(["view", "q", "sort", "cols", "group", "across", "measure", "row"]);

/** OLD_SORT is an order as addresses once spelled it, `size-desc`, which now reads as a tag key. */
const OLD_SORT = /^(?:path|size|files|modified|registered|refreshed)-(?:asc|desc)$/;

/**
 * readView reads a view's address, the search string it stores, as a question, or as undefined
 * where it holds anything this page does not read exactly: a parameter it does not know, as the
 * older `t.KEY=`, `dt.KEY=` and `ahas=` are; a lens other than Registered paths; an order, column,
 * grouping or measure that does not parse; a measure the command line cannot total, an attribute's
 * or the cost; or a query that cannot be split. A grouping's second key, across the columns, is
 * left out of the answer, which totals the first.
 */
export function readView(address: string): Asked | undefined {
  const raw = parseSearch(address);
  if (Object.keys(raw).some((name) => !UNDERSTOOD.has(name))) return undefined;
  if (raw.view !== undefined && raw.view !== "paths") return undefined;

  const search = parseRecordSearch(raw);
  const query = search.q ?? "";
  if (raw.q !== undefined && raw.q.trim() && tokenizeQuery(query).problem) return undefined;
  if ((raw.group === undefined) !== (search.group === undefined) || (raw.across === undefined) !== (search.across === undefined)) return undefined;
  if ((raw.measure === undefined) !== (search.measure === undefined)) return undefined;

  // The Overview reads an inventory, so a grouping with no measure totals sizes, as its table does there.
  const group = grouping(search, true);
  if (group) {
    if (raw.sort !== undefined || raw.cols !== undefined) return undefined;
    const { kind } = group.measure;
    if (kind !== "size" && kind !== "files" && kind !== "paths") return undefined;
    return { kind: "group", search, query, key: group.rows, order: kind };
  }
  if (raw.measure !== undefined) return undefined;

  const sort = parseSort(raw.sort);
  if (raw.sort !== undefined && (!sort || OLD_SORT.test(raw.sort.replace(/^-/, "")))) return undefined;
  const tokens = raw.cols?.split(",") ?? [];
  if (!tokens.every((token) => /^[ta]:/.test(token) && validKey(token.slice(2)))) return undefined;

  return { kind: "list", search, query, sort, columns: parseColumns(raw.cols) };
}

/** ASK_VIEWS is the most pinned views Ask this record shows; the rest are behind a link to Registered paths. */
export const ASK_VIEWS = 8;

/**
 * viewSearch is where a view's address opens, understood or not: its search as the page reads it
 * today, on Registered paths unless it names another lens.
 */
export function viewSearch(address: string): RecordSearch {
  const search = parseRecordSearch(parseSearch(address));
  return { ...search, view: search.view ?? "paths" };
}

/** sortField is a sort's field as the query and `--sort` name it: a tag as its key, quoted where it is a built-in word, an attribute as `@KEY`. */
function sortField(sort: Sort) {
  return sortOn(sort.field) === "tag" ? tagField(sortKey(sort.field)) : sort.field;
}

/**
 * findCommand is the `varve find` command that gives a question's answer: the paths under
 * `target`, the location as the command line addresses it, that meet the query, in the view's
 * order, `--reverse` for a descending one, the first ANSWER_ROWS of them; or the values of the
 * grouping's key, in its order, the first ANSWER_GROUPS. It is written as every command the page
 * shows (varveCommand): each word quoted where a shell would read it otherwise, and the server
 * named where the page is not on this machine.
 */
export function findCommand(target: string, asked: Asked) {
  const words = ["find", target];
  if (asked.query) words.push("-q", asked.query);

  if (asked.kind === "group") {
    words.push("--group-by", asked.key);
    if (asked.order !== "size") words.push("--group-sort", asked.order);
    words.push("--group-limit", String(ANSWER_GROUPS));
    return varveCommand(words);
  }

  const { sort } = asked;
  if (sort && !(sort.field === "path" && sort.dir === "asc")) {
    words.push("--sort", sortField(sort));
    if (sort.dir === "desc") words.push("--reverse");
  }
  words.push("-L", String(ANSWER_ROWS));
  return varveCommand(words);
}

/**
 * answerQuery is the one read behind a question's answer (`queryPaths`), of the registered paths
 * inside `scope`: a list's first ANSWER_ROWS paths with the attributes its columns show, and how
 * many match; or a grouping's first ANSWER_GROUPS values and how many there are. It is
 * null where the scope matches nothing. `onDisk` orders a Filesystem's sizes by its space on disk,
 * as its list does.
 */
export function answerQuery(scope: RecordFilters, asked: Asked, onDisk: boolean): PathQuery | null {
  const filter = insideFilter({ ...scope, query: asked.query || undefined });
  if (!filter) return null;

  if (asked.kind === "group") return { filter, include: ["groups"], group_by: [asked.key], group_sort: asked.order, group_limit: ANSWER_GROUPS };

  const sort = asked.sort ?? { field: "path", dir: "asc" };
  const field = sort.field === "size" ? onDisk ? "on_disk" : "file_size" : sortField(sort);
  return { filter, sort: field, direction: sort.dir, item_attributes: asked.columns.filter((column) => column.kind === "attribute").map((column) => column.key), limit: ANSWER_ROWS };
}
