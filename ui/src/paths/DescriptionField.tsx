import { Pencil } from "lucide-react";
import { Notice } from "../components/ui/region";
import { Textarea } from "../components/ui/textarea";
import { type QueryClient, useIsMutating, useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { pathKeys, updatePath } from "../api/v1/paths";
import { EditorActions } from "./MetadataForm";
import { useReportOpenEditor } from "./openEditors";
import { applyPathWrite } from "./pathMetadataCache";
import { sentence } from "../lib/utils";

/**
 * Save is how an editor writes one edit: the key of its mutations, and the write, which resolves
 * once the server has confirmed it. The caller's write updates its own reads.
 */
export type Save<T> = { key: readonly unknown[]; send(edit: T): Promise<unknown> };

/**
 * SaveTarget is what an editor writes: a path of a storage, through `updatePath`, or the caller's
 * own `save`.
 */
export type SaveTarget<T> = { path: string; save?: undefined; storageID: string } | { path?: undefined; save: Save<T>; storageID?: undefined };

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
 * DescriptionField displays a path's direct description as body text and, when permitted,
 * edits it in the same box: the text becomes a textarea with Cancel and Save beneath it. With
 * `save` it edits the caller's description instead of a path's. With `clamp` a long description
 * shows its first two lines, and "more" shows the rest.
 */
export function DescriptionField(props: {
  canEdit: boolean;
  clamp?: boolean;
  description?: string | null;
  placeholder?: string;
} & SaveTarget<string | null>) {
  const { canEdit, clamp, description, placeholder = "What is this path for?" } = props;
  const clamped = useClamp(Boolean(clamp && description));
  const queryClient = useQueryClient();
  const write = props.save !== undefined ? props.save : descriptionSave(queryClient, props.storageID, props.path);
  const errorID = useId();
  const [editing, setEditing] = useState(false);
  useReportOpenEditor(editing);
  const [value, setValue] = useState("");
  const triggerRef = useRef<HTMLButtonElement>(null);
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const mutationKey = [...write.key];
  const pending = useIsMutating({ mutationKey }) > 0;
  const mutation = useMutation({
    mutationKey,
    // An empty description removes it: the contract refuses an empty string.
    mutationFn: (next: string) => write.send(next === "" ? null : next),
    onSuccess: () => {
      setEditing(false);
      window.setTimeout(() => triggerRef.current?.focus());
    },
  });

  // Restore focus only after React has enabled the failed editor again.
  useEffect(() => {
    if (editing && mutation.isError && !pending) inputRef.current?.focus();
  }, [editing, mutation.isError, pending]);

  useEffect(() => {
    mutation.reset();
    setEditing(false);
    setValue(description ?? "");
  }, [description, props.path]);

  function cancel() {
    if (pending) return;

    mutation.reset();
    setEditing(false);
    setValue(description ?? "");
    window.setTimeout(() => triggerRef.current?.focus());
  }

  function save() {
    if (pending) return;

    const next = value.trim();
    if (next === (description ?? "")) {
      cancel();
      return;
    }

    mutation.mutate(next);
  }

  const text = description
    ? <span className={clamped.className} ref={clamped.ref}>{description}</span>
    : <span className="secondary">{canEdit ? "Add a description" : "No description."}</span>;

  return <section aria-label="Description" className="description-field" data-clamp={clamp && !editing ? "" : undefined}>
    {editing ? <div onKeyDown={(event) => {
      if (event.key !== "Escape") return;

      // The editor, its actions included, owns Escape, so a surrounding sheet stays open.
      event.preventDefault();
      event.stopPropagation();
      cancel();
    }}>
      <Textarea
        aria-label="Description"
        aria-invalid={Boolean(mutation.error) || undefined}
        aria-describedby={mutation.error ? errorID : undefined}
        autoFocus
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
      {mutation.error && <Notice id={errorID} kind="error">{sentence(mutation.error.message)}</Notice>}
      <EditorActions busy={pending} canSave cancelLabel="Cancel description edit" onCancel={cancel} onSave={save} saveLabel="Save description" />
    </div> : canEdit ? <button
      type="button"
      ref={triggerRef}
      disabled={pending}
      aria-label={description ? "Edit description" : "Add description"}
      onClick={() => {
        mutation.reset();
        setValue(description ?? "");
        setEditing(true);
      }}
      className="description-trigger"
      data-empty={description ? undefined : ""}
    >
      {text}
      <Pencil aria-hidden className="description-pencil" />
    </button> : <p className="description-static">{text}</p>}
    {!editing && clamped.toggle}
  </section>;
}

/**
 * useClamp clamps a text to two lines while `enabled`, and offers "more" only when the text
 * does not fit them; "less" clamps it again.
 */
function useClamp(enabled: boolean) {
  const ref = useRef<HTMLSpanElement>(null);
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

  return {
    className: enabled && !expanded ? "description-text description-clamped" : "description-text",
    ref,
    toggle: enabled && (overflows || expanded) && <button type="button" className="description-more" aria-expanded={expanded} onClick={() => setExpanded((open) => !open)}>{expanded ? "less" : "more"}</button>,
  };
}
