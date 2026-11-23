import { test, expect, type Page } from '@playwright/test'
import axe from 'axe-core'
import { randomUUID } from 'node:crypto'
import type { ScriptDebugRuntimeState } from '../src/types/replay'
import { expectDebugOutcome, login } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

// Deterministic recording/replay fixtures exercise the review UI without
// requiring a headed workstation browser in CI. Go integration tests cover capture.
test('recording review scopes verification to outputs and invalidates changed conversions', async ({ page }, testInfo) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const now = new Date().toISOString()
  const session = { id: 'review-recording', name: 'Checkout', status: 'stopped', start_url: 'https://shop.example', started_at: now, stopped_at: now, capture_har: true, har_available: true, step_count: 2, navigation_count: 1, network_request_count: 2, websocket_count: 0, warning_count: 0, steps: [
    { seq: 1, kind: 'click', title: 'Shop', timestamp: now, element: { text: 'Continue' } },
    { seq: 2, kind: 'click', title: 'Shop', timestamp: now, element: { text: 'Finish journey' } },
  ] }
  const scripts = ['browser', 'http'].map(protocol => ({ name: `Checkout ${protocol}`, protocol, version: '1.0.0', config: {}, init: [{ type: 'think', name: 'Prepare' }], actions: [{ type: protocol === 'browser' ? 'browser_click' : 'request', name: 'Continue' }], teardown: [] }))
  let verification: Record<string, unknown> | undefined
  await page.route('**/api/v1/browser-recorder/sessions/review-recording**', async route => {
    const path = new URL(route.request().url()).pathname
    const response = path.endsWith('/convert/preview') ? { script: scripts[0], scripts, warnings: [], stats: {} }
      : path.endsWith('/verify') ? (() => { verification = route.request().postDataJSON(); return { replay_session_id: verification!.replay_session_id, warnings: [] } })()
      : { session }
    await route.fulfill({ json: response })
  })
  await page.route('**/api/v1/browser-replay/sessions/*', async route => {
    const id = new URL(route.request().url()).pathname.split('/').pop()
    await route.fulfill({ json: { session: { id, status: 'completed', completed_at: now, report: { replay_session_id: id, group: 'Checkout http', protocol: 'http', script_hash: 'fixture-output-hash', started_at: now, completed_at: now, success: true, events: [] } } } })
  })
  await page.goto('/#/recorder-panel?session=review-recording')
  await expect(page.getByText('Finish journey', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: 'Preview conversion', exact: true }).click()
  await expect(page.getByRole('region', { name: 'Output 2: Checkout http' })).toBeVisible()
  await page.getByRole('button', { name: 'Verify output 2', exact: true }).click()
  await expect(page.getByText('Verification passed for this conversion', { exact: true })).toBeVisible()
  expect(verification?.script_index).toBe(1)
  expect(verification?.conversion).toMatchObject({ expected_script_count: 2 })
  await expect(page.getByRole('button', { name: 'Save unverified draft', exact: true })).toBeVisible()
  await page.getByLabel('Parameterize inputs', { exact: true }).check()
  await expect(page.getByText('Verification passed for this conversion', { exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Verify output 2', exact: true })).toBeDisabled()
  await page.screenshot({ path: testInfo.outputPath('recording-output-review.png'), fullPage: true })
  // The review is unsaved, so reloading asks the browser's leave question; a
  // reload that does not ask fails here rather than at the test timeout.
  const leavePrompt = page.waitForEvent('dialog', { timeout: 10_000 }).then(async dialog => {
    const type = dialog.type()
    await dialog.accept()
    return type
  })
  await page.reload()
  expect(await leavePrompt).toBe('beforeunload')
  await expect(page.getByText('Previous recording verification', { exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Save unverified draft', exact: true })).toBeVisible()
})

test('a narrow browser cockpit keeps assertion evidence and the captured viewport readable', async ({ page }, testInfo) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const { createWorkspace, scopeQuery } = await import('./support/workspace')
  const workspace = await createWorkspace(request)
  const script = { name: 'Browser evidence layout', version: '1.0.0', protocol: 'browser', config: {}, actions: [{ name: 'Check greeting', type: 'browser_wait', selector: '#result' }] }
  const created = await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script } })
  expect(created.ok(), await created.text()).toBeTruthy()
  const payload = await created.json()
  const id = payload.script?.id || payload.id
  const now = new Date().toISOString()
  const event = { action_index: 0, phase: 'action', action_name: 'Check greeting', action_type: 'browser_wait', selector: '#result', target: '#result', success: false, started_at: now, completed_at: now, error_message: 'Greeting did not match', protocol_evidence: { assertion_failure: { type: 'element_text_contains', expected: 'Welcome operator', actual: 'Hello operator' } }, screenshot_base64: 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO7Z0nQAAAAASUVORK5CYII=' }
  await page.route(`**/api/v1/scripts/${id}/debug/sessions`, async route => {
    const sessionId = route.request().postDataJSON().replay_session_id
    const report = { replay_session_id: sessionId, group: 'Browser evidence layout', protocol: 'browser', started_at: now, completed_at: now, success: false, events: [event] }
    const sessionIncarnation = randomUUID()
    const runtimeState = { version: 1, kind: 'full', session_id: sessionId,
      session_incarnation: sessionIncarnation, state_revision: '1', state: 'unavailable',
      reason: 'session_terminal', snapshot: null } satisfies ScriptDebugRuntimeState
    await route.fulfill({ json: { debug_session_id: sessionId, replay_session_id: sessionId,
      session: { id: sessionId, session_incarnation: sessionIncarnation, state_revision: '1',
        runtime_state: runtimeState, status: 'failed', completed_at: now, report } } })
  })
  await page.setViewportSize({ width: 700, height: 1000 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  await expectDebugOutcome(page, 'failed')
  const cockpit = page.locator('.script-browser-evidence')
  await expect(cockpit.locator('[aria-label="Assertion result"]')).toContainText('Hello operator')
  // After a finished run the Debug dropdown is closed and ready to start another run.
  const runTrigger = page.locator('.topbar-debug-action-run')
  await expect(runTrigger).toBeEnabled()
  await expect(runTrigger).toHaveAttribute('aria-haspopup', 'menu')
  await expect(runTrigger).toHaveAttribute('aria-expanded', 'false')
  const bounds = await cockpit.boundingBox()
  const viewport = await cockpit.locator('.selected-evidence-screenshot').boundingBox()
  expect(viewport!.width).toBeGreaterThan(bounds!.width * 0.8)
  await page.screenshot({ path: testInfo.outputPath('browser-evidence-narrow.png'), fullPage: true })
})

async function waitForAnimationsSettled(page: Page) {
  await page.waitForFunction(() => document.getAnimations().every(
    animation => animation.playState !== 'running' || animation.effect?.getComputedTiming().iterations === Infinity,
  ))
}

async function scrollStudioToTop(page: Page) {
  await page.evaluate(() => {
    window.scrollTo(0, 0)
    document.querySelector('.main-content')?.scrollTo(0, 0)
  })
}

async function runRecordingAxeScan(page: Page, theme: 'dark' | 'light', label: string) {
  await page.getByRole('combobox', { name: 'Dashboard color theme' }).selectOption(theme)
  await page.waitForFunction(expectedTheme => document.documentElement.dataset.theme === expectedTheme, theme)
  await waitForAnimationsSettled(page)
  const violations = await page.evaluate(async () => (
    await (window as typeof window & { axe: typeof axe }).axe.run('.recording-studio', {
      runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa'] },
    })
  ).violations)
  expect(violations, `axe violations in ${label} (${theme})`).toEqual([])
}

test('Recording Studio passes WCAG 2.1 AA in dark and light themes across Setup, Capture, and Tabbed Review with stage focus, contextual help, and Visual Editor return', async ({ page }, testInfo) => {
  await page.addInitScript({ content: axe.source })
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const workspace = await createWorkspace(page.context().request)
  const now = new Date().toISOString()
  const sessionId = 'e2e-wiki-session'
  let sessionState: 'none' | 'recording' | 'stopped' = 'none'
  const capturedSteps = [
    {
      seq: 1,
      kind: 'goto',
      title: 'Navigate to Wikipedia',
      url: 'https://en.wikipedia.org/wiki/Main_Page',
      timestamp: now,
      section: 'actions',
    },
    {
      seq: 2,
      kind: 'click',
      title: 'Wikipedia',
      url: 'https://en.wikipedia.org/wiki/Main_Page',
      timestamp: now,
      section: 'actions',
      transaction: 'Browse_Article',
      element: { tag: 'a', text: 'Contents', role: 'link', selector: '#n-contents a' },
      candidates: [
        { kind: 'role', value: 'getByRole("link", { name: "Contents" })', confidence: 0.96 },
        { kind: 'css', value: '#n-contents a', confidence: 0.88 },
      ],
    },
  ]

  const buildSession = () => ({
    id: sessionId,
    name: 'Wikipedia Flow',
    status: sessionState === 'recording' ? 'recording' : 'stopped',
    start_url: 'https://en.wikipedia.org/wiki/Main_Page',
    current_url: 'https://en.wikipedia.org/wiki/Wikipedia:Contents',
    started_at: now,
    ...(sessionState === 'stopped' ? { stopped_at: now } : {}),
    capture_har: true,
    har_available: true,
    step_count: capturedSteps.length,
    navigation_count: 1,
    network_request_count: 6,
    websocket_count: 0,
    warning_count: 0,
    steps: capturedSteps,
  })

  const convertedScript = {
    name: 'Wikipedia Flow',
    protocol: 'browser',
    version: '1.0.0',
    config: {},
    init: [],
    actions: [
      { type: 'browser_navigate', name: 'Open Main Page', url: 'https://en.wikipedia.org/wiki/Main_Page' },
      { type: 'browser_click', name: 'Open Contents', selector: '#n-contents a', transaction: 'Browse_Article' },
    ],
    teardown: [],
  }

  // Playwright matches routes LIFO, so **/api/v1/recorder/status** registered below takes precedence.
  await page.route('**/api/v1/recorder**', route => {
    const url = new URL(route.request().url())
    if (url.pathname === '/api/v1/recorder') return route.fulfill({ json: { sessions: [], count: 0 } })
    return route.fallback()
  })
  await page.route(`**/api/v1/projects/${workspace.projectId}/recording-profiles**`, route =>
    route.fulfill({
      json: {
        profiles: [
          {
            id: 'prof-wiki',
            name: 'Wikipedia strict profile',
            http_script_level: 'url',
            include_hosts: ['*.wikipedia.org'],
            exclude_hosts: ['metrics.wikimedia.org'],
            scrub_sensitive: true,
          },
        ],
      },
    }),
  )
  await page.route('**/api/v1/browser-recorder/storage-states**', route =>
    route.fulfill({ json: { states: [], count: 0 } }),
  )
  await page.route('**/api/v1/browser-recorder/devices**', route =>
    route.fulfill({ json: { devices: [] } }),
  )
  await page.route('**/api/v1/browser-recorder/sessions**', async route => {
    const req = route.request()
    const path = new URL(req.url()).pathname
    if (path === '/api/v1/browser-recorder/sessions' && req.method() === 'POST') {
      sessionState = 'recording'
      return route.fulfill({ status: 201, json: { session: buildSession() } })
    }
    if (path === '/api/v1/browser-recorder/sessions' && req.method() === 'GET') {
      return route.fulfill({ json: { sessions: sessionState === 'none' ? [] : [buildSession()], count: sessionState === 'none' ? 0 : 1 } })
    }
    if (path === `/api/v1/browser-recorder/sessions/${sessionId}/stop` && req.method() === 'POST') {
      sessionState = 'stopped'
      return route.fulfill({ json: { session: buildSession() } })
    }
    if (path === `/api/v1/browser-recorder/sessions/${sessionId}/convert/preview` && req.method() === 'POST') {
      return route.fulfill({
        json: {
          script: convertedScript,
          scripts: [convertedScript],
          http_script: {
            name: 'Wikipedia Flow (HTTP)',
            protocol: 'http',
            version: '1.0.0',
            config: {},
            init: [],
            actions: [{ type: 'request', name: 'Open Main Page', method: 'GET', url: 'https://en.wikipedia.org/wiki/Main_Page' }],
            teardown: [],
          },
          warnings: [],
          correlations: [{ name: 'centralAuthToken', extract_type: 'header', source: 'response', pre_applied: false, used_in_seqs: [2] }],
          parameterization: {
            summary: { total: 1, by_kind: { data_param: 1 }, auto_apply_count: 0, review_count: 1, high_risk_count: 0 },
            suggestions: [
              {
                id: 'param-1',
                kind: 'data_param',
                var_name: 'articleSlug',
                replacement: '{{data.articleSlug}}',
                sample_value: 'Main_Page',
                confidence: 0.94,
                rule_id: 'url-segment',
                rationale: 'Article path segment varies by user journey.',
                auto_apply: false,
                high_risk: false,
                locations: [{ section: 'actions', action_index: 0, action_name: 'Open Main Page', field: 'url' }],
              },
            ],
          },
          secret_binding_requirements: [],
          stats: { step_count: 2 },
        },
      })
    }
    if (path === `/api/v1/browser-recorder/sessions/${sessionId}` && req.method() === 'GET') {
      return route.fulfill({ json: { session: buildSession() } })
    }
    if (path === `/api/v1/browser-recorder/sessions/${sessionId}/transactions/suggestions` && req.method() === 'GET') {
      return route.fulfill({ json: { suggestions: [] } })
    }
    return route.fallback()
  })

  await page.route('**/api/v1/recorder/status**', route =>
    route.fulfill({
      json: {
        available: true,
        local_client: true,
        proxy: { available: false, reason_code: 'loopback_only' },
        browser: {
          availability: { available: true },
          active: sessionState === 'recording' ? buildSession() : null,
        },
      },
    }),
  )

  await page.setViewportSize({ width: 1440, height: 960 })
  await page.goto(`/#/scripts?mode=record&method=browser&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()

  const studio = page.locator('.recording-studio')
  await expect(studio.getByRole('heading', { name: 'Set up browser recording' })).toBeVisible()
  await expect(studio.getByRole('group', { name: 'Recording method' })).toBeVisible()

  // Open an InfoPopover in Setup and verify right rail Help updates without stealing popover focus.
  await studio.getByRole('button', { name: 'Advanced options' }).click()
  const scrubHelpBtn = studio.getByRole('button', { name: 'About scrub sensitive credentials and headers' })
  await scrubHelpBtn.click()
  const scrubDialog = page.getByRole('dialog', { name: 'Scrub sensitive credentials' })
  await expect(scrubDialog).toBeVisible()
  const rightRail = page.getByRole('complementary', { name: 'Recording companion' })
  await expect(rightRail).toBeVisible()
  await expect(rightRail).toContainText('Scrub sensitive credentials')
  await expect(scrubDialog).toBeFocused()

  // Open Manage profiles modal, open a modal InfoPopover, verify Escape closes only the popover.
  await studio.getByRole('button', { name: 'Manage profiles' }).click()
  const profilesDialog = page.getByRole('dialog', { name: /Recording profiles/i })
  await expect(profilesDialog).toBeVisible()
  await profilesDialog.getByRole('button', { name: 'Wikipedia strict profile' }).click()
  await profilesDialog.getByRole('button', { name: 'About HTTP script level' }).click()
  await expect(page.getByRole('dialog', { name: 'HTTP script level' })).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog', { name: 'HTTP script level' })).toHaveCount(0)
  await expect(profilesDialog).toBeVisible()
  await profilesDialog.getByRole('button', { name: 'Close recording profiles dialog' }).click()

  // Verify Setup WCAG 2.1 AA in dark & light themes + capture evidence.
  await runRecordingAxeScan(page, 'dark', 'Setup')
  await page.screenshot({ path: testInfo.outputPath('recording-setup-dark.png'), fullPage: true })
  await runRecordingAxeScan(page, 'light', 'Setup')
  await page.screenshot({ path: testInfo.outputPath('recording-setup-light.png'), fullPage: true })
  await runRecordingAxeScan(page, 'dark', 'Setup-restore-dark')

  // Transition Setup -> Capture and verify focus moves to Capture stage heading.
  await studio.getByRole('textbox', { name: 'Start URL address' }).fill('en.wikipedia.org/wiki/Main_Page')
  await studio.getByRole('textbox', { name: 'Session name' }).fill('Wikipedia Flow')
  await studio.getByRole('button', { name: 'Start browser recording' }).click()
  const captureHeading = studio.getByRole('heading', { name: 'Live browser capture' })
  await expect(captureHeading).toBeVisible()
  await expect(captureHeading).toBeFocused()
  await runRecordingAxeScan(page, 'dark', 'Active Capture')
  await page.screenshot({ path: testInfo.outputPath('recording-capture-dark.png'), fullPage: true })
  await runRecordingAxeScan(page, 'light', 'Active Capture')

  // Transition Capture -> Review and verify focus moves to Review stage heading.
  await studio.getByRole('button', { name: 'Stop recording' }).click()
  const reviewHeading = studio.getByRole('heading', { name: 'Review recorded script' })
  await expect(reviewHeading).toBeVisible()
  await expect(reviewHeading).toBeFocused()

  // Convert preview and inspect Tabbed Review + Details rail + sentence-case labels.
  await studio.getByRole('button', { name: 'Preview conversion', exact: true }).first().click()
  await expect(studio.getByRole('region', { name: 'Output 1: Wikipedia Flow' })).toBeVisible()
  await studio.getByRole('textbox', { name: 'Script name' }).fill('Wikipedia Flow Renamed')
  await expect(studio.getByRole('region', { name: 'Output 1: Wikipedia Flow Renamed' })).toBeVisible()

  await scrollStudioToTop(page)
  await runRecordingAxeScan(page, 'dark', 'Tabbed Review')
  await page.screenshot({ path: testInfo.outputPath('recording-review-dark.png'), fullPage: true })
  await runRecordingAxeScan(page, 'light', 'Tabbed Review')
  await scrollStudioToTop(page)
  await page.screenshot({ path: testInfo.outputPath('recording-review-light.png'), fullPage: true })
  await runRecordingAxeScan(page, 'dark', 'Tabbed Review-restore-dark')

  await studio.getByRole('tab', { name: /Captured steps/ }).click()
  await studio.getByRole('button', { name: /Contents/ }).first().click()
  await expect(rightRail).toContainText('#n-contents a')

  await studio.getByRole('tab', { name: /Data & parameters/ }).click()
  const dataPanel = studio.getByRole('tabpanel', { name: /Data & parameters/ })
  await expect(dataPanel.getByRole('list', { name: 'HTTP correlation findings' }).getByText('{{var.centralAuthToken}}')).toBeVisible()
  await expect(dataPanel.getByText('articleSlug', { exact: true })).toBeVisible()
  await expect(dataPanel.getByText('Data parameters')).toBeVisible()
  await expect(dataPanel.getByRole('button', { name: /^Apply selected/ })).toBeVisible()

  // Visual Editor round-trip retains review state cleanly on Back to recording review.
  await studio.getByRole('tab', { name: /^Review/ }).click()
  await studio.getByRole('button', { name: 'Open in Visual Editor' }).click()
  await expect(page.getByRole('button', { name: 'Back to recording review' })).toBeVisible()
  await page.getByRole('button', { name: 'Back to recording review' }).click()
  const leaveDialog = page.getByRole('dialog', { name: 'Unsaved changes' })
  await expect(leaveDialog).toBeVisible()
  await leaveDialog.getByRole('button', { name: 'Discard changes', exact: true }).click()
  await expect(reviewHeading).toBeVisible()
  await expect(studio.getByRole('textbox', { name: 'Script name' })).toHaveValue('Wikipedia Flow Renamed')

  // Narrow viewport reflow check.
  await page.setViewportSize({ width: 900, height: 800 })
  await scrollStudioToTop(page)
  await waitForAnimationsSettled(page)
  await expect(studio.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).resolves.toBe(true)
  await expect(page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1)).resolves.toBe(true)
  await page.screenshot({ path: testInfo.outputPath('recording-narrow.png'), fullPage: true })
})
