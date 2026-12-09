import { LocationLink } from "../components/LocationLink";
import { Check, Copy } from "lucide-react";
import { Fragment, useState } from "react";
import { useHomeHref } from "../app/frame";
import { Button } from "../components/ui/button";
import { copyText } from "../lib/clipboard";

/** LocationSegmentPart is one piece of a segment that holds several links, such as a machine and the folders of a path. */
export type LocationSegmentPart = { href?: string; label: string };

/** LocationSegment is one step of the trail; with `parts` it is shown as those pieces, each its own link or text. */
export type LocationSegment = { href?: string; label: string; parts?: LocationSegmentPart[] };

/**
 * LocationBreadcrumb keeps each literal path segment and its direct-link target at the top of the
 * page, with *Copy path* and nothing more; the stable link is in Details. Where home is the one
 * storage (useHomeHref), the step to the whole record, which would only open it again, is left out.
 */
export function LocationBreadcrumb({ copyValue, segments: all }: { copyValue?: string; segments: LocationSegment[] }) {
  const [copied, setCopied] = useState(false);
  const segments = useHomeHref() === "/" ? all : all.filter((segment) => segment.href !== "/");
  return <nav aria-label="Path location" className="location-breadcrumb"><ol>
    {segments.map((segment, index) => {
      const current = index === segments.length - 1;
      return <li key={`${segment.label}:${index}`}>
        {segment.parts
          ? <span aria-current={current ? "page" : undefined}>{segment.parts.map((part, at) => part.href ? <LocationLink href={part.href} key={at}>{part.label}</LocationLink> : <Fragment key={at}>{part.label}</Fragment>)}</span>
          : current || !segment.href ? <span aria-current={current ? "page" : undefined}>{segment.label}</span> : <LocationLink href={segment.href}>{segment.label}</LocationLink>}
        {!current && <span aria-hidden className="dim">/</span>}
        {current && copyValue && <Button variant="ghost" size="icon-xs" aria-label="Copy path" title={copied ? "Copied!" : `Copy ${copyValue}`} onClick={() => { void copyText(copyValue).then(() => { setCopied(true); window.setTimeout(() => setCopied(false), 1200); }, () => undefined); }}>{copied ? <Check /> : <Copy />}</Button>}
      </li>;
    })}
  </ol></nav>;
}
