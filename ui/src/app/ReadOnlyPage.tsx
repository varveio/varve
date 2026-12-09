import { useQuery } from "@tanstack/react-query";
import type { ComponentType } from "react";
import { recordQuery } from "../api/v1/machines";
import { LocationLink } from "../components/LocationLink";
import { Button } from "../components/ui/button";
import { LoadingRegion } from "../components/ui/region";
import { AppError } from "./App";
import { useServerAccess } from "./access";

/** ReadOnlyPage stands in, on a read-only server, for a page that would change the record. */
export function ReadOnlyPage() {
  return <section aria-labelledby="read-only-title" className="flex flex-col gap-1">
    <h1 className="page-title" id="read-only-title">This server is read-only</h1>
    <p className="secondary text-sm">Nothing here can be changed. <LocationLink href="/">Open the record</LocationLink></p>
  </section>;
}

/**
 * unlessReadOnly is `Page` once the record's read says the server writes, and ReadOnlyPage once it
 * says the server is read-only. A failed read is said, with a button that reads it again: `Page`
 * would read the record itself and so start the failed read over.
 */
export function unlessReadOnly(Page: ComponentType) {
  return function WritePage() {
    const access = useServerAccess();
    if (access === "writes") return <Page />;
    if (access === "read-only") return <ReadOnlyPage />;
    return access === "failed" ? <RecordFailure /> : <LoadingRegion label="Loading" />;
  };
}

/** RecordFailure is the record's failed read, with a button that reads it again. */
function RecordFailure() {
  // It observes the read without starting it: a new observer of a failed read would read again.
  const record = useQuery({ ...recordQuery, enabled: false });
  return <div className="flex flex-wrap items-center gap-2">
    <AppError action="Reading the record" error={record.error} />
    <Button onClick={() => void record.refetch()} variant="ghost">Try again</Button>
  </div>;
}
