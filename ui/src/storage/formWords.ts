import type { Protocol } from "../api/v1/protocols";
import { APIFailure } from "../api/v1/request";

/** FIELD_LABELS are the Add storage form's words for the request members it sends. */
const FIELD_LABELS: Record<string, string> = {
  anonymous: "Read without credentials",
  "filesystem.path": "Folder path",
  slug: "Slug",
  uri: "The address",
};

/**
 * inFormWords is a failure whose message begins with the request member it is about, such as
 * `"uri" must be s3://BUCKET`, with the form's label in place of that member. Any other failure,
 * or a member the form does not ask for, is as the server sent it.
 */
export function inFormWords(error: Error, protocol?: Protocol) {
  const field = error instanceof APIFailure ? error.body.details?.field : undefined;
  if (!(error instanceof APIFailure) || typeof field !== "string" || !error.message.startsWith(`"${field}" `)) return error;

  const label = FIELD_LABELS[field] ?? protocol?.options.find(({ name }) => field === `options.${name}`)?.label;
  return label ? new APIFailure({ ...error.body, message: label + error.message.slice(field.length + 2) }, error.status) : error;
}
