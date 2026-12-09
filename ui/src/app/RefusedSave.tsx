import { X } from "lucide-react";
import { useSyncExternalStore } from "react";
import { site } from "../api/site";
import { Button } from "../components/ui/button";

/** REFUSED_SAVE is what the page says of a write a read-only server refused, unless the site file gives its own. */
export const REFUSED_SAVE = "This instance is read-only, so your change was not saved. Run Varve yourself to edit your own record.";

let refusals = 0;
const listeners = new Set<() => void>();

function set(next: number) {
  refusals = next;
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

/** message is the site file's `save_message`, else REFUSED_SAVE. */
const message = () => site().read_only?.save_message ?? REFUSED_SAVE;

/** reportRefusedSave shows the message and returns it: the request layer calls it for every write refused as read-only (app/query.ts). */
export function reportRefusedSave(): string {
  set(refusals + 1);
  return message();
}

/** dismissRefusedSave takes the message away. */
export function dismissRefusedSave(): void {
  set(0);
}

/**
 * RefusedSave is the page's one explanation of a write a read-only server refused: the site file's
 * `save_message`, else REFUSED_SAVE, in a line over the foot of the page until it is dismissed. It
 * is announced each time a write is refused. No control explains such a refusal itself, so a new
 * one is covered without asking.
 */
export function RefusedSave() {
  const count = useSyncExternalStore(subscribe, () => refusals);

  return <div aria-live="polite" className="refused-save" role="status">
    {count > 0 && <p key={count}>
      <span>{message()}</span>
      <Button aria-label="Dismiss" onClick={dismissRefusedSave} size="icon-xs" variant="ghost"><X aria-hidden /></Button>
    </p>}
  </div>;
}
