# resumeInventory: rules

Starts another attempt of an `interrupted` inventory in its folder, and
answers at once with the inventory, `pending` again with `attempt` one
higher, `finished_at` null and the same ID, and `changed: true`. No
answer of this operation has `changed: false`: an inventory that is not
`interrupted`, one that another call has resumed already among them, is
refused by check 2 and never answered unchanged.

The attempt reads a Bucket in the mode the inventory's `anonymous`
records, with credentials or without them. A change to [`Storage.anonymous`](schemas/Storage.md#anonymous)
since then applies to the next new inventory, not to this one.

The checks, in this order:

1. the inventory (`INVENTORY_NOT_FOUND`);
2. it must be `interrupted` and `resumable`; any other is
   refused with `INVENTORY_NOT_RESUMABLE`, whose `reason` is
   `status` when the inventory is not `interrupted`,
   `report_conversion` when the inventory is a managed report
   conversion (which cannot be resumed), `committed_listing` when a
   client committed its listing (commit it again: `commitInventory`), and
   `workspace_missing` when its folder is no longer there;
3. its storage must have no other inventory `pending`,
   `running` or `canceling` (`INVENTORY_ACTIVE`);
4. the storage must be one this server can list now, as
   `createInventory` checks it (`ON_OTHER_MACHINE`,
   `INVALID_REQUEST` with the reason `client_reader` for a Bucket whose
   `reader` is `client`, `STORAGE_UNREACHABLE`).
