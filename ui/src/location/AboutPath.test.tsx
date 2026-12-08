import { act, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useAboutSide } from "./AboutPath";

afterEach(() => {
  vi.restoreAllMocks();
  window.localStorage.clear();
});

it("puts About beside the contents unless this browser kept \"false\"", () => {
  window.localStorage.setItem("varve.about.side", "junk");
  expect(renderHook(() => useAboutSide()).result.current.side).toBe(true);

  window.localStorage.setItem("varve.about.side", "false");
  expect(renderHook(() => useAboutSide()).result.current.side).toBe(false);
});

it("keeps working where the browser refuses its storage", () => {
  vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("denied"); });
  const setItem = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("denied"); });
  const { result } = renderHook(() => useAboutSide());
  expect(result.current.side).toBe(true);

  act(() => result.current.toggle());
  expect(result.current.side).toBe(false);
  expect(setItem).toHaveBeenCalledWith("varve.about.side", "false");
});
