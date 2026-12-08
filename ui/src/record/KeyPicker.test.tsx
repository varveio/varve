import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { KeyPicker, type KeyOption } from "./KeyPicker";
import type { Keys } from "./useKeys";

afterEach(cleanup);

const fields = [{ label: "Fields", items: [{ kind: "field", key: "size", label: "Size" }] satisfies KeyOption[] }];

function keys(status: Keys["status"], tags: string[] = [], retry = vi.fn()): Keys {
  return { status, tags: tags.map((key) => ({ kind: "tag", key, pathCount: 1 })), attributes: [], retry };
}

function optionNames() {
  return within(screen.getByRole("listbox", { name: "Keys" })).queryAllByRole("option").map((option) => option.textContent);
}

it("shows placeholder rows while the keys are read, never Nothing matches", async () => {
  const user = userEvent.setup();
  const { container } = render(<KeyPicker fields={fields} keys={keys("pending")} listLabel="Keys" onSelect={vi.fn()} placeholder="Filter by…" />);

  expect(optionNames()).toEqual(["Size"]);
  expect(container.querySelectorAll(".key-picker-loading [data-slot=skeleton]")).toHaveLength(8);
  await user.type(screen.getByRole("combobox", { name: "Filter by…" }), "zzz");
  expect(screen.queryByText("Nothing matches")).toBeNull();
});

it("lists fields, then tag keys in the key list's order and the keys in use, without display settings, and says Nothing matches once read", async () => {
  const user = userEvent.setup();
  const onSelect = vi.fn();
  const { container } = render(<KeyPicker fields={fields} include={[{ kind: "tag", key: "owner" }, { kind: "attribute", key: "task.realtime-s" }]} keys={keys("success", ["sample", "ui.view.big", "project"])} listLabel="Keys" onSelect={onSelect} placeholder="Filter by…" />);

  expect(screen.getByText("Tags")).toBeTruthy();
  expect(optionNames()).toEqual(["Size", "sample", "project", "owner", "task.realtime-s"]);
  expect(container.querySelector(".key-picker-loading")).toBeNull();

  await user.click(screen.getByRole("option", { name: "sample" }));
  expect(onSelect).toHaveBeenCalledWith({ kind: "tag", key: "sample" });

  await user.type(screen.getByRole("combobox", { name: "Filter by…" }), "zzz");
  expect(screen.getByText("Nothing matches")).toBeTruthy();
});

it("offers Retry after a failure, with the fixed fields still choosable", async () => {
  const user = userEvent.setup();
  const retry = vi.fn();
  render(<KeyPicker fields={fields} keys={keys("error", [], retry)} listLabel="Keys" onSelect={vi.fn()} placeholder="Filter by…" />);

  expect(optionNames()).toEqual(["Size"]);
  expect(screen.getByRole("alert").textContent).toContain("Keys could not be loaded.");
  await user.click(screen.getByRole("button", { name: "Retry" }));
  expect(retry).toHaveBeenCalledTimes(1);
});

it("toggles several keys in multiple mode", async () => {
  const user = userEvent.setup();
  const onValueChange = vi.fn();
  render(<KeyPicker keys={keys("success", ["project", "sample"])} listLabel="Keys" multiple onValueChange={onValueChange} placeholder="Columns" value={[{ kind: "tag", key: "project" }]} />);

  await user.click(screen.getByRole("option", { name: "sample" }));
  expect(onValueChange.mock.calls[0][0]).toEqual([{ kind: "tag", key: "project" }, { kind: "tag", key: "sample" }]);
});

it("picks the first match on Enter once something is typed, and nothing on Enter with the field empty", async () => {
  const user = userEvent.setup();
  const onSelect = vi.fn();
  render(<KeyPicker fields={fields} keys={keys("success", ["my-core.pipeline", "tool"])} listLabel="Keys" onSelect={onSelect} placeholder="Filter by…" />);

  await user.type(screen.getByRole("combobox", { name: "Filter by…" }), "{Enter}");
  expect(onSelect).not.toHaveBeenCalled();
  await user.type(screen.getByRole("combobox", { name: "Filter by…" }), "pipe{Enter}");
  expect(onSelect).toHaveBeenCalledWith({ kind: "tag", key: "my-core.pipeline" });
  cleanup();

  const onValueChange = vi.fn();
  render(<KeyPicker keys={keys("success", ["project", "tool"])} listLabel="Keys" multiple onValueChange={onValueChange} placeholder="Columns" value={[]} />);
  await user.type(screen.getByRole("combobox", { name: "Columns" }), "to{Enter}");
  expect(onValueChange.mock.calls[0][0]).toEqual([{ kind: "tag", key: "tool" }]);
});
