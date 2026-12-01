// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { EditorView } from '@codemirror/view'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ActionBodyWorkspace } from './ActionBodyWorkspace'
import { AuraEnvelopeDraftContext, type AuraEnvelopeDraftOwner } from './AuraEnvelopeEditorDrafts'
import { CatalogFieldDraftContext } from './catalogFieldDrafts'
import { ReferenceFieldContext } from './referenceFieldContext'
import { buildReferenceScope } from './referenceScopeModel'
import type { ScriptActionDefinition, ScriptDefinition } from '../types/scripts'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('ActionBodyWorkspace', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })
  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  it('edits a multipart body as fields', () => {
    const action: ScriptActionDefinition = {
      name: 'upload', type: 'request', method: 'POST', target: '/upload',
      body_multipart: { parts: [{ name: 'title', value: 'Report' }, { name: 'doc', filename: 'a.bin', value: '{{file.upload_doc}}' }] },
    }
    const onUpdate = vi.fn()
    act(() => root.render(<ActionBodyWorkspace action={action} index={0} path="script.actions[0]" parameters={[]}
      script={{ name: 's', protocol: 'http', actions: [action], data_sources: [{ name: 'upload_doc', type: 'file' }] } as never}
      onUpdate={onUpdate} onParameterize={vi.fn()} />))
    expect(container.textContent).toContain('Request body (multipart form)')
    expect(container.querySelector('[aria-label="Request body"]')).toBeNull()
    expect((container.querySelector('select[aria-label="Field 2 content"]') as HTMLSelectElement).value).toBe('upload_doc')
    act(() => (container.querySelector('button[aria-label="Remove Field 1"]') as HTMLButtonElement).click())
    expect(onUpdate).toHaveBeenLastCalledWith('body_multipart', { parts: [action.body_multipart!.parts[1]] })
  })

  it('goes back to a plain body when the last field is removed or on request', () => {
    const action: ScriptActionDefinition = { name: 'upload', type: 'request', method: 'POST', target: '/upload', body_multipart: { parts: [{ name: 'only', value: 'x' }] } }
    const onUpdate = vi.fn()
    act(() => root.render(<ActionBodyWorkspace action={action} index={0} path="script.actions[0]" parameters={[]} onUpdate={onUpdate} onParameterize={vi.fn()} />))
    act(() => (container.querySelector('button[aria-label="Remove Field 1"]') as HTMLButtonElement).click())
    expect(onUpdate).toHaveBeenLastCalledWith('body_multipart', undefined)
    onUpdate.mockClear()
    const plain = Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent === 'Use a plain body instead')!
    act(() => plain.click())
    expect(onUpdate).toHaveBeenLastCalledWith('body_multipart', undefined)
  })

  it('lets Tab move focus out of the body editor instead of indenting, when turned on', () => {
    window.localStorage.removeItem('apexload.script-editor.tab-moves-focus')
    const action: ScriptActionDefinition = { name: 'post', type: 'request', method: 'POST', target: '/x', body: 'a=1' }
    const onUpdate = vi.fn()
    act(() => root.render(<ActionBodyWorkspace action={action} index={0} path="script.actions[0]" parameters={[]} onUpdate={onUpdate} onParameterize={vi.fn()} />))
    const toggle = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(candidate => candidate.textContent?.startsWith('Tab moves focus'))!
    const hint = () => container.querySelector('[data-testid="request-body-keyboard-hint"]')!.textContent
    const pressTab = () => {
      const content = container.querySelector<HTMLElement>('.cm-content')!
      const event = new KeyboardEvent('keydown', { key: 'Tab', keyCode: 9, bubbles: true, cancelable: true })
      act(() => { content.dispatchEvent(event) })
      return event.defaultPrevented
    }
    expect(toggle().getAttribute('aria-pressed')).toBe('false')
    expect(hint()).toContain('Press Esc, then Tab')
    // By default the editor keeps Tab for indenting.
    expect(pressTab()).toBe(true)

    act(() => toggle().click())
    expect(toggle().getAttribute('aria-pressed')).toBe('true')
    expect(toggle().textContent).toBe('Tab moves focus: On')
    expect(hint()).toContain('Tab moves focus out of the editor')
    // The browser's own Tab handling (focus moves on) is left alone.
    expect(pressTab()).toBe(false)
    expect(window.localStorage.getItem('apexload.script-editor.tab-moves-focus')).toBe('on')
    window.localStorage.removeItem('apexload.script-editor.tab-moves-focus')
  })

  it('switches an empty body to multipart fields', () => {
    const action: ScriptActionDefinition = { name: 'upload', type: 'request', method: 'POST', target: '/upload' }
    const onUpdate = vi.fn()
    act(() => root.render(<ActionBodyWorkspace action={action} index={0} path="script.actions[0]" parameters={[]} onUpdate={onUpdate} onParameterize={vi.fn()} />))
    const button = Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent === 'Use multipart form fields')!
    act(() => button.click())
    expect(onUpdate).toHaveBeenCalledWith('body_multipart', { parts: [{ name: 'field_1', value: '' }] })
  })

  it('defaults /aura form requests to the decoded Aura envelope view and toggles cleanly to raw form body', () => {
    const action: ScriptActionDefinition = {
      name: 'Search Customers',
      type: 'POST',
      method: 'POST',
      target: '/aura?r=7&aura.ApexAction.execute=1',
      body: 'message=%7B%22actions%22%3A%5B%7B%22id%22%3A%221%3Ba%22%2C%22descriptor%22%3A%22aura%3A%2F%2FApexActionController%2FACTION%24execute%22%2C%22params%22%3A%7B%22classname%22%3A%22SearchCtrl%22%2C%22method%22%3A%22find%22%7D%7D%5D%7D&aura.pageURI=%2Flightning%2Fpage%2Fhome&aura.token={{var.aura_token}}',
    }
    const onUpdate = vi.fn()
    act(() => root.render(<ActionBodyWorkspace action={action} index={0} path="script.actions[0]" parameters={[]} onUpdate={onUpdate} onParameterize={vi.fn()} />))
    expect(container.querySelector('[aria-label="Aura envelope"]')).not.toBeNull()
    expect(container.textContent).toContain('SearchCtrl.find')

    const rawBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Raw form body')!
    act(() => rawBtn.click())
    expect(container.querySelector('[aria-label="Aura envelope"]')).toBeNull()
    expect(container.querySelector('[aria-label="Request body"]')).not.toBeNull()
  })

  it('warns in raw form body that a raw edit leaves the step\'s unapplied Aura edits no longer applying', () => {
    const action: ScriptActionDefinition = {
      name: 'Aura_Record',
      type: 'POST',
      method: 'POST',
      target: '/aura',
      body: `message=${encodeURIComponent(JSON.stringify({ actions: [{ id: '1;a', descriptor: 'aura://RecordUiController/ACTION$getRecord', params: { recordId: '001OLD' } }] }))}&aura.token={{var.aura_token}}`,
    }
    const owner = (params: Record<number, string>): AuraEnvelopeDraftOwner => ({ drafts: { params, context: null }, stale: false, staleMessage: '', change: vi.fn() })
    const show = (draftOwner: AuraEnvelopeDraftOwner) => act(() => root.render(<AuraEnvelopeDraftContext.Provider value={draftOwner}><ActionBodyWorkspace action={action} index={0} path="script.actions[0]" parameters={[]} onUpdate={vi.fn()} onParameterize={vi.fn()} /></AuraEnvelopeDraftContext.Provider>))
    show(owner({ 0: '{"recordId":"001NEW"}' }))
    act(() => Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Raw form body')!.click())
    expect(container.textContent).toContain('This step has Aura envelope edits that are not applied')
    show(owner({}))
    expect(container.textContent).not.toContain('This step has Aura envelope edits that are not applied')
  })

  it('emits template tokens on CodeMirror docChanged and selection changes without keyup', () => {
    const initialBody = '{"token":"{{var.init}}"}'
    const action: ScriptActionDefinition = { name: 'post', type: 'request', method: 'POST', target: '/x', body: initialBody }
    const onTemplateTokenChange = vi.fn()
    act(() => root.render(
      <ActionBodyWorkspace
        action={action}
        index={0}
        path="script.actions[0]"
        parameters={[]}
        onUpdate={vi.fn()}
        onParameterize={vi.fn()}
        onTemplateTokenChange={onTemplateTokenChange}
      />,
    ))
    const cmContent = container.querySelector<HTMLElement>('.cm-content')!
    const view = EditorView.findFromDOM(cmContent)
    expect(view).toBeTruthy()

    const tokenOffset = initialBody.indexOf('init') + 2
    act(() => {
      view!.dispatch({ selection: { anchor: tokenOffset } })
    })
    expect(onTemplateTokenChange).toHaveBeenLastCalledWith('{{var.init}}')

    // Equal-length in-place doc replacement keeping cursor at same offset (`docChanged` without `selectionSet`):
    const from = initialBody.indexOf('init')
    act(() => {
      view!.dispatch({ changes: { from, to: from + 4, insert: 'abcd' } })
    })
    expect(onTemplateTokenChange).toHaveBeenLastCalledWith('{{var.abcd}}')

    // Non-collapsed forward drag-selection resolves template token at active caret `head` (not `from`):
    const headInsideToken = initialBody.indexOf('init') + 2
    act(() => {
      view!.dispatch({ selection: { anchor: 0, head: headInsideToken } })
    })
    expect(onTemplateTokenChange).toHaveBeenLastCalledWith('{{var.abcd}}')

    // Non-collapsed forward selection ending in trailing literal text clears token to `null`:
    act(() => {
      view!.dispatch({ selection: { anchor: headInsideToken, head: view!.state.doc.length } })
    })
    expect(onTemplateTokenChange).toHaveBeenLastCalledWith(null)
  })

  it('clears bodyTemplateToken when switching to Editor language, multipart fields, or Aura envelope', () => {
    const emptyBodyAction: ScriptActionDefinition = { name: 'post', type: 'request', method: 'POST', target: '/x', body: '' }
    const onTemplateTokenChange = vi.fn()
    act(() => root.render(
      <ActionBodyWorkspace
        action={emptyBodyAction}
        index={0}
        path="script.actions[0]"
        parameters={[]}
        onUpdate={vi.fn()}
        onParameterize={vi.fn()}
        onTemplateTokenChange={onTemplateTokenChange}
      />,
    ))
    const langSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Editor language"]')!
    expect(langSelect).toBeTruthy()
    act(() => {
      langSelect.focus()
      langSelect.value = 'json'
      langSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(onTemplateTokenChange).toHaveBeenCalledWith(null)

    onTemplateTokenChange.mockClear()
    const multipartBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Use multipart form fields')!
    act(() => { multipartBtn.click() })
    expect(onTemplateTokenChange).toHaveBeenCalledWith(null)

    const auraAction: ScriptActionDefinition = {
      name: 'Search Customers',
      type: 'POST',
      method: 'POST',
      target: '/aura?r=7',
      body: 'message=%7B%22actions%22%3A%5B%7B%22id%22%3A%221%3Ba%22%2C%22descriptor%22%3A%22aura%3A%2F%2FApexActionController%2FACTION%24execute%22%2C%22params%22%3A%7B%22classname%22%3A%22SearchCtrl%22%2C%22method%22%3A%22find%22%7D%7D%5D%7D&aura.token={{var.aura_token}}',
    }
    act(() => root.render(
      <ActionBodyWorkspace
        action={auraAction}
        index={0}
        path="script.actions[0]"
        parameters={[]}
        onUpdate={vi.fn()}
        onParameterize={vi.fn()}
        onTemplateTokenChange={onTemplateTokenChange}
      />,
    ))
    act(() => {
      Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Raw form body')!.click()
    })
    const auraCmContent = container.querySelector<HTMLElement>('.cm-content')!
    const auraView = EditorView.findFromDOM(auraCmContent)!
    const tokOff = auraAction.body!.indexOf('aura_token') + 3
    act(() => { auraView.dispatch({ selection: { anchor: tokOff } }) })
    expect(onTemplateTokenChange).toHaveBeenLastCalledWith('{{var.aura_token}}')

    onTemplateTokenChange.mockClear()
    act(() => {
      Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Aura envelope')!.click()
    })
    expect(onTemplateTokenChange).toHaveBeenCalledWith(null)
  })

  it('disables line wrapping above 250k chars with an explicit toggle and skips full-script JSON.stringify', () => {
    const hugeBody = 'a'.repeat(250_005)
    const action: ScriptActionDefinition = { name: 'HugePayload', type: 'POST', method: 'POST', target: '/upload', body: hugeBody }
    const largeScript = {
      name: 'Large',
      protocol: 'http',
      actions: [action, { name: 'Other', type: 'GET', target: '/other/{{var.other_id}}' }],
    }
    const stringify = vi.spyOn(JSON, 'stringify')
    try {
      act(() => root.render(
        <ActionBodyWorkspace
          action={action}
          index={0}
          path="script.actions[0]"
          parameters={[]}
          script={largeScript as never}
          onUpdate={vi.fn()}
          onParameterize={vi.fn()}
        />,
      ))
      expect(stringify.mock.calls.some(([value]) => value === largeScript)).toBe(false)
      expect(container.querySelector('.author-body-wrap-notice')?.textContent).toContain('251 KB > 250 KB threshold')
      expect(container.querySelector('.cm-lineWrapping')).toBeNull()

      const toggle = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Wrap lines anyway')!
      act(() => toggle.click())
      expect(container.querySelector('.cm-lineWrapping')).not.toBeNull()
      expect(toggle.textContent).toBe('Disable line wrapping')
    } finally {
      stringify.mockRestore()
    }
  })

  it('shows Content-Type chip, offers quick-set Content-Type helper for JSON/XML, and hides empty template references footer', () => {
    const plainJsonAction: ScriptActionDefinition = {
      name: 'CreateOrder',
      type: 'POST',
      method: 'POST',
      target: '/orders',
      body: '{"sku":"A1"}',
    }
    const onUpdate = vi.fn()
    const onSetContentType = vi.fn()

    act(() => root.render(
      <ActionBodyWorkspace
        action={plainJsonAction}
        index={0}
        path="script.actions[0]"
        parameters={[]}
        onUpdate={onUpdate}
        onSetContentType={onSetContentType}
        onParameterize={vi.fn()}
      />,
    ))

    // Zero template references -> footer hidden; instructional hint is sr-only for CodeMirror until FieldHelpTip opens.
    expect(container.querySelector('.author-body-refs')).toBeNull()
    expect(container.querySelector('[data-testid="request-body-keyboard-hint"]')?.classList.contains('sr-only')).toBe(true)
    expect(document.body.querySelector('[role="tooltip"]')).toBeNull()
    const helpBtn = container.querySelector<HTMLButtonElement>('button[aria-label="About request body editor"]')!
    act(() => helpBtn.click())
    expect(document.body.querySelector('[role="tooltip"]')?.textContent).toContain('Editor language changes highlighting only')

    // Missing Content-Type on JSON body -> quick-set button calls atomic onSetContentType.
    const setCtBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Set Content-Type: application/json')!
    expect(setCtBtn).toBeTruthy()
    act(() => setCtBtn.click())
    expect(onSetContentType).toHaveBeenCalledWith('application/json')

    // Matching Content-Type -> chip shown, quick-set button hidden, and template reference footer appears when tokens exist.
    const matchedWithToken: ScriptActionDefinition = {
      ...plainJsonAction,
      headers: { 'Content-Type': 'application/json; charset=utf-8' },
      body: '{"sku":"{{param.sku}}"}',
    }
    act(() => root.render(
      <ActionBodyWorkspace
        action={matchedWithToken}
        index={0}
        path="script.actions[0]"
        parameters={[]}
        onUpdate={onUpdate}
        onParameterize={vi.fn()}
      />,
    ))
    expect(container.querySelector('.author-body-header-title .ux-type-chip')?.textContent).toBe('application/json')
    expect(container.querySelector('.author-body-header-title .ux-type-chip')?.getAttribute('title')).toBe('Content-Type header: application/json; charset=utf-8')
    expect(Array.from(container.querySelectorAll('button')).find(b => b.textContent?.startsWith('Set Content-Type:'))).toBeUndefined()
    expect(container.querySelector('.author-body-refs summary')?.textContent).toBe('Template references (1)')

    // Fallback when onSetContentType is omitted updates header_list directly when header_list is active.
    const headerListXml: ScriptActionDefinition = {
      name: 'SoapPost',
      type: 'POST',
      method: 'POST',
      target: '/xml',
      header_list: [{ name: 'Accept', value: '*/*' }],
      body: '<order><id>1</id></order>',
    }
    act(() => root.render(
      <ActionBodyWorkspace
        key="xml-step"
        action={headerListXml}
        index={0}
        path="script.actions[0]"
        parameters={[]}
        onUpdate={onUpdate}
        onParameterize={vi.fn()}
      />,
    ))
    const setXmlBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Set Content-Type: application/xml')!
    act(() => setXmlBtn.click())
    expect(onUpdate).toHaveBeenCalledWith('header_list', [
      { name: 'Accept', value: '*/*' },
      { name: 'Content-Type', value: 'application/xml' },
    ])
  })

  it('surfaces an explicit body_file indicator with Clear file reference', () => {
    const fileAction: ScriptActionDefinition = {
      name: 'UploadBlob',
      type: 'POST',
      method: 'POST',
      target: '/blob',
      body_file: 'payloads/order.json',
    }
    const onUpdate = vi.fn()
    act(() => root.render(
      <ActionBodyWorkspace
        action={fileAction}
        index={0}
        path="script.actions[0]"
        parameters={[]}
        onUpdate={onUpdate}
        onParameterize={vi.fn()}
      />,
    ))
    const notice = container.querySelector('.author-body-file-notice')!
    expect(notice.textContent).toContain('payloads/order.json')
    act(() => {
      Array.from(notice.querySelectorAll('button')).find(b => b.textContent === 'Clear file reference')!.click()
    })
    expect(onUpdate).toHaveBeenCalledWith('body_file', undefined)
  })

  it('does not suggest JSON Content-Type sync while Aura envelope mode is active', () => {
    const auraAction: ScriptActionDefinition = {
      name: 'AuraCall',
      type: 'POST',
      method: 'POST',
      target: '/aura?r=1',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded; charset=UTF-8' },
      body: 'message=%7B%22actions%22%3A%5B%5D%7D&aura.context=%7B%22mode%22%3A%22PROD%22%7D&aura.pageURI=%2F&aura.token=tok',
    }
    act(() => root.render(
      <ActionBodyWorkspace
        action={auraAction}
        index={0}
        path="script.actions[0]"
        parameters={[]}
        onUpdate={vi.fn()}
        onParameterize={vi.fn()}
      />,
    ))
    const rawBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Raw form body')!
    act(() => rawBtn.click())
    const syntaxSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Editor language"]')!
    act(() => {
      syntaxSelect.value = 'json'
      syntaxSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(Array.from(container.querySelectorAll('button')).some(b => b.textContent === 'Set Content-Type: application/json')).toBe(true)
    const auraBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Aura envelope')!
    act(() => auraBtn.click())
    expect(Array.from(container.querySelectorAll('button')).some(b => b.textContent?.startsWith('Set Content-Type:'))).toBe(false)
  })

  it('resets syntax, bodyMode, issue, and preview when an action at the same path is replaced externally', () => {
    const jsonAction: ScriptActionDefinition = {
      name: 'First',
      type: 'POST',
      method: 'POST',
      target: '/items',
      headers: { 'Content-Type': 'application/json' },
      body: '{"item":"{{param.sku}}"}',
    }
    const renderAtSamePath = (action: ScriptActionDefinition) => {
      act(() => root.render(
        <ActionBodyWorkspace
          action={action}
          index={0}
          path="script.actions[0]"
          parameters={[]}
          onUpdate={vi.fn()}
          onParameterize={vi.fn()}
        />,
      ))
    }

    renderAtSamePath(jsonAction)
    const syntaxSelect = () => container.querySelector<HTMLSelectElement>('select[aria-label="Editor language"]')!
    expect(syntaxSelect().value).toBe('json')

    // Open preview and trigger a syntax issue on the current action
    act(() => {
      Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Check syntax')!.click()
      Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Masked template preview')!.click()
    })
    expect(container.querySelector('.author-body-issue')?.textContent).toContain('Syntax is valid')
    expect(container.querySelector('.author-body-masked-preview')).not.toBeNull()

    // External replacement at the exact same `path` (e.g. DSL JSON apply / Undo) -> XML step
    renderAtSamePath({
      name: 'First',
      type: 'POST',
      method: 'POST',
      target: '/items',
      headers: { 'Content-Type': 'application/xml' },
      body: '<order><sku>1</sku></order>',
    })
    expect(syntaxSelect().value).toBe('xml')
    expect(container.querySelector('.author-body-issue')).toBeNull()
    expect(container.querySelector('.author-body-masked-preview')).toBeNull()
    expect(Array.from(container.querySelectorAll('button')).some(b => b.textContent?.startsWith('Set Content-Type:'))).toBe(false)

    // External replacement with an /aura payload while in Raw form body resets bodyMode back to Aura envelope
    renderAtSamePath({
      name: 'AuraCall',
      type: 'POST',
      method: 'POST',
      target: '/aura?r=1',
      body: 'message=%7B%22actions%22%3A%5B%7B%22id%22%3A%221%3Ba%22%2C%22descriptor%22%3A%22aura%3A%2F%2FA%2FACTION%24b%22%2C%22params%22%3A%7B%7D%7D%5D%7D&aura.token=t1',
    })
    act(() => Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Raw form body')!.click())
    expect(container.querySelector('[aria-label="Request body"]')).not.toBeNull()

    renderAtSamePath({
      name: 'AuraCallUpdated',
      type: 'POST',
      method: 'POST',
      target: '/aura?r=2',
      body: 'message=%7B%22actions%22%3A%5B%7B%22id%22%3A%221%3Ba%22%2C%22descriptor%22%3A%22aura%3A%2F%2FB%2FACTION%24c%22%2C%22params%22%3A%7B%7D%7D%5D%7D&aura.token=t2',
    })
    expect(container.querySelector('[aria-label="Aura envelope"]')).not.toBeNull()

    // Local Raw-mode edits on /aura (adding/clearing message= or changing Wire encoding) keep Raw form body active
    act(() => Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Raw form body')!.click())
    const encodingSelect = () => container.querySelector<HTMLSelectElement>('select[aria-label="Wire encoding"]')!
    let liveAura: ScriptActionDefinition = {
      name: 'AuraCallUpdated',
      type: 'POST',
      method: 'POST',
      target: '/aura?r=2',
      body: 'message=%7B%22actions%22%3A%5B%7B%22id%22%3A%221%3Ba%22%2C%22descriptor%22%3A%22aura%3A%2F%2FB%2FACTION%24c%22%2C%22params%22%3A%7B%7D%7D%5D%7D&aura.token=t2',
    }
    const renderLiveAura = (next: ScriptActionDefinition) => {
      liveAura = next
      act(() => root.render(
        <ActionBodyWorkspace
          action={liveAura}
          index={0}
          path="script.actions[0]"
          parameters={[]}
          onUpdate={(field, val) => { renderLiveAura({ ...liveAura, [field]: val }) }}
          onParameterize={vi.fn()}
        />,
      ))
    }
    renderLiveAura(liveAura)
    act(() => {
      encodingSelect().value = 'base64'
      encodingSelect().dispatchEvent(new Event('change', { bubbles: true }))
    })
    act(() => {
      encodingSelect().value = ''
      encodingSelect().dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector('[aria-label="Request body"]')).not.toBeNull()
    expect(container.querySelector('[aria-label="Aura envelope"]')).toBeNull()
  })

  it('disables mutating body controls and ReferenceWarnings when CatalogFieldDraftContext is read-only', () => {
    const onUpdate = vi.fn()
    const onSetContentType = vi.fn()
    const onAddExtractor = vi.fn()
    const onCreateParameter = vi.fn(() => 'tok')
    const action: ScriptActionDefinition = {
      name: 'ReadOnlyBody',
      type: 'POST',
      method: 'POST',
      target: '/orders',
      body: '{"token":"{{var.order_i}}"}',
      body_file: 'payloads/order.json',
    }
    const script = {
      name: 's',
      protocol: 'http',
      config: {},
      actions: [
        { name: 'Search', type: 'GET', target: '/s', extractors: [{ name: 'order_id', type: 'json', expression: '$.id' }] },
        action,
      ],
    } as unknown as ScriptDefinition
    const scope = buildReferenceScope(script, { phase: 'action', actionIndex: 1 })

    act(() => root.render(
      <ReferenceFieldContext.Provider value={{ scope, onAddExtractor, onCreateParameter }}>
        <CatalogFieldDraftContext.Provider value={{ drafts: {}, disabled: true, sourcePending: true, change: vi.fn() }}>
          <ActionBodyWorkspace
            action={action}
            index={1}
            path="script.actions[1]"
            parameters={[]}
            script={script}
            onUpdate={onUpdate}
            onSetContentType={onSetContentType}
            onParameterize={vi.fn()}
          />
        </CatalogFieldDraftContext.Provider>
      </ReferenceFieldContext.Provider>,
    ))

    const setCtBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.startsWith('Set Content-Type:'))!
    const clearFileBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Clear file reference')!
    const formatBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Format body')!
    const insertRefBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Insert reference')!
    const encodingSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Wire encoding"]')!
    const warningButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.reference-warnings button'))

    expect(setCtBtn.disabled).toBe(true)
    expect(clearFileBtn.disabled).toBe(true)
    expect(formatBtn.disabled).toBe(true)
    expect(insertRefBtn.disabled).toBe(true)
    expect(encodingSelect.disabled).toBe(true)
    expect(warningButtons.length).toBeGreaterThanOrEqual(3)
    for (const btn of warningButtons) {
      expect(btn.disabled).toBe(true)
      act(() => btn.click())
    }
    act(() => {
      setCtBtn.click()
      clearFileBtn.click()
      formatBtn.click()
      insertRefBtn.click()
    })
    expect(onUpdate).not.toHaveBeenCalled()
    expect(onSetContentType).not.toHaveBeenCalled()
    expect(onAddExtractor).not.toHaveBeenCalled()
    expect(onCreateParameter).not.toHaveBeenCalled()
    expect(container.querySelector('.cm-content')?.getAttribute('contenteditable')).toBe('false')
  })
})
