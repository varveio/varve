import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, expect, it } from "vitest";
import { AttributesField } from "./AttributesField";
import { TagsField } from "./TagsField";

const storageID = "fs_00000000000000000000";

afterEach(cleanup);

function renderWithClient(children: ReactNode) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>);
}

it("returns focus to the attribute chosen last when its editor closes", async () => {
  const user = userEvent.setup();
  renderWithClient(<AttributesField attributes={{ owner: "platform", tier: "gold" }} canEdit path="runs/a" storageID={storageID} />);

  await user.click(screen.getByRole("button", { name: "Edit attribute owner" }));
  await user.click(screen.getByRole("button", { name: "Edit attribute tier" }));
  await user.keyboard("{Escape}");

  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Edit attribute tier" })));
});

it("returns focus to the tag chosen last when its editor closes", async () => {
  const user = userEvent.setup();
  const tags = { owner: { value: "platform", inherited_from: null }, stage: { value: "raw", inherited_from: null } };
  renderWithClient(<TagsField canEdit effective={tags} path="runs/a" storageID={storageID} variant="rows" />);

  await user.click(screen.getByRole("button", { name: /^Edit tag owner/ }));
  await user.click(screen.getByRole("button", { name: /^Edit tag stage/ }));
  await user.keyboard("{Escape}");

  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: /^Edit tag stage/ })));
});

it("shows where to enter a tag's value when Key contains an equals sign", async () => {
  const user = userEvent.setup();
  renderWithClient(<TagsField canEdit effective={{}} path="runs/a" storageID={storageID} variant="rows" />);

  await user.click(screen.getByRole("button", { name: /Add tag/ }));
  const key = screen.getByRole("textbox", { name: "Key" });
  await user.type(key, "owner=platform");

  const hint = screen.getByText("Enter the key here and its value in Value.");
  expect(key.getAttribute("aria-describedby")).toBe(hint.id);
  expect(screen.getByRole("textbox", { name: "Value" })).toHaveProperty("value", "");

  await user.clear(key);
  await user.type(key, "owner");
  expect(screen.queryByText(hint.textContent!)).toBeNull();
});
