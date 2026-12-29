import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useId, useState } from "react";
import { createInventory, type CreateInventoryRequest, type Inventory, inventoryKeys } from "../api/v1/inventories";
import { type ReportFormat, type ReportFormatOption, reportFormatsQuery } from "../api/v1/reportFormats";
import { APIFailure } from "../api/v1/request";
import type { Storage } from "../api/v1/storage";
import { AppError } from "../app/App";
import { CommandLineOnly } from "../components/CommandLineOnly";
import { Button } from "../components/ui/button";
import { LabeledInput } from "../components/ui/field";
import { Notice } from "../components/ui/region";
import type { StorageResource } from "../explorer/StorageExplorer";
import { Choice } from "../storage/Choice";
import type { StorageKind } from "./model";
import {
  emptyReportDraft,
  formatsForStorage,
  reportCliExplanation,
  type ReportDraft,
  type ReportErrors,
  reportExecutionMode,
  reportImportCommand,
  reportRequest,
  type ReportTarget,
  reportTargetFromResource,
  selectedReportFormat,
  sentence,
  serverEligibility,
  splitReportOptions,
} from "./reportDraft";

type ReportImportFieldsProps = {
  disabled?: boolean;
  draft: ReportDraft;
  errors?: ReportErrors;
  forceCli: boolean;
  formats: readonly ReportFormat[];
  /** Suppress the inline CLI command block when an enclosing form already emits a combined command. */
  hideCliCommand?: boolean;
  /** Placeholder word used in CLI commands when `target.storageRef` is empty. */
  missingStorage?: string;
  onChange(next: ReportDraft): void;
  onForceCliChange(forceCli: boolean): void;
  target: ReportTarget;
};

/**
 * ReportImportFields renders the shared format selector, source location input, dynamic option
 * controls, and server-vs-CLI execution fallback used by both Add Storage and the storage
 * Inventories panel. Every label, placeholder, help line and option control is driven by the
 * `ReportFormat` catalog from `GET /api/v1/report-formats`.
 */
export function ReportImportFields({
  disabled = false,
  draft,
  errors,
  forceCli,
  formats,
  hideCliCommand = false,
  missingStorage,
  onChange,
  onForceCliChange,
  target,
}: ReportImportFieldsProps) {
  const radioName = useId();
  const locationID = useId();
  const format = selectedReportFormat(formats, draft);
  if (!format) return null;

  const base = serverEligibility(format, target);
  const mode = reportExecutionMode(format, target, draft, forceCli);
  const { serverRequired, serverOptional, clientOnly } = splitReportOptions(format);
  const cliCommand = reportImportCommand(format, target.storageRef, draft, undefined, missingStorage);

  const updateOption = (name: string, value: string | boolean) =>
    onChange({ ...draft, format: format.name, options: { ...draft.options, [name]: value } });

  const renderOption = (option: ReportFormatOption) => (
    <ReportOptionField
      disabled={disabled}
      error={mode.mode === "server" ? errors?.options[option.name] : undefined}
      key={option.name}
      onChange={(value) => updateOption(option.name, value)}
      option={option}
      value={draft.options[option.name]}
    />
  );

  return <div className="flex flex-col gap-3">
    <div className="flex flex-col gap-1">
      {formats.length > 1 ? (
        <div aria-label="Report format" className="segmented" role="radiogroup">
          {formats.map((item) => (
            <Choice
              checked={item.name === format.name}
              key={item.name}
              label={item.label}
              name={`${radioName}-format`}
              onChoose={() => {
                onForceCliChange(false);
                onChange(emptyReportDraft(item.name));
              }}
            />
          ))}
        </div>
      ) : (
        <p className="text-sm font-medium">{format.label}</p>
      )}
      <p className="meta">Convert {format.summary} into an inventory.</p>
    </div>

    <div className="flex flex-col gap-1">
      <LabeledInput
        aria-describedby={`${locationID}-help`}
        autoComplete="off"
        className="font-mono"
        disabled={disabled}
        error={mode.mode === "server" ? errors?.location : undefined}
        label={format.location.label}
        onChange={(event) => onChange({ ...draft, format: format.name, location: event.target.value })}
        placeholder={format.location.placeholder}
        spellCheck={false}
        value={draft.location}
      />
      <p className="meta" id={`${locationID}-help`}>{sentence(format.location.help)}</p>
    </div>

    {serverRequired.map(renderOption)}

    {serverOptional.length > 0 && (
      <details className="text-sm" key={`${format.name}-options`}>
        <summary>Report options</summary>
        <div className="add-storage-options">{serverOptional.map(renderOption)}</div>
      </details>
    )}

    {clientOnly.length > 0 && (
      <details className="text-sm" key={`${format.name}-cli-options`}>
        <summary>Command-line options</summary>
        <div className="add-storage-options">
          <p className="meta">These options run from the command line. Enter a value to include it in the command.</p>
          {clientOnly.map(renderOption)}
        </div>
      </details>
    )}

    {!hideCliCommand && mode.mode === "cli" && (
      <div className="flex flex-col gap-1">
        <CommandLineOnly command={cliCommand}>
          {reportCliExplanation(format, mode.reason, target.kind)}
        </CommandLineOnly>
        {mode.reason === "user_cli_mode" && (
          <div>
            <Button className="header-link" onClick={() => onForceCliChange(false)} type="button" variant="link">
              Import from this browser instead
            </Button>
          </div>
        )}
      </div>
    )}

    {!hideCliCommand && mode.mode === "server" && base.eligible && (
      <div>
        <Button className="header-link" onClick={() => onForceCliChange(true)} type="button" variant="link">
          Show command line instead
        </Button>
      </div>
    )}
  </div>;
}

