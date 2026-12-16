import { Notice } from "../components/ui/region";
import { Textarea } from "../components/ui/textarea";
import { type QueryClient, useIsMutating, useMutation, useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { pathKeys, updatePath } from "../api/v1/paths";
import { ownError } from "../api/v1/request";
import { EditorActions, type Save, useEditSwitch } from "./MetadataForm";
import { applyPathWrite } from "./pathMetadataCache";
import { sentence } from "../lib/utils";

/**
 * SaveTarget is what an editor writes: a path of a storage, through `updatePath`, or the caller's
 * own `save`.
 */
type SaveTarget<T> = { path: string; save?: undefined; storageID: string } | { path?: undefined; save: Save<T>; storageID?: undefined };

/** descriptionSave writes a path's direct description and applies the write to the path's reads. */
function descriptionSave(queryClient: QueryClient, storageID: string, path: string): Save<string | null> {
  return {
    key: [...pathKeys.path(storageID, path), "description"],
    send: async (description) => {
      const result = await updatePath(storageID, path, { description });
      void applyPathWrite(queryClient, storageID, result);
    },
  };
}

/**
 * DescriptionField displays a description as body text, with one Edit (a pencil) where the person
 * may change it, or "+ Add description" while there is none; either swaps the text for a textarea
 * with Cancel and Save beneath it. With `heading` it is a record section, titled, its pencil at
 * the head's end; without, its pencil follows the text. With `save` it edits the caller's
 * description instead of a path's. With `clamp` a long description shows its first four lines,
 * and "more" shows the rest. `byline`, where the description shows, stands under it and says
 * where it came from (DescriptionByline).
 */
export function DescriptionField(props: {
  byline?: ReactNode;
  canEdit: boolean;
  /** clamp shows a long description's first lines, four or the number given, until "more". */
  clamp?: boolean | 3;
  description?: string | null;
  heading?: boolean;
  placeholder?: string;
} & SaveTarget<string | null>) {
  const { byline, canEdit, clamp, description, heading, placeholder = "What is this path for?" } = props;
  const clamped = useClamp(Boolean(clamp && description), { lines: clamp === 3 ? 3 : 4, name: "the description" });
  const queryClient = useQueryClient();
  const write = props.save !== undefined ? props.save : descriptionSave(queryClient, props.storageID, props.path);
  const edit = useEditSwitch(canEdit, write.key);
  const headingID = useId();
  const text = description && <p className="description-static"><span className={clamped.className} id={clamped.id} ref={clamped.ref}>{description}</span></p>;

  return <section aria-label={heading ? undefined : "Description"} aria-labelledby={heading ? headingID : undefined} className="description-field" data-reveal data-section="description">
    {heading && <div className="record-section-head">
      <h3 id={headingID}>Description</h3>
      {description && edit.edit("Edit description")}
    </div>}
    {edit.editing
      ? <DescriptionEditor description={description} onClose={edit.close} placeholder={placeholder} write={write} />
      : text
      ? <>
        {heading ? text : <div className="description-line">{text}{edit.edit("Edit description")}</div>}
        {clamped.toggle}
        {byline}
      </>
      : canEdit ? edit.add("+ Add description") : <p className="secondary">No description.</p>}
  </section>;
}

/**
 * DescriptionEditor edits a description in a textarea: Enter or Save writes it, and an empty one
 * removes it, since the contract refuses an empty string; Escape or Cancel closes it unsaved.
 * Neither closes it while its save is pending.
 */
function DescriptionEditor({ description, onClose, placeholder, write }: {
  description?: string | null;
  onClose(): void;
  placeholder: string;
  write: Save<string | null>;
}) {
  const errorID = useId();
  const [value, setValue] = useState(description ?? "");
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const mutationKey = [...write.key];
  const pending = useIsMutating({ mutationKey }) > 0;
  const mutation = useMutation({ mutationKey, mutationFn: (next: string) => write.send(next === "" ? null : next), onSuccess: onClose });

  // Restore focus only after React has enabled the failed editor again.
  useEffect(() => {
    if (mutation.isError && !pending) inputRef.current?.focus();
  }, [mutation.isError, pending]);
  // A refusal the page has explained in its own place is not said here again.
  const failed = ownError(mutation.error);
  const placed = useRef(false);

  function cancel() {
    if (!pending) onClose();
  }

  function save() {
    if (pending) return;

    const next = value.trim();
    if (next === (description ?? "")) cancel();
    else mutation.mutate(next);
  }

  return <div onKeyDown={(event) => {
    if (event.key !== "Escape") return;

    // The editor, its actions included, owns Escape, so a surrounding sheet stays open.
    event.preventDefault();
    event.stopPropagation();
    cancel();
  }}>
    <Textarea
      aria-label="Description"
      aria-invalid={Boolean(failed) || undefined}
      aria-describedby={failed ? errorID : undefined}
      autoFocus
      // The editor opens ready to add to what is written: the caret at its end.
      onFocus={(event) => { if (!placed.current) { placed.current = true; event.currentTarget.setSelectionRange(event.currentTarget.value.length, event.currentTarget.value.length); } }}
      className="description-input"
      disabled={pending}
      ref={inputRef}
      rows={1}
      placeholder={placeholder}
      value={value}
      onChange={(event) => setValue(event.target.value)}
      onKeyDown={(event) => {
        if (event.key === "Enter" && !event.shiftKey) {
          event.preventDefault();
          save();
        }
      }}
    />
    {failed && <Notice id={errorID} kind="error">{sentence(failed.message)}</Notice>}
    <EditorActions busy={pending} canSave cancelLabel="Cancel description edit" onCancel={cancel} onSave={save} saveLabel="Save description" />
  </div>;
}

/**
 * useClamp clamps a text to two lines while `enabled`, or to `lines`, and offers "more" only
 * when the text does not fit them; "less" clamps it again. `more` and `less` replace those words,
 * and `name` adds what the button shows to its accessible name. The text takes `id`, which the
 * button controls.
 */
export function useClamp(enabled: boolean, { lines = 2, less = "less", more = "more", name }: { lines?: 2 | 3 | 4; less?: string; more?: string; name?: string } = {}) {
  const ref = useRef<HTMLSpanElement>(null);
  const id = useId();
  const [expanded, setExpanded] = useState(false);
  const [overflows, setOverflows] = useState(false);

  useLayoutEffect(() => {
    const text = ref.current;
    if (!enabled || expanded || !text) return;

    const measure = () => setOverflows(text.scrollHeight > text.clientHeight + 1);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(text);
    return () => observer.disconnect();
  }, [enabled, expanded]);

  const word = expanded ? less : more;
  return {
    className: enabled && !expanded ? `description-text description-clamped clamp-${lines}` : "description-text",
    id,
    ref,
    toggle: enabled && (overflows || expanded) && <button type="button" className="description-more" aria-controls={id} aria-expanded={expanded} aria-label={name ? `${word} for ${name}` : undefined} onClick={() => setExpanded((open) => !open)}>{word}</button>,
  };
}
