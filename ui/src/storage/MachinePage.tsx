import { useQuery, useQueryClient } from "@tanstack/react-query";
import { vocabulary } from "../api/vocabulary.gen";
import { useRouter, useSearch } from "@tanstack/react-router";
import { RefreshCw } from "lucide-react";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { createInventory, inventoryQuery } from "../api/v1/inventories";
import type { Machine } from "../api/v1/machines";
import { observationOf, rootQuery, subtreeOf } from "../api/v1/paths";
import { APIFailure } from "../api/v1/request";
import { type Storage, storageListQuery } from "../api/v1/storage";
import { AppError } from "../app/App";
import { useCanEdit, useCanWrite, useServerAccess } from "../app/access";
import { LocationLink } from "../components/LocationLink";
import { otherDiskNote } from "../components/PathList";
import { CopySelector, SizeText } from "../components/PathRowParts";
import { Badge } from "../components/ui/badge";
import { Button } from "../components/ui/button";
import { LoadingRegion } from "../components/ui/region";
import { pathRecordQuery, type PathRow } from "../explorer/legacyRows";
import { FilesView, type StorageResource, useRefresh } from "../explorer/StorageExplorer";
import { INVENTORY_DETAILS_ID, InventoryChipDetails, InventoryStrip } from "../inventories/InventoryBar";
import { invalidateAfterUse } from "../inventories/InventoryPanel";
import { elapsedSeconds, formatElapsed } from "../inventories/ScanProgress";
import { LocationTab, TabCount } from "../location/LocationPage";
import { machineHref, parseRecordSearch, pathsState, recordHref, type RecordSearch, resourceHref } from "../navigation";
import { machineRouteRefused, MeasureSwitch, StorageOverview } from "../overview/StorageOverview";
import { machineUsageQuery, pageQuery } from "../overview/analysis";
import { sizeLabel } from "../overview/cost";
import { apparentSizeFact, savedSizeBound, sizeFacts, swathRunSuffix } from "../paths/metrics";
import { LocationBreadcrumb, type LocationSegment } from "../paths/LocationBreadcrumb";
import { attachedRun, type AttachedRun, type Counted, countedInUse, HeaderLine } from "../paths/Observation";
import { relativeTime } from "../paths/RelativeTime";
import { RecordPage } from "../record/RecordPage";
import { scopeCountQuery } from "../record/reads";
import { comparePaths, filesystemPageAddress } from "./addresses";
import { followListing, hasFailed, listedSoFar, refusalSentence, RunRow, RunStrip, type RunState } from "./ListingRun";
import { machineFilesystems, storageResource, useRecordMachine } from "./machines";
import { MachineDescription, MachineTags } from "./MachineEditor";
import { ScanNotice } from "./ScanNotice";
import { useSeen, useUnfailed } from "./volumes";
import { countOf } from "../lib/count";

/** filesystemsHref addresses the list of a machine's Filesystems. */
function filesystemsHref(slug: string) {
  return `${machineHref(slug)}?view=filesystems`;
}

/**
 * MachinePage is one machine at `/s/<slug>`, which is also its folder `/`: its header from
 * `getMachine`, then the machine as one tree from `/`, read through its Filesystem at `/` among
 * those `listStorage` places on it, or the list of its Filesystems where `view=filesystems` asks
 * for it or no Filesystem is at `/`. The view is the address's own search.
 */
export function MachinePage({ machine }: { machine: Machine }) {
  // Keyed by the machine, so a run of its Refresh never follows a navigation to another machine.
  return <MachineDetails key={machine.id} machine={machine} />;
}

