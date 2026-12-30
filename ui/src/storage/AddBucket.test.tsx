import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { setClientsRead } from "../api/clientsRead";
import { archive, protocols, record } from "../test/v1";
import { addCommands, AddStoragePage } from "./AddStorage";
import { type BucketDraft, bucketErrors, typedAddress } from "./bucketDraft";

afterEach(() => {
  cleanup();
  setClientsRead(false);
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

type Answer = { status?: number; body: unknown };

/** renderAdd shows the page over a server that answers each POST with the next of its answers, and records them. */
function renderAdd(answers: Record<string, Answer[]> = {}, reader = "server", listed: unknown[] = protocols) {
  const posts: { path: string; body: unknown }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = String(input).replace("/api/v1", "");
    if (init?.method === "POST") {
      posts.push({ path, body: JSON.parse(String(init.body)) });
      const { status = 200, body } = answers[path]?.shift() ?? { status: 500, body: {} };
      return Response.json(body, { status });
    }
    if (path === "/protocols") return Response.json({ items: listed });
    if (path === "/record") return Response.json({ ...record, server: { ...record.server, default_reader: reader } });
    return Response.json({ items: [], total: 0, next_cursor: null });
  }));
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const router = createRouter({ routeTree: createRootRoute({ component: AddStoragePage }), history: createMemoryHistory({ initialEntries: ["/add-storage"] }) });
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><RouterProvider router={router} /></QueryClientProvider>);
  return { posts, router };
}

const text = (name: string) => screen.getByRole("textbox", { name });
const press = (name: string) => userEvent.click(screen.getByRole("button", { name }));
const added = { body: { storage: archive, created: true, marker: null, registration_result: null } };
const commands = () => screen.getAllByRole("note").map((note) => note.querySelector("pre code")?.textContent);

describe("adding a Bucket", () => {
  it.each([
    { label: "Amazon S3 or compatible", fields: { Bucket: "logs", Region: "eu-west-1" }, body: { uri: "s3://logs", options: { region: "eu-west-1" } } },
    { label: "Google Cloud Storage", fields: { Bucket: "logs", "Billing project": "lab-billing", "Slug (optional)": "lab-logs" }, body: { uri: "gs://logs", options: { billing_project: "lab-billing" }, slug: "lab-logs" } },
    { label: "Azure Blob Storage", fields: { "Storage account": "mediastore", Container: "images" }, body: { uri: "az://mediastore/images" } },
    { label: "Vercel Blob", fields: { "Store ID": "store_a1B2" }, body: { uri: "vercel://store_a1B2" } },
  ])("asks for the parts of a $label address", async ({ label, fields, body }) => {
    const { posts, router } = renderAdd({ "/storage": [added] });
    await userEvent.click(await screen.findByRole("radio", { name: label }));
    for (const [name, value] of Object.entries(fields)) await userEvent.type(text(name), value);
    await press("Add");
    await waitFor(() => expect(posts).toEqual([{ path: "/storage", body }]));
    await waitFor(() => expect(router.state.location.pathname).toBe("/s/archive"));
  });

  it("fills every part from a pasted address, whatever store was chosen", async () => {
    renderAdd();
    await userEvent.click(await screen.findByRole("textbox", { name: "Bucket" }));
    await userEvent.paste("az://mediastore/images/");
    expect((screen.getByRole("radio", { name: "Azure Blob Storage" }) as HTMLInputElement).checked).toBe(true);
    expect((text("Storage account") as HTMLInputElement).value).toBe("mediastore");
    expect((text("Container") as HTMLInputElement).value).toBe("images");
  });

  it("adds a public Bucket as one, and lists it at once", async () => {
    const { posts, router } = renderAdd({ "/storage": [added], [`/storage/${archive.id}/inventories`]: [{ body: { inventory: {}, created: true } }] });
    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await userEvent.type(text("Region"), "us-east-1");
    await userEvent.click(screen.getByLabelText("Read without credentials (public bucket)"));
    await userEvent.click(screen.getByLabelText(/List it now/));
    await press("Add");
    await waitFor(() => expect(posts).toEqual([
      { path: "/storage", body: { uri: "s3://logs", options: { region: "us-east-1" }, anonymous: true } },
      { path: `/storage/${archive.id}/inventories`, body: {} },
    ]));
    await waitFor(() => expect(router.state.location.pathname).toBe("/s/archive"));
  });

  it("gives the command, and sends nothing, once an endpoint or a credential is typed", async () => {
    const { posts } = renderAdd();
    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "lab data");
    await userEvent.click(screen.getByText("Another endpoint or named credentials"));
    await userEvent.type(text("Endpoint URL"), "https://minio.example");
    await userEvent.click(screen.getByLabelText(/List it now/));

    const typed = "'s3://lab data' --endpoint-url https://minio.example";
    expect(commands()).toEqual([`varve storage check ${typed}`, `varve storage add ${typed} --s3-region REGION --slug SLUG && varve inventory create SLUG`]);
    expect(screen.queryByRole("button", { name: "Add" })).toBeNull();
    await userEvent.type(text("Region"), "auto{Enter}");
    expect(posts).toEqual([]);

    // Each of the others needs the command too, and public access rules both out.
    await userEvent.clear(text("Endpoint URL"));
    expect(screen.getByRole("button", { name: "Add" })).toBeTruthy();
    await userEvent.type(text("AWS profile"), "lab");
    expect(commands()[0]).toBe("varve storage check 's3://lab data' --s3-profile lab --s3-region auto");
    await userEvent.clear(text("AWS profile"));
    await userEvent.type(text("Cloud account"), "lab-aws");
    expect(commands()[0]).toBe("varve storage check 's3://lab data' --s3-region auto --cloud-account lab-aws");
    await userEvent.click(screen.getByLabelText("Read without credentials (public bucket)"));
    expect(screen.queryByRole("textbox", { name: "Cloud account" })).toBeNull();
    expect(screen.getByRole("button", { name: "Add" })).toBeTruthy();
  });
});

