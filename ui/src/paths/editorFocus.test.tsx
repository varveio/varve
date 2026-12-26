import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import type { PathRow, Tags } from "../explorer/legacyRows";
import { PathRecord } from "./PathRecord";

const storageID = "fs_00000000000000000000";

afterEach(cleanup);

function renderRecord(tags: Tags, attributes: PathRow["attributes"] = {}) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, enabled: false } } });
  const row = { storage_id: storageID, path: "runs/a", registered: true, registered_at: null, description: null, attributes, tags, kind: null, exact: null, coverage: null, stats: null, observed_at: null, current_through: null, observation_source: null, observation_run: null, exclusions: null } satisfies PathRow;
  const root = createRootRoute({
    component: () => <PathRecord canEdit layout="card" path="runs/a" row={row} storage={{ id: storageID, kind: "filesystem", name: "work", href: (path) => `/s/work/${path}` }} />,
  });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) });
  return render(<QueryClientProvider client={queryClient}><RouterProvider router={router} /></QueryClientProvider>);
}

it("opens each editor from its section's Edit, and Escape returns focus to Edit", async () => {
  const user = userEvent.setup();
  renderRecord({ owner: { value: "platform", inherited_from: null } }, { tier: "gold" });

  for (const name of ["Edit tags", "Edit attributes"]) {
    await user.click(await screen.findByRole("button", { name }));
    expect(screen.getByRole("textbox", { name: "Key" })).toBeTruthy();
    expect(screen.queryByRole("button", { name })).toBeNull();
    await user.keyboard("{Escape}");

    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name })));
    expect(screen.queryByRole("textbox", { name: "Key" })).toBeNull();
  }
});

it("offers + Add tag and + Add attribute with nothing to show, and returns focus there", async () => {
  const user = userEvent.setup();
  renderRecord({});

  for (const name of ["+ Add tag", "+ Add attribute"]) {
    await user.click(await screen.findByRole("button", { name }));
    await user.click(screen.getByRole("button", { name: /^Cancel/ }));
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name })));
  }
});

it("shows where to enter a tag's value when Key contains an equals sign", async () => {
  const user = userEvent.setup();
  renderRecord({});

  await user.click(await screen.findByRole("button", { name: "+ Add tag" }));
  const key = screen.getByRole("textbox", { name: "Key" });
  await user.type(key, "owner=platform");

  const hint = screen.getByText("Enter the key here and its value in Value.");
  expect(key.getAttribute("aria-describedby")).toBe(hint.id);
  expect(screen.getByRole("textbox", { name: "Value" })).toHaveProperty("value", "");

  await user.clear(key);
  await user.type(key, "owner");
  expect(screen.queryByText(hint.textContent!)).toBeNull();
});
