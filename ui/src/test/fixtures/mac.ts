import type { Filesystem } from "../../storage/machines";

/**
 * A Mac fixture for browser tests: its boot Data volume, whose boot volume
 * group has the firmlinks /Applications, /Users, /Volumes and /usr/local; a volume at
 * /Volumes/Media; and one at /Applications/alice/ExampleVM.
 */
export const MAC = { id: "mch_44444444444444444440", name: "mac" };
export const MAC_DATA = "fs_00000000000000001000";
export const MAC_MEDIA = "fs_00000000000000002000";
export const MAC_EXAMPLE_VM = "fs_00000000000000003000";

/** macFilesystem is one Filesystem of the Mac at `path`, with its boot volume group when it has one. */
export function macFilesystem(id: string, path: string, group: Filesystem["boot_volume_group"] = null, slug: string | null = null): Filesystem {
  return { id, slug, locator: `file://${path}`, machine: MAC, marker_expected: false, boot_volume_group: group, live_listing: true, created_at: "2026-11-25T00:00:00Z", updated_at: "2026-11-25T00:00:00Z" };
}

export const MAC_GROUP: NonNullable<Filesystem["boot_volume_group"]> = {
  root: "/",
  firmlinks: [
    { machine_path: "/Applications", filesystem_path: "Applications" },
    { machine_path: "/Users", filesystem_path: "Users" },
    { machine_path: "/Volumes", filesystem_path: "Volumes" },
    { machine_path: "/usr/local", filesystem_path: "usr/local" },
  ],
};

export function macFilesystems(dataSlug: string | null = null): Filesystem[] {
  return [
    macFilesystem(MAC_DATA, "/System/Volumes/Data", MAC_GROUP, dataSlug),
    macFilesystem(MAC_MEDIA, "/Volumes/Media"),
    macFilesystem(MAC_EXAMPLE_VM, "/Applications/alice/ExampleVM"),
  ];
}
