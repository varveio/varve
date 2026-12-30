import { Check, Copy } from "lucide-react";
import { type ReactNode, useState } from "react";
import type { PathRow } from "../explorer/legacyRows";
import { copyText } from "../lib/clipboard";
import { printable, printablePart, printablePath } from "../lib/printable";
import { machineAddressPath, type StorageAddress } from "../navigation";
import { Button } from "./ui/button";

/** locationName is a location's visible title: its final component as printablePath writes it, a folder's with its slash, or the storage's name at the root. */
export function locationName(relativePath: string, storage: string) {
  if (!relativePath) return storage;

  const trimmed = relativePath.endsWith("/") ? relativePath.slice(0, -1) : relativePath;
  const name = printablePath(trimmed.split("/").at(-1) || "/");
  return relativePath.endsWith("/") && name !== "/" ? `${name}/` : name;
}

/**
 * PathText styles the parent and final component, and writes what would hide or reorder the name
 * as the command line does (printablePath); highlight ranges are of the path as stored.
 * In a list row the path is one line: the dim parent part gives way first, cut at its end, so
 * the final component stays whole unless it alone is wider than the cell. The copy buttons and
 * the accessible name give the exact path.
 */
export function PathText({ value, ranges = [] }: { value: string; ranges?: [number, number][] }) {
  const trimmedLength = value.replace(/\/+$/, "").length;
  const finalStart = trimmedLength ? value.lastIndexOf("/", trimmedLength - 1) + 1 : 0;

  // The path is two parts, the parent and the final component, so a narrow cell cuts it between them.
  function segment(start: number, end: number) {
    const parts: ReactNode[] = [];
    let cursor = start;

    for (const [rangeStart, rangeEnd] of ranges) {
      const markStart = Math.max(rangeStart, start);
      const markEnd = Math.min(rangeEnd, end);
      if (markStart >= markEnd) continue;
      if (cursor < markStart) parts.push(printablePart(value, cursor, markStart));
      parts.push(<mark key={markStart}>{printablePart(value, markStart, markEnd)}</mark>);
      cursor = markEnd;
    }
    if (cursor < end) parts.push(printablePart(value, cursor, end));

    return <span key={start} className={start < finalStart ? "path-parent" : "path-final"}>{parts}</span>;
  }

  return <>{finalStart > 0 && segment(0, finalStart)}{segment(finalStart, value.length)}</>;
}

/** LOCATION_BUDGET is how many characters a row's location prefix takes before its middle is shortened. */
const LOCATION_BUDGET = 48;

/**
 * shortLocation shortens a location that is longer than budget in its middle parts and never
 * its last: a registration path keeps its first component and as many of its final components
 * as fit, at least the last one, so the part that tells two places apart stays. A machine, an
 * alias and a Bucket's name are kept whole.
 */
export function shortLocation(parts: string[], budget = LOCATION_BUDGET): string[] {
  const head = parts.slice(0, -1);
  const last = parts.at(-1) ?? "";
  const components = last.split("/").filter(Boolean);
  if (parts.join(" › ").length <= budget || !last.startsWith("/") || components.length < 3) return parts;

  const shortened = (kept: number) => [...head, `/${components[0]}/…/${components.slice(-kept).join("/")}`];
  let kept = 1;
  while (kept + 2 < components.length && shortened(kept + 1).join(" › ").length <= budget) kept += 1;

  return shortened(kept);
}

/**
 * LocationPrefix is the dim lead of a row's path line that says which storage it is in, ending in
 * ` › ` before the path. A shortened one carries its whole text as its title and accessible text.
 */
export function LocationPrefix({ parts }: { parts: string[] }) {
  const whole = parts.join(" › ");
  const shown = shortLocation(parts).join(" › ");
  if (shown === whole) return <span className="path-location dim">{whole} › </span>;

  return <span className="path-location dim" title={whole}>
    <span aria-hidden>{shown} › </span>
    <span className="visually-hidden">{whole} › </span>
  </span>;
}

/** SizeText styles the unit of an already formatted size, preserving its full text. */
export function SizeText({ value }: { value: string }) {
  const unitStart = value.lastIndexOf(" ") + 1;

  return <>{value.slice(0, unitStart)}<span className="meta dim">{value.slice(unitStart)}</span></>;
}

/**
 * pathSelector is the copy-pasteable CLI target, `HEAD:REST`: `slug:path`, or `fs_…:path` and
 * `bk_…:key` for a storage without a slug. A Filesystem addressed by its machine is
 * `machine:/abs/path`. A Bucket key that begins `//` follows the Bucket's ID, `storageID`, since
 * after a slug the command line reads the word as a URI.
 */
export function pathSelector(kind: "filesystem" | "bucket", address: StorageAddress, path: string, storageID: string) {
  if (typeof address !== "string") return `${address.machine}:${machineAddressPath(address, path)}`;
  if (kind === "bucket" && path.startsWith("//")) return `${storageID}:${path}`;

  return `${address}:${path}`;
}

/**
 * CopySelector keeps every row's CLI selector available to keyboard and touch users. Its
 * accessible name is `label`, or "Copy" with the value.
 */
export function CopySelector({ label, value }: { label?: string; value: string }) {
  const [copied, setCopied] = useState(false);
  const name = label ?? `Copy ${value}`;
  return <Button variant="ghost" size="icon-xs" className="copy-selector" data-copied={copied || undefined} aria-label={name} title={copied ? "Copied" : printable(name)} onBlur={() => setCopied(false)} onClick={() => { void copyText(value).then(() => setCopied(true), () => undefined); }}>
    {copied ? <Check /> : <Copy />}
  </Button>;
}

/** ObservationMarker preserves unknown and missing evidence regardless of column choices. */
export function ObservationMarker({ kind }: { kind: PathRow["kind"] }) {
  if (kind !== "absent" && kind !== null) return null;
  return <span className="observation-marker" title={kind === "absent" ? "absent when last refreshed" : "never refreshed"}>{kind === "absent" ? "absent" : "never refreshed"}</span>;
}
