import { Toggle } from "@base-ui/react/toggle";
import { ToggleGroup } from "@base-ui/react/toggle-group";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight } from "lucide-react";
import type { ComponentProps, CSSProperties, ReactNode } from "react";
import { type PathListRow, resourceKind } from "../components/PathList";
import { Button } from "../components/ui/button";
import { Hint } from "../components/ui/hint";
import { registeredAutomatically } from "../explorer/legacyRows";
import { useSeen } from "../storage/volumes";
import { belowCountQuery, canHold, NEST_BLOCKED, type NestBlock, type NestItem, pathInside } from "./nest";

/**
 * NestControl chooses how a location's Registered paths shows: List, every path at any depth, or
 * Nested, the nearest paths level by level. Where Nested cannot show, `blocked` says why, the
 * control is disabled and its tooltip says what to clear.
 */
export function NestControl({ blocked, nested, onChange }: { blocked?: NestBlock; nested: boolean; onChange(nested: boolean): void }) {
  // A disabled button takes no focus or pointer, so the group itself takes focus and holds the tooltip.
  const control = <ToggleGroup aria-disabled={blocked ? true : undefined} aria-label="Show registered paths as" className="segmented nest-control" disabled={Boolean(blocked)} tabIndex={blocked ? 0 : undefined} value={[nested && !blocked ? "nested" : "list"]}
    onValueChange={(value) => { if (value[0]) onChange(value[0] === "nested"); }}>
    <Toggle className="segment" value="list">List</Toggle>
    <Toggle className="segment" value="nested">Nested</Toggle>
  </ToggleGroup>;
  return blocked ? <Hint title={NEST_BLOCKED[blocked]}>{control}</Hint> : control;
}

/** NestSlots are what a nested row adds to a path row: its depth, its disclosure, and its count. */
type NestSlots = NonNullable<ComponentProps<typeof PathListRow>["nest"]>;

/** COUNT_DWELL is how long, in milliseconds, a nested row stays on screen before it counts the paths under it. */
const COUNT_DWELL = 250;

/**
 * NestedRow is one path of the nested list. Once its row has stayed on screen for COUNT_DWELL it
 * counts the registered paths under it, as Files counts a registered folder's, so a long level
 * asks only for the rows looked at, not those scrolled past; where there are some, a triangle
 * opens them in place and "312 below" follows the path. The triangle, and the path's tooltip,
 * give the path from the location, as two rows may end alike.
 *
 * It counts as the list shows: the manual registrations, and with `automatic` the automatic ones
 * too. Without it an automatic registration stands only as the folder that holds manual ones,
 * counted at once and shown as a plain folder (`structure`), and not at all when it holds none.
 */
export function NestedRow({ automatic, children, item, location, onToggle }: {
  automatic: boolean;
  children(nest: NestSlots, structure: boolean): ReactNode;
  item: Extract<NestItem, { kind: "row" }>;
  /** The location's path, which the triangle's name and the path's tooltip start from. */
  location: string;
  onToggle(open: boolean): void;
}) {
  const { row } = item;
  const structure = !automatic && registeredAutomatically(row);
  const holds = canHold(resourceKind(row.storage_id), row);
  const [slot, seen] = useSeen<HTMLSpanElement>(holds, { dwell: COUNT_DWELL });
  const count = useQuery({ ...belowCountQuery(row.storage_id, row.path, automatic), enabled: holds && (seen || structure) });
  const below = holds ? count.data : undefined;
  const fromLocation = pathInside(row.path, location);
  if (structure && (!holds || below === 0)) return null;

  return children({
    below: below ? <span className="nest-below">{below.toLocaleString()} below</span> : null,
    depth: item.depth,
    disclosure: <span className="nest-slot" ref={slot}>{below ? <NestToggle below={below} name={fromLocation} onToggle={onToggle} open={item.open} /> : null}</span>,
    title: fromLocation,
  }, structure);
}

/** NestToggle is a nested row's triangle: click, Enter or Space opens and closes it, Right opens it and Left closes it. */
function NestToggle({ below, name, onToggle, open }: { below: number; name: string; onToggle(open: boolean): void; open: boolean }) {
  const paths = below === 1 ? "the 1 registered path" : `the ${below.toLocaleString()} registered paths`;
  return <button aria-expanded={open} aria-label={`Show ${paths} under ${name}`} className="nest-toggle" onClick={() => onToggle(!open)} type="button"
    onKeyDown={(event) => {
      if (event.key !== (open ? "ArrowLeft" : "ArrowRight")) return;
      event.preventDefault();
      onToggle(!open);
    }}>
    <ChevronRight aria-hidden size={14} />
  </button>;
}

/**
 * NestLine closes a level that is not all shown: still being read, failed, or holding more than
 * its pages show, with Load more. It sits under the level's paths, at their indent, and names a
 * row's level by its path from the location, as it may close a thousand rows below that row.
 */
export function NestLine({ item, location, onMore, onRetry }: { item: Exclude<NestItem, { kind: "row" }>; location: string; onMore(): void; onRetry(): void }) {
  const under = item.path === location ? "" : ` under ${pathInside(item.path, location)}`;
  return <li className="nest-line" style={{ "--nest-depth": item.depth } as CSSProperties}>
    {item.kind === "pending" ? <span role="status">Loading registered paths…</span>
      : item.kind === "failed" ? <span role="alert">These registered paths could not be loaded. <Button onClick={onRetry} size="sm" variant="ghost">Retry</Button></span>
      : <>
        <span>{`Showing ${item.shown.toLocaleString()} of ${item.total.toLocaleString()}${under}`}</span>
        <span aria-hidden>·</span>
        {/* Held focusable while loading, so a keyboard reader stays where they were. */}
        <Button aria-label={under ? `Load more${under}` : undefined} disabled={item.loading} focusableWhenDisabled onClick={onMore} size="sm" variant="ghost">{item.loading ? "Loading…" : "Load more"}</Button>
      </>}
  </li>;
}
