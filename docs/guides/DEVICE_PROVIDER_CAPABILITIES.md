# Device Provider Capabilities

Status: Reference — what the device clouds' public documentation says, read on 22 December 2026. Nothing here has been run against a live account.

APEX Load drives real devices through Appium as observers beside the load
(see [Protocol support](../PROTOCOL_SUPPORT.md)). This page records what each
device cloud documents, so that the `browserstack` and `kobiton` device
providers (`config.appium.provider`) can be checked against it, and shows what
is still unknown. Facts come from the pages listed at the end. "Not stated"
means the pages read do not say; "not read" means the page could not be read.
Neither is filled in from memory.

| Provider | APEX adapter | State |
| --- | --- | --- |
| BrowserStack App Automate | `browserstack` | Built from the documentation, tested against a fake server |
| Kobiton cloud | `kobiton` | Built from the documentation, tested against a fake server |
| AWS Device Farm | None | Documented below only |

## Connection and sessions

| | BrowserStack | Kobiton | AWS Device Farm |
| --- | --- | --- | --- |
| Hub | `https://hub-cloud.browserstack.com/wd/hub`; Java samples use `hub.browserstack.com` [B1, B2] | `https://api.kobiton.com/wd/hub`; standalone portals on their own host, port 3000 [K1] | A per-session URL from `GetRemoteAccessSession`, field `endpoints.remoteDriverEndpoint` [A1] |
| Credentials | Basic auth in the URL [B1]. Inside `bstack:options`: not stated | Basic auth in the URL, or `appium:username` and `appium:accessKey` [K1, K2, K3] | Signed AWS calls for the session; for the endpoint itself, not stated [A1] |
| Device and OS | `deviceName` and `osVersion` inside `bstack:options` in the one full W3C example [B3]; other pages place them at the top level [B2, B4]. Patterns such as `Samsung Galaxy S.*` are allowed [B4] | `appium:deviceName` (`*` wildcard), `appium:udid`, `kobiton:deviceGroup`, `kobiton:deviceTags` [K2] | One `deviceArn`; no filters on the session [A2] |
| Session name | `sessionName` in `bstack:options` [B5] | `kobiton:sessionName`, `kobiton:sessionDescription` [K2] | `name` of the remote access session [A2] |
| Provider's session id | The WebDriver session id [B1] | The `kobitonSessionId` capability of the answer [K4] | The session ARN; one session can host several Appium sessions [A1] |
| Appium runtime | Not compared here | `kobiton:runtime`: `xium` (default), `appium`, `appium2`, `appium3`, `appium4`; all but `xium` need `appium:automationName` [K2] | `appium:version` 2 or 3 [A3] |

BrowserStack does not accept the older `browserstack.*` capabilities beside
`bstack:options` [B3]. The pages disagree on `projectName`/`buildName` (WebdriverIO page)
and `project`/`build` (test organisation page) inside it; the adapter sends
the first form.

## Apps

| | BrowserStack | Kobiton | AWS Device Farm |
| --- | --- | --- | --- |
| Reference | `appium:app` with `bs://…` or a custom id [B3, B6] | `kobiton:app` or `appium:app` with `kobiton-store:<app id>` or `kobiton-store:v<version id>` [K5, K6]; the pages disagree on the name | `appArn`, or `InstallToRemoteAccessSession` [A1] |
| Upload | `POST /app-automate/upload` (multipart `file` or `url`, `custom_id`) answers `app_url` [B7] | `POST /v2/apps/upload-url`, `PUT` the file, `POST /v2/apps`, then `GET /v2/apps/parsing-status` until `OK` [K7] | `CreateUpload`, `PUT` the file, then `GetUpload` until `SUCCEEDED` [A4] |
| Kept | 30 days, up to 1 GB [B7] | Not stated | 30 days, up to 4 GB, no `.aab` [A5, A6] |

Name an app the provider already has in `app.ref`, or let APEX upload one:
`app.file` holds an `.apk` or `.ipa`, and the controller sends it with the
calls above before a run starts, with the hub's user name and key. A run
with a script shakeout stays Pending until the upload is done; replays, debug
sessions and editor calibrations share one upload for an hour. The
pre-signed link Kobiton gives gets no credentials. A run whose target policy
does not allow the cloud's API host, or for Kobiton the upload link's host,
cannot upload. APEX does not remove uploaded apps from the cloud.

