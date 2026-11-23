import { describe, expect, it } from 'vitest'
import {
  archiveContainsBrunoCollection,
  archiveContainsRAMLRoot,
  archiveContainsWSDL,
  archiveIsCloudTestXML,
  archiveIsReplayLogOnly,
  fileIsHARCapture,
  isSupportedNativeImportFileName,
  resolveNativeImportRequest,
} from './nativeImportRouting'
import { storedZipFixture } from './test/zipFixture'

const current = (id: number) => (candidate: number) => candidate === id

function folderFile(content: string, relativePath: string): File {
  const base = relativePath.split('/').pop() || relativePath
  const file = new File([content], base)
  Object.defineProperty(file, 'webkitRelativePath', { configurable: true, value: relativePath })
  return file
}

describe('resolveNativeImportRequest', () => {
  it('opens no importer for a file no importer reads', async () => {
    expect(isSupportedNativeImportFileName('diagram.png')).toBe(false)
    expect(isSupportedNativeImportFileName('capture-notes.docx')).toBe(false)
    await expect(resolveNativeImportRequest([new File(['x'], 'diagram.png')], 1, current(1))).resolves.toBeNull()
  })

  it('keeps an incidental file beside a supported one', async () => {
    const incidental = new File(['meta'], '.DS_Store')
    const spec = new File(['{"openapi":"3.0.0","paths":{}}'], 'api.json', { type: 'application/json' })
    await expect(resolveNativeImportRequest([incidental, spec], 2, current(2))).resolves.toMatchObject({ launcher: 'openapi', files: [incidental, spec] })
  })

  it('fills the HAR slots with HAR captures only', async () => {
    const primary = new File(['{}'], 'capture.har')
    const comparison = new File(['{}'], 'capture-2.har')
    const notes = new File(['notes'], 'notes.txt')
    await expect(resolveNativeImportRequest([primary, notes, comparison], 3, current(3))).resolves.toMatchObject({
      launcher: 'traffic_har',
      files: [primary, comparison],
    })
  })

  it('opens the HAR importer for 1 or 2 zipped captures', async () => {
    const named = new File([storedZipFixture(['capture.har'])], 'login-1.har.zip', { type: 'application/zip' })
    const inside = new File([storedZipFixture(['__MACOSX/', '__MACOSX/._capture.har', 'exports/', 'exports/capture.har', '.DS_Store'])], 'login-2.zip', { type: 'application/zip' })
    const pair = new File([storedZipFixture(['perfhyper2.har', 'perfhyper2 2.har'])], 'attone--perfhyper2.sandbox.my.salesforce.com.zip', { type: 'application/zip' })
    await expect(fileIsHARCapture(named)).resolves.toBe(true)
    await expect(fileIsHARCapture(inside)).resolves.toBe(true)
    await expect(fileIsHARCapture(pair)).resolves.toBe(true)
    await expect(resolveNativeImportRequest([named, inside], 4, current(4))).resolves.toMatchObject({
      launcher: 'traffic_har',
      files: [named, inside],
    })
    await expect(resolveNativeImportRequest([pair], 14, current(14))).resolves.toMatchObject({
      launcher: 'traffic_har',
      files: [pair],
    })
  })

  it('keeps an archive with 3+ HAR captures or mixed VuGen sources with the enterprise archive importer', async () => {
    const script = new File([storedZipFixture(['Action.c', 'recording.har'])], 'vugen.zip', { type: 'application/zip' })
    const triple = new File([storedZipFixture(['a.har', 'b.har', 'c.har'])], 'triple.zip', { type: 'application/zip' })
    await expect(fileIsHARCapture(script)).resolves.toBe(false)
    await expect(fileIsHARCapture(triple)).resolves.toBe(false)
    await expect(resolveNativeImportRequest([script], 5, current(5))).resolves.toMatchObject({ launcher: 'enterprise_archive' })
    await expect(resolveNativeImportRequest([triple], 15, current(15))).resolves.toMatchObject({ launcher: 'enterprise_archive' })
  })

  it('routes non-VuGen RAML, WSDL, and Bruno ZIP archives to their specialized importers', async () => {
    const ramlZip = new File([storedZipFixture([
      'customer-crm-billing-eapi.raml',
      'exchange.json',
      'exchange_modules/types.raml',
    ])], 'customer-crm-billing-eapi-1.0.32-raml.zip', { type: 'application/zip' })
    const wsdlZip = new File([storedZipFixture(['service.wsdl', 'types.xsd'])], 'billing-soap.zip', { type: 'application/zip' })
    const brunoZip = new File([storedZipFixture(['bruno.json', 'orders/get.bru'])], 'orders-bruno.zip', { type: 'application/zip' })

    await expect(archiveContainsRAMLRoot(ramlZip)).resolves.toBe(true)
    await expect(archiveContainsWSDL(wsdlZip)).resolves.toBe(true)
    await expect(archiveContainsBrunoCollection(brunoZip)).resolves.toBe(true)

    await expect(resolveNativeImportRequest([ramlZip], 6, current(6))).resolves.toMatchObject({ launcher: 'raml', files: [ramlZip] })
    await expect(resolveNativeImportRequest([wsdlZip], 7, current(7))).resolves.toMatchObject({ launcher: 'wsdl', files: [wsdlZip] })
    await expect(resolveNativeImportRequest([brunoZip], 8, current(8))).resolves.toMatchObject({ launcher: 'bruno', files: [brunoZip] })
  })

  it('detects replay-log-only ZIPs without diverting them away from enterprise archive diagnostics', async () => {
    const logOnlyZip = new File([storedZipFixture(['S02_iPad_WirelessCRP_V0.5.txt'])], 'S02_iPad_WirelessCRP_V0.5.zip', { type: 'application/zip' })
    const specZip = new File([storedZipFixture(['readme.txt', 'spec.json'])], 'spec-with-notes.zip', { type: 'application/zip' })

    await expect(archiveIsReplayLogOnly(logOnlyZip)).resolves.toBe('S02_iPad_WirelessCRP_V0.5.txt')
    await expect(archiveIsReplayLogOnly(specZip)).resolves.toBeNull()
    await expect(resolveNativeImportRequest([logOnlyZip], 9, current(9))).resolves.toMatchObject({ launcher: 'enterprise_archive' })
  })

  it('routes unpacked VuGen folders with replay artifacts directly to enterprise archive', async () => {
    const folderFiles = [
      folderFile('[General]\nType=Multi', 'BB_BuyFlow_21OctRel/BB_BuyFlow_21OctRel.usr'),
      folderFile('Action(){}', 'BB_BuyFlow_21OctRel/Action.c'),
      folderFile('{}', 'BB_BuyFlow_21OctRel/replay.har'),
      folderFile('log', 'BB_BuyFlow_21OctRel/result1/output.txt'),
    ]
    await expect(resolveNativeImportRequest(folderFiles, 10, current(10))).resolves.toMatchObject({
      launcher: 'enterprise_archive',
      files: folderFiles,
    })
  })

  it('routes CloudTest ZIPs and sniffs standalone .xml plans by root marker', async () => {
    const cloudTestZip = new File([storedZipFixture(['OrdersClip.xml', 'readme.txt'])], 'orders-clip.zip', { type: 'application/zip' })
    const vuGenZip = new File([storedZipFixture(['Clip.usr', 'OrdersClip.xml'])], 'vugen-clip.zip', { type: 'application/zip' })
    await expect(archiveIsCloudTestXML(cloudTestZip)).resolves.toBe(true)
    await expect(archiveIsCloudTestXML(vuGenZip)).resolves.toBe(false)
    await expect(resolveNativeImportRequest([cloudTestZip], 11, current(11))).resolves.toMatchObject({
      launcher: 'cloudtest',
      files: [cloudTestZip],
    })

    const jmeterXml = new File(['<?xml version="1.0"?><jmeterTestPlan version="1.2"><hashTree/></jmeterTestPlan>'], 'plan.xml', { type: 'application/xml' })
    const cloudTestXml = new File(['<?xml version="1.0"?><testClip xmlns="http://www.soasta.com/services"></testClip>'], 'clip.xml', { type: 'application/xml' })
    const wsdlXml = new File(['<?xml version="1.0"?><definitions xmlns="http://schemas.xmlsoap.org/wsdl/"></definitions>'], 'service.xml', { type: 'application/xml' })

    await expect(resolveNativeImportRequest([jmeterXml], 12, current(12))).resolves.toMatchObject({ launcher: 'jmeter' })
    await expect(resolveNativeImportRequest([cloudTestXml], 13, current(13))).resolves.toMatchObject({ launcher: 'cloudtest' })
    await expect(resolveNativeImportRequest([wsdlXml], 14, current(14))).resolves.toMatchObject({ launcher: 'wsdl' })
  })

  it('ignores OS AppleDouble metadata, treats JMeter + .js without .usr as JMeter, keeps TruClient mixed ZIPs on Enterprise Archive, and prioritizes .jmx over .txt', async () => {
    const { archiveIsJMeterProject } = await import('./nativeImportRouting')

    const macOsJMeterZip = new File(
      [storedZipFixture(['Plan.jmx', '__MACOSX/._Action.c', '._default.usr'])],
      'jmeter-appledouble.zip',
      { type: 'application/zip' },
    )
    await expect(archiveIsJMeterProject(macOsJMeterZip)).resolves.toBe(true)
    await expect(resolveNativeImportRequest([macOsJMeterZip], 15, current(15))).resolves.toMatchObject({
      launcher: 'jmeter',
      files: [macOsJMeterZip],
    })

    const vugenWrappedJmeterUsz = new File(
      [storedZipFixture(
        ['DTV_QA_Perf.jmx', 'DTV_QA_Perf.usr', 'vuser_init.c', 'Action.c', 'vuser_end.c', 'globals.h'],
        { 'DTV_QA_Perf.usr': '[General]\r\nType=JMeter\r\nActiveTypes=JMeter\r\n' },
      )],
      'DTV_QA_Perf.USZ',
      { type: 'application/zip' },
    )
    await expect(archiveIsJMeterProject(vugenWrappedJmeterUsz)).resolves.toBe(true)
    await expect(resolveNativeImportRequest([vugenWrappedJmeterUsz], 151, current(151))).resolves.toMatchObject({
      launcher: 'jmeter',
      files: [vugenWrappedJmeterUsz],
    })

    const vugenCWithJmxZip = new File(
      [storedZipFixture(
        ['Plan.jmx', 'Action.c', 'globals.h', 'Project.usr'],
        { 'Project.usr': '[General]\r\nType=Multi\r\n' },
      )],
      'vugen-c-and-jmx.zip',
      { type: 'application/zip' },
    )
    await expect(archiveIsJMeterProject(vugenCWithJmxZip)).resolves.toBe(false)
    await expect(resolveNativeImportRequest([vugenCWithJmxZip], 153, current(153))).resolves.toMatchObject({
      launcher: 'enterprise_archive',
      files: [vugenCWithJmxZip],
    })

    const realCWithJmxZip = new File(
      [storedZipFixture(['Shop.usr', 'Action.c', 'custom_helper.c', 'Plan.jmx'])],
      'mixed-c-and-jmx.zip',
      { type: 'application/zip' },
    )
    await expect(archiveIsJMeterProject(realCWithJmxZip)).resolves.toBe(false)
    await expect(resolveNativeImportRequest([realCWithJmxZip], 152, current(152))).resolves.toMatchObject({
      launcher: 'enterprise_archive',
      files: [realCWithJmxZip],
    })

    const jsr223Zip = new File(
      [storedZipFixture(['Plan.jmx', 'helper.js'])],
      'jmeter-jsr223.zip',
      { type: 'application/zip' },
    )
    await expect(archiveIsJMeterProject(jsr223Zip)).resolves.toBe(true)
    await expect(resolveNativeImportRequest([jsr223Zip], 16, current(16))).resolves.toMatchObject({
      launcher: 'jmeter',
      files: [jsr223Zip],
    })

    const truClientMixedZip = new File(
      [storedZipFixture(['TruClient.usr', 'Action.js', 'Plan.jmx'])],
      'truclient-mixed.zip',
      { type: 'application/zip' },
    )
    await expect(archiveIsJMeterProject(truClientMixedZip)).resolves.toBe(false)
    await expect(resolveNativeImportRequest([truClientMixedZip], 17, current(17))).resolves.toMatchObject({
      launcher: 'enterprise_archive',
      files: [truClientMixedZip],
    })

    const readmeTxt = new File(['readme notes'], 'readme.txt', { type: 'text/plain' })
    const checkoutJmx = new File(['<jmeterTestPlan/>'], 'Checkout.jmx', { type: 'application/xml' })
    await expect(resolveNativeImportRequest([readmeTxt, checkoutJmx], 18, current(18))).resolves.toMatchObject({
      launcher: 'jmeter',
      files: [readmeTxt, checkoutJmx],
    })

    const folderJmx = folderFile('<jmeterTestPlan/>', 'MyPlan/Plan.jmx')
    const appleDoubleUsr = folderFile('mac fork', 'MyPlan/__MACOSX/._default.usr')
    const appleDoubleC = folderFile('mac fork', 'MyPlan/__MACOSX/._Action.c')
    const macIcon = folderFile('icon', 'MyPlan/Icon\r')
    await expect(resolveNativeImportRequest([appleDoubleUsr, appleDoubleC, macIcon, folderJmx], 19, current(19))).resolves.toMatchObject({
      launcher: 'jmeter',
      files: [folderJmx],
    })

    const brunoDsStore = folderFile('meta', 'MyBruno/.DS_Store')
    const brunoIcon = folderFile('icon', 'MyBruno/Icon\r')
    const openCollection = folderFile('opencollection: 1.0', 'MyBruno/opencollection.yml')
    await expect(resolveNativeImportRequest([brunoDsStore, brunoIcon, openCollection], 20, current(20))).resolves.toMatchObject({
      launcher: 'bruno',
      mode: 'native_requests',
      files: [openCollection],
    })

    const { archiveIsReplayLogOnly, archiveContainsOpenCollectionMarker } = await import('./nativeImportRouting')
    const replayLogWithVcsZip = new File(
      [storedZipFixture(['.git/HEAD', '.gitignore', '__MACOSX/._notes.c', 'output.txt'])],
      'replay-only.zip',
      { type: 'application/zip' },
    )
    await expect(archiveIsReplayLogOnly(replayLogWithVcsZip)).resolves.toBe('output.txt')

    const junkOpenCollectionZip = new File(
      [storedZipFixture(['__MACOSX/opencollection.yml', '.git/opencollection.yaml', 'Action.c'])],
      'junk-opencollection.zip',
      { type: 'application/zip' },
    )
    await expect(archiveContainsOpenCollectionMarker(junkOpenCollectionZip)).resolves.toBe(false)
    await expect(resolveNativeImportRequest([junkOpenCollectionZip], 21, current(21))).resolves.toMatchObject({
      launcher: 'enterprise_archive',
      files: [junkOpenCollectionZip],
    })
  })
})
