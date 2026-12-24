import { cn } from "cn"
import { Loader2Icon } from "lucide-react"

function Spinner({ className, ...props }: React.ComponentProps<"svg">) {
  return (
    <Loader2Icon data-slot="spinner" role="status" aria-label="Loading" className={cn("size-4 animate-spin", className)} {...props} />
  )
}

/**
 * A label a spinner covers while `pending`. Both share one grid cell, so the control keeps its
 * size when the spinner comes and goes; the hidden label still names it for assistive tech.
 */
function Pending({ pending, children }: { pending: boolean; children: React.ReactNode }) {
  return (
    <span data-slot="pending" className="inline-grid place-items-center *:[grid-area:1/1]">
      <span className={cn(pending && "opacity-0")}>{children}</span>
      {pending && <Spinner />}
    </span>
  )
}

export { Pending, Spinner }