**Uploads were not run on a live account.** They follow the documentation and
are tested against fake servers only.

BrowserStack's session details name the app version, which the run records
[B9]. Kobiton's session details have none and its pages describe no call for
an app's version, so a Kobiton run shows the version the script declares.

## Device metrics

| | BrowserStack | Kobiton | AWS Device Farm |
| --- | --- | --- | --- |
| Metrics | V1 (Android): CPU, memory, battery and temperature of the whole device. V2 (`appProfiling`, certain plans): per app, with frames, disk and network [B8, B9] | Memory, CPU, network, battery and temperature in the session page [K8] | None: performance samples are no longer supported [A7] |
| Read from | `GET …/sessions/{id}/appprofiling` and `…/appprofiling/v2` [B9] | `GET /v1/sessions/{id}/getMetricInfo`; its answer was **not read** (the page is cut there) [K9] | Not available |
| Sample interval | Not stated | Not stated | Not available |
| During the session | Not stated | Not stated | Not available |

APEX does not read either cloud's metrics yet, because neither interval nor
timing is documented. Between steps it asks the session itself
(`mobile: getPerformanceData`, `mobile: batteryInfo`), and on Kobiton also
`mobile: shell`, which Kobiton documents for every device with some commands
blocked. Each source is tried once when the session opens; one the cloud
refuses is reported as unavailable, never as zero. Kobiton documents its own
metrics for the `xium` runtime and says basic Appium 2 has none [K5].

## Evidence

| | BrowserStack | Kobiton | AWS Device Farm |
| --- | --- | --- | --- |
| Session details | `GET /app-automate/sessions/{id}.json` [B9] | `GET /v1/sessions/{id}` [K9] | `GetRemoteAccessSession` [A1] |
| Video | `video` (default on) [B10]; link in `video_url` [B9] | Always recorded unless `kobiton:privateMode`; link in `video.path`, valid two hours [K9, K10] | Listed after the session ends [A8]; `startRecordingScreen` is refused [A3] |
| Device log | `deviceLogs` (default on) [B11] | `log.downloadUrl` [K9] | After the session ends [A8] |
| Crash log | `…/crashlogs` [B9] | Whether it crashed, from `/v1/sessions/crash-status` [K9] | Not stated |
| Network capture | `networkLogs`: HAR through a proxy that can break certificate pinning [B12] | `kobiton:useConfiguration`: HAR, dedicated devices only [K11] | Not listed for remote access sessions [A8] |
| Kept | 30 days [B10, B11, B12] | Not stated | 400 days [A6] |
| Network shaping | 15 presets, `customNetwork`, changeable mid-session [B13] | None found | In the console only [A9] |

With `config.appium.evidence.video` on, APEX downloads the cloud's own
recordings when the virtual user ends, and waits up to two minutes for all its
sessions together; the run's end time and duration do not include that wait.
When a recording is ready is not stated by either cloud. The
cloud's own log files and network capture stay on the provider; **Keep the
device log** and crash detection read the log through the session instead,
when the cloud allows it.

## Limits

| | BrowserStack | Kobiton | AWS Device Farm |
| --- | --- | --- | --- |
| Idle session | 90 seconds, up to 300 with `idleTimeout` [B14, B15] | 10 minutes between commands [K12] | 5 minutes [A1] |
| Session length | 2 hours; longer on enterprise plans [B3, B14] | Not stated | 150 minutes [A5] |
| Parallel sessions | `GET /app-automate/plan.json`; extra sessions queue up to 15 minutes [B16, B17] | Not stated; a busy device refuses a session [K13] | 2 for metered remote access by default [A10] |
| API rate | 90 requests a second [B18] | Not stated | 10 reads and 1 write a second [A5] |
| Free devices | Your use against your limit in `device_tier_limits.json`; no per-device state [B19] | `isOnline` and `isBooked` in `GET /v1/devices` [K9] | `availability` in `ListDevices` [A2] |

An observer that thinks longer than BrowserStack's idle time loses its
session. Set `idle_timeout_seconds`, or keep pacing under 90 seconds.

## Using the adapters

