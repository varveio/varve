import { type CSSProperties, type FormEvent, type ReactNode, type Ref, useEffect, useId, useRef } from "react";
import { Button } from "../components/ui/button";
import { Notice } from "../components/ui/region";
import { sentence } from "../lib/utils";

export { LabeledInput as CompactField } from "../components/ui/field";

/** EDIT_HINT is the one keyboard hint every metadata editor shows beside its actions. */
export const EDIT_HINT = "Enter to save · Esc to cancel";

/** AddEntryButton is a metadata field's quiet entry into its editor, such as "+ Add tag". */
export function AddEntryButton({ children, disabled, onClick, ref }: { children: ReactNode; disabled?: boolean; onClick(): void; ref?: Ref<HTMLButtonElement> }) {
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

/** MetadataForm is the keyed entry row of the tag and attribute editors: labelled fields, then the shared actions. */
export function MetadataForm({ busy, canSave, children, columns, error, onClose, onSave, saveLabel }: {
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
    if (error && !busy) formRef.current?.querySelector<HTMLInputElement>("input, select")?.focus();
  }, [error, busy]);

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
    <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-[var(--metadata-columns)]" style={{ "--metadata-columns": columns } as CSSProperties}>
      {children}
    </div>
    {error && <Notice id={errorID} className="mt-2" kind="error">{sentence(error.message)}</Notice>}
    <EditorActions busy={busy} canSave={canSave} cancelLabel={`Cancel ${saveLabel.replace(/^Save /, "")} edit`} onCancel={onClose} saveLabel={saveLabel} />
  </form>;
}