/** ReportOptionField renders one format-specific option control (checkbox, select, or text input). */
function ReportOptionField({
  disabled,
  error,
  onChange,
  option,
  value,
}: {
  disabled: boolean;
  error?: string;
  onChange(value: string | boolean): void;
  option: ReportFormatOption;
  value: string | boolean | undefined;
}) {
  const id = useId();
  const help = <p className="meta" id={`${id}-help`}>{sentence(option.help)}</p>;

  if (option.type === "bool" && option.default !== "true") {
    return <div className="flex flex-col gap-1">
      <label className="add-storage-check window-choice">
        <input
          aria-describedby={`${id}-help`}
          checked={value === true}
          disabled={disabled}
          onChange={(event) => onChange(event.target.checked ? true : "")}
          type="checkbox"
        />
        <span>{option.label}</span>
      </label>
      {help}
    </div>;
  }

  if (option.type !== "string") {
    const choices: [string, string | boolean][] = option.type === "bool"
      ? [["On", true], ["Off", false]]
      : (option.values ?? []).map((item) => [item, item]);
    const defaultLabel = option.default ? `Default (${option.default})` : "Default";
    return <div className="flex flex-col gap-1">
      <label className="text-[13px] font-medium" htmlFor={id}>{option.label}</label>
      <select
        aria-describedby={`${id}-help`}
        className="h-8 w-full min-w-0 rounded-md border border-input bg-card text-foreground px-2.5 text-sm"
        data-slot="select-trigger"
        disabled={disabled}
        id={id}
        onChange={(event) => onChange(choices.find(([label]) => label === event.target.value)?.[1] ?? "")}
        value={choices.find(([, choice]) => choice === value)?.[0] ?? ""}
      >
        <option value="">{defaultLabel}</option>
        {choices.map(([label]) => <option key={label} value={label}>{label}</option>)}
      </select>
      {error && <p className="notice notice-error" role="alert">{error}</p>}
      {help}
    </div>;
  }

  return <div className="flex flex-col gap-1">
    <LabeledInput
      aria-describedby={`${id}-help`}
      autoComplete="off"
      className={option.class === "local" || option.class === "endpoint" ? "font-mono" : undefined}
      disabled={disabled}
      error={error}
      label={option.label}
      onChange={(event) => onChange(event.target.value)}
      placeholder={option.default ? `Default: ${option.default}` : undefined}
      spellCheck={false}
      value={String(value ?? "")}
    />
    {help}
  </div>;
}

/**
 * ReportImportError presents failures from `createInventory({ report })`, highlighting 409
 * `INVENTORY_IN_PROGRESS` and 503 `tool_unavailable` (with a CLI fallback command) clearly.
 */
