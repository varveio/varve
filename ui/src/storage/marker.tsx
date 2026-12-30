import { useEffect, useState } from "react";
import type { Mount } from "../api/v1/machines";
import { APIFailure } from "../api/v1/request";
import type { MarkerOutcome } from "../api/v1/storage";
import { Notice } from "../components/ui/region";
import { clientSystem, shellWord, type ShellSystem, varveCommand } from "../lib/command";

/** MarkerChoice is whether a volume is offered the marker checkbox, and how it starts. */
export type MarkerChoice = { offered: false } | { offered: true; ticked: boolean; share: boolean };

/**
 * markerChoice is the marker checkbox an entry of the mounts proposal offers: none where the
 * server says no marker can be written (`marker_recommended` null), and otherwise one that
 * starts ticked where the server recommends a marker.
 */
export function markerChoice(item: Mount): MarkerChoice {
  if (item.marker_recommended === null) return { offered: false };
  return { offered: true, ticked: item.marker_recommended, share: item.kind === "network" };
}

/**
 * markerLabel is the marker checkbox's words, which name the file it writes; on a network share
 * they also say where, since others see it there.
 */
export function markerLabel(share: boolean) {
  return share
    ? <>Write <code>.varveio-fs</code> at the top of this share so Varve can recognize it elsewhere</>
    : <>Write <code>.varveio-fs</code> so this volume is recognized elsewhere</>;
}

/** markerSentence says what became of a marker Varve was asked to write. */
export function markerSentence(marker: MarkerOutcome) {
  switch (marker.outcome) {
    case "written": return "Marker written";
    case "present": return "Marker already there";
    case "failed": return `Marker not written: ${markerFailure(marker)}`;
  }
}

/**
 * markerFailure says why a marker could not be created: by its reason where this page has a
 * sentence for it, and otherwise by the server's message, as an error elsewhere on the page is shown.
 */
function markerFailure(marker: MarkerOutcome) {
  const error = marker.error;
  if (!error) return "the server gave no reason";

  return error.details.reason === "not_writable" ? "the mount is read-only, or Varve may not write there" : error.message;
}

/**
 * markerMove is, for a disk whose marker names a Filesystem of this machine recorded at another
 * path, the line that moves that Filesystem to this disk, built from the refusal's details: the
 * server's sentence names no command, since only a client knows the shell that will read it. The
 * path is quoted for the client's own system; where that system is not known, or its shell cannot
 * be given the path, there is no line.
 */
export function markerMove(error: unknown, system: ShellSystem | undefined = clientSystem()) {
  if (!(error instanceof APIFailure) || error.code !== "MARKER_CONFLICT" || error.body.details.reason !== "recorded_elsewhere") return undefined;
  const { slug, found_path: found } = error.body.details;
  if (typeof slug !== "string" || typeof found !== "string" || system === undefined) return undefined;

  if (shellWord(found, system) === undefined) return undefined;
  return `If this is that disk, move it: ${varveCommand(["storage", "edit", slug, "--path", found], { system }).full}`;
}

// The marker outcome of a Filesystem Add storage just added, kept for the page it opens next.
const pending = new Map<string, MarkerOutcome>();

/** rememberMarker keeps a new Filesystem's marker outcome for its page to show once. */
export function rememberMarker(id: string, marker: MarkerOutcome) {
  pending.set(id, marker);
}

/**
 * MarkerNotice shows, once, the marker outcome Add storage kept for this Filesystem; it is gone
 * when the page is opened again.
 */
export function MarkerNotice({ id }: { id: string }) {
  // The outcome belongs to the Filesystem it was kept for; another Filesystem's page takes its own.
  const [shown, setShown] = useState(() => ({ id, marker: pending.get(id) }));
  if (shown.id !== id) setShown({ id, marker: pending.get(id) });
  useEffect(() => {
    pending.delete(id);
  }, [id]);

  const marker = shown.id === id ? shown.marker : undefined;
  if (!marker) return null;
  return <Notice kind={marker.outcome === "failed" ? "warning" : "info"}>{markerSentence(marker)}</Notice>;
}
