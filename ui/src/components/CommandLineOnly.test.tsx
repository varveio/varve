import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { UNTYPABLE } from "../lib/command";
import { CommandLineOnly } from "./CommandLineOnly";

const written = (line: string) => ({ shown: line, full: line, remote: false });

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("CommandLineOnly", () => {
  it("no longer says Copied. once the command shown is not the one copied", async () => {
    const writeText = vi.fn(async () => undefined);
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    const view = render(<CommandLineOnly command={written("varve storage add s3://lab --s3-region auto")}>Why.</CommandLineOnly>);

    await userEvent.click(screen.getByRole("button", { name: "Copy command" }));
    expect(screen.getByText("Copied.")).toBeTruthy();

    view.rerender(<CommandLineOnly command={written("varve storage add s3://lab --s3-region eu-west-1")}>Why.</CommandLineOnly>);
    expect(screen.queryByText("Copied.")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Copy command" }));
    expect(writeText).toHaveBeenLastCalledWith("varve storage add s3://lab --s3-region eu-west-1");
    expect(screen.getByText("Copied.")).toBeTruthy();
  });

  it("offers nothing to copy where no command can be printed", () => {
    render(<CommandLineOnly command={{ ...written(UNTYPABLE), untypable: true }}>Why.</CommandLineOnly>);

    expect(screen.getByText(UNTYPABLE)).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("says when it could not copy, so the person copies the shown command", async () => {
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText: async () => { throw new Error("denied"); } } });
    Object.assign(document, { execCommand: () => false });
    render(<CommandLineOnly command={written("varve inventory create lab")}>Listing is started from the command line.</CommandLineOnly>);

    await userEvent.click(screen.getByRole("button", { name: "Copy command" }));
    expect(screen.getByText("Could not copy; select the command and copy it.")).toBeTruthy();
  });
});
