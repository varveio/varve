import { createContext, type ReactNode, useCallback, useContext, useEffect, useMemo, useState } from "react";

/** OpenTagEditor opens the tag editor of the page's About; closing it returns focus to `opener`, the control pressed. */
export type OpenTagEditor = (opener?: HTMLElement) => void;

/** AddTag is one page's opener for the tag editor of its About, and how About offers it. */
type AddTag = { offer(open: OpenTagEditor | undefined): void; open: OpenTagEditor | undefined };

const AddTagContext = createContext<AddTag | undefined>(undefined);

/**
 * AddTagProvider lets a page's other regions open the tag editor of the page's About, as
 * About's own *+ Add tag* does. About offers its opener while it can add a tag.
 */
export function AddTagProvider({ children }: { children: ReactNode }) {
  const [open, setOpen] = useState<OpenTagEditor | undefined>();
  const offer = useCallback((next: OpenTagEditor | undefined) => setOpen(() => next), []);
  const value = useMemo(() => ({ offer, open }), [offer, open]);

  return <AddTagContext.Provider value={value}>{children}</AddTagContext.Provider>;
}

/** useOfferAddTag offers `open`, which must keep its identity, to the page while it is defined. */
export function useOfferAddTag(open: OpenTagEditor | undefined) {
  const offer = useContext(AddTagContext)?.offer;

  useEffect(() => {
    if (!offer || !open) return;

    offer(open);
    return () => offer(undefined);
  }, [offer, open]);
}

/** useAddTag opens the tag editor of the page's About, and is undefined where About has no tag action. */
export function useAddTag() {
  return useContext(AddTagContext)?.open;
}
