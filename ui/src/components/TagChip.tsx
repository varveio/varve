import { X } from "lucide-react";
import { useLayoutEffect, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { cn } from "../lib/utils";
import { Button } from "./ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";
import { Hint } from "./ui/hint";

export interface TagEntry {
  key: string;
  value: string;
  inherited?: boolean;
  sourcePath?: string | null;
}
export type InheritanceIndicator = "both" | "icon-only" | "border-only";

type TagChipProps = {
  tagKey: string;
  value: string;
  inherited?: boolean;
  sourcePath?: string | null;
  onDelete?(): void;
  onClick?(): void;
  ariaLabel?: string;
  disabled?: boolean;
  inheritanceIndicator?: InheritanceIndicator;
  hint?: string;
  /** showKey false leaves the key to a surrounding column header; the accessible name still carries it. */
  showKey?: boolean;
  /** overflowed keeps a fitted row's chip measurable but invisible, unfocusable and out of the flow. */
  overflowed?: boolean;
};

/**
 * TagChip shows direct and inherited metadata with an optional deliberate edit/filter action.
 * Key and value stay on one line; a value too long for the chip ends in an ellipsis, and the
 * chip's tooltip then leads with the full "key value".
 */
export function TagChip({ tagKey, value, inherited, sourcePath, onDelete, onClick, ariaLabel, disabled, inheritanceIndicator = "border-only", hint, showKey = true, overflowed }: TagChipProps) {
  const [truncated, setTruncated] = useState(false);
  const full = showKey ? `${tagKey} ${value}` : value;
  const title = hint ?? (inherited && sourcePath != null ? `Inherited from ${sourcePath || "the root"}` : undefined);
  // The text is measured when a pointer or focus arrives, so a chip that fits keeps its plain tooltip.
  const measure = (event: { currentTarget: HTMLElement }) => {
    const parts = event.currentTarget.querySelectorAll<HTMLElement>(".tag-key, .tag-value");
    setTruncated([...parts].some((part) => part.scrollWidth > part.clientWidth + 1));
  };
  const content = <>{inherited && inheritanceIndicator !== "border-only" && <span aria-hidden>↳</span>}{showKey && <span className="tag-key">{tagKey}</span>}<span className="tag-value">{value}</span></>;
  const chip = <span className={cn("tag-chip", inherited && inheritanceIndicator !== "icon-only" && "inherited")} data-overflowed={overflowed || undefined} title={title || !truncated ? undefined : full} onFocus={measure} onPointerEnter={measure}>
    {onClick ? <button type="button" disabled={disabled} onClick={onClick} aria-label={ariaLabel ?? `Edit tag ${tagKey}`} className="tag-action">{content}</button> : <span className="tag-content">{content}</span>}
    {onDelete && <button type="button" className="tag-remove" disabled={disabled} onClick={onDelete} aria-label={`Remove tag ${tagKey}`}><X aria-hidden size={14} /></button>}
  </span>;
  return title ? <Hint title={truncated ? <>{full}<br />{title}</> : title}>{chip}</Hint> : chip;
}

/** OverflowChip preserves the number of additional effective tags; label replaces the bare "+N". */
export function OverflowChip({ count, label }: { count: number; label?: string }) {
  return <span className="tag-overflow">{label ?? `+${count}`}</span>;
}

/** TagOverflow counts further tags and opens a read-only list of every effective tag. */
export function TagOverflow({ count, label, tags }: { count: number; label?: string; tags: TagEntry[] }) {
  return <Popover>
    <PopoverTrigger render={<Button variant="ghost" size="xs" className="tag-overflow-trigger" aria-label={`Show all ${tags.length} ${tags.length === 1 ? "tag" : "tags"}`} />}><OverflowChip count={count} label={label} /></PopoverTrigger>
    <PopoverContent className="max-w-[calc(100vw-32px)] w-96" aria-label="All tags"><TagChipRow tags={tags} maxVisible={tags.length} /></PopoverContent>
  </Popover>;
}

// One observer serves every fitted row, so a resize re-fits them all in one commit.
const fitHandlers = new WeakMap<Element, (width: number) => void>();
let fitObserver: ResizeObserver | undefined;

function observeFit(element: Element, handler: (width: number) => void) {
  fitObserver ??= new ResizeObserver((entries) => flushSync(() => {
    for (const entry of entries) fitHandlers.get(entry.target)?.(entry.contentRect.width);
  }));
  fitHandlers.set(element, handler);
  fitObserver.observe(element);

  return () => {
    fitHandlers.delete(element);
    fitObserver?.unobserve(element);
  };
}

// The "+N" control's width before it has rendered once: 12 px digits in a 6 px padded badge.
const OVERFLOW_ESTIMATE = 32;

/**
 * fittedCount is how many chips of the given natural widths fit one line of width, leaving
 * room for the "+N" control whenever some do not. The first chip always shows, shrinking to
 * an ellipsis when it alone is wider than the line.
 */
export function fittedCount(widths: number[], width: number, gap: number, overflowWidth: number) {
  const total = widths.reduce((sum, chipWidth, index) => sum + (index ? gap : 0) + chipWidth, 0);
  if (total <= width) return widths.length;

  // Some chips do not fit, so every prefix leaves room for the "+N" control.
  let used = 0;
  let count = 0;

  for (const [index, chipWidth] of widths.entries()) {
    const next = used + (index ? gap : 0) + chipWidth;
    if (next + gap + overflowWidth > width) break;
    used = next;
    count = index + 1;
  }

  return Math.max(count, Math.min(1, widths.length));
}

/**
 * useFittedChips measures a fitted row's chips once per tag set and again after a web font
 * finishes loading, while all of them are out of the flow, then re-fits from those natural
 * widths whenever the row's width changes. Without a layout engine (tests) the row shows
 * `fallback` chips.
 */
function useFittedChips(enabled: boolean, tagsKey: string, count: number, fallback: number) {
  const ref = useRef<HTMLDivElement>(null);
  const widths = useRef<number[] | null>(null);
  const observable = enabled && typeof ResizeObserver !== "undefined";
  const [shown, setShown] = useState<number | null>(observable ? null : Math.min(fallback, count));

  useLayoutEffect(() => {
    const row = ref.current;
    if (!observable || !row) return;

    const fit = (width: number) => {
      if (!width) return;
      const chips = [...row.querySelectorAll<HTMLElement>(":scope > .tag-chip")];
      // Unmeasured chips are all out of the flow, so each offsetWidth is its natural width.
      widths.current ??= chips.map((chip) => chip.offsetWidth);
      const gap = Number.parseFloat(getComputedStyle(row).columnGap) || 0;
      const overflow = row.querySelector<HTMLElement>(":scope > .tag-overflow-trigger")?.offsetWidth || OVERFLOW_ESTIMATE;
      setShown(fittedCount(widths.current, width, gap, overflow));
    };

    widths.current = null;
    setShown(null);
    // Observing again delivers a first notification, so a new tag set is measured at once.
    let stop = observeFit(row, fit);
    // A font that swaps in after measuring changes every natural width: the chips leave the
    // flow again before the row is observed anew and measured.
    const fonts = document.fonts as FontFaceSet | undefined;
    const remeasure = () => {
      stop();
      widths.current = null;
      flushSync(() => setShown(null));
      stop = observeFit(row, fit);
    };
    fonts?.addEventListener("loadingdone", remeasure);

    return () => {
      fonts?.removeEventListener("loadingdone", remeasure);
      stop();
    };
  }, [observable, tagsKey]);

  return { observable, ref, shown: observable ? shown : Math.min(fallback, count) };
}

/**
 * TagChipRow bounds visible tags; the overflow disclosure is read-only. With `fit`, the row is
 * one line: the chips that do not fit its width are counted in a "+N" that lists `allTags`.
 */
export function TagChipRow({ allTags, fit = false, tags, maxVisible = 2, onTagClick, className, tagAriaLabel, tagHint }: {
  allTags?: TagEntry[];
  fit?: boolean;
  tags: TagEntry[];
  maxVisible?: number;
  className?: string;
  onTagClick?(tag: TagEntry): void;
  tagAriaLabel?(tag: TagEntry): string;
  tagHint?(tag: TagEntry): string | undefined;
}) {
  const fitted = useFittedChips(fit, tags.map((tag) => `${tag.key}=${tag.value}`).join("\n"), tags.length, maxVisible);
  const measured = fit && fitted.observable;
  const measuring = measured && fitted.shown === null;
  const visibleCount = fit ? fitted.shown ?? 0 : Math.min(maxVisible, tags.length);
  // A measured row keeps every chip mounted so a wider line can show more without re-measuring.
  const rendered = measured ? tags : tags.slice(0, visibleCount);
  const overflow = measuring ? 0 : tags.length - visibleCount;

  return <div ref={fit ? fitted.ref : undefined} className={cn("tag-row", fit && "tag-fit", className)}>
    {rendered.map((tag, index) => <TagChip key={tag.key} tagKey={tag.key} value={tag.value} inherited={tag.inherited} sourcePath={tag.sourcePath} onClick={onTagClick ? () => onTagClick(tag) : undefined} ariaLabel={tagAriaLabel?.(tag)} hint={tagHint?.(tag)} overflowed={index >= visibleCount || undefined} />)}
    {overflow > 0 && (fit ? <TagOverflow count={overflow} tags={allTags ?? tags} /> : <OverflowChip count={overflow} />)}
  </div>;
}
