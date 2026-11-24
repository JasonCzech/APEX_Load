import { useEffect, useId, useMemo, useRef, useState } from 'react'
import {
	emptyTransactionSLADraftState,
	reconcileTransactionSLADraftState,
	transactionSlaGroupIdentity,
	transactionSlaMillisecondsValue,
	validateTransactionSLASettings,
	type SLAGroupOption,
	type TransactionSLADraftState,
} from './transactionSlaDraft'

interface Props {
	defaultMs?: number
	groups: SLAGroupOption[]
	onDefaultChange: (value?: number) => void
	onGroupOverrideChange: (index: number, value?: number) => void
	onValidationChange?: (message: string | null) => void
	draftState?: TransactionSLADraftState
	onDraftStateChange?: (updater: (previous: TransactionSLADraftState) => TransactionSLADraftState) => void
}

function secondsValue(milliseconds?: number): string {
	return milliseconds === undefined ? '' : String(milliseconds / 1000)
}

function formatSeconds(milliseconds: number): string {
	return `${milliseconds / 1000}s`
}

const millisecondsValue = transactionSlaMillisecondsValue
const groupIdentity = transactionSlaGroupIdentity

export default function TransactionResponseTimeSLASettings({
	defaultMs,
	groups,
	onDefaultChange,
	onGroupOverrideChange,
	onValidationChange,
	draftState,
	onDraftStateChange,
}: Props) {
	const titleId = useId()
	const defaultHelpId = useId()
	const [internalDraftState, setInternalDraftState] = useState<TransactionSLADraftState>(emptyTransactionSLADraftState)
	const effectiveDraftState = draftState ?? internalDraftState
	const updateDraftState = onDraftStateChange ?? setInternalDraftState
	const controlledDraftRef = useRef(Boolean(draftState && onDraftStateChange))
	controlledDraftRef.current = Boolean(draftState && onDraftStateChange)
	const prevGroupsMetaRef = useRef({
		length: groups.length,
		hasUnkeyed: groups.some(group => !group.id),
	})
	const onValidationChangeRef = useRef(onValidationChange)
	onValidationChangeRef.current = onValidationChange

	useEffect(() => {
		if (controlledDraftRef.current) return
		const prevMeta = prevGroupsMetaRef.current
		const unkeyedCountShrank = prevMeta.hasUnkeyed && groups.length < prevMeta.length
		prevGroupsMetaRef.current = {
			length: groups.length,
			hasUnkeyed: groups.some(group => !group.id),
		}
		updateDraftState(previous => reconcileTransactionSLADraftState(previous, defaultMs, groups, unkeyedCountShrank))
	}, [defaultMs, groups, updateDraftState])

	const { defaultDraft, overrideDrafts } = effectiveDraftState
	const defaultValue = defaultDraft ? defaultDraft.raw : secondsValue(defaultMs)
	const defaultHasValue = defaultDraft ? defaultDraft.raw.trim() !== '' : defaultMs !== undefined
	const defaultParsedMs = defaultDraft ? millisecondsValue(defaultDraft.raw) : defaultMs
	const defaultInvalid = defaultHasValue && (defaultParsedMs === undefined || !Number.isFinite(defaultParsedMs) || defaultParsedMs <= 0)

	const validationError = useMemo(
		() => validateTransactionSLASettings(defaultMs, groups, effectiveDraftState),
		[defaultMs, effectiveDraftState, groups],
	)

	useEffect(() => {
		onValidationChangeRef.current?.(validationError)
	}, [validationError])

	useEffect(() => () => {
		if (!controlledDraftRef.current) {
			onValidationChangeRef.current?.(null)
		}
	}, [])

	const covered = groups.filter(group => group.overrideMs !== undefined || defaultMs !== undefined).length
	const overridden = groups.filter(group => group.overrideMs !== undefined).length

	return (
		<section className="scenario-subpanel transaction-sla-settings" aria-labelledby={titleId}>
			<div className="scenario-assignment-header">
				<div>
					<h4 id={titleId}>Transaction response-time SLA</h4>
					<p>Require at least 95% of successful named business transactions to finish within the configured time. Request/action rows and failed samples are excluded.</p>
				</div>
				<span className="transaction-sla-coverage">{covered} of {groups.length} groups covered · {overridden} override{overridden === 1 ? '' : 's'}</span>
			</div>

			<div className="scenario-field transaction-sla-default" data-scenario-field="run.transaction_sla_default">
				<label className="scenario-field">
					<span>Default transaction SLA in seconds</span>
					<input
						className="settings-input"
						type="number"
						min="0"
						step="any"
						aria-invalid={defaultInvalid || undefined}
						value={defaultValue}
						onChange={event => {
							const raw = event.currentTarget.value
							const nextMs = millisecondsValue(raw)
							updateDraftState(previous => ({
								...previous,
								defaultDraft: raw.trim() === '' ? null : { raw, emittedMs: nextMs },
							}))
							onDefaultChange(nextMs)
						}}
						onBlur={() => {
							if (defaultDraft && !defaultInvalid) {
								updateDraftState(previous => (previous.defaultDraft ? { ...previous, defaultDraft: null } : previous))
							}
						}}
						placeholder="e.g. 3"
						aria-label="Default transaction SLA in seconds"
						aria-describedby={defaultHelpId}
					/>
				</label>
				<small id={defaultHelpId}>Applies to all groups unless overridden. Leave empty to configure only selected groups.</small>
			</div>

			<div className="transaction-sla-group-list">
				{groups.map((group, index) => {
					const label = group.name.trim() || `Group ${index + 1}`
					const rowKey = group.id ?? String(index)
					const entry = Object.prototype.hasOwnProperty.call(overrideDrafts, rowKey) ? overrideDrafts[rowKey] : undefined
					const hasDraft = Boolean(entry)
					const hasOverride = group.overrideMs !== undefined || hasDraft
					const draftValue = entry ? entry.raw : secondsValue(group.overrideMs)
					const parsedMs = entry ? millisecondsValue(entry.raw) : group.overrideMs
					const overrideInvalid = hasOverride && (parsedMs === undefined || !Number.isFinite(parsedMs) || parsedMs <= 0)
					const clearRowDraft = () => {
						updateDraftState(previous => {
							if (!Object.prototype.hasOwnProperty.call(previous.overrideDrafts, rowKey)) return previous
							const nextOverrides = { ...previous.overrideDrafts }
							delete nextOverrides[rowKey]
							return { ...previous, overrideDrafts: nextOverrides }
						})
					}
					return (
						<div className="transaction-sla-group-row" key={group.id ?? `${label}-${index}`} data-scenario-field="run.transaction_sla_group" data-scenario-row-index={index}>
							<div>
								<strong>{label}</strong>
								<span>{group.scriptName || 'Unassigned script'}</span>
							</div>
							<label className="transaction-sla-mode">
								<span className="sr-only">{label} SLA source</span>
								<select
									className="settings-input"
									value={hasOverride ? 'override' : 'default'}
									onChange={event => {
										clearRowDraft()
										onGroupOverrideChange(index, event.currentTarget.value === 'override' ? (defaultMs ?? 3000) : undefined)
									}}
									aria-label={`${label} SLA source`}
								>
									<option value="default">Use default</option>
									<option value="override">Override</option>
								</select>
							</label>
							{hasOverride ? (
								<label className="transaction-sla-override-input">
									<span className="sr-only">{label} SLA in seconds</span>
									<input
										className="settings-input"
										type="number"
										min="0"
										step="any"
										aria-invalid={overrideInvalid || undefined}
										value={draftValue}
										onChange={event => {
											const raw = event.currentTarget.value
											const nextMs = millisecondsValue(raw)
											updateDraftState(previous => ({
												...previous,
												overrideDrafts: {
													...previous.overrideDrafts,
													[rowKey]: { raw, emittedMs: nextMs, sig: groupIdentity(group) },
												},
											}))
											onGroupOverrideChange(index, nextMs)
										}}
										onBlur={() => {
											if (!hasDraft || !overrideInvalid || draftValue.trim() === '') {
												clearRowDraft()
											}
										}}
									/>
									<span>seconds</span>
								</label>
							) : (
								<span className="transaction-sla-effective">{defaultMs !== undefined ? `Inherits ${formatSeconds(defaultMs)}` : 'No SLA'}</span>
							)}
						</div>
					)
				})}
			</div>
		</section>
	)
}