function MachineDetails({ machine }: { machine: Machine }) {
  const storage = useQuery(storageListQuery);
  const own = useRecordMachine();
  const search = parseRecordSearch(useSearch({ strict: false }));
  const placed = storage.data ? placeFilesystems(storage.data, machine) : [];
  const top = placed.find((item) => item.path === "/")?.filesystem;
  const tree = top && search.view !== "filesystems" ? top : undefined;
  const segments: LocationSegment[] = top && !tree
    ? [{ href: "/", label: "Record" }, { href: machineHref(machine.slug), label: machine.slug }, { label: "Filesystems" }]
    : [{ href: "/", label: "Record" }, { label: machine.slug }];
  const refresh = useMachineRefresh(placed, machine, own.machine, own.features);

  return <>
    <LocationBreadcrumb segments={segments} />
    <div className="flex min-w-0 flex-col gap-5">
      <ScanNotice machine={machine.slug} />
      {storage.isPending
        ? <><MachineHeader machine={machine} own={own.machine} /><LoadingRegion label="Loading machine" /></>
        : storage.error
        ? <><MachineHeader machine={machine} own={own.machine} /><AppError error={storage.error} /></>
        : tree
        ? <MachineTree count={placed.length} features={own.features} machine={machine} machineRefresh={refresh} own={own.machine} search={search} storage={storage.data} top={tree} />
        : <>
          <MachineHeader actions={top ? undefined : refresh?.button} machine={machine} own={own.machine}>{refresh?.view}</MachineHeader>
          <MachineFilesystems filesystems={placed} machine={machine} />
        </>}
    </div>
  </>;
}

/**
 * MachineHeader is the machine's compact header: its slug, the copy button for its ID and, on
 * the record's own, *This machine*, with `actions` at the row's right; then its own description
 * and its tags, each edited in place through the machine's ID (`updateMachine`) where the server
 * allows it; then `children`, the line of its Filesystem at `/` where there is a tree.
 */
function MachineHeader({ actions, children, machine, own }: { actions?: ReactNode; children?: ReactNode; machine: Machine; own: Machine | null | undefined }) {
  const canEdit = useCanEdit();
  return <section aria-label="About this machine" className="location-header">
    <div className="location-title-row">
      <div className="location-name" data-reveal>
        <h1 className="page-title">{machine.slug}</h1>
        <CopySelector label={`Copy machine ID ${machine.id}`} value={machine.id} />
        {machine.id === own?.id && <Badge>This machine</Badge>}
      </div>
      {actions && <div className="location-actions">{actions}</div>}
    </div>
    <MachineDescription canEdit={canEdit} machine={machine} />
    <MachineTags canEdit={canEdit} machine={machine} />
    {children}
  </section>;
}

/**
 * useMachineRefresh is the machine's Refresh, offered on the record's own machine where the record
 * lists a whole storage itself (`inventory.create`): it brings every Filesystem of the machine up
 * to date in path order. Elsewhere the page's Refresh is its Filesystem at `/`'s. Each press needs
 * the latest read of the record to offer it; a press's result stays shown once it is not offered.
 */
function useMachineRefresh(filesystems: PlacedFilesystem[], machine: Machine, own: Machine | null | undefined, features: string[]) {
  const targets = filesystems.map((placed) => ({ id: placed.filesystem.id, path: placed.path }));
  const offered = features.includes("inventory.create") && own?.id === machine.id && filesystems.length > 0;
  const refresh = useListingRefresh(targets, offered, {
    label: "Refresh this machine",
    note: "Lists each Filesystem of this machine again. When a new inventory is put in use, eligible registered paths are refreshed from it. Newer observations are kept. It never runs on page load.",
  });

  if (!offered && !refresh.view) return undefined;
  return { button: offered ? refresh.button : undefined, view: refresh.view };
}

/** RelistTarget is a Filesystem a Refresh lists anew: its ID, and its path, which titles its row. */
type RelistTarget = { id: string; path: string };

/**
 * Run is one press: the Filesystems it lists in their order, when it started and ended, each
 * one's state, and those the server refused as on another machine, which have no row.
 */
type Run = { targets: RelistTarget[]; started: number; ended?: number; states: Record<string, RunState>; skipped: string[] };

/**
 * useListingRefresh is a Refresh that brings whole Filesystems up to date: on a press it
 * requests a new listing of each target in order, follows them side by side, and reads each
 * root's figures once its listing is in use, as first run does. It returns the button, named
 * `label` to assistive technology with `note` as its tooltip, and the view: first run's strip and
 * one row per Filesystem while it runs, led by the result's sentences once every row has ended.
 * The page's reads of the targets are read again at the end. A press starts nothing unless
 * `offered` holds when it lands.
 */
