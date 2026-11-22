import { describe, expect, it } from 'vitest'

import { filterVuGenFolderFiles, importJunkDirectoryReason, importJunkReason } from './importJunkFiles'

describe('importJunkReason', () => {
  it('names operating-system and version-control files the way the server does', () => {
    expect(importJunkReason('Script/.DS_Store')).toBe('operating_system_file')
    expect(importJunkReason('__MACOSX/Script/._Action.c')).toBe('operating_system_file')
    expect(importJunkReason('Script/._Action.c')).toBe('operating_system_file')
    expect(importJunkReason('Script\\Thumbs.db')).toBe('operating_system_file')
    expect(importJunkReason('Script/.git/HEAD')).toBe('version_control_file')
    expect(importJunkReason('Script/.gitignore')).toBe('version_control_file')
  })

  it('keeps the script files', () => {
    for (const path of ['Script/Script.usr', 'Script/Action.c', 'Script/data/users.dat', 'Script/.env', 'Script/git.c']) {
      expect(importJunkReason(path)).toBe('')
    }
  })

  it('names bookkeeping directories a folder walk should not enter', () => {
    expect(importJunkDirectoryReason('.git')).toBe('version_control_file')
    expect(importJunkDirectoryReason('__MACOSX')).toBe('operating_system_file')
    expect(importJunkDirectoryReason('scripts')).toBe('')
  })
})

describe('filterVuGenFolderFiles', () => {
  function folderFile(relativePath: string, content = 'x'): File {
    const file = new File([content], relativePath.split('/').pop() || relativePath, { type: 'text/plain' })
    Object.defineProperty(file, 'webkitRelativePath', { configurable: true, value: relativePath })
    return file
  }

  it('strips result folders, replay junk, and root replay.har while preserving .usr-referenced assets and data/', async () => {
    const usrContent = [
      '[General]',
      'Type=Multi',
      '[Actions]',
      'vuser_init=vuser_init.c',
      'Action=Action.c',
      'vuser_end=vuser_end.c',
      '[ExtraFiles]',
      'ReferencedHelper=result_ref.dat',
    ].join('\n')

    const files = [
      folderFile('BB_BuyFlow_21OctRel/BB_BuyFlow_21OctRel.usr', usrContent),
      folderFile('BB_BuyFlow_21OctRel/Action.c', 'Action() { return 0; }'),
      folderFile('BB_BuyFlow_21OctRel/vuser_init.c', 'vuser_init() { return 0; }'),
      folderFile('BB_BuyFlow_21OctRel/vuser_end.c', 'vuser_end() { return 0; }'),
      folderFile('BB_BuyFlow_21OctRel/default.cfg', '[WEB]\n'),
      folderFile('BB_BuyFlow_21OctRel/data/users.dat', 'alice\n'),
      folderFile('BB_BuyFlow_21OctRel/result_ref.dat', 'keepme\n'),
      folderFile('BB_BuyFlow_21OctRel/result1/Iteration1/snapshot_139.xml', '<snapshot/>'),
      folderFile('BB_BuyFlow_21OctRel/Results/log.txt', 'old replay'),
      folderFile('BB_BuyFlow_21OctRel/Action.c.bak', 'backup'),
      folderFile('BB_BuyFlow_21OctRel/BB_BuyFlow_21OctRel.idx', 'index'),
      folderFile('BB_BuyFlow_21OctRel/mdrv91a.log', 'log'),
      folderFile('BB_BuyFlow_21OctRel/output.txt', 'out'),
      folderFile('BB_BuyFlow_21OctRel/pre_cci.c', 'cci'),
      folderFile('BB_BuyFlow_21OctRel/combined_BB_BuyFlow_21OctRel.c', 'combined'),
      folderFile('BB_BuyFlow_21OctRel/replay.har', '{"log":{"entries":[]}}'),
      folderFile('BB_BuyFlow_21OctRel/.DS_Store', 'junk'),
    ]

    const result = await filterVuGenFolderFiles(files)
    const keptNames = result.keptFiles.map(file => (file as File & { webkitRelativePath?: string }).webkitRelativePath || file.name)
    expect(keptNames).toEqual([
      'BB_BuyFlow_21OctRel/BB_BuyFlow_21OctRel.usr',
      'BB_BuyFlow_21OctRel/Action.c',
      'BB_BuyFlow_21OctRel/vuser_init.c',
      'BB_BuyFlow_21OctRel/vuser_end.c',
      'BB_BuyFlow_21OctRel/default.cfg',
      'BB_BuyFlow_21OctRel/data/users.dat',
      'BB_BuyFlow_21OctRel/result_ref.dat',
    ])
    expect(result.skippedCount).toBe(9)
    expect(result.skippedReplayHar?.name).toBe('replay.har')
    expect(result.skippedBytes).toBeGreaterThan(0)
  })

  it('preserves key-only .log, .bak, .idx, and replay.har entries declared in [ExtraFiles] or [ManuallyExtraFiles]', async () => {
    const usrContent = [
      '[General]',
      'Type=Multi',
      '[Actions]',
      'Action=Action.c',
      '[ExtraFiles]',
      'mdrv_custom.log=',
      'helper.idx=',
      '[ManuallyExtraFiles]',
      'Action.c.bak=',
      'replay.har=',
    ].join('\n')

    const files = [
      folderFile('CustomScript/CustomScript.usr', usrContent),
      folderFile('CustomScript/Action.c', 'Action() { return 0; }'),
      folderFile('CustomScript/mdrv_custom.log', 'declared log'),
      folderFile('CustomScript/helper.idx', 'declared idx'),
      folderFile('CustomScript/Action.c.bak', 'declared bak'),
      folderFile('CustomScript/replay.har', '{"log":{"entries":[]}}'),
      folderFile('CustomScript/output.txt', 'undeclared output'),
    ]

    const result = await filterVuGenFolderFiles(files)
    const keptNames = result.keptFiles.map(file => (file as File & { webkitRelativePath?: string }).webkitRelativePath || file.name)
    expect(keptNames).toEqual([
      'CustomScript/CustomScript.usr',
      'CustomScript/Action.c',
      'CustomScript/mdrv_custom.log',
      'CustomScript/helper.idx',
      'CustomScript/Action.c.bak',
      'CustomScript/replay.har',
    ])
    expect(result.skippedCount).toBe(1)
    expect(result.skippedReplayHar).toBeNull()
  })
})
