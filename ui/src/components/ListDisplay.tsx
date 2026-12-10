import { Columns3 } from "lucide-react";
import { useState } from "react";
import { APPARENT_SIZE } from "../paths/metrics";
import { Button } from "./ui/button";
import { DropdownMenu, DropdownMenuTrigger, DropdownMenuContent, DropdownMenuCheckboxItem } from "./ui/dropdown-menu";
import { BELOW_TRIGGER } from "./ui/popover";

/** ListColumn is one optional, presentation-only part of a path row. */
// `kind` is the observed kind (folder, file), "Found as"; `kindTag` and `project` promote those tag keys to columns.
// `showTags` is a row line, not a column: the free-form tag set never gets a column of its own.
// `apparentSize` is a Filesystem's length beside its space on disk, offered only where Filesystems are listed.
// `files`, `cost` and `listedModified` are a listed level's Files, Cost and Modified, which Inside offers: they
// show unless switched off. `listedModified` is a listed entry's own time, apart from `modified`, a registered
// path's, which the path lists leave off until asked.
export type ListColumn = "descriptions" | "showTags" | "kindTag" | "project" | "apparentSize" | "kind" | "registered" | "modified" | "refreshed" | "files" | "cost" | "listedModified";

/** ListDisplay is the per-browser choice of optional row details shared by every path list. */
export type ListDisplay = Record<ListColumn, boolean>;

export const columnLabels: Record<ListColumn, string> = {
  descriptions: "Description",
  showTags: "Tags line",
  kindTag: "Kind",
  project: "Project",
  apparentSize: APPARENT_SIZE,
  kind: "Found as",
  registered: "Registered",
  modified: "Modified",
  refreshed: "Refreshed",
  files: "Files",
  cost: "Cost",
  listedModified: "Modified",
};

// Path, size (a Filesystem's space on disk), files, and the missing / partly-refreshed warnings are
// not choices: they always show.
const defaults: ListDisplay = {
  descriptions: true,
  showTags: false,
  kindTag: true,
  project: true,
  apparentSize: false,
  kind: false,
  registered: false,
  modified: false,
  refreshed: false,
  files: true,
  cost: true,
  listedModified: true,
};

function preferenceKey(column: ListColumn) {
  return `varve.list.${column}`;
}

function readPreference(column: ListColumn) {
  try {
    const stored = window.localStorage.getItem(preferenceKey(column));
    return stored === null ? defaults[column] : stored === "true";
  } catch {
    return defaults[column];
  }
}

function writePreference(column: ListColumn, value: boolean) {
  try {
    window.localStorage.setItem(preferenceKey(column), String(value));
  } catch {
    // A display preference is a per-browser convenience; the lists work without it.
  }
}

/** useListDisplay reads and updates the shared column choices; see `defaults` for the starting set. */
export function useListDisplay() {
  const [display, setDisplay] = useState<ListDisplay>(() => Object.fromEntries(
    (Object.keys(defaults) as ListColumn[]).map((column) => [column, readPreference(column)]),
  ) as ListDisplay);

  function update(next: Partial<ListDisplay>) {
    setDisplay((current) => ({ ...current, ...next }));
    for (const [column, value] of Object.entries(next) as Array<[ListColumn, boolean]>) writePreference(column, value);
  }

  return [display, update] as const;
}

/** ListColumnsMenu changes presentation without changing query population or projection. */
export function ListColumnsMenu({ columns, display, onChange, size }: {
  columns: ListColumn[];
  display: ListDisplay;
  onChange(next: Partial<ListDisplay>): void;
  /** size is the button's, where it stands in a row of small controls. */
  size?: "sm";
}) {
  return <DropdownMenu>
    <DropdownMenuTrigger render={<Button size={size} variant="ghost" />}><Columns3 />Columns</DropdownMenuTrigger>
    <DropdownMenuContent align="end" aria-label="Columns" collisionAvoidance={BELOW_TRIGGER} className="min-w-[200px]">
      {columns.map((column) => <DropdownMenuCheckboxItem key={column} checked={display[column]} onCheckedChange={(checked) => onChange({ [column]: checked })} closeOnClick={false}>{columnLabels[column]}</DropdownMenuCheckboxItem>)}
    </DropdownMenuContent>
  </DropdownMenu>;
}
