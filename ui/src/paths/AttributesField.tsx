import { X } from "lucide-react";
import { useIsMutating, useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useId, useRef, useState, type ComponentProps } from "react";
import { pathKeys, updatePath } from "../api/v1/paths";
import { Button } from "../components/ui/button";
import { AddEntryButton, CompactField, MetadataForm } from "./MetadataForm";
import { useReportOpenEditor } from "./openEditors";
import { applyPathWrite } from "./pathMetadataCache";
import { formatAttribute, useLinkResolver } from "../attributes/format";
import { ValueLink } from "../attributes/AttributeValue";
import { isReservedKey } from "../record/keyOrder";

const collapsedValueLength = 160;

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
 * AttributesField displays direct, user-asserted scalar details for one path as a key/value
 * grid and, when permitted, edits them in the same place: a value or "+ Add attribute" opens
 * the editor, × removes an attribute, and Escape or Cancel closes it with focus restored.
 */
export function AttributesField({ attributes, canEdit = false, path = "", storageID = "" }: {
  attributes?: Record<string, unknown> | null;
  canEdit?: boolean;
  path?: string;
  storageID?: string;
}) {
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set());
  const [editorOpen, setEditorOpen] = useState(false);
  const [opened, setOpened] = useState<string | undefined>();
  const [key, setKey] = useState("");
  const [value, setValue] = useState("");
  const [type, setType] = useState<"string" | "number" | "boolean">("string");
  const sectionRef = useRef<HTMLElement>(null);
  const keyRef = useRef<HTMLInputElement>(null);
  const addRef = useRef<HTMLButtonElement>(null);
  const wasEditing = useRef(editorOpen);
  const queryClient = useQueryClient();
  // The UI's own display settings (`ui.`) are not facts about the path.
  const entries = Object.entries(attributes ?? {}).filter(([key]) => !isReservedKey(key)).sort(([left], [right]) => left.localeCompare(right));
  const links = useLinkResolver(storageID || undefined);
  const mutationKey = [...pathKeys.path(storageID, path), "attributes"];
  const pending = useIsMutating({ mutationKey }) > 0;
  const mutation = useMutation({
    mutationKey,
    mutationFn: async (input: { remove?: string; key?: string; value?: unknown }) => updatePath(storageID, path, {
      attributes: input.remove ? { [input.remove]: null } : { [input.key!]: input.value as string | number | boolean },
    }),
    onSuccess: (result, input) => {
      void applyPathWrite(queryClient, storageID, result);
      // The editor stays open so several attributes can change in one pass; Cancel or Escape closes it.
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

  useEffect(() => {
    if (editorOpen) {
      wasEditing.current = true;
      return;
    }

    if (wasEditing.current) {
      const trigger = opened !== undefined && Array.from(sectionRef.current?.querySelectorAll<HTMLButtonElement>("button") ?? [])
        .find((button) => button.getAttribute("aria-label") === `Edit attribute ${opened}`);
      (trigger || addRef.current)?.focus();
    }
    wasEditing.current = false;
    // A closed editor forgets its draft, so "+ Add attribute" opens on an empty form.
    mutation.reset();
    setOpened(undefined);
    setKey("");
    setValue("");
    setType("string");
  }, [editorOpen]);

  function load(key: string, rawValue: unknown) {
    mutation.reset();
    setKey(key);
    const nextType = typeof rawValue === "number" ? "number" : typeof rawValue === "boolean" ? "boolean" : "string";
    setType(nextType);
    setValue(formatAttributeValue(rawValue));
  }

  function close() {
    if (!pending) setEditorOpen(false);
  }

  // Remove controls show only while editing, so the resting list reads as facts.
  const editing = canEdit && editorOpen;
  useReportOpenEditor(editing);

  return <section ref={sectionRef} aria-label="Attributes" className="attributes-field" onKeyDown={(event) => {
    if (!editing || event.key !== "Escape") return;

    // Escape from a row closes the editor as it does from the form, and the sheet stays open.
    event.preventDefault();
    event.stopPropagation();
    close();
  }}>
    {entries.length > 0 && <dl className="metadata-rows">
      {entries.map(([key, rawValue]) => {
        const formatted = formatAttribute(key, rawValue, links);
        const value = formatted.text;
        const isLong = value.length > collapsedValueLength;
        const isExpanded = expanded.has(key);
        const displayedValue = isLong && !isExpanded ? `${value.slice(0, collapsedValueLength)}…` : value;

        return <div key={key} className="metadata-row">
          <dt title={key}>{key}</dt>
          <dd>
            {canEdit
              ? <button type="button" aria-label={`Edit attribute ${key}`} disabled={pending} onClick={() => {
                // Closing returns focus to the entry chosen last.
                setOpened(key);
                setEditorOpen(true);
                load(key, rawValue);
              }} className="metadata-value whitespace-pre-wrap" title={formatted.title}>{displayedValue}</button>
              : <span className="metadata-value whitespace-pre-wrap" title={formatted.title}>{formatted.href ? <ValueLink value={formatted} /> : displayedValue}</span>}
            {canEdit && formatted.href && <ValueLink value={{ ...formatted, text: "Open" }} />}
            {isLong && <Button
              aria-expanded={isExpanded}
              aria-label={`${isExpanded ? "Show less" : "Show more"} for attribute ${key}`}
              onClick={() => setExpanded((current) => {
                const next = new Set(current);
                if (next.has(key)) next.delete(key);
                else next.add(key);
                return next;
              })}
              size="xs"
              variant="ghost"
            >{isExpanded ? "Show less" : "Show more"}</Button>}
            {editing && <Button aria-label={`Remove attribute ${key}`} disabled={pending} onClick={() => mutation.mutate({ remove: key })} size="icon-xs" variant="ghost" className="metadata-remove">
              <X aria-hidden />
            </Button>}
          </dd>
        </div>;
      })}
    </dl>}
    {!canEdit && entries.length === 0 && <p className="secondary">No attributes.</p>}
    {canEdit && !editing && <AddEntryButton ref={addRef} disabled={pending} onClick={() => setEditorOpen(true)}>+ Add attribute</AddEntryButton>}
    {editing && <MetadataForm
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
    </MetadataForm>}
  </section>;
}

function ScalarSelect({ label, ...props }: ComponentProps<"select"> & { label: string }) {
  const id = useId();

  return <div className="min-w-0 space-y-1">
    <label htmlFor={id} className="text-[13px] leading-[18px] font-medium">{label}</label>
    <select {...props} id={id} data-slot="select-trigger" className="h-8 w-full min-w-0 rounded-md border border-input bg-card text-foreground px-2.5 text-sm disabled:opacity-50" />
  </div>;
}
