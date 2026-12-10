import { Search, X } from "lucide-react";
import { type ClipboardEvent, type KeyboardEvent, type Ref, useEffect, useImperativeHandle, useLayoutEffect, useRef, useState } from "react";
import { useFirstLine } from "../lib/useFirstLine";
import type { APIFailure } from "../api/v1/request";
import { sentence } from "../lib/utils";
import { parseRecordSearch, parseSearch, tagsToOverview } from "../navigation";
import { tokenLabel, tokenParts, tokenStep } from "./pills";
import { BUILTINS, querySpans, queryReady, tokenizeQuery, utf16Offset, withoutToken, type QueryToken } from "./query";

/** QUERY_MAX is the longest query the server takes, `PathFilter.query`'s maxLength in code points. */
export const QUERY_MAX = 4096;

/** TYPING_PAUSE is how long typing must pause before a whole draft is applied. */
const TYPING_PAUSE = 250;

/** HINT_PAUSE is how long a draft that is not whole waits before the bar says Enter asks it. */
const HINT_PAUSE = 1000;

/** SINCE_LAST_VISIT is the pill of a `registered:>=` term from this browser's previous visit. */
const SINCE_LAST_VISIT = { key: "registered:", value: "since last visit" };

/**
 * Population is what a bar's query filters: registered paths, as Registered paths' `q`, or the
 * files of a usage report, as the Overview's `o.q`. Each names its bar, in a word that stays beside
 * the pills, offers its own example, and is the parameter a pasted link's query is read from.
 */
type Population = "paths" | "files";

const POPULATIONS = {
  paths: { clear: "Clear the search", label: "Search and filter paths", noun: "Paths", parameter: "q", placeholder: "Search, or filter as key:value size:>1GiB", short: "Search" },
  files: { clear: "Clear the filter", label: "Filter files", noun: "Files", parameter: "o.q", placeholder: "Filter files, as ext:bam file_size:>=1MiB modified:<now-90d", short: "Filter files" },
} as const;

