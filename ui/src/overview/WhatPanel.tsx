import { type ReactNode, useState } from "react";
import { vocabulary } from "../api/vocabulary.gen";
import type { Measure, PathUsage } from "../api/v1/usage";
import { LocationLink } from "../components/LocationLink";
import { APPARENT_SIZE, formatBytes, lengthWords, savedSizeBound, type SizeBasis as StorageSizeBasis, sizeBasisFor } from "../paths/metrics";
import { SIZE_BAND_TERMS, valueTerms } from "../record/query";
import { Bar, basisName, boundCount, bytesOf, exactCount, measureText, PairedBands, Panel, type PanelToggle, shareLabel, sizeBasis, type StorageKind, Tabs, wholeOf } from "./charts";
import { bounded, type Cost, descending, filesLabel, micros, type OverviewMeasure, sizeLabel, UsdText } from "./cost";
import { type FilterLinks, NO_EXTENSION, readableLabel } from "./filters";
import { printable } from "../lib/printable";

type UsageRollup = NonNullable<PathUsage["types"]>;
type UsageGroup = NonNullable<PathUsage["size_bands"]>[number];

/** Row is a part of the files here with its estimate: a storage class, or all of them. */
type Row = { subtree: Measure; estimated_storage_cost: PathUsage["estimated_storage_cost"] };

/** amountOf is a part's figure in the measure: its size, its file count, or its monthly estimate in dollars; null where it has none. */
function amountOf(part: Row, measure: OverviewMeasure) {
  if (measure === "cost") {
    const amount = micros(part.estimated_storage_cost);
    return amount === undefined ? null : Number(amount) / 1e6;
  }

  return measure === "bytes" ? part.subtree.size_bytes : part.subtree.file_count;
}

/**
 * amountText writes a part's figure in the measure, a dash for an unknown size or a count past the
 * safe integer range, "≥" before a lower bound (`bound`).
 */
function amountText(part: Measure, measure: "bytes" | "objects", bound: boolean) {
  if (measure === "objects") return boundCount(part.file_count, bound) ?? "—";

  return part.size_bytes === null ? "—" : sizeLabel(part.size_bytes, bound);
}

/** hoverOf is a class's figures in the measures not shown: its files under Size, its size under Files, and both under Cost. */
function hoverOf(part: Measure, measure: OverviewMeasure, bound: boolean) {
  const files = exactCount(part.file_count) && filesLabel(part.file_count, bound);
  if (measure === "bytes") return files;
  if (measure === "objects") return amountText(part, "bytes", bound);

  return [amountText(part, "bytes", bound), files].filter(Boolean).join(" · ");
}

/**
 * minimumLabel says how many files are billed at their class's minimum size, or nothing when none
 * are or there is no estimate.
 */
function minimumLabel(cost: Cost | null | undefined) {
  const count = cost?.objects_at_minimum;
  if (count === undefined || count === 0) return "";

  return ` ${count.toLocaleString()} ${count === 1 ? "file is" : "files are"} smaller than ${count === 1 ? "its" : "their"} class's minimum size and billed at it.`;
}

const HEADERS: Record<OverviewMeasure, string> = { bytes: "Size", objects: "Files", cost: "Per month" };

/** classLabel reads a provider's storage class as words: `INTELLIGENT_TIERING` is "Intelligent tiering", `STANDARD_IA` "Standard IA". */
export function classLabel(storageClass: string) {
  if (!/^[A-Z0-9_]+$/.test(storageClass)) return storageClass;
  const words = storageClass.split("_").map((word) => word.length <= 2 ? word : word.toLowerCase()).join(" ");
  return words.charAt(0).toUpperCase() + words.slice(1);
}

/**
 * ClassRows lists a Bucket's storage classes here in the measure, with its bar and share, largest
 * first; the objects with no class recorded are No value. Under Cost a class with no list price has
 * a dash and no bar. The other measures are a row's hover. A note says how many files are billed at
 * their class's minimum size.
 */
