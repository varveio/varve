import type { Protocol, ProtocolAlias, ProtocolOption } from "../api/v1/protocols";
import type { BucketOptions, NewBucket } from "../api/v1/storage";
import { optionFlags } from "../api/optionFlags.gen";
import type { Word } from "../lib/command";

/** BucketDraft is a Bucket as typed into the form. Values are sent exactly, never trimmed. */
export type BucketDraft = {
  /** The name of its protocol. */
  protocol: string;
  /** The label of the named store it is at, empty for the protocol's own. */
  preset: string;
  /** The alias scheme pasted into the form, when any, cleared on manual protocol or preset changes. */
  alias?: string;
  /** The parts of its address by name. */
  address: Record<string, string>;
  /** Its options by name. An absent or empty one has its default. */
  options: BucketOptions;
  /** The cloud account it belongs to, which only the command line sets. */
  cloudAccount: string;
  anonymous: boolean;
};

/** BucketErrors are the messages of the fields that need another value, by address part and by option. */
export type BucketErrors = { address: Record<string, string>; options: Record<string, string> };

/** TypedAddress is a whole pasted address split into its canonical protocol, address parts and any matched alias. */
export type TypedAddress = Pick<BucketDraft, "protocol" | "address"> & { alias?: ProtocolAlias };

/**
 * typedAddress splits a whole address, such as `s3://logs` or an alias declared in
 * `protocol.aliases`, into its canonical protocol, parts and matched alias. Any other text is
 * undefined. Text after the last part stays in it, for the server to refuse.
 */
export function typedAddress(text: string, protocols: Protocol[]): TypedAddress | undefined {
  const [scheme, rest] = text.split(/:\/\/(.*)/s);
  if (rest === undefined) return undefined;
  const lower = scheme.toLowerCase();
  let protocol = protocols.find((item) => item.scheme === lower);
  let alias: ProtocolAlias | undefined;
  if (!protocol) {
    for (const item of protocols) {
      const matched = item.aliases?.find((entry) => entry.scheme === lower);
      if (matched) {
        protocol = item;
        alias = matched;
        break;
      }
    }
  }
  if (!protocol) return undefined;

  const words = rest.replace(/\/$/, "").split("/");
  const last = protocol.address.length - 1;
  const address = protocol.address.map(({ name }, index) => [name, index === last ? words.slice(last).join("/") : words[index] ?? ""]);
  return alias
    ? { protocol: protocol.name, address: Object.fromEntries(address), alias }
    : { protocol: protocol.name, address: Object.fromEntries(address) };
}

/**
 * pastedAddressDraft turns a matched pasted address into the BucketDraft update to apply:
 * canonical schemes keep the current store when the protocol is unchanged and no alias was active,
 * while leaving an alias or switching protocols clears prior options. Alias schemes select the
 * canonical protocol, pre-fill static alias defaults, and record the alias so endpoint
 * restrictions, guidance, and command generation stay active.
 */
export function pastedAddressDraft(whole: TypedAddress, current: Protocol, draft: BucketDraft, protocols: Protocol[]): Partial<BucketDraft> {
  if (!whole.alias) {
    return whole.protocol === current.name && !draft.alias
      ? { protocol: whole.protocol, address: whole.address, alias: undefined }
      : { protocol: whole.protocol, address: whole.address, preset: "", options: {}, cloudAccount: "", anonymous: false, alias: undefined };
  }
  const target = protocols.find((item) => item.name === whole.protocol) ?? current;
  return {
    protocol: target.name,
    address: whole.address,
    preset: "",
    options: { ...whole.alias.defaults },
    cloudAccount: "",
    anonymous: false,
    alias: whole.alias.scheme,
  };
}

/** aliasOf is the alias scheme the draft came from, if any. */
export const aliasOf = (protocol: Protocol, draft: BucketDraft) =>
  draft.alias ? protocol.aliases?.find(({ scheme }) => scheme === draft.alias) : undefined;

/** aliasGuidance explains what an alias still needs when it cannot complete from static defaults alone. */
export function aliasGuidance(alias: ProtocolAlias): string | undefined {
  if (alias.resolution === "static") return undefined;
  if (alias.resolution === "reader_lookup") {
    return `${alias.scheme}:// still needs an endpoint or region here (${alias.help}). Enter one below, or run varve storage add with ${alias.scheme}:// in a terminal to look it up on your machine.`;
  }
  return `${alias.scheme}:// still needs an endpoint here (${alias.help}). Enter one below, or run varve storage add with ${alias.scheme}:// in a terminal to read it from your environment.`;
}

/** bucketErrors names the required fields left empty and the values their protocol's patterns refuse. */
export function bucketErrors(protocol: Protocol, draft: BucketDraft): BucketErrors | undefined {
  const errors: BucketErrors = { address: {}, options: {} };
  for (const part of protocol.address) {
    const error = fieldError(part, draft.address[part.name], true);
    if (error) errors.address[part.name] = error;
  }
  for (const option of offeredOptions(protocol, draft)) {
    const error = fieldError(option, draft.options[option.name], option.required);
    if (error) errors.options[option.name] = error;
  }
  return Object.keys(errors.address).length || Object.keys(errors.options).length ? errors : undefined;
}

function fieldError(field: { label: string; pattern?: string }, value: string | boolean | undefined, required: boolean) {
  if (value === undefined || value === "") return required ? `${field.label} is required.` : undefined;
  if (typeof value === "string" && field.pattern && !new RegExp(field.pattern).test(value)) return `${field.label} is not valid.`;
}

