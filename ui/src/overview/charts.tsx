import { Toggle } from "@base-ui/react/toggle";
import { ToggleGroup } from "@base-ui/react/toggle-group";
import { ChevronDown, ChevronRight } from "lucide-react";
import { createContext, useContext, useId, useState, type ReactNode } from "react";
import type { Measure as Counted } from "../api/v1/usage";
import { LocationLink } from "../components/LocationLink";
import { APPARENT_SIZE, ON_DISK, type SizeBasis as StorageSizeBasis, sizeFacts } from "../paths/metrics";
import { filesLabel, sizeLabel } from "./cost";

export type Measure = { bytes: number; objects: number };
export type MeasureKey = keyof Measure;

/** shareLabel writes part of a whole: a share that is neither none nor all never rounds to 0% or 100%. */
export function shareLabel(part: number | null, whole: number | null) {
  if (part === null || whole === null) return "—";

  const value = whole === 0 ? 0 : (part / whole) * 100;
  if (value > 0 && value < 1) return "<1%";
  if (value >= 99.5 && value < 100) return ">99%";

  return `${Math.round(value)}%`;
}

/** StorageKind is what a chart measures: a Filesystem, whose files take space on disk, or a Bucket. */
export type StorageKind = "filesystem" | "bucket";

/**
 * SizeBasis is which of a part's two sizes a chart draws: its space on disk (`allocated`), or the
 * length of its files (`length`), a Bucket's one size.
 */
export type SizeBasis = "allocated" | "length";

function prefersAllocated(target: StorageSizeBasis | StorageKind | undefined) {
  return target === "allocated" || target === "filesystem";
}

/**
 * sizeBasis is the size a chart of `parts` draws: space on disk where the storage leads with
 * allocation and every part, and the whole they are a share of, has one; else the length. A chart
 * never mixes the two, so its shares stay of one size.
 */
export function sizeBasis(target: StorageSizeBasis | StorageKind | undefined, parts: Counted[]): SizeBasis {
  return prefersAllocated(target) && parts.every((part) => part.allocated_bytes !== null) ? "allocated" : "length";
}

/**
 * wholeOf is the whole a panel's shares are of: `total`, or, where a Filesystem's total has no space
 * on disk (such as a root whose own folder's blocks no listing records), the sum of `partition`,
 * parts that hold every counted file once, when each part has one: the space on disk of the files
 * counted.
 */
export function wholeOf(total: Counted, partition: Counted[]): Counted {
  if (total.allocated_bytes !== null || partition.length === 0 || partition.some((part) => part.allocated_bytes === null)) return total;

  return { ...total, allocated_bytes: partition.reduce((sum, part) => sum + (part.allocated_bytes ?? 0), 0) };
}

/**
 * rowBasis is the size a table of folders, each its own figure and no share, shows: space on disk
 * where the storage leads with allocation and any row has one, a row without one showing a dash;
 * else the length.
 */
export function rowBasis(target: StorageSizeBasis | StorageKind | undefined, parts: Counted[]): SizeBasis {
  return prefersAllocated(target) && (parts.length === 0 || parts.some((part) => part.allocated_bytes !== null)) ? "allocated" : "length";
}

/** bytesOf is a part's size on the basis. */
export function bytesOf(part: Counted, basis: SizeBasis) {
  return basis === "allocated" ? part.allocated_bytes : part.size_bytes;
}

/** basisName names the size a chart draws: On disk or Apparent size for allocated storage, Size for logical storage. */
export function basisName(target: StorageSizeBasis | StorageKind | undefined, basis: SizeBasis) {
  if (basis === "allocated") return ON_DISK;

  return prefersAllocated(target) ? APPARENT_SIZE : "Size";
}

/**
 * measureText is a part's size and files in words, for its hover: an allocated storage's two sizes,
 * on disk first, each labeled; a logical storage's one size. Under a truncated listing (`bound`)
 * each is a lower bound, "≥" before it.
 */
export function measureText(part: Counted, target?: StorageSizeBasis | StorageKind, bound = false) {
  if (prefersAllocated(target)) return `${sizeFacts(target, sizeLabel(part.size_bytes, bound), sizeLabel(part.allocated_bytes, bound))} · ${filesLabel(part.file_count, bound)}`;

  return `${sizeLabel(part.size_bytes, bound)}, ${filesLabel(part.file_count, bound)}`;
}

