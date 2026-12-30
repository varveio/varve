import { Fragment, type ReactNode } from "react";
import { Skeleton } from "../components/ui/skeleton";
import type { StorageResource } from "../explorer/StorageExplorer";
import { pathSelector } from "../components/PathRowParts";
import { printablePath } from "../lib/printable";
import { rowAddress } from "../storage/addresses";
import { storageName } from "../storage/storageLabels";

/** ScopeWhere is the strip's first part: where the view looks, with the whole path in its title, and any control that changes it. */
export type ScopeWhere = { text: string; title?: string; control?: ReactNode };

/** locationWhere names a location: `In sigma/` for a folder, `In <storage>` at a root. */
export function locationWhere(kind: "filesystem" | "bucket", resource: StorageResource, relativePath: string): ScopeWhere {
  const title = printablePath(pathSelector(kind, rowAddress(resource, relativePath), relativePath, resource.id));
  if (!relativePath) return { text: `In ${storageName(resource)}`, title };
  return { text: `In ${printablePath(relativePath.replace(/\/$/, "").split("/").at(-1)!)}/`, title };
}

/** registeredCount says how many registered paths a list holds, `212 of 1,317` once a query narrows it. */
export function registeredCount(matched: number | undefined, all: number, narrowed: boolean) {
  const noun = all === 1 ? "registered path" : "registered paths";
  return narrowed && matched !== undefined ? `${matched.toLocaleString()} of ${all.toLocaleString()} ${noun}` : `${all.toLocaleString()} ${noun}`;
}

/**
 * ScopeStrip is the one line under a view's tabs that says where the view looks, what its rows
 * are and where its figures come from: `In sigma/ · 1,317 registered paths · from the record`.
 * A part not yet read is a skeleton; a part left null is not shown. While a new answer is asked,
 * the old one stays, dimmed (`stale`). It is a polite live region, so a new count is announced,
 * and its title is the whole sentence with the full path, as a narrow strip cuts its end. The
 * source's own title, `sourceTitle`, says more about where the figures come from.
 */
export function ScopeStrip({ source, sourceTitle, stale, what, where }: { source: string | null | undefined; sourceTitle?: string; stale?: boolean; what: string | null | undefined; where: ScopeWhere }) {
  const parts = [{ text: what, className: stale ? "scope-strip-stale" : undefined }, { text: source, title: sourceTitle }].filter((part) => part.text !== null);
  const title = [where.title ?? where.text, ...parts.flatMap((part) => part.text ?? [])].join(" · ");

  return <div className="scope-strip" data-testid="scope-strip" role="status" title={title}>
    <span>{where.text}</span>
    {where.control}
    {parts.map((part, index) => <Fragment key={index}>
      <span aria-hidden> · </span>
      {part.text === undefined ? <Skeleton className="scope-strip-skeleton" /> : <span className={part.className} title={part.title}>{part.text}</span>}
    </Fragment>)}
  </div>;
}
