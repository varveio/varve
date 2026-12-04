import type { Attributes, Child, PathRow, Stats, Tags } from "../../../explorer/legacyRows";
import type { Filesystem } from "../../../storage/machines";

/*
 * The fixture record answers the old routes in the old wire shapes, which the generated types
 * of the old contract described. These are those shapes, as far as the fixtures use them.
 */

type Page<T> = { items: T[]; total: number; next_cursor: string | null };

type Bucket = { id: string; slug: string; name: string; provider: "s3" | "gcs" | "azblob"; [member: string]: unknown };

type FacetValue = {
  value: string | null;
  registered_count: number;
  stats: Stats;
  truncated_count: number;
  unobserved_count: number;
  oldest_observed_at: string | null;
  newest_observed_at: string | null;
};

/** components holds the old wire shapes by their old schema names. */
export type components = {
  schemas: {
    BucketPage: Page<Bucket>;
    Capabilities: { api_version: string; implementation: { name: string; version: string; commit: string }; capabilities: string[] };
    Child: Child;
    ChildrenResponse: { items: Child[]; total: number | null; next_cursor: string | null; [member: string]: unknown };
    FacetValue: FacetValue;
    FilesystemPage: Page<Filesystem>;
    MetadataMutationResponse: {
      storage_id: string;
      changed: boolean;
      path: string;
      registered: boolean;
      registered_at: string | null;
      description: string | null;
      attributes: Attributes;
      tags: Tags;
    };
    PathRow: PathRow;
    RecordMachine: { id: string | null; name: string | null; default_name?: string };
    StorageQueryResult: Page<PathRow> & { facets?: Record<string, FacetValue[]>; facet_metadata?: Record<string, { total_values: number }> };
    TagKeyListResponse: { items: { key: string; [member: string]: unknown }[] };
  };
};
