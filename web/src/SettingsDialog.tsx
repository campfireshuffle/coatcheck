import { type Status } from '@/api'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { settingsDialog } from '@/dialogs'
import { CopyButton } from '@/shared'

/** Where CoatCheck listens and keeps its files, and the admin MCP. */
export function SettingsDialog({ status }: { status: Status }) {
  const request = settingsDialog.use()
  return (
    <Dialog open={request !== null} onOpenChange={(open) => !open && settingsDialog.close()}>
      {/* The dialog takes focus itself, so no copy button opens its tooltip over the rest. */}
      <DialogContent
        {...settingsDialog.focus}
        onOpenAutoFocus={(e) => {
          e.preventDefault()
          ;(e.currentTarget as HTMLElement).focus()
        }}
      >
        <DialogHeader>
          <DialogTitle>Settings</DialogTitle>
          <DialogDescription className="sr-only">Where CoatCheck runs and keeps its files.</DialogDescription>
        </DialogHeader>
        <dl className="flex min-w-0 flex-col gap-3 pt-3 text-sm">
          <Setting label="Address" value={`http://${status.listen}`} />
          <Setting label="Config" value={status.config} />
          <Setting label="State" value={status.state} />
          <Setting label="Admin" value={`http://${status.listen}/v1/admin/mcp`} />
        </dl>
      </DialogContent>
    </Dialog>
  )
}

function Setting({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex min-w-0 items-center gap-3">
      <dt className="text-muted-foreground w-16 shrink-0">{label}</dt>
      <dd className="flex min-w-0 flex-1 items-center gap-3">
        <span className="font-name min-w-0 flex-1 truncate" title={value}>
          {value}
        </span>
        <CopyButton text={value} what={label.toLowerCase()} />
      </dd>
    </div>
  )
}
