import { Search } from "lucide-react";
import { type RefObject, useEffect, useState } from "react";
import { Input } from "../components/ui/input";
import { queryReady } from "./query";

/** QUERY_MAX is the longest query the server takes, `PathFilter.query`'s maxLength in code points. */
export const QUERY_MAX = 4096;

const PLACEHOLDER = "Search, or filter as env:prod @task.exit-code:137 size:>1GiB";

/**
 * QueryBar is the search bar: a plain text field that always holds the whole query. A draft is
 * applied as it is typed once it is whole, so `env:` or an open quote is not asked about while
 * the value is still coming; Enter applies it as it stands, and the server says what is wrong.
 */
export function QueryBar({ describedBy, inputRef, invalid, onApply, query, short }: {
  /** The ID of the server's message about the applied query, when there is one. */
  describedBy?: string;
  inputRef: RefObject<HTMLInputElement | null>;
  invalid: boolean;
  /** onApply sets the URL's query; `typed` is true while a draft is applied as it is typed. */
  onApply(text: string, typed: boolean): void;
  query: string;
  /** Below 768 px the field is too narrow for the full placeholder. */
  short: boolean;
}) {
  const [draft, setDraft] = useState(query);
  useEffect(() => setDraft(query), [query]);

  return <div className="record-search">
    <Search aria-hidden size={16} />
    <Input
      aria-describedby={describedBy}
      aria-invalid={invalid || undefined}
      aria-label="Search and filter paths"
      autoCapitalize="off"
      autoComplete="off"
      enterKeyHint="search"
      maxLength={QUERY_MAX}
      onChange={(event) => {
        const value = event.target.value;
        setDraft(value);
        if (queryReady(value)) onApply(value, true);
      }}
      onKeyDown={(event) => {
        if (event.key !== "Enter") return;
        event.preventDefault();
        onApply(draft, false);
      }}
      placeholder={short ? "Search" : PLACEHOLDER}
      ref={inputRef}
      spellCheck={false}
      type="search"
      value={draft}
    />
  </div>;
}
