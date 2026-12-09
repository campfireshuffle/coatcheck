import * as React from "react"
import { cn } from "cn"
import { RadioGroup as RadioGroupPrimitive } from "radix-ui"

import { toggleVariants } from "@/components/ui/toggle"

/** A single choice drawn as joined toggle buttons; arrow keys move and select, as in any radio group.
 * Items match by type: inside a form, Radix adds a hidden input after each one. */
function SegmentedControl({
  className,
  onFocus,
  ...props
}: React.ComponentProps<typeof RadioGroupPrimitive.Root>) {
  return (
    <RadioGroupPrimitive.Root
      data-slot="segmented-control"
      orientation="horizontal"
      className={cn("flex w-fit flex-row items-center rounded-lg", className)}
      // Focus only moves between options by arrow key, so it selects. Radix does this only while
      // the key is still down, which misses a quick press.
      onFocus={(e) => {
        onFocus?.(e)
        const from = e.relatedTarget
        const to = e.target as HTMLElement
        if (from instanceof Node && from !== to && e.currentTarget.contains(from)) to.click()
      }}
      {...props}
    />
  )
}

function SegmentedControlItem({
  className,
  ...props
}: React.ComponentProps<typeof RadioGroupPrimitive.Item>) {
  return (
    <RadioGroupPrimitive.Item
      data-slot="segmented-control-item"
      className={cn(
        toggleVariants({ variant: "outline" }),
        "shrink-0 rounded-none border-l-0 px-2 first-of-type:rounded-l-lg first-of-type:border-l last-of-type:rounded-r-lg focus:z-10 focus-visible:z-10 data-[state=checked]:bg-muted",
        className
      )}
      {...props}
    />
  )
}

export { SegmentedControl, SegmentedControlItem }
