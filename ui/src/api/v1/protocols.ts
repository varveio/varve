import { queryOptions } from "@tanstack/react-query";
import type { components } from "../v1.gen";
import { get, route } from "./request";

/** Protocol is one way the server lists storage: the parts of an address and the options it takes. */
export type Protocol = components["schemas"]["Protocol"];

/** ProtocolAlias is an address scheme that expands to a protocol at one service. */
export type ProtocolAlias = components["schemas"]["ProtocolAlias"];

/** ProtocolOption is one option of a protocol's Buckets. */
export type ProtocolOption = components["schemas"]["ProtocolOption"];

/** bucketProtocolsQuery lists the protocols the server reads Buckets by, which change only with its version. An older server names no aliases or presets. */
export const bucketProtocolsQuery = queryOptions({
  queryKey: ["v1", "protocols"] as const,
  queryFn: async ({ signal }) => (await get<components["schemas"]["ProtocolList"]>(route`/protocols`, undefined, signal)).items.filter(({ kind }) => kind === "bucket").map((protocol) => ({ ...protocol, aliases: protocol.aliases ?? [], presets: protocol.presets ?? [] })),
  staleTime: Infinity,
});
