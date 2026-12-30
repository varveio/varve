import { ChevronRight } from "lucide-react";
import { type CSSProperties, useEffect, useState } from "react";

/**
 * ScanProgress is the progress of one or more listings: one plain bar and one line of what has
 * been listed so far, how long it has taken, and the average rate. The bar fills to `done` of a
 * known whole, such as the places of a scan that have ended; a single listing, which cannot
 * know its total, has no fill. While `running`, a band moves across the part not yet filled,
 * a still tint there under reduced motion. `label` leads the line, such as "Listing"; with
 * `details`, it stands beside the bar alone and the figures fold under that disclosure.
 */
export function ScanProgress({ details, done, entries, label, noun = "entries", rateNoun = noun, running, size, sizeTitle, phoneFacts, startedAt }: {
  /** When given, the line beside the bar is `label` alone, and the figures sit under a closed disclosure of this name. */
  details?: string;
  /** The share of the work done, from 0 to 1; undefined when the whole is not known. */
  done?: number;
  entries: number;
  label: string;
  noun?: string;
  /** What the rate counts per second, `noun` unless given. */
  rateNoun?: string;
  /** Some of the work is in progress now, which the moving band shows. */
  running: boolean;
  /** The listed size so far as the caller writes it, a Filesystem's space on disk, or null when no listing reports it. */
  size: string | null;
  /** The hover text of the figures line, such as both of a Filesystem's sizes. */
  sizeTitle?: string;
  /** Facts the line adds below 600 px only, where there is no hover, such as a Filesystem's length. */
  phoneFacts?: string;
  /** When the work began, in milliseconds since the epoch. */
  startedAt: number;
}) {
  const now = useNow();
  const seconds = Math.max(0, (now - startedAt) / 1000);
  const figures = [`${entries.toLocaleString()} ${noun}`];
  if (size !== null) figures.push(size);
  figures.push(`${formatElapsed(seconds)} elapsed`);
  if (seconds >= 1) figures.push(`${Math.round(entries / seconds).toLocaleString()} ${rateNoun}/s`);
  const filled = `${Math.round(Math.min(1, Math.max(0, done ?? 0)) * 100)}%`;
  // The band starts where the fill ends, so it moves only over the work not yet done.
  const bar = <div aria-hidden className={running ? "scan-progress-bar scan-progress-running" : "scan-progress-bar"} style={{ "--scan-filled": filled } as CSSProperties}>
    {done !== undefined && <span className="scan-progress-fill" style={{ width: filled }} />}
  </div>;

  if (details) {
    return <div className="scan-progress">
      <div className="scan-progress-row">
        {bar}
        <p aria-live="polite" className="scan-progress-line">{label}</p>
      </div>
      <details className="scan-progress-details">
        <summary className="disclosure"><ChevronRight aria-hidden className="size-4" /><span>{details}</span></summary>
        <p className="scan-progress-line" title={sizeTitle}>{figures.join(" · ")}{phoneFacts && <span className="phone-facts"> · {phoneFacts}</span>}</p>
      </details>
    </div>;
  }
  return <div className="scan-progress">
    {bar}
    <p aria-live="polite" className="scan-progress-line" title={sizeTitle}>{[label, ...figures].join(" · ")}{phoneFacts && <span className="phone-facts"> · {phoneFacts}</span>}</p>
  </div>;
}

/** useNow is the current time, advanced every second while the caller is shown. */
export function useNow() {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);
  return now;
}

/** elapsedSeconds is how long a run took, in seconds; none while it has no end. */
export const elapsedSeconds = ({ ended, started }: { ended?: number; started: number }) => ((ended ?? started) - started) / 1000;

/** formatElapsed writes a duration as swath does: `2.0s` under a minute, then `3m 05s`, `1h 02m`. */
export function formatElapsed(seconds: number) {
  if (seconds < 60) return `${seconds < 10 ? seconds.toFixed(1) : Math.floor(seconds)}s`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m ${String(Math.floor(seconds % 60)).padStart(2, "0")}s`;
  return `${Math.floor(minutes / 60)}h ${String(minutes % 60).padStart(2, "0")}m`;
}
