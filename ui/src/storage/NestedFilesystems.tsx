import { Fragment, useState } from "react";
import { queryOptions, useIsMutating, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getPath, pathKeys, updatePath } from "../api/v1/paths";
import { APIFailure } from "../api/v1/request";
import type { Filesystem } from "./machines";
import { pathRowFromRegistration, type Tags } from "../explorer/legacyRows";
import { LocationLink } from "../components/LocationLink";
import { PathText } from "../components/PathRowParts";
import { TagChip } from "../components/TagChip";
import { Button } from "../components/ui/button";
import { Hint } from "../components/ui/hint";
import { Notice } from "../components/ui/region";
import { machineHref, resourceHref } from "../navigation";
import { applyPathWrite } from "../paths/pathMetadataCache";
import { filesystemPageAddress, rowAddress } from "./addresses";
import { containingFolder, filesystemsBelow, folderTagsNotApplied, type FilesystemBelow, tagsToAdd } from "./nested";
import { namedStorage } from "./storageLabels";

/**
 * effectiveTagsQuery reads the tags a path has, set there or inherited (`getPath`). A path not
 * registered has those of the nearest registered path above it, which the refusal names; with
 * none above it, it has none.
 */
function effectiveTagsQuery(storageID: string, path: string) {
  return queryOptions({
    queryKey: [...pathKeys.path(storageID, path), "effective-tags"] as const,
    queryFn: async ({ signal }): Promise<Tags> => {
      try {
        return pathRowFromRegistration(await getPath(storageID, path, signal)).tags ?? {};
      } catch (error) {
        if (!(error instanceof APIFailure) || error.code !== "PATH_NOT_REGISTERED") throw error;
        const nearest = error.body.details.nearest_registered_path;
        if (typeof nearest !== "string") return {};
        return pathRowFromRegistration(await getPath(storageID, nearest, signal)).tags ?? {};
      }
    },
  });
}

/** MAX_NAMED is how many Filesystems the note names before it counts the rest. */
const MAX_NAMED = 2;

/** belowLink names and links one Filesystem: by its path, or by its alias or ID when its path is not UTF-8. */
function belowLink(item: FilesystemBelow, filesystems: Filesystem[]) {
  const { filesystem } = item;
  if (item.path === undefined) {
    const name = filesystem.slug ?? filesystem.id;
    return { href: resourceHref("filesystem", name, ""), name };
  }

  return { href: resourceHref("filesystem", filesystemPageAddress(namedStorage(filesystem, filesystems)), ""), name: item.path };
}

/**
 * FilesystemsBelowLine says, while a tag is being written to a folder, which other Filesystems of
 * its machine lie at or below it, since the tag reaches none of them. It is decided from the
 * Filesystem list the page already holds, and reads nothing.
 */
export function FilesystemsBelowLine({ filesystems, path, storageID }: { filesystems?: Filesystem[]; path: string; storageID: string }) {
  if (!filesystems) return null;

  const below = filesystemsBelow(filesystems, storageID, path);
  if (below.length === 0) return null;

  const named = below.slice(0, MAX_NAMED).map((item) => belowLink(item, filesystems));
  const more = below.length - named.length;
  const machine = filesystems.find((item) => item.id === storageID)?.machine.name;
  const parts = [
    ...named.map((link) => <LocationLink aria-label={link.name} key={link.href} className="path-link" href={link.href}><PathText value={link.name} /></LocationLink>),
    ...(more > 0 ? [machine ? <LocationLink key="more" href={machineHref(machine)}>{more.toLocaleString()} more</LocationLink> : <span key="more">{more.toLocaleString()} more</span>] : []),
  ];

  return <p className="meta filesystems-below">
    This tag won't apply to the {below.length === 1 ? "filesystem" : "filesystems"} at {parts.map((part, index) => <Fragment key={index}>
      {index === 0 ? "" : index === parts.length - 1 ? " and " : ", "}{part}
    </Fragment>)}.
  </p>;
}

