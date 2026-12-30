import { queryOptions } from "@tanstack/react-query";
import type { components } from "../v1.gen";
import { get, route } from "./request";

/** Protocol is one way the server reads Buckets: the parts of an address and the options it takes. */
export type Protocol = components["schemas"]["Protocol"];

/** ProtocolAlias is an address scheme that expands to a protocol at one service. */
export type ProtocolAlias = components["schemas"]["ProtocolAlias"];

/** ProtocolOption is one option of a protocol's Buckets. */
export type ProtocolOption = components["schemas"]["ProtocolOption"];

/** protocolsQuery lists the protocols of the server, which change only with its version. An older server names no aliases or presets. */
export const protocolsQuery = queryOptions({
  queryKey: ["v1", "protocols"] as const,
  queryFn: async ({ signal }) => (await get<components["schemas"]["ProtocolList"]>(route`/protocols`, undefined, signal)).items.map((protocol) => ({ ...protocol, aliases: protocol.aliases ?? [], presets: protocol.presets ?? [] })),
  staleTime: Infinity,
});
