import { beforeEach, describe, expect, it, vi } from "vitest";
import { establishSession, initializeSession, resetSessionForTest, sessionHeader } from "./session";

beforeEach(() => resetSessionForTest());

describe("establishSession", () => {
  it("exchanges the fragment once, removes it, and retains only the session token", async () => {
    const replaceURL = vi.fn();
    const write = vi.fn();
    const exchange = vi.fn(async () => new Response(JSON.stringify({ token: "session-token" }), {
      status: 200,
      headers: { "content-type": "application/json" },
    }));

    await establishSession({
      hash: "#bootstrap=launch-token",
      pathAndQuery: "/?view=root",
      replaceURL,
      read: () => null,
      write,
    }, exchange);

    expect(replaceURL).toHaveBeenCalledWith("/?view=root");
    expect(write).toHaveBeenCalledWith("session-token");
    expect(exchange).toHaveBeenCalledWith("/ui/session", expect.objectContaining({
      method: "POST",
      body: JSON.stringify({ bootstrap: "launch-token" }),
    }));
    expect(sessionHeader()).toEqual({ "X-Varve-UI-Session": "session-token" });
  });

  it.each([
    [401, "Restart varve ui and open its new launch URL."],
    [403, "Launch denied."],
  ])("shows the expected launch exchange error for status %s", async (status, message) => {
    const exchange = vi.fn(async () => Response.json({ error: { message: "Launch denied." } }, { status }));

    await expect(establishSession({
      hash: "#bootstrap=launch-token",
      pathAndQuery: "/",
      replaceURL: vi.fn(),
      read: () => null,
      write: vi.fn(),
    }, exchange)).rejects.toThrow(message);
  });

  it("reuses a session-scoped token after a page reload", async () => {
    const exchange = vi.fn();
    await establishSession({
      hash: "",
      pathAndQuery: "/",
      replaceURL: vi.fn(),
      read: () => "stored-session",
      write: vi.fn(),
    }, exchange);

    expect(exchange).not.toHaveBeenCalled();
    expect(sessionHeader()).toEqual({ "X-Varve-UI-Session": "stored-session" });
  });
});

describe("initializeSession", () => {
  const environment = {
    hash: "",
    pathAndQuery: "/",
    replaceURL: vi.fn(),
    read: () => null,
    write: vi.fn(),
  };

  it("starts without a session exchange when the same-origin configuration disables auth", async () => {
    const request = vi.fn(async () => new Response(JSON.stringify({ auth_required: false }), { status: 200 }));

    await initializeSession(environment, request);

    expect(request).toHaveBeenCalledTimes(1);
    expect(request).toHaveBeenCalledWith("/ui/config", { headers: { accept: "application/json" } });
    expect(sessionHeader()).toEqual({});
  });

  it("uses session authentication when the same-origin configuration requires it", async () => {
    const request = vi.fn(async (input: RequestInfo | URL) => new Response(JSON.stringify(String(input) === "/ui/config"
      ? { auth_required: true }
      : { token: "session-token" }), { status: 200 }));

    await initializeSession({ ...environment, hash: "#bootstrap=launch-token" }, request);

    expect(request).toHaveBeenCalledTimes(2);
    expect(sessionHeader()).toEqual({ "X-Varve-UI-Session": "session-token" });
  });
});