/** exactCount writes a count in full, or nothing past the safe integer range, where its digits would be wrong. */
export function exactCount(count: number | null) {
  return count !== null && Number.isSafeInteger(count) ? count.toLocaleString() : undefined;
}

/** boundCount is exactCount with "≥" before a lower bound (`bound`), as a cell shows it. */
export function boundCount(count: number | null, bound: boolean) {
  const exact = exactCount(count);

  return exact === undefined ? undefined : `${bound ? "≥" : ""}${exact}`;
}

/** Bar is one value against a whole, the largest shown or everything here; the number beside it stays the truth. */
export function Bar({ muted, tone, value, whole }: { muted?: boolean; tone?: "files"; value: number | null; whole: number | null }) {
  if (value === null || whole === null) return null;

  // A part too small to see keeps the fill's least width; none has no fill.
  return <span aria-hidden className="overview-track">
    {value > 0 && <span className="overview-fill" data-tone={muted ? "muted" : tone} style={{ width: `${whole === 0 ? 0 : Math.min(100, (value / whole) * 100)}%` }} />}
  </span>;
}

export type StripPart = { key: string; label: string; muted?: boolean; step: number; value: number };

/** Strip shows one whole at a glance, stepping one hue down so identity never rests on color alone. */
export function Strip({ label, parts, size }: { label?: string; parts: StripPart[]; size?: "small" }) {
  return <div aria-hidden={label ? undefined : true} aria-label={label} className="overview-strip" data-size={size} role={label ? "img" : undefined}>
    {parts.filter((part) => part.value > 0).map((part) => <span
      data-step={part.step || undefined}
      data-tone={part.muted ? "muted" : undefined}
      key={part.key}
      style={{ flexBasis: 0, flexGrow: part.value }}
      title={part.label}
    />)}
  </div>;
}

/** Band is one link of a chart: what it counts, where it leads and its name. */
export type Band = { href: string; key: string; label: string; subtree: Counted };

/**
 * PairedBands compares each band's share of files with its share of bytes on one scale, a
 * Filesystem's bytes being its space on disk where every band has one (`basis`). Under a
 * truncated listing (`bound`) the figures in hovers and accessible names are lower bounds.
 */
export function PairedBands({ bands, basis, bound = false, kind, label, sizeBasis: storageBasis, total }: { bands: Band[]; basis: SizeBasis; bound?: boolean; kind?: StorageKind; label: string; sizeBasis?: StorageSizeBasis; total: Counted }) {
  const target = storageBasis ?? kind;
  const name = basis === "allocated" ? "on disk" : prefersAllocated(target) ? APPARENT_SIZE.toLowerCase() : "of size";

  return <ul aria-label={label} className="overview-pairs">
    {bands.map((band) => <li className="overview-pair" key={band.key} title={measureText(band.subtree, target, bound)}>
      <LocationLink className="overview-link" href={band.href}>{band.label}</LocationLink>
      <div className="overview-pair-bars">
        <Bar tone="files" value={band.subtree.file_count} whole={total.file_count} />
        <Bar value={bytesOf(band.subtree, basis)} whole={bytesOf(total, basis)} />
      </div>
      <span className="overview-pair-values">
        <span aria-label={filesLabel(band.subtree.file_count, bound)}>{shareLabel(band.subtree.file_count, total.file_count)}</span><br />
        <span aria-label={`${sizeLabel(bytesOf(band.subtree, basis), bound)} ${name}`}>{shareLabel(bytesOf(band.subtree, basis), bytesOf(total, basis))}</span>
      </span>
    </li>)}
  </ul>;
}

/** amountOf is a band's figure in the measure, its bytes on the basis. */
function amountOf(band: Band, measure: MeasureKey, basis: SizeBasis) {
  return measure === "bytes" ? bytesOf(band.subtree, basis) : band.subtree.file_count;
}

/**
 * Columns plots ordered bands on one baseline, sized against the tallest. Each column filters. Its
 * bytes are on the basis, a Filesystem's space on disk where every band has one. Under a truncated
 * listing (`bound`) its values are lower bounds, "≥" before each.
 */
