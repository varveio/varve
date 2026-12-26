# Pricing a Bucket measurement

Keep the listed length, billable bytes and estimated amount separate. A small object
can cost more per listed byte than a large object in the same class.

An object can have a length and no price. The usage tally therefore applies size rules
per object, and pricing adds exact amounts per class.
[Class tally](../../internal/usage/classes.go) ·
[Cost aggregation](../../internal/explore/usage_cost.go)

## Select the price line

`BucketPrices` passes the Bucket settings to `objprice.Lookup` for both
live and inventory reads. A recorded Bucket supplies its stored settings.
A one-shot read uses its S3 listing region or publicly readable GCS placement.
The cards are embedded in the executable.

Their fetch dates are independent of the listing date. A pricing change should keep the
card's source, fetch date, unit, dimensions and notice together.
[Rate cards](../../internal/objprice/rates/) ·
[TestNoticeNamesEachCardsFetchDate](../../internal/objprice/objprice_test.go)

| Bucket setting | Selection and assumption | Guard |
|---|---|---|
| Amazon S3 | Use the listing region and object class, at the first volume tier. A single inventory cannot establish account-wide discounts. | [TestStoragePricesUsesZeroBand](../../internal/objprice/s3gen/main_test.go) |
| S3-compatible endpoint | Match the host against the embedded endpoint cards for Backblaze B2, Cloudflare R2 and Tigris. An unmatched endpoint uses assumed S3 us-east-1 prices regardless of signing region. | [TestEmbeddedEndpointPrices](../../internal/objprice/hosts_test.go) · [TestS3CompatibleEndpointIsAssumedAtUSEast1](../../internal/objprice/objprice_test.go) |
| Google Cloud Storage | Select by location type, location and class. A predefined dual-region has its own row. For a configurable pair add the two dual-region rates only for classes present in both. | [TestBuildSelectsFirstTierStoragePrices](../../internal/objprice/gcsgen/main_test.go) · [TestGCSDualRegionSumsUnequalShares](../../internal/objprice/gcs_test.go) |
| Azure Blob Storage | Select by region, account kind, namespace, redundancy and tier. The namespace is what the account told the listing; unknown is assumed flat. An account-wide pricing edit copies the patched container's settings to its peers in one transaction. | [TestBuildFollowsPagesAndKeepsFirstBandTiers](../../internal/objprice/azuregen/main_test.go) · [TestAzurePricesTiersAtItsAccountSettings](../../internal/objprice/azure_test.go) · [Account write](../../internal/sqlite/resources.go) |

## Sum the priced objects

Use the card minimum on each sized object before summing bytes. For S3 Standard-IA, One
Zone-IA and Glacier Instant Retrieval that minimum is 128 KiB.

Count an object at minimum only when its length falls strictly below the minimum and
its class is priced. Applying the floor after summing a folder underprices small files.
[TestComputeBillsEachObjectAtLeastItsClassMinimum](../../internal/usage/usage_test.go)

Archive overhead has its own rate. A 1,000-byte S3 Glacier Flexible Retrieval object
contributes 33,768 bytes at the Glacier rate and 8,192 at Standard.

If a required overhead rate is missing, the whole object is unpriced. The same split of
32 KiB and 8 KiB applies to Deep Archive.
[TestArchiveAddsPerObjectOverhead](../../internal/objprice/objprice_test.go)

An unsized object counts as unpriced even when its class has a rate.

A missing class or price line leaves sized objects unpriced too. Add known unpriced
lengths. Return null for unpriced bytes when there are unpriced objects and none has a
known length.

Keep any priced part of the sum. An empty set with a price line is a measured zero. An
unsupported protocol has no estimate.
[EstimatedStorageCost schema](../../api/v1/openapi/components/schemas/EstimatedStorageCost.yaml) ·
[EstimatedStorageCost rules](../../api/v1/spec/api/schemas/EstimatedStorageCost.md) ·
[TestUnsizedObjectsAreUnpriced](../../internal/explore/usage_cost_unsized_test.go) ·
[TestPlusKeepsAPartialSumPriced](../../internal/objprice/objprice_test.go) ·
[Wire conversion](../../internal/server/usage_cost.go)

## Round each completed sum

`Estimate.Plus` sums rational amounts and checks count overflow. Grouped inventory
figures also price exclusive shares before adding them. Round each final amount once to
six places, halves away from zero.

Billable bytes and unpriced counts reconcile exactly across a partition. Independently
rounded dollar amounts can differ in their last place.
[Estimate arithmetic](../../internal/objprice/objprice.go) ·
[Group aggregation](../../internal/explore/group.go)

A lower bound displayed as whole dollars must allow for upward rounding on the wire.
Even `1.000000` can represent less than a dollar.

The adaptive `du` view accounts for accumulated rounding when folding rows. The browser
computes shares from wire amounts, so two tiny folders can each appear to hold more
than half the cost. It leaves the combined cost of several folded folders unknown.
[CLI folded cost](../../internal/cli/du_view.go) ·
[Browser folder table](../../ui/src/overview/StorageOverview.tsx) ·
[TestCostLowerBoundNeverAbovePriced](../../internal/cli/cost_test.go) ·
[Browser cost tests](../../ui/src/overview/cost.test.tsx)

Keep the CLI and browser qualifications consistent. In particular, the
Intelligent-Tiering class hides the actual tier. The clients price it at Frequent
Access and infer eligibility for the tier note from average object size, which can hide
a large object among small ones.

The estimate omits monitoring, hidden archive-tier and Azure archived-blob metadata charges. The
[cost output rules](../../api/v1/spec/cli/output-cost.md) own the marks, whole-dollar
labels and omitted columns. For coverage beyond the listing, see
[cost assumptions](../concepts/cost-estimates.md).
[TestDuCostNotes, TestFindGroupCostLabels and TestTieringNoteOneObjectTruncated](../../internal/cli/cost_test.go)