function useListingRefresh(targets: RelistTarget[], offered: boolean, { label, note }: { label: string; note: string }) {
  const queryClient = useQueryClient();
  const [run, setRun] = useState<Run>();
  // Following a listing stops when the page goes away.
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  const running = run !== undefined && run.ended === undefined;

  function update(change: (current: Run) => Run) {
    if (mounted.current) setRun((current) => current && change(current));
  }

  function setState(id: string, state: RunState) {
    update((current) => ({ ...current, states: { ...current.states, [id]: state } }));
  }

  async function start() {
    if (!offered) return;

    const chosen = targets;
    setRun({ targets: chosen, started: Date.now(), states: Object.fromEntries(chosen.map((target) => [target.id, { step: "waiting" } as RunState])), skipped: [] });

    // Listings are requested one at a time, in order; they then run side by side.
    const follows: Promise<void>[] = [];
    for (const { id } of chosen) {
      // A listing's time counts from when it was asked for, however long the request is held.
      const since = Date.now();
      try {
        const { inventory } = await createInventory(id, false);
        setState(id, { step: "listing", id, since, ...listedSoFar(inventory) });
        follows.push(followListing(queryClient, { id, inventoryID: inventory.id, since }, {
          alive: () => mounted.current,
          canFollow: true,
          canMeasure: true,
          setState: (state) => setState(id, state),
        }));
      } catch (error) {
        if (error instanceof APIFailure && error.code === "ON_OTHER_MACHINE") update((current) => ({ ...current, skipped: [...current.skipped, id] }));
        else setState(id, { step: "failed", at: "list", message: refusalSentence(error), id });
      }
    }
    await Promise.all(follows);
    if (!mounted.current) return;

    update((current) => ({ ...current, ended: Date.now() }));
    await Promise.all(chosen.map(({ id }) => invalidateAfterUse(queryClient, id)));
  }

  return {
    button: <Button aria-label={label} disabled={running} onClick={() => void start()} title={note} variant="outline">
      <RefreshCw />{running ? "Refreshing…" : "Refresh"}
    </Button>,
    view: run && <RunView run={run} />,
  };
}

/**
 * RunView is a press's progress, and once every row has ended its result: what happened in one
 * sentence, then how many could not be refreshed, and once how many the server would not list
 * because they are on another machine.
 */
function RunView({ run }: { run: Run }) {
  const rows = run.targets.filter((target) => !run.skipped.includes(target.id));
  const entries = rows.map((target) => ({ state: run.states[target.id] }));

  return <div className="flex min-w-0 flex-col gap-3">
    {run.ended !== undefined && <RunResult entries={entries} run={run} />}
    {rows.length > 0 && <>
      <RunStrip details="Refresh details" label="Refresh progress" noun="items listed" rows={entries.map((entry) => [entry])} startedAt={run.started} />
      <div className="panel"><ul aria-label="Refreshing" className="setup-list">
        {rows.map((target) => <li key={target.id}>
          <RunRow added={false} members={[]} name={target.path} own state={run.states[target.id]} title={<p className="setup-title font-mono">{target.path}</p>} />
        </li>)}
      </ul></div>
    </>}
  </div>;
}

function RunResult({ entries, run }: { entries: { state?: RunState }[]; run: Run }) {
  const failed = entries.filter(hasFailed).length;
  const done = entries.length - failed;
  const skipped = run.skipped.length;
  const heading = done > 0 ? `Varve refreshed ${countOf(done, "place")} in ${formatElapsed(elapsedSeconds(run))}.`
    : entries.length > 0 ? `Varve could not refresh ${entries.length === 1 ? "the place" : `any of the ${entries.length} places`}.`
    : undefined;

  return <div className="setup-result-summary" role="status">
    {heading && <p className="setup-result-heading">{heading}</p>}
    {done > 0 && failed > 0 && <p className="secondary">{failed.toLocaleString()} could not be refreshed.</p>}
    {skipped > 0 && <p className="secondary">{countOf(skipped, "filesystem")} {skipped === 1 ? "is" : "are"} on another machine and {skipped === 1 ? "was" : "were"} not read.</p>}
  </div>;
}

function filesystemCount(count: number) {
  return `${count.toLocaleString()} ${count === 1 ? "filesystem" : "filesystems"}`;
}

/** TreeView is a view of the machine as one tree from `/`. */
type TreeView = "overview" | "files" | "paths";

