import { useEffect, useSyncExternalStore } from "react";

/*
 * A page's tab title is its address's name (App). A page that shows something its address does not
 * name, as a saved view, leads the title with that: "Failed runs · archive · Varve".
 */

let lead: string | undefined;
const listeners = new Set<() => void>();

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

function set(next: string | undefined) {
  if (next === lead) return;
  lead = next;
  for (const listener of listeners) listener();
}

/** useTitleLead leads the tab's title with `text` while the calling page shows it; undefined leads it with nothing. */
export function useTitleLead(text: string | undefined) {
  useEffect(() => {
    set(text);
    return () => set(undefined);
  }, [text]);
}

/** useLedTitle is `title` behind the lead a page has set, if any. */
export function useLedTitle(title: string) {
  const shown = useSyncExternalStore(subscribe, () => lead);
  return shown ? `${shown} · ${title}` : title;
}
