import { useQueryClient } from "@tanstack/react-query";
import { type Machine, machineKeys, type MachinePatch } from "../api/v1/machines";
import { patch, route } from "../api/v1/request";
import { DescriptionField, type Save } from "../paths/DescriptionField";
import { TagsField } from "../paths/TagsField";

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
 * path's. An empty description removes it, since the contract refuses an empty string.
 */
export function MachineDescription({ machine }: { machine: Machine }) {
  const save = useMachineSave(machine, "description");

  return <DescriptionField canEdit description={machine.description} placeholder="What is this machine for?" save={save} />;
}

/**
 * MachineTags is the machine's own tags in its header, as badges, with "+ Add tag", edited as a
 * path's are: Save sets one key and keeps the form open for the next, and × removes one.
 */
export function MachineTags({ machine }: { machine: Machine }) {
  const save = useMachineSave(machine, "tags");
  const effective = Object.fromEntries(Object.entries(machine.tags).map(([key, value]) => [key, { value, inherited_from: null }]));

  return <TagsField canEdit effective={effective} save={save} />;
}