/** treeView is the view the URL names, or undefined for a bare address. */
function treeView(search: RecordSearch): TreeView | undefined {
  return search.view === "overview" || search.view === "files" || search.view === "paths" ? search.view : undefined;
}

/**
 * MachineTree is the machine as one tree from `/`: the header with the machine's total, which is
 * its Overview's, and Refresh, the machine's where offered; then the view control and the view, each
 * in this page's address. Files is its Filesystem at `/`'s at its root; Overview is the machine's own
 * Overview, one tree and one total with each volume a folder that opens it. Where the server answers
 * none, both are that Filesystem's alone and say so: the header its root line, and the Overview its
 * root's, where every other Filesystem of the machine that starts in `/` is a volume row with its own
 * Overview's figures. Registered paths is every registered path on the machine. A bare address opens
 * Overview where that Filesystem has an inventory in use, else Files, and names the view.
 */
function MachineTree({ count, features, machine, machineRefresh, own, search, storage, top }: {
  /** How many Filesystems the machine has. */
  count: number;
  features: string[];
  machine: Machine;
  /** The machine's Refresh, which replaces its Filesystem at `/`'s where offered. */
  machineRefresh: ReturnType<typeof useMachineRefresh>;
  own: Machine | null | undefined;
  search: RecordSearch;
  storage: Storage[];
  top: Storage;
}) {
  const router = useRouter();
  const hasInventory = top.inventory_id !== null;
  const requested = treeView(search) ?? (hasInventory ? "overview" : "files");
  const view = requested === "overview" && !hasInventory ? "files" : requested;
  const base = machineHref(machine.slug);
  const filesystems = useMemo(() => machineFilesystems(storage, machine), [machine, storage]);
  const resource = { ...storageResource(top, [machine], own, features), filesystems };
  // Registered paths is narrowed to this machine's own Filesystems, never to a grouping of machines.
  const idsKey = filesystems.map((filesystem) => filesystem.id).join(" ");
  const machineScope = useMemo(() => ({ base, storageIDs: idsKey.split(" ") }), [base, idsKey]);
  const registered = useQuery(scopeCountQuery({ storageIDs: machineScope.storageIDs }));
  const canWrite = useCanWrite();
  // The header gives the total the Overview does: the machine's, by the same read, which a read-only
  // server does not answer. Where there is none, its figures, and the Overview's, are one Filesystem's.
  const whole = useQuery({ ...machineUsageQuery(machine.id, [], { query: "" }), enabled: canWrite && hasInventory, retry: false });
  const access = useServerAccess();
  const rootAlone = access === "read-only" || access === "failed" || !hasInventory || whole.isError;
  // A read that failed, not one the server does not offer, leaves the Overview the machine's, with its failure.
  const failed = whole.isError && !machineRouteRefused(whole.error);
  const where = { text: `On machine ${machine.slug}` };
  const overviewWhere = rootAlone && !failed && count > 1 ? { text: `On the filesystem at / of ${machine.slug}` } : where;

  // The inventory's own read says when its listing ended; the root's line and Refresh are a
  // registered root's, so until it is read there are none.
  const inventoryID = top.inventory_id;
  const inventory = useQuery({ ...inventoryQuery(inventoryID ?? ""), enabled: inventoryID !== null });
  const run: AttachedRun | undefined = attachedRun(inventory.data?.result);
  const root = useQuery(pathRecordQuery(top.id, ""));
  const current = root.data ?? undefined;
  const rootUsage = useQuery({ ...pageQuery(top.id, ""), enabled: rootAlone && hasInventory });
  const uncounted = whole.data?.uncounted_filesystems.length ?? 0;
  // The words naming the inventory open the details of the one they date, the oldest counted.
  const dated = storage.find((item) => item.id === whole.data?.observed_from.storage_id) ?? top;
  // What a refresh could not open is known on the Filesystem's own page, whose Details has it.
  const refresh = useRefresh({ current, gapsHref: resourceHref("filesystem", filesystemPageAddress(resource), ""), kind: "filesystem", relativePath: "", resource, run });

  useEffect(() => {
    if (!treeView(search)) void router.navigate({ href: recordHref({ ...search, view }, base), replace: true });
  }, [base, router, search, view]);

  return <>
    <MachineHeader actions={machineRefresh?.button ?? (current && refresh.button)} machine={machine} own={own}>
      <RootLine
        bootDisk={(top.filesystem?.boot_volume_group ?? null) !== null}
        count={<><LocationLink href={filesystemsHref(machine.slug)}>{filesystemCount(count)}</LocationLink>{!rootAlone && uncounted > 0 && `, ${uncounted.toLocaleString()} not counted`}</>}
        counted={rootAlone ? countedInUse(current, inventoryID, rootUsage) : whole.data ?? "pending"}
        current={rootAlone ? current : undefined}
        dated={rootAlone ? resource : storageResource(dated, [machine], own, features)}
        of={rootAlone && count > 1 ? "the filesystem at /" : undefined}
        refresh={refresh}
        resource={resource}
        run={run}
      />
      {failed && count > 1 && <p className="meta">The total of this machine could not be read.</p>}
      {machineRefresh?.view}
    </MachineHeader>
    <div className="flex min-w-0 flex-col gap-3">
      <div className="view-row">
        <nav aria-label="Machine views" className="segmented">
          <LocationTab active={view === "paths"} href={recordHref({ view: "paths" }, base)}>
            Registered paths
            <TabCount count={registered.data} />
          </LocationTab>
          <LocationTab active={view === "files"} href={recordHref({ view: "files" }, base)}>Files</LocationTab>
          <LocationTab active={view === "overview"} href={recordHref({ view: "overview" }, base)}>Overview</LocationTab>
        </nav>
        {view === "overview" && <MeasureSwitch base={base} relativePath="" search={search} storageID={top.id} />}
      </div>
      <div className="min-w-0">
        {view === "overview" && <FilesView base={base} hasRun={hasInventory} kind="filesystem" relativePath="" resource={resource} search={search} where={overviewWhere} inventoryView={(controls, noInventory) => <StorageOverview controls={controls} kind="filesystem" machine={canWrite ? machine.id : undefined} noInventory={noInventory} relativePath="" resource={resource} search={search} where={overviewWhere} />} />}
        {view === "files" && <FilesView base={base} hasRun={hasInventory} kind="filesystem" relativePath="" resource={resource} search={search} where={where} />}
        {view === "paths" && <RecordPage machine={machineScope} now={Date.now} search={pathsState(search)} where={where} />}
      </div>
    </div>
  </>;
}

