import { queryOptions } from "@tanstack/react-query";
import type { components } from "../v1.gen";
import { every, get, patch, route } from "./request";

/** RecordInfo is where the record is kept and its own machine (`getRecord`). */
export type RecordInfo = components["schemas"]["Record"];

export type Machine = components["schemas"]["Machine"];

/** machineKeys are the query keys of the record's and its machines' reads; `all` is the prefix of every one. */
export const machineKeys = {
  all: ["v1", "machines"] as const,
  record: ["v1", "machines", "record"] as const,
  list: ["v1", "machines", "list"] as const,
  one: (machine: string) => ["v1", "machines", "one", machine] as const,
  /** mounts is one generation of a read of this machine's mounts, which no other generation shares. */
  mounts: (all: boolean, generation: number) => ["v1", "machines", "mounts", all, generation] as const,
};

export async function getRecord(signal?: AbortSignal) {
  return get<RecordInfo>(route`/record`, undefined, signal);
}

/** listMachines reads every machine of the record, in slug order. */
export async function listMachines(signal?: AbortSignal) {
  return every<Machine>(route`/machines`, {}, signal);
}

/** getMachine reads one machine by its slug or ID. */
export async function getMachine(machine: string, signal?: AbortSignal) {
  return get<Machine>(route`/machines/${machine}`, undefined, signal);
}

export const recordQuery = queryOptions({ queryKey: machineKeys.record, queryFn: ({ signal }) => getRecord(signal) });

export const machineListQuery = queryOptions({ queryKey: machineKeys.list, queryFn: ({ signal }) => listMachines(signal) });

export const machineQuery = (machine: string) => queryOptions({ queryKey: machineKeys.one(machine), queryFn: ({ signal }) => getMachine(machine, signal) });

/** recordMachine is the record's own machine, or null until it exists. */
export function recordMachine(record: RecordInfo | undefined): Machine | null {
  return record ? record.own_machine : null;
}

/** MountReport is the mounts of the machine the server runs on, as its mount table lists them now. */
export type MountReport = components["schemas"]["MountReport"];

export type Mount = components["schemas"]["Mount"];

/**
 * listMachineMounts reads the mounts of the record's own machine, `-`, which works before the
 * record has one; `all` adds the mounts it would hide.
 */
export async function listMachineMounts(all: boolean, signal?: AbortSignal) {
  return get<MountReport>(route`/machines/${"-"}/mounts`, all ? { all: true } : undefined, signal);
}

/** MachinePatch is an edit of a machine's slug, description and tags, as a JSON Merge Patch. */
export type MachinePatch = components["schemas"]["MachinePatch"];

/** updateRecordMachine edits the record's own machine, creating it when the record has none. */
export async function updateRecordMachine(edit: MachinePatch) {
  return patch<Machine>(route`/record/machine`, edit);
}
