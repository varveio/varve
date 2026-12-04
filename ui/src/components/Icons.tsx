import { Circle, Cloud, File, Folder, Server } from "lucide-react";
import type { PathRow } from "../explorer/legacyRows";
import { cn } from "../lib/utils";

/** StorageIcon identifies the storage kind without introducing another navigation model. */
export function StorageIcon({ kind, className }: { kind: "filesystem" | "bucket"; className?: string }) {
  const Icon = kind === "bucket" ? Cloud : Server;
  return <Icon aria-hidden className={cn("size-4 shrink-0 text-muted-foreground", className)} />;
}

/** PathKindIcon distinguishes navigable scopes, files, and unknown observations. */
export function PathKindIcon({ kind }: { kind: PathRow["kind"] }) {
  const Icon = kind === "directory" || kind === "prefix" || kind === "object_and_prefix" ? Folder : kind === "file" || kind === "object" ? File : Circle;
  return <Icon aria-hidden className="path-kind size-4 shrink-0 text-muted-foreground" />;
}
