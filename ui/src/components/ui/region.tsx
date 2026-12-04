import { LoaderCircle } from "lucide-react";
import type { ReactNode } from "react";
import { cn } from "../../lib/utils";

/** LoadingRegion names the operation while keeping its working region visible. */
export function LoadingRegion({ children, label }: { children?: ReactNode; label: string }) {
  return <div className="loading-region" role="status" aria-label={label}><LoaderCircle className="size-4 animate-spin" aria-hidden />{children ?? label}</div>;
}

/** Notice keeps errors and status feedback beside the affected operation. */
export function Notice({ children, className, kind = "info", ...props }: React.ComponentProps<"div"> & { kind?: "info" | "error" | "success" | "warning" }) {
  return <div role={kind === "error" ? "alert" : "status"} className={cn("notice", `notice-${kind}`, className)} {...props}>{children}</div>;
}
