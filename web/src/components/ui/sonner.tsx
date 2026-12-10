import { useEffect } from "react"
import { Toaster as Sonner, type ToasterProps } from "sonner"
import { CircleCheckIcon, InfoIcon, TriangleAlertIcon, OctagonXIcon, Loader2Icon } from "lucide-react"

const Toaster = ({ ...props }: ToasterProps) => {
  // Sonner's hotkey pauses the toasts, and only a pointer leaving them resumes them.
  // Focus leaving them, with no pointer on them, resumes them the same way.
  useEffect(() => {
    const resume = (e: FocusEvent) => {
      const list = e.target instanceof Element ? e.target.closest("[data-sonner-toaster]") : null
      if (!list || list.contains(e.relatedTarget as Node | null) || list.matches(":hover")) return
      list.dispatchEvent(new MouseEvent("mouseout", { bubbles: true, relatedTarget: document.body }))
    }
    document.addEventListener("focusout", resume)
    return () => document.removeEventListener("focusout", resume)
  }, [])
  return (
    <Sonner
      theme="system"
      className="toaster group"
      icons={{
        success: (
          <CircleCheckIcon className="size-4" />
        ),
        info: (
          <InfoIcon className="size-4" />
        ),
        warning: (
          <TriangleAlertIcon className="size-4" />
        ),
        error: (
          <OctagonXIcon className="size-4" />
        ),
        loading: (
          <Loader2Icon className="size-4 animate-spin" />
        ),
      }}
      style={
        {
          "--normal-bg": "var(--popover)",
          "--normal-text": "var(--popover-foreground)",
          "--normal-border": "var(--border)",
          "--border-radius": "var(--radius)",
        } as React.CSSProperties
      }
      toastOptions={{
        classNames: {
          toast: "cn-toast",
          actionButton: "min-h-10 min-w-10 pointer-coarse:min-h-11 pointer-coarse:min-w-11 justify-center",
        },
      }}
      {...props}
    />
  )
}

export { Toaster }
