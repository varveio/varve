import { X } from "lucide-react";
import { useIsMutating, useMutation, useQueryClient } from "@tanstack/react-query";
import { useId, useRef, useState, type ComponentProps } from "react";
import { pathKeys, updatePath } from "../api/v1/paths";
import { Button } from "../components/ui/button";
import { CompactField, MetadataForm } from "./MetadataForm";
import { applyPathWrite } from "./pathMetadataCache";
import { formatAttribute, useLinkResolver } from "../attributes/format";
import { useStorageDisplay } from "../views/model";
import { orderedKeys } from "./recordRows";

function formatAttributeValue(value: unknown) {
  switch (typeof value) {
    case "string":
      return value;
    case "number":
    case "boolean":
      return String(value);
    default: {
      const encoded = JSON.stringify(value);
      return encoded === undefined ? String(value) : encoded;
    }
  }
}

/**
 * AttributesField edits one path's direct attributes. It opens with its entry form shown under the
 * attributes as a flat list of whole keys, in the order the record shows them (recordLayout): a value loads that attribute into the form, × removes one, and Save
 * adds or replaces one key and keeps the form open for the next. Escape or Cancel calls onClose.
 */
export function AttributesField({ attributes, onClose, path, storageID }: {
  attributes?: Record<string, unknown> | null;
  onClose(): void;
  path: string;
  storageID: string;
}) {
  const [key, setKey] = useState("");
  const [value, setValue] = useState("");
  const [type, setType] = useState<"string" | "number" | "boolean">("string");
  const keyRef = useRef<HTMLInputElement>(null);
  const queryClient = useQueryClient();
  const { headerAttributes } = useStorageDisplay(storageID);
  // The UI's own display settings (`ui.`) are not facts about the path, and orderedKeys leaves them out.
  const entries = orderedKeys(Object.keys(attributes ?? {}), headerAttributes ?? []).map((key) => [key, attributes![key]] as const);
  const links = useLinkResolver(storageID);
  const mutationKey = [...pathKeys.path(storageID, path), "attributes"];
  const pending = useIsMutating({ mutationKey }) > 0;
  const mutation = useMutation({
    mutationKey,
    mutationFn: async (input: { remove?: string; key?: string; value?: unknown }) => updatePath(storageID, path, {
      attributes: input.remove ? { [input.remove]: null } : { [input.key!]: input.value as string | number | boolean },
    }),
    onSuccess: (result, input) => {
      void applyPathWrite(queryClient, storageID, result);
      // Saving, or removing the key the form holds, leaves an empty form for the next key.
      if (!input.remove || input.remove === key.trim()) {
        setKey("");
        setValue("");
        window.setTimeout(() => keyRef.current?.focus());
      }
    },
  });

  function parsedValue(): string | number | boolean | undefined {
    if (type === "string") return value;
    if (type === "boolean") return value === "true" ? true : value === "false" ? false : undefined;
    const parsed = Number(value);
    return value.trim() && Number.isFinite(parsed) ? parsed : undefined;
  }

  const nextValue = parsedValue();

  function load(key: string, rawValue: unknown) {
    mutation.reset();
    setKey(key);
    setType(typeof rawValue === "number" ? "number" : typeof rawValue === "boolean" ? "boolean" : "string");
    setValue(formatAttributeValue(rawValue));
  }

  function close() {
    if (!pending) onClose();
  }

  return <div className="metadata-editing" onKeyDown={(event) => {
    if (event.key !== "Escape") return;

    // Escape from a row closes the editor as it does from the form, and the sheet stays open.
    event.preventDefault();
    event.stopPropagation();
    close();
  }}>
    {entries.length > 0 && <dl className="metadata-rows">
      {entries.map(([key, rawValue]) => {
        const formatted = formatAttribute(key, rawValue, links);
        return <div key={key} className="metadata-row">
          <dt title={key}>{key}</dt>
          <dd>
            <button type="button" aria-label={`Edit attribute ${key}`} disabled={pending} onClick={() => load(key, rawValue)} className="metadata-value whitespace-pre-wrap" title={formatted.title}>{formatted.text}</button>
            <Button aria-label={`Remove attribute ${key}`} disabled={pending} onClick={() => mutation.mutate({ remove: key })} size="icon-xs" variant="ghost" className="metadata-remove">
              <X aria-hidden />
            </Button>
          </dd>
        </div>;
      })}
    </dl>}
    <MetadataForm
      busy={pending}
      canSave={Boolean(key.trim()) && nextValue !== undefined}
      columns="minmax(0, 160px) 112px minmax(0, 1fr)"
      error={mutation.error}
      onClose={close}
      onSave={() => mutation.mutate({ key: key.trim(), value: nextValue })}
      saveLabel="Save attribute"
    >
      <CompactField autoFocus disabled={pending} ref={keyRef} label="Key" value={key} onChange={(event) => setKey(event.target.value)} />
      <ScalarSelect disabled={pending} label="Type" value={type} onChange={(event) => { setType(event.target.value as typeof type); setValue(""); }}>
        <option value="string">String</option>
        <option value="number">Number</option>
        <option value="boolean">Boolean</option>
      </ScalarSelect>
      {type === "boolean"
        ? <ScalarSelect disabled={pending} label="Value" value={value} onChange={(event) => setValue(event.target.value)}>
          <option value="" disabled>Choose a value</option>
          <option value="true">true</option>
          <option value="false">false</option>
        </ScalarSelect>
        : <CompactField disabled={pending} label="Value" value={value} onChange={(event) => setValue(event.target.value)} />}
    </MetadataForm>
  </div>;
}

function ScalarSelect({ label, ...props }: ComponentProps<"select"> & { label: string }) {
  const id = useId();

  return <div className="min-w-0 space-y-1">
    <label htmlFor={id} className="text-[13px] leading-[18px] font-medium">{label}</label>
    <select {...props} id={id} data-slot="select-trigger" className="h-8 w-full min-w-0 rounded-md border border-input bg-card text-foreground px-2.5 text-sm disabled:opacity-50" />
  </div>;
}
