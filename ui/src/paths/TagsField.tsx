import { X } from "lucide-react";
import { type QueryClient, useIsMutating, useMutation, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { pathKeys, updatePath } from "../api/v1/paths";
import type { Tags } from "../explorer/legacyRows";
import { TagChipRow, type TagEntry } from "../components/TagChip";
import { Button } from "../components/ui/button";
import { Hint } from "../components/ui/hint";
import { useOfferAddTag } from "./addTag";
import type { Save, SaveTarget } from "./DescriptionField";
import { AddEntryButton, CompactField, MetadataForm } from "./MetadataForm";
import { useReportOpenEditor } from "./openEditors";
import { applyPathWrite } from "./pathMetadataCache";

type TagOperation = { key: string; type: "delete" } | { key: string; type: "patch"; value: string };

/** TagEdit is one tag edit as a merge patch of the tags: a key set to its value, or to null to remove it. */
type TagEdit = Record<string, string | null>;

/** tagsSave writes a path's direct tags and applies the write to the path's reads. */
function tagsSave(queryClient: QueryClient, storageID: string, path: string): Save<TagEdit> {
  return {
    key: [...pathKeys.path(storageID, path), "tags"],
    send: async (tags) => {
      const result = await updatePath(storageID, path, { tags });
      void applyPathWrite(queryClient, storageID, result);
    },
  };
}

function tagEntries(effective: Tags): TagEntry[] {
  return Object.entries(effective)
    .sort(([left], [right]) => left.localeCompare(right))
    .map(([key, entry]) => ({ key, value: entry.value, inherited: entry.inherited_from !== null, sourcePath: entry.inherited_from }));
}

/** editHint says what clicking an editable tag does; an inherited one also names its source. */
function editHint(tag: TagEntry) {
  return tag.inherited ? `Inherited from ${tag.sourcePath || "the root"}; click to override it here` : "Click to change its value";
}

function tagEditLabel(tag: TagEntry) {
  return `${tag.inherited ? "Override" : "Edit"} tag ${tag.key}`;
}

/**
 * TagsField displays a path's effective tags, inherited ones outlined with their source, and,
 * when permitted, edits its direct tags in the same place. At rest the tags are badges (a
 * location header) or key/value rows (an inspector); either way "+ Add tag" or a tag opens
 * the editor, and Escape or Cancel closes it with focus back on what opened it. With `save` it
 * edits the caller's tags instead of a path's.
 */
export function TagsField(props: {
  canEdit: boolean;
  effective?: Tags;
  /** entryNote shows under the entry form while a tag is being written, and never at rest. */
  entryNote?: ReactNode;
  /** offersAdd lets the page's other regions open this editor, as + Add tag does (AddTagProvider). */
  offersAdd?: boolean;
  variant?: "badges" | "rows";
} & SaveTarget<TagEdit>) {
  const { canEdit, effective = {}, entryNote, offersAdd = false, variant = "badges" } = props;
  const queryClient = useQueryClient();
  const write = props.save !== undefined ? props.save : tagsSave(queryClient, props.storageID, props.path);
  const entries = tagEntries(effective);
  const sectionRef = useRef<HTMLElement>(null);
  const addRef = useRef<HTMLButtonElement>(null);
  const [editing, setEditing] = useState(false);
  const wasEditing = useRef(editing);
  // Another region's control that opened the editor, which closing returns focus to.
  const opener = useRef<HTMLElement | undefined>(undefined);
  const pending = useIsMutating({ mutationKey: [...write.key] }) > 0;
  // Choosing a resting tag opens the editor with that tag loaded.
  const [opened, setOpened] = useState<TagEntry | undefined>();
  const openNew = useCallback((from?: HTMLElement) => {
    opener.current = from;
    setOpened(undefined);
    setEditing(true);
  }, []);
  useReportOpenEditor(editing && canEdit);
  useOfferAddTag(offersAdd && canEdit ? openNew : undefined);

  useEffect(() => {
    if (!editing) {
      if (wasEditing.current) {
        const tag = entries.find((entry) => entry.key === opened?.key);
        const trigger = tag && Array.from(sectionRef.current?.querySelectorAll<HTMLButtonElement>("button") ?? [])
          .find((button) => button.getAttribute("aria-label") === tagEditLabel(tag));
        const elsewhere = opener.current?.isConnected ? opener.current : undefined;
        (trigger ?? elsewhere ?? addRef.current)?.focus();
        opener.current = undefined;
      }
      setOpened(undefined);
    }
    wasEditing.current = editing;
  }, [editing]);

  function open(tag?: TagEntry) {
    opener.current = undefined;
    setOpened(tag);
    setEditing(true);
  }

  const add = canEdit && <AddEntryButton ref={addRef} disabled={pending} onClick={() => open()}>+ Add tag</AddEntryButton>;
  let resting;
  if (variant === "rows") {
    resting = <>
      {entries.length > 0 ? <TagRows entries={entries} onChoose={canEdit ? open : undefined} /> : !canEdit && <p className="secondary">No tags.</p>}
      {add}
    </>;
  } else {
    resting = <div className="tag-row">
      {entries.length > 0 && <TagChipRow
        maxVisible={entries.length}
        onTagClick={canEdit ? open : undefined}
        tagAriaLabel={tagEditLabel}
        tagHint={(tag) => canEdit ? editHint(tag) : undefined}
        tags={entries}
      />}
      {add}
      {!canEdit && entries.length === 0 && <p className="meta">No tags.</p>}
    </div>;
  }

  return <section ref={sectionRef} aria-label="Tags" className="tags-field">
    {editing && canEdit
      ? <>
        <TagsEditor effective={effective} initial={opened} onClose={() => setEditing(false)} onLoad={setOpened} write={write} />
        {entryNote}
      </>
      : resting}
  </section>;
}

/**
 * TagRows lists tags as key/value rows. A row's value opens the editor with that tag loaded,
 * and onRemove adds × to each tag set on this path; an inherited one belongs to its ancestor.
 */
function TagRows({ disabled, entries, onChoose, onRemove }: {
  disabled?: boolean;
  entries: TagEntry[];
  onChoose?(tag: TagEntry): void;
  onRemove?(tag: TagEntry): void;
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
          {onChoose
            ? <Hint title={editHint(tag)}><button type="button" aria-label={tagEditLabel(tag)} className="metadata-value" disabled={disabled} onClick={() => onChoose(tag)}>{value}</button></Hint>
            : <span className="metadata-value">{value}</span>}
          {onRemove && !tag.inherited && <Button aria-label={`Remove tag ${tag.key}`} className="metadata-remove" disabled={disabled} onClick={() => onRemove(tag)} size="icon-xs" variant="ghost"><X aria-hidden /></Button>}
        </dd>
      </div>;
    })}
  </dl>;
}

/**
 * TagsEditor edits one path's direct tags: each row loads into the entry form (an inherited
 * one as an override) and × removes a direct one; Save adds or replaces one key and keeps the
 * form open for the next. Every change is server-confirmed.
 */
/** TagsEditor edits one key at a time; onLoad hears each tag loaded, so closing can return focus to the latest. */
function TagsEditor({ effective, initial, onClose, onLoad, write }: {
  effective: Tags;
  initial?: TagEntry;
  onClose(): void;
  onLoad(tag: TagEntry): void;
  write: Save<TagEdit>;
}) {
  const keyRef = useRef<HTMLInputElement>(null);
  const valueRef = useRef<HTMLInputElement>(null);
  const [key, setKey] = useState("");
  const [value, setValue] = useState("");
  const entries = tagEntries(effective);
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

  useEffect(() => {
    if (initial) load(initial);
  }, []);

  function load(tag: TagEntry) {
    onLoad(tag);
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