describe("adding a Bucket at a named store", () => {
  it.each([
    { label: "Cloudflare R2", flags: "--endpoint-url https://ACCOUNT_ID.r2.cloudflarestorage.com --s3-region auto" },
    { label: "Backblaze B2", flags: "--endpoint-url https://s3.REGION.backblazeb2.com --s3-region REGION" },
    { label: "Tigris", flags: "--endpoint-url https://t3.storage.dev --no-s3-path-style --s3-region auto" },
    { label: "MinIO", flags: "--endpoint-url https://HOST:9000 --s3-region us-east-1" },
  ])("starts from the options of $label and gives the commands", async ({ label, flags }) => {
    renderAdd();
    await userEvent.click(await screen.findByRole("radio", { name: label }));
    await userEvent.type(text("Bucket"), "logs");
    expect(commands()).toEqual([`varve storage check s3://logs ${flags}`, `varve storage add s3://logs ${flags}`]);
  });

  it("never takes a Bucket whose endpoint was cleared for one of Amazon S3", async () => {
    const { posts } = renderAdd();
    await userEvent.click(await screen.findByRole("radio", { name: "MinIO" }));
    await userEvent.type(text("Bucket"), "logs");
    await userEvent.clear(text("Endpoint URL"));
    const flags = "s3://logs --endpoint-url ENDPOINT_URL --s3-region us-east-1";
    expect(commands()).toEqual([`varve storage check ${flags}`, `varve storage add ${flags}`]);
    expect(screen.queryByRole("button", { name: "Add" })).toBeNull();
    expect(screen.queryByRole("textbox", { name: "Cloud account" })).toBeNull();
    expect(posts).toEqual([]);
  });

  it("keeps the store for a pasted address of its protocol, and leaves nothing of it to another", async () => {
    renderAdd();
    const isPublic = () => (screen.getByLabelText("Read without credentials (public bucket)") as HTMLInputElement).checked;
    await userEvent.click(await screen.findByRole("radio", { name: "Tigris" }));
    await userEvent.click(screen.getByLabelText("Read without credentials (public bucket)"));
    await userEvent.click(text("Bucket"));
    await userEvent.paste("s3://photos");
    expect((screen.getByRole("radio", { name: "Tigris" }) as HTMLInputElement).checked).toBe(true);
    expect(isPublic()).toBe(true);

    await userEvent.click(screen.getByRole("radio", { name: "Amazon S3 or compatible" }));
    expect(screen.getByRole("button", { name: "Add" })).toBeTruthy();
    expect((text("Region") as HTMLInputElement).value).toBe("");
    expect(isPublic()).toBe(false);

    await userEvent.click(screen.getByRole("radio", { name: "Tigris" }));
    await userEvent.click(screen.getByLabelText("Read without credentials (public bucket)"));
    await userEvent.clear(text("Bucket"));
    await userEvent.paste("gs://photos");
    expect((screen.getByRole("radio", { name: "Google Cloud Storage" }) as HTMLInputElement).checked).toBe(true);
    expect(isPublic()).toBe(false);
    expect(screen.getByRole("button", { name: "Add" })).toBeTruthy();
  });

  it("offers no protocol of a Filesystem, which is added from the command line", async () => {
    expect(protocols.map(({ name }) => name)).toContain("hdfs");
    renderAdd();
    expect(await screen.findByRole("radio", { name: "Vercel Blob" })).toBeTruthy();
    expect(screen.queryByRole("radio", { name: "HDFS" })).toBeNull();
  });

  it("offers the protocols of a server that names no other stores", async () => {
    renderAdd({}, "server", protocols.map(({ presets: _, ...older }) => older));
    expect(await screen.findByRole("radio", { name: "Amazon S3 or compatible" })).toBeTruthy();
    expect(screen.queryByRole("radio", { name: "MinIO" })).toBeNull();
  });

  it("fills canonical protocol, defaults, guidance, and CLI commands from pasted alias URIs without sending POSTs", async () => {
    const { posts } = renderAdd();
    await userEvent.click(await screen.findByRole("textbox", { name: "Bucket" }));

    await userEvent.paste("t3://logs");
    expect((screen.getByRole("radio", { name: "Tigris" }) as HTMLInputElement).checked).toBe(true);
    expect((text("Bucket") as HTMLInputElement).value).toBe("logs");
    expect((text("Endpoint URL") as HTMLInputElement).value).toBe("https://t3.storage.dev");
    expect((text("Region") as HTMLInputElement).value).toBe("auto");
    expect(screen.queryByRole("button", { name: "Add" })).toBeNull();
    expect(commands()).toEqual([
      "varve storage check s3://logs --endpoint-url https://t3.storage.dev --no-s3-path-style --s3-region auto",
      "varve storage add s3://logs --endpoint-url https://t3.storage.dev --no-s3-path-style --s3-region auto",
    ]);

    await userEvent.clear(text("Bucket"));
    await userEvent.paste("TIGRIS://photos/");
    expect((text("Bucket") as HTMLInputElement).value).toBe("photos");
    expect((text("Endpoint URL") as HTMLInputElement).value).toBe("https://t3.storage.dev");

    await userEvent.clear(text("Bucket"));
    await userEvent.paste("b2://archive");
    expect((text("Bucket") as HTMLInputElement).value).toBe("archive");
    expect((screen.getByRole("radio", { name: "Backblaze B2" }) as HTMLInputElement).checked).toBe(true);
    expect(screen.getByText(/b2:\/\/ still needs an endpoint or region here/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Add" })).toBeNull();
    expect(commands()).toEqual([
      "varve storage check b2://archive",
      "varve storage add b2://archive",
    ]);

    await userEvent.clear(text("Bucket"));
    await userEvent.paste("r2://media");
    expect((text("Bucket") as HTMLInputElement).value).toBe("media");
    expect((text("Region") as HTMLInputElement).value).toBe("auto");
    expect((screen.getByRole("radio", { name: "Cloudflare R2" }) as HTMLInputElement).checked).toBe(true);
    expect(screen.getByText(/r2:\/\/ still needs an endpoint here/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Add" })).toBeNull();
    expect(commands()).toEqual([
      "varve storage check r2://media --s3-region auto",
      "varve storage add r2://media --s3-region auto",
    ]);

    expect(posts).toEqual([]);
  });

  it.each([
    { field: "uri", message: `"uri" names a path inside a Bucket; give the Bucket's own address`, shown: "The address names a path inside a Bucket; give the Bucket's own address" },
    { field: "slug", message: `"slug" "Bad Slug!" is invalid`, shown: `Slug "Bad Slug!" is invalid` },
    { field: "options.region", message: `"options.region" is not valid`, shown: "Region is not valid" },
    { field: "reader", message: `"reader" is client or server`, shown: `"reader" is client or server` },
  ])("names the form's own field in a refusal of $field", async ({ field, message, shown }) => {
    renderAdd({ "/storage": [{ status: 400, body: { error: { code: "INVALID_REQUEST", message, details: { field }, request_id: null } } }] });
    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await userEvent.type(text("Region"), "eu-west-1");
    await press("Add");
    expect((await screen.findByTitle("INVALID_REQUEST")).textContent).toBe(shown);
  });

  it("clears alias options when a canonical URI of the same protocol is pasted", async () => {
    const { posts } = renderAdd({ "/storage": [added] });
    await userEvent.click(await screen.findByRole("textbox", { name: "Bucket" }));

    await userEvent.paste("t3://logs");
    expect((text("Endpoint URL") as HTMLInputElement).value).toBe("https://t3.storage.dev");
    expect((text("Region") as HTMLInputElement).value).toBe("auto");
    expect(screen.queryByRole("button", { name: "Add" })).toBeNull();

    await userEvent.clear(text("Bucket"));
    await userEvent.paste("s3://other");
    expect((text("Bucket") as HTMLInputElement).value).toBe("other");
    expect((text("Region") as HTMLInputElement).value).toBe("");
    expect((screen.getByRole("radio", { name: "Amazon S3 or compatible" }) as HTMLInputElement).checked).toBe(true);
    expect(screen.getByRole("button", { name: "Add" })).toBeTruthy();

    await userEvent.type(text("Region"), "us-east-1");
    await press("Add");
    await waitFor(() => expect(posts).toEqual([{ path: "/storage", body: { uri: "s3://other", options: { region: "us-east-1" } } }]));
  });

  it("keeps reader-resolved alias schemes when an explicit endpoint is entered", async () => {
    const { posts } = renderAdd();
    await userEvent.click(await screen.findByRole("textbox", { name: "Bucket" }));

    await userEvent.paste("b2://archive");
    await userEvent.type(text("Endpoint URL"), "https://s3.us-east-005.backblazeb2.com");
    expect(commands()).toEqual([
      "varve storage check b2://archive --endpoint-url https://s3.us-east-005.backblazeb2.com",
      "varve storage add b2://archive --endpoint-url https://s3.us-east-005.backblazeb2.com",
    ]);

    await userEvent.clear(text("Bucket"));
    await userEvent.paste("r2://media");
    await userEvent.type(text("Endpoint URL"), "https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com");
    expect(commands()).toEqual([
      "varve storage check r2://media --endpoint-url https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com --s3-region auto",
      "varve storage add r2://media --endpoint-url https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com --s3-region auto",
    ]);

    expect(posts).toEqual([]);
  });

  it("preserves an unresolved server-advertised alias in generated commands instead of emitting bare s3://", async () => {
    const customProtocols = protocols.map((item) => item.name === "s3" ? {
      ...item,
      aliases: [...item.aliases, {
        scheme: "customs3",
        label: "Custom Store",
        defaults: { region: "eu-central-1" },
        resolution: "reader_env" as const,
        supports_anonymous: false,
        help: "A custom S3-compatible store from GET /protocols",
      }],
    } : item);
    const { posts } = renderAdd({}, "server", customProtocols);
    await userEvent.click(await screen.findByRole("textbox", { name: "Bucket" }));
    await userEvent.paste("customs3://datasets");
    expect((text("Bucket") as HTMLInputElement).value).toBe("datasets");
    expect((text("Region") as HTMLInputElement).value).toBe("eu-central-1");
    expect((screen.getByRole("radio", { name: "Amazon S3 or compatible" }) as HTMLInputElement).checked).toBe(true);
    expect(screen.getByText(/customs3:\/\/ still needs an endpoint here/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Add" })).toBeNull();
    expect(commands()).toEqual([
      "varve storage check customs3://datasets --s3-region eu-central-1",
      "varve storage add customs3://datasets --s3-region eu-central-1",
    ]);
    expect(posts).toEqual([]);
  });
});

describe("checking access", () => {
  const redirect = { body: { reachable: false, reason: "region_redirect", suggested_options: { region: "us-west-2" } } };
  const readable = (region?: string) => ({ body: { reachable: true, reason: null, suggested_options: region ? { region } : {} } });

  it("offers the region it read the Bucket in, and forgets the answer once a field changes", async () => {
    const { posts } = renderAdd({ "/storage/check": [readable("us-east-1")] });
    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await press("Check access");
    expect((await screen.findByRole("status")).textContent).toBe("The bucket can be read. Use region us-east-1");
    expect(posts).toEqual([{ path: "/storage/check", body: { uri: "s3://logs" } }]);

    await userEvent.type(text("Bucket"), "2");
    expect(screen.queryByRole("status")).toBeNull();
  });

  it("offers another region, and checks again with it", async () => {
    const { posts } = renderAdd({ "/storage/check": [redirect, readable()] });
    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await userEvent.type(text("Region"), "us-east-1");
    await press("Check access");
    expect((await screen.findByRole("status")).textContent).toBe("The bucket is in another region. Use region us-west-2");
    expect((text("Region") as HTMLInputElement).value).toBe("us-east-1");

    await press("Use region us-west-2");
    await waitFor(() => expect(screen.getByRole("status").textContent).toBe("The bucket can be read."));
    expect(posts.at(-1)).toEqual({ path: "/storage/check", body: { uri: "s3://logs", options: { region: "us-west-2" } } });
  });

  it("gives the command for a recorded Bucket that only clients read", async () => {
    renderAdd({ "/storage/check": [{ status: 400, body: { error: { code: "INVALID_REQUEST", message: "", details: { field: "uri", reason: "client_reader" }, request_id: null } } }] });
    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await userEvent.click(screen.getByLabelText(/List it now/));
    await press("Check access");
    await waitFor(() => expect(commands()).toEqual(["varve storage check s3://logs"]));
    // The server would refuse to list it too, whatever region is typed.
    await userEvent.type(text("Region"), "us-east-1");
    expect(screen.queryByLabelText(/List it now/)).toBeNull();
  });

  it("does not call a read with credentials an anonymous one, for a store that has no anonymous read", async () => {
    renderAdd({ "/storage/check": [{ body: { reachable: false, reason: "access_denied", suggested_options: {} } }] });
    await userEvent.click(await screen.findByLabelText("Read without credentials (public bucket)"));
    await userEvent.type(text("Bucket"), "vercel://store_a1B2");
    await press("Check access");
    expect((await screen.findByRole("status")).textContent).toBe("The provider refused access or no credentials were found on the server.");
  });

  it("drops a field's error once it has a value, and keeps the focus while a typed scheme changes the store", async () => {
    renderAdd();
    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await press("Add");
    expect(screen.getByRole("alert").textContent).toBe("Region is required.");
    await userEvent.type(text("Region"), "us-east-1");
    expect(screen.queryByRole("alert")).toBeNull();

    await userEvent.clear(text("Region"));
    await press("Add");
    await userEvent.clear(text("Bucket"));
    await userEvent.type(text("Bucket"), "s3://logs");
    expect(screen.getByRole("alert").textContent).toBe("Region is required.");
    await userEvent.clear(text("Bucket"));
    await userEvent.type(text("Bucket"), "gs://photos");
    expect((screen.getByRole("radio", { name: "Google Cloud Storage" }) as HTMLInputElement).checked).toBe(true);
    expect((text("Bucket") as HTMLInputElement).value).toBe("photos");
  });

  it("leaves the check to the command line where clients read the Buckets", async () => {
    setClientsRead(true);
    renderAdd({}, "client");
    await userEvent.type(await screen.findByRole("textbox", { name: "Bucket" }), "logs");
    await waitFor(() => expect(commands()).toEqual(["varve storage check s3://logs"]));
    expect(screen.queryByRole("button", { name: "Check access" })).toBeNull();
    expect(within(screen.getByRole("group", { name: "Its contents" })).queryByLabelText(/List it now/)).toBeNull();
  });
});

describe("the typed Bucket", () => {
  const [s3, , azure, vercel] = protocols;
  const draft = (overrides: Partial<BucketDraft>): BucketDraft => ({ protocol: "", preset: "", address: {}, options: {}, cloudAccount: "", anonymous: false, ...overrides });

  it("takes a whole address apart, and leaves other text alone", () => {
    expect(typedAddress("S3://logs", protocols)).toEqual({ protocol: "s3", address: { bucket: "logs" } });
    expect(typedAddress("s3://logs/2026", protocols)).toEqual({ protocol: "s3", address: { bucket: "logs/2026" } });
    expect(typedAddress("az://mediastore", protocols)).toEqual({ protocol: "azure_blob", address: { account: "mediastore", container: "" } });
    for (const other of ["logs", "s3:/logs", "ftp://logs"]) expect(typedAddress(other, protocols)).toBeUndefined();
  });

  it("names each field that is missing or malformed", () => {
    expect(bucketErrors(s3, draft({}))).toEqual({ address: { bucket: "Bucket is required." }, options: { region: "Region is required." } });
    expect(bucketErrors(vercel, draft({ address: { store: "a1B2" } }))).toEqual({ address: { store: "Store ID is not valid." }, options: {} });
    // A field the page does not show cannot hold the form back.
    const hidden = draft({ address: { store: "store_a1B2" }, options: { token_env: "wrong" }, anonymous: true });
    expect(bucketErrors({ ...vercel, anonymous: true }, hidden)).toBeUndefined();
    expect(bucketErrors(azure, draft({ address: { account: "mediastore", container: "images" } }))).toBeUndefined();
  });

  it("writes one command from every value typed, with a word in capitals for each missing", () => {
    const bucket = draft({ address: { bucket: "logs" }, options: { region: "eu-west-1", profile: "lab", path_style: false, fips: true }, cloudAccount: "lab-aws" });
    expect(addCommands(s3, { bucket, slug: "old logs", inventoryLocation: "" }, "existing", "posix").full).toBe(
      "varve storage add s3://logs --s3-fips --no-s3-path-style --s3-profile lab --s3-region eu-west-1 --cloud-account lab-aws --slug 'old logs' && varve inventory import 'old logs' LOCATION",
    );
    const open = { ...bucket, options: { ...bucket.options, endpoint_url: "https://minio.example" }, anonymous: true };
    expect(addCommands(s3, { bucket: open, slug: "", inventoryLocation: "" }, "none", "posix").full).toBe("varve storage add s3://logs --endpoint-url https://minio.example --s3-fips --no-s3-path-style --s3-region eu-west-1 --anonymous");
    expect(addCommands(azure, { bucket: draft({ cloudAccount: "lab-azure" }), slug: "", inventoryLocation: "" }, "none", "posix").full).toBe("varve storage add az://ACCOUNT/CONTAINER --cloud-account lab-azure");
  });
});