/**
 * RootLine is the machine's header line: what its inventories count (`counted`), or the root of
 * the Filesystem at `/` as its own page shows it, which the line then names (`of`), ending with the
 * machine's count of its Filesystems. Its words naming the inventory open the details of the
 * inventory they date (`dated`). Under it are the strip while an inventory needs attention and a
 * Refresh's failure or result. Without the machine's total, a root not read, or not registered, has
 * the count alone for its line, and the strip still. The root's title, Details, description and tags
 * stay on its own page, where the result's count of what the refresh could not open and the
 * Overview link lead. On a Mac's boot Data volume (`bootDisk`) one quiet line
 * under the root's says what its sizes leave out.
 */
function RootLine({ bootDisk, count, counted, current, dated, of, refresh, resource, run }: {
  bootDisk: boolean;
  count: ReactNode;
  counted: Counted | "pending" | undefined;
  current: PathRow | undefined;
  dated: StorageResource;
  of: string | undefined;
  refresh: ReturnType<typeof useRefresh>;
  resource: StorageResource;
  run: AttachedRun | undefined;
}) {
  const [details, setDetails] = useState(false);
  // The inventory's details can be opened once the listing of the Filesystem at `/` is read.
  const detailsOf = run ? dated : undefined;
  // An inventory that needs attention is told whether or not the root's own read succeeded.
  const strip = <InventoryStrip kind="filesystem" resource={resource} />;
  if (!current && !counted) return <><p className="header-line">{count}</p>{strip}</>;

  const listed = Boolean(run) && current?.kind === null;
  const overviewHref = listed ? resourceHref("filesystem", filesystemPageAddress(resource), "", { view: "overview" }) : undefined;

  return <>
    <HeaderLine
      counted={counted}
      end={count}
      listing={detailsOf ? { controls: INVENTORY_DETAILS_ID, expanded: details, onToggle: () => setDetails(!details) } : undefined}
      machine={of}
      overviewHref={overviewHref}
      row={current}
      refresh={refresh.press}
      run={run}
      sizeBasis="allocated"
    />
    {bootDisk && <p className="meta">Sizes cover the Data volume. {vocabulary["sealed-system"].sentence}</p>}
    {refresh.failure}
    {details && detailsOf && <InventoryChipDetails kind="filesystem" resource={detailsOf} />}
    {strip}
    {refresh.result}
  </>;
}

