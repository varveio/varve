import { useRouter } from "@tanstack/react-router";
import { useEffect } from "react";

/**
 * useReplaceAddress puts `href`, a page's address without the base path, in the address bar in
 * place of the one the page was opened by, keeping its query and fragment, once `href` is given.
 * The router takes two addresses that differ by a closing slash for one place and would not move,
 * so the history is told itself; its addresses carry the base path, which the page's links leave
 * out. The address bar is written before the page reads it again.
 */
export function useReplaceAddress(href: string | undefined) {
  const router = useRouter();
  useEffect(() => {
    if (href === undefined) return;
    const { hash, search } = router.history.location;
    const base = router.basepath === "/" ? "" : router.basepath.replace(/\/$/, "");
    router.history.replace(base + href + search + hash);
    router.history.flush();
  }, [href, router]);
}