Set **Device provider** in the script's Appium runtime settings, and the
server URL to the cloud's own hub with project-secret references:

```json
{
  "server_url": "https://{{secret.BS_USER}}:{{secret.BS_KEY}}@hub-cloud.browserstack.com/wd/hub",
  "capabilities": {"platformName": "Android", "appium:automationName": "UiAutomator2", "appium:app": "bs://…"},
  "provider": {"name": "browserstack", "options": {"device": "Samsung Galaxy S24", "os_version": "14.0", "name": "Checkout"}}
}
```

- The hub must be https on the cloud's own host. The same user name and key
  read the session from the cloud's API; they are sent to no other host. Reach
  a standalone Kobiton portal with the `generic` provider.
- The options become capabilities; a capability the script writes wins.
  `{{secret.NAME}}` is the only reference resolved in an option.
- Links the cloud's API returns are followed only over https to public
  addresses. A governed run gets the cloud's details and video only when its
  target policy also allows the cloud's API host
  (`api-cloud.browserstack.com` or `api.kobiton.com`) and the host the video
  is linked on; otherwise they are left out.
- Screens can show secrets. When APEX withholds a session's video because a
  secret reached the device, the cloud still has its own copy. On
  BrowserStack turn `video` off; on Kobiton set `kobiton:privateMode`.
- A BrowserStack session's record links to its page on the dashboard, without
  the access token. Kobiton's API gives no such link.

## Checking a device list before a run

