import { createServer } from 'node:http'
import { join } from 'node:path'
import { type AddressInfo } from 'node:net'
import { test, expect, idOf, json, login } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

test.beforeEach(async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
})

test('Admin support channel Entra setup, floating launcher, native dialog, and triage inbox', async ({ page }) => {
  let tokenCalls = 0
  let webhookCalls = 0
  let lastAuthHeader = ''
  let lastCardBody = ''

  const mockServer = createServer((req, res) => {
    const chunks: Buffer[] = []
    req.on('data', chunk => chunks.push(Buffer.from(chunk)))
    req.on('end', () => {
      const body = Buffer.concat(chunks).toString('utf8')
      if (req.method === 'POST' && req.url?.endsWith('/oauth2/v2.0/token')) {
        const params = new URLSearchParams(body)
        if (
          params.get('grant_type') !== 'client_credentials'
          || !params.get('client_secret')
          || !params.get('scope')?.includes('https://service.flow.microsoft.com/.default')
        ) {
          res.writeHead(400, { 'Content-Type': 'application/json' })
          res.end(JSON.stringify({ error: 'invalid_grant' }))
          return
        }
        tokenCalls += 1
        res.writeHead(200, { 'Content-Type': 'application/json' })
        res.end(JSON.stringify({
          token_type: 'Bearer',
          expires_in: 3600,
          access_token: `entra-e2e-token-${tokenCalls}`,
        }))
        return
      }
      if (req.method === 'POST' && req.url === '/workflows/teams-trigger') {
        lastAuthHeader = String(req.headers.authorization || '')
        if (!lastAuthHeader.startsWith('Bearer entra-e2e-token-')) {
          res.writeHead(401, { 'Content-Type': 'text/plain' })
          res.end('missing bearer token')
          return
        }
        webhookCalls += 1
        lastCardBody = body
        res.writeHead(202)
        res.end()
        return
      }
      res.writeHead(404)
      res.end()
    })
  })

  await new Promise<void>(resolve => mockServer.listen(0, '127.0.0.1', () => resolve()))
  const mockPort = (mockServer.address() as AddressInfo).port
  const mockOrigin = `http://127.0.0.1:${mockPort}`
  const screenshotDir = process.env.APEXLOAD_CAPTURE_SUPPORT_SCREENSHOTS_DIR || ''

  try {
    const workspace = await createWorkspace(page.context().request)
    await page.setViewportSize({ width: 1360, height: 940 })
    await page.goto(`/#/dashboard?${scopeQuery(workspace)}`)

    // 1. Unconfigured system_admin sees "Set up admin support" floating shortcut.
    const setupLink = page.getByTestId('admin-support-setup-link')
    await expect(setupLink).toBeVisible()
    await setupLink.click()
    await expect(page).toHaveURL(/setting=admin-support/)
    await expect(setupLink).toBeHidden()
    await expect(page.getByRole('heading', { name: 'Admin support channel', exact: true })).toBeVisible()

    // 2. Configure Entra OAuth2 + channel metadata and save system settings.
    const baseURL = new URL(page.url()).origin
    const panel = page.locator('#settings-integrations-panel-admin-support')
    await panel.getByLabel('Enable admin support channel').check()
    await panel.getByLabel('Dashboard base URL').fill(baseURL)
    await panel.getByLabel('Channel label').fill('#apex-admin-triage')
    await panel.getByLabel('Operator guidance').fill('Include the active run or script ID when reporting an issue.')
    await panel.getByLabel('Tenant ID').fill('11111111-2222-3333-4444-555555555555')
    await panel.getByLabel('Client ID').fill('aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee')
    await panel.getByLabel('Authority base URL').fill(mockOrigin)

    await page.getByRole('button', { name: 'Save pending settings', exact: true }).click()
    await expect(page.getByText('Settings saved.')).toBeVisible()

    // 3. Store sealed client secret + webhook URL and send test card.
    await panel.getByLabel('Stored client secret').fill('e2e-entra-client-secret-value')
    await panel.getByRole('button', { name: 'Save client secret', exact: true }).click()
    await expect(panel.getByText('Stored Microsoft Entra client secret saved.')).toBeVisible()

    await panel.getByLabel('Stored webhook URL').fill(`${mockOrigin}/workflows/teams-trigger`)
    await panel.getByRole('button', { name: 'Save webhook URL', exact: true }).click()
    await expect(panel.getByText('Stored Teams Workflows webhook URL saved.')).toBeVisible()

    await panel.getByRole('button', { name: 'Send test card', exact: true }).click()
    await expect(page.getByTestId('admin-support-test-result')).toContainText('Test card accepted')
    expect(tokenCalls).toBe(1)
    expect(webhookCalls).toBe(1)
    expect(lastAuthHeader).toBe('Bearer entra-e2e-token-1')

    // 4. Open Ask admin from Scripts page, verify dirty-draft guard + diagnostics preview + live route/scope capture, and submit.
    await page.goto(`/#/scripts?${scopeQuery(workspace)}`)
    const launcher = page.getByTestId('admin-support-launcher')
    await expect(launcher).toBeVisible()
    await launcher.click()

    const dialog = page.locator('dialog.admin-support-dialog')
    await expect(dialog).toBeVisible()
    await expect(dialog.getByText('Include the active run or script ID when reporting an issue.')).toBeVisible()

    await dialog.getByLabel('Report a bug').check()
    await dialog.getByLabel('High').check()
    await dialog.getByLabel('Summary *').fill('Pool drain stuck at 1 pod in E2E')
    await dialog.getByLabel('Details *').fill('Verified end-to-end Ask admin submission with Microsoft Entra bearer authentication.')
    await dialog.getByLabel('Additional contact handle (optional)').fill('@dana.ops')

    // Escape on dirty draft activates discard confirmation rather than losing draft!
    await page.keyboard.press('Escape')
    await expect(dialog.getByRole('button', { name: 'Keep editing', exact: true })).toBeVisible()
    await dialog.getByRole('button', { name: 'Keep editing', exact: true }).click()

    await dialog.locator('summary', { hasText: 'Preview attached diagnostics' }).click()
    await expect(dialog.getByText(/Browser & session evidence:/)).toBeVisible()

    if (screenshotDir) {
      await page.screenshot({ path: join(screenshotDir, 'admin-support-dialog.png') })
    }

    await dialog.getByRole('button', { name: 'Send request', exact: true }).click()
    const confirmation = dialog.getByTestId('admin-support-confirmation')
    await expect(confirmation).toContainText('Request handed off to Microsoft Teams')

    // Cached Entra token reused (tokenCalls still 1), webhookCalls incremented to 2, zero logs in Teams card!
    expect(tokenCalls).toBe(1)
    expect(webhookCalls).toBe(2)
    expect(lastCardBody).toContain('Pool drain stuck at 1 pod in E2E')
    expect(lastCardBody).toContain('#/scripts')
    expect(lastCardBody).not.toContain('client_errors')

    // 5. Deep-link into triage inbox, inspect Client-reported (unverified) badge, and transition Open -> Acknowledged -> Resolved.
    await confirmation.getByRole('link', { name: 'Open in admin inbox', exact: true }).click()
    await expect(page).toHaveURL(/setting=admin-support/)
    await expect(page).toHaveURL(/resourceId=sup_/)
    await expect(page).toHaveURL(new RegExp(`projectId=${workspace.projectId}`))

    const inspector = page.getByTestId('admin-support-inspector')
    await expect(inspector).toBeVisible()
    await expect(inspector.getByText('Client-reported (unverified)', { exact: true })).toBeVisible()

    await inspector.getByRole('button', { name: 'Mark acknowledged', exact: true }).click()
    await expect(page.getByText(/marked acknowledged\./)).toBeVisible()
    await expect(inspector.getByText('Client-reported (unverified)', { exact: true })).toBeVisible()

    await inspector.getByRole('button', { name: 'Mark resolved', exact: true }).click()
    await expect(page.getByText(/marked resolved\./)).toBeVisible()
    await expect(inspector.getByRole('button', { name: 'Copy bundle JSON', exact: true })).toBeVisible()

    // Toggling Close -> Inspect bundle preserves &resourceId=sup_... in the route hash cleanly.
    await inspector.getByRole('button', { name: 'Close', exact: true }).click()
    await expect(page).not.toHaveURL(/resourceId=sup_/)
    await page.getByRole('button', { name: 'Inspect bundle', exact: true }).click()
    await expect(page).toHaveURL(/resourceId=sup_/)
    await expect(inspector).toBeVisible()

    if (screenshotDir) {
      await page.screenshot({ path: join(screenshotDir, 'admin-support-inbox.png') })
    }

    // 6. Verify AI companion "Ask administrator" handoff in Script Editor (prefills field context + saved scriptId, allowed even while Allow AI and MCP agent requests is off).
    const scriptId = idOf(await json(await page.context().request.post('/api/v1/scripts', {
      data: {
        project_id: workspace.projectId,
        script: {
          name: 'Support_Companion_Handoff',
          version: '1.0',
          protocol: 'http',
          config: { base_url: 'http://127.0.0.1:8080' },
          actions: [{ name: 'HealthCheck', type: 'request', method: 'GET', target: '/health' }],
        },
      },
    })))
    await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)
    await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Author', exact: true }).click()
    await page.getByRole('tab', { name: 'Runtime settings', exact: true }).click()
    await page.getByTestId('runtime-settings-canonical-group-security_proxy_auth').click()
    const tlsTab = page.getByRole('tab', { name: 'HTTP TLS', exact: true })
    if (await tlsTab.isVisible()) await tlsTab.click()
    const minTlsSelect = page.locator('[data-catalog-path="config.http.tls.min_version"] select')
    await minTlsSelect.scrollIntoViewIfNeeded()
    await minTlsSelect.focus()

    const sidebar = page.locator('#script-details-panel')
    await sidebar.getByRole('tab', { name: 'Agent', exact: true }).click()
    const askAdminBtn = sidebar.getByTestId('runtime-agent-ask-admin')
    await expect(askAdminBtn).toBeVisible()
    await askAdminBtn.click()

    await expect(dialog).toBeVisible()
    await expect(dialog.getByLabel('Summary *')).toHaveValue(/Help with Minimum TLS version/i)
    await dialog.getByLabel('Details *').fill('Escalating TLS handshake configuration question for production target.')
    await dialog.getByRole('button', { name: 'Send request', exact: true }).click()
    await expect(dialog.getByTestId('admin-support-confirmation')).toContainText('Request handed off to Microsoft Teams')
    expect(webhookCalls).toBe(3)
    const parsedCard = JSON.parse(lastCardBody) as {
      attachments?: Array<{ content?: { body?: Array<{ type?: string; facts?: Array<{ title?: string; value?: string }> }> } }>
    }
    const cardFacts = parsedCard.attachments?.[0]?.content?.body?.find(item => item.type === 'FactSet')?.facts ?? []
    expect(cardFacts.find(f => f.title === 'Source')?.value).toBe('AI Companion escalation \\(web\\)')
    expect(cardFacts.find(f => f.title === 'Verified context')?.value).toContain(`Script: ${scriptId}`)
  } finally {
    await new Promise<void>(resolve => mockServer.close(() => resolve()))
  }
})