function ClassRows({ measure, overview }: { measure: OverviewMeasure; overview: PathUsage }) {
  const rows = [...overview.classes].sort((left, right) => descending(amountOf(left, measure) ?? undefined, amountOf(right, measure) ?? undefined));
  const largest = Math.max(...rows.map((row) => amountOf(row, measure)).filter((amount) => amount !== null), 0);
  const cost = overview.estimated_storage_cost;
  const unpriced = (cost?.unpriced_objects ?? 0) > 0;
  const minimum = minimumLabel(cost);
  const bound = savedSizeBound(overview);

  return <>
    <table className="overview-table">
      <thead>
        <tr>
          <th scope="col">Class</th>
          <th aria-hidden className="overview-bar-cell" />
          <th className="overview-number" scope="col">{HEADERS[measure]}</th>
          <th className="overview-number" scope="col">Share</th>
        </tr>
      </thead>
      <tbody>
        {rows.map((row) => {
          const text = row.storage_class ? classLabel(row.storage_class) : "No value";

          return <tr key={text} title={hoverOf(row.subtree, measure, bound) || undefined}>
            <td className="overview-name"><span className="overview-path" title={row.storage_class ?? text}>{text}</span></td>
            <td className="overview-bar-cell"><Bar tone={measure === "objects" ? "files" : undefined} value={amountOf(row, measure)} whole={largest} /></td>
            <td className="overview-number">{measure === "cost" ? <UsdText bounded={bounded(row.estimated_storage_cost, bound)} cost={row.estimated_storage_cost} /> : amountText(row.subtree, measure, bound)}</td>
            <td className="overview-number overview-dim">{shareLabel(amountOf(row, measure), amountOf(overview, measure))}</td>
          </tr>;
        })}
      </tbody>
    </table>
    {(measure === "cost" || minimum) && <p className="overview-note">
      {measure === "cost" && `Estimated storage per month, at list price.${unpriced ? " A dash marks files with no list price." : ""}`}
      {minimum}
    </p>}
  </>;
}

/** ROLLUP_ROWS is how many labels of a breakdown its table shows. */
const ROLLUP_ROWS = 6;

/**
 * rollupShares is what a breakdown's figures are of, for its table and its folded line alike: the
 * leading labels, largest first on one basis, a Filesystem's space on disk where every label and the
 * whole have one, else the length, and the whole they are shares of.
 */
export function rollupShares(rollup: UsageRollup, storageBasis: StorageSizeBasis, total: Measure) {
  const whole = wholeOf(total, [...rollup.top.map((group) => group.subtree), rollup.other]);
  const basis = sizeBasis(storageBasis, [...rollup.top.map((group) => group.subtree), whole]);
  const size = (group: UsageRollup["top"][number]) => bytesOf(group.subtree, basis);
  const rows = [...rollup.top].sort((left, right) => descending(size(left) ?? undefined, size(right) ?? undefined)).slice(0, ROLLUP_ROWS);

  return { basis, rows, whole: bytesOf(whole, basis) };
}

/**
 * RollupRows lists a breakdown's leading labels by size (rollupShares), each a filter on the query's
 * `field`; `emptyLabel` names the empty label, which filters to the files with none. Under a
 * truncated listing (`bound`) each count and size is a lower bound.
 */
function RollupRows({ bound, emptyLabel, field, heading, links, rollup, sizeBasis: storageBasis, total }: { bound: boolean; emptyLabel: string; field: string; heading: string; links: FilterLinks; rollup: UsageRollup; sizeBasis: StorageSizeBasis; total: Measure }) {
  const { basis, rows, whole } = rollupShares(rollup, storageBasis, total);
  const largest = Math.max(...rows.map((group) => bytesOf(group.subtree, basis)).filter((size) => size !== null), 1);

  return <table className="overview-table">
    <thead>
      <tr>
        <th scope="col">{heading}</th>
        <th aria-hidden className="overview-bar-cell" />
        <th className="overview-number" scope="col">{basisName(storageBasis, basis)}</th>
        <th className="overview-number" scope="col">Files</th>
      </tr>
    </thead>
    <tbody>
      {rows.map((group) => {
        const text = group.label === "" ? emptyLabel : group.label;

        return <tr key={group.label} title={measureText(group.subtree, storageBasis, bound)}>
          <td className="overview-name">
            <LocationLink className="overview-path font-mono" href={links.filter(field, valueTerms(field, group.label))} title={printable(text)}>{printable(text)}</LocationLink>
          </td>
          <td className="overview-bar-cell"><Bar value={bytesOf(group.subtree, basis)} whole={largest} /></td>
          <td className="overview-number">{shareLabel(bytesOf(group.subtree, basis), whole)}</td>
          <td className="overview-number overview-dim">{boundCount(group.subtree.file_count, bound) ?? "—"}</td>
        </tr>;
      })}
    </tbody>
  </table>;
}

type WhatTab = "types" | "classes";

/**
 * WhatPanel is What the files are, or Storage classes where it shows those alone: the files by extension where the analysis gives them, each
 * label a filter, and a Bucket's storage classes where its objects here have any, one
 * tab at a time, the tabs beside its heading. A Filesystem has no class, so with no analysis it
 * has no such panel. Its tab labels are short so the tabs stay on one line in a third of the page
 * from 1024 px; with the storage classes alone the panel spans the page.
 */
