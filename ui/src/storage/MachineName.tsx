import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useId, useState } from "react";
import { machineKeys, type RecordInfo, recordMachine, recordQuery, updateRecordMachine } from "../api/v1/machines";
import { storageKeys } from "../api/v1/storage";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";

/** NAME_REQUIRED is said beside the field when an add was refused because the machine has no name. */
const NAME_REQUIRED = "Give this machine a name to add its filesystems.";

/** MachineNameField is the record's own machine's name as the setup page shows and edits it. */
export type MachineNameField = ReturnType<typeof useNameField>;

/**
 * useRecordMachineName reads the record (`getRecord`) where `enabled`, the server advertising
 * `machine.name`, and keeps the name the person types (useNameField): the slug of its own
 * machine, or the slug it would be given while it has none.
 */
export function useRecordMachineName(enabled = true) {
  const record = useQuery({ ...recordQuery, enabled });
  const machine = recordMachine(record.data);
  const shown = record.data && !record.isError ? machine?.slug ?? record.data.default_machine_slug ?? "" : undefined;

  return useNameField(shown, machine !== null, record.isError);
}

/**
 * useNameField keeps the name the person types. The field starts as `shown`, the recorded name or
 * the name the server would give a machine not yet recorded; only a non-empty name that differs
 * from it is ever sent. A failed read hides the field, so it drops the draft: a name the person
 * cannot see is never sent.
 */
function useNameField(shown: string | undefined, exists: boolean, failed: boolean) {
  const queryClient = useQueryClient();
  const [draft, setDraft] = useState<string>();
  const [error, setError] = useState<string>();
  const [saving, setSaving] = useState(false);

  const changed = shown !== undefined && draft !== undefined && draft !== "" && draft !== shown;

  useEffect(() => {
    if (!failed) return;
    setDraft(undefined);
    setError(undefined);
  }, [failed]);

  // save sends a changed name and reports whether the page may go on; a refused name is
  // shown beside the field.
  async function save(): Promise<boolean> {
    if (!changed || draft === undefined) return true;

    setSaving(true);
    try {
      const saved = await updateRecordMachine({ slug: draft });
      queryClient.setQueryData<RecordInfo>(machineKeys.record, (record) => record && { ...record, own_machine: saved });
      // Every Filesystem names its machine, and the sidebar lists machines by name; the old
      // reads of the machine stay until the sweep.
      void queryClient.invalidateQueries({ queryKey: machineKeys.all });
      void queryClient.invalidateQueries({ queryKey: storageKeys.all });
      setDraft(undefined);
      setError(undefined);
      return true;
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : "The name was not saved.");
      return false;
    } finally {
      setSaving(false);
    }
  }

  return {
    available: shown !== undefined,
    changed,
    error,
    exists,
    /** The read of the machine failed, so the name cannot be shown. */
    failed,
    /** The name the server gives, recorded or not yet; never the person's unsaved draft. */
    recorded: shown ?? "",
    saving,
    value: draft ?? shown ?? "",
    edit(value: string) {
      setDraft(value);
      setError(undefined);
    },
    requireName() {
      setError(NAME_REQUIRED);
    },
    save,
  };
}

/**
 * MachineNameLine says what this machine is recorded as, editable while the person chooses
 * what to scan, and in a container not yet recorded asks for a name the person will recognise.
 * Under the guided first run's naming step (`guided`) the field is labelled *Machine name* and
 * the step says what the name is for.
 */
export function MachineNameLine({ container, editable, field, guided = false }: { container: boolean; editable: boolean; field: MachineNameField; guided?: boolean }) {
  const id = useId();
  if (!field.available) return null;

  const words = guided ? "Machine name" : field.exists ? "This machine is recorded as" : "This machine will be recorded as";
  return <div className="setup-machine">
    {editable
      ? <form className="setup-machine-row" onSubmit={(event) => {
        event.preventDefault();
        void field.save();
      }}>
        <label htmlFor={id}>{words}</label>
        <Input
          aria-describedby={field.error ? `${id}-error` : undefined}
          aria-invalid={Boolean(field.error) || undefined}
          autoComplete="off"
          className="setup-machine-input"
          id={id}
          onChange={(event) => field.edit(event.target.value)}
          spellCheck={false}
          value={field.value}
        />
        {field.changed && <Button disabled={field.saving} type="submit" variant="outline">Save</Button>}
      </form>
      : <p>{words} <strong className="font-medium">{field.recorded}</strong></p>}
    {field.error && <p className="notice notice-error" id={`${id}-error`} role="alert">{field.error}</p>}
    {container && !field.exists && !guided && <p className="secondary">A container's own host name is not one you will recognize, so give it a name you will.</p>}
  </div>;
}
