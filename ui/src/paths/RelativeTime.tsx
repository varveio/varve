import { Hint } from "../components/ui/hint";

type RelativeTimeProps = { value: string };

const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

/** utcMonth is a date's month in UTC, "Dec 2026". */
export function utcMonth(date: Date) {
  return `${MONTHS[date.getUTCMonth()]} ${date.getUTCFullYear()}`;
}

/** utcDate is an instant's day in UTC, "6 Dec 2026", or undefined when it does not parse. */
export function utcDate(value: string | Date) {
  const date = new Date(value);
  return Number.isNaN(date.valueOf()) ? undefined : `${date.getUTCDate()} ${utcMonth(date)}`;
}

/** utcTime is an instant as "6 Dec 2026, 19:25 UTC", or undefined when it does not parse. */
export function utcTime(value: string | Date) {
  const date = new Date(value);
  const clock = (part: number) => String(part).padStart(2, "0");
  return Number.isNaN(date.valueOf()) ? undefined : `${utcDate(date)}, ${clock(date.getUTCHours())}:${clock(date.getUTCMinutes())} UTC`;
}

/** nanos reads an RFC 3339 instant as nanoseconds since the epoch, keeping the digits Date drops. */
function nanos(value: string) {
  const fraction = /\.(\d+)/.exec(value)?.[1] ?? "";
  const seconds = Math.floor(Date.parse(value.replace(/\.\d+/, "")) / 1000);
  return BigInt(seconds) * 1_000_000_000n + BigInt(fraction.padEnd(9, "0").slice(0, 9) || "0");
}

/** isAfter says the instant `left` is later than `right`. */
export function isAfter(left: string, right: string) {
  return nanos(left) > nanos(right);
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

/** ageOf is the one age ladder: it counts months up to 11, then years, so no age reads 12mo or 0y. */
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
  if (days < 360) return `${Math.floor(days / 30)}mo`;

  return `${Math.max(1, Math.floor(days / 365))}y`;
}

/** RelativeTime renders a valid API timestamp compactly while retaining its exact time in UTC. */
export function RelativeTime({ value }: RelativeTimeProps) {
  const date = new Date(value);

  if (Number.isNaN(date.valueOf())) return <span title={value}>{value}</span>;

  const exact = utcTime(date);
  return <Hint title={exact}><time dateTime={value} aria-label={`${relativeTimestamp(date)}, ${exact}`}>{relativeTimestamp(date)}</time></Hint>;
}

/**
 * ExactTime renders a timestamp as its date and time in UTC, with the raw RFC 3339
 * value in mono on hover and as the copied text.
 */
export function ExactTime({ value }: RelativeTimeProps) {
  const readable = utcTime(value);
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
