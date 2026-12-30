import type { UseMutationResult } from "@tanstack/react-query";
import { useId } from "react";
import type { Protocol, ProtocolOption } from "../api/v1/protocols";
import { APIFailure } from "../api/v1/request";
import { type BucketOptions, type NewBucket, type StorageCheck } from "../api/v1/storage";
import { vocabulary } from "../api/vocabulary.gen";
import { AppError, isUnreachable } from "../app/App";
import { CommandLineOnly } from "../components/CommandLineOnly";
import { varveCommand } from "../lib/command";
import { Button } from "../components/ui/button";
import { LabeledInput } from "../components/ui/field";
import { Notice } from "../components/ui/region";
import { addressPlaceholder, aliasGuidance, aliasOf, type BucketDraft, type BucketErrors, bucketRequest, bucketWords, hasAddress, needsCommandLine, offeredOptions, offersCloudAccount, onlyCommandLine, pastedAddressDraft, presetOf, typedAddress } from "./bucketDraft";
import { Choice } from "./Choice";
import { inFormWords } from "./formWords";

type Props = { draft: BucketDraft; errors?: BucketErrors; onChange(change: Partial<BucketDraft>): void; protocol: Protocol; protocols: Protocol[] };

/**
 * BucketFields asks which Bucket and how to read it, for any protocol the server reads: a field
 * for each part of the address and for each option. A whole address typed into a part fills them
 * all. What the browser may not send stands apart, and the form then gives a command instead.
 */
export function BucketFields({ draft, errors, onChange, protocol, protocols }: Props) {
  const options = offeredOptions(protocol, draft);
  const cloudAccount = offersCloudAccount(protocol, draft);
  const preset = presetOf(protocol, draft);
  const alias = aliasOf(protocol, draft);
  // An alias such as t3:// names a store the choices may hold; it is shown there, whichever way it was chosen.
  const store = preset?.label ?? protocol.presets.find(({ label }) => label === alias?.label)?.label ?? "";
  const guidance = alias ? aliasGuidance(alias) : undefined;
  const shown = options.filter((option) =>
    option.required ||
    (preset && option.name in preset.options) ||
    (alias && (option.name in alias.defaults || (alias.resolution !== "static" && option.class === "endpoint"))));
  const optional = options.filter((option) => !shown.includes(option) && !onlyCommandLine(option));
  const commandLine = options.filter((option) => !shown.includes(option) && onlyCommandLine(option));
  const field = (option: ProtocolOption) => <OptionField
    error={errors?.options[option.name]}
    key={option.name}
    onChange={(value) => onChange({ options: { ...draft.options, [option.name]: value } })}
    option={option}
    value={draft.options[option.name]}
  />;

  const endpoint = commandLine.some((option) => option.class === "endpoint");

  return <>
    <div className="segmented">
      {protocols.flatMap((item) => [{ label: item.label, preset: "", options: {} }, ...item.presets.map(({ label, options }) => ({ label, preset: label, options }))].map((choice) => <Choice
        checked={item === protocol && choice.preset === store}
        key={`${item.name} ${choice.preset}`}
        label={choice.label}
        name="protocol"
        onChoose={() => onChange({ protocol: item.name, preset: choice.preset, alias: undefined, options: choice.options, cloudAccount: "", anonymous: false })}
      />))}
    </div>
    {/* Keyed by place, so that the field keeps its focus when a typed scheme changes the store. */}
    {protocol.address.map((part, index) => <div className="flex flex-col gap-1" key={index}>
      <LabeledInput
        autoComplete="off"
        className="font-mono"
        error={errors?.address[part.name]}
        label={part.label}
        onChange={(event) => {
          const { value } = event.target;
          const whole = typedAddress(value, protocols);
          if (!whole) return onChange({ address: { ...draft.address, [part.name]: value } });
          onChange(pastedAddressDraft(whole, protocol, draft, protocols));
        }}
        spellCheck={false}
        value={draft.address[part.name] ?? ""}
      />
      {index === protocol.address.length - 1 && <p className="meta">You can also paste the whole address, such as <code>{addressPlaceholder(protocol)}</code>.</p>}
    </div>)}
    {preset && <p className="meta">{Object.values(preset.options).some((value) => /[A-Z]{2}/.test(String(value))) && "Replace each uppercase placeholder. "}A browser session cannot set an endpoint, so this page gives you the command to run.</p>}
    {guidance && <p className="meta">{guidance}</p>}
    {shown.map(field)}
    <div className="flex flex-col gap-1">
      {protocol.anonymous && <label className="add-storage-check window-choice">
        <input checked={draft.anonymous} onChange={(event) => onChange({ anonymous: event.target.checked })} type="checkbox" />
        <span>Read without credentials (public bucket)</span>
      </label>}
      {!(protocol.anonymous && draft.anonymous) && <p className="meta">Credentials come from the machine that reads it. {protocol.credentials}.</p>}
    </div>
    {optional.length > 0 && <details className="text-sm" key={`${protocol.name}-${draft.preset}-options`}>
      <summary>More options</summary>
      <div className="add-storage-options">{optional.map(field)}</div>
    </details>}
    {(commandLine.length > 0 || cloudAccount) && <details className="text-sm" key={`${protocol.name}-${draft.preset}-command-line`}>
      <summary>{endpoint ? "Another endpoint or named credentials" : commandLine.length > 0 ? "Named credentials" : "Cloud account"}</summary>
      <div className="add-storage-options">
        <p className="meta">{endpoint ? "A browser session cannot point Varve at another host or choose its credentials." : cloudAccount ? "A browser session cannot choose the cloud account or credentials Varve uses." : "A browser session cannot choose the credentials Varve uses."}{preset ? "" : " Enter a value to get the command."}</p>
        {commandLine.map(field)}
        {cloudAccount && <div className="flex flex-col gap-1">
          <LabeledInput aria-describedby="add-storage-account-hint" autoComplete="off" label="Cloud account" onChange={(event) => onChange({ cloudAccount: event.target.value })} spellCheck={false} value={draft.cloudAccount} />
          <p className="meta" id="add-storage-account-hint">The slug or ID of a cloud account in this record.</p>
        </div>}
      </div>
    </details>}
  </>;
}