/**
 * FolderTagsNotApplied says, at the root of a Filesystem inside another, how many tags of the
 * folder it is mounted on in that other Filesystem differ or are missing here, with *Review*,
 * which shows them and one button that adds the missing ones as this root's own direct tags.
 * Opening the page reads the folder's tags once from the Filesystem list the page already
 * holds; nothing is written without the button.
 */
export function FolderTagsNotApplied({ capabilities, filesystems, root, storageID }: { capabilities: string[]; filesystems?: Filesystem[]; root: Tags; storageID: string }) {
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const folder = filesystems && containingFolder(filesystems, storageID);
  const readable = Boolean(folder?.relativePath !== undefined && capabilities.includes("tags.effective-read"));
  const folderTags = useQuery({ ...effectiveTagsQuery(folder?.filesystem.id ?? "", folder?.relativePath ?? ""), enabled: readable });
  const mutationKey = [...pathKeys.path(storageID, ""), "tags"];
  const pending = useIsMutating({ mutationKey }) > 0;
  const add = useMutation({
    mutationKey,
    mutationFn: (tags: Record<string, string>) => updatePath(storageID, "", { tags }),
    onSuccess: (result) => applyPathWrite(queryClient, storageID, result),
  });
  if (!folder || folder.relativePath === undefined || !readable || !folderTags.data || !filesystems) return null;

  const tags = folderTagsNotApplied(folderTags.data, root);
  if (tags.length === 0) return null;

  const missing = tagsToAdd(tags);
  const count = Object.keys(missing).length;
  const folderHref = resourceHref("filesystem", rowAddress(namedStorage(folder.filesystem, filesystems), folder.relativePath), folder.relativePath);
  // The folder is named by its absolute path, or by its path inside the other Filesystem when
  // that one's path is not UTF-8; the other Filesystem by its alias, else its path, else its ID.
  const folderName = folder.path ?? folder.relativePath;
  const outer = folder.filesystem.slug ?? (folder.outerPath === undefined ? folder.filesystem.id : undefined);

  const summary = <p className="meta folder-tags-summary">
    {tags.length.toLocaleString()} {tags.length === 1 ? "tag from the folder above differs or is missing here" : "tags from the folder above differ or are missing here"}
    {" · "}<Button aria-controls="folder-tags-review" aria-expanded={open} className="header-link" onClick={() => setOpen(!open)} variant="link">{open ? "Hide" : "Review"}</Button>
  </p>;
  if (!open) return <section aria-label="Tags not applied here" className="folder-tags">{summary}</section>;

  return <section aria-label="Tags not applied here" className="folder-tags">
    {summary}
    <div className="folder-tags" id="folder-tags-review">
      <p className="meta">
        Tags on <LocationLink aria-label={folderName} className="path-link" href={folderHref}><PathText value={folderName} /></LocationLink> in the Filesystem {outer === undefined ? <>at <PathText value={folder.outerPath ?? ""} /></> : <PathText value={outer} />} are not applied here:
      </p>
      <div className="tag-row">
        {tags.map((tag) => <span key={tag.key} className="folder-tag">
          <TagChip tagKey={tag.key} value={tag.value} />
          {tag.state === "differs" && <Hint title={`Here: ${tag.here}`}>
            <span className="meta" tabIndex={0}>differs here<span className="sr-only"> (here: {tag.here})</span></span>
          </Hint>}
        </span>)}
        {count > 0 && capabilities.includes("tags.direct") && <Button disabled={pending} onClick={() => add.mutate(missing)} size="sm" variant="outline">
          Add {count.toLocaleString()} {count === 1 ? "tag" : "tags"} here
        </Button>}
      </div>
      {add.error && <Notice kind="error">Adding the tags failed: {add.error.message}</Notice>}
    </div>
  </section>;
}
