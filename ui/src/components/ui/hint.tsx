import { useId, type ReactElement, type ReactNode } from "react";
import { Tooltip, TooltipContent, TooltipTrigger } from "./tooltip";

/** Hint attaches supplemental information to an existing focusable element. */
export function Hint({ children, title }: { children: ReactElement; title: ReactNode }) {
  const id = useId();
  return <Tooltip><TooltipTrigger aria-describedby={id} render={children} /><TooltipContent id={id}>{title}</TooltipContent></Tooltip>;
}
