// Adapted from Shadcn Admin Kit v2.0.0 (MIT). See ui/upstream/shadcn-admin-kit.LICENSE.
import * as React from "react"

import { cn } from "../../lib/utils"

function Textarea({ className, ...props }: React.ComponentProps<"textarea">) {
  return (
    <textarea
      data-slot="textarea"
      className={cn(
        "flex field-sizing-content min-h-[74px] w-full rounded-md border border-input bg-card text-foreground px-2.5 py-1.5 text-sm transition-[color,border-color] duration-[80ms] placeholder:text-[var(--dim)] disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:border-destructive",
        className
      )}
      {...props}
    />
  )
}

export { Textarea }
