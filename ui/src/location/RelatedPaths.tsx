import { useQueries } from "@tanstack/react-query";
import { ArrowRight, CircleAlert, Link2 } from "lucide-react";
import { listsNothing, usageQuery } from "../api/v1/usage";
import { formatAttribute, useLinkResolver } from "../attributes/format";
import { LocationLink } from "../components/LocationLink";
import { MiddleText } from "../components/MiddleText";
import { formatBytes } from "../paths/metrics";
import { isReservedKey } from "../record/keyOrder";

/** WORDS spells out the suffixes a key abbreviates. */
const WORDS: Record<string, string> = { dir: "directory", dirs: "directories" };

/** relatedLabel reads an attribute's key as words: `error.task-dir` is "Error task directory". */
export function relatedLabel(key: string) {
  const words = key.split(/[.\-_]+/).filter(Boolean).map((word) => WORDS[word] ?? word).join(" ");
  return words.charAt(0).toUpperCase() + words.slice(1);
}

/** useRelated are a path's attributes that name another place in the record, each with where it leads; `path` where that is a path of this storage. */
export function useRelated(attributes: Record<string, unknown> | null | undefined, storageID: string) {
  const links = useLinkResolver(storageID);
  return Object.entries(attributes ?? {}).flatMap(([key, value]) => {
    if (isReservedKey(key)) return [];
    const formatted = formatAttribute(key, value, links);
    // A value that is a path of this storage, plain or as a storage URL of this same storage, can
    // be asked of its inventory; a URL of another storage stays a link, unasked.
    const path = typeof value !== "string" || formatted.href === undefined ? undefined : links.path?.(value) === formatted.href ? value : links.ownPath?.(value);
    return formatted.href && !formatted.external ? [{ key, path, ...formatted }] : [];
  });
}

/** PATH_TAIL is how much of a related path's end always shows: its own name. */
const PATH_TAIL = 12;

/**
 * LISTED_CHECKS is the most related paths asked of the inventory, one usage read each; a path has
 * a few, and one past this many stays a link, unasked.
 */
const LISTED_CHECKS = 16;

/**
 * RelatedPaths lists, under a path's description, its attributes that name another place in the
 * record: a path of this storage, or a storage URL of a storage here. Each is one compact row, a
 * link to that place under its key read as words; a key of the `error` prefix is marked as one.
 * Where the storage has an inventory in use (`listed`), the first few that are paths of this
 * storage are asked of it, and one it does not list says so in place of leading there.
 * Any such attribute is listed; with none, nothing is shown.
 */
export function RelatedPaths({ attributes, bare = false, listed = false, storageID }: {
  attributes?: Record<string, unknown> | null;
  /** bare leaves the heading out, where the rows stand in a card that names them. */
  bare?: boolean;
  listed?: boolean;
  storageID: string;
}) {
  const related = useRelated(attributes, storageID);
  const asked = related.flatMap((item) => item.path === undefined ? [] : [item.path]).slice(0, LISTED_CHECKS);
  // An answer is kept while the inventory in use stays: a change of it, or a refresh, marks every usage read old.
  const reads = useQueries({ queries: asked.map((path) => ({ ...usageQuery(storageID, path), enabled: listed, staleTime: Infinity })) });
  const gone = new Set(asked.filter((_, index) => reads[index].data !== undefined && listsNothing(reads[index].data)));
  // What the inventory counts under a related path, said beside it where it answered.
  const sizes = new Map(asked.flatMap((path, index) => { const bytes = reads[index].data?.subtree?.size_bytes; return bytes != null && !gone.has(path) ? [[path, bytes] as const] : []; }));
  if (related.length === 0) return null;

  return <section aria-label="Related paths" className="related">
    {!bare && <h3 className="related-title">Related paths <span className="record-tally">{related.length}</span></h3>}
    <ul className="related-list">
      {related.map((item) => {
        const error = item.key.startsWith("error.");
        const body = <>
          <span aria-hidden className="related-icon">{error ? <CircleAlert /> : <Link2 />}</span>
          <span className="related-text">
            <span className="related-label">{relatedLabel(item.key)}{item.path !== undefined && sizes.has(item.path) && <span className="related-size"> · {formatBytes(sizes.get(item.path)!)}</span>}</span>
            <span className="related-link font-mono"><ArrowRight aria-hidden className="related-arrow" /><MiddleText tail={PATH_TAIL} text={item.path ?? item.text} /></span>
          </span>
        </>;
        return <li key={item.key}>
          {item.path !== undefined && gone.has(item.path)
            ? <span className="related-row" data-gone data-kind={error ? "error" : undefined} title={`${item.title ?? item.text} (${item.key}) is not in the inventory in use: it may have been deleted since`}>{body}<span className="related-gone">not in this inventory</span></span>
            : <LocationLink className="related-row" data-kind={error ? "error" : undefined} href={item.href!} title={`Open ${item.title ?? item.text} (${item.key})`}>{body}</LocationLink>}
        </li>;
      })}
    </ul>
  </section>;
}