A script can name several devices in `config.appium.devices`
(see the user guide's
[Several devices in one group](../APPLICATION_USER_GUIDE.md#several-devices-in-one-group)
section). Each entry goes to the cloud as follows:

| Entry field | BrowserStack | Kobiton |
| --- | --- | --- |
| `name` | `deviceName` in `bstack:options` | `appium:deviceName` |
| `platform_version` | `osVersion` in `bstack:options` | `appium:platformVersion` |
| `udid` | Refused: no such capability is documented | `appium:udid` |
| `group` | Refused | `kobiton:deviceGroup` |

Before the run the controller asks the cloud about all entries on one account
together, over all groups, and gives each entry a device of its own. No session
is opened. It reads `plan.json` and `devices.json` on BrowserStack [B16, B19]
and `GET /v1/devices` on Kobiton [K9].

| | BrowserStack | Kobiton |
| --- | --- | --- |
| Stops the run | No device with this platform, name and major OS version. More entries than the account or its team may run in parallel, whichever limit is lower. HTTP 401 | No matching device. Every match offline or booked, after asking again for up to 20 seconds. More entries than matching devices. HTTP 401 |
| Only a note | The device exists; whether it is free is not stated. Other sessions already use part of the limit, so sessions may queue. The limit is not in the answer | A match whose `isOnline` or `isBooked` is missing |

An entry is `not_known`, and the run goes on, when the list cannot decide:

- The cloud lists a device without its name, platform or OS version, and it may
  be the one asked for. A device whose listed fields contradict the entry is
  still ruled out.
- BrowserStack: the name is only part of a listed name, or holds pattern
  characters such as `.` or `*`. A listed name matches in any letter case.
- The OS version is not a plain number such as `14` or `14.0`, or the script
  names no platform. An entry with a udid needs neither. On Kobiton `16` matches
  `16.0.1`.
- Kobiton: a udid is not in the list, and the list has devices without a udid.
  That udid may belong to one of them. When every listed device has a udid, a
  udid that is not there stops the run.

Every other failure means "availability not checked" and stops nothing: a
timeout, HTTP 403, 404, 429 or 5xx, an answer that is not the documented JSON,
or a target policy that leaves out the cloud's API host. Groups whose scripts
have different target policies are asked about separately; a note says that
together they may need more devices than are free.

Every BrowserStack entry needs a device name. An entry without `name` uses the
one the script names for all: `deviceName` in `bstack:options`, or the provider
option `device`. Without either the script is refused. When every entry has its
own name, a shared one is refused too, since it would do nothing.

A Kobiton device group the script sets for all entries (`kobiton:deviceGroup` or
`deviceGroup`) counts in the check for the entries that set none.

The other providers (`generic`, `local`) have no device list to ask: their
devices are always "availability not checked". A plain Appium server opens the
first attached Android phone for an entry without a udid, so a `local` list of
two or more Android devices needs a udid on each. A session that lands on a
phone another device of the group already runs on is closed and fails, unless
both lost their sessions and come back on each other's phones; `generic` does
not compare emulator serials, which the machines of a grid share.

**None of this was run on a live account.** The check follows the documentation
and is tested against fake servers only.

## To check with a live account

1. BrowserStack: that `bstack:options` accepts the shape above, `idleTimeout`
   included, and whether credentials may go inside it.
2. Both: which Appium commands are refused, `mobile: getPerformanceData`, the
   device log and `startRecordingScreen` first. No page lists them.
3. Both: how long after a session its video is ready, and its format.
4. Both: an app upload, and that a session opens the reference it answers.
   Kobiton: the name of the state field in the parsing status (the adapter
   reads `state` and `status`), and that `appium:app` takes the reference.
5. BrowserStack: the profiling interval, and whether V1 answers mid-session.
6. Kobiton: the `getMetricInfo` answer, and which runtimes fill it.
7. Kobiton: the v2 API reference, which needs a browser to read.
8. BrowserStack: the field names in `plan.json` and `devices.json`.
9. Kobiton: the field names in `GET /v1/devices`, whether every device has its
   udid there, and how soon `isBooked` clears after a session ends.
10. Both: how the hub answers `GET /status`, which APEX asks before the run. Any
    answer below HTTP 500 counts as reachable.

## Sources

BrowserStack, under `https://www.browserstack.com/docs/app-automate/`: B1
`appium/get-session-id`; B2 `appium/set-up-tests/mark-tests-as-pass-fail`; B3
`appium/stability-best-practices`; B4 `appium/dynamic-device-allocation`; B5
`appium/set-up-tests/organize-tests`; B6 `appium/set-up-tests/specify-app`; B7
`api-reference/appium/apps`; B8 `appium/debug-failed-tests/app-performance`;
B9 `api-reference/appium/sessions`; B10
`appium/debug-failed-tests/video-recording`; B11
`appium/debug-failed-tests/device-logs`; B12
`appium/debug-failed-tests/network-logs`; B13
`appium/test-real-user-conditions/simulate-network-conditions`; B14
`appium/references/timeouts`; B15 `capabilities`; B16
`api-reference/appium/plan`; B17 `appium/run-tests-in-parallel/queue-tests`;
B18 `api-reference/introduction`; B19 `api-reference/appium/devices`.

Kobiton, under `https://docs.kobiton.com/` unless given in full: K1
`automation-testing/scripting/migrate-to-java-client-9_2_2`; K2
`automation-testing/capabilities/available-capabilities`; K3
`automation-testing/capabilities/auto-generate-capabilities`; K4
`automation-testing/get-a-session-id/using-the-kobiton-api`; K5
`automation-testing/basic-appium-server/launch-a-basic-appium-2-session`; K6
`kobiton-cli/cli-commands`; K7 `apps/upload-an-app/using-the-kobiton-api`; K8
`session-explorer/analytics/review-system-metrics`; K9
`https://api.kobiton.com/docs/`; K10
`automation-testing/scripting/obfuscate-private-data-in-appium-script`; K11
`automation-testing/local-devices/capture-network-payload-data`; K12
`automation-testing/session-timeouts/about-session-timeouts-for-kobiton`; K13
`automation-testing/basic-appium-server/launch-a-basic-appium-3-session`. Not
read: `https://api.kobiton.com/v2/docs`.

AWS, under `https://docs.aws.amazon.com/devicefarm/latest/` unless given in
full: A1 `developerguide/appium-endpoint-interaction.html`; A2
`APIReference/API_CreateRemoteAccessSession.html` and `API_ListDevices.html`;
A3 `developerguide/appium-endpoint-support.html`; A4
`developerguide/api-ref.html`; A5 `developerguide/limits.html`; A6
`developerguide/data-protection.html`; A7
`https://docs.aws.amazon.com/cli/latest/reference/devicefarm/list-samples.html`;
A8 `developerguide/how-to-access-session-results.html`; A9
`developerguide/how-to-use-session.html`; A10
`https://docs.aws.amazon.com/general/latest/gr/devicefarm.html`.
