import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { DescriptionField } from "./DescriptionField";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function renderField(clamp: boolean, overflows: boolean) {
  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockImplementation(function (this: HTMLElement) {
    return overflows && this.classList.contains("description-clamped") ? 120 : 0;
  });
  render(<QueryClientProvider client={new QueryClient()}><DescriptionField canEdit clamp={clamp} description="A long description" path="" storageID="bk_1" /></QueryClientProvider>);
}

it("clamps a long description to two lines and shows the rest on more", async () => {
  const user = userEvent.setup();
  renderField(true, true);

  const text = screen.getByText("A long description");
  expect(text.classList.contains("description-clamped")).toBe(true);
  await user.click(screen.getByRole("button", { name: "more" }));
  expect(text.classList.contains("description-clamped")).toBe(false);
  expect(screen.getByRole("button", { name: "less" }).getAttribute("aria-expanded")).toBe("true");
});

it("offers more only when the description does not fit, and only where asked", () => {
  renderField(true, false);
  expect(screen.queryByRole("button", { name: "more" })).toBeNull();
  cleanup();

  renderField(false, true);
  expect(screen.getByText("A long description").classList.contains("description-clamped")).toBe(false);
  expect(screen.queryByRole("button", { name: "more" })).toBeNull();
});
