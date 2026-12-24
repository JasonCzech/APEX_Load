import type { CardBlockId } from './types'

/**
 * Each card's name as its "Add to report" control reads it ("Add SLA margin
 * to report"). The page holds these few words rather than the generated
 * catalog, which would add the whole catalog to the page chunk;
 * cardLabels.test.ts holds them to the catalog's labels.
 */
export const CARD_LABELS: Readonly<Record<CardBlockId, string>> = {
  'card.kpi_scorecard': 'KPI scorecard',
  'card.timeline': 'Synchronized timeline',
  'card.sla_scoreboard': 'SLA scoreboard',
  'card.group_breakdown': 'Group breakdown',
  'card.time_anatomy': 'Time anatomy',
  'card.network_phases': 'Network phases',
  'card.resource_peaks': 'Resource peaks',
  'card.error_patterns': 'Error patterns',
  'card.findings': 'Findings',
  'card.root_cause': 'Root-cause analysis',
  'card.soap_breakdown': 'SOAP breakdown',
  'card.llm': 'LLM inference performance',
  'card.browser': 'Browser metrics',
  'card.browser_findings': 'Browser findings',
  'card.interaction_map': 'Interaction patterns',
  'card.journey_risk': 'Journey risk',
  'card.device_experience': 'Device experience',
  'card.imported_dashboards': 'Imported dashboards',
  'card.planned_observed_load': 'Planned and observed load',
  'card.setup': 'Test setup',
  'card.load_impact': 'Load impact',
  'card.exemplars': 'Trace exemplars',
  'card.iteration_replay': 'Iteration replay',
  'card.sla_margin': 'SLA margin',
  'card.run_shape': 'Run shape',
  'card.goal_attainment': 'Target vs. achieved throughput',
  'card.scalability': 'Scalability curve',
  'card.latency_distribution': 'Latency distribution',
  'card.anatomy_stack': 'Stacked time anatomy',
  'card.connection': 'Connections',
  'card.payload': 'Payload',
  'card.exemplar_scatter': 'Exemplar scatter',
  'card.phases_timeline': 'Network phases over time',
  'card.errors_timeline': 'Errors over time',
  'card.infrastructure_timeline': 'Infrastructure over time',
  'card.errors_state': 'Errors',
  'card.system_under_test': 'System under test',
  'card.targets': 'Targets',
}
