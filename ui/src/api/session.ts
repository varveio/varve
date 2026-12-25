import { withBase } from "../basePath";
import { setClientsRead } from "./clientsRead";
import { setSite, type Site } from "./site";

const sessionStorageKey = "varve.ui.session";
const sessionHeaderName = "X-Varve-UI-Session";

let activeToken = "";
let whenEnded = () => {};

/** sessionEndedMessage is the one line a tab shows once the browser server refuses its session. */
export const sessionEndedMessage = "This tab's session ended when varve ui restarted. Open the launch URL it printed.";

type SessionEnvironment = {
  hash: string;
  pathAndQuery: string;
  replaceURL(url: string): void;
  read(): string | null;
  write(token: string): void;
};

/**
 * UIConfig is the answer of `/ui/config`: whether the page needs a session, whether some Buckets
 * are read by clients alone (clientsRead), and the site file's content.
 */
type UIConfig = {
  auth_required: boolean;
  clients_read?: boolean;
  site?: Site;
};

function browserEnvironment(): SessionEnvironment {
  return {
    hash: window.location.hash,
    pathAndQuery: `${window.location.pathname}${window.location.search}`,
    replaceURL: (url) => window.history.replaceState(null, "", url),
    read: () => window.sessionStorage.getItem(sessionStorageKey),
    write: (token) => window.sessionStorage.setItem(sessionStorageKey, token),
  };
}

export async function establishSession(
  environment: SessionEnvironment = browserEnvironment(),
  exchange: typeof fetch = fetch,
): Promise<void> {
  const bootstrap = new URLSearchParams(environment.hash.replace(/^#/, "")).get("bootstrap");
  if (!bootstrap) {
    const stored = environment.read();
    if (!stored) throw new Error("This UI session is not authorized. Restart varve ui and use its launch URL.");

    activeToken = stored;
    return;
  }

  environment.replaceURL(environment.pathAndQuery);
  const response = await exchange(withBase("/ui/session"), {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ bootstrap }),
  });
  if (response.status === 401) throw new Error("Restart varve ui and open its new launch URL.");

  const body = (await response.json().catch(() => ({}))) as { token?: string; error?: { message?: string } };
  if (!response.ok || !body.token) {
    throw new Error(body.error?.message ?? "The UI launch token is invalid or expired. Restart varve ui.");
  }

  activeToken = body.token;
  environment.write(body.token);
}

export async function initializeSession(
  environment: SessionEnvironment = browserEnvironment(),
  request: typeof fetch = fetch,
): Promise<void> {
  const response = await request(withBase("/ui/config"), { headers: { accept: "application/json" } });
  const config = (await response.json().catch(() => ({}))) as Partial<UIConfig>;
  if (!response.ok || typeof config.auth_required !== "boolean") {
    throw new Error("The UI configuration is unavailable. Restart varve ui.");
  }
  setClientsRead(config.clients_read === true);
  setSite(config.site ?? {});
  if (!config.auth_required) {
    activeToken = "";
    return;
  }

  await establishSession(environment, request);
}

export function sessionHeader(): Record<string, string> {
  if (!activeToken) return {};

  return { [sessionHeaderName]: activeToken };
}

/**
 * whenSessionEnds sets what the page does, once, when the browser server refuses this tab's session.
 * The server starts one session per run, so a tab kept open across a restart of `varve ui` holds a
 * token the new run refuses, and only the launch URL that run printed starts a new one.
 */
export function whenSessionEnds(handler: () => void): void {
  whenEnded = handler;
}

/** endSession reports that the browser server refused this tab's session. */
export function endSession(): void {
  const handler = whenEnded;
  whenEnded = () => {};
  handler();
}

export function resetSessionForTest(): void {
  activeToken = "";
  whenEnded = () => {};
}
