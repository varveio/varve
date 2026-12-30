/**
 * The grammar of typed sizes, durations and times, `api/v1/spec/quantities.md`, the browser's one
 * reading of it. The server's parser and this one are held to the same table of cases,
 * `api/v1/spec/quantities.golden.json`.
 */

/**
 * QuantitySpan is what a typed size or time stands for, from `low` up to and not including `high`:
 * the whole bytes of a size, one or, for `1.1K`, none; or the nanoseconds since 1970 of a time, a
 * UTC day's or one. The largest size, and a time that reaches past year 9999, have no `high`.
 */
export type QuantitySpan = { low: bigint; high?: bigint };

const SIZE = /^([0-9]+)(?:\.([0-9]+))?(?: ?(?:([KMGTPEkmgtpe])([Ii]?[Bb])?|[Bb]))?$/;
const MAX_INT64 = 2n ** 63n - 1n;

/** scaled is `whole.fraction` times `unit`, rounded down, and whether that dropped anything. */
function scaled(whole: string, fraction: string, unit: bigint) {
  const divisor = 10n ** BigInt(fraction.length);
  const product = BigInt(whole + fraction) * unit;
  return { divisor, product, down: product / divisor, exact: product % divisor === 0n };
}

/** isSizeForm says whether a text is a number and a unit, a size unless it is too large. */
export function isSizeForm(text: string) {
  return SIZE.test(text);
}

/** parseSize reads a size, or nothing. */
export function parseSize(text: string): QuantitySpan | undefined {
  const match = SIZE.exec(text);
  if (!match) return undefined;
  const [, whole, fraction = "", letter, suffix] = match;
  const unit = letter ? (suffix?.length === 1 ? 1000n : 1024n) ** BigInt("KMGTPE".indexOf(letter.toUpperCase()) + 1) : 1n;
  const { down, exact } = scaled(whole, fraction, unit);
  if (down > MAX_INT64 || (down === MAX_INT64 && !exact)) return undefined;
  return { low: exact ? down : down + 1n, high: down === MAX_INT64 ? undefined : down + 1n };
}

const NANOSECONDS: Record<string, bigint> = { s: 1_000_000_000n, m: 60_000_000_000n, h: 3_600_000_000_000n, d: 86_400_000_000_000n, w: 604_800_000_000_000n };
const DURATION = /^[0-9]+(?:\.[0-9]+)? ?[smhdw](?: ?[0-9]+(?:\.[0-9]+)? ?[smhdw])*$/;

/** nanosecondsOf reads a duration in nanoseconds, or nothing. */
function nanosecondsOf(text: string): bigint | undefined {
  if (!DURATION.test(text)) return undefined;
  // The parts are added as fractions of one divisor, so that the total is rounded once.
  let [total, divisor] = [0n, 1n];
  for (const [, whole, fraction = "", unit] of text.matchAll(/([0-9]+)(?:\.([0-9]+))? ?([smhdw])/g)) {
    const part = scaled(whole, fraction, NANOSECONDS[unit]);
    [total, divisor] = [total * part.divisor + part.product * divisor, divisor * part.divisor];
  }
  const nanoseconds = total / divisor;
  return nanoseconds > 0n && nanoseconds <= MAX_INT64 ? nanoseconds : undefined;
}

/** parseDuration reads a duration in seconds, or nothing. */
export function parseDuration(text: string): number | undefined {
  const nanoseconds = nanosecondsOf(text);
  return nanoseconds === undefined ? undefined : Number(nanoseconds) / 1e9;
}

/** isDurationForm says whether a text is a duration, or a time that ends in one, unless it is too long. */
export function isDurationForm(text: string) {
  return DURATION.test(text.replace(/^now-/, ""));
}