export function Columns({ axis, bands, basis, bound = false, kind, label, measure, sizeBasis: storageBasis }: { axis: [string, string]; bands: Band[]; basis: SizeBasis; bound?: boolean; kind?: StorageKind; label: string; measure: MeasureKey; sizeBasis?: StorageSizeBasis }) {
  const target = storageBasis ?? kind;
  const tableID = useId();
  const tallest = Math.max(...bands.map((band) => amountOf(band, measure, basis)).filter((amount) => amount !== null), 0);

  return <>
    <div aria-describedby={tableID} aria-label={label} className="overview-columns" role="group">
      {bands.map((band) => {
        const amount = amountOf(band, measure, basis);

        return <LocationLink aria-label={`${band.label}: ${measureText(band.subtree, target, bound)}`} className="overview-column" href={band.href} key={band.key} title={`${band.label}: ${measureText(band.subtree, target, bound)}`}>
          {amount !== null && <span style={{ height: tallest === 0 ? 0 : `${Math.max((amount / tallest) * 100, 1)}%` }} />}
        </LocationLink>;
      })}
    </div>
    <div aria-hidden className="overview-axis"><span>{axis[0]}</span><span>{axis[1]}</span></div>
    <details className="overview-values">
      <summary>Show values</summary>
      <table id={tableID}>
        <tbody>
          {bands.map((band) => <tr key={band.key}>
            <th scope="row">{band.label}</th>
            <td>{sizeLabel(bytesOf(band.subtree, basis), bound)}</td>
            <td>{filesLabel(band.subtree.file_count, bound)}</td>
          </tr>)}
        </tbody>
      </table>
    </details>
  </>;
}

/** PanelToggle controls a panel whose content can be opened or closed. */
export type PanelToggle = { open: boolean; toggle(): void };

/**
 * PanelFolds, where a page provides it, folds every Panel inside to one row: its title and one
 * line that sums it up, by the panel's `id`, which opens the panel in place. A page that provides
 * none shows its panels open.
 */
export const PanelFolds = createContext<Record<string, ReactNode> | undefined>(undefined);

/**
 * Panel is one bounded dashboard region: its heading, an optional control beside it, and its
 * content. With a `toggle` its heading opens and closes it, and closed it says that it is read
 * when opened, so it is never an empty box. Folded (PanelFolds), it is one row until opened; its
 * `toggle` then follows the row, so what it reads on opening is read then.
 */
export function Panel({ children, control, id, span, testID, title, toggle }: { children: ReactNode; control?: ReactNode; id: string; span?: 8 | 12; testID?: string; title: string; toggle?: PanelToggle }) {
  const folds = useContext(PanelFolds);
  const [unfolded, setUnfolded] = useState(false);

  if (folds) {
    const open = toggle ? toggle.open : unfolded;
    return <section aria-label={title} className="overview-fold" data-open={open || undefined} data-testid={testID} id={id}>
      <h2 className="overview-fold-head">
        <button aria-expanded={open} className="overview-fold-toggle" onClick={toggle ? toggle.toggle : () => setUnfolded(!unfolded)} type="button">
          {open ? <ChevronDown aria-hidden /> : <ChevronRight aria-hidden />}
          <span className="overview-fold-title">{title}</span>
          {folds[id] && <span className="overview-fold-summary">{folds[id]}</span>}
        </button>
      </h2>
      {open && <div className="overview-fold-body">
        {control && <div className="overview-fold-control">{control}</div>}
        {children}
      </div>}
    </section>;
  }

  return <section aria-label={title} className="panel overview-panel" data-span={span} data-testid={testID} id={id}>
    <div className="overview-panel-head">
      <h2 className="section-title">{toggle
        ? <button aria-expanded={toggle.open} className="summary-toggle" onClick={toggle.toggle} type="button">{title}</button>
        : title}</h2>
      {(!toggle || toggle.open) && control}
    </div>
    {toggle && !toggle.open && <p className="overview-note">Read when opened: there are too many files here to count this with the rest.</p>}
    {(!toggle || toggle.open) && children}
  </section>;
}

/**
 * Tabs chooses one view inside a panel: a group of toggle buttons, like the measure control; the
 * view shown, clicked again, is asked for again, which a panel may take as closing it. A
 * `oneLine` strip never wraps; where its tabs do not fit, it scrolls inside itself.
 */
export function Tabs<Name extends string>({ label, names, onChange, oneLine = false, selected }: { label: string; names: [Name, string][]; onChange(name: Name): void; oneLine?: boolean; selected?: Name }) {
  return <ToggleGroup aria-label={label} className="overview-tabs" data-one-line={oneLine || undefined} value={selected ? [selected] : []} onValueChange={(value) => { const name = (value[0] ?? selected) as Name | undefined; if (name) onChange(name); }}>
    {names.map(([name, text]) => <Toggle className="overview-tab" key={name} value={name}>{text}</Toggle>)}
  </ToggleGroup>;
}