/** PlacedFilesystem is a Filesystem of the machine with the path the machine shows it at. */
type PlacedFilesystem = { filesystem: Storage; path: string };

/**
 * placeFilesystems is every Filesystem of a machine, ordered by its path, component by component,
 * so each one follows the Filesystem it lies inside. A Mac's boot Data volume is at `/`, where its
 * boot volume group shows it, and so comes first.
 */
function placeFilesystems(storage: Storage[], machine: Machine): PlacedFilesystem[] {
  const placed = storage.flatMap((filesystem) => {
    const settings = filesystem.filesystem;
    if (settings?.machine_id !== machine.id) return [];
    return [{ filesystem, path: settings.boot_volume_group ? "/" : settings.path }];
  });
  const components = (path: string) => path.split("/").filter(Boolean);

  return placed.sort((left, right) => comparePaths(components(left.path), components(right.path)) || left.filesystem.id.localeCompare(right.filesystem.id));
}

/**
 * MachineFilesystems lists every Filesystem of the machine in path order, one line each, or says
 * the machine has none. Nothing is added up across them.
 */
function MachineFilesystems({ filesystems, machine }: { filesystems: PlacedFilesystem[]; machine: Machine }) {
  if (filesystems.length === 0) return <div aria-label={`No filesystems on ${machine.slug}`} className="panel empty-region" role="group"><h2>No filesystems have been added on {machine.slug}</h2></div>;

  return <ul aria-label={`Filesystems on ${machine.slug}`} className="machine-filesystems">
    {filesystems.map((placed) => <FilesystemLine key={placed.filesystem.id} machine={machine} placed={placed} />)}
  </ul>;
}

/**
 * FilesystemLine is one Filesystem: its slug, a link to its page, with its path beside; and its
 * space allocated on disk, with both measurements in hover,
 * read from its root once the line is on screen and kept. A size that could not be read, or that
 * nothing measured, is `—`.
 */
function FilesystemLine({ machine, placed: { filesystem, path } }: { machine: Machine; placed: PlacedFilesystem }) {
  const [ref, seen] = useSeen<HTMLLIElement>();
  const unfailed = useUnfailed();
  const root = useQuery({ ...rootQuery(filesystem.id), enabled: seen && unfailed(rootQuery(filesystem.id).queryKey) });
  const subtree = root.data ? subtreeOf(root.data) : null;
  const observation = root.data ? observationOf(root.data) : null;
  // A Filesystem without a slug is named by its machine and mount point, and linked by its ID.
  const name = filesystem.slug ?? `${machine.slug}:${filesystem.filesystem?.path ?? path}`;
  const source = observation ? `From the filesystem ${name} · observed ${relativeTime(observation.observed_at)}${swathRunSuffix(observation.source)}` : undefined;

  const diskNote = subtree && otherDiskNote(observation?.exclusions?.nested_mount ?? 0);
  const bound = savedSizeBound(observation);
  const detail = subtree && sizeFacts("filesystem", sizeLabel(subtree.size_bytes, bound), sizeLabel(subtree.allocated_bytes, bound));

  return <li className="machine-filesystem" ref={ref}>
    <div className="machine-filesystem-name">
      <LocationLink aria-label={`Open filesystem ${name}`} href={resourceHref("filesystem", filesystem.slug ?? filesystem.id, "")}>{name}</LocationLink>
      <span className="machine-filesystem-path">{path}</span>
      {diskNote && <span className="secondary">{diskNote}</span>}
      {subtree && <div className="overview-mobile-facts">{apparentSizeFact(sizeLabel(subtree.size_bytes, bound))}</div>}
    </div>
    <span className="machine-filesystem-size">{subtree
      ? <span title={[detail, source].filter(Boolean).join(" · ") || undefined}>
        <SizeText value={sizeLabel(subtree.allocated_bytes, bound)} />
      </span>
      : <span className="secondary">—</span>}</span>
  </li>;
}
