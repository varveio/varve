import { expect, it } from "vitest";
import type { components } from "../api/v1.gen";
import { middleShortened, templateSegments, type Segment } from "./summaryTemplate";

type Field = components["schemas"]["FilePatternSummaryField"];

function field(placeholder: number): Field {
  return {
    placeholder, name: null, type: "counter", min: "1", max: "9", values: null, same_as_field: null, distinct: 9,
    distinct_more_than: null, range_status: "complete", fixed_width: 1, calendar_timestamp: false, top_values: [],
  };
}

const text = (segments: Segment[]) => segments.map((segment) => segment.text).join("");

it("keeps each placeholder numbered as the answer numbers it, with its field", () => {
  const fields = [field(1), field(2)];
  const segments = templateSegments("{1}/run-{2}.json", fields);

  expect(segments.map(({ text, placeholder }) => [text, placeholder])).toEqual([["{1}", 1], ["/run-", undefined], ["{2}", 2], [".json", undefined]]);
  expect(segments[2].field).toBe(fields[1]);
  expect(text(templateSegments("README.md", []))).toBe("README.md");
});

it("shortens a long value in its middle and leaves a short one as it is", () => {
  expect(middleShortened("20231128083443")).toBe("20231128083443");
  expect(middleShortened("1700679099281.67-abcdefgh")).toBe("1700679099…-abcdefgh");
  expect([...middleShortened("é".repeat(30))]).toHaveLength(20);
});
