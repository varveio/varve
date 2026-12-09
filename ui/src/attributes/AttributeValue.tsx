import { ExternalLink } from "lucide-react";
import { LocationLink } from "../components/LocationLink";
import type { FormattedValue } from "./format";

/** ValueLink shows a formatted value, as a link where it leads somewhere: off the site in a new tab, or to a page here. */
export function ValueLink({ value }: { value: FormattedValue }) {
  if (!value.href) return <>{value.text}</>;
  if (!value.external) return <LocationLink href={value.href} title={value.title}>{value.text}</LocationLink>;
  return <a href={value.href} rel="noopener noreferrer nofollow" target="_blank" title={value.title}>{value.text}<ExternalLink aria-label="opens in a new tab" className="inline-link-icon" size={12} /></a>;
}
