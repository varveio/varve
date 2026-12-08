import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";

/** cn combines shared component variants with caller presentation classes. */
export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

/**
 * focusOnMount is a ref that focuses its element as it mounts, as `autoFocus` does, without
 * scrolling the page to it: a popup's content mounts before the popup is placed, so the browser
 * would otherwise scroll to where it briefly was. It is one function, so React calls it once.
 */
export function focusOnMount(element: HTMLElement | null) {
  element?.focus({ preventScroll: true });
}
