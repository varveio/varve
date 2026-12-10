import { useQuery } from "@tanstack/react-query";
import { ArrowRight } from "lucide-react";
import { queryPaths } from "../api/v1/query";
import { LocationLink } from "../components/LocationLink";
import { CommandStrip } from "../components/CommandLine";
import { pathSelector, SizeText } from "../components/PathRowParts";
import { pathRecordQuery } from "../explorer/legacyRows";
import type { StorageResource } from "../explorer/StorageExplorer";
import { varveCommand } from "../lib/command";
import { recordHref, resourceHref } from "../navigation";
import { answerQuery, readView, viewSearch } from "../overview/ask";
import { formatBytes } from "../paths/metrics";
import { recordKeys } from "../record/reads";
import { linkAddress, rowAddress } from "../storage/addresses";
import type { PinnedView } from "../views/model";
import { FactsLine } from "./FactsLine";
import { RelatedPaths } from "./RelatedPaths";

/** VIEW_CARDS is how many saved views stand as small cards in one row; the others are one link away. */
const VIEW_CARDS = 3;

/**
 * SavedViews stands above a storage root's listing where the storage has pinned views, and is
 * nothing where it has none. One rule: the first view, where it is a list, is drawn as its first
 * result, one real path with its key facts and the first line of what the record says of it; the next few are small cards, each a
 * link to its view in Registered paths. A card reads nothing: it says the line its view stores.
 * The path's card reads the view's first row and that path's record, and no more.
 */
export function SavedViews({ base, kind, resource, views }: { base: string; kind: "filesystem" | "bucket"; resource: StorageResource; views: PinnedView[] }) {
  const first = views[0];
  const asked = first && readView(first.query);
  const listed = asked?.kind === "list" ? asked : undefined;
  const query = listed && answerQuery({ pathPrefix: "", storageIDs: [resource.id] }, listed, kind === "filesystem");
  const answer = useQuery({
    queryKey: [...recordKeys.all, "saved-view-first", query] as const,
    queryFn: ({ signal }) => queryPaths({ ...query!, limit: 1 }, signal),
    enabled: Boolean(query),
    staleTime: 60_000,
  });
  const path = answer.data?.items[0]?.path;
  const record = useQuery({ ...pathRecordQuery(resource.id, path ?? ""), enabled: path !== undefined });
  if (views.length === 0) return null;

  const row = record.data ?? undefined;
  const cards = (listed ? views.slice(1) : views).slice(0, VIEW_CARDS);
  const target = path !== undefined ? pathSelector(kind, rowAddress(resource, path), path, resource.id) : undefined;
  const command = target && varveCommand(["show", target]);
  const size = row && (kind === "filesystem" ? row.stats?.allocated_bytes ?? row.exact?.allocated_bytes : row.stats?.bytes ?? row.exact?.bytes);

  return <section aria-label="Saved views" className="saved-views">
    {listed && path !== undefined && row && <>
      <p className="saved-label">Saved view · <LocationLink href={recordHref(viewSearch(first.query), base)}>{first.title}</LocationLink></p>
      <article className="saved-path panel">
        <div className="saved-path-head">
          <LocationLink className="saved-path-link font-mono" href={resourceHref(kind, linkAddress(resource, path), path)}>{path}</LocationLink>
          <span className="saved-path-figures">{size != null && <SizeText value={formatBytes(size)} />}{row.stats?.count != null && <>{size != null && " · "}{row.stats.count.toLocaleString()} {row.stats.count === 1 ? "file" : "files"}</>}</span>
        </div>
        <FactsLine attributes={row.attributes} limit={4} storageID={resource.id} />
        {row.description && <p className="saved-path-description" title={row.description}>{row.description}</p>}
        <div className="saved-path-foot">
          <RelatedPaths attributes={row.attributes} bare listed={Boolean(resource.inventory_id)} storageID={resource.id} />
          {command && <CommandStrip className="record-command" command={command} />}
        </div>
      </article>
    </>}
    {cards.length > 0 && <>
      <div className="saved-heading">
        <h2>Saved views</h2>
        <LocationLink href={recordHref({ view: "paths" }, base)}>All {views.length.toLocaleString()} saved views →</LocationLink>
      </div>
      <ul className="saved-cards">
        {cards.map((view) => <li key={view.slug}>
          <LocationLink className="saved-card panel" href={recordHref(viewSearch(view.query), base)}>
            <span className="saved-card-text">
              <span className="saved-card-title">{view.title || view.question}</span>
              {view.answer && <span className="saved-card-answer">{view.answer}</span>}
            </span>
            <ArrowRight aria-hidden />
          </LocationLink>
        </li>)}
      </ul>
    </>}
  </section>;
}
