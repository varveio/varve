import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { cloudAccountKeys } from "../api/v1/cloudAccounts";
import { Failure, fakeAPI, labAWS, page } from "../test/v1";
import { CloudAccountName } from "./CloudAccountName";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function renderName(client = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
  render(<QueryClientProvider client={client}><CloudAccountName awsProfile="lab-readonly" cloudAccountID={labAWS.id} /></QueryClientProvider>);
}

it("names the Bucket's cloud account from listCloudAccounts, its provider account and the Bucket's own profile in the title", async () => {
  fakeAPI({ "/api/v1/cloud-accounts": page([labAWS]) });
  renderName();

  const name = await screen.findByText("Lab AWS");
  expect(name.getAttribute("title")).toBe("AWS account 123456789012. This Bucket uses AWS profile lab-readonly.");
});

it("shows no cached account once the last read failed", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(cloudAccountKeys.list, [labAWS]);
  client.getQueryCache().find({ queryKey: cloudAccountKeys.list })?.setState({ status: "error", error: new Error("refetch failed") });
  fakeAPI({ "/api/v1/cloud-accounts": new Failure(501, "NOT_IMPLEMENTED") });
  renderName(client);

  expect(screen.queryByText("Lab AWS")).toBeNull();
});
