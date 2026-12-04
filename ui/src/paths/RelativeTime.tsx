import { Hint } from "../components/ui/hint";

type RelativeTimeProps = { value: string };

/** exactTime renders a timestamp as its exact local date and time, or undefined when it does not parse. */
export function exactTime(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.valueOf()) ? undefined : absoluteTimestamp(date);
}

function absoluteTimestamp(date: Date) {
  return date.toLocaleString("en-US", {
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    month: "short",
    second: "2-digit",
    year: "numeric",
  });
}

/** relativeTime renders a timestamp as its compact age, such as "3d ago", or the raw value when it does not parse. */
export function relativeTime(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.valueOf()) ? value : relativeTimestamp(date);
}

function relativeTimestamp(date: Date) {
  const age = ageOf(date);
  return age === "<1m" ? "just now" : `${age} ago`;
}

/** compactAge renders the time since a timestamp as a short age such as 3d or 2mo, or the raw value when it does not parse. */
export function compactAge(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.valueOf()) ? value : ageOf(date);
}

/** ageOf is the one age ladder: it counts months until a whole year, so no age reads 0y. */
function ageOf(date: Date) {
  const elapsed = Math.max(0, Date.now() - date.valueOf());
  const minutes = Math.floor(elapsed / 60_000);
  const hours = Math.floor(elapsed / 3_600_000);
  const days = Math.floor(elapsed / 86_400_000);

  if (minutes < 1) return "<1m";
  if (minutes < 60) return `${minutes}m`;
  if (hours < 24) return `${hours}h`;
  if (days < 14) return `${days}d`;
  if (days < 60) return `${Math.floor(days / 7)}w`;
  if (days < 365) return `${Math.floor(days / 30)}mo`;

  return `${Math.floor(days / 365)}y`;
}

/** RelativeTime renders a valid API timestamp compactly while retaining its exact local time. */
export function RelativeTime({ value }: RelativeTimeProps) {
  const date = new Date(value);

  if (Number.isNaN(date.valueOf())) return <span title={value}>{value}</span>;

  return <Hint title={absoluteTimestamp(date)}><time dateTime={value} aria-label={`${relativeTimestamp(date)}, ${absoluteTimestamp(date)}`}>{relativeTimestamp(date)}</time></Hint>;
}

/**
 * ExactTime renders a timestamp as its readable local date and time, with the raw RFC 3339
 * value in mono on hover and as the copied text.
 */
export function ExactTime({ value }: RelativeTimeProps) {
  const readable = exactTime(value);
  if (!readable) return <code>{value}</code>;

  return <Hint title={<code>{value}</code>}>
    <time
      className="exact-time"
      dateTime={value}
      onCopy={(event) => {
        // Only a copy wholly inside this time is replaced; a wider selection copies as shown.
        const selection = window.getSelection();
        if (!selection || !event.currentTarget.contains(selection.anchorNode) || !event.currentTarget.contains(selection.focusNode)) return;

        event.preventDefault();
        event.clipboardData.setData("text/plain", value);
      }}
    >{readable}</time>
  </Hint>;
}