export function ReportImportError({ command, error, format }: { command: string; error: unknown; format?: ReportFormat }) {
  if (error instanceof APIFailure && error.code === "INVENTORY_IN_PROGRESS") {
    const activeID = typeof error.body.details.inventory_id === "string" ? error.body.details.inventory_id : undefined;
    return <Notice kind="error">
      <span data-code="INVENTORY_IN_PROGRESS" title="INVENTORY_IN_PROGRESS">
        Another inventory is already in progress{activeID && <> (<code className="inventory-id">{activeID}</code>)</>}. Wait for it to finish or stop it before importing this report.
      </span>
    </Notice>;
  }

  if (error instanceof APIFailure && error.code === "UNAVAILABLE" && error.body.details.reason === "tool_unavailable") {
    const tool = typeof error.body.details.tool === "string" ? error.body.details.tool : format?.tool.name ?? "the required tool";
    return <div className="flex flex-col gap-2">
      <Notice kind="error">
        <span data-code="UNAVAILABLE" title="UNAVAILABLE">
          This server cannot convert {format ? `${format.label} reports` : "this report"} because {tool} is not available on the server.
        </span>
      </Notice>
      <CommandLineOnly command={command}>
        Run this from a terminal with {tool} installed:
      </CommandLineOnly>
    </div>;
  }

  return <AppError error={error} />;
}

type ReportImportPanelProps = {
  canWrite: boolean;
  kind: StorageKind;
  onStarted(inventory: Inventory): void;
  resource: StorageResource;
  storage: Storage | undefined;
};

/**
 * ReportImportPanel renders the "Import a report" section in a storage's Inventories view,
 * reusing ReportImportFields and hiding itself cleanly when the storage has no compatible report
 * formats or the server does not advertise any.
 */
export function ReportImportPanel({ canWrite, kind, onStarted, resource, storage }: ReportImportPanelProps) {
  const target = reportTargetFromResource(kind, resource, storage, canWrite);
  const queryEnabled = canWrite && (kind === "bucket" || target.protocol !== null);
  const formatsQuery = useQuery({ ...reportFormatsQuery, enabled: queryEnabled, retry: false });
  const compatible = formatsForStorage(formatsQuery.data, target);

  const [draft, setDraft] = useState<ReportDraft>(() => emptyReportDraft());
  const [errors, setErrors] = useState<ReportErrors>();
  const [forceCli, setForceCli] = useState(false);
  const queryClient = useQueryClient();

  const convert = useMutation({
    mutationFn: (request: CreateInventoryRequest) => createInventory(resource.id, request),
    onSuccess: ({ inventory }) => {
      queryClient.setQueryData(inventoryKeys.one(inventory.id), inventory);
      void queryClient.invalidateQueries({ queryKey: inventoryKeys.forStorage(resource.id) });
      setDraft((current) => emptyReportDraft(current.format));
      setErrors(undefined);
      onStarted(inventory);
    },
  });

  if (!canWrite || compatible.length === 0) return null;
  const format = selectedReportFormat(compatible, draft);
  if (!format) return null;

  const mode = reportExecutionMode(format, target, draft, forceCli);
  const cliCommand = reportImportCommand(format, target.storageRef, draft);

  function updateDraft(next: ReportDraft) {
    setDraft(next);
    convert.reset();
    if (errors) setErrors(undefined);
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    if (!format || mode.mode !== "server") return;
    const built = reportRequest(format, draft);
    if ("errors" in built) {
      setErrors(built.errors);
      return;
    }
    setErrors(undefined);
    convert.mutate(built.request);
  }

  const fields = (
    <ReportImportFields
      disabled={convert.isPending}
      draft={draft}
      errors={errors}
      forceCli={forceCli}
      formats={compatible}
      onChange={updateDraft}
      onForceCliChange={(next) => {
        setForceCli(next);
        setErrors(undefined);
        convert.reset();
      }}
      target={target}
    />
  );

  if (mode.mode === "cli") {
    return <section aria-labelledby="inventory-report-import-title" className="inventory-import">
      <h3 className="facts-label" id="inventory-report-import-title">Import a report</h3>
      {fields}
    </section>;
  }

  return <form aria-labelledby="inventory-report-import-title" className="inventory-import" noValidate onSubmit={submit}>
    <h3 className="facts-label" id="inventory-report-import-title">Import a report</h3>
    {fields}
    {convert.error && <ReportImportError command={cliCommand} error={convert.error} format={format} />}
    <div className="add-storage-actions">
      <Button disabled={convert.isPending} type="submit" variant="outline">
        {convert.isPending ? "Importing…" : "Import report"}
      </Button>
    </div>
  </form>;
}
