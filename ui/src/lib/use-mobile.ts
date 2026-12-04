import { useEffect, useState } from "react";

/** useMediaQuery follows one CSS breakpoint without owning presentation state. */
export function useMediaQuery(query: string) {
  const [matches, setMatches] = useState(() => window.matchMedia(query).matches);
  useEffect(() => {
    const media = window.matchMedia(query);
    const update = () => setMatches(media.matches);
    update();
    media.addEventListener("change", update);
    return () => media.removeEventListener("change", update);
  }, [query]);
  return matches;
}

/** useIsMobile selects the resource drawer used below 600 px. */
export function useIsMobile() {
  return useMediaQuery("(max-width: 599px)");
}

/** useIsRail selects the persistent icon rail used from 600 to 1023 px. */
export function useIsRail() {
  return useMediaQuery("(min-width: 600px) and (max-width: 1023px)");
}
