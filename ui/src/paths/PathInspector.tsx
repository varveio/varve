import { ChevronDown, ChevronUp, X } from "lucide-react";
import { useQuery } from "@tanstack/react-query";
import { useCanEdit } from "../app/access";
import { useCallback, useRef, useState, type KeyboardEvent, type ReactNode, type RefObject } from "react";
import type { Filesystem } from "../storage/machines";
import type { PathRow } from "../explorer/legacyRows";
import { LocationLink } from "../components/LocationLink";
import { locationName, PathText } from "../components/PathRowParts";
import { Button, buttonVariants } from "../components/ui/button";
import { LoadingRegion, Notice } from "../components/ui/region";
import { pathRecordQuery } from "../explorer/legacyRows";
import { Sheet, SheetClose, SheetContent, SheetTitle } from "../components/ui/sheet";
import { OpenEditorsContext } from "./openEditors";
import { PathRecord, TagsPart, type PathStorage } from "./PathRecord";
import { sentence } from "../lib/utils";
import { middle } from "../attributes/format";
import { printable, printablePath } from "../lib/printable";

type PathInspectorProps = {
  /** finalFocus receives focus when the sheet closes; by default focus returns to where it was. */
  finalFocus?: RefObject<HTMLElement | null>;
  /** keyboard says the sheet was opened from the keyboard, so it opens with its first control focused. */
  keyboard?: boolean;
  /** locationHref is the path's own page, which Open, the card's first control, opens. */
  locationHref?: string;
  /** onOpenPage runs as Open opens the path's page. */
  onOpenPage?(): void;
  /** onNext and onPrevious add row stepping, also on ↓ and ↑; pass null for the end of the list to disable one. */
  onNext?: (() => void) | null;
  onOpenChange(open: boolean): void;
  onPrevious?: (() => void) | null;
  open: boolean;
  path: string;
  /** row is the row the inspector was opened from; it shows at once while the path is read. */
  row?: PathRow | null;
  storage: PathStorage;
  /** filesystems is the Filesystem list the page holds, which names the Filesystems a folder's tags do not reach. */
  filesystems?: Filesystem[];
  /**
   * unregistered is the registration action available for a path the record does not hold.
   */
  unregistered?: { onRegister?(): void; registering?: boolean };
  /** listingFacts shows the measurements from the listing that supplied the row. */
  listingFacts?: ReactNode;
};

/**
 * PathInspector is the card a list opens for one of its rows: the path's record (PathRecord) with
 * where it is, stepping and closing around it. It reads the path's record itself, so it opens at
 * once from the row and shows the server's read once it arrives.
 */
export function PathInspector({ finalFocus, keyboard = false, onOpenChange, open, ...props }: PathInspectorProps) {
  const popup = useRef<HTMLDivElement>(null);
  const [openEditors, setOpenEditors] = useState(0);
  const reportEditor = useCallback((delta: 1 | -1) => setOpenEditors((count) => count + delta), []);

  // Stepping replaces the details and would drop an unsaved draft, so it waits while an editor is open.
  const held = openEditors > 0;
  const onNext = held && props.onNext !== undefined ? null : props.onNext;
  const onPrevious = held && props.onPrevious !== undefined ? null : props.onPrevious;

  // A pointer open focuses the sheet itself, so no control shows a focus ring; a keyboard open focuses
  // the first control, Open, so a second Enter opens the path's page. A list opens the sheet from its
  // own controls, not a trigger of the sheet's, so it says which it was.
  return <Sheet open={open} onOpenChange={onOpenChange}>
    <SheetContent ref={popup} className="path-inspector" finalFocus={finalFocus} initialFocus={(openType) => openType === "keyboard" || keyboard ? true : popup.current} onKeyDown={(event) => stepWithArrows(event, onPrevious, onNext)} showCloseButton={false} side="inspector">
      <OpenEditorsContext.Provider value={reportEditor}>
        {open && <InspectorBody {...props} held={held} onNext={onNext} onPrevious={onPrevious} />}
      </OpenEditorsContext.Provider>
    </SheetContent>
  </Sheet>;
}

// Arrow keys keep their own meaning in text entry and in the sheet's popups.
const ARROW_KEY_OWNERS = "input, textarea, select, [contenteditable='true'], [role='combobox'], [role='listbox'], [role='menu'], [role='radiogroup']";

