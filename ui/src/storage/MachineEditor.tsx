import { useQueryClient } from "@tanstack/react-query";
import { type Machine, machineKeys, type MachinePatch } from "../api/v1/machines";
import { patch, route } from "../api/v1/request";
import { DescriptionField } from "../paths/DescriptionField";
import { TagChipRow } from "../components/TagChip";
import { type Save, useEditSwitch } from "../paths/MetadataForm";
import { TagsEditor } from "../paths/TagsField";

/** updateMachine edits one machine, named by its ID, as a JSON Merge Patch (`updateMachine`). */
async function updateMachine(id: string, edit: MachinePatch) {
  return patch<Machine>(route`/machines/${id}`, edit);
}

/**
 * useMachineSave writes one part of a machine, its description or its tags, through its ID. A
 * write the server confirms replaces the machine in its reads by slug and ID, and every read of
 * machines is read again, so the page shows what the server kept.
 */
function useMachineSave<Part extends "description" | "tags">(machine: Machine, part: Part): Save<Exclude<MachinePatch[Part], undefined>> {
  const queryClient = useQueryClient();

  return {
    key: [...machineKeys.one(machine.id), part],
    send: async (value) => {
      const updated = await updateMachine(machine.id, { [part]: value });
      queryClient.setQueryData(machineKeys.one(machine.id), updated);
      queryClient.setQueryData(machineKeys.one(machine.slug), updated);
      void queryClient.invalidateQueries({ queryKey: machineKeys.all });
    },
  };
}

/**
 * MachineDescription is the machine's own description in its header, edited in the same box as a
 * path's where `canEdit`. An empty description removes it, since the contract refuses an empty
 * string. Without one, a machine that cannot be edited shows nothing.
 */
export function MachineDescription({ canEdit, machine }: { canEdit: boolean; machine: Machine }) {
  const save = useMachineSave(machine, "description");
  if (!canEdit && !machine.description) return null;

  return <DescriptionField canEdit={canEdit} description={machine.description} placeholder="What is this machine for?" save={save} />;
}

/**
 * MachineTags is the machine's own tags in its header, as chips, with, where `canEdit`, one Edit
 * control (or "+ Add tag") that opens the same editor as a path's: Save sets one key and keeps the
 * form open for the next, and × removes one.
 */
export function MachineTags({ canEdit, machine }: { canEdit: boolean; machine: Machine }) {
  const save = useMachineSave(machine, "tags");
  const edit = useEditSwitch(canEdit, save.key);
  const effective = Object.fromEntries(Object.entries(machine.tags).map(([key, value]) => [key, { value, inherited_from: null }]));
  const entries = Object.entries(machine.tags).sort(([left], [right]) => left.localeCompare(right)).map(([key, value]) => ({ key, value, inherited: false, sourcePath: null }));

  return <section aria-label="Tags" className="machine-tags">
    {edit.editing
      ? <TagsEditor effective={effective} onClose={edit.close} write={save} />
      : entries.length > 0
      ? <div className="tag-row">
        <TagChipRow maxVisible={entries.length} tags={entries} />
        {edit.edit("Edit tags")}
      </div>
      : canEdit && edit.add("+ Add tag")}
  </section>;
}