/** DATE is a day, and MINUTE a time as Varve prints one, as `2026-11-25 16:48 UTC`. */
export const DATE = /^[0-9]{4}-[0-9]{2}-[0-9]{2}$/;
const MINUTE = /^([0-9]{4}-[0-9]{2}-[0-9]{2}) ((?:[01][0-9]|2[0-3]):[0-5][0-9]) UTC$/;
const INSTANT = /^([0-9]{4}-[0-9]{2}-[0-9]{2})[Tt]((?:[01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9])(?:\.([0-9]{1,9}))?(?:[Zz]|([+-])([01][0-9]|2[0-3]):([0-5][0-9]))$/;
const [YEAR_0, YEAR_10000] = [BigInt(Date.parse("0000-01-01T00:00:00Z")) * 1_000_000n, 253_402_300_800_000_000_000n];

/** secondOf is a UTC date and time of day in nanoseconds since 1970, or nothing for a day that is none, as `2026-02-29`. */
function secondOf(date: string, time: string): bigint | undefined {
  const at = new Date(`${date}T${time}Z`);
  return Number.isNaN(at.getTime()) || at.toISOString().slice(0, 10) !== date ? undefined : BigInt(at.getTime()) * 1_000_000n;
}

/**
 * parseTime reads a time, or nothing. `now` is the present in nanoseconds since 1970, for `now` and
 * `now-DURATION`, which are marked `relative`.
 */
export function parseTime(text: string, now: bigint): QuantitySpan & { relative: boolean } | undefined {
  const span = (low: bigint, length: bigint, relative: boolean) => low < YEAR_0 || low >= YEAR_10000 ? undefined
    : { low, high: low + length >= YEAR_10000 ? undefined : low + length, relative };
  if (text === "now") return span(now, 1n, true);
  if (text.startsWith("now-")) {
    const ago = nanosecondsOf(text.slice(4));
    return ago === undefined ? undefined : span(now - ago, 1n, true);
  }
  if (DATE.test(text)) {
    const day = secondOf(text, "00:00:00");
    return day === undefined ? undefined : span(day, NANOSECONDS.d, false);
  }
  const minute = MINUTE.exec(text);
  if (minute) {
    const start = secondOf(minute[1], `${minute[2]}:00`);
    return start === undefined ? undefined : span(start, NANOSECONDS.m, false);
  }
  const match = INSTANT.exec(text);
  const second = match ? secondOf(match[1], match[2]) : undefined;
  if (!match || second === undefined) return undefined;
  const [, , , fraction = "", sign, hours = "0", minutes = "0"] = match;
  const offset = BigInt(hours) * NANOSECONDS.h + BigInt(minutes) * NANOSECONDS.m;
  return span(second + BigInt(fraction.padEnd(9, "0")) - (sign === "-" ? -offset : offset), 1n, false);
}

/**
 * comparedSpan is what a comparison allows, as `>1.1K`, `<=2026-12-01`, a value alone or `LOW..HIGH`,
 * whose values `read` reads: `>` starts past the span of its value, as after a whole day, and `<=`
 * ends with it. It is "none" where nothing meets it, and undefined where `read` cannot read a value.
 */
export function comparedSpan(match: string, read: (value: string) => QuantitySpan | undefined): Partial<QuantitySpan> | "none" | undefined {
  const [, op, value] = /^([<>]=?)?([^]*)$/.exec(match)!;
  const ends = op ? [value] : value.split("..");
  const [first, last] = [read(ends[0]), read(ends.at(-1)!)];
  if (!first || !last || ends.length > 2) return undefined;
  // Past the last time or the largest size there is nothing.
  if (op === ">" && first.high === undefined) return "none";
  const bounds: Partial<QuantitySpan> = op === ">" ? { low: first.high } : op === ">=" ? { low: first.low } : op === "<" ? { high: first.low } : op === "<=" ? { high: first.high } : { low: first.low, high: last.high };
  if (bounds.low !== undefined && bounds.high !== undefined && bounds.low >= bounds.high) return "none";
  return bounds;
}