/** hasAddress says that every part of the address has a value, so that the Bucket can be checked. */
export function hasAddress(protocol: Protocol, draft: BucketDraft) {
  return protocol.address.every(({ name }) => draft.address[name]);
}

/** bucketRequest is the draft as the API takes it, its options in the protocol's order. */
export function bucketRequest(protocol: Protocol, draft: BucketDraft): NewBucket {
  const options = Object.fromEntries(given(protocol, draft).map(({ name }) => [name, draft.options[name]]));
  return {
    uri: `${protocol.scheme}://${protocol.address.map(({ name }) => draft.address[name]).join("/")}`,
    ...(Object.keys(options).length ? { options } : {}),
    ...(isAnonymous(protocol, draft) ? { anonymous: true } : {}),
  };
}

/**
 * onlyCommandLine says that the browser may not send the option: it names an endpoint or a
 * credential, or something this page does not know.
 */
export const onlyCommandLine = (option: ProtocolOption) => option.class !== "plain";

/** offeredOptions are the options the draft can have: a Bucket read without credentials names none. */
export function offeredOptions(protocol: Protocol, draft: BucketDraft) {
  return isAnonymous(protocol, draft) ? protocol.options.filter((option) => option.class === "plain" || option.class === "endpoint") : protocol.options;
}

/** offersCloudAccount says that the draft can belong to a cloud account: one read without credentials, or at its own endpoint, cannot. */
export function offersCloudAccount(protocol: Protocol, draft: BucketDraft) {
  return protocol.cloud_account_provider !== null && !isAnonymous(protocol, draft) && !storeEndpoint(protocol, draft) && !aliasOf(protocol, draft) && !given(protocol, draft).some((option) => option.class === "endpoint");
}

/** presetOf is the named store the draft is at, if it is at one. */
export const presetOf = (protocol: Protocol, draft: BucketDraft) => protocol.presets.find(({ label }) => label === draft.preset);

/** storeEndpoint is the option that tells the draft's named store from the protocol's own, which its Bucket is never without. */
const storeEndpoint = (protocol: Protocol, draft: BucketDraft) =>
  protocol.options.find((option) => option.class === "endpoint" && option.name in (presetOf(protocol, draft)?.options ?? {}));

/** needsCommandLine says that the draft sets, or its named store or alias needs, something the browser may not send. */
export function needsCommandLine(protocol: Protocol, draft: BucketDraft) {
  return storeEndpoint(protocol, draft) !== undefined || aliasOf(protocol, draft) !== undefined || given(protocol, draft).some(onlyCommandLine) || Boolean(draft.cloudAccount && offersCloudAccount(protocol, draft));
}

const isAnonymous = (protocol: Protocol, draft: BucketDraft) => protocol.anonymous && draft.anonymous;

const given = (protocol: Protocol, draft: BucketDraft) => offeredOptions(protocol, draft).filter(({ name }) => (draft.options[name] ?? "") !== "");

/** placeholder stands for a value not typed yet, as commands write one: `REGION`. */
const placeholder = (name: string) => name.toUpperCase();

/** addressPlaceholder is an address of the protocol with a word in capitals for each part: `s3://BUCKET`. */
export const addressPlaceholder = (protocol: Protocol, scheme = protocol.scheme) =>
  `${scheme}://${protocol.address.map(({ name }) => placeholder(name)).join("/")}`;

/**
 * optionFlag is the flag of `varve storage add` for an option, without the dashes. One this
 * build does not know, as a later server may name, has the flag its name gives by the general rule.
 */
const optionFlag = (protocol: Protocol, option: string) =>
  optionFlags[protocol.scheme]?.[option] ?? `${protocol.name}-${option}`.replaceAll("_", "-");

/**
 * bucketWords are the address and the flags that `varve storage add` and `varve storage check`
 * take for the draft, as words for varveCommand. The address, a named store's endpoint, and with `complete` each required
 * option, has a word in capitals for a value not typed yet; a check can do without a required
 * option and suggest it. Non-static aliases and any alias without an endpoint keep their alias
 * scheme in the command so provider-specific validation and region derivation remain intact.
 */
export function bucketWords(protocol: Protocol, draft: BucketDraft, complete: boolean): Word[] {
  const alias = aliasOf(protocol, draft);
  const hasEndpoint = protocol.options.some((option) => option.class === "endpoint" && Boolean(draft.options[option.name]));
  const preserveAlias = alias !== undefined && (alias.resolution !== "static" || !hasEndpoint);
  const scheme = preserveAlias ? alias.scheme : protocol.scheme;
  const address = protocol.address.map(({ name }) => draft.address[name] || placeholder(name)).join("/");
  const words: Word[] = [{ value: `${scheme}://${address}`, missing: addressPlaceholder(protocol, scheme) }];
  const endpoint = storeEndpoint(protocol, draft);
  for (const option of offeredOptions(protocol, draft)) {
    const value = draft.options[option.name] ?? "";
    if (typeof value === "boolean") words.push(`--${value ? "" : "no-"}${optionFlag(protocol, option.name)}`);
    else if (value || (!preserveAlias && complete && option.required) || option === endpoint) words.push(`--${optionFlag(protocol, option.name)}`, { value, missing: placeholder(option.name) });
  }
  if (draft.cloudAccount && offersCloudAccount(protocol, draft)) words.push("--cloud-account", { value: draft.cloudAccount, missing: "CLOUD_ACCOUNT" });
  if (isAnonymous(protocol, draft)) words.push("--anonymous");
  return words;
}
