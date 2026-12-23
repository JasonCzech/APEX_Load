import { defineConfig } from '@playwright/test'

// Isolate artifacts when multiple local validation jobs share this checkout.
const outputRoot = process.env.APEXLOAD_E2E_OUTPUT_ROOT || 'test-results'

export default defineConfig({
  testDir: './e2e',
  testMatch: process.env.APEXLOAD_E2E_PROFILE === 'local-auth'
    ? ['**/workflow-admin-support.spec.ts', '**/workflow-har-correlation-studio.spec.ts', '**/workflow-browser-native-waterfall.spec.ts', '**/workflow-browser-native-panels.spec.ts', '**/workflow-run-policy-selection.spec.ts', '**/workflow-telemetry-policy.spec.ts', '**/workflow-telemetry-stages.spec.ts', '**/workflow-telemetry-reevaluation.spec.ts', '**/workflow-correlation-semantics.spec.ts', '**/workflow-joint-evidence.spec.ts', '**/workflow-journeys.spec.ts', '**/workflow-browser-findings.spec.ts', '**/workflow-browser-intelligence.spec.ts', '**/workflow-authoring.spec.ts', '**/workflow-authoring-intent.spec.ts', '**/workflow-recording-review.spec.ts', '**/workflow-review-regressions.spec.ts', '**/workflow-script-editor.spec.ts', '**/workflow-runtime-state.spec.ts', '**/workflow-runtime-overrides.spec.ts', '**/workflow-response-content.spec.ts', '**/workflow-http-version.spec.ts', '**/workflow-http3-authoring.spec.ts', '**/workflow-import-transport.spec.ts', '**/workflow-http-concurrent.spec.ts', '**/workflow-aura-outcomes.spec.ts', '**/workflow-archive-references.spec.ts', '**/workflow-object-activity.spec.ts', '**/workflow-browser-resource-evidence.spec.ts', '**/workflow-retained-resource-inspector.spec.ts', '**/workflow-browser-har.spec.ts', '**/workflow-analysis-preparation.spec.ts', '**/workflow-protocol-diagnostics.spec.ts', '**/workflow-java-representation.spec.ts', '**/workflow-crosscut.spec.ts', '**/workflow-theme-controls.spec.ts', '**/workflow-application-secrets.spec.ts', '**/workflow-scenario-composition.spec.ts', '**/workflow-scenario-data.spec.ts', '**/workflow-project-live-tables.spec.ts', '**/workflow-shared-assets.spec.ts', '**/workflow-linked-data-pools.spec.ts', '**/workflow-script-live-table-link.spec.ts', '**/workflow-live-table-debugger.spec.ts', '**/workflow-scenario-conflict.spec.ts', '**/workflow-script-session.spec.ts', '**/workflow-local-archive-failure.spec.ts', '**/workflow-baseline-comparison.spec.ts', '**/workflow-run-dataset-portability.spec.ts', '**/workflow-rca-investigation.spec.ts', '**/workflow-rca-surfaces.spec.ts', '**/workflow-rca-mappings.spec.ts', '**/workflow-jmeter-fidelity.spec.ts', '**/tier0-bruno-import.spec.ts', '**/workflow-library-assignments.spec.ts', '**/workflow-script-folders.spec.ts', '**/tier0-local-auth.spec.ts', '**/workflow-local-auth.spec.ts', '**/workflow-loadrunner-review.spec.ts', '**/workflow-archive-approval-handoff.spec.ts', '**/workflow-loadrunner-folder.spec.ts', '**/workflow-loadrunner-machine-name.spec.ts', '**/workflow-loadrunner-collection.spec.ts', '**/workflow-import-source.spec.ts', '**/workflow-help.spec.ts', '**/workflow-monitoring.spec.ts', '**/workflow-dynatrace.spec.ts', '**/workflow-prometheus-monitoring.spec.ts', '**/workflow-settings-monitoring.spec.ts', '**/workflow-dashboard.spec.ts', '**/workflow-dashboard-analysis.spec.ts', '**/workflow-command-center.spec.ts', '**/command-center-details.spec.ts', '**/workflow-new-test.spec.ts', '**/workflow-script-settings.spec.ts', '**/workflow-script-sidebars.spec.ts', '**/workflow-debugger-experience.spec.ts', '**/workflow-multi-vuser-debug.spec.ts', '**/workflow-saved-debug-runs.spec.ts', '**/workflow-author-experience.spec.ts', '**/workflow-lifecycle-template.spec.ts', '**/workflow-llm-performance.spec.ts', '**/workflow-ux-consistency.spec.ts']
    : process.env.APEXLOAD_E2E_PROFILE === 'oidc-entra'
      ? '**/tier0-oidc-entra.spec.ts'
      : '**/*.spec.ts',
  testIgnore: process.env.APEXLOAD_E2E_PROFILE === 'local-auth' || process.env.APEXLOAD_E2E_PROFILE === 'oidc-entra'
    ? []
    : ['**/*local-auth.spec.ts', '**/*oidc-entra.spec.ts'],
  fullyParallel: false,
  forbidOnly: Boolean(process.env.CI),
  // A retry hides the first signal the flake policy requires us to log.
  retries: 0,
  workers: 1,
  reporter: process.env.CI
    ? [['line'], ['junit', { outputFile: `${outputRoot}/${process.env.APEXLOAD_E2E_PROFILE || 'dev-admin'}/playwright-junit.xml` }]]
    : 'list',
  outputDir: `${outputRoot}/${process.env.APEXLOAD_E2E_PROFILE || 'dev-admin'}`,
  expect: { timeout: 15_000 },
  use: {
    actionTimeout: 15_000,
    navigationTimeout: 30_000,
    screenshot: 'only-on-failure',
    baseURL: process.env.APEXLOAD_E2E_BASE_URL || 'http://127.0.0.1:18081',
    browserName: 'chromium',
    ignoreHTTPSErrors: process.env.APEXLOAD_E2E_PROFILE === 'oidc-entra',
    // The dashboard formats numbers with `toLocaleString(undefined, …)`, i.e.
    // the browser's own locale, and Chromium takes that from the host's UI
    // language. Specs that assert on rendered numbers would otherwise pass on a
    // hosted en-US runner and fail on a German or French desktop, where a
    // healthy 1234.5 renders as "1.234,5". Pin it so the suite is hermetic.
    locale: 'en-US',
    trace: 'retain-on-failure',
  },
})
