import { useEffect, useState } from 'react'
import { useIsMutating } from '@tanstack/react-query'
import { create } from 'zustand'
import { toast } from '@/toast'
import { changeKey } from '@/store'

/** A phone or tablet: focusing a text field there raises a keyboard over the content. */
export const touch = () => matchMedia('(pointer: coarse)').matches

/** On touch, an opening dialog takes focus itself instead of its first field. */
function focusContent(e: Event) {
  if (!touch()) return
  e.preventDefault()
  ;(e.currentTarget as HTMLElement).focus()
}

/** What opened a dialog: a menu item stands in for its menu's trigger, which outlives it. */
function opener() {
  const active = document.activeElement
  const menu = active?.closest('[role="menu"]')
  return (menu ? document.querySelector(`[aria-controls="${menu.id}"]`) : active) as HTMLElement | null
}

/** What can hold focus in a row's cell: a control, or a status that holds it while a sign-in waits. */
const focusable = 'button:not(:disabled), [tabindex]'

/**
 * Where focus goes for a control that left its row's cell: what holds focus in that cell now, else the next control
 * in the row, else the previous one. Null when the cell has gone, or is no grid cell.
 */
export function standIn(cell: Element | null): HTMLElement | null {
  if (!cell?.isConnected) return null
  const own = cell.querySelector<HTMLElement>(focusable)
  if (own) return own
  const controls = [...(cell.closest('tr')?.querySelectorAll<HTMLElement>(focusable) ?? [])].filter((el) => el.tabIndex >= 0 && el.getClientRects().length > 0)
  const after = (el: HTMLElement) => Boolean(cell.compareDocumentPosition(el) & Node.DOCUMENT_POSITION_FOLLOWING)
  return controls.find(after) ?? controls.filter((el) => !after(el)).at(-1) ?? null
}

/**
 * Where focus goes when the row of `cell` may leave the list: the same cell of the next row still listed, else of the
 * previous one, else Select all. The rows are read now, while the row is still listed.
 */
export function besides(cell: HTMLTableCellElement | null) {
  const row = cell?.closest('tr')
  const rows = [...(row?.parentElement?.querySelectorAll<HTMLElement>(':scope > tr[data-row]') ?? [])]
  const at = rows.findIndex((r) => r === row)
  const ids = [...rows.slice(at + 1), ...rows.slice(0, Math.max(at, 0)).reverse()].map((r) => r.dataset.row!)
  return () => {
    for (const id of ids) {
      const to = standIn(document.querySelector<HTMLTableRowElement>(`tr[data-row="${CSS.escape(id)}"]`)?.cells[cell!.cellIndex] ?? null)
      if (to) return to
    }
    return document.querySelector<HTMLElement>('[data-select-all]')
  }
}

/**
 * One request per dialog, so any page or menu can open the shared dialogs; it outlives the dialog's close so the
 * dialog can animate out, and `seq` tells requests apart. On close, focus goes back to the opener, to its stand-in
 * when the row has replaced it, or to a neighbouring row's when the row has left the list: never the page.
 */
function slot<T extends object>() {
  const use = create<{ open: boolean; seq: number; request: T | null }>(() => ({ open: false, seq: 0, request: null }))
  let back: (() => HTMLElement | null | undefined) | null = null
  return {
    use,
    isOpen: () => use.getState().open,
    open: (request: T) => {
      if (!use.getState().open) {
        const from = opener()
        const cell = from?.closest('td') ?? null
        const beside = cell && besides(cell)
        back = () => (from?.isConnected ? from : (standIn(cell) ?? beside?.()))
      }
      use.setState(({ seq }) => ({ open: true, seq: seq + 1, request }))
    },
    close: () => use.setState({ open: false }),
    /** Props for the dialog's content. */
    focus: {
      onOpenAutoFocus: focusContent,
      onCloseAutoFocus: (e: Event) => {
        const to = back?.()
        back = null
        if (!to) return
        e.preventDefault()
        to.focus()
      },
    },
  }
}

/** The key of an Edit dialog's save, so the dialog can tell its own change from one made elsewhere. */
export const saveKey = (id: string | undefined) => [...changeKey, 'save', id]

/**
 * What an Edit dialog edits: the item as the status shows it, or as it was when the dialog opened once it has gone.
 * Deleted or renamed elsewhere, the dialog closes and says so: saving would bring it back or undo the rename.
 */
export function useEditing<T extends { id: string; name: string }>(items: T[], id: string | undefined, dialog: { isOpen: () => boolean; close: () => void }) {
  const [opened] = useState(() => items.find((item) => item.id === id))
  const current = items.find((item) => item.id === id)
  const saving = useIsMutating({ mutationKey: saveKey(id) }) > 0
  const changed = current?.name !== opened?.name
  useEffect(() => {
    if (!changed || saving || !dialog.isOpen()) return
    dialog.close()
    toast(current ? `${opened?.name} is now ${current.name}` : `${opened?.name} was deleted`)
  }, [changed, saving, current, opened, dialog])
  return current ?? opened
}

/** Adds a server in some profiles, or edits one by ID. `need` is the field a sign-in waits for, and why. */
export type ServerRequest = { server?: string; profiles: string[]; need?: { field: string; why: string } }
export const serverDialog = slot<ServerRequest>()
/** Creates a profile, or edits one by ID. */
export type ProfileRequest = { profile?: string }
export const profileDialog = slot<ProfileRequest>()
export const settingsDialog = slot<object>()
