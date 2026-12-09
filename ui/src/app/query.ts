import { QueryClient } from "@tanstack/react-query";
import { machineKeys } from "../api/v1/machines";
import { APIFailure, whenRefusedReadOnly } from "../api/v1/request";
import { reportRefusedSave } from "./RefusedSave";

/**
 * retryQuery retries a failed read up to three times, except a 4xx answer: the server has
 * judged the request itself, so asking again would only hold the spinner before the same error.
 */
export function retryQuery(failureCount: number, error: unknown) {
  if (error instanceof APIFailure && error.status !== null && error.status >= 400 && error.status < 500) return false;
  return failureCount < 3;
}

/** queryClient owns the UI's shared API response cache. */
export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      refetchOnWindowFocus: false,
      retry: retryQuery,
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
