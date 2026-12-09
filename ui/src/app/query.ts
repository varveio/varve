import { QueryClient } from "@tanstack/react-query";
import { machineKeys } from "../api/v1/machines";
import { APIFailure, whenRefusedReadOnly } from "../api/v1/request";
import { reportRefusedSave } from "./RefusedSave";

/** tooMany says a failure is a 429: the request was sound, and asked too soon. */
function tooMany(error: unknown): error is APIFailure {
  return error instanceof APIFailure && error.status === 429;
}

/**
 * retryQuery retries a failed read up to three times, except a 4xx answer: the server has
 * judged the request itself, so asking again would only hold the spinner before the same error.
 * A 429 is the one 4xx that judges the moment and not the request, so it is asked again.
 */
export function retryQuery(failureCount: number, error: unknown) {
  if (!tooMany(error) && error instanceof APIFailure && error.status !== null && error.status >= 400 && error.status < 500) return false;
  return failureCount < 3;
}

/** RETRY_AFTER_LIMIT is the longest wait, in milliseconds, a 429's `Retry-After` is honoured for. */
const RETRY_AFTER_LIMIT = 10_000;

/**
 * retryDelay is how long a read waits before it is asked again: 1 s, 2 s, then 4 s, and never
 * more than 30 s. After a 429 it is the wait its `Retry-After` asked for, where it gave one, up to
 * RETRY_AFTER_LIMIT.
 */
export function retryDelay(failureCount: number, error: unknown) {
  const asked = tooMany(error) ? error.body.details.retry_after_seconds : undefined;
  if (typeof asked === "number") return Math.min(asked * 1000, RETRY_AFTER_LIMIT);
  return Math.min(1000 * 2 ** failureCount, 30_000);
}

/** queryClient owns the UI's shared API response cache. */
export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      refetchOnWindowFocus: false,
      retry: retryQuery,
      retryDelay,
      staleTime: 15_000,
    },
  },
});

// A server refused a request as read-only: the record's read says so again, and the pages follow it.
// This is the one place a refused write is explained (RefusedSave): no control handles it itself.
whenRefusedReadOnly((write) => {
  void queryClient.invalidateQueries({ queryKey: machineKeys.record });
  return write ? reportRefusedSave() : undefined;
});
