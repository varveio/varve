import { type CSSProperties, type FormEvent, type ReactNode, type Ref, useCallback, useEffect, useId, useRef, useState } from "react";
import { useIsMutating } from "@tanstack/react-query";
import { Pencil } from "lucide-react";
import { ownError } from "../api/v1/request";
import { Button } from "../components/ui/button";
import { Notice } from "../components/ui/region";
import { sentence } from "../lib/utils";
import { useReportOpenEditor } from "./openEditors";

export { LabeledInput as CompactField } from "../components/ui/field";

/** EDIT_HINT is the one keyboard hint every metadata editor shows beside its actions. */
export const EDIT_HINT = "Enter to save · Esc to cancel";

/**
 * Save is how an editor writes one edit: the key of its mutations, and the write, which resolves
 * once the server has confirmed it. The caller's write updates its own reads.
 */
export type Save<T> = { key: readonly unknown[]; send(edit: T): Promise<unknown> };

/**
 * useEditSwitch is one editable part's switch between its read view and its editor. `open` shows
 * the editor, remembering the control pressed when it is another region's; `close` shows the read
 * view again, with focus back on that control, else on `editRef`, the part's own opener. Its two
 * openers are `edit`, a pencil, for a part with something to show, and `add`, such as "+ Add tag",
 * for an empty one. Both wait while a save of the part (`mutationKey`) is pending.
 */
export function useEditSwitch(canEdit: boolean, mutationKey: readonly unknown[]) {
  const [editing, setEditing] = useState(false);
  const editRef = useRef<HTMLButtonElement>(null);
  const opener = useRef<HTMLElement | undefined>(undefined);
  const wasEditing = useRef(false);
  useReportOpenEditor(editing && canEdit);
  const saving = useIsMutating({ mutationKey: [...mutationKey] }) > 0;

  useEffect(() => {
    if (!editing && wasEditing.current) {
      (opener.current?.isConnected ? opener.current : editRef.current)?.focus();
      opener.current = undefined;
    }
    wasEditing.current = editing;
  }, [editing]);

  const open = useCallback((from?: HTMLElement) => {
    opener.current = from;
    setEditing(true);
  }, []);
  const close = useCallback(() => setEditing(false), []);

  return {
    close,
    editRef,
    editing: editing && canEdit,
    open,
    canEdit,
    add: (label: string) => <AddEntryButton disabled={saving} onClick={() => open()} ref={editRef}>{label}</AddEntryButton>,
    edit: (label: string) => canEdit && !editing && <Button aria-label={label} className="record-edit" disabled={saving} onClick={() => open()} ref={editRef} size="icon-xs" title={label} variant="ghost"><Pencil aria-hidden /></Button>,
  };
}

/** EditSwitch is what useEditSwitch returns. */
export type EditSwitch = ReturnType<typeof useEditSwitch>;

/** AddEntryButton is a metadata field's quiet entry into its editor, such as "+ Add tag". */
function AddEntryButton({ children, disabled, onClick, ref }: { children: ReactNode; disabled?: boolean; onClick(): void; ref?: Ref<HTMLButtonElement> }) {
  return <Button ref={ref} className="add-entry" disabled={disabled} onClick={onClick} size="xs" variant="ghost">{children}</Button>;
}

/**
 * EditorActions is the one action row of every metadata editor: the keyboard hint on the
 * left, then Cancel and Save aligned with the field's right edge.
 */
export function EditorActions({ busy, canSave, cancelLabel, onCancel, onSave, saveLabel }: {
  busy: boolean;
  canSave: boolean;
  cancelLabel: string;
  onCancel(): void;
  /** onSave is omitted when Save submits the surrounding form. */
  onSave?(): void;
  saveLabel: string;
}) {
  return <div className="editor-actions">
    <p className="meta mr-auto hidden sm:block">{EDIT_HINT}</p>
    <Button aria-label={cancelLabel} disabled={busy} onClick={onCancel} size="sm" type="button" variant="ghost">Cancel</Button>
    <Button aria-label={saveLabel} disabled={busy || !canSave} onClick={onSave} size="sm" type={onSave ? "button" : "submit"}>{busy ? "Saving…" : "Save"}</Button>
  </div>;
}

/** MetadataForm is the keyed entry row of the tag and attribute editors: labeled fields, then the shared actions. */
export function MetadataForm({ busy, canSave, children, columns, error: raised, onClose, onSave, saveLabel }: {
  busy: boolean;
  canSave: boolean;
  children: ReactNode;
  /** columns lists the wide-screen field tracks. */
  columns: string;
  error?: Error | null;
  onClose(): void;
  onSave(): void;
  saveLabel: string;
}) {
  const formRef = useRef<HTMLFormElement>(null);
  const errorID = useId();
  useEffect(() => {
    if (raised && !busy) formRef.current?.querySelector<HTMLInputElement>("input, select")?.focus();
  }, [raised, busy]);
  // A refusal the page has explained in its own place is not said here again.
  const error = ownError(raised);

  function submit(event: FormEvent) {
    event.preventDefault();
    if (canSave && !busy) onSave();
  }

  return <form ref={formRef} aria-describedby={error ? errorID : undefined} className="metadata-editor" noValidate onSubmit={submit} onKeyDown={(event) => {
    if (event.key === "Escape") {
      // The editor owns Escape, so a surrounding sheet stays open.
      event.preventDefault();
      event.stopPropagation();
      if (!busy) onClose();
    }
  }}>
    <div className="metadata-fields grid grid-cols-1 items-end gap-3 sm:grid-cols-[var(--metadata-columns)]" style={{ "--metadata-columns": columns } as CSSProperties}>
      {children}
    </div>
    {error && <Notice id={errorID} className="mt-2" kind="error">{sentence(error.message)}</Notice>}
    <EditorActions busy={busy} canSave={canSave} cancelLabel={`Cancel ${saveLabel.replace(/^Save /, "")} edit`} onCancel={onClose} saveLabel={saveLabel} />
  </form>;
}
