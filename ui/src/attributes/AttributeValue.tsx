import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ExternalLink } from "lucide-react";
import { Fragment, useEffect } from "react";
import { LocationLink } from "../components/LocationLink";
import { pathRecordQuery } from "../explorer/legacyRows";
import { factLabel, formatAttribute, headerFacts, headerSetting, type FormattedValue, type LinkResolver, useLinkResolver } from "./format";

/** ValueLink shows a formatted value, as a link where it leads somewhere: off the site in a new tab, or to a page here. */
export function ValueLink({ value }: { value: FormattedValue }) {
  if (!value.href) return <>{value.text}</>;
  if (!value.external) return <LocationLink href={value.href} title={value.title}>{value.text}</LocationLink>;
  return <a href={value.href} rel="noopener noreferrer nofollow" target="_blank" title={value.title}>{value.text}<ExternalLink aria-label="opens in a new tab" className="inline-link-icon" size={12} /></a>;
}

/**
 * HeaderFacts is the location header's line of up to four attributes of the path: those the
 * storage's root names in `ui.header-attributes`, else the status, durations, hours, sizes and
 * places among them. Each shows by its key's last part, the whole key in its title.
 */
export function HeaderFacts({ attributes, storageID }: { attributes: Record<string, unknown> | null | undefined; storageID: string }) {
  // The root's setting is read once for a path with attributes; this line does not keep it fresh.
  const queryClient = useQueryClient();
  const wanted = Object.keys(attributes ?? {}).length > 0;
  useEffect(() => { if (wanted) void queryClient.ensureQueryData(pathRecordQuery(storageID, "")).catch(() => undefined); }, [queryClient, storageID, wanted]);
  const root = useQuery({ ...pathRecordQuery(storageID, ""), enabled: false });
  const links: LinkResolver = useLinkResolver(storageID);
  if (!attributes || root.data === undefined && root.status !== "error") return null;
  const keys = headerFacts(attributes, headerSetting(root.data?.attributes));
  if (!keys.length) return null;

  return <p aria-label="Facts" className="header-line location-facts">
    {keys.map((key, index) => {
      const value = formatAttribute(key, attributes[key], links);
      return <Fragment key={key}>
        {index > 0 && <span aria-hidden> · </span>}
        <span title={key}><span className="header-fact-label">{factLabel(key)}</span> <span className="header-fact-value"><ValueLink value={value} /></span></span>
      </Fragment>;
    })}
  </p>;
}
