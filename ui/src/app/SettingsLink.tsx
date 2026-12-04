import { Link } from "@tanstack/react-router";
import { Settings } from "lucide-react";
import type { MouseEvent } from "react";
import { buttonVariants } from "../components/ui/button";
import { Hint } from "../components/ui/hint";
import { cn } from "../lib/utils";
import { SETTINGS_HREF } from "../navigation";

/** SettingsLink is the gear at the sidebar's foot, in the expanded sidebar and the rail alike, that opens Settings. */
export function SettingsLink({ current, onClick }: { current: boolean; onClick(event: MouseEvent<HTMLAnchorElement>): void }) {
  return <Hint title="Settings">
    <Link
      activeOptions={{ exact: true }}
      aria-current={current ? "page" : undefined}
      aria-label="Settings"
      className={cn(buttonVariants({ size: "icon-sm", variant: "ghost" }), "aria-[current=page]:bg-[var(--selected)] aria-[current=page]:text-foreground")}
      // The button slot and size give the gear the 44 px hit area of the foot's other icon buttons.
      data-size="icon-sm"
      data-slot="button"
      onClick={onClick}
      to={SETTINGS_HREF}
    >
      <Settings />
    </Link>
  </Hint>;
}
