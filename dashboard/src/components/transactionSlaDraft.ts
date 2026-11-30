import type { ScenarioRuntimeSettingsDraft } from '../types/runtimeSettings'
import type { ScriptConfig } from '../types/scripts'

export interface SLAGroupOption {
	id?: string
	name: string
	scriptName?: string
	overrideMs?: number
	scriptConfig?: ScriptConfig
	emittingTransactionNames?: string[]
	runtimeSettings?: ScenarioRuntimeSettingsDraft
}

let nextTransactionSlaGroupKeySeq = 0

export function allocateTransactionSlaGroupKey(): string {
	nextTransactionSlaGroupKeySeq += 1
	return `sla-group-${nextTransactionSlaGroupKeySeq}`
}

export function allocateTransactionSlaGroupKeys(count: number): string[] {
	return Array.from({ length: Math.max(0, count) }, () => allocateTransactionSlaGroupKey())
}

export function resizeTransactionSlaGroupKeys(previous: string[], targetCount: number): string[] {
	const clamped = Math.max(0, targetCount)
	if (previous.length === clamped) return previous
	if (previous.length > clamped) return previous.slice(0, clamped)
	return [...previous, ...allocateTransactionSlaGroupKeys(clamped - previous.length)]
}

export interface DefaultSLADraftEntry {
	raw: string
	emittedMs: number | undefined
}

export interface OverrideSLADraftEntry {
	raw: string
	emittedMs: number | undefined
	sig: string
}

export interface TransactionSLADraftState {
	defaultDraft: DefaultSLADraftEntry | null
	overrideDrafts: Record<string, OverrideSLADraftEntry>
}

export function emptyTransactionSLADraftState(): TransactionSLADraftState {
	return { defaultDraft: null, overrideDrafts: {} }
}

export function transactionSlaMillisecondsValue(raw: string): number | undefined {
	if (raw.trim() === '') return undefined
	const seconds = Number(raw)
	const ms = seconds * 1000
	return Number.isFinite(seconds) && seconds > 0 && Number.isFinite(ms) ? ms : undefined
}

export function transactionSlaGroupIdentity(group: SLAGroupOption): string {
	return `${group.name}\u0000${group.scriptName || ''}`
}

export function reconcileTransactionSLADraftState(
	state: TransactionSLADraftState,
	defaultMs: number | undefined,
	groups: SLAGroupOption[],
	unkeyedCountShrank = false,
): TransactionSLADraftState {
	const nextDefaultDraft = state.defaultDraft && state.defaultDraft.emittedMs !== defaultMs
		? null
		: state.defaultDraft

	const entries = Object.entries(state.overrideDrafts)
	let overridesChanged = false
	let nextOverrideDrafts = state.overrideDrafts
	if (entries.length > 0) {
		const candidate: Record<string, OverrideSLADraftEntry> = {}
		const byKey = new Map(groups.map((group, index) => [
			group.id ?? String(index),
			{
				overrideMs: group.overrideMs,
				sig: transactionSlaGroupIdentity(group),
				unkeyed: !group.id,
			},
		]))
		for (const [key, entry] of entries) {
			const current = byKey.get(key)
			if (
				!current
				|| current.overrideMs !== entry.emittedMs
				|| (current.unkeyed && (unkeyedCountShrank || current.sig !== entry.sig))
			) {
				overridesChanged = true
				continue
			}
			candidate[key] = entry
		}
		if (overridesChanged) nextOverrideDrafts = candidate
	}

	if (nextDefaultDraft === state.defaultDraft && !overridesChanged) return state
	return { defaultDraft: nextDefaultDraft, overrideDrafts: nextOverrideDrafts }
}

export function validateTransactionSLASettings(
	defaultMs: number | undefined,
	groups: SLAGroupOption[],
	draftState: TransactionSLADraftState,
): string | null {
	const defaultDraft = draftState.defaultDraft
	const defaultHasValue = defaultDraft ? defaultDraft.raw.trim() !== '' : defaultMs !== undefined
	const defaultParsedMs = defaultDraft ? transactionSlaMillisecondsValue(defaultDraft.raw) : defaultMs
	if (defaultHasValue && (defaultParsedMs === undefined || !Number.isFinite(defaultParsedMs) || defaultParsedMs <= 0)) {
		return 'Default transaction response-time SLA must be a finite duration greater than 0 seconds.'
	}
	for (let index = 0; index < groups.length; index += 1) {
		const group = groups[index]
		const label = group.name.trim() || `Group ${index + 1}`
		const rowKey = group.id ?? String(index)
		const entry = Object.prototype.hasOwnProperty.call(draftState.overrideDrafts, rowKey)
			? draftState.overrideDrafts[rowKey]
			: undefined
		const hasOverride = group.overrideMs !== undefined || Boolean(entry)
		const parsedMs = entry ? transactionSlaMillisecondsValue(entry.raw) : group.overrideMs
		if (hasOverride && (parsedMs === undefined || !Number.isFinite(parsedMs) || parsedMs <= 0)) {
			return `${label} transaction response-time SLA must be a finite duration greater than 0 seconds.`
		}
	}
	return null
}
