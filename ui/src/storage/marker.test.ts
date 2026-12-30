import { describe, expect, it, vi } from "vitest";
import { APIFailure } from "../api/v1/request";
import { shellWord } from "../lib/command";
import { markerMove, markerSentence } from "./marker";

/** recordedElsewhere is the refusal of adding a disk whose marker names work, recorded at another path. */
function recordedElsewhere(found: string) {
  const details = { reason: "recorded_elsewhere", marker_path: `${found}/.varveio-fs`, found_path: found, slug: "work", recorded_path: "/mnt/work" };
  return new APIFailure({ code: "MARKER_CONFLICT", message: "the marker names the Filesystem work", details, request_id: null }, 409);
}

describe("markerMove", () => {
  it("quotes the path for the client's own shell, not by how the server spells it", () => {
    expect(markerMove(recordedElsewhere("/mnt/my disk"), "windows")).toBe(`If this is that disk, move it: varve storage edit work --path "/mnt/my disk"`);
    expect(markerMove(recordedElsewhere("C:\\disk"), "posix")).toBe("If this is that disk, move it: varve storage edit work --path 'C:\\disk'");
    expect(markerMove(recordedElsewhere("C:\\disk"), "windows")).toBe("If this is that disk, move it: varve storage edit work --path C:\\disk");
  });

  it("writes a line feed as a POSIX shell reads it, and gives no line where the client's shell cannot carry it", () => {
    expect(markerMove(recordedElsewhere("/mnt/line\nbreak"), "posix")).toBe("If this is that disk, move it: varve storage edit work --path $'/mnt/line\\nbreak'");
    expect(markerMove(recordedElsewhere("/mnt/line\nbreak"), "windows")).toBeUndefined();
    expect(markerMove(recordedElsewhere("/mnt/nul\0here"), "posix")).toBeUndefined();
  });

  it("gives no line for Windows when PowerShell would not read the path as it is in double quotes", () => {
    expect(markerMove(recordedElsewhere("/mnt/$HOME"), "posix")).toBe("If this is that disk, move it: varve storage edit work --path '/mnt/$HOME'");
    for (const path of ["/mnt/$HOME", "/mnt/a`b", '/mnt/a"b', "/mnt/a\u201cb"]) {
      expect(markerMove(recordedElsewhere(path), "windows")).toBeUndefined();
    }
  });

  it("takes the system from the browser, and gives no line when the browser does not say it", () => {
    vi.stubGlobal("navigator", { platform: "Win32", userAgent: "" });
    expect(markerMove(recordedElsewhere("/mnt/my disk"))).toBe(`If this is that disk, move it: varve storage edit work --path "/mnt/my disk"`);
    vi.stubGlobal("navigator", { platform: "MacIntel", userAgent: "" });
    expect(markerMove(recordedElsewhere("/mnt/my disk"))).toBe("If this is that disk, move it: varve storage edit work --path '/mnt/my disk'");
    vi.stubGlobal("navigator", { platform: "", userAgent: "" });
    expect(markerMove(recordedElsewhere("/mnt/disk"))).toBeUndefined();
    vi.unstubAllGlobals();
  });
});

describe("markerSentence", () => {
  it("says why a marker was not written by its reason, and otherwise by the server's message, never by the bare code", () => {
    const error = (reason: string, message: string) => ({ code: "MARKER_CONFLICT" as const, message, details: { reason }, request_id: null });

    expect(markerSentence({ path: "/mnt/work/.varveio-fs", outcome: "failed", error: error("not_writable", "the marker /mnt/work/.varveio-fs could not be created: read-only file system") }))
      .toBe("Marker not written: the mount is read-only, or Varve may not write there");
    expect(markerSentence({ path: "/mnt/work/.varveio-fs", outcome: "failed", error: error("busy", "the marker /mnt/work/.varveio-fs could not be created: device busy") }))
      .toBe("Marker not written: the marker /mnt/work/.varveio-fs could not be created: device busy");
  });
});

describe("shellWord", () => {
  it("quotes leading @ on Windows to avoid PowerShell splatting, while leaving inner @ bare", () => {
    expect(shellWord("@manifest.json", "windows")).toBe('"@manifest.json"');
    expect(shellWord("@manifest.json", "posix")).toBe("@manifest.json");
    expect(shellWord("user@host", "windows")).toBe("user@host");
  });

  it("quotes hostile control characters combined with apostrophes safely on POSIX and refuses them on Windows", () => {
    expect(shellWord("/tmp/it's\nhere", "posix")).toBe("$'/tmp/it\\'s\\nhere'");
    expect(shellWord("/tmp/it's\nhere", "windows")).toBeUndefined();
  });
});
