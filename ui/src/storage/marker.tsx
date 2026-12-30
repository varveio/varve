import { useEffect, useState } from "react";
import type { Mount } from "../api/v1/machines";
import { APIFailure } from "../api/v1/request";
import type { MarkerOutcome } from "../api/v1/storage";
import { Notice } from "../components/ui/region";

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

/** ShellSystem is the kind of shell a command is quoted for: Windows's, or a POSIX one. */
export type ShellSystem = "windows" | "posix";

/**
 * clientSystem is the system the browser says it runs on, whose shell will read a command copied
 * from the page; undefined when the browser does not say.
 */
export function clientSystem(): ShellSystem | undefined {
  const agentData = (navigator as Navigator & { userAgentData?: { platform?: string } }).userAgentData;
  const said = agentData?.platform || navigator.platform || navigator.userAgent;
  if (!said) return undefined;

  return /\bWin(dows|32|64)\b/.test(said) ? "windows" : "posix";
}

/**
 * markerMove is, for a disk whose marker names a Filesystem of this machine recorded at another
 * path, the line that moves that Filesystem to this disk, built from the refusal's details: the
 * server's sentence names no command, since only a client knows the shell that will read it. The
 * path is quoted for the client's own system; where that system is not known, or its shell cannot
 * be given the path, there is no line.
 */
export function markerMove(error: unknown, system = clientSystem()) {
  if (!(error instanceof APIFailure) || error.code !== "MARKER_CONFLICT" || error.body.details.reason !== "recorded_elsewhere") return undefined;
  const { slug, found_path: found } = error.body.details;
  if (typeof slug !== "string" || typeof found !== "string" || system === undefined) return undefined;

  const path = shellWord(found, system);
  return path === undefined ? undefined : `If this is that disk, move it: varve storage edit ${slug} --path ${path}`;
}

// A character a table would replace (api/v1/spec/cli/output-names.md#hostile-names, *Hostile names*), and one no
// shell can be given.
const hostile = /[\p{Cc}\p{Cf}\u2028\u2029]/u;
const untypable = /[\0\p{Cs}]/u;

// A character PowerShell reads inside double quotes, as an expansion, an escape or their end.
const powerShellActive = /[$`"\u201c\u201d\u201e]/;

/**
 * shellWord writes a path as the command line writes a word of a step: as it is when it holds only
 * letters, digits and _ @ % + = : , . / -, and otherwise in single quotes, or in double quotes for
 * Windows, where a backslash is one of those characters. A path with a control or format
 * character is one $'…' word for a POSIX shell, and no word for Windows, whose shells cannot carry
 * it; nor is a path with U+0000 or half a surrogate pair, or, for Windows, one that PowerShell
 * would not read literally inside double quotes ($HOME, a backquote, a double quote).
 */
export function shellWord(path: string, system: ShellSystem) {
  const windows = system === "windows";
  if (untypable.test(path) || (windows && (hostile.test(path) || powerShellActive.test(path)))) return undefined;
  if (hostile.test(path)) return dollarWord(path);
  // PowerShell treats a bare token starting with `@` as splatting, so quote leading `@` on Windows.
  if (path !== "" && (windows ? /^(?!@)[\w@%+=:,./\\-]+$/ : /^[\w@%+=:,./-]+$/).test(path)) return path;

  return windows ? `"${path}"` : `'${path.replaceAll("'", "'\\''")}'`;
}

/**
 * dollarWord writes a path as one $'…' word of a POSIX shell, as the command line does: a backslash,
 * a single quote, a line feed, a tab and a carriage return by their short escapes, every other
 * hostile character as the octal escapes of its UTF-8 bytes, and every other character as it is.
 */
function dollarWord(path: string) {
  const short: Record<string, string> = { "\\": "\\\\", "'": "\\'", "\n": "\\n", "\t": "\\t", "\r": "\\r" };
  let word = "";
  for (const character of path) {
    if (short[character]) word += short[character];
    else if (hostile.test(character)) {
      for (const byte of new TextEncoder().encode(character)) word += `\\${byte.toString(8).padStart(3, "0")}`;
    } else word += character;
  }

  return `$'${word}'`;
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
