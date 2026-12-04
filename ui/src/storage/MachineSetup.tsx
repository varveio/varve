import { useQuery, useQueryClient } from "@tanstack/react-query";
import { vocabulary } from "../api/vocabulary.gen";
import { useRouter } from "@tanstack/react-router";
import { type ComponentProps, type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { createInventory } from "../api/v1/inventories";
import { listMachineMounts, machineKeys, machineListQuery, type Mount } from "../api/v1/machines";
import { APIFailure } from "../api/v1/request";
import { addStorage, type MarkerOutcome, storageBody, storageKeys, storageSettings } from "../api/v1/storage";
import { AppError } from "../app/App";
import { BROWSER_CAPABILITIES } from "../app/capabilities";
import { LocationLink } from "../components/LocationLink";
import { Badge } from "../components/ui/badge";
import { Button } from "../components/ui/button";
import { LoadingRegion } from "../components/ui/region";
import { formatElapsed } from "../inventories/ScanProgress";
import { ADD_STORAGE_HREF, inventoriesHref, machineHref } from "../navigation";
import { ReadGaps } from "../paths/Observation";
import { formatBytes } from "../paths/metrics";
import { recordKeys } from "../record/reads";
import { useFilesystemHref } from "./addresses";
import { filesystemSize } from "../inventories/model";
import { AddedLink, count, Disclosure, FailureLine, followListing, hasFailed, insideCounts, listedLine, listedSoFar, type NoTotal, RunRow, refusalSentence, RunStrip, type RunState, sizeLine, type Started, useOpen } from "./ListingRun";
import { markerChoice, markerLabel, markerMove, markerSentence } from "./marker";
import { MachineNameLine, useRecordMachineName } from "./MachineName";
import { armNotice, clearResultRequest, keepScan, requestedResult } from "./ScanNotice";

/** Phase is what the list is for: choosing what to scan, following a scan, or its result. */
type Phase = "choosing" | "scanning" | "ended";

/** Stage is the list's phase and, while it scans, how many places it scans, which the title says. */
type Stage = { phase: Phase; places: number };

/**
 * Place is one row of the list: an entry and the entries that belong to it, which fold into
 * its row. Taken entries can share a row, while unticked disks get their own. A left-out
 * row is shown on request.
 */
type Place = { entry: Mount; members: Mount[]; leftOut: boolean };

/**
 * KeptScan is a finished scan as its result shows it: the entries and rows it began with, what
 * became of each, the IDs added, and the machine it was recorded on, when its page can be
 * opened. It is kept so that machine's page can open the result again.
 */
export type KeptScan = {
  addedIDs: Record<string, string>;
  machine: string;
  markers: Record<string, MarkerOutcome>;
  places: Place[];
  scanned: Mount[];
  states: Record<string, RunState>;
  times: { started: number; ended?: number };
};

/**
 * ScanOutcome is what the running scan has come to: each entry's state, each marker's outcome,
 * and the machine the first add placed its Filesystem on.
 */
type ScanOutcome = { machineID?: string; markers: Record<string, MarkerOutcome>; states: Record<string, RunState> };

/** generations counts the generations of the setup list on this page load, so none repeats. */
let generations = 0;
const nextGeneration = () => ++generations;

/**
 * MachineSetupPage is `/setup`: a checklist of this machine's mounts. Scan adds selected mounts
 * as Filesystems, lists them, and measures them. Opened by *See why* on a machine's page, it
 * shows the result of the scan this page load last finished instead.
 */
export function MachineSetupPage() {
  const [kept] = useState(requestedResult);
  useEffect(() => clearResultRequest(), []);
  return <MachineSetup kept={kept} />;
}

/**
 * MachineSetup proposes this machine's mounts, read from the server's mount table, and on
 * Scan adds each ticked one as a Filesystem, requests an inventory of it, follows that
 * inventory, and refreshes the Filesystem's root from it once it completes. Nothing is added
 * or read before Scan. A scan that ends with nothing failed opens its machine's page where the
 * server has one; otherwise its result stays. A page that holds the setup learns from
 * `onScanStart` that a scan has begun, and `onShowRecord` replaces the result's link to the
 * record home. `kept` opens on a finished scan's result. With `welcome`, where the page stands
 * in for an empty record's home, its first list is the guided setup: a welcome and numbered
 * steps, and a scan titled as setting up; *Scan more* leaves it for the plain list.
 */
export function MachineSetup({ kept, onScanStart, onShowRecord, welcome = false }: { kept?: KeptScan; onScanStart?(): void; onShowRecord?(): void; welcome?: boolean }) {
  const advertised = BROWSER_CAPABILITIES;
  const canList = advertised.includes("machine.mounts");
  const [showHidden, setShowHidden] = useState(false);
  // Each generation of the list reads the proposal anew and owns its ticks and its scan. Scan
  // more starts the next, so a proposal read before a scan is never offered after it.
  const [generation, setGeneration] = useState(nextGeneration);
  // A kept result belongs to the first generation only; Scan more leaves it.
  const [keptGeneration] = useState(generation);
  // The IDs of the Filesystems this page added, by path, which are never offered again in this visit.
  const [addedIDs, setAddedIDs] = useState<Record<string, string>>(kept?.addedIDs ?? {});
  // Nothing can be ticked while a scan runs or on its result, so the opening paragraph waits for the list.
  const [stage, setStage] = useState<Stage>({ phase: kept ? "ended" : "choosing", places: 0 });
  // The welcome belongs to the first list of a page that opened standing in for an empty home.
  const [welcomed] = useState(welcome);
  const guided = welcomed && generation === keptGeneration;

  if (!canList) {
    return <section aria-labelledby="setup-title" className="setup">
      <h1 className="page-title" id="setup-title">This machine's filesystems</h1>
      <p className="secondary">This server cannot list the machine's drives and mounts. <LocationLink href={ADD_STORAGE_HREF}>Add storage</LocationLink> by its path instead.</p>
    </section>;
  }

  const choosing = stage.phase === "choosing";
  const title = !guided || stage.phase === "ended" ? "This machine's filesystems"
    : choosing ? "Welcome to Varve"
    : `Setting up: scanning ${count(stage.places, "place")}…`;
  return <section aria-labelledby="setup-title" className="setup">
    <div className="flex flex-col gap-1">
      <h1 className="page-title" id="setup-title">{title}</h1>
      {choosing && (guided
        ? <>
          <p className="setup-welcome">Varve keeps a record on your machine so you can find the folders that matter and remember what they're for.</p>
          <p className="setup-welcome">Scan the places you choose to see which folders are there and how much space they use.</p>
        </>
        : <p className="secondary text-sm">{vocabulary["mounts"].sentence} Tick the ones to keep a record of. Varve adds and lists the selected storage when you scan.</p>)}
    </div>
    <MountProposal
      addedIDs={addedIDs}
      canMark={advertised.includes("filesystems.marker")}
      canMeasure={advertised.includes("inventories.refresh")}
      canFollow={advertised.includes("inventories.read")}
      canName={advertised.includes("machine.name")}
      canOpenMachine={advertised.includes("machines.read")}
      canScan={advertised.includes("filesystems.create") && advertised.includes("inventories.create")}
      generation={generation}
      guided={guided}
      kept={generation === keptGeneration ? kept : undefined}
      key={generation}
      onAdded={(path, id) => setAddedIDs((current) => ({ ...current, [path]: id }))}
      onStage={setStage}
      onScanMore={() => setGeneration(nextGeneration())}
      onScanStart={onScanStart}
      onShowRecord={onShowRecord}
      onShowHidden={setShowHidden}
      showHidden={showHidden}
    />
  </section>;
}

type ListProps = Omit<ComponentProps<typeof SetupList>, "items" | "readError" | "reload">;

/**
 * MountProposal is one generation of the list: it reads the proposal for itself, never from
 * another generation's read, and shows it loading, its error, or the list. A generation that
 * opens on a kept result shows it as it is and reads nothing; *Scan more* reads the proposal.
 */
function MountProposal({ generation, ...list }: ListProps & { generation: number }) {
  const mounts = useQuery({
    queryKey: machineKeys.mounts(list.showHidden, generation),
    queryFn: ({ signal }) => listMachineMounts(list.showHidden, signal),
    enabled: !list.kept,
    gcTime: 0,
    staleTime: 0,
  });
  // The last proposal read stays on screen when a later read fails, or while the filter's read
  // is pending, so the list, which owns the ticks and a running scan, is never replaced.
  const [lastGood, setLastGood] = useState<Mount[]>();
  const items = mounts.data?.mounts ?? lastGood;
  useEffect(() => {
    if (mounts.data) setLastGood(mounts.data.mounts);
  }, [mounts.data]);

  if (list.kept) return <SetupList {...list} items={[]} reload={() => mounts.refetch()} />;
  if (items === undefined) {
    return mounts.error ? <ReadFailure error={mounts.error} reload={() => mounts.refetch()} /> : <LoadingRegion label="Reading this machine's drives and mounts" />;
  }
  return <SetupList {...list} items={items} readError={mounts.error ?? undefined} reload={() => mounts.refetch()} />;
}

/** ReadFailure is a failed read of the proposal, with a button that reads it again. */
function ReadFailure({ error, reload }: { error: Error; reload(): Promise<unknown> }) {
  return <div className="flex flex-wrap items-center gap-2">
    <AppError action="Reading this machine's drives and mounts" error={error} />
    <Button onClick={() => void reload()} variant="ghost">Try again</Button>
  </div>;
}

function SetupList({ addedIDs, canFollow, canMark, canMeasure, canName, canOpenMachine, canScan, guided, items, kept, onAdded, onScanMore, onScanStart, onShowHidden, onShowRecord, onStage, readError, reload, showHidden }: {
  /** The IDs of the Filesystems this page added, by path. */
  addedIDs: Record<string, string>;
  canFollow: boolean;
  canMark: boolean;
  canMeasure: boolean;
  canName: boolean;
  /** The server has a page for each machine (`machines.read`), which a scan can end on. */
  canOpenMachine: boolean;
  canScan: boolean;
  /** The list is the guided first run: its choices are numbered steps, and its scan's notice says what to do next. */
  guided: boolean;
  items: Mount[];
  /** A finished scan whose result the list opens on. */
  kept?: KeptScan;
  onAdded(path: string, id: string): void;
  /** onScanMore leaves the result for a new list, which reads the proposal anew. */
  onScanMore(): void;
  onScanStart?(): void;
  onShowHidden(show: boolean): void;
  onShowRecord?(): void;
  /** onStage hears whether the list is for choosing, a scan of how many places, or its result. */
  onStage(stage: Stage): void;
  /** A failed read of the proposal; `items` is then the last one read. */
  readError?: Error;
  /** reload reads the proposal again. */
  reload(): Promise<unknown>;
  showHidden: boolean;
}) {
  const queryClient = useQueryClient();
  const router = useRouter();
  // A tick the person changed; an untouched entry follows the server's recommendation.
  const [ticks, setTicks] = useState<Record<string, boolean>>({});
  const [states, setStates] = useState<Record<string, RunState>>(kept?.states ?? {});
  const [phase, setPhase] = useState<Phase>(kept ? "ended" : "choosing");
  // From the moment Scan is pressed the choices are locked, so the scan sends them as shown.
  const [starting, setStarting] = useState(false);
  const [scanTimes, setScanTimes] = useState<{ started: number; ended?: number }>(kept?.times ?? { started: 0 });
  // The entries of the scan and the rows they were shown in, kept as they were when it began, so a
  // proposal read again meanwhile never changes a running scan or its result.
  const [scanned, setScanned] = useState<Mount[]>(kept?.scanned ?? []);
  const [scanPlaces, setScanPlaces] = useState<Place[]>(kept?.places ?? []);
  // A marker box the person ticked, by path; an untouched one stays unticked, so Scan writes a
  // marker only where the person asked for one.
  const [markerTicks, setMarkerTicks] = useState<Record<string, boolean>>({});
  // What became of each marker Scan asked for, by path.
  const [markers, setMarkers] = useState<Record<string, MarkerOutcome>>(kept?.markers ?? {});
  // The machine whose page the result opens, once the scan has ended on one.
  const [machine, setMachine] = useState(kept?.machine);
  // What the running scan has come to, which its end reads after the last state was set.
  const outcome = useRef<ScanOutcome>({ markers: {}, states: {} });
  // The runs the scan waits for before it ends.
  const pending = useRef<Promise<void>[]>([]);
  // Whether the left-out rows are shown; ticked ones stay shown either way.
  // Showing the hidden mounts was asked for with the left-out rows shown, so they open shown.
  const [showLeftOut, setShowLeftOut] = useState(showHidden);
  const name = useRecordMachineName(canName);
  const scanCount = phase === "scanning" ? scanRowsOf(scanPlaces, scanned).length : 0;
  useEffect(() => onStage({ phase, places: scanCount }), [onStage, phase, scanCount]);
  // Following an inventory stops when the page goes away.
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  const isAdded = (item: Mount) => Boolean(item.storage_id || addedIDs[item.path]);
  const isTicked = (item: Mount) => !isAdded(item) && (ticks[item.path] ?? item.recommendation === "add");
  const ticked = items.filter(isTicked);
  const parents = useMemo(() => scannedParents(items), [items]);
  // The rows are decided when a proposal is shown, so ticking never moves an entry between rows.
  const places = useMemo(() => placeRows(items, parents, (item) => isAdded(item) || item.recommendation === "add"), [items, parents]);
  const writesMarker = (item: Mount) => {
    const choice = markerChoice(item);
    return canMark && choice.offered && markerTicks[item.path] === true;
  };
  const container = items.some((item) => item.container_root);

  function setState(path: string, state: RunState) {
    outcome.current.states[path] = state;
    if (mounted.current) setStates((current) => ({ ...current, [path]: state }));
  }

  async function scan() {
    // The scan holds the page from the moment Scan is pressed, so storage that appears while the
    // name is being saved cannot replace it.
    onScanStart?.();
    setStarting(true);
    // A changed name is the machine's before the first Filesystem is added; a refused one adds nothing.
    const saved = await name.save();
    if (!mounted.current) return;
    setStarting(false);
    if (!saved) return;

    const chosen = ticked;
    const started = Date.now();
    outcome.current = { markers: {}, states: {} };
    setScanned(chosen);
    setScanPlaces(places);
    setPhase("scanning");
    setScanTimes({ started });
    setStates(Object.fromEntries(chosen.map((item) => [item.path, { step: "waiting" } as RunState])));

    // Adding is one entry at a time, in list order; the listings then run side by side.
    pending.current = [];
    for (const item of chosen) {
      const listing = await addOne(item);
      // A machine with no name refuses every add alike, so the scan stops for a name.
      if (listing === NAME_REQUIRED) return stopForName();
      if (listing) pending.current.push(followOne(item.path, listing));
    }

    await endScan(chosen, places, started);
  }

  // endScan waits for every run the scan has, then keeps the finished scan for its machine's
  // page and opens that page when nothing failed; otherwise, or where the server has no machine
  // page, the result stays.
  async function endScan(chosen: Mount[], rows: Place[], started: number) {
    await Promise.all(pending.current.splice(0));
    if (!mounted.current) return;
    const { machineID } = outcome.current;
    const name = canOpenMachine && machineID ? await machineName(machineID) : undefined;
    if (!mounted.current) return;

    const times = { started, ended: Date.now() };
    const { markers: outcomes, states: ended } = outcome.current;
    const reads = [recordKeys.all, storageKeys.all, machineKeys.all, ["prefix"]].map((queryKey) => queryClient.invalidateQueries({ queryKey }));

    const added = Object.fromEntries(chosen.flatMap((item) => {
      const state = ended[item.path];
      return state && "id" in state && state.id ? [[item.path, state.id]] : [];
    }));
    const failed = chosen.filter((item) => ended[item.path]?.step === "failed").length;
    const markersFailed = Object.values(outcomes).filter((marker) => marker.outcome === "failed").length;
    const clean = failed === 0 && markersFailed === 0 && chosen.every((item) => ["measured", "listed"].includes(ended[item.path]?.step ?? ""));
    const opens = name !== undefined && Object.keys(added).length > 0;
    if (opens) {
      const kept: KeptScan = { addedIDs: { ...addedIDs, ...added }, machine: name, markers: outcomes, places: rows, scanned: chosen, states: ended, times };
      const heading = resultHeading(resultRows(rows, chosen, ended, outcomes), elapsedOf(times));
      keepScan({ kept, machine: name, summary: { heading, failed, markersFailed, guided } });
      if (clean) {
        armNotice();
        void router.navigate({ href: machineHref(name) });
        return;
      }
    }

    setMachine(opens ? name : undefined);
    setScanTimes(times);
    setPhase("ended");
    await Promise.all(reads);
  }

  // machineName is the current name of the machine the adds placed the Filesystems on, from
  // the machines list, so a name changed meanwhile is the one its page has.
  async function machineName(id: string): Promise<string | undefined> {
    try {
      const machines = await queryClient.fetchQuery({ ...machineListQuery, staleTime: 0 });
      return machines.find((machine) => machine.id === id)?.slug;
    } catch {
      return undefined;
    }
  }

  // stopForName returns to the list, with its ticks, when the first add found the machine
  // without a name, and asks for one beside the field.
  function stopForName() {
    if (!mounted.current) return;
    setPhase("choosing");
    setStates({});
    setScanned([]);
    setScanPlaces([]);
    name.requireName();
  }

  // addOne adds one entry by its mount point alone, with no slug, and requests its inventory.
  // mount_only refuses a folder that is no longer a mount, as after an unmount since the list
  // was read, rather than registering it on the filesystem that holds it.
  // It never throws, so one failure leaves the next entry to run; it returns what the entry's
  // listing needs, nothing on failure, or NAME_REQUIRED when the machine has no name.
  async function addOne(item: Mount): Promise<Started | typeof NAME_REQUIRED | undefined> {
    setState(item.path, { step: "adding" });
    let id: string | undefined;
    try {
      const request = storageBody({
        member: "filesystem",
        settings: {
          path: item.path,
          mount_only: true,
          ...(writesMarker(item) ? { write_marker: true } : {}),
        },
      });
      const { storage, marker } = await addStorage(request);
      id = storage.id;
      outcome.current.machineID ??= storageSettings(storage, "filesystem")?.machine_id;
      if (mounted.current) onAdded(item.path, id);
      const written = marker;
      if (written) outcome.current.markers[item.path] = written;
      if (written && mounted.current) setMarkers((current) => ({ ...current, [item.path]: written }));
      // The first Filesystem added creates the record's own machine, which places every Filesystem.
      void queryClient.invalidateQueries({ queryKey: machineKeys.record, exact: true });
      // A listing's time counts from when it was asked for, however long the request is held.
      const since = Date.now();
      const { inventory } = await createInventory(id, false);
      setState(item.path, { step: "listing", id, since, ...listedSoFar(inventory) });
      return { id, inventoryID: inventory.id, since };
    } catch (error) {
      if (!id && error instanceof APIFailure && error.code === "SLUG_REQUIRED" && error.body.details.resource === "machine") return NAME_REQUIRED;
      setState(item.path, { step: "failed", at: id ? "list" : "add", message: addFailure(error), id });
      return undefined;
    }
  }

  // followOne follows the entry's listing and measures it from its inventory once. It never throws.
  async function followOne(path: string, started: Started): Promise<void> {
    await followListing(queryClient, started, {
      alive: () => mounted.current,
      canFollow,
      canMeasure,
      setState: (state) => setState(path, state),
    });
  }

  const nameLine = <MachineNameLine container={container} editable={phase === "choosing" && !starting} field={name} />;
  const entryOf = (item: Mount): ScannedEntry => ({ item, marker: markers[item.path], state: states[item.path] });
  const scanRows = resultRows(scanPlaces, scanned, states, markers);

  if (phase === "ended") {
    return <>
      {nameLine}
      <ScanResult
        elapsed={elapsedOf(scanTimes)}
        entries={scanned.map(entryOf)}
        machine={machine}
        onScanMore={onScanMore}
        onShowRecord={onShowRecord}
        rows={scanRows}
      />
    </>;
  }

  if (phase === "scanning") {
    return <>
      {nameLine}
      <ScanStrip rows={scanRows} startedAt={scanTimes.started} />
      <div className="panel"><ul aria-label="Scanning" className="setup-list">
        {scanRows.map(({ entry, own, members }) => <li key={entry.item.path}>
          <ScanRow entry={entry} members={members} own={own} />
        </li>)}
      </ul></div>
    </>;
  }

  const readOnly = !canScan || starting;
  const leftOut = places.filter((place) => place.leftOut);
  // A left-out row the person ticked or unticked stays, so a choice never vanishes under the pointer.
  const chosen = (place: Place) => [place.entry, ...place.members].some((item) => isTicked(item) || item.path in ticks);
  const shown = places.filter((place) => !place.leftOut || showLeftOut || chosen(place));
  const hiddenCount = leftOut.filter((place) => !shown.includes(place)).length;
  // Scan counts places, the rows the person sees ticked: those scanned or holding a scanned entry.
  const placeCount = places.filter((place) => [place.entry, ...place.members].some(isTicked)).length;

  const list = <>
    {readError && <ReadFailure error={readError} reload={reload} />}

    {items.length === 0
      ? <p className="secondary">No drives or mounts are available to suggest.</p>
      : shown.length > 0 && <div className="panel"><ul aria-label="Places to scan" className="setup-list">
        {shown.map((place) => <li key={place.entry.path}>
          <PlaceRow
            addedID={(item) => item.storage_id ?? addedIDs[item.path]}
            marker={(item) => (canMark ? markerChoice(item) : { offered: false })}
            markerTicked={writesMarker}
            onMarkerTick={(item, on) => setMarkerTicks((current) => ({ ...current, [item.path]: on }))}
            onTick={(item, on) => setTicks((current) => ({ ...current, [item.path]: on }))}
            place={place}
            readOnly={readOnly}
            ticked={isTicked}
          />
        </li>)}
      </ul></div>}

    {(leftOut.length === 0 || showLeftOut) && <label className="add-storage-check window-choice setup-hidden-toggle">
      <input checked={showHidden} disabled={starting} onChange={(event) => {
        const checked = event.target.checked;
        if (checked) setShowLeftOut(true);
        onShowHidden(checked);
      }} type="checkbox" />
      <span>Show places usually hidden from this list</span>
    </label>}
    {leftOut.length > 0 && (showLeftOut
      ? <Button className="setup-more" onClick={() => setShowLeftOut(false)} variant="ghost">Hide unselected places</Button>
      : hiddenCount > 0 && <Button className="setup-more" onClick={() => setShowLeftOut(true)} variant="ghost">{`Show ${count(hiddenCount, "other place")}`}</Button>)}
  </>;
  const explain = "Reads names, sizes and dates, never file contents. By default, Varve keeps the inventory in use and the one it replaced for each Filesystem.";
  const markerCount = ticked.filter(writesMarker).length;
  const scanButton = canScan && <>
    {placeCount > 0 && <p className="setup-explain" id="setup-scan-plan">{scanPlan(placeCount, markerCount)}</p>}
    <div className="add-storage-actions">
      <Button aria-describedby={placeCount > 0 ? "setup-scan-plan" : undefined} disabled={ticked.length === 0 || starting || name.saving} onClick={() => void scan()}>{`Scan ${count(placeCount, "place")}`}</Button>
    </div>
  </>;

  if (!guided) {
    return <>
      {nameLine}
      {list}
      <p className="setup-explain">{explain}</p>
      {scanButton}
    </>;
  }

  // The guided steps are numbered as shown: without a name to give, choosing is the first.
  const named = canName && !name.failed;
  const chooseStep = named ? 2 : 1;
  return <>
    {named && <SetupStep number={1} title="Name this machine">
      <MachineNameLine container={container} editable={!starting} field={name} guided />
      <p className="setup-step-line">Choose a name you'll recognize later. If you call it <code>laptop</code>, Varve will show paths like <code>laptop:/people/alice</code>.</p>
    </SetupStep>}
    <SetupStep line="Varve has suggested some disks and shared folders on this machine. Tick the ones you want to scan. Open a row to see what else it includes." number={chooseStep} title="Choose places to scan">
      {list}
    </SetupStep>
    {canScan
      ? <SetupStep line="Varve reads file and folder names, sizes and dates. It skips file contents. By default, Varve keeps the inventory in use and the one it replaced for each Filesystem." number={chooseStep + 1} title="Scan">
        {scanButton}
      </SetupStep>
      : <p className="setup-explain">{explain}</p>}
  </>;
}

/**
 * scanPlan says what Scan will do with the places ticked now: it reads names and sizes, and writes
 * only the markers the person ticked.
 */
function scanPlan(places: number, markers: number) {
  const scans = `Scans ${count(places, "place")}: reads file names and sizes`;
  return markers === 0
    ? `${scans}, writes nothing.`
    : `${scans}, and writes ${count(markers, "marker")} (.varveio-fs), nothing else.`;
}

/**
 * SetupStep is one numbered step of the guided first run: a heading with its number in its
 * text, so a screen reader reads the steps in order, one line of plain explanation when the
 * line goes under the heading, and the step's controls.
 */
function SetupStep({ children, line, number, title }: { children: ReactNode; line?: string; number: number; title: string }) {
  return <div className="setup-step">
    <h2 className="setup-step-title"><span className="setup-step-number">{number}</span> {title}</h2>
    {line && <p className="setup-step-line">{line}</p>}
    {children}
  </div>;
}

/**
 * placeRows shows taken places first, then unticked disks, then left-out rows, preserving
 * proposal order within each group. Other nested entries belong to the nearest row above them.
 */
function placeRows(items: Mount[], parents: Map<string, Mount>, taken: (item: Mount) => boolean): Place[] {
  const ancestors = (item: Mount) => {
    const found: Mount[] = [];
    for (let parent = parents.get(item.path); parent; parent = parents.get(parent.path)) found.push(parent);
    return found;
  };
  const rows = new Map<string, Place>();
  const untickedDisks: Place[] = [];
  for (const item of items) {
    const above = ancestors(item);
    if (taken(item) && !above.some(taken)) rows.set(item.path, { entry: item, members: [], leftOut: false });
    else if (!taken(item) && item.recommendation === "skip" && item.kind === "local" && !item.covered_by && !item.docker_volume) {
      const row: Place = { entry: item, members: [], leftOut: false };
      rows.set(item.path, row);
      untickedDisks.push(row);
    } else if (above.length === 0) rows.set(item.path, { entry: item, members: [], leftOut: true });
  }
  for (const item of items) {
    if (rows.has(item.path)) continue;
    const owner = ancestors(item).find((ancestor) => rows.has(ancestor.path));
    if (owner) rows.get(owner.path)!.members.push(item);
  }
  const all = [...rows.values()];
  return [...all.filter((row) => taken(row.entry)), ...untickedDisks, ...all.filter((row) => row.leftOut)];
}

/** ScanPlace is a row of the list that holds a scanned entry, with only its scanned entries. */
type ScanPlace = { place: Place; own: boolean; members: Mount[] };

/** scanRowsOf are the rows of the list that hold a scanned entry: the places of a scan. */
function scanRowsOf(places: Place[], scanned: Mount[]): ScanPlace[] {
  const paths = new Set(scanned.map((item) => item.path));
  return places.flatMap((place) => {
    const own = paths.has(place.entry.path);
    const members = place.members.filter((member) => paths.has(member.path));
    return own || members.length > 0 ? [{ place, own, members }] : [];
  });
}

/** resultRows are the places of a scan with what became of each scanned entry in them. */
function resultRows(places: Place[], scanned: Mount[], states: Record<string, RunState>, markers: Record<string, MarkerOutcome>): ResultRowData[] {
  const entryOf = (item: Mount): ScannedEntry => ({ item, marker: markers[item.path], state: states[item.path] });
  return scanRowsOf(places, scanned).map(({ place, own, members }) => ({ entry: entryOf(place.entry), own, members: members.map(entryOf) }));
}

/** scannedIn are the scanned entries of a row: its own when scanned, then those inside it. */
const scannedIn = (row: ResultRowData) => [...(row.own ? [row.entry] : []), ...row.members];

/** elapsedOf is how long a scan took, in seconds. */
const elapsedOf = (times: KeptScan["times"]) => ((times.ended ?? times.started) - times.started) / 1000;

const isCompleted = (entry: ScannedEntry) => entry.state?.step === "measured" || entry.state?.step === "listed";
const isStarted = (entry: ScannedEntry) => entry.state?.step === "started";

/**
 * resultHeading is the one sentence that says what a scan did, in places: those in which a
 * listing completed, else those in which one only started, else that none could be scanned.
 * The result and the machine's notice both say it.
 */
function resultHeading(rows: ResultRowData[], elapsed: number) {
  const entries = rows.flatMap(scannedIn);
  const placesWith = (test: (entry: ScannedEntry) => boolean) => rows.filter((row) => scannedIn(row).some(test)).length;

  if (entries.some(isCompleted)) return `Varve scanned ${count(placesWith(isCompleted), "place")} in ${formatElapsed(elapsed)}.`;
  if (entries.some(isStarted)) return `Varve started listing ${count(placesWith(isStarted), "place")}.`;
  return `Varve could not scan ${rows.length === 1 ? "the place" : `any of the ${rows.length} places`}.`;
}

/**
 * ScanStrip is the whole scan's progress: the runs' strip over the places, with the figures
 * summed across scans under *Scan details*.
 */
function ScanStrip({ rows, startedAt }: { rows: ResultRowData[]; startedAt: number }) {
  return <RunStrip details="Scan details" label="Scan progress" noun="items listed across scans" rows={rows.map(scannedIn)} startedAt={startedAt} />;
}

/** ScannedEntry is one entry of a scan, with what became of its marker when Scan asked for one. */
type ScannedEntry = { item: Mount; marker?: MarkerOutcome; state?: RunState };

/** ResultRow is a row of the list that held a scanned entry: its own entry, scanned or not, and the scanned entries that belong to it. */
type ResultRowData = { entry: ScannedEntry; own: boolean; members: ScannedEntry[] };

/** measuredBytes is a scanned entry's space on disk, the size its row shows, or -1 where it has none. */
const measuredBytes = (entry: ScannedEntry) => (entry.state?.step === "measured" ? entry.state.allocated ?? -1 : -1);
const bySize = (left: ScannedEntry, right: ScannedEntry) => measuredBytes(right) - measuredBytes(left);
/**
 * ScanRow is one row of the list while it scans: its own entry's run when that is scanned, and
 * the runs of the scanned entries that belong to it.
 */
function ScanRow({ entry, members, own }: { entry: ScannedEntry; members: ScannedEntry[]; own: boolean }) {
  return <RunRow
    added
    members={members.map((member) => ({ key: member.item.path, state: member.state, title: <EntryTitle item={member.item} parent={entry.item} /> }))}
    name={titleOf(entry.item)}
    own={own}
    state={entry.state}
    title={<EntryTitle item={entry.item} />}
  />;
}

/**
 * ScanResult replaces the scanning rows once every entry has ended: what happened in one
 * sentence, then the rows that held a scanned entry, those whose own entry has a size largest
 * first, each with its own size and a bar of it against the largest (sizes of separate scans
 * are never added up), and the entries inside each behind its chevron. Its primary button opens
 * the machine the scan was recorded on, where the server has its page, else the record.
 */
function ScanResult({ elapsed, entries, machine, onScanMore, onShowRecord, rows }: { elapsed: number; entries: ScannedEntry[]; machine?: string; onScanMore(): void; onShowRecord?(): void; rows: ResultRowData[] }) {
  const router = useRouter();
  const done = entries.filter((entry) => entry.state && entry.state.step !== "failed");
  const failed = entries.filter((entry) => !entry.state || entry.state.step === "failed");
  const completed = done.filter(isCompleted);
  const started = done.length - completed.length;
  const largest = Math.max(0, ...done.map(measuredBytes));
  const noTotal = (reason: NoTotal) => completed.filter((entry) => entry.state?.step === "listed" && entry.state.reason === reason).length;
  const unmeasured = noTotal("unmeasured") + noTotal("unreported");
  const one = (n: number, single: string, plural: string) => (n === 1 ? single : plural);
  const sized = rows.filter((row) => row.own && measuredBytes(row.entry) >= 0).sort((left, right) => bySize(left.entry, right.entry));
  const ordered = [...sized, ...rows.filter((row) => !sized.includes(row))];

  return <>
    <div className="setup-result-summary" role="status">
      <p className="setup-result-heading">{resultHeading(rows, elapsed)}</p>
      {completed.length > 0 && started > 0 && <p className="secondary">{one(started, "One more listing", `${started} more listings`)} started; this server does not let the page follow {one(started, "it, so its inventories page shows how it goes", "them, so their inventories pages show how they go")}.</p>}
      {unmeasured > 0 && <p className="secondary">{one(unmeasured, "One was", `${unmeasured} were`)} listed to the end, but no total is available for {one(unmeasured, "it", "them")} yet; {one(unmeasured, "its", "their")} sizes are in {one(unmeasured, "its", "their")} Overview.</p>}
      {failed.length > 0 && <p className="secondary">{failed.length === 1 ? "One" : failed.length} could not be scanned; see why below.</p>}
    </div>

    {ordered.length > 0 && <div className="panel"><ul aria-label="Scanned places" className="setup-list">
      {ordered.map((row) => <li key={row.entry.item.path}><ResultPlace largest={largest} row={row} /></li>)}
    </ul></div>}

    <div className="add-storage-actions">
      {machine
        ? <Button onClick={() => {
          armNotice();
          void router.navigate({ href: machineHref(machine) });
        }}>Open the machine</Button>
        : <Button onClick={() => (onShowRecord ? onShowRecord() : void router.navigate({ to: "/" }))}>Open the record</Button>}
      <Button onClick={onScanMore} variant="outline">Scan more</Button>
    </div>
  </>;
}

/** markerFailed says whether a marker Scan asked for was not written. */
const markerFailed = (entry: ScannedEntry) => entry.marker?.outcome === "failed";

/**
 * ResultPlace is one row of the result: its own entry's outcome, or how many scans are inside
 * it, then how those went and how many markers could not be written, all shown while folded.
 * Its details hold the marker outcomes and the entries inside, largest first.
 */
function ResultPlace({ largest, row: { entry, members, own } }: { largest: number; row: ResultRowData }) {
  const [open, toggle] = useOpen(members.filter(hasFailed).length);
  const markersFailed = [entry, ...members].filter(markerFailed).length;
  const facts = [
    ...(own ? [] : [`${count(members.length, "scan")} inside`]),
    ...insideCounts(members),
    ...(markersFailed > 0 ? [`${count(markersFailed, "marker")} could not be written`] : []),
  ];
  const outcomes = own && entry.marker;
  const inside = [...members].sort(bySize);

  return <>
    <ResultLine entry={entry} extra={facts} here={members.length > 0} largest={largest} own={own}>
      {(members.length > 0 || outcomes) && <Disclosure name={titleOf(entry.item)} onToggle={toggle} open={open} />}
    </ResultLine>
    {open && <div className="setup-inside">
      {outcomes && <p className="setup-facts setup-outcome">{markerSentence(entry.marker!)}</p>}
      {inside.length > 0 && <ul className="setup-list">
        {inside.map((member) => <li key={member.item.path}>
          <ResultLine entry={member} largest={largest} own parent={entry.item} />
          {member.marker && <p className="setup-facts setup-outcome">{markerSentence(member.marker)}</p>}
        </li>)}
      </ul>}
    </div>}
  </>;
}

/** EntryTitle is an entry's title: a macOS volume's name over its path, else its path; inside a row, its path inside the row's entry. */
function EntryTitle({ href, item, parent }: { href?: string; item: Mount; parent?: Mount }) {
  const name = parent ? undefined : volumeName(item);
  const text = parent ? below(parent, item) : name ?? item.path;
  const className = name ? "setup-title" : "setup-title font-mono";
  return <>
    {href ? <LocationLink className={className} href={href}>{text}</LocationLink> : <p className={className}>{text}</p>}
    {name && <p className="setup-facts font-mono">{item.path}</p>}
  </>;
}

/** titleOf is the words an entry's row is named by. */
function titleOf(item: Mount) {
  return volumeName(item) ?? item.path;
}

/**
 * ResultLine is an entry's title and one line under it: its size, labelled *here* when scans
 * inside it are shown with it, or why it has no total, or its failure; then `extra`.
 */
function ResultLine({ children, entry, extra = [], here = false, largest, own, parent }: {
  children?: ReactNode;
  entry: ScannedEntry;
  extra?: string[];
  here?: boolean;
  largest: number;
  own: boolean;
  parent?: Mount;
}) {
  const { item, state } = entry;
  const filesystemHref = useFilesystemHref();
  const id = state && "id" in state ? state.id : item.storage_id ?? undefined;
  const share = own && state?.step === "measured" && state.allocated !== null && largest > 0 ? (state.allocated > 0 ? Math.max(1, Math.round((state.allocated / largest) * 100)) : 0) : undefined;

  return <div className="setup-result">
    <div className="min-w-0">
      <EntryTitle href={id ? filesystemHref(id) : undefined} item={item} parent={parent} />
      <div className="setup-facts">
        {own && state?.step === "measured" && <p title={filesystemSize(state.bytes, state.allocated).title}>{sizeLine(state, here)}</p>}
        {own && state?.step === "measured" && <ReadGaps exclusions={state.exclusions} href={filesystemHref(state.id)} />}
        {own && state?.step === "listed" && <p>
          {listedLine(state)}
          {" · "}<LocationLink href={filesystemHref(state.id, { view: "overview" })}>See sizes in Overview</LocationLink>
        </p>}
        {own && state?.step === "started" && <p>Listing started · <LocationLink href={inventoriesHref(state.id)}>Follow it</LocationLink></p>}
        {own && state?.step === "failed" && <FailureLine state={state} />}
        {extra.length > 0 && <p>{extra.join(" · ")}</p>}
      </div>
      {share !== undefined && <div aria-hidden className="setup-result-bar"><span style={{ width: `${share}%` }} /></div>}
    </div>
    <div className="setup-end">
      {own && state?.step === "failed" && <Badge className="setup-result-state" variant="destructive">Failed</Badge>}
      {children}
    </div>
  </div>;
}

/**
 * addFailure is why an add or its listing request failed, with the line that moves a Filesystem
 * recorded at another path to this disk when its marker names one.
 */
function addFailure(error: unknown) {
  const move = markerMove(error);
  return move ? `${refusalSentence(error)} ${move}` : refusalSentence(error);
}

/** NAME_REQUIRED is addOne's answer when the server refused the add because the machine has no name. */
const NAME_REQUIRED = "name-required";

/** volumeName is the name an entry is titled by, such as a macOS volume's. */
function volumeName(item: Mount) {
  return item.label ?? undefined;
}

/** dockerVolumeName is the Docker volume an entry mounts, which is only ever a note. */
function dockerVolumeName(item: Mount) {
  return item.docker_volume || undefined;
}

/**
 * scannedParents maps each nested entry to the listed entry it is mounted under: the entry
 * its `under` names, when that is not `/` and the entry's path lies below that entry's path,
 * component by component. An entry with a name of its own, or one the server places under
 * another whose path does not contain it (a macOS volume under the boot disk through a
 * firmlink), is inside nothing.
 */
function scannedParents(items: Mount[]): Map<string, Mount> {
  const byPath = new Map(items.map((item) => [item.path, item]));
  const parents = new Map<string, Mount>();
  for (const item of items) {
    const parent = item.parent_path === null ? undefined : byPath.get(item.parent_path);
    if (parent && parent.path !== "/" && item.label === null && item.path.startsWith(`${parent.path}/`)) parents.set(item.path, parent);
  }
  return parents;
}

/** below is an entry's path inside its parent's, without the leading slash. */
function below(parent: Mount, item: Mount) {
  return item.path.slice(parent.path.length).replace(/^\/+/, "");
}

/**
 * PlaceRow is one row of the list to choose from: its checkbox, title and one caption line of
 * what it is, how many volumes it includes that are scanned separately, and whether scanning it
 * counts files twice, then a quiet line while a marker will be written for it or an entry in
 * it. Its chevron opens, in place, its technical facts, its marker box and the entries that
 * belong to it, each with its checkbox, reason, technical facts and marker box.
 */
function PlaceRow({ addedID, marker, markerTicked, onMarkerTick, onTick, place, readOnly, ticked }: {
  /** The ID of the Filesystem an entry already is, or that this page added for it. */
  addedID(item: Mount): string | undefined;
  /** The marker checkbox an entry offers, shown while it is ticked. */
  marker(item: Mount): ReturnType<typeof markerChoice>;
  markerTicked(item: Mount): boolean;
  onMarkerTick(item: Mount, on: boolean): void;
  onTick(item: Mount, on: boolean): void;
  place: Place;
  readOnly: boolean;
  ticked(item: Mount): boolean;
}) {
  const [open, toggle] = useOpen(0);
  const { entry, members } = place;
  const insideTicked = members.filter(ticked).length;
  const marksOwn = ticked(entry) && markerTicked(entry);
  const marksInside = members.filter((item) => ticked(item) && markerTicked(item)).length;
  const caption = [kindWords(entry)];
  if (insideTicked > 0) caption.push(`Includes ${count(insideTicked, "volume")} that Varve will scan separately`);
  if (ticked(entry) && entry.covered_by) caption.push("Scanning both counts these files twice");
  // What is scanned inside a place is a volume; the place itself is *here*.
  const markerLine = marksInside === 0 ? (marksOwn ? markerWill(entry) : undefined)
    : `Varve will write a small file ${marksOwn ? "here and " : ""}in ${count(marksInside, "volume")} inside so it can recognize ${marksOwn || marksInside > 1 ? "them" : "it"} elsewhere.`;

  return <>
    <div className="setup-row">
      <Tick added={addedID(entry)} item={entry} label={titleOf(entry)} onTick={(on) => onTick(entry, on)} readOnly={readOnly} ticked={ticked(entry)} />
      <div className="min-w-0">
        <EntryTitle item={entry} />
        <div className="setup-facts" id={factsID(entry)}>
          <p>{caption.join(" · ")}{addedID(entry) && <> · <AddedLink id={addedID(entry)!} /></>}</p>
          {!addedID(entry) && entry.recommendation === "add" && <p>Recommended</p>}
          {markerLine && <p>{markerLine}</p>}
        </div>
      </div>
      <div className="setup-end"><Disclosure name={titleOf(entry)} onToggle={toggle} open={open} /></div>
    </div>
    {open && <div className="setup-inside">
      <div className="setup-facts"><p>{technicalLine(entry)}</p></div>
      <MarkerBox choice={marker(entry)} item={entry} onTick={onMarkerTick} readOnly={readOnly} shown={ticked(entry)} ticked={markerTicked(entry)} />
      {members.length > 0 && <ul aria-label={`Inside ${titleOf(entry)}`} className="setup-list">
        {members.map((member) => <li key={member.path}><div className="setup-row">
          <Tick added={addedID(member)} item={member} label={below(entry, member)} onTick={(on) => onTick(member, on)} readOnly={readOnly} ticked={ticked(member)} />
          <div className="min-w-0">
            <EntryTitle item={member} parent={entry} />
            <div className="setup-facts" id={factsID(member)}>
              <p>{memberReason(member, ticked(member))}{addedID(member) && <> · <AddedLink id={addedID(member)!} /></>}</p>
              {!addedID(member) && member.recommendation === "add" && <p>Recommended</p>}
              <p>{technicalLine(member)}</p>
            </div>
            <MarkerBox choice={marker(member)} item={member} onTick={onMarkerTick} readOnly={readOnly} shown={ticked(member)} ticked={markerTicked(member)} />
          </div>
        </div></li>)}
      </ul>}
    </div>}
  </>;
}

/** factsID names an entry's facts for its checkbox; an ID holds no space, which a mount path may. */
function factsID(item: Mount) {
  return `mount-${encodeURIComponent(item.path)}-facts`;
}

/** Tick is an entry's checkbox, or *Added* in its place when it is a Filesystem. */
function Tick({ added, item, label, onTick, readOnly, ticked }: { added?: string; item: Mount; label: string; onTick(on: boolean): void; readOnly: boolean; ticked: boolean }) {
  if (added || readOnly) return <span aria-hidden className="setup-check" />;
  return <input aria-describedby={factsID(item)} aria-label={label} checked={ticked} className="setup-check" onChange={(event) => onTick(event.target.checked)} type="checkbox" />;
}

/** MarkerBox is an entry's marker checkbox, shown while the entry is ticked and the server offers one. */
function MarkerBox({ choice, item, onTick, readOnly, shown, ticked }: { choice: ReturnType<typeof markerChoice>; item: Mount; onTick(item: Mount, on: boolean): void; readOnly: boolean; shown: boolean; ticked: boolean }) {
  if (!shown || readOnly || !choice.offered) return null;
  return <label className="add-storage-check setup-marker">
    <input checked={ticked} onChange={(event) => onTick(item, event.target.checked)} type="checkbox" />
    <span>{markerLabel(choice.share)}</span>
  </label>;
}

/** markerWill says, under a row, that a marker will be written for its own entry. */
function markerWill(item: Mount): ReactNode {
  if (item.kind === "host_share") return "Varve will write a small file here so it can recognize this same folder from the host machine.";
  if (item.kind === "network") return "Varve will write a small file here so it can recognize this share elsewhere.";
  return "Varve will write a small file here so it can recognize this volume elsewhere.";
}

/** memberReason is an entry's line inside its row: what it is, and why it is or is not scanned on its own. */
function memberReason(item: Mount, ticked: boolean): ReactNode {
  const parts: ReactNode[] = [kindWords(item)];
  if (item.covered_by) parts.push(ticked ? "Scanning both counts these files twice" : <>already counted in <span className="font-mono">{item.covered_by}</span></>);
  else if (ticked) parts.push("scanned separately");
  return parts.map((part, index) => <span key={index}>{index > 0 && " · "}{part}</span>);
}

/** kindWords says what a mount is in a newcomer's words. */
function kindWords(item: Mount) {
  if (dockerVolumeName(item)) return "Docker volume";
  return item.container_root ? "This container's own files"
    : item.kind === "host_share" ? "Folder shared from the host"
    : item.kind === "network" ? "Network share"
    : item.kind === "memory" ? "Memory"
    : item.kind === "fuse" ? "Mounted by a program"
    : "Local disk";
}

/**
 * technicalLine is an entry's technical facts, each only when it applies: its type, the
 * Docker volume's name, and what its scan leaves out or loses.
 */
function technicalLine(item: Mount): ReactNode {
  const notes: ReactNode[] = [];
  if (item.filesystem_type) notes.push(item.filesystem_type);
  const docker = dockerVolumeName(item);
  if (docker) notes.push(<>volume <span className="font-mono">{docker}</span></>);
  if (item.recommendation === "hide") notes.push("usually hidden");
  if (item.covered_by) notes.push(<>already counted in <span className="font-mono">{item.covered_by}</span></>);
  if (item.container_root) notes.push("lost when the container is rebuilt");
  if (item.omitted_mount_count > 0) notes.push(`its scan skips ${count(item.omitted_mount_count, "nested mount")}`);
  if (item.omitted_reason === "sealed_system") notes.push("macOS's sealed system volume is not included");
  const space = item.space;
  if (space) notes.push(`${formatBytes(space.available_bytes)} free of ${formatBytes(space.total_bytes)}`);
  return notes.map((note, index) => <span key={index}>{index > 0 && " · "}{note}</span>);
}
