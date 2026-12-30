import { useCanEdit } from "../app/access";
import { CommandStrip } from "../components/CommandLine";
import { pathSelector } from "../components/PathRowParts";
import { registeredAutomatically, type PathRow } from "../explorer/legacyRows";
import type { StorageResource } from "../explorer/StorageExplorer";
import { varveCommand } from "../lib/command";
import { DescriptionField } from "../paths/DescriptionField";
import { DescriptionByline } from "../paths/PathRecord";
import { rowAddress } from "../storage/addresses";
import { RelatedPaths, useRelated } from "./RelatedPaths";

/**
 * RecordLead is what the record's owner wrote of a registered path, under its title and before
 * anything Varve works out of it: its description, three lines of it until "more", with the byline
 * its `description.` attributes give it (DescriptionByline), the paths its
 * attributes name, and, where the Registered panel is not beside it, the command that prints the record. One rule: what a person wrote
 * about a path comes before what is counted in it. A path with no description and no related
 * path has no lead; where the person may edit, the way to add a description stands in its place.
 */
export function RecordLead({ kind, listed, relativePath, resource, row }: {
  kind: "filesystem" | "bucket";
  /** listed says the storage has an inventory in use, which a related path is asked of. */
  listed: boolean;
  relativePath: string;
  resource: StorageResource;
  row: PathRow;
}) {
  const canEdit = useCanEdit();
  const related = useRelated(row.attributes, resource.id);
  const told = Boolean(row.description) || related.length > 0;
  if (!told && !canEdit) return null;

  return <section aria-label="About this path" className="record-lead">
    {(row.description || canEdit) && <DescriptionField byline={<DescriptionByline attributes={row.attributes} />} canEdit={canEdit} clamp={relativePath === "" ? true : 3} description={row.description} key={JSON.stringify([resource.id, relativePath, "description"])} path={relativePath} storageID={resource.id} />}
    <RelatedPaths attributes={row.attributes} listed={listed} storageID={resource.id} />
    {/* Where the Registered panel does not show beside the page, the command that prints the record closes this block, which is of that record. */}
    {told && <ShowCommand automatic={registeredAutomatically(row)} className="record-show-lead" kind={kind} relativePath={relativePath} resource={resource} />}
  </section>;
}

/**
 * ShowCommand is the strip of the command that prints a path's record, `varve show`: it stands
 * directly over or under what it prints, the Registered panel where that is docked and shows,
 * else the page's own lead. A storage's root has none: the command on its page is its listing's.
 * A folder an inventory analysis registered (`automatic`) is shown only with --include-automatic.
 */
export function ShowCommand({ automatic = false, className, kind, relativePath, resource }: { automatic?: boolean; className: string; kind: "filesystem" | "bucket"; relativePath: string; resource: StorageResource }) {
  if (relativePath === "") return null;

  const target = pathSelector(kind, rowAddress(resource, relativePath), relativePath, resource.id);
  return <CommandStrip className={`inside-command ${className}`} command={varveCommand(["show", ...(automatic ? ["--include-automatic"] : []), { value: target, missing: "TARGET" }])} />;
}
