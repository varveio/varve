import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { CommandStrip } from "./CommandLine";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const full = "varve show archive:runs/ --endpoint https://varve.example.org";
const remote = { shown: "varve show archive:runs/", full, remote: true };

function renderStrip(command = remote) {
  const writeText = vi.fn(async () => undefined);
  vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
  render(<CommandStrip className="inside-command" command={command} />);
  return { strip: screen.getByRole("button", { name: `Copy command: ${command.full}` }), writeText };
}

it("shows a command's short form, and copies its full one on a click anywhere on the strip or by the keyboard, saying so", async () => {
  const { strip, writeText } = renderStrip();

  // The page reads the short command; the hover has the one that works from the reader's own machine.
  expect(strip.querySelector("code")?.textContent).toBe("$ varve show archive:runs/");
  expect(strip.getAttribute("title")).toBe(full);
  fireEvent.click(strip.querySelector("code")!);
  await waitFor(() => expect(strip.textContent).toContain("Copied, with --endpoint for this server"));
  expect(writeText).toHaveBeenCalledWith(full);

  fireEvent.keyDown(strip, { key: "Enter" });
  fireEvent.keyDown(strip, { key: " " });
  await waitFor(() => expect(writeText).toHaveBeenCalledTimes(3));
});

it("copies nothing on the click that ends a selection, and puts the full command on the clipboard when that selection is copied", () => {
  const { strip, writeText } = renderStrip();

  vi.spyOn(window, "getSelection").mockReturnValue({ isCollapsed: false } as Selection);
  fireEvent.click(strip);
  expect(writeText).not.toHaveBeenCalled();

  const setData = vi.fn();
  const copied = fireEvent.copy(strip, { clipboardData: { setData } });
  expect(setData).toHaveBeenCalledWith("text/plain", full);
  // The browser's own copy of the short text is prevented.
  expect(copied).toBe(false);
});

it("says plain Copied on this machine, and keeps a long command one line whose head gives way and whose end stays", async () => {
  const shown = "varve show archive:a/very/long/path/with/many/folders/under/it/";
  const { strip } = renderStrip({ shown, full: shown, remote: false });

  // The cut is the layout's: the text is whole in the page, in two runs, the last of them the command's end.
  expect(strip.querySelector(".middle-text")?.textContent).toBe(shown);
  expect(strip.querySelector(".middle-tail")?.textContent).toBe(shown.slice(-18));
  fireEvent.click(strip);
  await waitFor(() => expect(strip.querySelector(".command-copied")?.textContent).toBe("Copied"));
});
