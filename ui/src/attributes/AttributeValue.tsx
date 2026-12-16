import { ExternalLink } from "lucide-react";
import type { ReactNode } from "react";
import { LocationLink } from "../components/LocationLink";
import type { FormattedValue } from "./format";

/**
 * ValueLink shows a formatted value, as a link where it leads somewhere: off the site in a new
 * tab, or to a page here. `children`, where given, is the text as shown, such as one that may wrap
 * after its separators.
 */
export function ValueLink({ children, value }: { children?: ReactNode; value: FormattedValue }) {
  const text = children ?? value.text;
  if (!value.href) return <>{text}</>;
  if (!value.external) return <LocationLink href={value.href} title={value.title}>{text}</LocationLink>;
  return <a href={value.href} rel="noopener noreferrer nofollow" target="_blank" title={value.title}>{text}<ExternalLink aria-label="opens in a new tab" className="inline-link-icon" size={12} /></a>;
}
