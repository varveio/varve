import { describe, expect, it } from "vitest";
import golden from "../../../api/v1/spec/quantities.golden.json";
import { comparedSpan, parseDuration, parseSize, parseTime } from "./quantities";

/** nanoseconds are an instant of the table, in UTC, since 1970. */
function nanoseconds(instant: string) {
  const [, second, fraction = ""] = /^([^.]*?)(?:\.(\d+))?Z$/.exec(instant)!;
  return BigInt(Date.parse(`${second}Z`)) * 1_000_000n + BigInt(fraction.padEnd(9, "0"));
}

type Case = { text: string; refused?: boolean };

describe("the shared table of sizes, durations and times", () => {
  it.each(golden.sizes as (Case & { bytes?: string; fraction?: boolean })[])("reads the size $text", ({ text, refused, bytes, fraction }) => {
    const whole = BigInt(bytes ?? 0);
    expect(parseSize(text)).toEqual(refused ? undefined : { low: fraction ? whole + 1n : whole, high: whole === 2n ** 63n - 1n ? undefined : whole + 1n });
  });

  it.each(golden.durations as (Case & { seconds?: number; nanoseconds?: string })[])("reads the duration $text", ({ text, refused, seconds, nanoseconds: exact }) => {
    expect(parseDuration(text)).toBe(refused ? undefined : exact ? Number(exact) / 1e9 : seconds);
    if (exact) expect(parseTime(`now-${text}`, 0n)?.low).toBe(-BigInt(exact));
  });

  it.each(golden.times as (Case & { at?: string; from?: string; to?: string; relative?: boolean })[])("reads the time $text", ({ text, refused, at, from, to, relative }) => {
    const expected = at ? { low: nanoseconds(at), high: nanoseconds(at) + 1n } : { low: from && nanoseconds(from), high: to && nanoseconds(to) };
    expect(parseTime(text, nanoseconds(golden.now))).toEqual(refused ? undefined : { ...expected, relative: relative ?? false });
  });

  it.each(golden.comparisons as { size?: string; time?: string; gte?: string; lt?: string; none?: boolean }[])("reads the comparison $size$time", ({ size, time, gte, lt, none }) => {
    const span = size ? comparedSpan(size, parseSize) : comparedSpan(time!, (text) => parseTime(text, nanoseconds(golden.now)));
    const bound = (text?: string) => text === undefined ? undefined : size ? BigInt(text) : nanoseconds(text);
    expect(span).toEqual(none ? "none" : { low: bound(gte), high: bound(lt) });
  });
});
