import { type RefObject, useLayoutEffect, useState } from "react";

/**
 * useFirstLine counts the children of a wrapping line that fit on its first line, by their
 * `offsetTop`, measured again whenever the line's container resizes or `key` changes. Until it
 * is measured, every child is counted. The line then hugs its first line, so what follows it,
 * such as a `+N`, sits right after the last child shown.
 */
export function useFirstLine(line: RefObject<HTMLElement | null>, count: number, key: string) {
  const [visible, setVisible] = useState(count);

  useLayoutEffect(() => {
    const element = line.current;
    if (!element) return;

    const measure = () => {
      element.style.maxWidth = "";
      const items = [...element.children] as HTMLElement[];
      const top = items[0]?.offsetTop;
      const first = items.filter((item) => item.offsetTop === top);
      setVisible(first.length);
      const right = Math.max(...first.map((item) => item.getBoundingClientRect().right)) - element.getBoundingClientRect().left;
      if (first.length < items.length && right > 0) element.style.maxWidth = `${Math.ceil(right)}px`;
    };
    measure();
    // Without ResizeObserver the first measurement stands.
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(element.parentElement ?? element);
    return () => observer.disconnect();
  }, [key, line]);

  return visible;
}
