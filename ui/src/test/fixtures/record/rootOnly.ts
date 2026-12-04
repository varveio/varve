import { fixture, rootRow } from "./shared";

const record = fixture({ filesystemCount: 1, rows: [rootRow()] });

export const { capabilities, facetResponses, filesystems, queryResponse, storageQueryResponses, tagKeysResponse, buckets } = record;
