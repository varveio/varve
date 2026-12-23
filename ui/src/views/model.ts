import { useQuery } from "@tanstack/react-query";
import { headerSetting, keyListSetting } from "../attributes/format";
import { pathRecordQuery } from "../explorer/legacyRows";
import { parseRecordSearch, parseSearch } from "../navigation";
import { keyLeaf, parseColumns } from "../record/fields";
import { grouping, groupingLabel } from "../record/group";
import { tokenLabel } from "../record/pills";
import { tokenizeQuery } from "../record/query";
import { parseSort, sortKey, sortOn } from "../record/sort";

/**
 * A storage's display settings are attributes on its root path, so they live in the record, are
 * shared by everyone who opens it, and can be written from the CLI:
 * - `ui.view.<slug>` is a saved view, a JSON string `{"title", "note"?, "order"?, "query"}` whose
 *   query is the Paths or Overview URL's search string without its `?`, and whose number `order`
 *   places it among the others; it may also hold `question`, the view asked in plain words, and
 *   `answer`, one line that answers it for the whole storage, which the view's card shows;
 * - `ui.featured-tags` and `ui.header-attributes` are JSON arrays of keys.
 * The UI hides `ui.` keys everywhere else.
 */

/** VIEW_PREFIX leads the key of each saved view. */
export const VIEW_PREFIX = "ui.view.";

/** VIEW_QUERY_MAX is the longest query a view keeps, in bytes. */
export const VIEW_QUERY_MAX = 8192;

/** SavedView is one view saved on a storage. */
export type SavedView = { slug: string; title: string; note?: string; order?: number; query: string; question?: string; answer?: string };

/**
 * savedViews reads the views on a storage root's attributes in the owner's order: those with an
 * `order` by it, then the rest, each by title. A malformed view is left out. Its slug takes the
 * characters of any key: lowercase letters, digits, `.`, `_` and `-`.
 */
export function savedViews(attributes: Record<string, unknown> | null | undefined): SavedView[] {
  const views: SavedView[] = [];
  for (const [key, value] of Object.entries(attributes ?? {})) {
    const slug = key.slice(VIEW_PREFIX.length);
    if (!key.startsWith(VIEW_PREFIX) || !/^[a-z0-9._-]+$/.test(slug) || typeof value !== "string") continue;
    try {
      const view: unknown = JSON.parse(value);
      if (!view || typeof view !== "object") continue;
      const { title, note, order, query, question, answer } = view as Record<string, unknown>;
      const line = (name: string, value: unknown) => typeof value === "string" && value.trim() ? { [name]: value } : {};
      if (typeof title !== "string" || !title.trim() || typeof query !== "string" || query.startsWith("?") || new Blob([query]).size > VIEW_QUERY_MAX) continue;
      views.push({ slug, title, query, ...line("note", note), ...(typeof order === "number" && Number.isFinite(order) ? { order } : {}), ...line("question", question), ...line("answer", answer) });
    } catch {
      // A value that is not a view is someone else's attribute.
    }
  }
  return views.sort((left, right) => (left.order ?? Infinity) - (right.order ?? Infinity) || left.title.localeCompare(right.title));
}

/** viewAttribute is the attribute that stores a view. */
export function viewAttribute(view: SavedView): Record<string, string> {
  return { [`${VIEW_PREFIX}${view.slug}`]: JSON.stringify({ title: view.title, ...(view.note ? { note: view.note } : {}), ...(view.order !== undefined ? { order: view.order } : {}), query: view.query, ...(view.question ? { question: view.question } : {}), ...(view.answer ? { answer: view.answer } : {}) }) };
}

/** viewKeys is the slug of every `ui.view.` key on a storage root, a view or not, which a new view must not take. */
export function viewKeys(attributes: Record<string, unknown> | null | undefined) {
  return Object.keys(attributes ?? {}).filter((key) => key.startsWith(VIEW_PREFIX)).map((key) => key.slice(VIEW_PREFIX.length));
}

/** viewSlug names a new view from its title, unlike any of `taken`: `Failed runs` → `failed-runs`. */
export function viewSlug(title: string, taken: string[]) {
  const base = title.toLowerCase().normalize("NFKD").replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 48).replace(/-+$/, "") || "view";
  let slug = base;
  for (let index = 2; taken.includes(slug); index++) slug = `${base}-${index}`;
  return slug;
}

/**
 * useStorageDisplay reads a storage's display settings from its root path. `registered` is false
 * when the root is not registered, so there is nowhere to keep them yet, and undefined while read.
 */
export function useStorageDisplay(storageID: string | undefined) {
  // Another part of the page usually reads the root too; a minute-old read does not ask again.
  const root = useQuery({ ...pathRecordQuery(storageID ?? "", ""), enabled: Boolean(storageID), staleTime: 60_000 });
  const attributes = root.data?.registered ? root.data.attributes : undefined;
  return {
    registered: root.isSuccess ? Boolean(root.data?.registered) : undefined,
    /** Whether the root's read has answered, or failed. */
    settled: root.isSuccess || root.isError,
    views: savedViews(attributes),
    /** The slugs a new view must not take: every `ui.view.` key, including a malformed view's. */
    takenSlugs: viewKeys(attributes),
    featuredTags: keyListSetting(attributes, "ui.featured-tags") ?? [],
    /** The attributes that lead a path's record, `ui.header-attributes`, where the storage sets them. */
    headerAttributes: headerSetting(attributes),
  };
}

const VIEW_TABS = { paths: "Registered paths", files: "Inside", patterns: "Patterns", overview: "Overview" } as const;

/**
 * viewSummary says what a view's address shows, a label and its value each: its tab, its tab's
 * filter's items, the Overview's files query on the Overview, its grouping, whether it is nested,
 * its order, its key columns and its value row's key. A view that sets none of them is the
 * storage's page as it opens.
 */
export function viewSummary(query: string): [string, string][] {
  const search = parseRecordSearch(parseSearch(query));
  const text = (search.view === "overview" ? search["o.q"] : search.q) ?? "";
  const filter = tokenizeQuery(text).tokens.map((token) => tokenLabel(text, token)).join(" · ");
  const group = grouping(search, false);
  const sort = parseSort(search.sort);
  const sortName = sort && (sortOn(sort.field) === "builtin" ? sort.field[0].toUpperCase() + sort.field.slice(1) : keyLeaf(sortKey(sort.field)));
  const columns = parseColumns(search.cols).map((field) => keyLeaf(field.key)).join(", ");
  const lines: [string, string | false | undefined | null][] = [
    ["View", search.view && search.view in VIEW_TABS && VIEW_TABS[search.view as keyof typeof VIEW_TABS]],
    ["Filter", filter],
    ["Group", group && groupingLabel(group)],
    ["Show", search.nest && "Nested"],
    ["Sort", sort && `${sortName} ${sort.dir === "asc" ? "↑" : "↓"}`],
    ["Columns", columns],
    ["Row", search.row],
  ];
  const set = lines.filter((line): line is [string, string] => Boolean(line[1]));
  return set.length ? set : [["View", "This storage's page as it opens"]];
}
