import { useEffect, useId, useMemo, useRef, useState } from 'react'

import './ScriptEditor.css'
import type { ScenarioRuntimeSettingsDraft } from '../types/runtimeSettings'
import type { TransactionSLATarget } from '../types/scripts'
import {
	resetOverrideField,
	runtimeOverrideRowFromDraft,
	setOverrideField,
} from './runtimeSettingsModel'
import {
	BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT,
	formatTransactionSlaPctInput,
	formatTransactionSlaSecondsInput,
	parseTransactionSlaRequiredMetPct,
} from './scriptTransactionSlaModel'
import { TransactionSlaDecimalInput } from './TransactionSlaTargetFields'
import { TransactionSlaOverrideTable } from './runtimeTabs/TransactionSlaOverrideTab'
import {
	buildEffectiveTransactionSlaRows,
	transactionSlaLayerFromOverride,
} from './runtime-settings/transactionSlaPolicyResolver'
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
	scenarioRuntimeSettings?: ScenarioRuntimeSettingsDraft
	onScenarioRuntimeSettingsChange?: (next: ScenarioRuntimeSettingsDraft | undefined) => void
	onGroupRuntimeSettingsChange?: (index: number, next: ScenarioRuntimeSettingsDraft | undefined) => void
	draftScope?: string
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
	scenarioRuntimeSettings,
	onScenarioRuntimeSettingsChange,
	onGroupRuntimeSettingsChange,
	draftScope,
}: Props) {
	const titleId = useId()
	const defaultHelpId = useId()
	const defaultPctId = useId()
	const defaultPctErrorId = useId()
	const [internalDraftState, setInternalDraftState] = useState<TransactionSLADraftState>(emptyTransactionSLADraftState)
	const [expandedGroups, setExpandedGroups] = useState<Record<string, boolean>>({})
	const [defaultPctError, setDefaultPctError] = useState('')
	const [groupTableErrors, setGroupTableErrors] = useState<Record<string, string>>({})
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

	const baseValidationError = useMemo(
		() => validateTransactionSLASettings(defaultMs, groups, effectiveDraftState),
		[defaultMs, effectiveDraftState, groups],
	)
	const tableValidationError = useMemo(() => {
		for (const group of groups) {
			const key = group.id ?? group.name
			if (expandedGroups[key] && groupTableErrors[key]) return groupTableErrors[key]
		}
		return Object.values(groupTableErrors).find(Boolean) ?? ''
	}, [expandedGroups, groupTableErrors, groups])
	const validationError = baseValidationError || defaultPctError || tableValidationError || null

	useEffect(() => {
		onValidationChangeRef.current?.(validationError)
	}, [validationError])

	useEffect(() => () => {
		onValidationChangeRef.current?.(null)
	}, [])

	const scenarioSlaLayer = useMemo(
		() => transactionSlaLayerFromOverride(scenarioRuntimeSettings),
		[scenarioRuntimeSettings],
	)
	const scenarioRuntimeDefaultMs = scenarioSlaLayer.config?.default_threshold_ms
	const scenarioDefaultPct = scenarioSlaLayer.config?.default_required_met_pct
	const displayedDefaultPct = scenarioDefaultPct ?? BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT

	const groupSummaries = useMemo(() => {
		const scenarioRow = runtimeOverrideRowFromDraft(scenarioRuntimeSettings)
		return groups.map(group => {
			const { effectivePolicy, rows } = buildEffectiveTransactionSlaRows({
				emittingNames: group.emittingTransactionNames,
				scriptConfig: group.scriptConfig,
				scenarioRow,
				groupRow: group.runtimeSettings,
				legacyScenarioBlanketMs: defaultMs,
				legacyGroupBlanketMs: group.overrideMs,
			})
			const scriptSlaCount = Object.values(group.scriptConfig?.transaction_sla?.transactions ?? {}).filter(
				entry => !entry.disabled && (entry.threshold_ms !== undefined || entry.required_met_pct !== undefined),
			).length
			const groupLayer = transactionSlaLayerFromOverride(group.runtimeSettings)
			const overrideCount = Object.keys(groupLayer.config?.transactions ?? {}).length
			const hasEffectivePerTx = rows.some(r => r.effectiveThresholdMs !== undefined && r.effectiveThresholdMs > 0 && !r.effectiveDisabled)
			const effectiveDefaultMs = effectivePolicy.default_threshold_ms !== undefined && effectivePolicy.default_threshold_ms > 0
				? effectivePolicy.default_threshold_ms
				: undefined
			const hasDefaultTarget = group.overrideMs !== undefined || effectiveDefaultMs !== undefined
			return {
				rowsCount: rows.length,
				scriptSlaCount,
				overrideCount,
				effectiveDefaultMs,
				effectiveDefaultSource: effectivePolicy.default_threshold_source,
				covered: hasDefaultTarget || hasEffectivePerTx,
				hasOverride: group.overrideMs !== undefined
					|| overrideCount > 0
					|| groupLayer.config?.default_threshold_ms !== undefined
					|| groupLayer.config?.default_required_met_pct !== undefined,
			}
		})
	}, [defaultMs, groups, scenarioRuntimeSettings])

	const covered = groupSummaries.filter(s => s.covered).length
	const overridden = groupSummaries.filter(s => s.hasOverride).length

	return (
		<section className="scenario-subpanel transaction-sla-settings" aria-labelledby={titleId}>
			<div className="scenario-assignment-header">
				<div>
					<h4 id={titleId}>Transaction response-time SLA</h4>
					<p>Require at least {displayedDefaultPct}% of successful named business transactions to finish within the configured time. Request/action rows and failed samples are excluded.</p>
				</div>
				<span className="transaction-sla-coverage">{covered} of {groups.length} groups covered · {overridden} override{overridden === 1 ? '' : 's'}</span>
			</div>

			<div className="scenario-field transaction-sla-default" data-scenario-field="run.transaction_sla_default">
				<div className={onScenarioRuntimeSettingsChange ? 'settings-grid scenario-core-grid' : undefined}>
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
					{onScenarioRuntimeSettingsChange && (
						<label className="scenario-field" htmlFor={defaultPctId}>
							<span>Must meet (%)</span>
							<TransactionSlaDecimalInput
								id={defaultPctId}
								className="settings-input"
								aria-label="Default transaction SLA must meet (%)"
								aria-describedby={defaultPctError ? defaultPctErrorId : undefined}
								draftScope={`${draftScope ?? 'sla-panel'}:scenario-pct`}
								value={formatTransactionSlaPctInput(scenarioDefaultPct)}
								placeholder={String(BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT)}
								validateRaw={parseTransactionSlaRequiredMetPct}
								onDraftValidityChange={setDefaultPctError}
								onCommit={raw => {
									const parsed = parseTransactionSlaRequiredMetPct(raw)
									if (!parsed.valid) return
									const next = parsed.pct === undefined
										? resetOverrideField(scenarioRuntimeSettings, 'transaction_sla.default_required_met_pct')
										: setOverrideField(scenarioRuntimeSettings, 'transaction_sla.default_required_met_pct', parsed.pct)
									onScenarioRuntimeSettingsChange(next)
								}}
							/>
						</label>
					)}
				</div>
				{defaultPctError && (
					<small id={defaultPctErrorId} className="error-message" role="alert" data-testid="sla-default-pct-error">
						{defaultPctError}
					</small>
				)}
				<small id={defaultHelpId}>Applies to all groups unless overridden. Leave empty to configure only selected groups or per-transaction targets.</small>
				{defaultMs !== undefined && defaultMs > 0 && scenarioRuntimeDefaultMs !== undefined && scenarioRuntimeDefaultMs > 0 && (
					<small className="form-hint" role="note" data-testid="inline-sla-blanket-precedence">
						Scenario runtime default ({formatTransactionSlaSecondsInput(scenarioRuntimeDefaultMs)} s) is active ahead of this Goal SLA blanket ({formatTransactionSlaSecondsInput(defaultMs)} s).
					</small>
				)}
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
					const summary = groupSummaries[index]
					const expanded = Boolean(expandedGroups[rowKey])
					const showPerTxToggle = Boolean(onGroupRuntimeSettingsChange)
					const clearRowDraft = () => {
						updateDraftState(previous => {
							if (!Object.prototype.hasOwnProperty.call(previous.overrideDrafts, rowKey)) return previous
							const nextOverrides = { ...previous.overrideDrafts }
							delete nextOverrides[rowKey]
							return { ...previous, overrideDrafts: nextOverrides }
						})
					}
					const groupRuntimeDefaultMs = transactionSlaLayerFromOverride(group.runtimeSettings).config?.default_threshold_ms
					return (
						<div className="transaction-sla-group-block" key={group.id ?? `${label}-${index}`}>
							<div className="transaction-sla-group-row" data-scenario-field="run.transaction_sla_group" data-scenario-row-index={index}>
								<div>
									<strong>{label}</strong>
									<span>{group.scriptName || 'Unassigned script'}</span>
									{(summary.scriptSlaCount > 0 || summary.overrideCount > 0) && (
										<span className="transaction-sla-per-tx-summary" data-testid={`sla-group-coverage-${index}`}>
											{summary.scriptSlaCount} script {summary.scriptSlaCount === 1 ? 'SLA' : 'SLAs'} · {summary.overrideCount} {summary.overrideCount === 1 ? 'override' : 'overrides'}
										</span>
									)}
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
									<span className="transaction-sla-effective">
										{groupSummaries[index]?.effectiveDefaultMs !== undefined
											? groupSummaries[index].effectiveDefaultSource === 'group_default'
												? `Runtime default ${formatSeconds(groupSummaries[index].effectiveDefaultMs)}`
												: groupSummaries[index].effectiveDefaultSource === 'script_default'
													? `Script default ${formatSeconds(groupSummaries[index].effectiveDefaultMs)}`
													: `Inherits ${formatSeconds(groupSummaries[index].effectiveDefaultMs)}`
											: 'No SLA'}
									</span>
								)}
								{showPerTxToggle && (
									<button
										type="button"
										className="btn btn-ghost btn-sm"
										aria-expanded={expanded}
										onClick={() => setExpandedGroups(prev => ({ ...prev, [rowKey]: !prev[rowKey] }))}
									>
										{expanded ? 'Hide per-transaction SLAs' : 'Per-transaction SLAs'}
									</button>
								)}
							</div>
							{group.overrideMs !== undefined && group.overrideMs > 0 && groupRuntimeDefaultMs !== undefined && groupRuntimeDefaultMs > 0 && (
								<small className="form-hint" role="note">
									Group runtime default ({formatTransactionSlaSecondsInput(groupRuntimeDefaultMs)} s) applies ahead of this Group SLA blanket ({formatTransactionSlaSecondsInput(group.overrideMs)} s).
								</small>
							)}
							{expanded && onGroupRuntimeSettingsChange && (
								<div className="transaction-sla-group-per-tx" data-testid={`sla-group-per-tx-${index}`}>
									<TransactionSlaOverrideTable
										draftScope={`${draftScope ?? 'sla-panel'}:group:${rowKey}`}
										layerRow={group.runtimeSettings}
										scenarioRow={scenarioRuntimeSettings}
										scriptConfig={group.scriptConfig}
										emittingTransactionNames={group.emittingTransactionNames}
										legacyScenarioBlanketMs={defaultMs}
										legacyGroupBlanketMs={group.overrideMs}
										onSaveTransaction={(txName: string, target: TransactionSLATarget, existingFocusKey?: string) => {
											const key = existingFocusKey ?? txName
											const path = `transaction_sla.transactions.${key}`
											const next = !target.disabled && target.threshold_ms === undefined && target.required_met_pct === undefined
												? resetOverrideField(group.runtimeSettings, path)
												: setOverrideField(group.runtimeSettings, path, target)
											onGroupRuntimeSettingsChange(index, next)
										}}
										onResetTransaction={(txName: string, existingFocusKey?: string) => {
											const path = `transaction_sla.transactions.${existingFocusKey ?? txName}`
											onGroupRuntimeSettingsChange(index, resetOverrideField(group.runtimeSettings, path))
										}}
										onValidationChange={err => {
											setGroupTableErrors(prev => {
												const nextErr = err ?? ''
												if (!nextErr && !(rowKey in prev)) return prev
												if (prev[rowKey] === nextErr) return prev
												const next = { ...prev }
												if (nextErr) next[rowKey] = nextErr
												else delete next[rowKey]
												return next
											})
										}}
									/>
								</div>
							)}
						</div>
					)
				})}
			</div>
		</section>
	)
}
