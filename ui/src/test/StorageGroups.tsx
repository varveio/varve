import { useQuery } from "@tanstack/react-query";
import { machineListQuery } from "../api/v1/machines";
import { storageListQuery, storageSettings } from "../api/v1/storage";
import { useRecordMachine } from "../storage/machines";

/**
 * StorageGroups shows the cached Filesystems grouped by machine, as the Machine filter groups them:
 * one list per machine, the record's own labelled `name (this machine)`, holding each member's ID.
 */
export function StorageGroups() {
  const storage = useQuery(storageListQuery);
  const machines = useQuery(machineListQuery);
  const own = useRecordMachine();
  if (own.pending || !storage.data || !machines.data) return null;

  return <>
    {machines.data.map((machine) => {
      const members = storage.data.filter((item) => storageSettings(item, "filesystem")?.machine_id === machine.id);
      if (members.length === 0) return null;
      return <ul aria-label={machine.id === own.machine?.id ? `${machine.slug} (this machine)` : machine.slug} key={machine.id}>
        {members.map((item) => <li key={item.id}>{item.id}</li>)}
      </ul>;
    })}
  </>;
}
