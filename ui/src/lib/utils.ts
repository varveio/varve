import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";

/** cn combines shared component variants with caller presentation classes. */
export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}
