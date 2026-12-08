import { useQuery } from "@tanstack/react-query";
import { keyListSetting } from "../attributes/format";
import { pathRecordQuery } from "../explorer/legacyRows";

/**
 * A storage's display settings are attributes on its root path, so they live in the record, are
 * shared by everyone who opens it, and can be written from the CLI:
 * - `ui.view.<slug>` is a pinned view, a JSON string `{"title", "note"?, "order"?, "query"}` whose
 *   query is the Paths or Overview URL's search string without its `?`, and whose number `order`
 *   places it among the others;
 * - `ui.featured-tags` and `ui.header-attributes` are JSON arrays of keys.
 * The UI hides `ui.` keys everywhere else.
 */

/** VIEW_PREFIX leads the key of each pinned view. */
export const VIEW_PREFIX = "ui.view.";

/** VIEW_QUERY_MAX is the longest query a view keeps, in bytes. */
export const VIEW_QUERY_MAX = 2048;

/** PinnedView is one view pinned on a storage. */
export type PinnedView = { slug: string; title: string; note?: string; order?: number; query: string };

/**
 * pinnedViews reads the views on a storage root's attributes in the owner's order: those with an
 * `order` by it, then the rest, each by title. A malformed view is left out. Its slug takes the
 * characters of any key: lowercase letters, digits, `.`, `_` and `-`.
 */
export function pinnedViews(attributes: Record<string, unknown> | null | undefined): PinnedView[] {
  const views: PinnedView[] = [];
  for (const [key, value] of Object.entries(attributes ?? {})) {
    const slug = key.slice(VIEW_PREFIX.length);
    if (!key.startsWith(VIEW_PREFIX) || !/^[a-z0-9._-]+$/.test(slug) || typeof value !== "string") continue;
    try {
      const view: unknown = JSON.parse(value);
      if (!view || typeof view !== "object") continue;
      const { title, note, order, query } = view as Record<string, unknown>;
      if (typeof title !== "string" || !title.trim() || typeof query !== "string" || query.startsWith("?") || new Blob([query]).size > VIEW_QUERY_MAX) continue;
      views.push({ slug, title, query, ...(typeof note === "string" && note.trim() ? { note } : {}), ...(typeof order === "number" && Number.isFinite(order) ? { order } : {}) });
    } catch {
      // A value that is not a view is someone else's attribute.
    }
  }
  return views.sort((left, right) => (left.order ?? Infinity) - (right.order ?? Infinity) || left.title.localeCompare(right.title));
}

/** viewAttribute is the attribute that stores a view. */
export function viewAttribute(view: PinnedView): Record<string, string> {
  return { [`${VIEW_PREFIX}${view.slug}`]: JSON.stringify({ title: view.title, ...(view.note ? { note: view.note } : {}), ...(view.order !== undefined ? { order: view.order } : {}), query: view.query }) };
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
    views: pinnedViews(attributes),
    /** The slugs a new view must not take: every `ui.view.` key, including a malformed view's. */
    takenSlugs: viewKeys(attributes),
    featuredTags: keyListSetting(attributes, "ui.featured-tags") ?? [],
  };
}
