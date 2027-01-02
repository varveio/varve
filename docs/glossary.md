# Glossary

The words Varve uses, one line each.
The two contracts define every term: the command line in
[`api/v1/cli/`](../api/v1/cli/), the operations and fields in
[`api/v1/openapi/`](../api/v1/openapi/). The last column names where.
When this page and a contract disagree, the contract is right.

## Storage and the record

| Term | One line | In the contract |
|---|---|---|
| **the record** | What Varve keeps: the machines, storage, cloud accounts and inventories added to it, and the paths registered in that storage with what was written about them and what the last refresh of each found. | `Record`, `getRecord` |
| **machine** | An environment in which the paths of its Filesystems are valid, possibly a container; not a host name and not hardware. It is not storage: it has no paths, and its description and tags are its own. | `Machine`, `varve machine` |
| **storage** | A Filesystem or a Bucket: a place whose paths can be registered. A machine and a cloud account are not storage. | [`Storage`](../api/v1/spec/api/schemas/Storage.md), `StorageKind`, `varve storage` |
| **Filesystem** | One mounted filesystem of a machine, added as storage. | `StorageKind` (`filesystem`) |
| **Bucket** | An S3 or S3-compatible bucket, a GCS bucket, an Azure Blob container or a Vercel Blob store, added as storage. | `StorageKind` (`bucket`) |
| **protocol** | How a Bucket or an HDFS Filesystem is read, which the scheme of its URI says: `s3`, `gcs`, `azure_blob`, `vercel_blob` or `hdfs`. It is no company: an `s3` Bucket may be at any S3-compatible endpoint. | [`Protocol`](../api/v1/openapi/components/schemas/Protocol.yaml), `listProtocols` |
| **option** | A value a Bucket is read with, such as its region or endpoint. Each protocol has its own. | [`BucketOptions`](../api/v1/spec/api/schemas/BucketOptions.md) |
| **pricing settings** | What only the estimated cost of a Bucket depends on, such as a GCS location. | [`PricingSettings`](../api/v1/openapi/components/schemas/PricingSettings.yaml) |
| **reader** | Who reads a Bucket or an HDFS Filesystem. `client`: the client that runs a command reads it, with its own credentials and network, and the server refuses to. `server`: only the server reads it. A disk has no reader: its machine reads it. An import-only Filesystem has none either. | [`Storage.reader`](../api/v1/spec/api/schemas/Storage.md#reader), `--reader` |
| **cloud account** | The level a provider bills and grants access by: an AWS account, a Google Cloud project or an Azure subscription. Buckets say which one they belong to. It is not storage, has no paths and holds no credential. Always "cloud account", never "account" alone. | [`CloudAccount`](../api/v1/spec/api/schemas/CloudAccount.md), `varve cloud-account` |
| **storage account** | The Azure account a container is named within. It is not a cloud account; what is recorded of it is on each of its containers. | `Storage.uri`, `PricingSettings` |
| **slug** | The short handle a person types for a machine, a Bucket or a cloud account, and for a Filesystem that is given one. It can be changed; `slug:path` names one path. A Filesystem without one is named `machine:/path`. | [`Slug`](../api/v1/spec/api/schemas/Slug.md) |
| **ID** | A resource's identifier, which never changes: `mch_`, `fs_`, `bk_`, `ca_` or `inv_` and twenty characters. An analysis has one too, `ana_`, which only the server that makes it knows. A registered path has no ID: its storage and its path identify it. | `MachineID`, `StorageID`, `CloudAccountID`, `InventoryID` |
| **feature** | A name the server lists for something it can do. | [`Server.features`](../api/v1/spec/api/schemas/Server.md#features) |

## Paths

| Term | One line | In the contract |
|---|---|---|
| **path** | The address inside one storage; empty for the root. Also the ordinary word for what a command is given. | `Path.path` |
| **TARGET** | What a command is given to name one path of one storage: a path on this machine, a URI, or `slug:path`. | `api/v1/spec/cli/targets.md` |
| **registered path** | An address in one storage that the record keeps, registered by a person or automatically, with what was written about it and what Varve last measured there. The product's noun for what it keeps. The web UI's **Registered paths** tab lists them; `varve paths` and `Path` are the short handles. | `Path` |
| **register** | Put a path in the record. A path is registered when the record has it, and only then; writing a description, a tag or an attribute on a path not yet registered registers it. | `registerPath`, `varve register` |
| **automatic registration** | A Bucket folder that `varve inventory analyze` registered so that it has stored totals: by default every folder above a registered path, so that each folder on the way down to it answers from stored totals however many files it holds, and every folder of at least 1,000,000 objects, the most Varve reads one by one on request, so that every folder too large to read on request has stored totals. `--no-register-parents` and `--no-register-min-objects` turn either off, and `--register-min-objects N` takes another number. Commands hide it unless asked with `--include-automatic`: lists of registered paths leave it out, `show` and `relink` refuse it as they refuse a folder that is not registered, and `ls` does not mark it. `unregister` removes it, and a later analysis may register it again. Registering the folder, or writing a description, a tag or an attribute on it, makes it a manual registration (`manual`). | `Path.registration_method` (`object_count`, `parent`), `analyzeInventory` (`register_min_objects`, `register_parents`) |
| **unregister** | Take one path out of the record. The registered paths under it stay, and nothing in storage is touched. | `unregisterPath`, `varve unregister` |
| **root** | A storage's path `""`. Its description and tags are the storage's own. | [`Storage`](../api/v1/spec/api/schemas/Storage.md), `Path.path` |
| **description** | Free text about one path alone. | `Path.description` |
| **tag** | A `key=value` pair set on a path. It applies to every registered path under it that does not set the key itself. | `Tags`, `varve tag` |
| **direct tags** | The tags set on a path itself, as `varve tag` sets them. Effective tags add the inherited ones. | `Path.tags`, `direct:KEY:VALUE` in [`PathFilter.query`](../api/v1/spec/api/schemas/PathFilter.md#query), `find --direct-tag` |
| **effective tags** | Every tag that applies to a path: its direct tags, and for each other key the value of the nearest path above it that sets the key; `inherited_from` names that path. Nothing is inherited from a machine or a cloud account. | `Path.effective_tags`, `EffectiveTag` |
| **attribute** | A fact about one path, with a string, number or boolean value. Attributes are never inherited. | `Attributes`, `AttributeValue` |
| **nearest** | The first registered path on each branch below a path. | `listPaths` (`nearest`) |

## Reading storage

| Term | One line | In the contract |
|---|---|---|
| **refresh** | Measure a registered path and record what was found, read live or from the inventory in use. A live refresh can also give subtree figures for an unregistered folder or key prefix when it can update the inventory in use, leaving that path without a registration or observation. A write that registers a path also takes its first observation unless told otherwise. | `refreshPath`, `varve refresh` |
| **refresh plan** | What the server answers a client that begins a refresh of a path it reads itself: when the refresh began, the paths to read, an optional inventory base for a patch, and a token the client sends back to reserve a patch drop-off and complete the refresh. It completes once, within a day. | `beginPathRefresh`, `PathRefreshPlan`, `reserveDropOff`, `completePathRefresh` |
| **observation** | What the last refresh of a path found: when, from which source, its kind, coverage, `entry` and `subtree` facts, and exclusions. Null when the path was never refreshed. A refresh never changes what was written, and an edit never changes the observation. | [`Observation`](../api/v1/spec/api/schemas/Observation.md) |
| **kind** | What was found at a path. A Filesystem gives `absent`, `file`, `directory`, `symlink` or `other`; a Bucket gives `absent`, `object`, `prefix` or `object_and_prefix`. A symbolic link is reported and never followed. | `ObservedKind`, [`EntryKind`](../api/v1/spec/api/schemas/EntryKind.md) |
| **absent** | Nothing was at the path when it was last read. The registered path and what was written about it stay. | `ObservedKind` |
| **entry** | One file, folder or object at one address, as a listing shows it; an observation's `entry` holds the facts of that one address: its size, its space on disk and when it was modified. | `Entry`, `EntryFacts`, `listEntries` |
| **folder marker** | An empty object whose key ends in `/`, which tools such as Spark leave to stand for a folder. Varve counts it as a file, as the Bucket does, and `du` and `ls` say when `FILES` includes one. | `PathUsageFields.folder_markers`, `varve ls` (`marker`) |
| **subtree** | Everything at or under an address: the files counted, the sum of their sizes, space on disk, and the newest modification. The subtrees of nested paths overlap. | `SubtreeFacts` |
| **coverage** | `full` when everything was read; `truncated` when the read stopped early or left something out, and its figures are then a lower bound. Not the word for how much of a storage is registered; the Overview says "in the record". | `Coverage` |
| **exclusions** | How many entries a walk left out of a subtree's figures, by reason. | `Exclusions` |
| **live** | Read from storage now. With live listing on and no inventory in use, plain `ls`, `du` and `patterns` read directly from a reachable local disk or [supported Bucket](guide/see-sizes.md#buckets-you-can-read-live). Their `--live` flag also requests one live answer. These reads record nothing. | `Source` (`live`), `api/v1/spec/cli/the-inventory-first-and-live-by-name.md` |
| **inventory** | One listing of what a storage holds, kept as files, with an `inv_` ID. It was listed by the server, listed by a client that reads the storage, or made earlier and imported. Varve keeps its files in the record, or reads them in place. A live refresh of a folder or key prefix can write it into the inventory in use, when that inventory is `refreshable`, which keeps its ID. | `Inventory`, `varve inventory`, `refreshPath`, `commitInventory` |
| **inventory in use** | The selected listing for inventory reads of a storage. It can cover the whole storage or, for an imported listing, one folder or key prefix. | [`Storage.inventory_id`](../api/v1/spec/api/schemas/Storage.md#inventory_id), `varve inventory use` |
| **origin** | Who made an inventory's listing, and whether for this inventory: `server`, the server listed the storage; `client`, a client that reads the storage listed it; `imported`, the listing existed already. | [`Inventory.origin`](../api/v1/spec/api/schemas/Inventory.md#origin) |
| **files kept** | Where an inventory's files are: `in_record`, Varve's own copy; `in_place`, at a location that Varve only reads and never deletes. What came through a drop-off is always a copy. | [`Inventory.files_kept`](../api/v1/spec/api/schemas/Inventory.md#files_kept) |
| **import by address** | An import of a listing that stays where it is, in an object store. A server accepts one only from under the prefix its operator allows. | `CommitInventoryRequest.location`, `varve serve --allow-import-from` |
| **drop-off** | A temporary place where a client puts the files of one listing, for the server to check and record. It expires when it is not used. | [`reserveDropOff`](../api/v1/spec/api/reserveDropOff.md), `commitInventory` |
| **refreshable** | Whether a live refresh may write what it read into an inventory. True for a completed listing of a whole storage whose files are in the record. | [`Inventory.refreshable`](../api/v1/spec/api/schemas/Inventory.md#refreshable) |
| **handle** | The opaque string that names one drop-off to the server that issued it. Not a slug, which is a handle a person types. | `DropOff.handle` |
| **inventory analysis** | One run of `varve inventory analyze` over a Bucket's inventory in use, which reads it once, or twice with `--pattern-counts fresh`, and stores the totals and patterns of its root and registered paths. The Bucket is analyzed while they are of the inventory in use and the paths registered now. | `analyzeInventory`, [`InventoryAnalysis`](../api/v1/spec/api/analyzeInventory.md) |
| **stored totals** | What `varve inventory analyze` keeps for a Bucket's root and each registered path, from the inventory in use: the path's own objects, by storage class, and every object under it by size, age, extension, month, class and child folder. A usage report, Inside, Patterns and a grouped `find` answer from them, at any size, without reading the inventory. | `analyzeInventory`, [`InventoryAnalysis`](../api/v1/spec/api/analyzeInventory.md) |
| **pattern** | One row of what `varve patterns` and the Patterns view show: a repeating shape of the paths under a folder or key prefix, its varying parts as fields. It is inferred from the names and is not a glob to select with. An inventory analysis stores a path's patterns, its **stored patterns**, beside its stored totals. | `getPathPatterns`, `PathPatterns` |
| **direct tags, `direct` figures and `own` totals** | Three things kept apart. A path's direct tags are the tags set on it. A usage report's `direct` figures are the files whose parent folder is the path. Its `own` totals are the files whose nearest registered path this is. | `Path.tags`, `UsageFigures.direct`, `UsageRegisteredPath.own` |
| **find** | Query registered paths across storage. Plain `find` reads their recorded metadata and observations. Grouped totals also add the stored totals of a Bucket's inventory in use, and read a Filesystem's inventory in use. | `queryPaths`, `varve find` |
| **search** | `find` with words: each word must be in the path, the description, a tag value, or an attribute's key or string value. | `queryPaths`, `varve search` |

## The web UI's views

| Term | One line | In the contract |
|---|---|---|
| **Registered paths** (view) | The registered paths at and under a location, at every depth, as one list that can be searched, filtered and grouped. It reads the record, and for a Filesystem's grouped totals its inventory in use: a Bucket's grouped figures are the own totals an inventory analysis stored. | `queryPaths` |
| **Inside** (view) | The view every page opens on. What a storage holds at one folder or key prefix: its files and folders, one level at a time, registered or not, from the inventory in use or read live. A Bucket's objects are called files here. | `listEntries` |
| **Patterns** (view) | The answer of `varve patterns` for one folder or key prefix, laid out by the folders that hold each pattern, with the files no pattern matches. It needs an inventory in use. | `getPathPatterns` |
| **Overview** (view) | Totals and breakdowns of the files under a location, from the totals an inventory analysis stored for the root and each registered path of a Bucket, else from the inventory in use, and what the record says about them. Its panels open from one row each. Its search bar filters the files. Its **Tags by size** panel (by files, or cost, under those measures) splits them by tag value; a path's tags are in its Registered card. | `getUsage` |
| **Description** (column) | The column of Inside that says what the record holds for a row: its description, the bookmark that opens its Details, and how many registered paths it leads to. A listing with none of these has no Description column. | `listEntries` |
| **Registered** (card) | A path's own record on its page: its tags, attributes and refresh details. Its description and the paths its attributes name lead the page, under its title. It is a panel docked at the right of a wide window, which the **Registered** button above it shows and hides, else it sits above the views; a registered file's page is the card alone. On a path that is not registered it says so. | `getPath` |
| **Details** | The card a row of a list opens over the list, for a quick look: the same record as the Registered card, with **Open** for the path's page. Arrow keys step to the next row. | `getPath` |
| **Nested** (Registered paths) | Registered paths level by level: the nearest registered paths under the location, each opened in place to list its own. It needs no query, no grouping and the path order. Registered paths opens in place; Inside walks. | `listPaths` (`nearest_descendants`) |
| **saved view** | A named query kept on a storage's root as the attribute `ui.view.<slug>`: a title, the address of a view of the storage's page, and optionally a note and a one-line answer. Everyone who opens the storage sees its saved views, above its root's listing and in the **Views** menu. | `Attributes` |
| **featured keys** | The tag keys a storage lists first, in the owner's order, wherever keys are listed. Kept as the root's attribute `ui.featured-tags`. | `Attributes` |
| **header attributes** | The attribute keys a storage's owner lists as a path's key facts, in order. A registered path's page, and its card in a list, show those it carries as one line under its figures, the first leading. In the Registered panel their prefixes come first, and in each prefix those keys come first. A value that names a place is shown with the related paths instead. Kept as the root's attribute `ui.header-attributes`, a JSON array of keys; with none, a page has no facts line. | `Attributes` |

## Words Varve does not use

| Word | Use instead |
|---|---|
| `dataset` | registered path, or inventory for a listing |
| `storage root` | root |
| `stats` | `subtree` |
| `capability` | feature |
| `pin` | register, for a path; save, for a view (**saved view**) |
| `inventory handle` | inventory in use |
| `attached inventory` | inventory in use |
| `exact facts` | `entry` |
| `storage resource` | storage, or the resource's own name |
| `own tag` | direct tag |
| `**Browse**` | **Inside**, the view's name; "browse" as a verb is fine |
| `**Open location**` | **Open**, the first control of a row's **Details** |

Other words imply more than Varve records.

| Not used | Why |
|---|---|
| **catalog** or **index** for the record | They promise automatic discovery and completeness. The record holds what was registered. |
| **scan** | It suggests a walk of everything. A refresh measures the paths it is asked to. |
| **fresh**, **aging**, **stale** | A label needs a threshold nobody has set. Varve shows when a path was refreshed and leaves the judgment to the reader. |
| **backup**, **sync**, **versioning** | Varve keeps a record of where data is. It does not copy data or keep it. |
