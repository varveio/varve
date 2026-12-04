import { afterEach, expect, it, vi } from "vitest";
import { copyText } from "./clipboard";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("copies with the legacy command outside a secure context", async () => {
  vi.stubGlobal("navigator", {});
  let copied = "";
  document.execCommand = vi.fn(() => {
    copied = document.querySelector("textarea")?.value ?? "";
    return true;
  });

  await copyText("bucket/runs/");

  expect(copied).toBe("bucket/runs/");
  expect(document.querySelector("textarea")).toBeNull();
});

it("rejects when no mechanism copies", async () => {
  vi.stubGlobal("navigator", {});
  document.execCommand = vi.fn(() => false);

  await expect(copyText("x")).rejects.toThrow("clipboard copy failed");
});