/** message starts a message as a sentence, unless it starts with a field as a query writes it, as `path:` or `size`. */
function message(text: string) {
  const head = /^[@"]?([\w.-]+)(:?)/.exec(text);
  return head && (head[2] || BUILTINS.includes(head[1])) ? text : sentence(text);
}

/** QueryFault is the part of the applied query that was refused, in UTF-16 units of its text, and why. */
export type QueryFault = { start: number; end: number; message: string };

/**
 * queryFault is what is wrong with the applied query: the bar's own problem, which is never asked,
 * or the server's refusal. The server counts its span in characters of the text it was sent, the
 * bar in UTF-16 units, and its message loses the field it names (`filter.query`, or a usage
 * report's `query`) and the character it counts.
 */
export function queryFault(query: string, problem: QueryFault | undefined, failure: APIFailure | undefined): QueryFault | undefined {
  if (problem) return { ...problem, message: message(problem.message) };
  if (!failure) return undefined;
  const { start, end } = failure.body.details ?? {};
  const span = typeof start === "number" && typeof end === "number" && start >= 0 ? { start: utf16Offset(query, start), end: utf16Offset(query, end) } : { start: 0, end: query.length };
  return { ...span, message: message(failure.message.replace(/^(?:filter\.)?query:? /, "").replace(/ \(at character \d+\)$/, "")) };
}

/** QueryBarHandle lets the page focus the bar, or select part of its text. */
export type QueryBarHandle = { focus(): void; select(start: number, end: number): void };

/** pillKey names a token by its text and how many times that text came before, so a pill keeps its key when another goes. */
function pillKeys(query: string, tokens: QueryToken[]) {
  const seen = new Map<string, number>();
  return tokens.map((token) => {
    const text = query.slice(token.start, token.end);
    const count = seen.get(text) ?? 0;
    seen.set(text, count + 1);
    return `${text}\u0000${count}`;
  });
}

/** typingTarget says whether a key press goes to a field of its own, so `/` types there. */
function typingTarget(target: EventTarget | null) {
  return target instanceof HTMLElement && (target.isContentEditable || ["INPUT", "TEXTAREA", "SELECT"].includes(target.tagName));
}

/**
 * pastedQuery is what a paste puts in the bar: its text on one line, or, pasted into an empty bar,
 * a link's query of the bar's population; for the files a link to Registered paths gives its tag
 * terms. A link with no such query pastes as text.
 */
function pastedQuery(text: string, whole: boolean, parameter: "q" | "o.q") {
  const line = text.replace(/[\t\r\n]+/g, " ");
  if (!whole) return line;
  try {
    const url = new URL(line.trim());
    const search = parseRecordSearch(parseSearch(url.search));
    const query = parameter === "o.q" ? search["o.q"] ?? tagsToOverview({ q: search.q })["o.q"] : search.q;
    if (query) return query;
  } catch {
    // Not a link: the text is the query.
  }
  return line;
}

/**
 * QueryBar is the search bar, one box in two states. Away from it, the applied query is a line of
 * pills, one for each of its items: a pill opens the picker step that edits it, or the text with
 * the item selected, and its × removes it. Focused, or holding a refused query or a draft not yet
 * applied, the box is the query's text, drawn with its fields, values and operators apart.
 *
 * It owns its draft: a draft is applied once typing pauses and it is whole, so `env:` or an open
 * quote is not asked about while the value is still coming. Enter applies it as it stands, and
 * the page says what is wrong. Within one focus, every application after the first replaces the
 * address, so Back leaves the search in one step. Escape restores the applied query, or leaves
 * the bar; leaving applies a whole draft at once. `/` anywhere but in a field focuses it.
 */
export function QueryBar({ describedBy, editing, fault, onApply, onEditTerm, population = "paths", previousVisitAt, query, ref, short }: {
  /** The ID of the message about a refused query, when there is one. */
  describedBy?: string;
  /** Whether the picker step a pill opened is still open. */
  editing?: boolean;
  fault?: QueryFault;
  onApply(text: string, options: { replace: boolean }): void;
  /** Opens the picker step that edits a term, anchored to its pill; without it a pill selects its term in the text. */
  onEditTerm?(token: QueryToken, anchor: HTMLElement): void;
  /** What the query filters; registered paths by default. */
  population?: Population;
  /** This browser's previous visit, which a `registered:>=` term since then is named by. */
  previousVisitAt?: string;
  /** The applied query, the URL's `q` or `o.q`. */
  query: string;
  ref?: Ref<QueryBarHandle>;
  /** Below 768 px the field is too narrow for the full placeholder. */
  short: boolean;
}) {
  const words = POPULATIONS[population];
  const input = useRef<HTMLInputElement>(null);
  const backdrop = useRef<HTMLDivElement>(null);
  const pillLine = useRef<HTMLDivElement>(null);
  const [typed, setDraft] = useState(query);
  const [focused, setFocused] = useState(false);
  const [idle, setIdle] = useState(false);
  const [active, setActive] = useState(0);
  const [opened, setOpened] = useState<string>();
  const [refocus, setRefocus] = useState<number>();
  // The draft follows a query applied from elsewhere, Back and Forward among them, which is then
  // the last sent; one this bar applied is already its draft, and typing may have gone on since.
  // A pill new to the query is marked once.
  const { tokens } = tokenizeQuery(query);
  const keys = pillKeys(query, tokens);
  const [shown, setShown] = useState({ query, sent: query, fresh: new Set<string>() });
  const moved = query !== shown.query;
  const elsewhere = moved && query !== shown.sent;
  const draft = elsewhere ? query : typed;
  const before = moved && new Set(pillKeys(shown.query, tokenizeQuery(shown.query).tokens));
  const fresh = before ? new Set(keys.filter((key) => !before.has(key))) : shown.fresh;
  // What this render derived is kept before it is painted, so the next starts from it.
  useLayoutEffect(() => {
    if (!moved) return;
    setShown({ query, sent: elsewhere ? query : shown.sent, fresh });
    if (elsewhere) setDraft(query);
  }, [elsewhere, fresh, moved, query, shown.sent]);
  const timer = useRef<number | undefined>(undefined);
  const applied = useRef(0);
  const entered = useRef(false);
  const selection = useRef<[number, number] | undefined>(undefined);
  const latest = useRef(query);
  useEffect(() => {
    latest.current = query;
  }, [query]);
  useEffect(() => () => window.clearTimeout(timer.current), []);

  const text = focused || Boolean(fault) || draft !== query;
  const visible = useFirstLine(pillLine, tokens.length, `${text}\u0000${query}`);
  const hidden = tokens.length - visible;

  function focusInput(range?: [number, number]) {
    const field = input.current;
    if (!field) return;
    selection.current = range;
    if (document.activeElement === field) field.setSelectionRange(...(range ?? [field.value.length, field.value.length]));
    else field.focus();
  }

  useImperativeHandle(ref, () => ({ focus: () => focusInput(), select: (start, end) => focusInput([start, end]) }), []);

  // On focus the input holds the whole draft, with the caret at the end or the part asked for.
  useLayoutEffect(() => {
    const field = input.current;
    if (!focused || !field) return;
    field.setSelectionRange(...(selection.current ?? [field.value.length, field.value.length]));
    selection.current = undefined;
  }, [focused]);

  // A query refused after Enter has its fault selected, while the bar still holds it.
  useEffect(() => {
    const field = input.current;
    if (fault && entered.current && field && document.activeElement === field && field.value === query) field.setSelectionRange(fault.start, fault.end);
  }, [fault?.start, fault?.end, query]);

  // `/` focuses the bar from anywhere but a field of its own.
  useEffect(() => {
    const onKey = (event: globalThis.KeyboardEvent) => {
      if (event.key !== "/" || event.metaKey || event.ctrlKey || event.altKey || typingTarget(event.target)) return;
      event.preventDefault();
      focusInput();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);

  // After a pill is removed, focus moves to the one before it, or to the input.
  useEffect(() => {
    if (refocus === undefined) return;
    const pills = pillLine.current?.querySelectorAll<HTMLButtonElement>(".query-pill-body");
    if (pills?.length && refocus >= 0) pills[Math.min(refocus, pills.length - 1)].focus();
    else input.current?.focus();
    setRefocus(undefined);
  }, [refocus]);

  function cancel() {
    window.clearTimeout(timer.current);
    timer.current = undefined;
  }

  function apply(next: string) {
    cancel();
    setShown((current) => ({ ...current, sent: next }));
    onApply(next, { replace: applied.current > 0 });
    applied.current += 1;
  }

  function type(value: string) {
    setDraft(value);
    setIdle(false);
    entered.current = false;
    cancel();
    timer.current = window.setTimeout(() => {
      timer.current = queryReady(value) ? undefined : window.setTimeout(() => setIdle(true), HINT_PAUSE - TYPING_PAUSE);
      if (queryReady(value) && value !== latest.current) apply(value);
    }, TYPING_PAUSE);
  }

  function remove(index: number) {
    onApply(withoutToken(query, tokens[index]), { replace: false });
    setActive(Math.max(0, index - 1));
    setRefocus(index - 1);
  }

  function edit(index: number, anchor: HTMLElement) {
    const token = tokens[index];
    if (onEditTerm && tokenStep(token)) {
      setOpened(keys[index]);
      onEditTerm(token, anchor);
    } else focusInput([token.start, token.end]);
  }

  function pillKey(event: KeyboardEvent<HTMLDivElement>) {
    const move = event.key === "ArrowLeft" ? -1 : event.key === "ArrowRight" ? 1 : 0;
    if (move) {
      event.preventDefault();
      const next = Math.min(Math.max(active + move, 0), visible - 1);
      setActive(next);
      pillLine.current?.querySelectorAll<HTMLButtonElement>(".query-pill-body")[next]?.focus();
    } else if (event.key === "Backspace" || event.key === "Delete") {
      event.preventDefault();
      remove(active);
    }
  }

  function onPaste(event: ClipboardEvent<HTMLInputElement>) {
    const field = event.currentTarget;
    const pasted = event.clipboardData.getData("text");
    const whole = field.value === "" || (field.selectionStart === 0 && field.selectionEnd === field.value.length);
    const next = pastedQuery(pasted, whole, words.parameter);
    if (next === pasted) return;
    event.preventDefault();
    const start = whole ? 0 : field.selectionStart ?? field.value.length;
    const end = whole ? field.value.length : field.selectionEnd ?? start;
    const value = (field.value.slice(0, start) + next + field.value.slice(end)).slice(0, QUERY_MAX);
    type(value);
    requestAnimationFrame(() => field.setSelectionRange(start + next.length, start + next.length));
  }

  const spans = querySpans(draft);
  const ready = queryReady(draft);
  const hint = !text || ready || draft === query ? undefined : focused ? idle ? "enter" : undefined : "unapplied";
  const since = (token: QueryToken) => token.kind === "term" && token.field === "registered" && previousVisitAt !== undefined && token.match === `>=${previousVisitAt}`;

  return <div className="record-search" data-invalid={fault ? "" : undefined} data-state={text ? "text" : "pills"} data-testid="query-bar" onMouseDown={(event) => {
    // A press on the box, not on a pill or a button, puts the caret in the text.
    if (event.target === event.currentTarget || ["query-pills", "query-population"].some((name) => (event.target as HTMLElement).classList.contains(name))) {
      event.preventDefault();
      focusInput();
    }
  }}>
    <Search aria-hidden size={16} />
    <span aria-hidden className="query-population">{words.noun}</span>
    {!text && tokens.length > 0 && <div aria-label="Filters" className="query-pills" onKeyDown={pillKey} ref={pillLine} role="group">
      {tokens.map((token, index) => {
        const { key, value } = since(token) ? SINCE_LAST_VISIT : tokenParts(query, token);
        const label = since(token) ? `${key} ${value}` : tokenLabel(query, token);
        const beyond = index >= visible;
        return <span
          className="query-pill"
          data-editing={editing && opened === keys[index] ? "" : undefined}
          data-kind={token.kind}
          data-new={fresh.has(keys[index]) ? "" : undefined}
          data-testid="query-pill"
          inert={beyond || undefined}
          key={keys[index]}
          title={query.slice(token.start, token.end)}
        >
          <button aria-label={`Edit filter ${label}`} className="query-pill-body" onClick={(event) => edit(index, event.currentTarget.parentElement!)} onFocus={() => setActive(index)} tabIndex={index === Math.min(active, visible - 1) ? 0 : -1} type="button">
            {key && <span className="query-pill-key">{key}</span>}<span className="query-pill-value">{value}</span>
          </button>
          <button aria-label={`Remove filter ${label}`} className="query-pill-remove" onClick={() => remove(index)} tabIndex={-1} type="button"><X aria-hidden size={14} /></button>
        </span>;
      })}
    </div>}
    {!text && hidden > 0 && <button aria-label={`Show ${hidden} more filters`} className="query-pill query-pill-more" onClick={() => focusInput()} type="button">+{hidden}</button>}
    <div className="query-field" data-empty={!text && tokens.length > 0 ? "" : undefined}>
      {text && <div aria-hidden className="query-backdrop" ref={backdrop}>
        {spans.map((span, index) => {
          // The text between spans, spaces included, is drawn as is, so the backdrop lines up with the input.
          const gap = draft.slice(index ? spans[index - 1].end : 0, span.start);
          const cut = fault && span.start < fault.end && fault.start < span.end ? [span.start, Math.max(span.start, fault.start), Math.min(span.end, fault.end), span.end] : [span.start, span.end];
          return [gap, ...cut.slice(1).map((end, at) => end > cut[at] && <span className={`q-${span.part}${cut.length > 2 && at === 1 ? " q-fault" : ""}`} key={`${span.start}:${at}`}>{draft.slice(cut[at], end)}</span>)];
        })}
        {draft.slice(spans.at(-1)?.end ?? 0)}
        {fault && fault.start >= draft.length && <span className="q-fault">{" "}</span>}
      </div>}
      <input
        aria-describedby={describedBy}
        aria-invalid={fault ? true : undefined}
        aria-label={words.label}
        autoCapitalize="off"
        autoComplete="off"
        enterKeyHint="search"
        maxLength={QUERY_MAX}
        onBlur={() => {
          if (timer.current !== undefined && ready && draft !== latest.current) apply(draft);
          cancel();
          setFocused(false);
        }}
        onChange={(event) => type(event.target.value)}
        onFocus={() => {
          applied.current = 0;
          setFocused(true);
        }}
        onKeyDown={(event) => {
          if (event.key === "Enter") {
            event.preventDefault();
            entered.current = true;
            cancel();
            if (draft !== latest.current) apply(draft);
            else if (fault) event.currentTarget.setSelectionRange(fault.start, fault.end);
          } else if (event.key === "Escape") {
            event.preventDefault();
            cancel();
            if (draft !== latest.current) setDraft(latest.current);
            else if (tokens.length > 0 && !fault) {
              // Leaving the text keeps the keyboard's place: on the pill it was last on, where pills
              // show. With no pill to stand on, the keyboard stays in the bar.
              event.currentTarget.blur();
              setRefocus(Math.max(0, Math.min(active, visible - 1)));
            }
          } else if (event.key === "Backspace" && !text && tokens.length > 0) {
            // In pill state the empty input's Backspace steps back onto the last pill.
            event.preventDefault();
            setActive(visible - 1);
            pillLine.current?.querySelectorAll<HTMLButtonElement>(".query-pill-body")[visible - 1]?.focus();
          }
        }}
        onPaste={onPaste}
        onScroll={(event) => {
          if (backdrop.current) backdrop.current.scrollLeft = event.currentTarget.scrollLeft;
        }}
        placeholder={text || tokens.length === 0 ? short ? words.short : words.placeholder : undefined}
        ref={input}
        spellCheck={false}
        type="search"
        value={text ? draft : ""}
      />
    </div>
    <span aria-live="polite" className="query-slot">
      {hint === "enter" && <span className="query-hint" title="Press Enter to search">Enter ↵</span>}
      {hint === "unapplied" && <span className="query-hint">Not applied</span>}
      {(text ? draft : query) !== ""
        ? <button aria-label={words.clear} className="query-clear" onMouseDown={(event) => event.preventDefault()} onClick={() => {
          setDraft("");
          if (query !== "") apply("");
          focusInput();
        }} type="button"><X aria-hidden size={16} /></button>
        : !focused && <kbd className="query-key" title="Press / to search">/</kbd>}
    </span>
  </div>;
}
