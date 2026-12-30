import { LocationLink } from "../components/LocationLink";
import { Fragment } from "react";
import { useHomeHref } from "../app/frame";
import { printable, printablePath } from "../lib/printable";

/** LocationSegmentPart is one piece of a segment that holds several links, such as a machine and the folders of a path. */
export type LocationSegmentPart = { href?: string; label: string };

/** LocationSegment is one step of the trail; with `parts` it is shown as those pieces, each its own link or text. */
export type LocationSegment = { href?: string; label: string; parts?: LocationSegmentPart[] };

/**
 * LocationBreadcrumb keeps each literal path segment and its direct-link target at the top of the
 * page, as printablePath writes it; the page's title copies its path, and the stable link is in Details. With `ancestors` the
 * segments are the places above the page, each a link: the title names the page itself, once.
 * Where home is the one storage (useHomeHref), the step to the whole record, which would only
 * open it again, is left out. With no segment it shows nothing.
 */
export function LocationBreadcrumb({ ancestors, segments: all }: { ancestors?: boolean; segments: LocationSegment[] }) {
  const segments = useHomeHref() === "/" ? all : all.filter((segment) => segment.href !== "/");
  if (segments.length === 0) return null;

  return <nav aria-label="Path location" className="location-breadcrumb"><ol>
    {segments.map((segment, index) => {
      const current = !ancestors && index === segments.length - 1;
      return <li key={`${segment.label}:${index}`}>
        {segment.parts
          ? <span aria-current={current ? "page" : undefined}>{segment.parts.map((part, at) => part.href ? <LocationLink href={part.href} key={at}>{printable(part.label)}</LocationLink> : <Fragment key={at}>{printable(part.label)}</Fragment>)}</span>
          : current || !segment.href ? <span aria-current={current ? "page" : undefined}>{printablePath(segment.label)}</span> : <LocationLink href={segment.href}>{printablePath(segment.label)}</LocationLink>}
        {!current && <span aria-hidden className="dim">/</span>}
      </li>;
    })}
  </ol></nav>;
}
