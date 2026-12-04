import { Link } from "@tanstack/react-router";
import type { ComponentProps } from "react";

/** LocationLink opens a location through the router, which keeps its cache and navigation state. */
export function LocationLink({ href, ...props }: ComponentProps<"a"> & { href: string }) {
  return <Link {...props} to={href} activeOptions={{ exact: true }} />;
}
