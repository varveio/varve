# varve storage remove: rules

The receipt reports which records were removed and which files remain.

## The removal details

Indent each detail two spaces under the receipt, in this order. Leave a detail out when there is none.

1. Print `N registered path(s)` from `path_count`.
2. Print `N inventory` or `N inventories` from `inventory_count`.
3. Print `left where it is: LOCATION` for each of `external_inventory_locations`.
4. Print `marker left at: PATH` from `marker_path` and the step `remove that file before adding the disk again`.