/** OptionField is the control of one option: a list of its values, or text. Empty, the option has its default. */
function OptionField({ error, onChange, option, value }: { error?: string; onChange(value: string | boolean): void; option: ProtocolOption; value: string | boolean | undefined }) {
  const id = useId();
  const help = <p className="meta" id={`${id}-help`}>{option.help}.</p>;
  if (option.type !== "string") {
    const choices: [string, string | boolean][] = option.type === "bool" ? [["On", true], ["Off", false]] : (option.values ?? []).map((item) => [item, item]);
    return <div className="flex flex-col gap-1">
      <label className="text-[13px] font-medium" htmlFor={id}>{option.label}</label>
      <select
        aria-describedby={`${id}-help`}
        className="h-8 w-full min-w-0 rounded-md border border-input bg-card text-foreground px-2.5 text-sm"
        data-slot="select-trigger"
        id={id}
        onChange={(event) => onChange(choices.find(([label]) => label === event.target.value)?.[1] ?? "")}
        value={choices.find(([, choice]) => choice === value)?.[0] ?? ""}
      >
        <option value="">Default</option>
        {choices.map(([label]) => <option key={label} value={label}>{label}</option>)}
      </select>
      {help}
    </div>;
  }
  return <div className="flex flex-col gap-1">
    <LabeledInput aria-describedby={`${id}-help`} autoComplete="off" error={error} label={option.label} onChange={(event) => onChange(event.target.value)} spellCheck={false} value={String(value ?? "")} />
    {help}
  </div>;
}

/** AccessCheck is the last check of a typed Bucket, with the request it was about. */
export type AccessCheck = UseMutationResult<StorageCheck, Error, NewBucket>;

/** leftToClients says that the server refused to read the Bucket at uri, since its clients read it, whatever its options. */
export const leftToClients = (check: AccessCheck, uri: string) =>
  check.variables?.uri === uri && check.error instanceof APIFailure && check.error.body.details.reason === "client_reader";

/**
 * BucketCheck tries to read the typed Bucket before it is added, and offers the options the
 * provider suggests, such as its region. A Bucket the server does not read itself gets the
 * command that checks it.
 */
export function BucketCheck({ check, draft, onOptions, protocol, serverReads }: { check: AccessCheck; draft: BucketDraft; onOptions(options: BucketOptions): void; protocol: Protocol; serverReads: boolean }) {
  const request = bucketRequest(protocol, draft);
  if (!serverReads || needsCommandLine(protocol, draft)) {
    return <CommandLineOnly command={varveCommand(["storage", "check", ...bucketWords(protocol, draft, false)])}>
      {serverReads ? "Check first that Varve can read it:" : "The server leaves this Bucket to its clients. Check from a terminal that it can be read:"}
    </CommandLineOnly>;
  }

  // An answer is about the Bucket it was asked for, so it says nothing once a field changes.
  const current = JSON.stringify(check.variables) === JSON.stringify(request);
  const answer = current ? check.data : undefined;
  const suggested = Object.entries(answer?.suggested_options ?? {});
  const useSuggested = () => {
    const options = { ...draft.options, ...answer?.suggested_options };
    onOptions(options);
    check.mutate(bucketRequest(protocol, { ...draft, options }));
  };
  return <div className="flex flex-col items-start gap-2">
    <Button disabled={check.isPending || !hasAddress(protocol, draft)} onClick={() => check.mutate(request)} type="button" variant="outline">{check.isPending ? "Checking…" : "Check access"}</Button>
    <p className="meta">Reads the start of the bucket and saves nothing.</p>
    {answer && <Notice kind={answer.reachable ? "success" : "warning"}>
      {answer.reachable ? "The bucket can be read." : reasonWords(answer.reason, request.anonymous === true)}
      {suggested.length > 0 && <>{" "}<Button className="header-link" onClick={useSuggested} type="button" variant="link">Use {suggested.map(([name, value]) => `${optionLabel(protocol, name)} ${value}`).join(" and ")}</Button></>}
    </Notice>}
    {current && check.error && !isUnreachable(check.error) && <AppError error={inFormWords(check.error, protocol)} retry={false} />}
  </div>;
}

const optionLabel = (protocol: Protocol, name: string) => protocol.options.find((option) => option.name === name)?.label.toLowerCase() ?? name;

/** reasonWords says why a Bucket could not be read, and gives a reason this page does not know as the server did. */
function reasonWords(reason: string | null, anonymous: boolean) {
  switch (reason) {
    case "access_denied": return anonymous ? "The bucket does not allow reading without credentials." : vocabulary["listing-failed-access-denied"].sentence;
    case "not_found": return "The provider has no such bucket.";
    case "host_not_found": return "The bucket’s host was not found, so its address or an option is likely wrong.";
    case "network": return "The provider did not answer.";
    case "region_redirect": return vocabulary["listing-failed-region-redirect"].sentence;
    case "not_listable": return "Varve does not list a bucket of this kind.";
    default: return `The bucket could not be read${reason ? `: ${reason}` : ""}.`;
  }
}
