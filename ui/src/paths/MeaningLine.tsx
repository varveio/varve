import type { ReactNode } from "react";

/**
 * MeaningLine sets a location's description and its tags on one quiet line with a dot between
 * them. A long description wraps and the tags follow it; an open editor takes the line's width.
 */
export function MeaningLine({ description, tags }: { description: ReactNode; tags: ReactNode }) {
  return <div className="meaning-line">
    {description}
    <span aria-hidden className="meaning-separator">·</span>
    {tags}
  </div>;
}
