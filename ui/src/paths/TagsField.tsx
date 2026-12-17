import { X } from "lucide-react";
import { type QueryClient, useIsMutating, useMutation } from "@tanstack/react-query";
import { useId, useRef, useState, type KeyboardEvent } from "react";
import { pathKeys, updatePath } from "../api/v1/paths";
import type { Tags } from "../explorer/legacyRows";
import type { TagEntry } from "../components/TagChip";
import { Button } from "../components/ui/button";
import { Hint } from "../components/ui/hint";
import type { Save } from "./MetadataForm";
import { CompactField, MetadataForm } from "./MetadataForm";
import { applyPathWrite } from "./pathMetadataCache";
import { tagLayout } from "./recordRows";
import { byKey, isReservedKey } from "../record/keyOrder";

type TagOperation = { key: string; type: "delete" } | { key: string; type: "patch"; value: string };

/** TagEdit is one tag edit as a merge patch of the tags: a key set to its value, or to null to remove it. */
type TagEdit = Record<string, string | null>;

/** tagsSave writes a path's direct tags and applies the write to the path's reads. */
export function tagsSave(queryClient: QueryClient, storageID: string, path: string): Save<TagEdit> {
  return {
    key: [...pathKeys.path(storageID, path), "tags"],
    send: async (tags) => {
      const result = await updatePath(storageID, path, { tags });
      void applyPathWrite(queryClient, storageID, result);
    },
  };
}

/**
 * tagEntries lists tags in the order the record shows them (tagLayout): the path's own, then each
 * source's, by `order`. A key the record does not show, one of the UI's own (`ui.`), follows.
 */
function tagEntries(effective: Tags, order: string[]): TagEntry[] {
  const { blocks } = tagLayout(Object.entries(effective).map(([key, entry]) => ({ key, source: entry.inherited_from })), order);
  const keys = blocks.flatMap((block) => block.groups.flatMap((group) => group.rows.map((row) => row.key)));
  return [...keys, ...Object.keys(effective).filter(isReservedKey).sort(byKey)]
    .map((key) => ({ key, value: effective[key].value, inherited: effective[key].inherited_from !== null, sourcePath: effective[key].inherited_from }));
}

/** editHint says what clicking an editable tag does; an inherited one also names its source. */
function editHint(tag: TagEntry) {
  return tag.inherited ? `Inherited from ${tag.sourcePath || "the root"}; click to override it here` : "Click to change its value";
}

function tagEditLabel(tag: TagEntry) {
  return `${tag.inherited ? "Override" : "Edit"} tag ${tag.key}`;
}

/**
 * TagRows lists the editor's tags as key/value rows. A row's value loads that tag into the form,
 * and × removes a tag set on this path; an inherited one belongs to its ancestor.
 */
function TagRows({ disabled, entries, onChoose, onRemove }: {
  disabled?: boolean;
  entries: TagEntry[];
  onChoose(tag: TagEntry): void;
  onRemove(tag: TagEntry): void;
}) {
  return <dl className="metadata-rows">
    {entries.map((tag) => {
      const value = <>
        <span className={tag.inherited ? "secondary" : undefined}>{tag.value}</span>
        {tag.inherited && <span className="metadata-source"> from {tag.sourcePath || "the root"}</span>}
      </>;

      return <div key={tag.key} className="metadata-row">
        <dt title={tag.key}>{tag.key}</dt>
        <dd>
          <Hint title={editHint(tag)}><button type="button" aria-label={tagEditLabel(tag)} className="metadata-value" disabled={disabled} onClick={() => onChoose(tag)}>{value}</button></Hint>
          {!tag.inherited && <Button aria-label={`Remove tag ${tag.key}`} className="metadata-remove" disabled={disabled} onClick={() => onRemove(tag)} size="icon-xs" variant="ghost"><X aria-hidden /></Button>}
        </dd>
      </div>;
    })}
  </dl>;
}

/**
 * TagsEditor edits one path's direct tags: each row loads into the entry form (an inherited
 * one as an override) and × removes a direct one; Save adds or replaces one key and keeps the
 * form open for the next. Every change is server-confirmed. With `write` it edits the caller's
 * tags, such as a machine's, instead of a path's. It lists the tags flat, by their whole keys,
 * in the order the record shows them, the storage's featured keys (`order`) first.
 */
export function TagsEditor({ effective, onClose, order = [], write }: {
  effective: Tags;
  onClose(): void;
  order?: string[];
  write: Save<TagEdit>;
}) {
  const keyRef = useRef<HTMLInputElement>(null);
  const valueRef = useRef<HTMLInputElement>(null);
  const [key, setKey] = useState("");
  const [value, setValue] = useState("");
  const entries = tagEntries(effective, order);
  const mutationKey = [...write.key];
  const pending = useIsMutating({ mutationKey }) > 0;
  const mutation = useMutation({
    mutationKey,
    mutationFn: (operation: TagOperation) => write.send({ [operation.key]: operation.type === "delete" ? null : operation.value }),
    onSuccess: (_result, operation) => {
      // Saving, or removing the key the form holds, leaves an empty form for the next key.
      if (operation.type === "patch" || operation.key === key.trim()) {
        setKey("");
        setValue("");
        window.setTimeout(() => keyRef.current?.focus());
      }
    },
  });

  function load(tag: TagEntry) {
    mutation.reset();
    setKey(tag.key);
    // An inherited tag starts an override, so its ancestor's value is not offered back.
    setValue(tag.inherited ? "" : tag.value);
    window.setTimeout(() => valueRef.current?.focus());
  }

  // Escape from a row closes the editor as it does from the form.
  function closeOnEscape(event: KeyboardEvent) {
    if (event.key !== "Escape") return;

    event.preventDefault();
    event.stopPropagation();
    if (!pending) onClose();
  }

  const keyHintID = useId();
  const showKeyHint = key.includes("=");

  return <div className="metadata-editing" onKeyDown={closeOnEscape}>
    {entries.length > 0 && <TagRows disabled={pending} entries={entries} onChoose={load} onRemove={(tag) => mutation.mutate({ key: tag.key, type: "delete" })} />}
    <MetadataForm
      busy={pending}
      canSave={Boolean(key.trim() && value.trim())}
      columns="minmax(0, 200px) minmax(0, 1fr)"
      error={mutation.error}
      onClose={onClose}
      onSave={() => mutation.mutate({ key: key.trim(), type: "patch", value: value.trim() })}
      saveLabel="Save tag"
    >
      <CompactField aria-describedby={showKeyHint ? keyHintID : undefined} autoFocus disabled={pending} ref={keyRef} label="Key" onChange={(event) => setKey(event.target.value)} value={key} />
      <CompactField disabled={pending} ref={valueRef} label="Value" onChange={(event) => setValue(event.target.value)} value={value} />
      {showKeyHint && <p className="meta sm:col-span-2" id={keyHintID}>Enter the key here and its value in Value.</p>}
    </MetadataForm>
  </div>;
}
