import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { fittedCount, TagChip, TagChipRow } from "./TagChip";

it("invokes the sibling delete control with Space", async () => {
  const onDelete = vi.fn();
  const user = userEvent.setup();

  render(<TagChip tagKey="owner" value="storage" onClick={vi.fn()} onDelete={onDelete} />);

  const remove = screen.getByRole("button", { name: "Remove tag owner" });
  remove.focus();
  await user.keyboard(" ");
  expect(onDelete).toHaveBeenCalledTimes(1);
});

it("names the storage root as an inherited tag's source", async () => {
  const user = userEvent.setup();

  render(<TagChip tagKey="project" value="study" inherited sourcePath="" />);

  await user.hover(screen.getByText("study"));
  expect((await screen.findByRole("tooltip")).textContent).toBe("Inherited from the root");
});

it("names a truncated chip's full key and value in its tooltip", async () => {
  const user = userEvent.setup();
  const scrollWidth = vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockImplementation(function (this: HTMLElement) {
    return this.classList.contains("tag-value") ? 400 : 0;
  });

  render(<><TagChip tagKey="owner" value="a-very-long-storage-team-name" /><TagChip tagKey="project" value="a-long-inherited-study" inherited sourcePath="" /></>);

  const plain = screen.getByText("a-very-long-storage-team-name").closest<HTMLElement>(".tag-chip")!;
  await user.hover(plain);
  expect(plain.getAttribute("title")).toBe("owner a-very-long-storage-team-name");

  await user.hover(screen.getByText("a-long-inherited-study"));
  await waitFor(() => expect(screen.getByRole("tooltip").textContent).toBe("project a-long-inherited-studyInherited from the root"));
  scrollWidth.mockRestore();
});

it("fits as many chips as one line holds, keeping room for the +N count", () => {
  // Three 60 px chips, 4 px gaps, a 32 px count.
  expect(fittedCount([60, 60, 60], 188, 4, 32)).toBe(3);
  expect(fittedCount([60, 60, 60], 187, 4, 32)).toBe(2);
  expect(fittedCount([60, 60, 60], 159, 4, 32)).toBe(1);
  // The first chip always shows, shrinking to an ellipsis, and the rest are counted.
  expect(fittedCount([300, 60], 120, 4, 32)).toBe(1);
  expect(fittedCount([], 120, 4, 32)).toBe(0);
  // When every chip fits, no room is kept for a count that will not appear.
  expect(fittedCount([60, 20], 84, 4, 32)).toBe(2);
});

it("measures a fitted row again once a web font finishes loading", async () => {
  const rowWidth = 188;
  let chipWidth = 60;
  // Like the browser's, observing an element delivers a first notification.
  class FakeResizeObserver {
    constructor(private readonly callback: ResizeObserverCallback) {}
    observe(target: Element) {
      queueMicrotask(() => this.callback([{ target, contentRect: { width: rowWidth } } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver));
    }
    unobserve() {}
    disconnect() {}
  }
  vi.stubGlobal("ResizeObserver", FakeResizeObserver);
  const offsetWidth = vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockImplementation(function (this: HTMLElement) {
    return this.classList.contains("tag-chip") ? chipWidth : 32;
  });
  const fonts = new EventTarget();
  Object.defineProperty(document, "fonts", { configurable: true, value: fonts });
  let row: HTMLElement;
  const visible = () => row.querySelectorAll(".tag-chip:not([data-overflowed])").length;

  try {
    ({ container: row } = render(<TagChipRow fit tags={[{ key: "kind", value: "dataset" }, { key: "project", value: "study" }, { key: "owner", value: "storage" }]} />));
    await waitFor(() => expect(visible()).toBe(3));

    // The same tags, wider once the bundled font replaces its fallback.
    chipWidth = 80;
    act(() => void fonts.dispatchEvent(new Event("loadingdone")));
    await waitFor(() => expect(visible()).toBe(1));
    expect(row.textContent).toContain("+2");
  } finally {
    Reflect.deleteProperty(document, "fonts");
    offsetWidth.mockRestore();
    vi.unstubAllGlobals();
  }
});
