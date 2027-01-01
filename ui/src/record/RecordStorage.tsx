import { queryOptions, useQueries, useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useEffect, useId, useState } from "react";
import { type Machine, machineListQuery } from "../api/v1/machines";
import { getPath, observationOf, type Path, subtreeOf } from "../api/v1/paths";
import { isBucket, isRemoteFilesystem, type Storage, storageListQuery } from "../api/v1/storage";
import { AppError } from "../app/App";
import { LocationLink } from "../components/LocationLink";
import { SizeText } from "../components/PathRowParts";
import { Button } from "../components/ui/button";
import { useMediaQuery } from "../lib/use-mobile";
import { machineHref, resourceHref } from "../navigation";
import { Bar } from "../overview/charts";
import { formatBytes, unsizedNote } from "../paths/metrics";
import { storageRef } from "../storage/storageLabels";
import { useSeen, useUnfailed } from "../storage/volumes";
import { useRecordMachine } from "../storage/machines";
import { countOf } from "../lib/count";

/** SHOWN_ROWS is how many rows the section shows before it opens as one summary line. */
const SHOWN_ROWS = 6;

/** visits counts the record home's visits, which key its root reads. */
let visits = 0;

/**
 * rootQuery is the record home's read of one storage's root for its size: once per visit to the
 * page, so a row that leaves and comes back reads nothing again.
 */
const rootQuery = (visit: number, storageID: string) => queryOptions({
  queryKey: ["v1", "record-storage-root", visit, storageID] as const,
  queryFn: ({ signal }) => getPath(storageID, "", signal),
  refetchOnMount: false,
  refetchOnReconnect: false,
  refetchOnWindowFocus: false,
  retry: false,
  retryOnMount: false,
  staleTime: Infinity,
});

/** MachineEntry is one machine of the record, marked when it is the record's own. */
type MachineEntry = { label: string; machine: Machine; own: boolean };

/**
 * RecordStorage is the record home's short view of what the record holds: one row per machine
 * (`listMachines`), its slug opening its page and its count of filesystems, one row per Bucket
 * and one per Filesystem of no machine (`listStorage`), its slug opening it and its size in the
 * header line's words, with a bar against the largest of them read. No sizes are added up and a
 * machine has none: Filesystems of one machine can overlap. Each root is read once per visit,
 * once its row is on screen. A line under the list says what the sizes read leave out (unsizedNote).
 * Above SHOWN_ROWS rows, and on a phone, the section opens as one summary line with *Show*, and
 * keeps the choice while the page is open; unfolded, it is always open. With no machine and no
 * such storage it is absent; a list that could not be read says why.
 */
export function RecordStorage({ onNote }: {
  /** Told what the sizes shown here leave out, which the page then says again only of another count. */
  onNote?(note: string | undefined): void;
}) {
  const [visit] = useState(() => ++visits);
  const [chosen, setChosen] = useState<boolean>();
  const listID = useId();
  const phone = useMediaQuery("(max-width: 599px)");
  const storage = useQuery(storageListQuery);
  const machines = useQuery(machineListQuery);
  const own = useRecordMachine();
  const bySlug = (items: Storage[]) => items.sort((left, right) => storageRef(left).localeCompare(storageRef(right)));
  const bucketItems = bySlug((storage.data ?? []).filter(isBucket));
  const filesystemItems = bySlug((storage.data ?? []).filter(isRemoteFilesystem));
  const sized = [...bucketItems, ...filesystemItems];
  // Rows read their own roots; these observers only follow what was read, for the bar's scale.
  const roots = useQueries({ queries: sized.map((item) => ({ ...rootQuery(visit, item.id), enabled: false })) });

  const folds = (machines.data?.length ?? 0) + sized.length > SHOWN_ROWS || phone;
  const unsized = !folds || chosen
    ? unsizedNote("logical", { unsized_files: roots.reduce((sum, root) => sum + ((root.data && subtreeOf(root.data)?.unsized_files) ?? 0), 0) })
    : undefined;
  useEffect(() => onNote?.(unsized), [onNote, unsized]);

  if (storage.isPending || machines.isPending || own.pending) return null;

  const entries: MachineEntry[] = [...(machines.data ?? [])]
    .sort((left, right) => Number(right.id === own.machine?.id) - Number(left.id === own.machine?.id) || left.slug.localeCompare(right.slug))
    .map((machine) => ({ label: machine.id === own.machine?.id ? `${machine.slug} (the record’s own machine)` : machine.slug, machine, own: machine.id === own.machine?.id }));
  const failure = storage.error ?? machines.error;
  const rows = entries.length + sized.length;
  if (rows === 0 && !failure) return null;

  // Only a folded section has Show and Hide, so an unfolded one is always open.
  const open = !folds || (chosen ?? false);
  const largest = Math.max(0, ...roots.flatMap((root) => {
    const bytes = root.data ? subtreeOf(root.data)?.size_bytes : null;
    return bytes == null ? [] : [bytes];
  }));
  const summary = [entries.length > 0 && countOf(entries.length, "machine", "machines"), bucketItems.length > 0 && countOf(bucketItems.length, "bucket", "buckets"), filesystemItems.length > 0 && countOf(filesystemItems.length, "other filesystem", "other filesystems")].filter(Boolean).join(" · ");

  return <section aria-labelledby={`${listID}-heading`} className="record-storage">
    <div className="record-storage-head">
      <h2 className="section-title" id={`${listID}-heading`}>Storage</h2>
      {folds && <>
        <span className="record-storage-summary">{summary}</span>
        <Button aria-controls={listID} aria-expanded={open} onClick={() => setChosen(!open)} size="sm" variant="ghost">{open ? "Hide" : "Show"}</Button>
      </>}
    </div>
    {failure && <AppError error={failure} />}
    {open && rows > 0 && <ul aria-label="Storage" className="record-storage-list" id={listID}>
      {entries.map((entry) => <MachineRow entry={entry} key={entry.machine.id} />)}
      {sized.map((item) => <StorageRow item={item} key={item.id} largest={largest} visit={visit} />)}
    </ul>}
    {unsized && <p className="meta">{unsized}</p>}
  </section>;
}

