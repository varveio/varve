import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { compactAge, RelativeTime, relativeTime } from "./RelativeTime";

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-08-14T12:00:00Z"));
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe("RelativeTime", () => {
  it.each([
    ["2026-08-14T11:59:30Z", "just now"],
    ["2026-08-14T11:58:00Z", "2m ago"],
    ["2026-08-14T10:00:00Z", "2h ago"],
    ["2026-08-11T12:00:00Z", "3d ago"],
    ["2026-07-24T12:00:00Z", "3w ago"],
    ["2026-05-16T12:00:00Z", "3mo ago"],
    ["2025-08-20T12:00:00Z", "11mo ago"],
    ["2024-08-14T12:00:00Z", "2y ago"],
  ])("matches Cloud relative-time thresholds for %s", (value, expected) => {
    render(<RelativeTime value={value} />);

    const time = screen.getByText(expected);
    expect(time.tagName).toBe("TIME");
    expect(time.getAttribute("datetime")).toBe(value);
    expect(time.getAttribute("aria-label")).toContain(String(new Date(value).getFullYear()));
  });

  it.each([
    [359, "11mo"],
    [360, "12mo"],
    [364, "12mo"],
    [365, "1y"],
  ])("shows an age of %i days as %s, in months until a whole year", (days, age) => {
    const value = new Date(Date.now() - days * 86_400_000).toISOString();

    expect(compactAge(value)).toBe(age);
    expect(relativeTime(value)).toBe(`${age} ago`);
  });

  it("keeps invalid timestamps legible", () => {
    render(<RelativeTime value="not-a-date" />);

    const value = screen.getByText("not-a-date");
    expect(value.tagName).toBe("SPAN");
    expect(value.getAttribute("title")).toBe("not-a-date");
  });
});
