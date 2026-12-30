import { describe, expect, it } from "vitest";
import golden from "../../../api/v1/spec/quantities.golden.json";
import { parseDuration, parseSize, parseTime } from "./quantities";

/** nanoseconds are an instant of the table, in UTC, since 1970. */
function nanoseconds(instant: string) {
  const [, second, fraction = ""] = /^([^.]*?)(?:\.(\d+))?Z$/.exec(instant)!;
  return BigInt(Date.parse(`${second}Z`)) * 1_000_000n + BigInt(fraction.padEnd(9, "0"));
}

type Case = { text: string; refused?: boolean };

describe("the shared table of sizes, durations and times", () => {
  it.each(golden.sizes as (Case & { bytes?: string; fraction?: boolean })[])("reads the size $text", ({ text, refused, bytes, fraction }) => {
    const whole = BigInt(bytes ?? 0);
    expect(parseSize(text)).toEqual(refused ? undefined : { low: fraction ? whole + 1n : whole, high: whole + 1n });
  });

  it.each(golden.durations as (Case & { seconds?: number })[])("reads the duration $text", ({ text, refused, seconds }) => {
    expect(parseDuration(text)).toBe(refused ? undefined : seconds);
  });

  it.each(golden.times as (Case & { at?: string; from?: string; to?: string; relative?: boolean })[])("reads the time $text", ({ text, refused, at, from, to, relative }) => {
    const expected = at ? { low: nanoseconds(at), high: nanoseconds(at) + 1n } : { low: from && nanoseconds(from), high: to && nanoseconds(to) };
    expect(parseTime(text, nanoseconds(golden.now))).toEqual(refused ? undefined : { ...expected, relative: relative ?? false });
  });
});
