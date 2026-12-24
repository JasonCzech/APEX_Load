// @vitest-environment jsdom

import { describe, expect, it } from 'vitest'

import { focusRuntimeSettingControl } from './focusRuntimeSettingControl'

describe('focusRuntimeSettingControl', () => {
  it('opens every disclosure around the control before focusing it', () => {
    const root = document.createElement('div')
    root.innerHTML = '<details><details><label data-catalog-path="config.a.b"><input></label></details></details>'
    document.body.appendChild(root)
    expect(focusRuntimeSettingControl(root, ['config.a.b'])).toBe(true)
    expect(Array.from(root.querySelectorAll('details'), box => box.open)).toEqual([true, true])
    root.remove()
  })
})
