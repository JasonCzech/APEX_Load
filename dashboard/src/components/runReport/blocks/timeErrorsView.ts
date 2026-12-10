import type { ReportBlockView } from './types'

// View helpers shared by the Where time goes and Errors blocks (EX6.1).

/** A view naming one transaction: the page's selection, which a definition holds as `transactions: [name]`. */
export interface SelectedTransactionView {
  selected?: string
}

const name = (value: unknown): string | undefined => typeof value === 'string' && value.trim() !== '' ? value : undefined

/** The `selected` key of whatever the call site handed over; anything else is dropped. */
export function pickSelectedTransactionView(raw: object | undefined): SelectedTransactionView {
  const selected = name((raw as Record<string, unknown> | undefined)?.selected)
  return selected ? { selected } : {}
}

export function selectedTransactionToDefinition(view: SelectedTransactionView): ReportBlockView | undefined {
  return view.selected ? { transactions: [view.selected] } : undefined
}

/** One transaction from a definition's list; a list of several is not one selection and is dropped. */
export function selectedTransactionFromDefinition(view: ReportBlockView | undefined): SelectedTransactionView {
  const names = (view?.transactions ?? []).filter(item => name(item))
  return names.length === 1 ? { selected: names[0] } : {}
}
