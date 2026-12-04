import { useQuery } from "@tanstack/react-query";
import { useSyncExternalStore } from "react";
import { recordQuery } from "../api/v1/machines";
import { getConnectionState, subscribeToConnection } from "../api/v1/request";
import { Hint } from "../components/ui/hint";

/**
 * ServerStatus names the connection state in both the full and compact shell. The server is
 * connected when it answers the latest API request and offline when transport fails. Once a page
 * has read the record and it names the server's build, the connected state names its version and
 * the API's; the status sends no read of its own.
 */
export function ServerStatus({ compact = false }: { compact?: boolean }) {
  const state = useSyncExternalStore(subscribeToConnection, getConnectionState);
  const server = useQuery({ ...recordQuery, enabled: false }).data?.server;
  const answered = state === "connected";
  const connecting = state === "connecting";
  const build = server?.version
    ? `${server.name ? `${server.name} ` : ""}${server.version}${server.api_version ? `, API ${server.api_version}` : ""}`
    : "";
  const connection = answered
    ? `Connected to ${window.location.origin}${build ? ` (${build})` : ""}`
    : connecting ? `Connecting to ${window.location.origin}` : `Connection to ${window.location.origin} lost`;
  return <Hint title={connection}><span aria-label={connection} role="status" tabIndex={0} className={`server-status ${state}`}>
    <span className="status-dot" aria-hidden />
    {!compact && <span>{answered ? window.location.host : connecting ? "Connecting" : "Offline"}</span>}
  </span></Hint>;
}
