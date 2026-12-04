import { queryOptions } from "@tanstack/react-query";
import type { components } from "../v1.gen";
import { every, route } from "./request";

export type CloudAccount = components["schemas"]["CloudAccount"];

/** cloudAccountKeys are the query keys of cloud-account reads; `all` is the prefix of every one. */
export const cloudAccountKeys = {
  all: ["v1", "cloud-accounts"] as const,
  list: ["v1", "cloud-accounts", "list"] as const,
};

/** listCloudAccounts reads every cloud account of the record, in slug order. */
export async function listCloudAccounts(signal?: AbortSignal) {
  return every<CloudAccount>(route`/cloud-accounts`, {}, signal);
}

export const cloudAccountListQuery = queryOptions({ queryKey: cloudAccountKeys.list, queryFn: ({ signal }) => listCloudAccounts(signal) });
