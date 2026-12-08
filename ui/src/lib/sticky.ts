import { useEffect, useState } from "react";

/**
 * useStickyBar follows a bar that sticks to the top of the page: its height, which headings below
 * it stick under, and whether it is stuck, read from `marker`, an element just above it that
 * leaves the screen as the bar sticks.
 */
export function useStickyBar(bar: HTMLElement | null, marker: HTMLElement | null) {
  const [height, setHeight] = useState(0);
  const [stuck, setStuck] = useState(false);
  useEffect(() => {
    if (!bar || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => setHeight(bar.offsetHeight));
    observer.observe(bar);
    setHeight(bar.offsetHeight);
    return () => observer.disconnect();
  }, [bar]);
  useEffect(() => {
    if (!marker || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(([entry]) => setStuck(!entry.isIntersecting));
    observer.observe(marker);
    return () => observer.disconnect();
  }, [marker]);

  return { height, stuck };
}

/**
 * useOverflowsX says whether an element's content is wider than the element, read again as it or
 * its children resize. A box that fits can clip instead of scroll, so its headings can stick to
 * the page; one that does not keeps scrolling sideways.
 */
export function useOverflowsX(element: HTMLElement | null) {
  const [overflows, setOverflows] = useState(false);
  useEffect(() => {
    if (!element || typeof ResizeObserver === "undefined") return;
    const check = () => setOverflows(element.scrollWidth > element.clientWidth + 1);
    const observer = new ResizeObserver(check);
    observer.observe(element);
    for (const child of element.children) observer.observe(child);
    check();
    return () => observer.disconnect();
  }, [element]);

  return overflows;
}