/** stepWithArrows moves to the previous or next row on ↑ or ↓ unless the focused control uses the key. */
function stepWithArrows(event: KeyboardEvent<HTMLDivElement>, onPrevious: PathInspectorProps["onPrevious"], onNext: PathInspectorProps["onNext"]) {
  const step = event.key === "ArrowUp" ? onPrevious : event.key === "ArrowDown" ? onNext : undefined;
  const target = event.target as HTMLElement;
  if (!step || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
  if (!event.currentTarget.contains(target) || target.closest(ARROW_KEY_OWNERS)) return;

  event.preventDefault();
  // The details remount for the next path; focus inside them moves to the sheet so the keys keep working.
  if (target.closest(".inspector-body")) event.currentTarget.focus({ preventScroll: true });
  step();
}

function InspectorBody({ filesystems, held, listingFacts, locationHref, onNext, onOpenPage, onPrevious, path, row, storage, unregistered }: Omit<PathInspectorProps, "finalFocus" | "keyboard" | "onOpenChange" | "open"> & { held: boolean }) {
  const current = useQuery(pathRecordQuery(storage.id, path));
  const canEdit = useCanEdit();
  // The row's own record shows until the read answers; null means the path is not registered.
  const data = current.data !== undefined ? current.data : row ?? null;
  const record = data?.registered ? data : undefined;
  const stepping = onNext !== undefined || onPrevious !== undefined;
  const heldTitle = held ? "Save or cancel the open edit first" : undefined;

  return <>
    <div className="inspector-header">
      <p className="inspector-trail" title={printable(path ? `${storage.name} / ${path}` : storage.name)}><span>{storage.name}</span>{path && <><span aria-hidden className="dim"> / </span><span className="font-mono"><PathText value={middle(path, 56)} /></span></>}</p>
      <div className="inspector-controls">
        {locationHref && <LocationLink className={buttonVariants({ size: "sm", variant: "outline" })} data-slot="button" href={locationHref} onClick={onOpenPage} title={`Open ${printablePath(path || storage.name)}`}>Open</LocationLink>}
        {stepping && <>
          {/* The ends stay focusable, so stepping onto the last row keeps focus on its control. */}
          <Button aria-label="Previous path" disabled={!onPrevious} focusableWhenDisabled title={heldTitle} onClick={() => onPrevious?.()} size="icon-sm" variant="ghost"><ChevronUp aria-hidden /></Button>
          <Button aria-label="Next path" disabled={!onNext} focusableWhenDisabled title={heldTitle} onClick={() => onNext?.()} size="icon-sm" variant="ghost"><ChevronDown aria-hidden /></Button>
        </>}
        <SheetClose render={<Button aria-label="Close details" size="icon-sm" variant="ghost" />}><X aria-hidden /></SheetClose>
      </div>
    </div>
    <div className="inspector-body">
      <SheetTitle aria-label={path || storage.name} className="inspector-title">{locationName(path, storage.name)}</SheetTitle>
      {!data && current.isPending && <LoadingRegion label="Loading path…" />}
      {current.error && <Notice kind="error">{sentence(current.error.message)}</Notice>}
      {/* Each path owns its drafts; stepping is held while one is open, so a remount never drops one. */}
      {listingFacts}
      {record && <PathRecord
        canEdit={canEdit}
        filesystems={filesystems}
        key={JSON.stringify([storage.id, path])}
        layout="card"
        path={path}
        row={record}
        storage={storage}
      />}
      {(data ? !record : !current.isPending && !current.error) && <>
        <div className="location-unregistered">
          <p className="secondary">This path is not registered</p>
          {unregistered?.onRegister && <Button aria-label="Register this path" disabled={unregistered.registering} onClick={unregistered.onRegister} variant="outline">{unregistered.registering ? "Registering…" : "Register"}</Button>}
        </div>
        {/* The tags the listing says it inherits, read only: setting one would register the path. */}
        {row?.tags && Object.keys(row.tags).length > 0 && <TagsPart canEdit={false} path={path} storage={storage} tags={row.tags} />}
      </>}
    </div>
  </>;
}
