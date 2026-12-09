import { serverEndpoint } from "../lib/command";
import { useQuery } from "@tanstack/react-query";
import { Lock } from "lucide-react";
import { useSyncExternalStore } from "react";
import { recordQuery } from "../api/v1/machines";
import { getConnectionState, subscribeToConnection } from "../api/v1/request";
import { Badge } from "../components/ui/badge";
import { Hint } from "../components/ui/hint";

/** READ_ONLY_NOTE is what the Read-only badge says of a read-only server. */
const READ_ONLY_NOTE = "This Varve server is read-only. Nothing here can be changed, and it does not read the storage.";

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
    ? `Connected to ${serverEndpoint()}${build ? ` (${build})` : ""}`
    : connecting ? `Connecting to ${serverEndpoint()}` : `Connection to ${serverEndpoint()} lost`;
  return <Hint title={connection}><span aria-label={connection} role="status" tabIndex={0} className={`server-status ${state}`}>
    <span className="status-dot" aria-hidden />
    {!compact && <span>{answered ? window.location.host : connecting ? "Connecting" : "Offline"}</span>}
  </span></Hint>;
}

/**
 * ReadOnlyBadge marks a read-only server, the browser's one word on it, once a page has read the
 * record; it sends no read of its own. The icon rail has room for a lock alone, with the same
 * name and note.
 */
export function ReadOnlyBadge({ className = "flex", icon = false }: { className?: string; icon?: boolean }) {
  const readOnly = useQuery({ ...recordQuery, enabled: false }).data?.server?.read_only;
  if (!readOnly) return null;

  const mark = icon
    ? <span aria-label="Read-only" className="inline-flex size-8 items-center justify-center text-[var(--secondary-text)]" role="img" tabIndex={0}><Lock aria-hidden className="size-4" /></span>
    : <Badge tabIndex={0}>Read-only</Badge>;
  return <div className={className}><Hint title={READ_ONLY_NOTE}>{mark}</Hint></div>;
}