export function WhatPanel({ kind, links, measure, overview, readTypes, sizeBasis: givenBasis, types, typesStatus, typesTotal }: { kind?: StorageKind; links: FilterLinks; measure: OverviewMeasure; overview: PathUsage; readTypes?(): void; sizeBasis?: StorageSizeBasis; types: UsageRollup | undefined; typesStatus?: ReactNode; typesTotal?: Measure }) {
  const [chosen, setTab] = useState<WhatTab | undefined>(readTypes ? undefined : "types");
  const tabs: [WhatTab, string][] = [];
  if (types || readTypes) tabs.push(["types", "Types"]);
  if (overview.classes.length > 0) tabs.push(["classes", "Storage class"]);
  if (tabs.length === 0) return null;

  const tab = tabs.some(([name]) => name === chosen) ? chosen : readTypes
    ? (overview.classes.length > 0 ? "classes" : undefined)
    : tabs[0][0];
  const choose = (name: WhatTab) => {
    if (name === "types" && readTypes) {
      if (tab === "types") return setTab(undefined);
      readTypes();
    }
    setTab(name);
  };
  // With the storage classes alone the panel is named for what it shows.
  const heading = tabs.length === 1 && tabs[0][0] === "classes" ? "Storage classes" : "What the files are";
  const rollup = tab === "types" ? types : undefined;
  const total = typesTotal ?? overview.subtree;
  const storageBasis = givenBasis ?? sizeBasisFor(kind ?? "bucket");
  const lengthOnly = storageBasis === "allocated" && rollup !== undefined && rollupShares(rollup, storageBasis, total).basis === "length";

  return <Panel control={<Tabs<WhatTab> label={heading} names={tabs} onChange={choose} oneLine selected={tab} />} id="overview-what" span={tabs.length === 1 && tab === "classes" ? 12 : undefined} title={heading}>
    {tab === "types" && readTypes && !types && typesStatus}
    {tab === "types" && types && <RollupRows bound={savedSizeBound(overview)} emptyLabel={NO_EXTENSION} field="ext" heading="Type" links={links} rollup={types} sizeBasis={storageBasis} total={total} />}
    {tab === "classes" && <ClassRows measure={measure} overview={overview} />}
    {rollup && <p className="overview-note">
      {tab === "types" && vocabulary["types"].sentence}
      {rollup.capped && " Too many to track them all, so these lead among those seen."}
      {lengthOnly && ` Shares are of the ${APPARENT_SIZE.toLowerCase()}: the analysis does not give space on disk for all of these files.`}
    </p>}
  </Panel>;
}

/**
 * SizesPanel is File size: the typical file, then each size band's share of files and of bytes,
 * each band a filter. The bands are classed by the length of their files; a Filesystem's bytes are
 * its space on disk where every band has one, else the length, as the legend names them. Under a
 * truncated listing (`bound`) the figures behind the shares are lower bounds.
 */
export function SizesPanel({ bands, bound = false, combined, kind, links, median, sizeBasis: givenBasis, status, toggle, total }: { combined?: boolean; bands: UsageGroup[] | undefined; bound?: boolean; kind?: StorageKind; links: FilterLinks; median: number | null | undefined; sizeBasis?: StorageSizeBasis; status?: ReactNode; toggle?: PanelToggle; total: Measure }) {
  if (!bands) return <Panel id="overview-size" title="File size" toggle={toggle}>{status}</Panel>;

  const storageBasis = givenBasis ?? sizeBasisFor(kind ?? "bucket");
  const shown = bands.filter((band) => band.subtree.file_count !== 0);
  const whole = wholeOf(total, bands.map((band) => band.subtree));
  const basis = sizeBasis(storageBasis, [...shown.map((band) => band.subtree), whole]);
  const bytes = basis === "allocated" ? "on disk" : storageBasis === "allocated" ? APPARENT_SIZE.toLowerCase() : "bytes";

  return <Panel control={<span className="overview-legend"><span aria-hidden className="overview-key" data-tone="files" />files <span aria-hidden className="overview-key" />{bytes}</span>} id="overview-size" title="File size" toggle={toggle}>
    {median != null && <p className="overview-takeaway">Typical file {combined ? "about " : "≈"}{formatBytes(median)}{lengthWords(storageBasis)}</p>}
    <PairedBands
      bands={shown.map((band) => ({ href: links.range("file_size", SIZE_BAND_TERMS[band.band]), key: band.label, label: readableLabel(band.label), subtree: band.subtree }))}
      basis={basis}
      bound={bound}
      kind={kind}
      label="Files and bytes by size"
      sizeBasis={storageBasis}
      total={whole}
    />
  </Panel>;
}
