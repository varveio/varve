import { APIFailure } from "../api/v1/request";
import { isSlug } from "../lib/slug";

/**
 * suggestedSlug is the slug to offer after adding a Bucket was refused with `SLUG_REQUIRED`: the
 * name tried in lowercase with each run of other characters made one `-`, when that is a valid
 * slug and differs from the name tried. It is null for any other failure, or when there is
 * nothing to suggest. A Filesystem needs no slug.
 */
export function suggestedSlug(error: unknown): string | null {
  if (!(error instanceof APIFailure) || error.code !== "SLUG_REQUIRED") return null;

  const { candidate } = error.body.details as { candidate?: unknown };
  if (typeof candidate !== "string") return null;

  const suggestion = candidate.toLowerCase().replace(/[^a-z0-9._-]+/g, "-");
  if (suggestion === candidate || !isSlug(suggestion)) return null;

  return suggestion;
}