/** MachineRow is one machine: its slug opening its page, marked when it is this machine, and how many filesystems it has. */
function MachineRow({ entry }: { entry: MachineEntry }) {
  const count = entry.machine.filesystem_count;

  return <li className="record-storage-row">
    <span className="record-storage-name">
      <LocationLink aria-label={`Open machine ${entry.label}`} href={machineHref(entry.machine.slug)}>{entry.machine.slug}</LocationLink>
      {entry.own && <span className="resource-own-dot" role="img" aria-label="the record’s own machine" title="The record’s own machine" />}
    </span>
    <span aria-hidden className="record-storage-bar" />
    <span className="record-storage-fact secondary">{count === 0 ? "no filesystems" : countOf(count, "filesystem", "filesystems")}</span>
  </li>;
}

/** StorageRow is one Bucket or Filesystem of no machine: its slug opening it, a bar of its size against the largest read, and that size, read once its row is on screen. */
function StorageRow({ item, largest, visit }: { item: Storage; largest: number; visit: number }) {
  const [rowRef, seen] = useSeen<HTMLLIElement>();
  const unfailed = useUnfailed();
  const root = useQuery({ ...rootQuery(visit, item.id), enabled: seen && unfailed(rootQuery(visit, item.id).queryKey) });
  const bytes = root.data ? subtreeOf(root.data)?.size_bytes : undefined;

  return <li className="record-storage-row" ref={rowRef}>
    <span className="record-storage-name"><LocationLink aria-label={`Open ${item.kind} ${storageRef(item)}`} href={resourceHref(item.kind, storageRef(item), "")}>{storageRef(item)}</LocationLink></span>
    <span className="record-storage-bar">{bytes != null && <Bar value={bytes} whole={largest} />}</span>
    <span className="record-storage-fact"><RootSize root={root} /></span>
  </li>;
}

/**
 * RootSize is a root's size in its header line's words: the measured size, plain; *missing when
 * last refreshed*; *not refreshed yet* for a root nothing observed. A root that could not be read
 * shows `—`.
 */
function RootSize({ root }: { root: UseQueryResult<Path> }) {
  if (root.isError) return <span className="secondary" title="The size could not be read">—</span>;
  if (!root.isSuccess) return null;

  const observation = observationOf(root.data);
  const subtree = subtreeOf(root.data);
  if (subtree?.size_bytes === null) return <span className="secondary">—</span>;
  if (subtree) return <span title={Number.isSafeInteger(subtree.size_bytes) ? `${subtree.size_bytes.toLocaleString()} bytes` : undefined}><SizeText value={formatBytes(subtree.size_bytes)} /></span>;
  if (observation?.kind === "absent") return <span className="secondary">missing when last refreshed</span>;
  if (observation) return null;

  return <span className="secondary">not refreshed yet</span>;
}
