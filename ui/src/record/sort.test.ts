import { describe, expect, it } from "vitest";
import { directionWords, firstDirection, nextSort, parseSort, sortOn, sortParam } from "./sort";

describe("sort", () => {
  it("reads the URL's spellings and writes them back", () => {
    expect(parseSort("-size")).toEqual({ field: "size", dir: "desc" });
    expect(parseSort("-@task.peak-rss-bytes")).toEqual({ field: "@task.peak-rss-bytes", dir: "desc" });
    expect(parseSort("my-core.pipeline")).toEqual({ field: "my-core.pipeline", dir: "asc" });
    expect(parseSort('-"size"')).toEqual({ field: '"size"', dir: "desc" });
    for (const text of ["", "-", "Size", "@", '"Bad"', "a b", 4]) expect(parseSort(text)).toBeUndefined();
    expect(sortParam({ field: "path", dir: "asc" })).toBeUndefined();
    expect(sortParam({ field: "path", dir: "desc" })).toBe("-path");
  });

  it("quotes a tag keyed by a built-in word, so it is read back as the tag", () => {
    for (const key of ["size", "cost"]) {
      const param = sortParam({ field: parseSort(`"${key}"`)!.field, dir: "asc" })!;
      expect(param).toBe(`"${key}"`);
      expect(sortOn(parseSort(param)!.field)).toBe("tag");
    }
    expect(parseSort("cost")).toEqual({ field: '"cost"', dir: "asc" });
  });

  it("says what a field names", () => {
    expect(sortOn("size")).toBe("builtin");
    expect(sortOn('"size"')).toBe("tag");
    expect(sortOn("@task.exit-code")).toBe("attribute");
  });

  it("sorts the path and tags A to Z first, and figures, times and attributes largest or newest first", () => {
    expect(["path", "my-core.pipeline", "size", "files", "modified", "registered", "refreshed", "@x"].map(firstDirection)).toEqual(["asc", "asc", "desc", "desc", "desc", "desc", "desc", "desc"]);
  });

  it("turns a heading through its first direction, the other, then back to the path", () => {
    const steps = [undefined, nextSort(undefined, "tool")];
    steps.push(nextSort(steps[1], "tool"), nextSort(nextSort(steps[1], "tool"), "tool"));
    expect(steps.slice(1)).toEqual([{ field: "tool", dir: "asc" }, { field: "tool", dir: "desc" }, { field: "path", dir: "asc" }]);
    expect(nextSort({ field: "tool", dir: "asc" }, "size")).toEqual({ field: "size", dir: "desc" });
    expect(nextSort(undefined, "path")).toEqual({ field: "path", dir: "desc" });
    expect(nextSort({ field: "path", dir: "desc" }, "path")).toEqual({ field: "path", dir: "asc" });
  });

  it("names directions by what the field holds", () => {
    expect(directionWords("my-core.pipeline")).toEqual(["A to Z", "Z to A"]);
    expect(directionWords("size")).toEqual(["Smallest first", "Largest first"]);
    expect(directionWords("modified")).toEqual(["Oldest first", "Newest first"]);
    expect(directionWords("@task.exit-code")).toEqual(["Smallest first", "Largest first"]);
    expect(directionWords("@error.message", false)).toEqual(["A to Z", "Z to A"]);
    // An attribute named for a time reads as one, whatever its values are counted as: a date is not the largest first.
    expect(directionWords("@run.started", false)).toEqual(["Oldest first", "Newest first"]);
    expect(directionWords("@run.finished-at")).toEqual(["Oldest first", "Newest first"]);
    expect(directionWords("@task.realtime")).toEqual(["Smallest first", "Largest first"]);
  });
});
