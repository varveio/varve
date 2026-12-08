import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import { registeredCount, ScopeStrip } from "./ScopeStrip";

afterEach(cleanup);

const strip = () => screen.getByTestId("scope-strip");

it("says where, what and from where in one line, and the whole sentence with the full path in its title", () => {
  render(<ScopeStrip source="from the record" what={registeredCount(212, 1317, true)} where={{ text: "In sigma/", title: "my-core-archive:sigma/" }} />);
  expect(strip().textContent).toBe("In sigma/ · 212 of 1,317 registered paths · from the record");
  expect(strip().title).toBe("my-core-archive:sigma/ · 212 of 1,317 registered paths · from the record");
});

it("announces a new count politely", () => {
  render(<ScopeStrip source="from the record" what="1 registered path" where={{ text: "In all storage" }} />);
  expect(screen.getByRole("status")).toBe(strip());
  expect(strip().title).toBe("In all storage · 1 registered path · from the record");
});

it("draws a part not yet read as a skeleton, and leaves a null part out", () => {
  render(<ScopeStrip source={null} what={undefined} where={{ text: "In atlas/" }} />);
  expect(strip().querySelector(".scope-strip-skeleton")).not.toBeNull();
  expect(strip().textContent).toBe("In atlas/ · ");
  expect(strip().title).toBe("In atlas/");
});

it("dims the old count while a new one is asked", () => {
  render(<ScopeStrip source="from the record" stale what="5 registered paths" where={{ text: "In atlas/" }} />);
  expect(screen.getByText("5 registered paths").className).toBe("scope-strip-stale");
  expect(screen.getByText("from the record").className).toBe("");
});

it("counts the population, and how many match once a query narrows it", () => {
  expect(registeredCount(undefined, 1, false)).toBe("1 registered path");
  expect(registeredCount(3, 1317, false)).toBe("1,317 registered paths");
  expect(registeredCount(0, 1317, true)).toBe("0 of 1,317 registered paths");
});
