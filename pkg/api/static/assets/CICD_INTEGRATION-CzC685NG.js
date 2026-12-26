var e=`# CI/CD Integration

APEX Load is designed to run as an automated performance gate in delivery
pipelines. \`apexctl\` exits non-zero on SLA breach and emits machine-readable
output (JSON + JUnit XML), so any CI system can fail a build on a regression and
surface the result in its native test UI.

## Building blocks

### Exit codes

| Command | Exit 0 | Exit 1 | Exit 2+ |
| --- | --- | --- | --- |
| \`apexctl ci run\` | passed | SLA breach, a run the project's validity gate fails (\`run_invalid\`), a \`fail_ci\` telemetry acceptance failure (\`telemetry_failed\`), or a run that executed and then failed or was aborted (\`execution_error\` or \`cancelled\` with status \`FAILED\`, \`ABORTED\` or \`NO_RESULTS\`) | configuration (including an unmapped inconclusive telemetry verdict, \`telemetry_inconclusive\`), other execution errors, timeout, or cancellation (see JSON \`outcome\`; the agent-v1 contract README lists every outcome and code) |
| \`apexctl run\` | test ran, no SLA breach | execution error **or** SLA breach | 2: bad arguments or configuration, including refused runtime overrides ([per-run runtime overrides](#per-run-runtime-overrides)); 3: controller or transport failure |
| \`apexctl status\` | not breached, not failed | SLA breached, or test FAILED/ABORTED | bad args / fetch error |
| \`apexctl wait\` | terminal COMPLETE, not breached | breach, a metric SLA or monitoring criterion that could not be judged (\`sla_incomplete\`), or test FAILED/ABORTED | 2: bad arguments; 3: timeout before a terminal state, or controller or transport failure |

A pipeline that simply runs \`apexctl run ... \` and lets a non-zero exit fail the
step already has a working performance gate.

### Machine-readable output

- \`--format json\` prints a result object (\`status\`, \`sla_evaluated\`,
  \`sla_breached\`, \`sla_details\`, \`transactions\`, \`errors\`, \`tps\`, \`duration_ms\`, and
  \`device_notes\` when an iOS device was a simulator or not confirmed). Nothing else goes to
  standard output. The JSON of \`apexctl wait\` and \`apexctl status\` has \`device_notes\` too.
- \`--junit <path>\` writes a JUnit XML report. The report contains an
  \`execution\` testcase (errors on a transport/runtime failure) and an \`sla\`
  testcase (fails on breach, with each breached threshold in the failure body;
  skipped when no thresholds are configured). This is the de-facto
  Ant/Surefire dialect consumed by GitHub Actions test reporters and artifact
  processors.
- \`apexctl brief <test-id>\` prints a finished run's agent brief: the verdict,
  \`blocking\` flag, reason codes, metrics against the newest saved baseline
  comparison, and ranked findings with stable ids (\`--format json|md|ctrf\`,
  \`--detail summary|standard|full\`). It exits 1 when the brief is blocking.
  The contract is \`docs/contracts/agent-v1/README.md\`.
- \`apexctl ci run\` (controller mode) adds three outputs, read with the run's own
  CI credentials once the gate has decided:
  - \`--agent-brief <path>\` writes the brief as JSON.
  - \`--ctrf <path>\` writes a CTRF test report.
  - \`--github-summary\` appends the brief's Markdown, at \`summary\` detail,
    after the gate summary, when the controller serves it. Summary detail
    carries no text from the system under test, so it is safe in a public
    job summary.

  None of the three changes the outcome or the exit code: the brief is read
  after the outcome is settled, outside \`--timeout\`, for at most 30 s. A brief
  the controller cannot serve is a warning on stderr. \`--agent-brief\` and \`--ctrf\`
  are refused in \`--execution-mode=local\`, which has no archive.

### SLA thresholds

Provide thresholds on the CLI (override) or in the script's \`goal_config\`:

\`\`\`
apexctl run --script order-flow.json \\
  --p95-latency-ms 800 \\
  --max-error-pct 2.0 \\
  --max-error-count 50 \\
  --junit apexload-results.xml
\`\`\`

CLI flags take precedence over script-declared goals (see
\`cmd/apexctl/sla.go:mergeGoalConfigs\`). Scripts may also define per-transaction
response-time SLAs in \`config.transaction_sla\` (\`default_threshold_ms\`,
\`default_required_met_pct\`, \`transactions.<name>\`), which apply in both local
\`apexctl\` runs and controller runs, can be overridden per run with
\`--runtime-overrides\`, and appear in \`transaction_response_time_sla_results\`.

### Metric SLAs

Controller runs are also judged by **metric SLAs**: pass/fail limits on route latency
and on monitored metrics (Prometheus, Dynatrace, Elastic and collector host packs),
judged once when the run ends. The deployment's system defaults
([Settings → Metric SLAs](#/settings?setting=metric-slas)) apply to every run,
pipeline runs included, so a run with no thresholds of its own can be failed by one.
A local \`apexctl run\` (no controller) has neither route probes nor monitors and is
never judged by them. The user guide's
[Metric SLAs](APPLICATION_USER_GUIDE.md#building-a-scenario) section describes the model.

\`apexctl ci run --metric-slas-file <path>\` adds a layer for one run, in controller
mode only. The file is one JSON object (at most 256 KiB; unknown fields are refused):

\`\`\`json
{
  "overrides": {
    "sla-3f9a1c0b7d2e": { "threshold": 150 },
    "sla-8b41e6a09c57": { "disabled": true }
  },
  "additional": [
    {
      "id": "checkout-queue-depth",
      "family": "monitor",
      "metric": "queue_depth",
      "unit": "count",
      "statistic": "max",
      "comparator": "lte",
      "threshold": 500,
      "severity": "fail",
      "enabled": true
    }
  ]
}
\`\`\`

\`overrides\` is keyed by a system default's id and can set \`disabled\`, \`threshold\`,
\`comparator\` and \`severity\`. Read the ids from \`defaults[].id\` in
\`GET /api/v1/projects/{id}/metric-slas\`; the dashboard does not show them. An id that
matches no default is ignored without an error, so a mistyped id changes nothing.

\`additional\` holds the run's own SLAs:

- \`id\` is required: 1 to 64 characters of \`a-z\`, \`0-9\`, \`_\` or \`-\`.
- \`enabled\` must be sent as \`true\`. \`apexctl\` refuses a file that omits it; a direct
  API request that omits it is accepted and the SLA is not applied.
- \`family\` is \`network_latency\`, \`monitor\` or \`device\`, \`statistic\` is \`avg\`, \`min\` or \`max\`,
  \`comparator\` is \`lt\`, \`lte\`, \`gt\`, \`gte\`, \`eq\` or \`neq\`, and \`severity\` is \`fail\` or
  \`warning\`.
- A \`network_latency\` SLA uses a route latency metric with its own unit (\`ms\`, or
  \`percent\` for \`probe_success_pct\`) and cannot carry \`source_id\` or \`pack\`.
- A \`device\` SLA judges a device observer's series, one per device label: \`app_crashes\`
  and \`app_not_responding\` (\`count\`, running totals), \`mem_pss_mb\` and
  \`mem_pss_growth_mb\` (\`MiB\`), \`cpu_pct\`, \`battery_drop_pct\` and \`janky_frames_pct\`
  (\`percent\`). It uses \`avg\` or \`max\` only, cannot carry \`source_id\` or \`pack\`, may
  filter only on \`device_label\`, and needs no monitoring. \`app_not_responding\` is not
  measured on iOS unless the script turned the freeze check on
  (\`appium:settings[accessibilityDeadline]\`). Without the check, a \`fail\` SLA on it is not
  evaluated for an iPad or iPhone, which ends the run \`sla_incomplete\`.
- Optional fields are \`name\`, \`source_id\` (one attached monitor), \`pack\`,
  \`dimensions\`, \`min_coverage_pct\` (0 to 100; omitted or 0 means 95, or 60 for a
  \`device\` SLA),
  \`start_offset_seconds\` and \`end_offset_seconds\`. Both offsets count seconds from the
  start of load and bound the judged window, so the end offset must be greater than
  the start offset; it does not trim the tail of the run.

A \`monitor\` SLA in \`additional\` needs monitors: the request is refused with a 400 when
run monitoring is off for the project, or when its \`source_id\` is not in the request's
\`--monitor-bindings-file\`. With monitoring on but nothing attached that reports the
metric, a fail-severity SLA cannot be judged and the run ends \`monitoring_incomplete\`.

The same object is \`goals.metric_slas\` on \`POST /api/v1/ci/runs\`.

A crash gate for a run with a device observer group fails the run on any app crash on
any device:

\`\`\`json
{
  "additional": [
    {
      "id": "no-app-crashes",
      "family": "device",
      "metric": "app_crashes",
      "unit": "count",
      "statistic": "max",
      "comparator": "eq",
      "threshold": 0,
      "severity": "fail",
      "enabled": true
    }
  ]
}
\`\`\`

A crash breaches it (\`sla_breached\`, exit 1). When the gate cannot judge a device (no
device reported, a device session never opened or reported nothing, crash detection was
off on a device, or an iPad's app was never seen in front),
the run's SLA status carries \`sla_incomplete: true\` and \`apexctl run --api\` and
\`apexctl wait\` exit 1; a CI run ends \`monitoring_incomplete\` (exit 3), as for any
fail-severity SLA that could not be judged. A run without a device observer group leaves
the gate not evaluated. A system default with the same rule instead ignores the devices it cannot judge (not
applicable). When a fail-severity device default judged nothing, \`apexctl\` prints "judged
nothing [not applicable]" with the reason and adds a skipped JUnit test case. The exit
code does not change. A default on a sampled metric, such as memory, still
makes the run incomplete when a device reported it for too little of the run.

To compare two device runs, pin the earlier one as a baseline, then ask for the
comparison on the later run, naming the baseline and the device acceptance metrics
(\`allow_other_scenarios\` only when the two runs used different scenarios):

\`\`\`bash
curl -sS -X POST "$APEX/api/v1/tests/$CURRENT/baseline-comparisons" \\
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \\
  -d '{"baseline_ids":["'"$BASELINE"'"],"regression_metrics":["device_ui_p90","device_launch_p90"]}'
\`\`\`

The response's \`devices\` rows hold each device's step times side by side and \`verdict\`
the regression verdict; \`GET .../baseline-comparisons/{comparison_id}?format=csv\`
exports them. App launch time is judged by a
transaction SLA on the launch step (for example P90 at most 1,500 ms on \`Launch app\`).

| Result | CI outcome | \`apexctl ci run\` exit |
| --- | --- | --- |
| A fail-severity SLA breached | \`sla_breached\` | 1 |
| A fail-severity SLA could not be judged (missing or thin evidence) and nothing breached | \`monitoring_incomplete\` | 3 |
| A warning-severity SLA breached or could not be judged | no effect, except under \`require_sla\` (below) | — |
| A system default that did not apply to the run | ignored | — |

Three rules follow from the layering:

- **\`require_sla\`.** A system default alone does not satisfy \`goals.require_sla\`. An
  enabled SLA in \`additional\` lets the request through; overrides alone do not. The
  run still needs one of its own criteria judged: a run whose only criteria were not
  judged (a warning-severity added SLA that could not be evaluated, for example) ends
  \`execution_error\`, exit 3.
- **An added SLA that reuses a default's id is set aside**, not rejected: the default
  judges the run and the added SLA is never evaluated. A \`require_sla\` request whose
  added SLAs are all set aside this way, and that has no other threshold, is refused
  with a 400.
- **Route latency on distributed runs.** A distributed run records no route latency
  probes today. A default route latency SLA is not applicable to it; an added
  fail-severity one cannot be judged and ends \`monitoring_incomplete\`.

Results appear as \`metric_sla_results\` in the CI run response and in
\`--json\`/\`--format json\` output, as lines under "Monitoring criteria:" in the GitHub
Check, under "Metric SLAs" in the step summary, and in JUnit as one testcase per SLA that applied
(\`metric_sla: <sentence> [<id>]\`): a breach is a failure (\`SLABreach\`), a fail-severity
SLA that was not evaluated is an error (\`SLANotEvaluated\`), a warning passes with a
note, and a warning-severity SLA that was not evaluated is skipped.

\`apexctl run --api\`, \`apexctl status\` and \`apexctl wait\` read the run's SLA status
from \`GET /api/v1/tests/{id}/sla-status\`. While a finished run's archive is being
finalized that endpoint answers 503 with \`code: sla_status_pending\`; \`run\` and \`wait\`
keep waiting (up to 35 minutes from the first pending answer) and \`status\` exits 3 so you can
check again. When the run's acceptance evidence is incomplete the status carries
\`sla_incomplete: true\`, and all three commands exit 1.

### Per-run runtime overrides

\`apexctl run --api <controller>\` can change runtime settings for one run without
editing the script: \`--runtime-overrides '<json>'\` or \`--runtime-overrides-file <path>\`
(\`-\` reads standard input) sends a runtime settings row as the run's
\`runtime_settings\`. List the paths to change in \`override_fields\`, so only those
fields change and the script keeps the rest:

\`\`\`
apexctl run --api https://apexload.internal --script order-flow.json \\
  --runtime-overrides '{"override_fields":["http.request_timeout_ms","think_time.type"],"http":{"request_timeout_ms":5000},"think_time":{"type":"none"}}'
\`\`\`

Without \`override_fields\` the row is a v1 row: most sections it gives replace the
script's whole section (the example's \`http\` would also drop the script's headers,
auth, TLS and proxy), while \`web_runtime\`, \`java_vuser\`, the compact \`browser\` block
and \`env\` merge the values given. The
[runtime override rows reference](RUNTIME_SETTINGS_PARITY.md#runtime-override-rows) has
the path grammar and rules.

- A service account or CI identity (an \`APEXLOAD_API_KEY\` or a bearer token) cannot
  create secrets, so credentials in the overrides must reference project secrets
  with \`{{secret.NAME}}\`.
- apexctl refuses a field it does not know before uploading anything;
  \`--allow-unknown-runtime-overrides\` sends it anyway for a newer controller. A
  controller at this version that does not know the field refuses the create with
  a 400 naming its JSON path, and apexctl exits 2 (an older controller ignored it).
- With \`override_fields\` the controller must advertise and confirm partial overrides
  (\`runtime_overrides_partial\` in \`GET /api/v1/dsl/config-catalog\`); otherwise the
  queued run is deleted and apexctl exits 2. A controller refusal of the overrides
  themselves also exits 2, as a configuration error that retrying will not fix, and
  the script apexctl uploaded for the run is deleted: an override path or value the
  controller refuses, and a value the script fails validation on once the overrides
  are applied (\`group[0]: config.pacing.type must be ...\`, \`config.base_url is empty\`,
  \`build redaction config: ...\`).
- \`apexctl ci run\` does not take runtime overrides; it refuses the flags, so put the
  settings in the script it runs. A local \`apexctl run\` (no \`--api\`) refuses them too
  ([scope decisions](RUNTIME_SETTINGS_PARITY.md#apexctl-runtime-overrides-need-the-controller)).
- Text apexctl prints itself (error lines, JUnit suite and script names)
  [follows \`redact_run_evidence\`](RUNTIME_SETTINGS_PARITY.md#apexctl-console-text-follows-the-run-evidence-setting)
  like run evidence: script literals and token-shaped values print as written
  when it is off. Turn it on for scripts whose CI logs are shared widely.

### Test a fresh app build

A pipeline that builds a mobile app can run the device script on that build. Upload the
app to the device cloud with the cloud's own API, then give the run the reference it
answers:

\`\`\`
apexctl run --api https://apexload.internal --script mobile-observer.json \\
  --runtime-overrides "{\\"override_fields\\":[\\"appium.app.ref\\",\\"appium.app.version\\",\\"appium.app.build\\"],\\"appium\\":{\\"app\\":{\\"ref\\":\\"$APP_URL\\",\\"version\\":\\"$APP_VERSION\\",\\"build\\":\\"$BUILD_NUMBER\\"}}}"
\`\`\`

For BrowserStack, \`APP_URL\` is the \`app_url\` of the upload's answer (\`bs://…\`). An
overridden reference replaces the script's app, a stored app file too, and drops the
version and build the script declared, so pass the new ones. An app that the script's
capabilities name still wins: name it in \`config.appium.app\` instead. The run and its
report show the build, and a baseline comparison shows both runs' builds.

### Test on several devices

A script with a device list (\`config.appium.devices\`) runs one VUser per device; the user
guide's [Several devices in one group](APPLICATION_USER_GUIDE.md#several-devices-in-one-group)
section describes it. The VUser count must be left out or be the list's length; any other
count is refused with both numbers.

| Command | Without \`--vusers\` |
| --- | --- |
| \`apexctl run\`, \`apexctl ci run --script-path\` | One VUser per listed device. With \`apexctl run --api\`, a list in the runtime overrides counts too |
| \`apexctl ci run --script-id\` | 10. \`apexctl\` does not see the script, so pass \`--vusers\` with the list's length |
| The \`apexload-run\` action | The same as \`apexctl ci run\`: leave \`vusers\` empty with \`script-path\`; with \`script-id\`, set it to the list's length |

The CI API (\`POST /api/v1/ci/runs\`) requires \`execution.vusers\`: send the list's length.
The project's GitHub Actions policy limits this count as it does for any run.

\`\`\`yaml
- uses: JasonCzech/Project_Stormrunner/.github/actions/apexload-run@v1
  with:
    controller-url: https://apexload.internal
    project-id: project-a
    script-id: mobile-observer
    vusers: "3" # the script lists three devices; leave it out with script-path
\`\`\`

The run fails before it starts when the device provider says that a listed device does
not exist or is busy, or when the Appium server does not answer. When only some devices
open, the run goes on with those, and each device that did not open counts as one error,
so an error threshold can still fail the gate. A run in which no device opened ends
\`FAILED\`. A local run (\`apexctl run\` without \`--api\`, or \`--execution-mode=local\`) is
stricter: it opens the devices one after another, asks no provider first, and fails when
one of them does not open.

## Patterns

### Pattern A — run-and-gate (self-contained)

One command runs the test and gates the build. Best when the load is small
enough to run on the CI agent, or when targeting an ephemeral PR environment via
\`--base-url\`.

\`\`\`
apexctl run --script order-flow.json --p95-latency-ms 800 --junit results.xml
\`\`\`

### Pattern B — controller-native CI gate (recommended)

For larger, distributed runs, use the bounded CI API through \`apexctl ci run\`.
This path binds the run to a project and GitHub identity, snapshots an inline
script without adding library clutter, refreshes short-lived OIDC credentials,
publishes the controller-owned Check, and aborts on cancellation.

\`\`\`
apexctl ci run \\
  --controller-url https://apexload.internal \\
  --project-id project-a \\
  --script-path order-flow.json \\
  --p95-latency-ms 800 \\
  --json .apexload/result.json \\
  --junit .apexload/result.xml
\`\`\`

OIDC is the default. The workflow grants \`id-token: write\`; a scoped
\`APEXLOAD_API_KEY\` is the fallback for GHES installations without Actions OIDC.
The fallback still verifies the exact workflow run through the controller's
GitHub App before accepting a load. Because that API cannot prove job-scoped
environment or runner claims, a project policy that requires either claim must
use OIDC rather than the API-key fallback.

Production and HA controllers must expose one stable, deployment-specific OIDC
audience. Set \`APEXLOAD_PUBLIC_URL\` to the canonical external HTTPS controller
URL (the controller derives an opaque audience from it), or set the explicit
\`APEXLOAD_CI_OIDC_AUDIENCE\` override and configure the same value in each
project Actions policy. Discovery and token exchange return \`503\` rather than
falling back to a generic or per-pod audience when neither value is available.
GitHub.com and GHES issuer/server policy URLs must use HTTPS; plaintext HTTP is
accepted only for explicit non-production development.

## Supported integration

| System | File | Notes |
| --- | --- | --- |
| GitHub Actions | \`.github/actions/apexload-run/action.yml\` | Canonical versioned composite action; emits JSON/JUnit paths for a caller-selected artifact action. Full input/output tables and signed-binary verification rules live in \`.github/actions/apexload-run/README.md\`. |

GitHub Actions is the sole supported CI/CD path. Obsolete Jenkins, Azure
Pipelines, and copy-to-activate workflow templates have been removed so the
canonical action and active workflows remain the only executable integration
contract. The [recipes for mobile app builds](#mobile-app-builds-on-other-ci-systems) on
other CI systems are documentation to copy, not supported integrations.

## Copy-ready GitHub Actions gates

### GitHub.com pull-request gate with OIDC

This job is intentionally disabled for fork pull requests. Those pull requests
should receive static DSL validation from the authoritative \`CI\` workflow only.
That workflow always publishes \`CI / Required\`: GitHub.com uses an ephemeral
hosted runner, while GHES requires the isolated \`apexload-ci-unprivileged\`
runner label. Full CI remains enabled for same-repository and Dependabot pull
requests, and no fork job may fall back to a trusted runner group.

\`\`\`yaml
name: APEX Load gate
on:
  pull_request:
  workflow_dispatch:

permissions:
  contents: read
  id-token: write

jobs:
  performance:
    if: github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name == github.repository
    runs-on: ubuntu-24.04
    timeout-minutes: 40
    steps:
      - uses: actions/checkout@11bd71901bbe5b1630ceea73d27597364c9af683 # v4.2.2
        with:
          persist-credentials: false
      - id: apexload
        uses: JasonCzech/Project_Stormrunner/.github/actions/apexload-run@v1
        with:
          controller-url: https://apexload.internal.example
          project-id: checkout-service
          script-path: performance/order-flow.json
          p95-latency-ms: "800"
          max-error-pct: "2"
          timeout: 30m
      - if: always()
        uses: actions/upload-artifact@ea165f8d65b6e75b540449e92b4886f43607fa02 # v4.6.2
        with:
          name: apexload-evidence
          path: |
            \${{ steps.apexload.outputs.json-path }}
            \${{ steps.apexload.outputs.junit-path }}
          if-no-files-found: error
          include-hidden-files: true
\`\`\`

Pin regulated consumers to the immutable semantic action tag or full commit
instead of the moving \`v1\` tag. A trusted-branch nightly or release gate uses
the same job under \`schedule\`, \`push\` to a protected branch, or a protected
environment; increase VUsers/duration only within the controller project policy.

### GHES/private-controller gate with scoped API key

Use this only when the GHES Actions OIDC issuer is not usable. The runner group
must reject public/fork jobs and have network reachability to the private
controller and the approved target allowlist. Mirror the exact action commits
before using this example.

\`\`\`yaml
name: APEX Load GHES gate
on:
  workflow_dispatch:

permissions:
  contents: read

jobs:
  performance:
    runs-on: [self-hosted, linux, x64, apexload-private]
    timeout-minutes: 40
    steps:
      - uses: actions/checkout@11bd71901bbe5b1630ceea73d27597364c9af683 # mirrored v4.2.2
        with:
          persist-credentials: false
      - id: apexload
        uses: JasonCzech/Project_Stormrunner/.github/actions/apexload-run@v1.0.0
        env:
          APEXLOAD_API_KEY: \${{ secrets.APEXLOAD_CI_RUNNER_API_KEY }}
        with:
          auth-mode: api-key
          controller-url: https://apexload.corp.example
          project-id: checkout-service
          script-id: trusted-nightly-script
          apexctl-version: v1.0.0
          release-base-url: https://artifacts.corp.example/apexload/releases/download
          release-public-key: .github/apexload-release-signing-key.pem
      - if: always()
        uses: actions/upload-artifact@c6a3b2bd78b3985e4b2f15397fec357f0fd808de # mirrored v3.2.2-node20 for GHES
        with:
          name: apexload-evidence
          path: |
            \${{ steps.apexload.outputs.json-path }}
            \${{ steps.apexload.outputs.junit-path }}
          if-no-files-found: error
          include-hidden-files: true
\`\`\`

The canonical action provisions Node 24 for signed-manifest validation. An
air-gapped GHES installation must mirror the pinned \`actions/setup-node\` action
and Node toolcache, as well as the APEX release assets. The public key file in
the example is reviewed source protected by CODEOWNERS; it is not a secret.

### Explicit runner-local smoke

Local mode is limited to a small deterministic smoke and never substitutes for
the controller-backed distributed gate:

\`\`\`yaml
- id: smoke
  uses: JasonCzech/Project_Stormrunner/.github/actions/apexload-run@v1
  with:
    execution-mode: local
    script-path: performance/smoke.json
    vusers: "1"
    duration: 15s
    publish-check: "false"
    require-sla: "true"
\`\`\`

### Gate a fresh mobile build

The action has no input for runtime overrides, so write the new app into the device script
before the gate. The \`upload\` step is yours: it uploads the \`.ipa\` to the device cloud and
sets the output \`app-ref\` to the reference the cloud answers.

\`\`\`yaml
- name: Put the new app into the device script
  env:
    APP_REF: \${{ steps.upload.outputs.app-ref }}
    APP_VERSION: "4.2.0"
    APP_BUILD: \${{ github.run_number }}
  run: |
    jq 'del(.config.appium.capabilities | .["appium:app"], .app, .["kobiton:app"])
      | .config.appium.app = ((.config.appium.app // {} | del(.file))
      + {ref: env.APP_REF, version: env.APP_VERSION, build: env.APP_BUILD})' \\
      performance/ipad-observer.json > performance/ipad-observer.ci.json
- id: device
  uses: JasonCzech/Project_Stormrunner/.github/actions/apexload-run@v1
  with:
    controller-url: https://apexload.internal.example
    project-id: checkout-service
    script-path: performance/ipad-observer.ci.json
    vusers: "1" # one iPad; leave it out for a script with a device list
    duration: 5m
    max-error-count: "0"
    evidence-directory: apexload-results
- if: always()
  uses: actions/upload-artifact@ea165f8d65b6e75b540449e92b4886f43607fa02 # v4.6.2
  with:
    name: apexload-device-evidence
    path: apexload-results
\`\`\`

An app that the script's capabilities name wins over \`config.appium.app\`, and the gate would
then measure the old app. The \`jq\` step removes the usual keys. Remove such a key inside
\`appium:options\` yourself. \`APP_VERSION\` and \`APP_BUILD\` are labels for the report: pass what
your build puts into the app.

The project's GitHub Actions policy must allow the protocol \`appium\` and the device cloud's
hub as a target host, if it limits them. The CI API runs one script, so this gate measures
the app without load beside it. For a scenario with load, use the script of the
[recipes below](#mobile-app-builds-on-other-ci-systems) in a job step; that run has no
Check. To fail the gate on an app crash, see the crash gate in
[Metric SLAs](#metric-slas): the action has no input for it, \`apexctl ci run\` has
\`--metric-slas-file\`.

### API-key rotation and air-gapped mirroring

Create one service account per project with only the \`ci_runner\` project role,
exact scopes \`tests:run\` and \`results:read\`, and a future expiry. The one-time
key is stored only in the protected environment secret. Rotate it through
\`POST /api/v1/auth/service-accounts/{id}/rotate\`, update the environment secret
immediately, run a trusted smoke, and confirm the old key is rejected. See
[AUTH_RBAC_OPERATIONS_RUNBOOK.md](AUTH_RBAC_OPERATIONS_RUNBOOK.md#service-accounts)
for lifecycle and audit checks.

For an air-gapped consumer, mirror the semantic Release without changing any
asset bytes or filenames, verify \`SHA256SUMS.sig\` at ingestion, mirror the APEX
action and every nested pinned action commit, and configure \`release-base-url\`
plus the matching public key as shown above. The consumer needs no APEX source
or Go toolchain. See
[GITHUB_ACTIONS_RELEASE_AND_DEPLOYMENT.md](GITHUB_ACTIONS_RELEASE_AND_DEPLOYMENT.md#github-enterprise-server-compatibility)
for runner/tool mirrors and the qualification gate.

## Mobile app builds on other CI systems

These recipes build an iPad app on Jenkins, Azure DevOps or Bitrise, run a load test with
a device observer beside the load, and fail the build on its verdict.

They are documentation to copy, not maintained integrations. GitHub Actions stays the only
supported integration, and the controller's CI API (\`apexctl ci run\`, the Check, the
\`ci_runner\` keys) works with GitHub only. The recipes use the general API with an ordinary
service account instead.

**What was tried.** The shell script and the [device gates](#device-gates) ran from start to
finish with a controller, HTTP load and an iPad simulator: a build that passes, one whose
app starts too slowly, a cancelled job, an iPad lost during the run, and one that never
opened. Downloading
\`apexctl\` and uploading an app were tried with stand-ins only. That trial was made before a
single iPad's session opened beside the load: the run with the iPad that never opened now
ends differently, see **The iPad did not open**, and has not been tried again. The three CI files have not
run on their CI systems, and nothing here has run against a real iPad, a BrowserStack
account or a Kobiton account.

### Prepare APEX Load once

1. Save the device script and, in the same project, a scenario with your HTTP load groups
   and the iPad's group as an observer. The recipes start this scenario. \`apexctl run --api\`
   cannot do that: it runs one script as one group. If you need only the device script,
   use it as in [Test a fresh app build](#test-a-fresh-app-build). Turn the scenario's
   shakeout off: a shakeout that fails waits for a person, and the job waits with it.
2. Put the pass criteria in the scenario, see [Device gates](#device-gates): a script there
   adds them. Without them a
   run that completes can fail only on what applies by itself: the deployment's default
   metric SLAs, a response-time SLA in a script (\`config.transaction_sla\`), and for a device
   script without a default target there the built-in target of 2 seconds for 95% of its
   screen changes. The user guide describes that target, and how to change it, under "The
   built-in 2-second target".
3. Keep nothing a run needs in the scenario-wide runtime settings. The recipe sends the new
   app as the run's settings, and they **replace all of the scenario-wide ones** for that
   run. Lost with them are, for example, response-time targets per transaction and their
   must-meet share, the must-meet share of the default target (the editor's **Must meet (%)**
   beside **Default transaction SLA in seconds**: without it 95% applies), a default target written there through the API
   (\`runtime_settings.transaction_sla\`), and redaction (\`log.redact_run_evidence\` and the
   redaction rules), so the report that the job publishes can show what you meant to hide.
   Put such settings in the scripts or on each group: a group's own settings stay. The
   scenario editor's **Default transaction SLA in seconds** stays too, since it is saved
   with the scenario's goals. It judges every group, the iPad's too. The iPad's group must
   not set the app itself. Remove an app that the script's capabilities name: it would win.
4. Create a [service account](AUTH_RBAC_OPERATIONS_RUNBOOK.md#service-accounts) with the
   project role \`editor\` on that project only, the scopes \`tests:run\` and \`results:read\`,
   and an expiry date. Add \`scripts:write\` only if APEX Load uploads the app. Store the key
   in the CI system's secret store. A \`ci_runner\` key is refused (403).
5. Get the public key that verifies APEX Load releases from your release owner and commit
   it, for example as \`ci/apexload-release-signing-key.pem\`. It is not a secret, but it is
   what the check trusts: review changes to it, and never download it beside the binary.

### What the recipe does

1. **Build the app.** The \`.ipa\` must be signed the way your device cloud, or the
   [held iPad](#a-held-ipad), needs it.
2. **Get \`apexctl\`.** The script downloads \`apexctl_<version>_<os>_<arch>\`, \`SHA256SUMS\` and
   \`SHA256SUMS.sig\` of one release, checks the signature with your public key and then the
   binary's checksum. Releases have Linux (\`amd64\`, \`arm64\`) and Apple silicon macOS
   (\`darwin_arm64\`) binaries for these agents, and none for Intel Macs: on those, build the
   app there and run the script in a second job on Linux, as the Azure DevOps file does.
   \`APEXCTL_VERSION\` in the examples is a placeholder: name a release your release owner
   gives you, one that has \`apexctl report export\`. If the agent cannot
   read the release page without signing in, mirror the files unchanged and point
   \`APEXCTL_RELEASES\` at the mirror.
3. **Name the app.** Set one of these:

   | Variable | What happens |
   | --- | --- |
   | \`APP_FILE\` | The script uploads the \`.ipa\` to APEX Load (\`POST /api/v1/scripts/import/{id}/device-app/upload\`; \`apexctl\` has no command for it) and the run gets it as \`appium.app.file\`. The controller sends it to the cloud before any load starts. BrowserStack and Kobiton only, at most 256 MiB. The shipped ingress takes 64 MB (\`proxy-body-size\`): raise it for a larger app. The project's domain must allow imports (\`script_builder.imports\`). APEX Load keeps each uploaded file |
   | \`APP_REF\` | You upload the app with the cloud's own tool in an earlier step and pass the reference it answers, such as \`bs://…\` or \`kobiton-store:…\`. The run gets it as \`appium.app.ref\` |
   | \`APP_INSTALLED=yes\` | The build is on the iPad already. The run only gets the version and build, for the report |

   \`APP_VERSION\` and \`APP_BUILD\` are always required. Pass the values that your build puts
   into the app. APEX Load reads them back only from a local Android device or a real iPad,
   and BrowserStack names the version; what is read or named wins, anywhere else a wrong value is what the report shows.

   The settings have the form that \`--runtime-overrides\` takes, see
   [Test a fresh app build](#test-a-fresh-app-build).
4. **Run and wait.** The script creates the run, notes its id, starts it and calls
   \`apexctl wait\`, which waits for the verdict and writes the JUnit file.
5. **Keep the results.** \`apexload-results/\` holds \`junit.xml\` and, once there is a verdict,
   usually \`report.html\`; a run that failed before its load began may have none. The build
   fails on a non-zero exit; the CI files publish the folder either way. A run that never
   started has no JUnit file. **Before you publish the report**, make sure that it holds no
   credentials: those written in a script, unlike project secrets, can appear in it as long
   as the script's \`log.redact_run_evidence\` is off, which is the default. Everyone who can
   open the build can open the report.

| Exit code | Meaning |
| --- | --- |
| 0 | The run completed and passed |
| 1 | An SLA was breached, a metric SLA or monitoring criterion could not be judged (\`sla_incomplete\`), or the run ended \`FAILED\` or \`ABORTED\`. For a run that ended \`FAILED\` the log shows the run's own reason, for example an app that the device cloud refused, or an iPad that did not open |
| 2 | A setting is missing or wrong, the signature or checksum did not match, or the JUnit file could not be written |
| 3 | The controller or the release page could not be reached or refused a request (an upload to APEX Load too), or there was no verdict in time |
| 130, 143 | The job was cancelled |

\`apexctl\` itself uses 0 to 3 the same way: see [Exit codes](#exit-codes).

**The iPad did not open.** The session opens beside the load, and an iPad that does not
open does not stop it. In a run with a load group, as these recipes start, the run
completes: the log shows only which [device gates](#device-gates) failed, and **without
those gates the build passes**. The reason is in the report's **Device experience**
section. Only a run whose groups are all device observers ends \`FAILED\`, with "no device
session could be opened" and the reason.

**No verdict.** With exit code 3 after the wait, the log shows the status the run had, and
the script aborts the run.

**The time limit.** \`RUN_TIMEOUT\` is how long the script waits for the verdict before it
aborts the run and ends with 3: \`60m\` unless you set it, written like \`90m\` or \`2h\`. It
includes the time the run spends in a queue and on uploading the app. Make it longer than
the scenario needs and shorter than the limit of the CI step.

**A cancelled job.** \`apexctl wait\` and \`apexctl run --api\` do not stop a run when they are
interrupted: \`apexctl\` ends and the run goes on. Only \`apexctl ci run\` aborts its run. The
script therefore catches the signal and aborts the run itself, also when \`apexctl wait\`
runs out of time. A CI system may kill it before that, so the Jenkins and Azure files call
it again with \`abort\`. If neither gets through, the run goes on until its planned end.

### The shared script

Commit this once, for example as \`ci/apexload-mobile.sh\`. All three CI files call it, so
there is one copy to maintain. The agent needs \`curl\`, \`jq\` and \`openssl\`. The API key
reaches \`curl\` in a private file and \`apexctl\` in the environment, never on a command line.

\`\`\`sh
#!/bin/sh
# Runs a saved APEX Load scenario on a fresh app build and gates the job on it.
#   apexload-mobile.sh run     start the run, wait for its verdict, keep the results
#   apexload-mobile.sh abort   end a run that a stopped job left behind
# The configuration comes from environment variables. Never add \`set -x\`.
set -eu
umask 077

results=apexload-results
running=$results/running-test-id
wait_pid=
work=$(mktemp -d)

die() { echo "$1" >&2; exit 2; }

need() {
  for name in "$@"; do
    [ -n "$(printenv "$name")" ] || die "set the environment variable $name"
  done
}

# api METHOD PATH [curl option...]: the answer goes to $work/answer.
api() {
  method=$1 path=$2
  shift 2
  code=$(curl --silent --show-error --connect-timeout 30 --max-time 900 \\
    --request "$method" --header "@$work/key" --output "$work/answer" \\
    --write-out '%{http_code}' "$@" "\${APEXLOAD_API%/}$path") || return 3
  case $code in 2??) return 0 ;; esac
  echo "$method $path answered HTTP $code" >&2
  cat "$work/answer" >&2 || :
  return 3
}

abort_run() {
  [ -s "$running" ] || return 0
  read -r id <"$running"
  if api POST "/api/v1/tests/$id/abort" --data '' --max-time 20; then
    # A run that had already ended answers too: say what its status is.
    echo "Asked to abort run $id: its status is $(jq -r '.status // "not given"' "$work/answer")"
    rm -f "$running"
  else
    echo "Run $id may still be going: abort it in APEX Load" >&2
    return 3
  fi
}

# Runs at every exit: ends a run that has no verdict yet.
cleanup() {
  status=$?
  trap - EXIT
  trap '' INT TERM
  [ -z "$wait_pid" ] || kill "$wait_pid" 2>/dev/null || :
  abort_run || { sleep 5 && abort_run; } || [ "$status" -ne 0 ] || status=3
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# why prints the reason of a run that has not completed, such as why the device
# cloud refused the app.
why() {
  api GET "/api/v1/tests/$test_id" --max-time 20 || return 0
  jq -r 'select(.status != "COMPLETE") | "Run status \\(.status): \\(.error // "no reason given")"' \\
    "$work/answer" >&2 || :
}

install_apexctl() {
  version=\${APEXCTL_VERSION#v}
  os=$(uname -s | tr '[:upper:]' '[:lower:]')
  case $(uname -m) in
    arm64 | aarch64) arch=arm64 ;;
    x86_64 | amd64) arch=amd64 ;;
    *) die "no apexctl for $(uname -m)" ;;
  esac
  [ "$os-$arch" != darwin-amd64 ] || die "no apexctl for Intel Macs: run this step on Linux"
  asset=apexctl_\${version}_\${os}_\${arch}
  for file in "$asset" SHA256SUMS SHA256SUMS.sig; do
    curl --fail --silent --show-error --location --proto '=https' --tlsv1.2 --retry 3 \\
      --connect-timeout 30 --max-time 300 \\
      --output "$work/$file" "$APEXCTL_RELEASES/v$version/$file" || exit 3
  done
  openssl dgst -sha256 -verify "$APEXCTL_PUBLIC_KEY" \\
    -signature "$work/SHA256SUMS.sig" "$work/SHA256SUMS" >/dev/null ||
    die "the signature of SHA256SUMS does not match $APEXCTL_PUBLIC_KEY"
  expected=$(awk -v name="$asset" '$2 == name || $2 == "*" name { print $1 }' "$work/SHA256SUMS")
  actual=$(openssl dgst -sha256 -r "$work/$asset" | cut -d ' ' -f 1)
  if [ -z "$expected" ] || [ "$expected" != "$actual" ]; then
    die "the checksum of $asset does not match SHA256SUMS"
  fi
  apexctl=$work/$asset
  chmod 700 "$apexctl"
}

mkdir -p "$results"
# A reused workspace must not publish the last build's results as this one's.
[ "\${1:-}" != run ] || rm -f "$results/junit.xml" "$results/report.html"
for tool in curl jq openssl; do
  command -v "$tool" >/dev/null || die "this agent has no $tool"
done
need APEXLOAD_API APEXLOAD_API_KEY
# printf is part of the shell, so the key is on no command line.
printf 'X-APEXLoad-API-Key: %s\\n' "$APEXLOAD_API_KEY" >"$work/key"

case \${1:-} in
  abort) exit 0 ;; # cleanup does it
  run) ;;
  *) die "usage: apexload-mobile.sh run|abort" ;;
esac

need APEXLOAD_SCENARIO_ID APP_VERSION APP_BUILD
abort_run || : # a killed job may have left its run in this workspace
rm -f "$running"

if [ -n "\${APEXCTL_PATH:-}" ]; then
  apexctl=$APEXCTL_PATH # an apexctl that is on the agent already
else
  need APEXCTL_VERSION APEXCTL_RELEASES APEXCTL_PUBLIC_KEY
  install_apexctl
fi

# The app: a file APEX Load uploads, a reference the device cloud answered, or
# the build that is on the held iPad already.
if [ -n "\${APP_FILE:-}" ]; then
  need APEXLOAD_PROJECT_ID
  [ -f "$APP_FILE" ] || die "there is no file $APP_FILE (APP_FILE)"
  api POST "/api/v1/scripts/import/device-app/device-app/upload?project_id=$APEXLOAD_PROJECT_ID" \\
    --form "file=@$APP_FILE"
  jq '{file: {file_name, storage_ref, sha256, size_bytes}}' "$work/answer" >"$work/app"
elif [ -n "\${APP_REF:-}" ]; then
  jq -n '{ref: env.APP_REF}' >"$work/app"
elif [ "\${APP_INSTALLED:-}" = yes ]; then
  echo '{}' >"$work/app"
else
  die "set APP_FILE, APP_REF or APP_INSTALLED=yes"
fi
jq '. + {version: env.APP_VERSION, build: env.APP_BUILD}
  | {scenario_id: env.APEXLOAD_SCENARIO_ID,
     runtime_settings: {override_fields: (keys | map("appium.app." + .)), appium: {app: .}}}' \\
  "$work/app" >"$work/request"

# Creating a run starts nothing, so its id is on disk before any load runs.
api POST /api/v1/tests --header 'Content-Type: application/json' --data "@$work/request"
test_id=$(jq -er .id "$work/answer") || exit 3
echo "$test_id" >"$running"
echo "APEX Load run $test_id"
api POST "/api/v1/tests/$test_id/start" --data '' || {
  why
  exit 3
}

# In the background, so that a signal reaches this script while it waits.
gate=0
"$apexctl" wait --api "$APEXLOAD_API" --test "$test_id" \\
  --timeout "\${RUN_TIMEOUT:-60m}" --junit "$results/junit.xml" &
wait_pid=$!
wait "$wait_pid" || gate=$?
wait_pid=

if [ "$gate" -le 1 ]; then # a verdict, so the run is over
  rm -f "$running"
  [ "$gate" -eq 0 ] || why
  # A failed run's archive can come a little later than its verdict.
  for pause in 5 15 30 0; do
    "$apexctl" report export "$test_id" --format html -o "$results/report.html" && break
    [ "$pause" -gt 0 ] || echo "No report could be exported: look at the run in APEX Load" >&2
    sleep "$pause"
  done
else
  why # no verdict: cleanup ends the run
fi
exit "$gate"
\`\`\`

### Jenkins

Needs the Credentials Binding and JUnit plugins. Store the API key as a **Secret text**
credential with the ID \`apexload-api-key\`, and the udid of your iPad as one with the ID
\`apexload-ipad-udid\`. The file is for [a held iPad](#a-held-ipad): its agent is the Mac
that holds the iPad, and it installs the build there (not tried on a real iPad). For
BrowserStack or Kobiton, remove the install stage and the udid, and set \`APP_FILE\` in place
of \`APP_INSTALLED\`.

\`\`\`groovy
pipeline {
  agent { label 'ipad-mac' }
  options {
    timeout(time: 3, unit: 'HOURS')
    disableConcurrentBuilds()
  }
  environment {
    APEXLOAD_API         = 'https://apexload.internal'
    APEXLOAD_PROJECT_ID  = 'project-a'
    APEXLOAD_SCENARIO_ID = 'your-scenario-id'
    APEXCTL_VERSION      = 'v1.0.0'
    APEXCTL_RELEASES     = 'https://artifacts.corp.example/apexload/releases/download'
    APEXCTL_PUBLIC_KEY   = 'ci/apexload-release-signing-key.pem'
    APP_INSTALLED        = 'yes' // BrowserStack and Kobiton: APP_FILE = 'build/Shop.ipa'
    APP_VERSION          = '4.2.0'
    APP_BUILD            = "\${env.BUILD_NUMBER}"
  }
  stages {
    stage('Build the app') {
      steps { sh './ci/build-ipa.sh' }
    }
    stage('Install the app on the iPad') {
      environment { IPAD_UDID = credentials('apexload-ipad-udid') }
      steps { sh 'xcrun devicectl device install app --device "$IPAD_UDID" build/Shop.ipa' }
    }
    stage('Load test with an iPad') {
      steps {
        withCredentials([string(credentialsId: 'apexload-api-key', variable: 'APEXLOAD_API_KEY')]) {
          timeout(time: 2, unit: 'HOURS') {
            sh 'exec sh ci/apexload-mobile.sh run'
          }
        }
      }
      post {
        always {
          junit testResults: 'apexload-results/junit.xml', allowEmptyResults: true
          archiveArtifacts artifacts: 'apexload-results/*', allowEmptyArchive: true
          withCredentials([string(credentialsId: 'apexload-api-key', variable: 'APEXLOAD_API_KEY')]) {
            sh 'sh ci/apexload-mobile.sh abort'
          }
        }
      }
    }
  }
}
\`\`\`

### Azure DevOps

Create the variable group \`apexload\` with the secret variable \`APEXLOAD_API_KEY\`. Azure
gives a secret only to steps that list it under \`env\`. The app is built on a Mac and the
load test runs in a second job on Linux, because the Macs that Microsoft hosts have Intel
processors, for which there is no \`apexctl\`. \`APP_FILE\` in it is for BrowserStack and
Kobiton only. For [a held iPad](#a-held-ipad), set \`APP_INSTALLED: "yes"\` in its place and
install the build in a job on the Mac that holds the iPad.

\`\`\`yaml
trigger:
  - main

variables:
  - group: apexload
  - name: APEXLOAD_API
    value: https://apexload.internal
  - name: APEXLOAD_PROJECT_ID
    value: project-a
  - name: APEXLOAD_SCENARIO_ID
    value: your-scenario-id
  - name: APEXCTL_VERSION
    value: v1.0.0
  - name: APEXCTL_RELEASES
    value: https://artifacts.corp.example/apexload/releases/download
  - name: APEXCTL_PUBLIC_KEY
    value: ci/apexload-release-signing-key.pem
  - name: APP_VERSION
    value: 4.2.0
  - name: APP_BUILD
    value: $(Build.BuildId)

jobs:
  - job: build_app
    pool:
      vmImage: macOS-15
    steps:
      - checkout: self
      - script: ./ci/build-ipa.sh
        displayName: Build the app
      - publish: build/Shop.ipa
        artifact: app

  - job: mobile_load
    dependsOn: build_app
    pool:
      vmImage: ubuntu-24.04
    timeoutInMinutes: 180
    cancelTimeoutInMinutes: 5
    steps:
      - checkout: self
        clean: true
      - download: current
        artifact: app
      - script: exec sh ci/apexload-mobile.sh run
        displayName: Load test with an iPad
        timeoutInMinutes: 120
        env:
          APEXLOAD_API_KEY: $(APEXLOAD_API_KEY)
          APP_FILE: $(Pipeline.Workspace)/app/Shop.ipa
      - script: exec sh ci/apexload-mobile.sh abort
        displayName: End a run that is still going
        condition: always()
        env:
          APEXLOAD_API_KEY: $(APEXLOAD_API_KEY)
      - task: PublishTestResults@2
        condition: always()
        inputs:
          testResultsFormat: JUnit
          testResultsFiles: apexload-results/junit.xml
      - publish: apexload-results
        artifact: apexload-results-$(System.JobAttempt) # a rerun needs a new name
        condition: always()
\`\`\`

The time your agents allow for one job can be shorter than \`timeoutInMinutes\`: on
Microsoft-hosted agents it is 60 minutes without a paid parallel job and 6 hours with one.
Set \`RUN_TIMEOUT\` well below it. A Microsoft-hosted agent must be able to reach the controller; use your own agents if it
cannot.

### Bitrise

Add \`APEXLOAD_API_KEY\` under **Secrets** and do not expose it to pull requests. \`APP_FILE\`
in this file is for BrowserStack and Kobiton only. For [a held iPad](#a-held-ipad), set
\`APP_INSTALLED: "yes"\` in its place and install the build in a step before the load test.

\`\`\`yaml
format_version: "25"
default_step_lib_source: https://github.com/bitrise-io/bitrise-steplib.git
project_type: ios

app:
  envs:
    - APEXLOAD_API: https://apexload.internal
    - APEXLOAD_PROJECT_ID: project-a
    - APEXLOAD_SCENARIO_ID: your-scenario-id
    - APEXCTL_VERSION: v1.0.0
    - APEXCTL_RELEASES: https://artifacts.corp.example/apexload/releases/download
    - APEXCTL_PUBLIC_KEY: ci/apexload-release-signing-key.pem
    - APP_FILE: build/Shop.ipa
    - APP_VERSION: "4.2.0"
    - APP_BUILD: $BITRISE_BUILD_NUMBER

workflows:
  mobile-load:
    steps:
      - git-clone@8: {}
      - script@1:
          title: Build the app
          inputs:
            - content: |
                #!/bin/sh
                set -eu
                exec ./ci/build-ipa.sh
      - script@1:
          title: Load test with an iPad
          timeout: 7200
          inputs:
            - content: |
                #!/bin/sh
                set -eu
                exec sh ci/apexload-mobile.sh run
      - script@1:
          title: End a run that is still going
          is_always_run: true
          inputs:
            - content: |
                #!/bin/sh
                set -eu
                exec sh ci/apexload-mobile.sh abort
      - deploy-to-bitrise-io@3:
          is_always_run: true
          inputs:
            - deploy_path: apexload-results
\`\`\`

This keeps the JUnit file and the report as build artifacts. To see the results under
**Test Reports** as well, add Bitrise's step **Export test results to Test Reports** before
the last one, set it to run even when a step failed, and point it at
\`apexload-results/junit.xml\`.

Do not count on the last two steps when you abort a build by hand or when it reaches a time
limit of your plan: the machine may be gone before they run. Then look for the run in APEX
Load and abort it there. The run's id is in the build log. Choose a \`RUN_TIMEOUT\` that fits
into your plan's limit.

### Device gates

These gates suit an iPad. They go in the scenario's \`goal_config\`, so every run of the
scenario has them. Rules in a script's own \`goal_config\` do not apply to a scenario run. A
crash gate alone is not enough: it stays green when the iPad is lost during the run or its
steps fail.

- **No crash.** The metric SLA \`no-app-crashes\`. It fails the run on any app crash on any
  device. It also fails the build when no device could be watched, for example because the
  iPad's session never opened (\`sla_incomplete\`).
- **App start time.** The rule with \`p90_duration_ms\`. Failed launches count in the
  percentile too, and one that fails quickly makes it look better. Measure the launch
  with an \`appium_launch_app\` step. A time rule on another step is not judged, and does not
  fail the build, when the step's next screen was already there each time: the log then
  shows \`not_evaluated\`.
- **Every step has a transaction of its own.** The rules below judge transactions. Check
  that **Automatic transaction wrapping** (in the script's Runtime settings › Run logic &
  pacing) is **Per action** in the device script:
  \`config.run_logic.auto_transactions: "per_action"\`. Without it a \`minimum_count\` on a step
  finds 0 and fails a healthy build, and the built-in 2-second target does not judge the
  steps. Steps in the script's \`init\` have no transaction: write no rules for them.
- **Every step ran and worked.** Two rules for each step: \`error_count\` 0, and
  \`minimum_count\`. **You need both.** A rule sees only the step it names. If no such step
  ran, \`error_count\` is 0 and passes, and a time rule is not judged: neither fails the
  build. \`minimum_count\` does, so it also catches a misspelled name. Write the pair for
  every device step (\`appium_…\`) of the script's \`actions\`, not for pauses and other steps
  that do not reach the device, and set the number a little below that of a healthy run.
- **The iPad stayed.** The rule on \`session renewal\`. When APEX Load loses the session and
  cannot open a new one before the next iteration, it records a failed action with that
  name. Without a loss the rule counts 0 and passes. A loss in the very last iteration
  shows only as an error of the step it hit.

One case escapes all transaction rules: a distributed run in which a load generator was
replaced, because the scenario has \`assignment.tolerate_generator_loss\` or an operator
evacuated the generator, when that generator's results are missing. None of the rules is
judged then, \`minimum_count\` included, and the log shows \`not_evaluated\` for each.

The scenario editor has no fields for transaction rules, so set them through the API with
the script below. Save it as \`apexload-device-gates.sh\` and run it with the name of
the iPad's group, the name of the launch step, its P90 limit in milliseconds, the least
number of times each step must run, and then the names of the other device steps:

\`\`\`sh
APEXLOAD_API=https://apexload.internal APEXLOAD_SCENARIO_ID=your-scenario-id \\
  sh apexload-device-gates.sh iPad "Launch app" 1500 20 "Open the order"
\`\`\`

It needs \`curl\`, \`jq\` 1.6 or newer, and the key in \`APEXLOAD_API_KEY\`. Run it again after
you rename the iPad's group, rename, add or drop a step, or change a limit. When the
scenario has no group with the name you give, it stops with an error and changes nothing.
The group needs a name in the scenario itself. A scenario saved through the API can have a
group without one; the script lists it as \`(no name)\`. Give it a name first.

It records the rules it wrote in a state file,
\`apexload-device-gates.<scenario id>.json\` in the folder you run it from
(\`APEXLOAD_GATES_STATE\` names another file). **Keep that file with the script**, for
example commit it. On a later run the script removes only the rules in that file that are
still exactly as it wrote them, for the group you name and for any group that the scenario
no longer has, then adds the new ones. So after you rename the iPad's group, run it with
the new name: the rules for the old name go. Until then their \`minimum_count\` finds 0 and
fails every build. **If you renamed another device's group too, run the script for that group as
well**: this run removes the rules for its old name and writes none for the new one, so its
steps would no longer be checked. The script says so for each group it finds gone. It never removes or changes
another rule: not your own, not one you edited by hand, not one written without the state
file (an earlier copy of this script, or a lost file). It prints the rules that it left
alone for the group, and for groups the scenario does not have. Read that list, and remove
by hand any rule for a step or a group that no longer exists:
a \`minimum_count\` on such a step or group fails every build. It also leaves a metric SLA with the
ID \`no-app-crashes\` as it is, and says so when that one would not fail a build on a crash.
The script was tried against a stand-in for the controller only.

\`\`\`sh
#!/bin/sh
# Writes the device gates into a scenario. Usage:
#   sh apexload-device-gates.sh GROUP LAUNCH_STEP P90_MS MIN_RUNS STEP...
# Needs curl and jq, and APEXLOAD_API, APEXLOAD_API_KEY and APEXLOAD_SCENARIO_ID.
# A later run removes only rules that are still as an earlier run wrote them, for
# GROUP and for groups the scenario no longer has,
# as recorded in the state file (APEXLOAD_GATES_STATE). Keep that file.
set -eu
umask 077

[ "$#" -ge 5 ] || {
  echo 'usage: apexload-device-gates.sh GROUP LAUNCH_STEP P90_MS MIN_RUNS STEP...' >&2
  exit 2
}
group=$1 launch=$2 p90=$3 min=$4
shift 4
: "\${APEXLOAD_API:?set APEXLOAD_API}" "\${APEXLOAD_API_KEY:?set APEXLOAD_API_KEY}"
: "\${APEXLOAD_SCENARIO_ID:?set APEXLOAD_SCENARIO_ID}"
state=\${APEXLOAD_GATES_STATE:-apexload-device-gates.$APEXLOAD_SCENARIO_ID.json}

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
# printf is part of the shell, so the key is on no command line.
printf 'X-APEXLoad-API-Key: %s\\n' "$APEXLOAD_API_KEY" >"$work/key"
url=\${APEXLOAD_API%/}/api/v1/scenarios/$APEXLOAD_SCENARIO_ID
if [ -f "$state" ]; then cp "$state" "$work/old"; else echo '[]' >"$work/old"; fi
# A file left from a PUT that may or may not have been saved: its rules count too.
pending=
if [ -f "$state.next" ]; then
  pending=yes
  jq -s 'add | unique' "$work/old" "$state.next" >"$work/merged"
  mv "$work/merged" "$work/old"
fi

curl --fail --silent --show-error --connect-timeout 30 --max-time 120 \\
  --header "@$work/key" --dump-header "$work/headers" --output "$work/answer" "$url"
etag=$(awk 'tolower($1) == "etag:" { print $2 }' "$work/headers" | tr -d '\\r')
[ -n "$etag" ] || { echo "the answer has no ETag" >&2; exit 1; }

jq --arg group "$group" --arg launch "$launch" --argjson p90 "$p90" --argjson min "$min" \\
  --slurpfile old "$work/old" '
  def rule($transaction; $metric; $comparator; $threshold):
    {transaction: $transaction, group: $group, metric: $metric,
     comparator: $comparator, threshold: $threshold, severity: "fail"};
  # A rule with its empty and default fields left out, to compare two rules.
  def same:
    with_entries(select(.value != "" and .value != null))
    | if .population == "transaction" then del(.population) else . end;
  def text: "\\(.transaction): \\(.metric) \\(.comparator) \\(.threshold)";
  ([rule($launch; "p90_duration_ms"; "lte"; $p90),
    (([$launch] + $ARGS.positional)[]
      | rule(.; "error_count"; "lte"; 0), rule(.; "minimum_count"; "gte"; $min)),
    (rule("session renewal"; "error_count"; "lte"; 0) + {population: "action"})]) as $rules
  | .authoring_projection.scenario // error("the answer has no authoring_projection")
  | [.groups[]?.name] as $groups
  # The rule names a group that the scenario does not have, such as one renamed since.
  | def gone: (.group // "") as $g | $g != "" and $g != $group and ($groups | index([$g]) | not);
  def where: if gone then " (the scenario has no group \\(.group))" else "" end;
  # What an earlier run wrote for this group, or for a group that is gone.
  [$old[0][] | select(.group == $group or gone) | same] as $mine
  | (.goal_config.transaction_rules // []) as $now
  | [$now[] | select(same as $r | any($mine[]; . == $r) | not)] as $others
  | [$others[] | same] as $there
  | [$rules[] | select(same as $r | any($there[]; . == $r) | not)] as $added
  | .goal_config.transaction_rules = $others + $added
  | (.goal_config.metric_slas.additional // []) as $slas
  | [$slas[] | select(.id == "no-app-crashes")] as $crash
  | if $crash == [] then
      .goal_config.metric_slas.additional = $slas + [
        {id: "no-app-crashes", family: "device", metric: "app_crashes", unit: "count",
         statistic: "max", comparator: "eq", threshold: 0, severity: "fail", enabled: true}]
    else . end
  | {scenario: .,
     state: ([$old[0][] | select(.group != $group and (gone | not))] + $added),
     notes: (
       [$now[] | select(same as $r | any($mine[]; . == $r))
         | select(same as $r | any($added[] | same; . == $r) | not)
         | "removed: \\(text)\\(where)"]
       + [[$old[0][] | select(gone) | .group]
         | unique[]
         | "The scenario has no group \\(.), so its gates are gone. If you renamed that group, its new name needs its own run of this script (this run was for \\($group))."]
       + [$others[] | select(.group == $group or gone) | "left as it is: \\(text)\\(where)"]
       + [$crash[]
         | select(.metric != "app_crashes" or .severity != "fail" or .enabled == false
                  or .threshold != 0)
         | "the scenario has its own no-app-crashes SLA: check that it fails on a crash"])}
' "$work/answer" --args "$@" >"$work/result"

jq .scenario "$work/result" >"$work/scenario"
# Rules for a group that is not there would fail every build.
if ! jq -e --arg group "$group" '$group != "" and any(.groups[]?; .name == $group)' \\
  "$work/scenario" >/dev/null; then
  printf 'The scenario has no group %s, so nothing was changed. Its groups:\\n' "$group" >&2
  jq -r '[.groups[]? | .name // "" | if . == "" then "(no name)" else . end]
    | .[],
      (if any(. == "(no name)")
       then "A group without a name needs one in the scenario before it can have gates."
       else empty end)' "$work/scenario" >&2
  exit 1
fi
# Written before the change, so that a folder that cannot be written stops here.
# It holds the earlier rules too: which ones the scenario has is not known until PUT answers.
jq .state "$work/result" >"$work/state"
jq -s 'add | unique' "$work/old" "$work/state" >"$state.next"

code=$(curl --silent --show-error --connect-timeout 30 --max-time 120 \\
  --request PUT --header "@$work/key" \\
  --header 'Content-Type: application/json' --header "If-Match: $etag" \\
  --data "@$work/scenario" --output "$work/answer" --write-out '%{http_code}' "$url") || {
  echo "No answer to PUT. Keep $state.next and run the script again." >&2
  exit 1
}
case $code in
2??)
  cp "$work/state" "$state.next"
  mv "$state.next" "$state"
  jq -r '.notes[]' "$work/result"
  echo "Device gates saved for group $group. Keep $state"
  ;;
4??)
  # Refused, so nothing was saved.
  if [ -n "$pending" ]; then cp "$work/old" "$state.next"; else rm -f "$state.next"; fi
  echo "PUT answered HTTP $code" >&2
  cat "$work/answer" >&2
  exit 1
  ;;
*)
  # Such as a proxy's 502: the controller may have saved the rules all the same.
  echo "PUT answered HTTP $code. Keep $state.next and run the script again." >&2
  cat "$work/answer" >&2
  exit 1
  ;;
esac
\`\`\`

To do it by hand, send the service account's key as the header
\`X-APEXLoad-API-Key\`; its role and scopes are enough.

1. Read the scenario with \`GET /api/v1/scenarios/{id}\` and keep the answer's \`ETag\` header.
2. Take the object \`authoring_projection.scenario\` from the answer. Not the whole answer:
   \`PUT\` refuses that.
3. Add both parts below to its \`goal_config\`, beside what is already there.
4. Send the object as JSON (\`Content-Type: application/json\`) with
   \`PUT /api/v1/scenarios/{id}\` and the kept tag as \`If-Match\`.

The two parts, with two of the script's steps as an example:

\`\`\`json
{
  "metric_slas": {
    "additional": [
      {
        "id": "no-app-crashes",
        "family": "device",
        "metric": "app_crashes",
        "unit": "count",
        "statistic": "max",
        "comparator": "eq",
        "threshold": 0,
        "severity": "fail",
        "enabled": true
      }
    ]
  },
  "transaction_rules": [
    { "transaction": "Launch app", "group": "iPad", "metric": "p90_duration_ms", "comparator": "lte", "threshold": 1500, "severity": "fail" },
    { "transaction": "Launch app", "group": "iPad", "metric": "error_count", "comparator": "lte", "threshold": 0, "severity": "fail" },
    { "transaction": "Launch app", "group": "iPad", "metric": "minimum_count", "comparator": "gte", "threshold": 20, "severity": "fail" },
    { "transaction": "Open the order", "group": "iPad", "metric": "error_count", "comparator": "lte", "threshold": 0, "severity": "fail" },
    { "transaction": "Open the order", "group": "iPad", "metric": "minimum_count", "comparator": "gte", "threshold": 20, "severity": "fail" },
    { "transaction": "session renewal", "group": "iPad", "population": "action", "metric": "error_count", "comparator": "lte", "threshold": 0, "severity": "fail" }
  ]
}
\`\`\`

\`transaction\` is the name of a step's transaction in your device script and \`group\` the
name of the iPad's group in the scenario, both written exactly the same. Without \`group\`, a
rule also counts the transactions of that name in the HTTP load.

The built-in target of 2 seconds for screen changes applies as well, and these rules do not
replace it. A default response-time target of the script or of the iPad's group
(\`config.transaction_sla.default_threshold_ms\` in a script) does, and so does the scenario
editor's **Default transaction SLA in seconds**. A target for one transaction replaces it
for that transaction only. Do not write such a target into the scenario-wide runtime
settings: the recipe's run replaces those (step 3 of [Prepare](#prepare-apex-load-once)).

Do not gate an iPad on memory, CPU or janky
frames: APEX Load does not measure them there. The
[user guide](APPLICATION_USER_GUIDE.md) describes the metrics under "Device SLAs,
baselines and gates".

### A held iPad

The recipe also fits an iPad on your own Mac, set up as in
[Held iPads](APPLICATION_USER_GUIDE.md#held-ipads). Leave out \`APP_FILE\` and \`APP_REF\`, set
\`APP_INSTALLED=yes\` (the Jenkins file does), and install the build before the load test, for example with
\`xcrun devicectl device install app --device <udid> build/Shop.ipa\` on that Mac (not tried
on a real iPad). The app must be signed for that iPad: a development or ad hoc profile that
lists it. Install over the old build instead of removing it first, or its sign-in is lost,
and do not name the app file in the script (\`appium:app\`). The install
command and its output can show the udid in the build log, which the CI system masks only
when the udid comes from its secret store, as in the Jenkins file. The generator that runs the
iPad's group must reach the Appium server. With Appium on \`127.0.0.1\`, as in that section,
that is a generator or controller on the same Mac. The CI agent needs to reach only the
APEX Load controller, and that Mac for the installation. Let one run at a time use an
iPad: \`disableConcurrentBuilds()\` does that for one Jenkins job; in Azure DevOps use a pool
with one agent, in Bitrise limit the concurrent builds. Other pipelines and people can
still start a run on the same iPad.

## Deployment pipelines

These active workflows deploy released controller artifacts (not arbitrary
consumer checkouts and not rebuilt application artifacts).

| System | File | Target | Notes |
| --- | --- | --- | --- |
| GitHub Actions | \`.github/workflows/release.yml\` | Release assets and registries | Signed tags; build once; SBOM, scan, sign, draft-then-publish. |
| GitHub Actions | \`.github/workflows/deploy-aks.yml\` | AKS | Signed manifest and image-digest Helm deployment with rollback. |
| GitHub Actions | \`.github/workflows/deploy-appservice.yml\` | Azure App Service | Verified release zip, staging validation, slot swap, and swap-back. |
| GitHub Actions | \`.github/workflows/publish-onprem.yml\` | On-prem registry | Mirror, scan, sign, then expose immutable release tags. |
| GitHub Actions | \`.github/workflows/infra-azure.yml\` | Azure infrastructure | Default-branch \`repository_dispatch\`; encrypted saved-plan handoff with independent apply approval. |

### App Service deployment notes

The controller binary is pure Go (\`CGO_ENABLED=0\`), so the CI pipeline cross-compiles a static \`linux/amd64\` binary and bundles it with a zero-dependency Node.js launcher (\`deployments/azure/appservice/launcher.js\`). The launcher:

- Maps App Service's \`$PORT\` → \`APEXLOAD_ADDR\` so the Go process binds the port directly (no Node reverse proxy).
- Materializes Key Vault PEM references (\`APEXLOAD_GRPC_TLS_*_PEM\` app settings) into temp files before spawning the binary, since the gRPC transport accepts file paths only.
- Forwards \`SIGTERM\`/\`SIGINT\` to the controller for graceful shutdown.

Required app settings beyond the standard controller env vars:

| App setting | Value |
| --- | --- |
| \`APEXLOAD_STORE\` | \`postgres\` (SQLite file locking is unsafe on the CIFS-backed \`/home\` share) |
| \`APEXLOAD_DATABASE_URL\` | Key Vault reference → Terraform output \`apexload_database_url\` |
| \`APEXLOAD_PUBLIC_URL\` | Canonical \`https://<app>.azurewebsites.net\` or custom-domain URL; required for stable CI OIDC discovery and Check links. Mark it as a deployment-slot setting, with distinct staging and production values matching the protected workflow URLs. |
| \`APEXLOAD_GENERATORS\` | Static comma-separated \`ip:9090\` list of internal-LB generator endpoints |
| \`APEXLOAD_GRPC_AUTH_TOKEN\` | Key Vault reference (same value as the AKS secret) |
| \`SCM_DO_BUILD_DURING_DEPLOYMENT\` | \`false\` (prebuilt zip; Oryx must not re-run npm/go) |

WebSockets must be enabled on the App Service plan (dashboard uses \`WS /api/v1/ws\` and per-test streams). Always On must be enabled so the 30-second schedule poller keeps running. Pin to one instance unless the Redis HA path (\`APEXLOAD_REDIS_URL\`) is wired up. Full launcher behavior, ELF verification, PEM materialization, and \`/home\` CIFS constraints are documented in \`deployments/azure/appservice/README.md\`.

The GitHub action never builds from the consumer checkout; see \`.github/actions/apexload-run/README.md\` for \`apexctl-path\`, \`release-base-url\`, and \`release-public-key\` binary-trust verification.

## Publishing the JUnit report

Always publish the report under \`if: always()\` so an SLA breach is
visible in the test UI rather than buried in the build log:

- **GitHub Actions:** \`dorny/test-reporter\` (reporter \`java-junit\`) or upload as
  an artifact.
- **Jenkins, Azure DevOps, Bitrise:** see the
  [recipes for mobile app builds](#mobile-app-builds-on-other-ci-systems).

## Feature acceptance evidence

Support claims rest on append-only acceptance records: which commit and binary ran which suite for a requirement and feature, optionally per profile, provider and platform, with SHA-256 hashes of the sanitized evidence. \`apexctl qa record-acceptance\` hashes the binary and every \`--artifact\` locally and posts only the hashes; a \`passed\` record needs at least one artifact. Recording needs a system-administrator credential (a \`ci_runner\` key receives 403); reading records and status needs only a global viewer. Records are ordered by a database-assigned sequence, never by a controller clock. Only the \`/api/v1/system/acceptance-records\` and \`/api/v1/system/acceptance-status\` routes and \`apexctl qa acceptance\` read these records today; the capability ledger and the dashboard do not consult them yet.

\`\`\`bash
apexctl qa record-acceptance --api "$APEX_URL" --requirement BE-4 --feature browser-har --platform linux-amd64 --commit "$GITHUB_SHA" --binary ./apexload --suite browser-acceptance --result passed --artifact evidence/browser-matrix.json
\`\`\`

A subject is supported when its latest record is \`passed\`. A newer \`failed\`, \`pending\` or \`revoked\` record withdraws it, and one recorded without a profile, provider or platform withdraws every narrower subject of that requirement and feature whose pass is older. A later broad pass does not restore a withdrawn subject: only a new pass for that subject re-qualifies it. After a broad revoke, record a new pass for each narrower subject, then a broad pass so the broad subject itself is supported again, or gate on each subject with \`--platform\`. \`apexctl qa acceptance\` reads the status; with \`--commit\` or \`--binary\` a subject is supported only by a pass recorded for exactly that build, and \`--require-supported\` exits 1 unless at least one subject matches and every match is supported, so it can gate a release:

\`\`\`bash
apexctl qa acceptance --api "$APEX_URL" --requirement BE-4 --feature browser-har --commit "$GITHUB_SHA" --require-supported
\`\`\`

Each command refuses flags that do not apply to it. Deleting evidence files does not withdraw a claim; record a \`revoked\` result instead. The status endpoint returns at most 5,000 subjects and says when it truncated.

## GitHub Enterprise Integration

APEX Load treats GitHub Enterprise Server (GHES) as a first-class source-control
and CI surface for JSON DSL scripts. The preferred automation path is a
GitHub App installation token, per-user OAuth remains available for human browse
and push actions, and a PAT can be configured only as a headless fallback.

### Authentication Model

- **GitHub App automation:** configure \`app_id\`, optional app slug, and a private
  key env var or file. Project policies bind to an installation id. The
  controller mints cached one-hour installation tokens and scopes them to the
  target repository when the API supports it.
- **Per-user OAuth:** users connect from Settings for interactive repo browsing,
  single-file import, and human-attributed pushes. Stored access and refresh
  tokens are encrypted with \`APEXLOAD_GITHUB_TOKEN_KEY\`; expiring OAuth tokens
  are refreshed and rotated when possible.
- **PAT fallback:** configure only an env var name. The token value is read from
  the controller environment and is never persisted. Use this for headless labs
  where a GitHub App cannot be installed yet.

### Global Settings

**Settings → GitHub** (\`#/settings?setting=github\`):

| Field | Example | Notes |
| --- | --- | --- |
| Enable GitHub integration | on | Master switch. |
| OAuth Client ID | \`Iv1...\` | Required only for per-user OAuth. |
| Client Secret Env Var | \`APEXLOAD_GITHUB_CLIENT_SECRET\` | Env var name only. |
| GitHub App ID | \`123456\` | Required for App automation and Checks. |
| App Private Key Env/File | \`APEXLOAD_GITHUB_APP_PRIVATE_KEY\` | Env value may contain escaped \`\\n\`. |
| Webhook Secret Env Var | \`APEXLOAD_GITHUB_WEBHOOK_SECRET\` | Used for \`X-Hub-Signature-256\` validation. |
| PAT Fallback Env Var | \`APEXLOAD_GITHUB_PAT\` | Optional fallback only. |
| Automation Mode | \`app_oauth_pat\` | Resolution order: App -> OAuth -> PAT. |
| Publish GitHub Checks | on | Requires GitHub App permissions. |
| API/Web Base URL | \`https://ghe/api/v3\`, \`https://ghe\` | github.com defaults also work. |
| CA / TLS | \`/etc/apexload/ghe-ca.pem\` | Internal PKI support; skip verify is lab-only. |

Secrets are not stored in settings; only env var names or file references are.
The configured GHES host is added to the outbound allow-list without disabling
the broader SSRF guard.

### Project Policy

**Settings → Project GitHub policy** (\`#/settings?setting=github-policy\`) defines the server
authority for each project:

- Allowed repositories and branches, including glob patterns such as
  \`perf/*\` or \`release/*\`.
- Path template and default sync folder.
- PR-required vs direct-commit policy.
- Import, push, bulk sync, webhook auto-sync, and Checks enablement.
- GitHub App installation id for project automation.

All GitHub import, push, bulk sync, webhook, and check-run routes enforce this
policy even if the underlying GitHub credential can access more repositories.

### Script Sync

- Single-script push stores both \`remote_blob_sha\` and \`remote_commit_sha\`.
  \`last_commit_sha\` remains for compatibility and represents the remote blob
  SHA used for Contents API optimistic concurrency.
- Single-script import returns source metadata through the standard import-review
  flow.
- Bulk import scans a configured repo path for \`.json\` DSL files, imports valid
  scripts, records job progress, and links imported scripts to their GitHub file.
- Bulk push writes selected or project scripts through the same policy checks.

Dashboard surfaces include installation health, project policy editing, row-level
drift badges, a bulk import action, per-script push/import modals, webhook logs,
and check-run status links.

### Webhooks

Configure the GHES webhook target:

\`POST https://<apexload-host>/api/v1/integrations/github/webhook\`

The controller validates \`X-Hub-Signature-256\`, deduplicates
\`X-GitHub-Delivery\`, records each delivery, and processes push events to update
linked script commit state. Auto-sync can be enabled by project policy; webhook
processing is designed to create reviewable state rather than silently overwrite
local scripts.

### CI Checks

GitHub Checks are controller-authoritative: a Check is created when the bounded
CI run is accepted and completed from controller state even if the Actions job
disconnects. The caller grants read access and OIDC only; the controller's
GitHub App owns \`Checks: write\`.

\`\`\`yaml
permissions:
  contents: read
  id-token: write

jobs:
  performance:
    # Never execute contributor-controlled load scripts from a fork.
    if: github.event_name != 'pull_request' || github.event.pull_request.head.repo.id == github.event.repository.id
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@<reviewed-commit-sha>
      - id: apexload
        uses: JasonCzech/Project_Stormrunner/.github/actions/apexload-run@v1
        with:
          controller-url: https://apexload.example.com
          project-id: project-a
          script-path: apexload/scripts/order-flow.json
          p95-latency-ms: "800"
          max-error-pct: "2"
      - name: Retain evidence on GitHub.com
        if: always()
        uses: actions/upload-artifact@<reviewed-v4-commit-sha>
        with:
          name: apexload-evidence
          path: |
            \${{ steps.apexload.outputs.json-path }}
            \${{ steps.apexload.outputs.junit-path }}
          include-hidden-files: true
\`\`\`

See \`.github/actions/apexload-run/README.md\` for all action inputs, outputs, and air-gapped GHES signature-verification rules.

The controller trust policy binds issuer, audience, repository identity,
workflow ref, ref/environment, project, target hosts, protocols, VUsers, and
duration. Pull-request source repository identity is sent separately from the
base repository and is rejected when it is not trusted. Do not use
\`pull_request_target\` to check out or execute contributor-controlled content.

Target-bearing \`{{secret.*}}\` references are resolved by the controller before
a CI run is accepted, and the resolved host must match the project allowlist.
Keep the same project-scoped binding available to the controller and every load
generator; the resolved value is used only for preflight/runtime enforcement
and is not written into the stored CI metadata or returned in API responses.

#### Run validity gate

Every completed CI run reports the run's validity verdict (see
[Run validity](ROOT_CAUSE_ANALYSIS.md#run-validity)) as \`validity\` in the run
response and in \`apexctl ci run\`'s JSON result, and as \`Run validity\` in the
Check and the job summary. It is advisory unless the project opts in with the
Actions policy's \`validity_gate\`:

| \`validity_gate\` | Fails the run when validity is |
| --- | --- |
| empty (default) | never; validity is advisory |
| \`invalid\` | \`invalid\` |
| \`suspect\` | \`invalid\` or \`suspect\` |

A failed gate makes the outcome \`run_invalid\` (exit \`1\`, Check \`failure\`) even
when the SLA was breached or required monitoring was incomplete, because an
invalid measurement cannot judge the system under test. \`validity.enforced\` is
then \`true\` and \`error\` names the verdict and its rules. An \`unknown\` verdict,
such as a run with no archived intervals, never fails the gate, and a failed or
cancelled run keeps its own outcome. If the controller cannot build the run's
report to judge it, a gated run that would otherwise pass is an
\`execution_error\` (exit \`3\`) rather than a pass.

System administrators set the gate with the project policy update
(\`PUT /api/v1/projects/{id}/github/policy\`). Changing it is a new policy
revision: each CI run keeps the gate it was accepted under, so an idempotent
retry is unaffected, but as with any Actions policy change, CI runs still
queued for capacity fail at promotion. Use an \`apexctl\` that knows
\`run_invalid\` before enabling the gate; an older one rejects the outcome as an
invalid controller response and exits \`3\`.

#### Root-cause summary

For a project that presents root cause (see
[Root-cause analysis service](ROOT_CAUSE_ANALYSIS.md#root-cause-analysis-service)),
a completed CI run's response and \`apexctl ci run\`'s JSON result carry
\`root_cause\`: the \`state\` of the run's newest analysis (\`none\`, \`queued\`,
\`running\`, \`completed\`, \`failed\` or \`cancelled\`), and once one completed its
\`outcome\`, \`top_hypothesis\`, \`confidence\`, \`analysis_id\` and a \`report_url\`
that opens it; \`auto_analyze\` says the project analyzes every archived run, so
a run without one yet reads \`analysis pending\`. It never changes the
outcome or the exit code.

The Check and the job summary add a \`Root cause\` row (the leading hypothesis
with its confidence, \`no cause supported\`, \`insufficient evidence\`,
\`analysis pending\`, \`not analyzed\`, or the analysis state), and the action's \`root-cause\` output holds the same line,
beside a \`validity\` output with the verdict. An automatic analysis is queued
when the run's archive is finalized and usually completes after the Check
has; a completed Check is not edited afterwards, so it shows the state it
saw. \`apexctl ci run --wait-analysis 5m\` (the action's \`wait-analysis\` input;
at most \`10m\`, default no wait) polls after the run ends until the analysis
completes or the wait passes, so the job summary and outputs carry the
verdict; the wait never fails the job.

#### Telemetry acceptance gate

A run that pinned a project \`telemetry_acceptance_policy\` (see [Telemetry acceptance verdicts](guides/TELEMETRY_POLICY_RECEIPTS.md#telemetry-acceptance-verdicts)) has a \`telemetry_verdict\` beside the application outcome. It appears in the run response, in \`apexctl ci run\`'s JSON result and in the \`telemetry-verdict\` output. The Check lists it in its own section, the job summary shows it in its own rows, and the JUnit report has a separate \`telemetry_acceptance\` test case. The field holds the verdict (\`pass\`, \`fail\` or \`inconclusive\`), the policy revision, \`mode\`, every criterion with its evidence, and \`enforced\`.

Only a \`fail_ci\` policy can change the outcome, and only for a run that would otherwise pass:

| Verdict under \`fail_ci\` | Outcome | Exit |
| --- | --- | --- |
| \`pass\` | \`passed\` | \`0\` |
| \`fail\` | \`telemetry_failed\` | \`1\` |
| \`inconclusive\`, \`--telemetry-inconclusive=pass\` | \`passed\` | \`0\` |
| \`inconclusive\`, \`--telemetry-inconclusive=fail\` | \`telemetry_failed\` | \`1\` |
| \`inconclusive\`, no mapping | \`telemetry_inconclusive\` | \`2\` |

There is no default mapping. The controller refuses to create a CI run (\`400\`) without \`telemetry_inconclusive\` (\`apexctl --telemetry-inconclusive\`, action input \`telemetry-inconclusive\`) when the policy that will judge it is \`fail_ci\`. That is the run's chosen policy (\`telemetry_acceptance_policy_id\`, \`apexctl --telemetry-policy\`, action input \`telemetry-policy\`) when it names one, otherwise the project's default.

A CI run may choose only where the project's GitHub Actions policy sets \`allow_telemetry_policy_selection\`; otherwise the choice is refused (\`403\`). Naming \`project_default\` is the same as naming none. A chosen policy the project lacks is refused (\`400\`). The choice is part of the request a retry under the same \`Idempotency-Key\` must repeat, and of \`apexctl\`'s derived key. An exact retry of an accepted run returns that run even if its choice was since disallowed or deleted. The run's response echoes the choice. When the create response does not, because an older controller would judge the run by the project's default, \`apexctl\` stops the run and exits with a configuration error. If the policy becomes \`fail_ci\` between acceptance and Start, an inconclusive verdict is \`telemetry_inconclusive\`, never a pass.

A CI run can also set its live telemetry budgets from one of the project's telemetry budget policies (\`telemetry_budget_policy_id\`, \`apexctl --telemetry-budget-policy\`, action input \`telemetry-budget-policy\`) instead of the system threshold settings. Because the budgets decide which telemetry time is breached, the choice needs the same \`allow_telemetry_policy_selection\` permission (otherwise \`403\`) and follows the same rules: \`400\` for a policy the project lacks, \`409\` for an unusable one, part of the retry identity, echoed, and a configuration error from \`apexctl\` when it is not echoed. The GitHub Check and the \`apexctl\` job summary say when a run chose its budgets. See [Choosing a budget policy](guides/TELEMETRY_POLICY_RECEIPTS.md#choosing-a-budget-policy).

An advisory verdict never changes the outcome or the exit code. Neither does a verdict on a run that already failed for another reason, or a provisional verdict over live evidence. In JUnit, an advisory verdict that did not pass is a skipped case with its reasons, so a test-report gate does not fail on it. Use an \`apexctl\` that knows the telemetry outcomes before setting a policy to \`fail_ci\`; an older one rejects them as an invalid controller response and exits \`3\`.

Controller-backed CI currently rejects the \`browser\` protocol. Browser routing
hooks cannot enforce the target-host boundary across every Chromium redirect
and worker transport, so browser load remains disabled until egress is enforced
below the browser process. Use HTTP/protocol scripts for authoritative gates;
runner-local browser execution is suitable only for explicitly trusted smoke
tests on a network-isolated runner.

### CLI And MCP

\`apexctl github\` provides headless access to controller-backed GHES workflows:

\`\`\`bash
apexctl github diagnostics --api http://localhost:8080
apexctl github installations --api http://localhost:8080 --refresh
apexctl github policy --api http://localhost:8080 --project project-a
apexctl github sync --api http://localhost:8080 --project project-a --kind import
apexctl github status --api http://localhost:8080 --script script-a
apexctl github check-run --api http://localhost:8080 --test test-a --commit-sha "$GITHUB_SHA"
\`\`\`

The MCP endpoint catalog exposes the same diagnostics, policy, sync-job,
import, push, status, webhook-delivery, check-link, and check-run publish routes
with the existing confirmation guard for mutating tools.

### Operations

Readiness reports GHES reachability, auth mode configuration, token encryption,
webhook secret presence, check publishing prerequisites, and cached installation
state. Prometheus includes GitHub integration gauges and sync-job counters.
Audit events are recorded for project policy changes, imports, pushes, sync
jobs, webhook processing, and check-run publishing.
`;export{e as default};