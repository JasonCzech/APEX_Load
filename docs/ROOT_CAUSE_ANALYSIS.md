# Root-cause analysis contracts and qualification

Run validity, evidence budgets, onset detection, browser anomalies, graph construction, hypotheses, service boundaries and multi-run baseline comparison. These contracts preserve the distinction between observations, advisory inference and qualified causal evidence. Start with [analysis enablement](NATIVE_ANALYTICS.md#enable-the-workflows); imported data and panels are described in [native analytics](NATIVE_ANALYTICS.md).

## Contents

- [Qualified diagnostics and dependency evidence](#qualified-diagnostics-and-dependency-evidence)
- [Run validity](#run-validity)
- [Root-cause analysis budgets](#root-cause-analysis-budgets)
- [Root-cause onset detection](#root-cause-onset-detection)
- [Browser baseline anomalies](#browser-baseline-anomalies)
- [Root-cause graph](#root-cause-graph)
- [Root-cause hypotheses and capacity](#root-cause-hypotheses-and-capacity)
- [Root-cause evaluation](#root-cause-evaluation)
- [Root-cause analysis service](#root-cause-analysis-service)
- [Provisional readings of a run in progress](#provisional-readings-of-a-run-in-progress)
- [Baseline comparison](#baseline-comparison)

## Qualified diagnostics and dependency evidence

Enable `APEXLOAD_DIAGNOSTICS_PROJECTS` with a comma-separated project allowlist.
Live TPS, average response time, and error percentage are compared with 30
consecutive buckets having the same VUser count, load levels, and interval.
Staleness, missing buckets, telemetry drops, and pauses break qualification.
Zero-variance baselines remain unscored. Three-standard-deviation findings and
repeated error patterns are advisory; explicit SLA stop rules are unchanged.
Findings flow through existing incident history/webhook delivery. Reports derive
the same statistical evidence from retained interval summaries.

Set a source's `service` to the exact dependency label displayed by the run.
Dependency drilldown returns one actual interval with monitor coverage and
selectable metric links. It never averages percentile values or treats an
association as proof of cause. Missing and bounded-scan coverage are visible.

## Run validity

Every archived run report carries `validity` (rules `validity.v5`): whether the
load generators and telemetry could carry the load the run reports. It is one
of `valid`, `suspect`, `invalid` or `unknown`, with the rules behind it, the
intervals that were not valid and any limitations.

| Verdict | Rule (starting values chosen by judgement, not yet calibrated) |
| --- | --- |
| `suspect` | A generator held CPU at or above 85%, lost 10% or more of its CPU to other machines on its host (steal), was throttled in 10% or more of its CFS periods, used 90% of its container's memory limit or 80% of its ephemeral ports, or was paused for garbage collection for 10% of the time, for three consecutive intervals; or live table capacity rejected operations, or left operations with unknown outcomes; or a mobile device's session did not open, a device was lost, or over 10% of the devices' samples are missing |
| `invalid` | A generator container was OOM-killed, more than 0.1% of an interval's results were dropped, planned arrivals of an open model were dropped as no VUser was free (shed), test data ran out, at least half of the device sessions did not open, or every device was lost |
| `unknown` | Generator statistics are missing for more than 10% of judged intervals, a generator's archive was not collected, no intervals were archived, or the run's live table evidence has gaps |

- **Dropped results** are counted per protocol result, so their share is
  taken against the interval's archived result rows (or its completed
  transactions, when larger). The counters are cumulative; only a rise above
  their previous high counts, because a distributed run's fleet total dips
  when one generator's batch is late.
- **Missing statistics** count inside the span each generator reported over,
  so a generator added or removed mid-run is not missing outside it. An
  expected generator that never reported is missing throughout.

- **Judged intervals.** The verdict is the worst among intervals that overlap
  a measured steady level (the same plateaus baseline comparison uses, after
  their 30-second settling): steady VUsers for a closed model, a steady target
  arrival rate for an open model, and both for a mixed run. With no steady
  level, every interval is judged and `no_steady_level` is listed. Saturation
  must be sustained within judged intervals, so a ramp does not count.
- **Mobile devices** (`pkg/rca/device_validity.go`). Three rules read the VUsers
  of Appium groups. All are about what the load was run with, never the system
  under test, and none has been calibrated with physical devices. They count
  whether or not the load was steady, and their findings name the hub (`host`)
  and up to five `devices`.
  - `device_session_unopened`: a session did not open, as the run report lists
    them (those past its 256 included). Sessions are counted, not VUser IDs, which
    the engine uses again; one that did not open is never a lost device. The
    window is when it failed, not when it was asked for, which a device cloud's
    queue may put minutes earlier. From half of the sessions on, the whole run is
    invalid.
  - `device_lost`: a step ended its session or got no usable answer from the
    device server (as the device SLAs read it). The window is from that step
    until the device, or another in its place, answered, or else until the
    VUser's last row. It is invalid where every device that had opened was gone
    at once, so a one-device run is invalid as soon as it loses it. A device
    whose VUser just finished is not lost, nor is one the run's stop cut short.
    A VUser drives one device at a time, as Appium scripts cannot have parallel
    branches. The device answered at a device step that succeeded, or that failed
    with `device_step.answered`. Any other failed step (cut short, one that sent
    nothing, or one only the hub is known to have answered) proves nothing, so the
    loss goes on. Generators from before that key was added write it on no step, so
    with them only a step that succeeded ends a loss. Of one VUser the first 63
    losses and the last are told; `device_losses_truncated` says there were more.
  - `device_samples_missing`: skipped sampling ticks and dropped samples, as a
    share of all that were due over the whole run (long steps skip some, so no
    shorter stretch is judged). Never invalid. It lowers only what rests on those
    samples: the metric series of a device over that share support `medium` at
    most, and that one did not move is no evidence against a cause. A device that
    gave none of those metrics is not counted, so an iOS one never makes a run
    suspect this way. The limitation of the same name lists the devices and the
    share each is missing.
- **Generators.** CPU is the higher of process CPU against allocated cores and
  container CPU against its limit. Distributed archives name each resource
  sample's generator (its target) when generator archives merge, so the rules
  hold per generator and an expected generator that never reported counts as
  missing. Archives merged before this are judged as one pool by the worst
  sample, with `generator_identity_unrecorded`.
- **Throughput.** An open model that misses its arrival target while its
  generators are healthy is an `open_model_shortfall` anomaly, not invalidity.
  A closed model whose throughput falls by more than 10% while latency rises by
  more than 10% at one steady level is a `closed_model_slowdown` anomaly: a
  system-under-test outcome, and the run stays valid.
- **Limitations** name evidence a rule could not use, such as throttle periods,
  dropped results or shed arrivals that the run did not record. Data-pool
  exhaustion is not recorded yet, so every verdict lists
  `data_exhaustion_unrecorded`.
- **Reason codes.** `reasons` holds rule codes such as `generator_cpu`. The
  dashboard, the reports, notification summaries and the CI gate's error say
  them in words ("A load generator held high CPU"); JSON fields and
  notification `reason:` conditions keep the codes for machines (Slack and Teams
  messages leave those out).
- **Run summary.** The verdict replaces the peak generator-CPU rule:
  `suspect` is a warning resource finding, `invalid` a critical one, and every
  verdict appears as the `Run validity` signal.
- **CI.** A CI run reports the verdict as `validity`. It stays advisory unless
  the project's Actions policy sets `validity_gate` to `invalid` or `suspect`;
  a run the gate fails is `run_invalid` (see
  [Run validity gate](CICD_INTEGRATION.md#run-validity-gate)).

Archived intervals are about one second long, so three consecutive intervals
is a short window; once the [evaluation corpus](#root-cause-evaluation) has been
collected, it recalibrates the rules under a new version.

## Root-cause analysis budgets

The v2 root-cause engine (`pkg/rca`) runs every analysis inside a budget
(`rca.DefaultBudget`):

| Limit | Default |
| --- | --- |
| Series | 2,000 |
| Points per series (`MaxSeriesPoints`) | 10,000 |
| Exemplars | 20,000 |
| Graph nodes / edges | 5,000 / 20,000 |
| Wall time | 120 s |
| Heap growth | 512 MiB |

Exceeding a limit never fails the analysis and never cuts evidence silently:
the engine keeps what the limit allows and adds a `budget_truncated`
limitation naming the limit, for example `series: 2000 of 2500`. Wall time and
heap are checked before each stage; a stage that would start over budget is
skipped and reported the same way, while a stage that finishes over time keeps
its result and is not reported as truncated. A stage is not interrupted part
way: validity is linear (about 0.2 µs per resource sample), so it reaches the
wall limit only on inputs of hundreds of millions of rows. The heap limit
applies to the live heap's growth since the analysis started, measured
process-wide, so two concurrent analyses see each other's growth. Analysis
jobs run in the controller process, at most two at a time (see the
root-cause analysis service below); they do not take the native analytical
pipeline's single slot, whose limits govern DuckDB imports and queries.

An assessment judges acceptance (the run's SLA verdict) and validity, lists
the anomalies onset detection finds, builds the run's graph, ranks the
hypotheses that explain the anomalies, reports capacity and judges what
approving each undecided mapping would do (all below). Each
stage starts only within the wall-time and heap budget; a skipped stage is
listed as `stage_skipped`.

Baselines (Apple M4 Pro, Go 1.26.12, darwin/arm64, 2026-12-26, four runs at a load
average of about 10, with other work on the machine, detector `detect.v9`; a later
detector has not been measured unless this line names it).
`BenchmarkRCAAnalyze` measures acceptance and validity, where a row is one
generator resource sample from ten generators at one steady level;
`BenchmarkRCADetect` measures onset detection over six hours of 10-second
buckets at one level, a quarter of the series stepping halfway:

| Benchmark | Time per analysis | Allocated | Allocations |
| --- | --- | --- | --- |
| Analyze, 10,000 rows | 1.1 ms | 1.0 MB | 135 |
| Analyze, 1,000,000 rows | 116–120 ms | 99 MB | 2,540 |
| Detect, 48 series × 2,160 buckets | 53–56 ms | 8.3 MB | 2,170 |
| Detect, 384 series × 2,160 buckets | 428–442 ms | 67 MB | 17,800 |

Allocation does not vary with load.

Rerun with `go test ./pkg/rca -run '^$' -bench BenchmarkRCA -benchtime 5x`.

## Root-cause onset detection

Onset detection (`pkg/rca/detect.go`, parameters `detect.v9` in
`detect_params.go`, recorded in each assessment's `detection` block) finds
where a series changed and whether it recovered. It reads only frozen
evidence.

- **Series.** Per transaction: the interval p95, error rate and throughput
  from `interval_distributions.jsonl`. Archives without that sidecar are
  rebuilt from their rows within bounds (`interval_distributions_reconstructed`).
  A run whose scripts authored no business transactions is judged on its
  actions too (`actions_judged`), beside the automatic per-iteration
  transaction the engine records under each script's name, so a slow request
  is named rather than only a slow iteration. Once a script authored a
  transaction, transactions are the symptoms and the actions' series are
  detail: detected, but never a symptom or cause and not fitted against the load.
  The 100 busiest actions keep detail series, within what the series budget
  leaves (`action_series_detail_cut`). A transaction absent from a complete interval completed
  nothing in it, so its throughput there is zero. Provider series come from the
  archived monitor points, one per measurement series identity
  (`analysis.MeasurementSeriesIdentity`, `apexload.series_identity.v1`) on the
  observation mode and grid the provider declares. Entity IDs are not part of
  the identity, except a provider's own series discriminator (Prometheus's
  label-set hash); a series collects them as graph nodes. A point recorded
  without a project belongs to the run's, and a point whose identity fields
  are incomplete keeps the earlier provider/source/metric/query/statistic/
  dimension key with no identity. Interval and snapshot providers are compared
  bucket to bucket. A counter, including one read at an instant, is judged as
  the count it added per bucket between samples (`cumulative_series_rated`),
  the bucket being the median spacing where none is declared; one with fewer
  than two samples is excluded (`cumulative_series_excluded`). Points from
  sources whose observation semantics are not known are skipped, and the sources
  are named with their packs and counts (`monitor_semantics_unknown`). A series longer
  than the point budget is judged on wider buckets over its whole span, not
  cut at its start (`series_coarsened`); where a value's results were
  counted, a wider bucket's is the mean over all of them, not over the buckets
  it joins. Every
  transaction and action series also carries the identity of its MetricPoint
  projection; its readable ID is unchanged. Equal identities name the same
  measurement but never by themselves authorize a baseline comparison, which
  still needs a qualified baseline run.
- **Collector series.** Points of the collector agent's own packs name no
  provider: ingestion refuses one on them. What they are is read when the run is
  analyzed, from the pack and interval the archive's monitor coverage froze for
  their source, so an older archive gains these series when it is analyzed
  again, provided its coverage names the pack.

  | Pack | A value is | Bucket |
  |---|---|---|
  | `linux-hosts`, `ssh-linux`, `jmx`, `jdbc` | a snapshot | the source's interval |
  | `go-runtime` | a snapshot, always context: it measures the collector agent | the source's interval |
  | `prometheus` (a scrape of one exporter) | a snapshot; a counter is rated | the source's interval |
  | `otel-metrics` | a snapshot; a cumulative monotonic sum is rated | the points' median spacing |
  | `cloudwatch`, `azure-monitor` | a statistic of the minute its timestamp starts | 60 s |

  A collector that samples clearly less often than the source's interval gives
  its samples' own spacing. The series are
  `monitor/<pack>/<source>/<metric>/<digest>`. A point's host is the collector
  that sent it, never a node; pods, hosts, nodes and queues come from its
  dimensions. A value that arrived late still counts for the time it was taken.
  Histograms, a scrape's summaries and values without a type are not judged and
  are counted per source and pack (`monitor_kind_unsupported`). A scrape can
  hold every metric an exporter has, so these series take what the providers'
  series leave of the budget, those that can be causes first.
- **Sampled target metrics.** The `oracle.db.*` and `llm.gpu.*` values a
  script's `external_metrics` puts on the resource samples become
  `monitor/oracle-database/resource_samples/<metric>/<digest>` and
  `monitor/gpu-inference/resource_samples/<metric>/<digest>` snapshots. For a
  metric decision their source is `resource_samples`.
- **Dependency series.** Each dependency the run's requests reached gives, per
  interval, `dependency/<label>/server_ms` (the p95 of time to first byte less
  DNS, connect and TLS time) and `error_rate`, which can be causes, and
  `total_ms` (p95) and `throughput`, which are detail: detected, never a
  symptom or a cause. Server time includes waiting for a pooled connection:
  the engine does not time that wait apart, so an exhausted client pool reads
  as a slow dependency. A percentile or rate needs five requests in an
  interval, otherwise it is a gap; a request without a first-byte time gives
  no server time rather than zero. Archives sample about once a second, so a
  series whose intervals hold too few is counted on wider windows, chosen for
  each load level by itself so that a ramp or a quiet level does not cost a
  busy one its resolution: the narrowest multiple of the interval, up to a
  minute, at which 90% of the windows with requests hold five and no stretch
  of slow requests leaves more than three in a row short (a pause, or a
  straggler in one, does not count). The levels at one load
  always keep enough windows for their baseline, and a single one of them, as
  a pulse test's plateaus are short, enough for a confirmed onset. The baseline run's series uses the
  same width at the same load, since percentiles of few and of many requests
  differ by themselves. A shorter baseline run never costs the run the width it
  needs itself: where one run cannot use the other's, those percentiles are not
  compared (`insufficient_baseline`). A rate or a mean of requests (error rate
  and the client-observed series below) is pooled further, to 20 in a window
  while the baseline takes at most a third of the level, and judged against
  its sampling error (see Statistic).
  `dependency_requests_sparse` counts the dependencies with too few even so,
  and those with a cause recorded but never five of it in one window. The
  series of all dependencies together hold at most about a million points, as
  do the provider events', and those of each other family counted from the rows
  or samples (errors, percentiles, messages, protocols, brokers, load
  generators) a quarter of that, so with many of them each has fewer, wider
  windows and the heap budget is left to the analysis. Requests a stopping VUser or the load generator's own limits
  cut short are not counted. Only action rows count, so a transaction wrapping a
  request does not count it twice. The requests that spent any DNS, connect or
  TLS time also give `dns_ms`, `connect_ms` and `tls_ms`, averaged per
  interval. Percentiles are read from buckets 1% wide. A row belongs to the
  interval its transaction series counts it in: the one it completed in beside
  live interval distributions, the one it started in beside rebuilt ones. The
  64 busiest dependencies are judged (`dependency_series_cut`) of up to 256
  measured (`dependency_candidates_cut`). Over the collector's 64 MiB bound
  the total-time detail goes first (`dependency_series_detail_cut`), then
  every window doubles, up to a minute (`row_windows_widened`), and only then
  the least busy dependencies (`dependency_candidates_cut`). Only the last
  limits what can be concluded. A baseline run's are built the same
  way, so they are compared at the same level too.
- **Message queues.** What the run's clients measured of their messages gives
  `dependency/<label>/messaging/<measure>`: `ack_ms` (acknowledgement time),
  `age_ms` (message age), `offset_lag`, and `redelivery_rate` per 100 messages
  received (JMS only: the other consumers are not told of a redelivery). Each is
  the mean over its window's messages; the largest single value is only named in
  the evidence locator, and there are no percentiles. Windows are widened and
  matched with the baseline's as for a rate of requests, and a change must pass
  the sampling error of its mean. The interval summaries name a queue by
  protocol family and name; the rows of the same action say which dependency
  that is, and where they name several (a topic and its consumer groups) the
  series is of all of them. The 128 busiest queues and topics are read
  (`messaging_dimensions_cut`); intervals that dropped part of what they saw,
  and measures with fewer than five messages in most windows, are
  `messaging_evidence_incomplete`.
  The message brokers' own state, from the archived management polls, gives
  `dependency/<label>/broker/<measure>`: `depth` (Service Bus active messages,
  Solace, IBM MQ), `oldest_age_ms` (IBM MQ: the age of the oldest message, only
  where queue monitoring is on), `dead_letter` (Service Bus), `transfer_dead_letter` (Service Bus:
  messages the entity forwards that could not be delivered, only where some
  were) and `lag` (Kafka, summed over the partitions of one consumer group and
  never across groups). A consumer group or
  a subscription has its name before the measure. These are gauges at each
  poll. A poll that failed, that observed something longer ago than the time
  between polls, or that missed a partition of a group is a gap, never a zero
  (`broker_snapshot_stale`). A partition whose lag was seldom known is left out
  of its group's (`messaging_evidence_incomplete`). An entity belongs to a
  dependency only when its queue or topic has exactly the dependency's name and
  a compatible type, and no other broker has one of that name (a Service Bus
  subscription by its path, `<topic>/subscriptions/<subscription>`, before its
  topic's name); otherwise its
  series is `broker/<source>/<entity>/<measure>`, connected to nothing
  (`broker_entity_unmatched`). At most 128 entities are read, the run's own
  first, and series the budget had no room for are counted
  (`management_series_truncated`). A change of fewer than about ten messages of
  depth or lag is noise.
  Brokers do not report rebalances here.
- **Other protocols.** What the results of other protocols recorded of a
  dependency gives `dependency/<label>/<protocol>/<measure>`. Times can be
  causes: `database/query_ms`; `grpc/call_ms` (unary and client-streaming calls)
  and `grpc/first_message_ms` (the other streams, whose length is the script's
  doing); `websocket/handshake_ms`, which is connection time,
  `websocket/ping_rtt_ms` and `websocket/write_wait_ms`; and
  `java_http/enclosing_ms`. That one is detail when the requests recorded a time
  to first byte, as it then only restates the server time with the client's own
  encoding in it. `grpc/deadline_exceeded_rate`, `websocket/reconnects` per 100
  requests and `java_http/encoding_ms` are detail, the last because it is the
  load generator's work. Each is a mean or rate over its window's rows, on
  windows widened, pooled and matched with the baseline's as above, and judged
  against its sampling error.
  A browser action names no dependency, so the hosts its page loaded from
  become dependencies `browser:<host>`, called by that action, with
  `browser/total_ms` (each action's mean over the host's resources, cached ones
  left out) and `browser/error_rate` (failed or HTTP 4xx/5xx; a cancelled
  resource is not counted). Only the host is kept, never a path, query or user.
  At most 200 resources are read of an action, and the 64 busiest hosts are
  judged, and in the graph (`browser_hosts_cut`). Browsers archive a bounded
  sample of what a page loads, so counts are lower bounds:
  `browser_dependencies_partial` says when resources were over the bound, not
  archived, still loading as the action ended, or given up because the page was
  left (with the hosts most of those were of): how long such a resource would have
  taken is not known. The pages' console errors are
  the detail series `event/browser/console_error`.
  An HTTP, WebSocket or SOAP dependency is one host whatever the letter case, and
  with or without `:443` or `:80`.
  A database dependency is named by the hosts of its DSN, sorted and joined,
  never by its user, path or anything else of it; by its driver when it has no
  host, as SQLite. Older archives name the driver alone
  (`database_target_unresolved`). A mapping decision made for `database:<driver>`
  still applies when the run reached exactly one database host and nothing was
  decided about that host, and a baseline run's only database is compared with
  the run's only one when one of them has just the driver's name.
- **Page metrics as symptoms.** LCP and INP are advisory. An analysis
  requested with `browser_symptoms: true` (**Page metrics as symptoms** beside
  Re-analyze in the Root cause panel, for that request only) reads them as latency symptoms of
  their group's browser actions, but only when no transaction or action of the
  run has values enough at one load to be judged itself
  (`browser_symptoms_unused` otherwise). They still need the qualified clocks
  every page metric needs to be judged over time.
- **Client-observed causes.** The same rows give, per dependency,
  `retry_rate` (the engine's attempts beyond the first, per 100 requests),
  `throttled_rate` (the percentage of attempts throttled, such as HTTP 429)
  and `response_bytes` (the mean size of a successful response), which can be
  causes, and `fallback_rate` (requests that did not get the HTTP version
  asked for, of those that recorded one) and `new_connection_rate` (requests
  that opened a connection, of those known to have opened or reused one),
  which are detail. Each needs five such requests (attempts for
  `throttled_rate`) in the interval, and evidence that was not recorded is a
  gap, not zero. The HTTP attempts inside one engine attempt are not added to
  its retries. Sizes are averaged within one byte contract, the one most of
  the dependency's responses used, and are not compared with a baseline run's
  of another contract; a change must stand out from 1 KiB and a tenth of the
  size. Responses served from the VUser's simulated cache transferred nothing
  and are left out. `byte_evidence_missing` counts successful HTTP, gRPC and WebSocket
  requests without a measured size. When the connection of over half a
  dependency's requests is unknown, `new_connection_rate` is withheld
  (`connection_class_unknown`): a response that does not report reuse is
  unknown, not new.
- **Step contributions.** An anomaly of an authored transaction's p95 or error
  rate carries `contributions`: which of its steps account for the change
  (`pkg/rca/contribution.go`). A step is an action whose row names the
  transaction, counted per transaction, so an action two transactions share is
  a step of each; background requests and those an asynchronous callback made
  are not steps. The
  anomaly's window is compared with the buckets detection used as its
  baseline: earlier intervals at the same load, or the baseline run's same
  level (`basis`). For latency, a step's `delta_ms` is the change of its total
  duration per completed transaction, and `share_pct` that change over the
  change of the transaction's mean; means are used because percentiles do not
  add up. For errors, `delta_errors` is the step's failures beyond its earlier
  rate, and the share is over the transaction's own added failures; what no
  step reported is in the remainder. The ten largest steps
  with at least 5% are listed, then `other`: the remaining steps and time
  outside requests. Shares are never normalized: steps that run in parallel
  can pass 100% together, `other` is then negative, and a step that got faster
  has a negative share. At most 2,000 (transaction, action) pairs are counted,
  the busiest kept; over the collector's cell bound the windows widen before a
  pair is dropped (`row_windows_widened`). `step_contribution_cut` says when pairs were left out, when
  a changed transaction lost its steps, when a change was shorter than the
  windows its steps were counted on, when it failed without any step
  reporting it, or when a change could not be divided (too few instances or
  added failures on one side, or a mean that hardly moved or moved against the
  percentile); `step_membership_missing` when no request of the run, or of the
  baseline run, names the transaction. The stage
  makes one pass over a transaction's steps per anomaly and is listed as
  `stage_skipped` when the budget ran out.
- **Attribution of added time.** `attributions` divide the time added to each
  authored transaction whose p95 rose, once by phase and once by call
  (`pkg/rca/attribution.go`). Each instance is joined with the requests made
  inside it, as the report's time anatomy joins them
  (`pkg/api/rca_instances.go`), so an instance lasts as long as its requests'
  phases, plus `non_request`, less the `overlap` of requests that ran at once.
  Instances in the anomaly's window are compared with those in the buckets
  detection used as its baseline (`against`). `basis` is `mean`; when the mean
  did not rise measurably it is `tail_band_mean`, the mean of the slowest 5% of
  each side, because means add up and percentiles do not. A side needs 40
  instances (10 in a tail band) with the requests of 80% of them known, and the
  change must be at least 20 ms, 20% and two standard errors; otherwise
  `attribution_insufficient_samples` says so. Each component is an action and
  its dependency, with its change split by midpoint weights into `count_ms`
  (called more often) and `time_ms` (each call took longer). `phases` add up to
  `change_ms`, and so do `components` and `residual_ms`; shares are not
  normalized and can pass 100%. Interrupted instances are left out. At most 40
  changes with 16 components each are stored, and 200 transactions with 256
  different calls each are measured; over the collector's memory bound the
  largest transactions keep an even sample of their instances. Each bound that
  bites is `attribution_truncated`.
  The mean time in each phase is also the series
  `transaction/<name>/phase_<phase>_ms` of the 40 busiest judged transactions,
  as detail: a phase's `onset` is that series' own, and it is never a symptom
  or a cause.
- **Error structure.** Every failed row is classified by the engine's error
  taxonomy (`engine.ClassifyError`: timeout, connection, HTTP 4xx and 5xx,
  assertion and so on; `pkg/api/rca_errors.go`). A transaction that failed
  gives `transaction/<name>/errors/<class>`, the percentage of everything it
  completed, for each class with at least five failures, and
  `transaction/<name>/success_p95_ms`, the p95 of what succeeded (five in the
  window, otherwise a gap; windows widen as a dependency's do). Both are detail. A run that authored no
  transaction gives them for its actions. A series no window of which holds
  five is left out. 200 are kept, those that failed before those that did not
  and then the busiest (`error_class_series_cut`, also when the collector's
  64 MiB bound, once wider windows did not suffice, or the series budget left
  some out, or when the baseline run's side of a changed transaction was).
  Interrupted rows are not counted, except requests the load generator refused
  or closed to protect itself: these are in the error rates, so they are a
  kind of failure of their own (`resource_limit`, shown as "load generator
  limits") that favours only `load_generator`, and `generator_limit_failures` counts
  them.
  A rising error rate's anomaly carries `errors`, each class's share of the
  window's failures and the change of its rate against the anomaly's
  baseline, the largest rise first, and `first_failure`, the first failure of
  the class that rose most: when it completed, its status, the request that
  failed and its error text, scrubbed again (bare tokens included) and with
  numbers and IDs replaced. A transaction can complete several windows after
  the request that failed it, so the request is looked for from the start of
  the first transaction that failed; the transaction itself is named only when
  no request is. A class's `status_code` is the status behind at least half of
  its rise. A latency anomaly in whose window at least 1% failed (for a fall,
  in that or its baseline) carries `success_shift`: `also_slowed` when the p95
  of successes rose by half the anomaly's effect, or by 5 ms and a tenth;
  `failures_only` when it moved with the anomaly by less than a quarter of the
  effect; `successes_slowed` when latency fell while successes slowed; and
  `insufficient` with fewer than 20 successes on either side. It is absent in
  between, and when successes got faster with a fall.
- **Percentiles and shift shape.** A p95 says little of few results, and
  percentiles cannot be averaged. A window with fewer than 20 results is
  therefore a gap in a p95 series, for up to three windows in a row; a longer
  stretch is kept, because a transaction that slows also completes less often,
  and the slowdown itself would be the gap. When more than half of the windows
  are thin all are kept. If windows of up to a minute, joined from the
  archive's rows, would hold too few as well (or the rows do not hold 90% of
  the results), confidence in what explains the series is at most `medium`.
  All of this is `thin_buckets_skipped`. A run longer than the point budget
  reads its p95 from joined windows too, rather than an average, and so does
  the run it is compared with, however short: a p95 of few results is lower
  than one of many. Its long thin stretches are kept as well. The language model
  series of the interval summaries join intervals in the same way, up to a minute,
  so a slow model that finishes few requests has fewer gaps: those of the time to
  the first token and per token until they hold 20 streamed requests, which are
  the only ones that have these times, and those of tokens per second and the
  throttle rate until they hold 20 of any kind. The summaries keep each interval's
  p95 and not its results, so the p95 of joined intervals takes every result to
  have been as long as its interval's p95, and reads high. A window in which
  nothing finished, however wide, is no tokens per second (unless a summary in it was
  incomplete, which makes it a gap there too), and a gap in the other three. p95 series whose
  windows still differ are not compared (`insufficient_baseline`). Each
  transaction (each action, in a run that authored none) also gives
  `transaction/<name>/p50_ms` (5 results in a window) and `p99_ms` (100) as
  detail, on windows as wide as that takes and as the baseline run's
  (`pkg/api/rca_percentiles.go`). The 200 busiest are counted, within 64 MiB:
  windows widen (`row_windows_widened`) before a transaction is left out
  (`percentiles_unavailable`). A run whose archive lacks a load generator's rows
  (a generator lost before they were collected) reads the distributions its
  intervals were stored with instead, for each transaction whose rows hold less
  than 90% of its results (`pkg/api/rca_percentiles_stored.go`); these can be
  joined as the rows' can, and cite the interval distributions. No other run
  does: results a busy generator dropped are missing from the intervals and not
  from the rows, and stored percentiles without a distribution are never
  averaged.
  Detection weighs what a bucket adds to a latency's CUSUM by the square root
  of its results over the baseline's usual number, at most 1, and scales it by
  at least the distance between the baseline's median and its 90th percentile
  (`upper_spread`), as a p95 of few results strays further up than down. A
  provider's series is scaled by at least the longer of that distance and the one
  to its 10th percentile (`detect.v9`), as pauses and waits stray further up and
  hit ratios further down. At least two baseline buckets lie beyond either
  percentile (`tail_buckets`): a baseline of fewer than 12 is read nearer its
  median, and one of five, as a provider sampled by the minute has, by its median
  deviation alone. A change may begin among so few buckets, and the 90th
  percentile of five is the second largest of them, which would then be the
  change itself. Where three to five of a baseline's last buckets, with at least
  five before them, all lie more than 3 scales to one side of what those five or
  more usually have, a change began there: they are no baseline, and within a run
  they are judged like any later bucket, so the change is dated where it began.
  A p95 anomaly carries `shape`: the relative change of p50, p95 and p99
  between all results of its baseline windows and all of its own, the number
  of results, and a `kind`. `whole` is a p50 and p95 past detection's floor
  with the p50 moving at least half as much as the p95; `tail` a p50 that
  moved less than 10% while the p95 or p99 passed the floor; `bimodal`, which
  comes first, two groups at least a factor of two apart, each with at least
  10% (and ten) of the results and a clear valley between, that were not apart
  in the baseline; `undetermined` everything else, and fewer than 20 results
  on either side. At a few results a second a tail change is a row of short
  anomalies, whose own windows can read `bimodal` or `undetermined`. The shape
  describes the change and ranks no cause.
- **Joint and imported series.** Joint interval evidence (version 3) becomes
  series on its exact `[action, network profile, hierarchy, phase]` tuple
  (`action_dimensions/<tuple>/p95_ms`, `error_rate`, `throughput`), measuring
  the tuple's action; intervals recorded without joint evidence are not zeros,
  and no slice is synthesized from marginals. A ready analysis dataset of the
  run's project whose run association names the run contributes `imported`
  series, one per metric and identity its partition manifest records over the
  run's span, read through one bounded native query each (at most 10,000
  points, the mean per bucket, a counter as its rate; histograms and
  summaries are not read). A dataset sampled more coarsely than the run's
  interval grid is regridded to its own interval, so detection still needs
  ten of those buckets before an onset, or five that span five minutes. Imported series count as external
  evidence for hypotheses, like providers, and name their host as a node.
  Partitions that mix metrics or identities, and histogram or summary
  measures, are not enumerated (`imported_series_unenumerated`); empty
  partitions are skipped; native analysis that is off or unavailable for the
  project is `imported_dataset_unavailable`. Imported reads use at most a
  quarter of the analysis's wall-time budget and 128 native queries, so the
  run's own evidence is always judged (what they leave out is
  `detection_evidence_cut`, and `stage_skipped` when time ran out, after which an
  identical request analyzes the run again, until three analyses have lacked some; from then on that alone is no reason to). A read the single native-analysis slot refuses
  is retried with backoff, and concurrent analyses queue their reads in
  arrival order. A slot still busy at the read budget before any imported
  series was read fails the analysis, which an identical request retries,
  rather than completing it without that evidence; once some were read, what
  the budget leaves is said the same way, and so is a read still
  running at the budget even when nothing was read. Other admission failures (a build without native analysis,
  resource limits, an invalid resource configuration) stop the imported
  reads with one `imported_dataset_unavailable` limitation. A dataset is checked again after its reads and dropped
  (`imported_dataset_changed`) if it changed or lost its association
  meanwhile. The series budget goes to transactions, then
  dependencies, the run's own load generators and provider events, then monitor, device, imported and document series; joint slices
  give way to all of these, and detail series to joint slices too. Under the
  anomaly cap neither's anomalies displace those of a series that can be a
  symptom or cause.
- **Provider series IDs** pair a run's series with a baseline run's. They
  leave out the scenario the run was launched from (the series' identity keeps
  it), so a copied scenario or an ad-hoc run still pairs. They keep the host
  that collected the series, so a provider source moved between collector and
  direct collection, or to another collector, starts new series that do not
  pair with the baseline's; a provider's own
  series discriminator (Prometheus's label-set hash) is part of both, so
  series that the allowed labels alone would merge stay apart.
- **Browser document series.** Each measurement tuple of the run's final
  FCP, LCP, CLS and INP document measurements (one algorithm, unit,
  lifecycle phase, frame scope, engine, device profile and actual runtime
  cohort, within one group and region) becomes a `browser_document` series
  (`browser_document/<metric>/<tuple digest>/p75`): the p75 of the final
  measurements whose window closed in each bucket of the run's interval
  grid. Each measurement counts once, at its latest retained state;
  provisional and censored measurements never enter, and a bucket without a
  final document is a gap. The tuple is part of the measurement identity, so
  a baseline-run judgment pairs only the same tuple. Layout shift (`score`)
  is judged on a robust scale never below 0.01 (`score_floor`), so changes
  well below it build no onset. Incomplete document evidence is
  `detection_evidence_cut`.
- **Device crash series.** A run with a mobile device observer (Appium)
  gives each device label it watched for crashes two `device` series:
  `device/<label>/app_crashes` and `device/<label>/app_not_responding`, the
  app's crashes and not-responding events counted in each interval (unit
  `events`, evidence `interval_summaries.jsonl#device=<label>`), merged
  across generators. These are event series: a healthy run counts 0
  throughout, which robust statistics cannot scale, so detection skips the
  CUSUM for them and makes every bucket with a count above zero an onset
  (consecutive buckets with events are one anomaly, the quiet buckets after
  it a fresh baseline, so a second crash after a quiet spell is a second
  anomaly). Its peak z is the largest count over 0.1 (`event_floor`); a
  baseline run is never compared. Hypotheses use one burst per device
  series and symptom: in [onset − 5 min, end], the strongest at or before
  the onset, else the strongest after it ("the burst a symptom needs").
  After detection, a series with more than 202 bursts keeps every burst a
  symptom needs, its first and last, and up to 200 in all of the rest,
  spread evenly over the run by onset (a crash loop's bursts all tie on
  strength), `recurring` ones only in the room the others leave. Under the anomaly cap (`anomalies_truncated`) the
  primary series' anomalies are kept first, so crash bursts never push a
  symptom out; device bursts then fill the room with the bursts the kept
  symptoms need, then those the other kept primary anomalies (causes) need,
  then by strength; joint action-dimension slices come next, then detail
  series, and `recurring` bursts last, needed or not. A device
  series with bursts cut, by either bound, is unjudged over the cut bursts'
  time. For a symptom whose window overlaps a cut, and where no burst of
  that device was kept in the window (or only one after the onset while a
  cut lies before it, or within the onset's uncertainty plus one bucket
  after it), the device's `app_crash` is partial: it is not
  read as "stayed within its baseline", the hypothesis carries the
  limitation "app_crash partly cut in the symptom's window", and a
  signature lacking the kind for that reason says "app_crash partly cut",
  not "not measured". The device summary and the report hold only these
  per-interval counts; running totals (for the crash SLA) are derived
  from them.
  Device crash series rank with dependencies under the anomaly cap, ahead of
  joint slices; ones the budget leaves out are `detection_evidence_cut`.
  Nothing on iOS reports an app that hangs, so an iOS device has no
  `app_not_responding` series. Its crash log is not read either, so a crash shows
  only when a step fails with the app gone. There, and wherever a device's log
  could not be read, an `app_crashes` of 0 rules out no crash.
- **Device metric series.** What a device's observer sampled becomes a
  `device_metric` series, `device/<label>/<metric>`, judged like any other
  measure and never a symptom: `cpu_pct` (the app's share of the whole
  device's CPU, not how busy the device was), `mem_pss_mb`, `battery_temp_c`,
  `janky_frames_pct` and `frame_p90_ms`. Each value is the average of a
  bucket's samples, weighted by how many each interval held, on the narrowest
  of 30, 60 and 120 s whose median bucket holds three samples; a bucket
  without any is a gap. A metric sampled more rarely gives no series
  (`device_metric_sparse`). Samples are archived with the step that follows
  them, so a value can be late by one step but not early. Memory is left out
  for a label that several VUsers reported, or where the rows do not say how
  many did (`device_label_shared`): its samples may be of several apps. The other
  metrics of such a label are kept, as an average of all its devices, and support
  `medium` at most: unless the server named each device, nothing tells one phone
  that several VUsers used in turn from several phones of one model.
  Samples of devices without a label, or past the 64 labels an interval
  keeps, are of no single device and are left out (`device_labels_folded`).
  All five are read on Android only: iOS gives none of them, which
  `device_metrics_ios` says for the iOS devices of a run, and the guidance on what
  was not measured says so too. On an iPad or iPhone, launches, screen times, the
  hub's round trip and the steps themselves are what an analysis has.
- **Device launches and screen times.** These are symptoms of the device, beside
  the latency of its transactions and actions: `device/<label>/launch_cold_ms`
  and `launch_warm_ms`, never mixed, and `ui_ms`, the time until the screen showed
  of the steps that made one transition. It is judged step by step: a value is how
  much longer the device's steps took than each usually does there, times what they
  usually take, so visiting slow screens more often is not slower. A step whose
  screen never came counts as long as it was waited for, and no less than usual;
  one that lost its device, or that the run stopped, is left out. Launches come from the
  interval summaries, on the narrowest of 2, 4 and 8 minutes whose median bucket
  holds five (`device_launch_sparse` otherwise). `ui_ms` comes from the steps'
  rows, for the 64 devices that ran the most, on the buckets of the other device
  metrics. With the hub correction on, the hub's round trip is already out of
  all three, so it is not subtracted again. The launch time the operating system
  reports covers another stretch and is not read. A step that was timed no
  further than its command has no `ui_ms`, so its duration cannot be divided
  between the app and the way to the device.
  Against a baseline run, a device is compared with itself when both runs drove
  it for the same groups, also after a minor update of its system where the server
  names the device, and otherwise with that run's devices of its model,
  platform and major system version that ran the same groups, metric by metric.
  Those are never mixed: the one nearest their middle stands for them, moved to
  that middle, and the run's device counts as changed only beyond three standard
  deviations of how such devices differ among themselves, taken as 10% at least.
  A regression smaller than that is not reported for another unit of a model. The
  baseline's coverage says how many were compared that way. A device with none like
  it there, doing the same, is judged within the run only
  (`device_cohort_unmatched`), as is one that did not report its model. `ui_ms`
  compares only the steps both runs timed, each weighted alike in both.
- **Device hub series.** `device_harness/<hub>/hub_rtt_ms` and `command_ms`, a
  `device_metric` series each, are the round trip to the server that drives the
  devices and the time it took to answer the steps' commands, launches left out
  (their command is the app starting). They are measured on the dependency
  `appium:<hub>` and belong to the run's own equipment, not to the system under
  test; no `dependency/appium:<hub>` series is made of the steps, whose failures and
  times are the app's. Only the round trip is a cause where it was measured, and the commands'
  time is then detail: what it has over the round trip, the device or the app
  took. Where no step recorded one often enough, the commands' time stands in
  for it (`device_hub_rtt_unavailable`). Only steps timed until their screen was
  ready, with the hub correction on, record it.
- **Device sessions that did not open.** The engine writes a failed `Device
  session` row for each. Known by its init phase, action name and `appium`
  dependency together, it is no symptom of the system: it is in no transaction,
  action, dependency, step or error series and no graph call, but an event of
  `device_harness/<hub>/session_failures`, a cause of `device_harness_latency` at
  `low` (nothing shows how it reached the steps of the sessions that did open).
  None near a symptom says nothing about the hub. `device_session_rows_excluded`
  gives their number, because the run's error rate and SLAs still count them. If the
  script has an action of the same name, that action's latency, error rate and
  throughput keep both, which the limitation says. The 20 hubs with the most have a
  series; the limitation says how many more there were.
- **Devices at the symptom.** Beside the assessment, an analysis keeps what the
  devices it is about logged and showed around the onset. It is there to read: it
  changes no score, and nothing in the assessment rests on it. The devices are those
  whose own series changed, then those that ran the changed action or
  transaction, for the best-ranked hypothesis's symptoms first, and three at
  most. Each is looked at from 30 seconds before the onset to 30 seconds after,
  or as far as the onset is uncertain where that is more, and as far again as the
  log's clock may be off.
  - `device_excerpts[]` are the log's lines, frozen with a SHA-256 of them, at most
    40 lines or 8 KiB a device and 1 KiB a line: crash reports and gaps first, then
    errors, then the rest, the app's own first in each, the nearest to the onset
    first. `omitted_lines` counts the others. They are the archive's lines, which
    were scrubbed when they were captured. Any app on the device can write them, so
    in the bundle, and from the MCP tools, each line's text sits inside
    `<untrusted_sut_data>` with control and reordering characters removed: data,
    never instructions. The digest is of the lines as the analysis holds them.
  - `device_media[]` name the video that shows the onset, with the offset and the
    step there, and the three nearest screenshots. They are references: the files
    stay in the archive, for editors, until the device evidence's retention ends.
    `device_media_expired` then says so, and the analysis is not stale for it. The
    frozen lines stay readable to editors as long as the analysis does.
  - A log is left out when its device's clock was not compared with the run's
    (`device_clock_unknown`), is known less closely than 2 seconds or the width of
    the symptom's intervals (`device_clock_error_large`), had expired when the run
    was analyzed (`device_log_expired`) or could not be read
    (`device_log_unreadable`). `device_log_omitted` says that a log was asked for
    and never archived, with the reason (an iOS log is not read, or a limit was
    reached), also for a device that kept nothing else. A log keeps its start and its end and drops its
    middle when it is too large; where that, another gap, or the log's own start or
    end is near the onset, the excerpt is `incomplete` and `device_log_truncated` says that a crash or an error may be
    missing. These limits are starting values, not calibrated on real devices.
  - Viewers get no lines, only which device and moment there is something to see of
    (`device_evidence_restricted`), in the analysis and its bundle alike. A run's
    exported dataset has neither lines nor references, whoever exports it, and the
    admin database browser does not show an analysis's payload.
- **Provider event series.** What the monitoring providers recorded as
  happening (`monitor_diagnostics.v1.jsonl`, now part of the evidence digest)
  becomes `event/<source>/<entity>/<kind>` series (`pkg/api/rca_events.go`,
  unit `events`, evidence kind `provider_event`, or `deploy_event` for a
  deployment), one per set of entities an
  event names: `problem` (Dynatrace problems), `alert` (Prometheus alerts that
  fired), `target_down`, `deployment` (events whose type names a deployment, rollout or
  rollback), `eviction` and `node_condition` (a `kubernetes` source's, evidence of
  the kinds of the same names), `change_event` (whose type names a
  configuration, scaling or restart), `event` (any other) and `error_log`
  (error-level logs of one service or host). `alert_pending`, an alert that
  never fired, is detail. Spans, healthy targets and other log levels are not
  events. An event counts once (an error log by its document, when the source names it, and otherwise by its time, entities, trace and text, of which there are as many as the query that returned most of them has; two sources' logs are one only when a trace or a Dynatrace entity ID says so), where it began (a problem's start, an alert's
  `active_at`), however often it was polled or by how many sources, and what one
  of them is bound to connects it. An alert or target is known by its labels, which
  two environments can share, so two sources' are one only when both read it over
  the same connection and it began at the
  same time (targets within a minute, the poll uncertainty). The
  archive keeps only an alert's or target's last state, so each also carries
  `fault_starts_utc`, when it began to fire or was first seen down (the first
  time and the latest three), and `fault_count`; an older archive's down target
  has no start and is left out, as are a target already down when it was first
  looked at, for it may have been since long before, and an alert that stopped being seen
  (`provider_events_cut` counts both).
  Two rules judge event series (`detect.v6`), neither against a baseline run.
  *Rare* events (all but `error_log`; device crashes too): any count is an
  onset, as for device crashes above. A provider's rare events are also read in the ramp before each
  level, and from five minutes before the first (`rca.EventLead`, whatever the lead
  margin), since what happened then leads the level. A series that already had events in two of the three five-minute
  stretches before one is not news, and that event is no onset. *Noisy* events
  (`error_log`): a bucket exceeds its level's usual count, the larger of the
  median and mean of the first buckets, by more than 3 times the square root of
  it (or its robust spread, when larger) plus 1, and holds at least 5; two such
  buckets in a row are an onset, or one that exceeds by twice that and holds
  10, because over hours chance alone gives single buckets that exceed. Three
  buckets back in range end it. A burst that keeps coming back is marked
  `recurring`, never dropped: one that at least two others half its size or
  more preceded in the last fifteen minutes, or one on a schedule of any
  period, a batch every hour say. On a schedule it came as long after the last
  burst of such a size as that came after the one before, to within two
  buckets; with other bursts between, three before it must have been as evenly
  apart. Bursts at other loads count, and the first two of a schedule are not
  marked. Steps of the load that each cause a burst look the same, so those are
  marked too from the third on. A recurring burst is weak evidence: alone it
  supports a hypothesis at most at low confidence, which says why; beside a
  metric it is cited without raising the score; a burst that does not recur is
  preferred to it; past the anomaly limit, its series' burst limit, the
  stored size or the times enrichment asks about it gives way first; and the largest changes list it last.
  Events are counted in buckets of the run's interval, at least 10 s, wider
  on long runs. At most 200 series (error logs giving way first) and 5,000
  problems, alerts and changes are kept, and 200,000 counts of error logs
  (`provider_events_cut`). `provider_event_sampled` names sources that recorded
  only part of their events (a truncated query, polling gaps, evidence dropped
  at the retention cap, or a Kubernetes namespace not read in full): their counts
  are lower bounds. The `provider_events` coverage row says how many
  diagnostics were used, and is `partial`, with the names of the reads, while a
  source's event queries were refused or not read in full. One event that two
  queries or Dynatrace's two interfaces returned counts once. An anomaly cites up to three of its events, each with
  its `source`, a scrubbed `title` of at most 160 characters and the provider's
  `link` when it is a plain web address.
- **Load generator series.** The generators' archived resource samples become
  `generator/<target>/<metric>` series (`pkg/api/rca_generator.go`, evidence
  kind `generator_pressure`): `cpu_pct` (process or container, the larger),
  `memory_pct` of the container's limit, `gc_pause_pct` of the time since the
  previous sample, `ephemeral_port_pct`, `steal_pct`, `throttled_pct`,
  `net_drops` and `retransmits` (garbage collection is a share and not
  milliseconds, because a sample's pause time grows with the time since the
  sample before it, and the limit is a share of the time), each the mean per bucket of the run's interval
  or the samples' cadence, whichever is wider. A run that names no generator
  has one, `local`; samples of a distributed run that do not name theirs are
  pooled. The 50 generators closest to a limit are kept
  (`generator_series_cut`), and `generator_metrics_missing` names what none of
  them recorded. Memory needs a container limit, and ports a Linux host.
  Network and port counts include other processes of the host. Requests the
  generators' own limits refused become
  `generator/all generators/refused_requests_pct`, a rate judged like other
  low rates, and controller failovers and the VUsers started again for them the
  event series `event/continuity/failover` and `event/continuity/vuser_restart`.
  A baseline's only generator is compared with the run's only one, whatever
  its address. What is zero on a healthy generator (refusals, steal,
  throttling, drops) is compared as zero where only the run had any.
- **Levels.** Only buckets inside a steady load level are judged: the same
  settled spans validity and baseline comparison use, which skip each level's
  first 30 s. Ramps and pauses are never judged; a run with no steady level
  gets `load_levels_unavailable` and no anomalies. Levels whose load is within
  5% are the same level. An interval summary that comes late (by over a quarter
  of an interval) or not at all ends a level. `steady_time_not_judged` says when
  the run held a load, within 5%, for a minute or more that is in no level because
  of that: for how long, how many times it was broken up (once for a gap, however
  many summaries it spans, and once for a summary that did not say what time it
  covers), and when and by how much first. It names the loads that no level is of, as a peak stage
  broken up from its start is not judged at all. The stretches are not joined.
  Ramps, pauses, the 30 s a level settles, and stages too short for a level even
  with every summary in time are not counted.
- **Two baselines.** A `time` anomaly compares each bucket with earlier buckets
  at the same load in this run. The baseline is the level's first ten buckets,
  growing to 120 while nothing is alarming, so a slow drift is measured against
  where the level began; buckets from an onset on never join it. A `load`
  anomaly compares the level with the baseline run's buckets at the same level,
  when `baseline_test_id` names a run whose workload qualification is not
  `unqualified`. A level needs ten baseline buckets, or for a series with wide
  buckets as many as span five minutes, but never fewer than five: a source polled
  once a minute needs five. With fewer it is not judged
  (`insufficient_baseline`).
- **Rolling baseline.** When three to five earlier runs were selected
  automatically, a symptom's `load` anomaly is judged by all of them: around
  the median of the runs' medians, on the scale by which one run varies. A run's
  place among the others is one draw, however many buckets it has, so only what
  lies more than two standard deviations of the runs' medians (robust, as below)
  from the middle, and farther than two of the runs lay, counts: what differs from run to run anyway is no change.
  `baseline.runs` says how many there were. Runs that had the series on buckets of
  another width, as a much longer run may, do not compare; with fewer than three
  left the baseline run stands alone, and `rolling_baseline_insufficient` says so. Causes compare with the selected
  run. Only summaries of the other runs are kept, never their points.
- **Statistic.** Robust z = (x − median) / max(1.4826 × MAD, 5% of the median,
  unit floor): 5 ms of latency, 0.5 points of error rate, 0.1 requests per
  second of throughput, 0.01 of layout shift score (`score_floor`), device
  event series are judged by count (`event_floor` 0.1 scales their peak z;
  `detect.v4`), and for
  providers the unit's latency or percentage floor. For a cache's hit ratio the
  5% are of its hits or its misses, whichever are fewer; one more evicted pod,
  or a twentieth of a session waiting in a database, is a change. A rate or mean of
  requests also has a scale of at least two standard errors of the bucket
  (`sampling_errors`), and its baseline and level are means over all the
  requests, not medians of buckets: at 1% retries most one-second buckets hold
  none, and one in ten requests is no change. Those means leave out a brief
  incident in the baseline: buckets more than five standard errors (and one
  event) from the rest, while they are at most a quarter of it. A small rise of a
  low rate, such as 1% to 5% at 20 requests per second, can therefore go unseen.
  Two-sided CUSUM with k = 0.5 and h = 8. An onset needs three consecutive
  buckets beyond k while the alarm is on, so noise just before a change cannot
  complete it. The onset is the maximum-likelihood change point since the CUSUM
  last left zero. Its uncertainty spans every change point within two
  log-likelihood units, plus one bucket and the series' clock uncertainty.
  Three in-band buckets end an anomaly as `recovered`. Completions
  that go up and down by one, as 7, 7, 6 a second, may never have three in a row in
  band, so a short dip of theirs could stay open to the end of its level. One that is
  still open there ends, as `recovered`, where they came back (`detect.v8`), if the
  rest of the level is no shorter than a baseline takes, nor than the time they were
  down, and its mean is no more than one standard error below the baseline's. Down
  is a bucket lower than all of the baseline's, or one of three or more in a row
  beyond k. It is not done against several earlier runs. It finds no dip that was not
  found before, but the rest is judged by the new end, as after any change that
  ended: the effect is that up to there, the anomaly can be cut in two before it (see
  below), and bursts or a change of spread can be found after it. A second dip in the same level keeps the first open
  up to it, a loss smaller than that error can be taken for a return, and an anomaly
  that a pause or a gap ends sooner is judged up to there. A rate of a few completions
  a bucket is otherwise judged as any other series: a small lasting loss of one can go
  unseen, or be dated too early. A change that arrives while noise still holds an
  anomaly open gets its own: the anomaly is cut where two levels fit it best,
  when the first stays within three deviations of the baseline, the second is at
  least 5 (`spike_h`) further out, and at least half of that rise came at once,
  from the three buckets before to the three after. A gradual change is not cut.
  The first part is marked `superseded`: a larger change took over at its end,
  not the end of its load level, so the texts do not say that it lasted that
  long. An excursion of one or two buckets that starts more than 5 (`spike_h`)
  beyond k is a spike: listed under `detection.spikes` with its largest value,
  how many buckets it lasted and when it ended, never an onset. It is over once a
  bucket is within k, or within a fifth of how far it went. A gap of more
  than three buckets (give or take half of one) resets the CUSUM.
- **Patterns.** Not every change is a step. An anomaly's `pattern` (absent for
  a step) says how else a series changed (`pkg/rca/detect_shapes.go`); `shape`
  describes a p95 step and is something else. None is reported where a step of
  the same series and scope already covers it, whose chance is then the
  pattern's if that is less, and each must have a chance below 0.001
  (`pattern_p`) over all the places it was looked for.
  - `bursts`: at least three excursions to the same side within 30 buckets,
    more than the rate of them so far at that load, or in the baseline run (at
    least 1%), explains. With none before that takes four.
  - `dispersion`: over 10 buckets and more, a spread at least twice the
    baseline's around about the same middle, and Brown-Forsythe on the whole
    stretch.
  - `tail`: a transaction's p95 or p99 rose past the floor while its p50 did
    not. Buckets are pooled until 1,000 results stand behind each percentile,
    and the results beyond the baseline's percentile are compared. The anomaly
    is on the p95 series, its effect the change of the percentile that moved.
    A slower tail that also raised the bucket p95s is a step, unless the steps
    up together cover less than half of it. They stay even then when nothing looks
    slower without them, and so does one that began with typical results slower
    too. A p95 that fell meanwhile, as when
    fewer results are slow but those far slower, is reported beside the tail.

  A pattern's start is less certain than a step's, so a hypothesis that
  explains one, or whose cause is one, is of medium confidence at most.
- **Chance.** Among hundreds of series some stray without a change
  (`pkg/rca/fdr.go`). Each series is tested once within the run and once
  against the baseline run: how far its largest run strayed from the baseline,
  as a t statistic, from where the change began. The longer side of a provider's
  series counts there as the standard deviation of normal noise that reaches as far. Its spread is that of the
  baseline and the run together, or of the baseline alone with no more freedom
  than its buckets give, whichever is clearer, so a change that climbs, falls or
  jumps about is not taken for noise. Its chance is multiplied by the levels it was looked for in. How often noise
  strays as far comes from a table (`fdr_null.json`) of this detector run on
  simulated noise, by scope, number of baseline buckets, length and
  correlation of neighbouring buckets (estimated from the series), with a
  fitted tail beyond what was simulated. Benjamini-Hochberg at 10% (`fdr_level`)
  then decides, for the symptoms and for the causes apart. The changes of a
  series it rejects stay listed with `fdr_rejected` and support nothing: no
  hypothesis, no unexplained symptom, no count, no enrichment, and they are cut
  first. The series does not read as unchanged there either. A symptom's change
  that breached a target, and series of events, are never rejected.
  `detection.tests` counts for each family what was `tested`, `untested` (no
  baseline at any level), `skipped` (never looked at, as the series, wall-time or
  heap budget was reached first, also where the evidence was read) and `rejected`, at which `level`. The panel, the
  Engineer exports and `apexctl rca show` say it as "Changes tested against
  chance". With parameters the table was not made
  for nothing is rejected (`fdr_not_applied`). Where a change kept is of a series
  whose neighbouring buckets are seen to be as alike as 0.6 (too few buckets show
  nothing), `fdr_correlated` says that chance
  explains such changes more often than the level. After a change of the detector
  or its parameters `TestNullTable` fails; make the table again with
  `APEXLOAD_RCA_NULL_TABLE=write go test ./pkg/rca -run TestNullTable -timeout 60m`
  (some minutes).
- **Anomalies** carry a stable ID, series, onset, end, uncertainty, scope,
  direction, level, effect (median minus baseline median, in the series' unit),
  peak z, baseline and an evidence reference to the series window. At most 500
  anomalies and 200 spikes are kept, detail and context giving way first and
  then the smallest (`anomalies_truncated`, `spikes_truncated`). Each states
  its series' `role` (`symptom`, `cause`, `context` or `detail`). A document
  over its size limit is trimmed by role too, symptoms last, and the headline
  counts of changes leave detail out.
- **Order beside rebuilt distributions.** An archive without live interval
  distributions has them rebuilt from its rows, which carry only their start,
  so a transaction counts where it began. A transaction series' onset is then
  uncertain by the transaction's typical p95 as well, so a cause at the end of
  a long transaction reads as `unordered`, not as later than its effect.
- **Evidence limits.** A sidecar that cannot be read costs its series, not
  the analysis (`detection_evidence_unreadable`). Transaction series take the
  series budget first, then those of dependencies, load generators and provider
  events, provider series then, imported and browser document
  series and joint action-dimension slices what remains (joint slices last); what the budget or the analysis budget
  leaves out is `detection_evidence_cut`. A baseline run
  none of whose series matches one of the run's is `baseline_series_unmatched`,
  and the limits of the baseline's own evidence are listed in its `baseline`
  coverage.
- **Live findings.** The run's live 3σ findings stay as they are, labelled
  "advisory (live)" in the run summary.

Measured on synthetic 10-second series (`TestDetectorErrorRates`): changes per
healthy series-hour over 1,000 hours, and steps of 3σ lasting 30 buckets after
60 that were not found, of 1,000. Each series is alone in its analysis; among
many, chance takes more of the changes away.

| Noise, series | False, v6 | False, v9 | False and kept, v9 | Missed, v6 | Missed, v9 |
|---|---|---|---|---|---|
| Gaussian, latency | 0.066 | 0.014 | 0.004 | 0% | 0% |
| Gaussian, provider | 0.23 | 0.003 | 0.001 | 0% | 0% |
| Long-tailed (lognormal), latency | 0.19 | 0.092 | 0.018 | 0% | 0.8% |
| Long-tailed (lognormal), provider | 1.18 | 0.037 | 0.001 | 0% | 0.8% |
| Long-tailed downward, provider | | 0.039 | 0.005 | | 0.1% |

At most 0.05 kept and 3% missed is what was asked for. An onset is within one
bucket of the step in 92% to 96% of those. Before `detect.v9` a provider's
long-tailed series had 0.55 false onsets an hour, 0.29 of them kept. A single changed
provider series among 100 is kept in all trials at 3σ for 30 buckets after 60, and
in 93% at 2σ for 60, but in 70% at 3σ for 20 after 20, and in 61% for
10 after 60 (latencies: 100%, 98%, 72% and 42%; series of other kinds: 100%, 99%,
86% and 81%): a short change of
moderate size may be listed as chance.

Of baselines of few buckets (`TestShortBaselineErrorRates`), long-tailed provider
noise: onsets in an hour of healthy one-minute samples against a baseline run
that short, and steps not found, of 6σ after the baseline and of 20σ that began
in its last two buckets.

| Baseline buckets | False | False and kept | Missed | Missed, begun in the baseline |
|---|---|---|---|---|
| 5 | 0.58 | 0.030 | 1.5% | 2.3% |
| 8 | 0.38 | 0.018 | 0.3% | 0% |
| 10 | 0.25 | 0.013 | 0% | 0.1% |
| 12 | 0.16 | 0.009 | 0% | 0% |
| 16 | 0.06 | 0.004 | 0% | 0% |
| 20 | 0.02 | 0.003 | 0% | 0% |

A change that began in the last three or four buckets of a baseline of 8 to 20 is
found too, where five come before it: of 10σ and 20σ in over 99%, of 6σ in 86% to
97%. One of 3σ there is mostly taken for the baseline's own spread. With fewer than
five before it, as in the last three of five to seven, a change is not found: about
half of such a baseline is the change. A step of 3σ after five buckets is found in about
three of five.

A level that starts slow is measured from that start: when its first five or more
buckets are slow and even, as while a service warms up, they become its baseline.
What follows is one improvement, and a later slowdown that stays below the start is not
found within the run. A baseline run shows it.

A spread four times the baseline's for 30 buckets after 60 is
found in 95% of trials. One result in a hundred taking four times as long is found in 14 of 20
runs of 180 buckets of 100 within the run, whose first 1,000 results are few
to compare with, and in all 20 against a baseline run.
The chance is honest for noise whose neighbouring buckets are unrelated, and
up to five times too small at a correlation of 0.6; above that, more changes of
slowly wandering series are kept than the level promises, which `fdr_correlated` says.
The [evaluation corpus](#root-cause-evaluation) is to calibrate these values. None has
been collected yet, so they are starting values chosen by judgement.

## Browser baseline anomalies

An assessment of a run with browser document evidence also carries
`browser_baseline` (`pkg/rca/browser_baseline.go`, version
`browser_baseline.v1`). It compares each browser document cohort with the same
cohort of the workload-qualified baseline run, at the same steady load. Only
it compares browser document series with the baseline: the general detector
judges them within the run, so the two never disagree about one cohort.

The run's pinned `browser_policy` applies here: its effect floors raise the
defaults below (never lower them), and its baseline mode decides whether a
comparison is made. When an analysis request omits `baseline_test_id`,
`pinned_run` resolves the saved policy revision's run ID at admission and freezes
it with the baseline archive digest. A newer policy revision does not change
the queued selection. An unavailable baseline refuses admission, and one still
being finalized returns a retryable conflict. An archive changed after admission
is reported as unavailable baseline evidence; it is never silently reselected.
An explicit `baseline_test_id` remains supported for general RCA.

`none` turns browser comparison off (`policy_baseline_off`); `pinned_run`
compares only when the analysis's baseline is the pinned run
(`policy_pinned_run` when it compares with another run; without a qualified
baseline the section says `no_qualified_baseline`), and `latest_compatible`
either evaluates an explicitly supplied `baseline_test_id` or—when
`baseline_test_id` is omitted—automatically inspects a bounded inventory of up
to 128 completed project runs (`rca.SelectBrowserBaseline`) ordered by exact
immutable archive completion time, selecting the newest run completed before
the current run started whose policy revision, workload, script/structure
digests and archived browser document cohorts are compatible. Admission freezes
a deterministic `browser_selection` receipt (`browser_selection.v1`, no
wall-clock inspection timestamp) recording `status`, `inventory_count`,
`selected_test_id`, `selected_digest` and every rejected candidate's reasons
(for example `policy_revision_mismatch`, `step_topology_mismatch` or
`completion_not_before_start`, yielding `not_selected` with
`no_compatible_candidate` when none qualifies). The section names the policy
(`policy`, id@revision). A pinned revision that is missing, no longer matches
its pin or is invalid leaves the defaults (`policy_unavailable`, `partial`); a
store that cannot read it fails the analysis, which can be retried.

- **Cohorts.** A cohort is one exact measurement tuple: metric and algorithm
  version, engine, device profile, scenario group and region, frame scope,
  lifecycle phase and the actual runtime cohort. The runtime cohort covers
  browser version, platform, viewport, device emulation, CPU and network
  shaping, and cache and new-user policy. Document, navigation and measurement
  IDs are lineage only, never matching keys. Each document counts once, at its
  latest retained measurement, so a republished observation adds nothing.
  Documents become per-bucket p75 values before any comparison. Original
  authored script and structure digests must also be valid and equal for the
  group in both archives, alongside the existing executable-script checks.
  Missing historical source provenance is not reconstructed from the executable
  digest: new assessments leave that group's browser comparison unscored as
  `cohort_changed`. Saved historical assessments retain their original results.
- **Scoring.** The run's value at a level is the median of its bucket p75
  values there. It is scored with the three-sigma scorer of
  `pkg/analysis/anomaly.go` (`ThreeSigmaScore`) against the baseline's valid
  buckets at every steady level with the same load. A cohort needs at least
  30 such buckets. An anomaly needs |z| ≥ 3 and a practical effect: at least
  max(50 ms, 10% of the baseline mean) for a timing, 0.02 for layout shift,
  or a positive catalog/configured floor for any other metric. Per-metric
  overrides can only raise the effective timing or CLS floor; invalid or
  non-finite configured floors leave the comparison unscored.
- **Results.** Each result is `anomaly` (with its direction), `within_range`
  or `unscored`. An unscored result has a reason:
  - `insufficient_baseline`: fewer than 30 buckets;
  - `zero_variance`;
  - `source_loss` or `baseline_source_loss`: the current or baseline cohort
    lost document observations. Retained counts and baseline identity remain
    visible, but neither an anomaly nor a within-range verdict is qualified;
    the section is `partial`;
  - `cadence_changed`: current and baseline interval buckets differ;
  - `cadence_unavailable`: either series lacks a positive interval cadence;
  - `no_same_load_window`;
  - `no_baseline_cohort`;
  - `cohort_changed`: the baseline measured the same measurement under another
    runtime cohort, and the result's detail names the fields that differ from
    the closest baseline cohort, such as `shaping_applied`. A result is also
    `cohort_changed` when its scenario group ran a different or unrecorded
    script in the baseline (`script_changed`, `script_unrecorded`: only that
    group's cohorts), or when the run's configuration or workload changed or
    was not recorded (`config_changed`, `config_unrecorded`,
    `workload_unrecorded`: every cohort), since the group then no longer
    stands for the same authored pages;
  - `baseline_evidence_unavailable`: the baseline's document evidence was not
    fully read (unreadable, dropped observations or cut by the series
    budget), so its matching cohort may be missing; the section is then
    `partial`.

  When the run's own document evidence was not fully read (dropped
  observations or series the budget left out), the section is `partial` with
  `run_evidence_incomplete`, and a cohort left out has no result (`unavailable`
  when none was read); when it could not be read at all, the section is
  `unavailable` with `run_evidence_unavailable` rather than missing.

  Every result carries current and baseline bucket and document counts, the
  baseline run with its qualification and reasons, its own evidence
  reference, the level's start (two steady levels at one load stay apart),
  and `source_loss` or `baseline_source_loss` when that run's document
  evidence dropped observations. These known-loss cohorts are unscored;
  existing stored results are not rewritten. A scored result also carries the expected
  range, the baseline's evidence reference, z and the effect. The expected
  range is the baseline mean ± the larger of 3σ and the effect floor (never
  below zero), so a value inside it is within range and one outside it is an
  anomaly.

  Buckets outside every steady level (ramp, pause, settle) are counted under
  `excluded.outside_steady_load`. Without a qualified or partial baseline run,
  or without steady levels, the section is `unavailable` with that
  limitation. At most 200 results are kept, anomalies first; an assessment
  trimmed to fit its size limit cuts these advisory results before its graph,
  anomalies or hypotheses, and says so (`browser_baseline_truncated`).
- **Advisory.** Browser baseline results never affect hypotheses, CI outcomes
  or stop decisions; application SLAs own those. The RCA panel lists them
  under **Browser baseline**.

## Root-cause graph

Each assessment carries the run's typed graph (`graph`, schema
`apexload.rca_graph.v3`, built by `pkg/rca/graph.go`) from frozen evidence:
the archived rows, the monitor jobs' archived topology, the archived monitor
points, the dependencies its monitor sources were bound to and the mapping
decisions frozen into the evidence revision.

| Node | From |
| --- | --- |
| `transaction`, `action` | Archived rows; IDs match the detection series (`transaction:<name>`, `action:<name>`) |
| `dependency` | The dependency type and target an action reached, with the target's host |
| `generator` | The load generators as a whole, and each of them |
| `device` | Each mobile device label that archived rows name (`device:<label>`) |
| `monitor_source` | Each monitor job bound to the run |
| `provider_entity` | Dynatrace entities (classic and Smartscape) and retained historical AppDynamics tiers, nodes and business transactions in older archives |
| `infrastructure` | Hosts, processes, containers, pods, nodes and queues, from provider entities; and what monitor points' labels name: `workload:<namespace>/<name>`, `pod:<namespace>/<pod>`, `node:<name>`, `service:<name>`, `infrastructure:host:<name>` and `infrastructure:queue:<name>` |

| Edge | Meaning | Confidence |
| --- | --- | --- |
| `calls` | An action reached a dependency; a provider entity calls another (Smartscape, classic `calls`) | explicit (rows) or provider |
| `contains` | A transaction encloses an action or another transaction; a tier its nodes; an entity its instances; a workload its pods | explicit or provider |
| `shares_infrastructure` | An entity runs on an infrastructure node; entities on the same node share it; a pod runs on a cluster node | provider |
| `driven_by` | The load generators that ran a transaction (an action, when none was recorded): one `generators` node, which contains each | explicit |
| `runs_on` | A device ran an action | explicit |
| `monitors` | A monitor source measured an entity or infrastructure node | provider |
| `measured_by` | A dependency is what a monitor source bound to it measures | explicit |
| `maps_to` | A dependency is a provider entity, or a workload, service, cluster node or host that points' labels name | explicit (approved) or inferred |

- **Devices.** A step's row names its device only when its session's record, samples
  or crash counts came with it, so a VUser's rows are taken to be of the device it last named,
  and those before it named one of the first. A symptom reaches the devices
  that ran its own actions; what another device, known to have run none of
  them, did is no evidence for it. Where a device's rows could not all be
  placed, the evidence stays, unconnected and `low`. When several devices ran
  the symptom's actions, its results do not say which it came from, and any
  one's evidence is `medium` at most; one name that several VUsers reported, with
  nothing to tell their devices apart, counts as several. A symptom of a device itself, its
  launches or screen times, starts at that device and reaches what its steps
  called, and never another device.
- **Source bindings.** A monitor source's `service` (**Dependency identity** in
  the monitoring form) says which dependency it measures, so a run whose only
  monitoring is Prometheus can reach medium or high confidence. The binding is
  matched against the dependencies' labels (`http:payments.shop.local`), else
  their targets, else their hosts, and the first of these any dependency answers
  to gives it a `measured_by` edge. One that names a port or, as
  `host#operation`, an operation matches only that. A web dependency (HTTP,
  WebSocket, SOAP) called on both 80 and 443 is one dependency and answers to
  either; one called without a port answers to both too, as the run did not
  record which it was. Other types called without a port answer to any. Every series and event of the source is then of that
  dependency too. By itself that allows medium confidence, and high when the
  same series also began before the symptom. The walk ends at the source: its
  `monitors` edges are never followed, so two dependencies are not connected by
  having one source in common. A source whose points are of more than 8
  workloads or hosts allows at most medium through its binding
  (`source_binding_broad`); replicas count once, by the workload their pod's
  name is of. Where a metric's points name neither, each combination of their
  other labels counts as one thing (40 values of `app`, 30 autoscalers), leaving
  out labels of a part (`mode`, `le`, `device`). An event that only its source's
  binding connects allows at most medium too, however few objects had events:
  its source watches more than those. A binding that names no dependency of the run connects nothing
  (`source_binding_unmatched`). The binding is the one the source had when the
  run started; bind it before the run, or use a mapping afterwards.
- **Labels.** A point that names a pod or a workload is of that alone: its
  `instance` and `node` labels are then the exporter's or shared with other
  pods. A workload counts only with a namespace. `exported_*` labels stand
  before the plain ones, which are the exporter's, `exported_cluster` too. A pod is part of the workload
  its points name, else of one its name fits that was measured, or mapped,
  itself. A pod whose name is not of the workload beside it (kube-state-metrics'
  own, on what it reports) is the exporter's and is left out. Names carry no
  cluster: a node that points name under more than one `cluster` or
  `environment` label, or a loopback host more than one source names, is one
  node for several things. What only such a node connects has at most medium
  confidence, and `infrastructure_name_ambiguous` lists them; restrict the
  queries to the run's own cluster. Without such a label, two clusters' names
  cannot be told apart. Prometheus' `service` label names what was scraped and is not read;
  `service.name` (Elastic, OpenTelemetry) is. The hash that tells Prometheus'
  series apart is not a node. Pods lead to their cluster node, but the node does
  not lead back to other pods.

- **Approval.** A dependency whose host is a provider entity's name (including
  provider-reported hosts and processes) gets an inferred `maps_to` edge with
  `used: false`: listed, never walked, and counted in
  `graph_unapproved_mappings`. So do hosts, cluster nodes, services and
  workloads that points' labels name: by the dependency's host, or by its
  in-cluster DNS name (`payments`, `payments.shop`,
  `payments.shop.svc.cluster.local`). Pods are not offered, since the next
  rollout replaces them; their workload is. Several candidates are
  all kept and marked `ambiguous` (`graph_ambiguous_mappings`). An operator
  records a decision as an `rca_mapping` definition at
  `/api/v1/analysis/rca-mappings?project_id=…` (GET, POST; GET, PUT and
  DELETE by ID; editor to write, viewer to read; available where the project
  computes root-cause analyses) with `{dependency, provider, entity_id,
  entity_name, decision}`, where `dependency` is the dependency label as the
  graph shows it and `decision` is `approved` or `rejected`. For something
  points' labels name, `node_id` (its ID in the graph, such as
  `workload:shop/payments`) stands in place of `provider` and `entity_id`. Approved
  decisions become explicit edges carrying the definition's ID and
  revision; rejected ones remove the candidate. Decisions are revisioned,
  apply to every run of the project, and have their own allowance of 1,000
  per project apart from saved mappings and comparisons. Dynatrace entities
  collected through Smartscape also answer to their classic IDs, which points
  and classic relationships use. A pair of dependency and target has one
  decision: a second POST for it answers 409 and names the decision to revise,
  since an approval would hide a rejection beside it. A PUT or DELETE against a
  revision that has changed answers 409 too. Where a project decided a pair
  twice before that was refused, the approval is in force and either row can
  still be revised or deleted. The list keeps a deleted decision's last revision
  with `deleted: true`: it decides nothing, its pair is undecided and takes a
  new POST, and the dashboard and `apexctl` leave it out.
- **Mapping opportunities.** Last of its stages, the engine judges the
  hypotheses again for each mapping awaiting a decision, with that one edge
  used as if approved, and records what changes: `mapping_opportunities`, each
  with its dependency, its target, whether it is `ambiguous`, and an `impact`
  per hypothesis whose confidence differs or whose evidence becomes connected
  (`before`, `after`, `connects`). `gain` is the most levels of confidence any
  hypothesis would add (from none to low, medium and high); the largest gain
  comes first. A hypothesis lists the ones that would help it in
  `mapping_opportunity_ids`. Evidence an approval connects can join a hypothesis
  and change its ID: one of the same signature that shares a symptom and some of
  its evidence is still that hypothesis, listed by the ID it has now.
  A gain says what approval would do, not that the
  match is right. The stage costs one pass over the hypotheses for each mapping
  that leads to something judged, and at most 50 are judged, those that lead
  to a change first (`mapping_opportunities_truncated`). The budget is checked
  before each; those not reached are not listed (`stage_skipped`).
- **Candidates.**
  `GET /api/v1/analysis/rca-mapping-candidates?project_id=…` (viewer; 409 where
  the project does not compute root-cause analyses) gathers the opportunities
  of the newest completed analysis of each of the 50 most recently analyzed
  runs: at most 200, by gain and then by the number of runs, each naming up to
  10 runs with their impact (those approval changes something in first) and the
  baseline, `browser_symptoms` and `enrich` their analysis was asked with. Analyses keep
  the evidence they froze, so pairs decided since, and every candidate of a
  dependency approved since, are left out. `other_ids` are the IDs a candidate
  has in other runs' reports, where an earlier version labeled the dependency
  otherwise; `apexctl rca mappings approve --candidate` takes those too. `analyses_unjudged` counts analyses
  with undecided mappings that do not say what they would do, because an older
  engine made them or they were cut short; analyzing those runs again lists
  them. `outdated` lists those of the 50 runs analyzed with other decisions
  about their dependencies than there are now, one having been made, turned
  round or deleted, and names the dependencies; a decision undone since, an
  approval said to change nothing in a run, or a rejection beside an approval of
  the same dependency does not outdate it. What decisions a run was analyzed with
  is read from its own frozen evidence; when that is gone, as for an imported
  analysis, nothing is said of it being outdated, and its candidates still stand.
- **Deciding.** The run report's Root cause panel (**Dependency mappings**, and
  **Review mapping** on a hypothesis) and Settings › Workspaces › Root-cause
  mappings (project administrators) list the candidates, those of one
  dependency together, and the decisions made. Approving or rejecting revises
  the pair's decision, or makes its first, and offers the outdated runs for
  analysis again as they were asked before; so does deleting it. **Review mapping** on a run too old
  for the candidates offers the mapping from that run's own analysis (an
  analysis response carries its `request`). `apexctl rca mappings` and the MCP
  `rca_mapping_*` tools decide in the same way and name the outdated runs, but do not
  analyze them again. `apexctl rca analyze` does, when it is given what the run was
  asked for before: `--enrich`, `--baseline-id` and `--browser-symptoms`.
- **Freezing.** An evidence revision freezes the project's decisions and
  their digest, which is the analysis's `mapping` input. A decision changed
  after the latest revision makes the next POST capture a new one, so the
  same request is a new analysis.
- **Membership.** A request row names at most its innermost transaction, and
  no row names the transaction around another. Both are read from time: a
  transaction's row is archived after everything its VUser did during it, so
  it takes the unnamed requests and the transactions that VUser finished
  within it (a callback's only from its own dispatch). When rows name no VUser
  or pass the bound of 500,000 remembered ones, membership is incomplete
  (`call_membership_incomplete`) and no dependency is ruled out for a symptom.
- **Cycles** among used `calls` edges are found (Tarjan) and listed under
  `graph.cycles`; they are allowed.
- **Bounds.** The graph keeps 5,000 nodes and 20,000 edges (the run's own
  nodes first, explicit edges before provider and inferred ones) and at most
  1 MiB; a run contributes at most 20,000 distinct calls and 1,000 observed
  entities and infrastructure nodes per source (`graph_truncated`,
  `graph_evidence_cut`). One provider or imported series names at most 32
  entities, pods and nodes; how many series measured more is said too
  (`graph_truncated`), for a cause among the others may be ranked as unconnected.
  The bundle drops unused edges first.

## Root-cause hypotheses and capacity

Hypotheses (`pkg/rca/hypotheses.go`, signatures `signatures.v10` in
`pkg/rca/signatures/`, one file each) explain symptoms: rising latency (including LLM `ttft` and `tpot`), rising
errors, or falling throughput, on a transaction or action series, and a mobile
device's launch and screen times.

- **Metric semantics.** What a monitored or imported metric measures (kind,
  the way it worsens, bound, unit, role) is resolved when the run is analyzed,
  first match first:
  1. the project's `rca_metric_kind` decision for the source and metric;
  2. the metric's declaration in `pkg/metricsemantics`, the one table of every
     metric the packs, presets, readiness contracts and collectors ship and of
     common ones besides. A shipped Prometheus query ID counts only while the
     frozen expression still reads the metric it was shipped with. Otherwise
     the expression's one base metric is looked up through `sum`, `avg`, `min`,
     `max`, `rate`, `irate`, `increase` and multiplication or division by a
     positive constant; a ratio or `1 - x` can turn a metric around, so none
     is looked up through it. When the followed metric and the query ID
     disagree, the metric wins. A shipped query keeps its limit only while it gives one
     thing's share on the scale it was shipped with: several added up have
     none. A shipped query edited into another ratio is
     read by the way its value now moves with the metric it was shipped with:
     turned around (a free share, a miss ratio), it worsens the other way and
     has no bound; where the expression does not say, only its name is read. Dynatrace selectors are looked up by metric key, and a
     collector's metrics by its pack: its own names, or Prometheus,
     OpenTelemetry, CloudWatch or Azure Monitor names. A label can say which
     part of a metric a series is (`mode="idle"`, `state="free"` or
     `system.memory.state="free"`, a node's `condition="Ready"` with
     `status!="true"`), by the query's matchers or the series' own labels.
     Imported metrics are looked up by their name and labels, and one with a
     cloud's name has the cloud's limit only when the dataset states its unit;
  3. the keywords in its name (next item), listed as
     `metric_semantics_keyword_only`;
  4. nothing: the series is shown and is evidence of no kind.

  A metric declared as measuring none of the kinds (a memory limit, a core
  count, a GPU's frame buffer) stops there and is never read by its name. A
  declared or decided latency, error or throughput metric restates a symptom
  and is never a cause. An anomaly keeps the direction the metric moved; only
  the evidence reads it as better or worse. A bound survives `avg`, `min` and
  `max`, is scaled with its metric, and is dropped where units disagree.
- **State evidence.** A pool that was full from the
  first request on never changes, so what stayed near its limit is judged apart
  from changes and listed in `state_evidence` (at most 200, those a hypothesis
  rests on first, then the nearest their limit; `state_evidence_truncated`).
  Each series of a kind with a limit is judged by itself at each load, over at
  least 5 usable buckets. Its limit is the metric's declared bound, an
  operator's, or what the metric that measures it read within two buckets (a
  pool's size, a container's or JVM's memory limit), from the same source and
  with no other labels, so one that autoscaling moves is followed. A measure
  of what is left counts as the rest of the whole. Some measures have no limit
  of their own: idle pooled connections (a pool may still grow), one busy state
  of a CPU, a sum of shares, and a limit that only says there is none (zero or
  less, or the largest number its type holds). The room of a value that stands
  for several pods or hosts (their average, or the best of them) is not each
  one's, so it counts for nothing. That goes for a Dynatrace selector with
  `splitBy` or `merge` whose series names no host, process or pod, and for a
  CloudWatch or Azure Monitor average that is not known to be of one instance: a
  CloudWatch point names its `InstanceId`, `DBInstanceIdentifier` or `CacheNodeId`,
  and one an older collector sent does not; an Azure virtual machine is one, a
  scale set or a plan is not. A host, process or pod has one processor time and one
  memory, but several disks, pools, devices and breakers, so an average of those is
  one thing's only when the series also names the disk or pool. A decision that an
  operator made about the metric changes none of this.
  - `saturated`: at least 80% of the buckets are at or above 90% of the limit
    (CPU 85%, pool and KV cache 95%, CPU throttled periods 50%).
    `headroom`: at most 20% of them are above 70% (throttling 10%, a breaker or
    node condition 5%). Otherwise `near`. `throughout` says it was saturated at
    every load judged.
  - A breached latency, error or throughput target without a change is
    explained by a cause whose evidence was saturated at every load it held at
    (for `load_dependent`, the loads past the target's threshold where the
    series measures what that is of, else those nearer its worst; for
    throughput that was too low, the loads at which it had stopped growing in
    step with the load), contradicted when all
    of it had headroom, and unjudged otherwise. Its weight is 0.6, halved when
    unconnected, times 1 plus how far it is between the threshold and the
    limit. Nothing shows an order, so confidence is at most medium, and low
    when it is unconnected, covers less than 90% of the symptom's steady time,
    was saturated at the loads without the breach too, is memory (which
    caches and heaps fill in health), or the breach was `not_judged`.
  - A change is never explained by what was the same before it. Beside a cause
    that changed, a saturated resource adds 0.3 on the same terms, without
    raising its confidence. One that was near its limit throughout is not
    counted against a cause for staying flat; one with headroom is, and one
    whose limit is not known is, less.
  - A resource whose limit is not known gives `state_bound_unknown`; an
    `rca_metric_kind` decision with a bound settles it. CPU in cores or a pool
    summed over pods has none.
  - A hypothesis names what it rests on in `states`, and the target it explains
    in `symptoms`; reports print both.
- **Load response.** How each symptom and cause answered the load as the run
  ramped up (`load_response`, `pkg/rca/loadresponse.go`; at most 200, what ran
  out or bends first; `load_response_truncated`, which also says when `capacity`
  or `littles_law` was cut to 200).
  - One function, `FitLoadResponse`, finds a knee for the engine, the run
    report's scalability curve and the capacity sweep. It compares one line
    with two that join at a load, by squared error weighted by each median's
    standard error (never less than 3% of the value). The report's throughput
    is weighted by how many transactions it counted, and the sweep's p95 by its
    results and how far its p99 is above it. There is a knee when the
    second slope is at least three times the first (for throughput, at most a
    third of it), the highest load is away from what the loads before predict
    by more than the unit's floor and 10%, and the squared error falls by at
    least 6.6. At most about three straight series in two hundred pass all of that by
    chance; bends are not among the changes that false-discovery control tests.
    It takes 4 different loads. It is `strong` with 5 or more when
    leaving out any one moves it by at most one load, and `adequate` otherwise.
  - The loads are those up to the run's peak, in one unit: VUsers, or the
    arrival rate when VUsers do not tell the loads apart. Each needs 5 usable
    buckets. A run that held two or three loads, or whose loads share no unit,
    gives `load_levels_insufficient`.
  - `class` is `flat`, `expected_with_load`, `bends` or `reaches_bound` (it was
    saturated from `bound_at_load` on, on the way up, and not at a lower load). What only grew
    with the load explains nothing.
  - A bend is an anomaly of scope `level`: it begins with the first degraded
    load, and its effect is how far the highest load is from what the loads
    before the bend predict.
  - `capacity_limit` explains a symptom's bend by the resources that reached
    their limit or bend at the same load or the one before: those at their
    limit first, then the nearest, then by series ID, and last what is doubted, such
    as memory (5 are named, and only those decide the confidence). Resources
    connected to the symptom decide when any was fitted. The load moves both,
    so confidence is at most medium, and low when nothing connects them, the
    resource is memory, or the symptom also changed while that load was held.
    A resource at its limit at every load neither explains the bend nor speaks
    against it. With no such resource only the knee is reported.
- **What changed.** With a comparable baseline, the assessment lists what
  differs in how the two runs were set up (`changes`, `pkg/api/rca_changes.go`;
  at most 64, `run_changes_truncated`), the likeliest cause first: `script`,
  `app_build`, `build`, `release`, `environment`, `runtime_setting`, `pacing`,
  `workload`, `data`, `generators`.
  - A runtime setting is named by its path; its values are never stored or
    printed. What each group applies is compared, the scenario's settings with
    the group's own over them, so a setting that only moved between the two, or
    that every group overrides, did not change. Pacing, parameters and the rows of a data pool are named the same
    way. Secrets are masked in archives, so a changed secret is not found.
  - A script's flow (its steps, `flow_digest`) is recorded apart from its
    settings, parameters and data, so changing those is not a script change.
    When only the whole script's digest differs, the change is `uncertain`.
  - `build` is the commit of the CI job that started the run (a pull request's
    head), 12 characters of it, and `environment` that job's. They are archived
    when the run starts, without the repository's name. Reports say the build
    changed and leave the commit to the dashboard: an analysis's own response
    has it in `view.changes_with_build`, and `view.changes` is what reports
    print. Of the application under
    test only a mobile app's build is recorded (`app_build`).
  - `app_build` compares what the device sessions of a group opened
    (`pkg/api/rca_device_baseline.go`), joined on the group and the app's id. An
    app that no session opened is left out. The digests of their files decide
    first, whatever app ids the sessions reported: the same file is the same build,
    and another file is another. Where a file has none, the same upload at a device
    cloud is the same build, and another version or build is another. An equal
    version alone does not make them the same build, as nightly and TestFlight
    builds keep theirs: that is not known (`app_build_unknown`). An installed iOS app
    is known only by what the script declares, so declare its build too, and change
    it whenever the installed app is updated: the script's word that two builds are
    the same is taken, but the analysis then says that no device or file confirmed
    it (`app_build_unknown`). The change
    names both values. It is `uncertain`, so its hypothesis is `low` at most,
    when a version comes only from the script (`declared`, `unknown`) or when a
    run's list of builds may miss one (`device_apps_incomplete`). When the
    builds of both runs are not known it is `unrecorded` (`app_build_unknown`).
    The app setting is not part of what the settings and scripts are compared
    by, nor listed among the settings that changed, so runs of two builds stay comparable. An app named in the Appium
    capabilities is part of the script: the baseline is then `partial`
    (`script_changed`) and an uncertain `script` change is listed beside the
    build's.
  - A group that ran on other models, or other major versions of their system,
    has a `workload` change with the subject `devices`, for that alone can move
    its times. It is `uncertain` when a device did not report its model. A device
    that reports none, as an iPad on your own Appium server, is known by its tag:
    the same one is no change, also after a minor update of its system. A session whose model
    became known only later counts once, with its model.
  - The network conditions of the web runtime settings shape the load
    generators' own HTTP and browser traffic, not a phone's link. For an Appium
    group a difference in them is listed as `context`, last, and no hypothesis
    names it or is less sure because of it.
  - `workload` is a group added, removed or renamed, and what a comparable
    workload may still differ in: each group's VUsers, duration, ramps, start
    offset, initialization, load stages and generator placement, and the run's
    traffic profile and the rate or VUsers its goal drives. A profile is
    compared by its targets over time, not by when or from what it was derived,
    and placement without what is to happen when a generator or controller is
    lost. Placement is compared by where each group's load may go, so a run's
    placement that every group overrides did not change. A group's is the run's
    unless it has its own; `auto` is its own, so a group set to it under a run
    pinned to a pool, hosts or regions has moved. A group on dedicated Java
    hosts stays in the run's pool, and has not. Whether the run shares its
    generators holds for every group.
  - A generator that did not answer when the inventory was taken has no size on
    record, so `generators` is then `unrecorded`, not changed.
  - A data pool whose rows were written again is `uncertain`: a run records the
    revision of its rows, which loading the same data anew changes too.
  - What only one of the runs recorded is `unrecorded`, last in the list, and
    never a cause. That includes every such field of older runs.
  - `change_introduced` explains the symptoms that differ from the baseline
    and that nothing in the run explains. All of them get one hypothesis. It
    is medium when exactly one thing changed and a rolling baseline shows the
    shift, and low otherwise, as it is for a symptom that only other load groups
    than the changed one ran (named in its limitations when the hypothesis is surer
    for another). Data pool rows known only to have been loaded again do not count
    beside a change that is certain. A shift from the rolling baseline that the newest
    run already had, at least half of it, came before these changes and is not
    explained by them. When the budget ran out before the hypotheses were
    judged, the changes are listed and explain nothing.
- **Metric decisions.** An editor makes one in the run report's Root cause
  panel (**What metrics measure**), in Settings › Workspaces › Root-cause
  mappings or with `apexctl rca metric-kinds`; each revises the metric's
  decision when it has one. It is an `rca_metric_kind` definition at `/api/v1/analysis/rca-metric-kinds?project_id=…` (GET, POST;
  GET, PUT and DELETE by ID; viewer to read; available where the project
  computes root-cause analyses) with `{source_id, metric, kind, polarity?,
  bound?, unit?}`. `source_id` is the monitor source, or an imported dataset's
  source, and `metric` its metric's (for Prometheus, its query's) name. `kind`
  is one of the evidence kinds or `none`; `polarity` is `higher_is_worse` or
  `lower_is_worse` and defaults to the kind's own. A count of
  replicas, ready or wanted, takes no other than its own, for more and fewer of them are
  each evidence of a cause of their own: another is refused, and one saved before that
  was so is not applied, which the analysis says (`metric_semantics_polarity_unused`).
  A decision that confirms the
  kind and polarity a metric is declared with and gives no bound keeps its
  declared limit, and none stops a metric from being another's limit. `bound` is in
  `unit`, or without one in the metric's own. When `unit` is not the unit the metric
  is reported in, the bound is not used, a declared limit stays, and the analysis
  says so (`metric_semantics_bound_unit`). A metric reported without a unit takes
  the bound as given. Decisions are revisioned
  and have their own allowance of 1,000 per project. They are frozen into the
  evidence revision with their digest, the analysis's `metric_kinds` input, so
  a changed decision makes a new analysis. A metric has one decision, and a
  second is refused with 409. Of two saved before that was so, the one with the
  lowest ID applies (`metric_semantics_override_conflict`). A decision that no
  series of the run matched is named with its source and metric
  (`metric_semantics_decision_unmatched`), and so is that it names the ID of a
  Prometheus query rather than the query's name. A decision saved under such an ID
  before the form offered names has no effect: enter it again under the name, and
  delete the old one.
- **Evidence kinds.** A metric nothing declares is classified by keywords in
  its name (`signatures.Classify`), written with underscores or camel case,
  singular or plural. A measure of what is left (available, free, idle,
  remaining, headroom) worsens as it falls, so for CPU, memory, pool, GPU,
  KV cache and rate-limit evidence its fall supports the signature. Some declared
  metrics run low, or grow, in health, so they are detail and never a cause: free
  memory and memory in use with the page cache counted in (what is available, and
  the working set, are the causes), also as a share in a query of your own that does
  not take the page cache out or reads nothing but the page cache, and the CPU credits a burstable instance has
  left. The page cache itself is evidence of nothing, and so is a count of
  unavailable replicas: measure those ready and those wanted. CPU
  throttling is a kind of its own (`cpu_throttle`), apart from CPU, a memory or
  buffer pool is memory, a GPU's
  memory is never the host's, and replication lag is not consumer lag. The
  kinds are CPU, CPU throttling, memory, GC, pool, threads and work waiting for
  one (`threads`, `thread_queue`), a disk's busy time and queue (`disk_busy`,
  `disk_queue`), packets dropped or sent again (`net_loss`), a cache's hit
  ratio (`cache_hit`, worse as it falls; a count of hits is none), a
  database's statement time and replication lag (`db_query_time`,
  `db_replication_lag`; a broker's replicas are neither), an open circuit
  breaker (`breaker_open`), a node under pressure or not ready
  (`node_condition`), pods evicted (`eviction`), replicas wanted and ready
  (`replicas_desired`, `replicas_ready`), deployments (`deploy_event`), consumer
  lag,
  rebalances, dead letters, retries, scaling (other replica counts, restarts, OOM kills,
  cold starts), database wait, LLM inference signals (KV cache usage, GPU compute/tensor/HBM utilization, inference queue depth/time, KV-cache preemption, rate-limit throttling), app crashes (`app_crash`: crash,
  crashes, crashed, ANR, not responding; after scaling, so a pod's restarts
  stay scaling), and the queue depth, arrival rate and
  residence time Little's law reads. An inference server's prefill and decode
  time (`inference_phase_time`: which half of a slow request grew) and a GPU's
  temperature and power (`gpu_thermal`) are detail: shown beside the evidence,
  never a cause. When either half rose in a symptom's window, a
  `kv_cache_saturation`, `gpu_compute_saturation` or `inference_queueing`
  hypothesis for it cites the rise and says which half grew (and that the other
  did not, when it was judged and stayed flat); `gpu_compute_saturation` also
  cites the GPU's temperature and power. Neither changes a score or a
  confidence. Only the run's own device crash series
  are `app_crash` evidence (they count as measured, like dependency series);
  a monitor series the classifier calls a crash count is never evidence for
  `device_app_crash`. The run's own dependency
  series are `downstream_latency` (server time), `downstream_errors` (error
  rate), `payload_size` (response bytes), DNS, connect and TLS evidence, and
  retries and rate-limit evidence beside any provider's.
- **Window and path.** For each symptom (a `level` one is judged by its load
  instead, see Load response), the anomalies of the same scope that
  began within five minutes before its onset and before its end are
  candidates. The graph is walked from the symptom's transaction or action
  through used `calls`, `runs_on`, `contains`, `maps_to`, `measured_by` and `shares_infrastructure`
  edges (eight hops at most), and from every symptom to the load generators; evidence on a reached node, or on one of its
  aliases, is connected. The walk uses the whole graph, before its size
  limits. Once the run recorded which dependencies the
  symptom calls (itself or through the transactions inside it), the server
  time, errors, response size, retries and
  throttling of any other dependency are not evidence for it. A dependency it
  calls that was not measured keeps the others' silence from contradicting a
  cause, and is named as a limitation.
  How much of the symptom a dependency's change can account for limits its
  confidence: with the calling step's share of the change known, under 5% is
  no support and under a quarter is at most `low`; without it, the
  dependency's change over an assumed five calls is judged the same way (its
  points of failures for an error symptom). For throughput, a slower dependency
  is held against how much longer the same transaction took meanwhile; without a
  rise of that it is at most `medium`, as failures behind a slowdown or lost
  throughput are unless the steps show the time they cost. A
  dependency other transactions also call (one around the symptom only when it
  calls it for itself), whose change this one's steps do
  not confirm, is at most `medium`. Only series detection judged in the symptom's scope
  count as measured: a series it cut, excluded or could not baseline says
  nothing by staying quiet. An indicator "stayed within its baseline" only if
  it was judged through at least 90% of the symptom's window (from 5 minutes before the
  onset, or from the end of its own baseline when that is at least 2.5 minutes before the
  onset, as when the symptom began early in the run or soon after a load step, if it
  was measured from 5 minutes before the onset on all the same), was judged as closely
  up to 5 minutes after the onset by itself, however long the symptom lasted (one missed
  poll there is allowed), and did not move
  in either direction in the 15 minutes before it; otherwise the reason says
  it moved earlier, moved the other way or was not judged, and whether that is because
  what is usual for it was still being learned. A report's charts use the same rule. Every signature's
  verdict for each symptom is kept in the assessment (`verdicts`, at most 50
  symptoms; `signature_verdicts_truncated`). A contradicted verdict's
  `contradiction` is `connected` when every kind of evidence the cause could show
  by was judged on something connected to the symptom and speaks against it (it
  stayed flat with its limit known, moved the other way, too early or only after the
  symptom, or kept its headroom), when the symptom's own time went elsewhere, or
  when the generators were healthy. It is `weak` otherwise: a flat memory says
  nothing of a CPU that was not measured or judged there, and the `reasons` say
  which was not. A capacity limit is never more than `weak`, for no run measures
  everything that can run out. Engine v17 added it; no conclusion changed.
- **Impact.** `impact` on a hypothesis (`pkg/rca/impact.go`, engine v17) is the
  size, the reach and the SLA consequence of what it explains. It says nothing of
  how sure the hypothesis is, and ranking does not read it.
  - *Size.* `before` and `after` are the `reference_median` and `observed_median`
    every anomaly now has (means for a rate or mean of counted requests, the
    percentile a tail is of, the prediction and the highest load for a `level`
    change; bursts of events have none) for `symptom`, the `confidence_symptom`.
    `change_pct` is absent when it began at zero, for a rate in percent, whose
    change is in points, and for a dispersion, whose middle did not move. A
    `load` scope is against the baseline run, and the text says so.
  - *SLA.* `sla` is one breached target of any symptom: a failed one before a
    warning, one surely the symptom's before another group's (`ambiguous`), one
    of the primary symptom's, then the furthest past its threshold
    (`overshoot`, and `overshoot_pct` except for a limit in percent).
  - *Reach.* `reach` divides the run's transactions into `affected`, `unaffected`,
    `unjudged` and `otherwise` (changed or in breach meanwhile, without the
    hypothesis explaining it), each a count and at most ten names. Unaffected
    means judged in the same scope, on the same metrics, through at least 90% of
    the span, without a change; for a breach that held throughout, it means the
    transaction's own limits were kept. `share_pct` is the affected ones' part of
    what completed in the span, by their throughput series, where throughput that
    fell counts as what it was for as long as it was down; it is absent when one's throughput is not known.
    A run that authored no transactions is counted by its actions, not the
    automatic transactions around them, and an automatic per-request transaction
    is not counted beside the script's own. A symptom only a mobile device has
    (its app's response time) reaches no transactions; `devices` names those
    whose measurements changed or that missed the SLA.
  - *Severity.* `critical` when an SLA that fails the run was breached and at
    least half of what the run did was affected, `major` when one was breached
    (also when the share is not known), `minor` for a warning limit, another
    group's limit, or a material change (10% of what it was, one point for a rate
    in percent, or any from zero), and `info` otherwise. An invalid run caps it at
    `minor` (`severity_capped`).

  The reach is a stage of its own, linear in the throughput series' points for each of at most
  `MaxHypotheses`; when the budget ran out it is listed as `stage_skipped`, and
  the size, the SLA and the severity are still told. An assessment from before
  has no `impact`: its severity is derived on read from its anomalies and targets,
  so it is never `critical`. "No SLA was breached" is said only when the run
  breached none. When it breached one that nothing links to the hypothesis (or its
  analysis did not record the link, as before engine v11) the text says that.
  Changes that recovered in between are counted and their times added up, not told
  as one that lasted from the first to the last.
- **Disproof check.** `falsification_result` on a hypothesis (engine v17,
  `pkg/rca/signatures/falsification.go`) says what became of the check its
  `falsification` text names, for the `confidence_symptom`. It changes neither
  confidence nor rank, which weigh the same evidence.
  - `holds` ("Disproof check: what would disprove it was not seen"): evidence connected to the symptom moved as
    the cause would or stayed at its limit, and the symptom did not go on for over
    five minutes once all of it was back to normal; `references` are its anomalies
    and states.
  - `fails` ("met, as what would disprove it was seen"): every connected indicator that was measured stayed within its
    baseline, or had room, so what supports the hypothesis was measured on
    something else; `references` are the series that stayed. Also when the symptom
    outlasted, by over five minutes, the replicas an `autoscaling_lag` or a `replicas_lost` waited for or
    the queue of a `broker_backlog`, which drained and did not fill again.
  - `not_checked` ("not checked: …"): nothing connected measured it, it was not
    judged through the window, was at its limit all along or its limit is not known,
    or it moved too little, too early, too late or the other way, or was back to
    normal long before the symptom. An event is over at once, so how long it lasted
    says nothing. Evidence that
    nothing connects to the symptom never settles a check. Fourteen signatures,
    `cpu_throttling`, `deployment_change` and most device causes among them, ask for
    what one run cannot show (a higher limit, the previous version, a cool device),
    and are always this, with what would tell (`DisproofNeeds`).
  `thread_exhaustion` needs a count at its bound or work waiting for a thread, and
  `payload_growth` that the added bytes account for the added download time. How a
  check is judged is in the signature fingerprint. An analysis from before has no
  result, and shows the text alone.
- **Playbooks and next steps.** `pkg/rca/signatures/playbook.go` gives each
  signature checks (with the evidence kind and what they are made on), likely fixes
  and an owner. It is advice and no part of the fingerprint, so rewording it
  re-analyzes nothing. `pkg/api/rca_next_steps.go` turns it into `next_steps` on the
  report model's hypothesis, at most five: two checks that name the component,
  dependency, transaction, device or generator (a check made on something else, to
  compare it with that, holds `{it}` where the name goes), one that would connect its evidence
  (undecided mappings) or measure a competing cause (coverage guidance), then links,
  then fixes, of which one always has a place. A hypothesis whose disproof check was
  met is to be settled first and has no fixes. `next_actions` are the leading
  hypothesis's steps. Links are made for an analysis's own response, never stored
  and in no export: the hypothesis's window (`window_template`) and, for an entity
  its evidence measured, the connection's `entity_template`, when the run used one
  connection of that provider.
- **Causes over the run.** `causes` on the report model
  (`pkg/api/rca_causes.go`) is what became of each signature over all symptoms,
  computed on each read from the verdicts and hypotheses and not stored. `status`
  is the first of `supported`, `ruled_out` (a connected contradiction),
  `not_supported` (weak evidence only) and `not_measured` that any symptom gave;
  `reason` says for how many when they differ. Ruled-out causes are ordered by
  how strongly the evidence speaks against them, those not measured by the order
  of the coverage guidance, whose suggestions they carry as `measure_with`.
  Signatures that explain no symptom are only counted in `causes_summary`, which
  also says why there is no list: an analysis from before engine v10, a skipped
  stage, a trimmed assessment or a run without a symptom never reads as "nothing
  was ruled out". Assessments before engine v17 did not record the connection, so
  their contradicted causes are `not_supported`.
- **Coverage guidance.** `coverage_guidance` names what to connect for the
  signatures that lacked their evidence for every symptom they can explain.
  Those competing with a hypothesis come first, the best ranked's before the
  others'; then the device signatures that a symptom measured on a device lacked
  (the device that ran the step is the nearest place to look; at most three when
  other symptoms were measured elsewhere); then the rest, with messaging
  signatures last in a run that used no broker, as are those only the run's own
  requests, generators or devices can feed, and after those, in a run on iOS alone,
  what cannot be read there. At
  most 8 are listed (`coverage_guidance_truncated` names the rest). Inference signatures are
  left out unless something measured inference, and the device signatures unless
  the run drove devices. A kind some series measured is not missing, even when
  the series was too short to judge. Each entry has its `missing_kinds` (any one
  is enough, except for `autoscaling_lag`), a `text`, and up to 3
  `suggestions`, taken in turn from the missing kinds and for each in this
  order of `action`:
  1. `check_source`: a source of the run was asked for it, or its pack always
     reports it, and nothing usable came;
  2. `add_metric`: a preset, query, selector or metric a source of the run can
     add, or the provider's events it can collect;
  3. `add_pack`: a metric pack for the run's Prometheus connection, or another
     pack for its collector;
  4. `connect_source`: a source with another pack.

  `custom_metric` says that nothing shipped measures the kind (consumer
  rebalances) and asks for a query of your own with an `rca_metric_kind`
  decision; `run_evidence` says that the run measures it itself and recorded
  none. Suggestions come from the metric semantics table and the sources, with
  their queries, that the run's archive froze: a project source the run did not
  use is not known here. A provider asked for its events that answered without
  any is not a gap. One that refused some of them is (`check_source`, with what
  it answered), as is one whose poll failed whole with no later poll finishing
  its read of that window (a refused or pending one did not), and so are node conditions where a kubernetes source does not
  read the namespace `default`, which holds the events of nodes. The causes table shows them
  (`measure_with`), and the report model carries them as `coverage_guidance`. They
  are cut right after the coverage's source lists when an assessment is too
  large.
- **Ordering.** A cause precedes a symptom only when the symptom began later
  by more than both onsets' uncertainty; otherwise they are unordered, and a
  cause that began later by more than that contradicts, unless it is a separate
  cause beside one that began in time: another dependency, event or device, or a
  database, a pool or a workload that the graph does not relate to the first. That
  one is only noted. An onset within its
  uncertainty of a level's settle period is `load_coincident`.
- **The symptom's own requests.** All that the run's clients measured of a
  dependency (server time, error rate, DNS, connection and TLS time, response size,
  retries and throttling, and of messages the acknowledgement time, age, offset lag
  and redeliveries) is measured on the run's own requests, and so are a transaction's
  or an action's throttling (`throttle_rate`), the results of the transaction that
  made them, and the launch and screen times of the device that ran it.
  Where the graph connects the two they are one measurement read twice, on
  windows and in numbers of their own, so which seems to begin first is chance.
  Their order is unknown (`same_requests` in the chain), and neither a lag, a
  dose nor ending together counts for it. A dependency that changed only once the
  symptom was under way still counts as later. Such evidence is never `high`: it
  gives at most `medium`, whatever its share of the change, and however flat the
  other dependencies were. It is `low` when it is little of the symptom's change
  (as the symptom's steps measured, or by the size of the two), and when the
  dependency was last seen to be changed before the symptom began, by more than both
  onsets' uncertainty. The reasons then say how long before. A transaction is counted
  when it completes, so a long one can show a slow call only after the dependency was
  back: that too is `low`, and the transaction's steps, which are read over the
  symptom's windows, can rule it out. One that changed longer before the symptom than
  the lead margin (5 minutes) is no evidence.
  `locates_only` marks a hypothesis of a slow or failing dependency, a network
  phase or larger responses whose connected evidence is nothing else. Its reasons
  say that which came first is not known, and the narrative that the requests changed
  there and that the cause there is not known, unless its confidence is `low`: then it
  is not called a place. How much
  of the change is there is said only where it was measured. A dependency that nothing
  connects to the symptom, as when no calls were recorded, is measured apart, keeps its
  order and is `low`. What a provider measured of the dependency, or a broker of its
  queue, is measured apart: it keeps its order, its lag and the `high` they can give.
- **Order beyond the onsets** (`pkg/rca/temporal.go`). A cause polled every
  60 s must begin more than 70 s before a symptom on 10 s buckets for their
  onsets to tell. Where they do not, the two series are compared over all the
  run's steady levels, and each chain step's `temporal` says what that showed:
  - `lag`: how far the symptom's changes follow the cause's. Each load level's
    median is taken out first, and so is the change itself (its buckets are
    measured from their own median), so two series that only stepped with the
    load, or only once, share nothing: when the step came is what the onsets
    already say. What is left is ranked. The coarser series keeps its buckets
    and the finer one is averaged over their width at shifts of its own bucket,
    up to 5 minutes either way. The best shift needs a correlation of at least
    0.6 in the direction the two changes went, 8 independent pairs (pairs that
    repeat others in both series, as every turn of a cycle does, count for
    less), and three standard errors, since the best of many shifts is tried.
    What the two do again after every step of the load, as they warm up or
    settle, is measured by pairing each level of one with the other levels of
    the other, and taken off the correlation. The lag is every shift
    within 0.05 of the best, give or take half a step; one that reaches the
    furthest shift tried is not used. A snapshot's value may describe the time
    before it, so its lag may be half a bucket more, or half the window its
    query is a rate or an average over.
  - `order_basis` is `lag` when all of the lag is above both series' clock
    uncertainty, it fits what the onsets allow, and it holds for the whole of
    what the two share: the correlation stands without any quarter of the run,
    and the lag fits better than none both where the series rise and where they
    fall (what one side gains is at least 35% of what the other does). Episodes
    that begin together and end one after the other show no order. Clock
    uncertainty includes the offset measured between a collector's clock and the
    controller's; a clock that was never compared orders nothing by lag. The step
    then reads
    `precedes_by_lag`, and the cause counts as earlier for `high` confidence,
    if that same series is connected. Otherwise it is `unknown`.
  - `dose`: the rank correlation, at least 0.6 over 8 independent pairs, of how
    large the two were while both lasted. Load levels are not compared: the
    load moves both.
  - `co_recovered`: both ended, the cause at most 3 of the wider buckets and
    the clock uncertainty after the symptom and at most 5 minutes before it.

  A fault that comes and goes is judged by the episode at hand: where a series
  had changed again the same way by the time the symptom began, before it or too
  close to it to order, its earlier episodes that were over by then are no
  evidence for that symptom, so they do not make the cause come first. Nor is an
  episode that was seen to recover by then and that an earlier episode of the same
  symptom accounts for: the two overlapped, the symptom's did not begin first, and it
  ended with the cause's or later, or covered more than half of it. A brief early
  effect of a long cause does not. An episode that was over with neither still
  precedes: its effect may come later. So does one whose values stopped, or whose load
  level ended, while it was still changed: nothing shows that it was back.
  Detection can take several such episodes for one change, as one noisy bucket
  between them keeps it open. The change is then still compared by its episodes:
  the one under way when the symptom began, or the last before it, gives the
  onset that is compared (three buckets in a row near the baseline end an episode,
  three away from it begin the next, and so do three at once at least five times as far
  out as what the change had fallen back to). Where the buckets of the cause are too wide
  to show whether it was back between two episodes of the symptom, and it did not
  begin before the first, their order is unknown.
  Events are over at once and keep their own rule.

  A cause that began later than its symptom is never compared, nor are discrete
  events. At most 32 causes of a symptom, connected ones and then the strongest
  first, and 2,000 pairs in all are (`temporal_pairs_capped`). On synthetic
  60-minute runs a 60 s cause leading by 40 s earned the order in all of 200
  trials; causes that moved with or after the symptom did in none, and
  unrelated ones that wander slowly in at most one.
- **Signatures.** `resource_pressure`, `garbage_collection`,
  `pool_exhaustion`, `consumer_lag`, `rebalance`, `dead_letters`, `retries`,
  `cold_start`, `database_wait`, `network_phase`, `kv_cache_saturation`,
  `gpu_compute_saturation`, `inference_queueing`, `rate_limited`,
  `downstream_slowdown` (a dependency's server time rose; explains latency and
  throughput), `downstream_errors` (its error rate rose; explains errors,
  latency and throughput), `payload_growth` (its responses grew; explains
  latency and throughput; competes with `network_phase` and
  `downstream_slowdown`; falsified when the bytes per response are unchanged,
  or the time per byte rose instead: when the growth of the connected
  responses, applied to the time the symptom's own calls to those
  dependencies took to download before, gives less than half of the added
  download time, or when those calls account for little of the symptom's
  change, that counts against it by 0.5; when the download time cannot be
  divided between dependencies, or did not grow, it is at most `medium`),
  `provider_event` (see Provider events below), `load_generator` (see Load
  generators below), `broker_backlog` (see Message queues below) and
  `device_app_crash` (signatures.v4: a burst of a device's app crash or
  not-responding events in the symptom's window, from the lead margin before
  its onset to its end; each device series gives one observation per
  symptom, its strongest burst at or before the onset, else its strongest
  after it; a burst at or before the onset is full support, one only after
  it is weak support (0.3 of the weight, keeping its `follows` order, with
  the reason "it happened during a symptom already under way") rather than a
  contradiction, and all such support together, however many devices give
  it, adds at most one unordered observation's weight; a hypothesis whose
  evidence all began after the symptom's onset is `low` confidence;
  competes with `resource_pressure` and `network_phase`; falsified when the
  devices' events stay at zero through the window). Each names its required
  evidence kinds, the indicators that support it, its competitors and its
  falsification check. With none of its required kinds measured it lacks
  evidence, and one that cannot explain the symptom's kind is not
  applicable. Each indicator that moved the right way no later than the
  symptom adds weight: more for a strong anomaly, half when unconnected, 0.6
  when unordered, plus 0.25 for a lag that orders it, 0.1 for `dose` and 0.1 for
  `co_recovered`, up to the full weight. One that followed the symptom subtracts 0.5. When nothing
  supports the signature, each indicator measured on the path that stayed flat
  subtracts 1 (0.25 off the path). A signature is supported with any
  support and a positive score. Support counts once per entity, the strongest
  series standing for it, and each further entity adds half as much as the one
  before, so ten replicas do not outweigh one decisive series. A cold start scores higher when the symptom
  began at a load step.
- **Containers and hosts.** Each explains latency, errors and throughput.
  - `cpu_throttling`: a CPU limit held a container back. The same
    container's (or pod's) CPU, flat or up beside it, agrees; its CPU falling
    counts against it by 0.5, and another host's is not read. Throttled in
    under 10% of its periods as the symptom began, it is `low`. Competes
    with `resource_pressure`, for which throttling is no evidence; wrong if
    raising the CPU limit leaves latency unchanged.
  - `disk_io_saturation`: a disk's busy time or queue rose. A disk still idle
    half the time as the symptom began is `low` evidence. Competes with
    `slow_query` and `database_wait`; wrong if disk wait stays flat in the window.
  - `network_loss`: the target's hosts or pods dropped packets or sent TCP
    segments again. Competes with `network_phase` and `retries`; wrong if
    drops and retransmitted segments stay flat while the symptom holds.
    Flat connect and download times do not make it wrong: on a connection
    already open the wait for a lost segment is before the first byte.
  - `thread_exhaustion`: threads in use rose to at least 90% of their bound as
    the symptom began, or work waiting for one grew. Below that idle threads
    remained, which is a reason against it; a count without a declared or
    decided bound (a JVM's threads) gives `low` confidence at most. Competes
    with `pool_exhaustion` and `garbage_collection`; wrong if idle threads
    remained.

  CPU, memory, a pool, a GPU or a KV cache that rose but was still below 70% of a
  known limit as the symptom began is `low` evidence. Where a value is an average of
  several, one of which may have run out, its room is `medium` evidence for each cause
  here (a disk's idle time, a replica's lag and idle threads too) and rules none out.
  A host has several disks, a pod several containers with their own CPU and memory
  limits, and a model server several engines, so their average on one host or pod is
  still of several unless a label names the disk, the container or the engine. A busy
  time or throttling
  whose bound is not known is `medium` at most: how
  near it came is not known either. The Prometheus presets that measure them are `pod_cpu_throttled_percent`,
  `host_disk_busy_percent`, `host_disk_queue`, `host_tcp_retransmits`,
  `host_network_receive_drops`, `pod_network_receive_drops`,
  `tomcat_threads_busy_percent` and `executor_queued_tasks`.
- **Databases and caches.** All but `circuit_breaker` explain latency, errors
  and throughput.
  - `cache_miss_storm`: a cache's hit ratio fell. The change is judged against
    the smaller of its hits and its misses, so 99% falling to 97% is a
    trebling of the misses, not 2% of the hits. Competes with `slow_query`
    and `cold_start`; wrong if the backend call rate did not rise, which
    nothing measures for it: check it.
  - `slow_query`: a database's mean statement time rose. That time includes
    waiting, so the waits of the same database decide. When they rose too it
    costs 0.5. The most specific thing both series name says whether they are of
    one database: a pod, else a workload, else any other graph node, else, where
    neither names one, their source.
    - Different `cluster` or `environment` labels, under whatever key, are two
      databases. So are two pods, even of one workload, and two workloads.
    - A pod or a workload, by its labels or as a Dynatrace entity, is one
      database unless labels both series have name two measured things:
      `datname`, `schema`, `container`, a database's identifier, or `instance`
      with two hosts, as one exporter of several databases or a workload's
      replicas give. What only says who measured does not count: `job`,
      another port of one host, another host and port when `job` is not the
      same, and, for a pod, `node`.
    - Several databases may be on or behind a host, a cluster node, a service, a
      queue or any other provider entity, or in one source, so there any label
      that differs tells them apart, `instance`'s port too. Labels of a part
      (`mode`, `device`, `statistic`) never do.
    - A name several things have (`localhost`, a pod of two clusters, a pod's
      name without a namespace that was measured in several) counts only within
      one source and with no label that differs. A pod or a workload of two
      clusters is not such a name where both series have the same `cluster`.
    - Pods are compared by provider entity and by name, and are two where either
      differs. Where only one series has a namespace label the names alone are
      compared, unless pods of that name were measured in several namespaces.

    Waits that are not shown to be the same database's count as not measured.
    When they were not measured through the symptom's window, or only counted,
    the reasons say it cannot be told apart from `database_wait` and it is
    `medium` at most: a few long waits, or a lock held without a deadlock,
    leave a count of waits or deadlocks flat. For the same reason a flat count
    is no evidence against `database_wait`; a flat time is, unless another
    database's waits were only counted. Competes with
    `database_wait` and `disk_io_saturation`; wrong if statement time matches
    the baseline.
  - `replication_lag`: a database's replicas fell behind. Under a second
    behind as the symptom began is `low`. Competes with
    `slow_query` and `disk_io_saturation`; wrong if affected reads used the
    primary.
  - `circuit_breaker`: a breaker opened. It explains errors only. Competes with
    `retries` and `rate_limited`; wrong if calls still reached the dependency.

  Their presets are `redis_cache_hit_percent`, `postgres_statement_time_ms`,
  `mysql_statement_time_ms`, `mysql_row_lock_time` (the waits that tell a
  MySQL `slow_query` apart), `mysql_row_lock_waits` (their count), `postgres_replication_lag_seconds`,
  `mysql_replication_lag_seconds` and `circuit_breaker_open_percent`.
- **Mobile devices** (signatures.v9). Each explains latency, errors and
  throughput of what the device ran. The levels are starting values: no
  measurements of physical devices have confirmed them, and every hypothesis
  that rests on one says so.

  | Signature | Evidence | Level it must hold |
  | --- | --- | --- |
  | `device_resource_pressure` | `cpu_pct` rose | 70% of the whole device, and 15 points above what it was |
  | `device_memory_growth` | `mem_pss_mb` rose | 100 MiB, and a fifth, above what it was |
  | `device_thermal` | `battery_temp_c` rose | 40 °C, and 3 °C above what it was |
  | `device_ui_jank` | `janky_frames_pct` or `frame_p90_ms` rose | 10 points above what it was; or 32 ms, and 16 ms above what it was |
  | `device_harness_latency` | `hub_rtt_ms` rose, or `command_ms` where that was not measured | 50 ms, and a fifth, above what it was |

  One rule serves them all. What a metric was is its value just before that rise,
  never the run's start, so an app that had warmed up, or a device that was always
  over a level, needs a new rise of that size. A rise counts from when it first held its level
  for three buckets, not from when it left its baseline, so a level passed
  only after the symptom began speaks against the signature. A rise that never
  held the level, or was over before the symptom, is no support. One that had
  held it since before the five minutes a cause may lead by is `low`: it does
  not say why the symptom began when it did. `device_thermal` also needs the
  app's CPU share or its late frames to have risen on the same device, and is
  `medium` at most, as nothing measures that a device slowed itself down. Late
  frames that began with the symptom are `low`: they may be its effect.

  `device_harness_latency` blames the way to the devices, not the app, so it
  counts as little as `load_generator` does for what was measured of the system.
  It can only be the cause of a time that holds the way there. How sure it is
  follows from the first row that applies, where screen times are the devices'
  `ui_ms` and the times of the symptom's own steps that were timed to their screen;
  launches say nothing of other steps' screens:

  | The symptom | Round trip measured | Commands' time only |
  | --- | --- | --- |
  | is errors or throughput | `low` | `low` |
  | is a time the round trip was taken out of | `low` | as below |
  | screen times rose too | `low` | `low` |
  | screen times stayed in their band | `high` | `medium` |
  | they were not timed, or not judged | `medium` | `low` |

  An action's or a transaction's time has the trip taken out when at most 5% of
  its device steps still hold it. Where screens slowed too, what else explains them
  stays beside it. A round trip whose rise is small against the symptom's is `low`. A backend that
  slowed while the hub did not never names the hub; nor does a device farm that
  carries out commands slowly behind a hub that itself answers quickly, which
  the round trip does not show.
- **Nodes, scaling and deployments.** Each explains latency, errors and
  throughput, and all but `replicas_lost` also feed a symptom already under way: evidence that only
  began after the onset is weak support, as a device's crash is, and `low`.
  - `node_pressure`: a node reported memory, disk or process ID pressure or was
    not ready, or pods were evicted. Competes with `resource_pressure` and
    `cold_start`; wrong if affected pods ran on other nodes, which is checked only
    where the graph leads from the dependency to the node or pod itself, not only
    to the monitor source bound to it.
  - `autoscaling_lag`: the replicas a workload wanted rose, and over 10% of
    them were not ready as the symptom began (or as they were wanted, if
    later). It needs both counts of the same workload from the same source: an
    autoscaler's own wanted count names no workload, so it is not enough. All
    ready then is a reason against it. A symptom that lasted over five minutes
    more once they were ready costs it 0.5 and keeps it from `high`. Competes
    with `cpu_throttling` and `cold_start`; wrong if latency stayed high once
    replicas were ready. Ready replicas that rose are evidence of a `cold_start` too,
    as are restarts, kills and other replica counts that rose; replicas only wanted,
    or taken away, are not.
  - `replicas_lost`: the ready replicas of a workload fell, and over 10% of those
    wanted were missing as the symptom began. It says that they were missing, not
    why: rule out a rollout of a new version first, then look for replicas that
    failed or failed their readiness check. Where nearly all
    of those wanted were ready as the symptom began, that is a reason against it, whether
    the others were scaled in, were few or were ready again by then. So is that
    those that went were not wanted any more, or were replaced before it began.
    Where the wanted ones were not measured on the same workload by the same source, or
    what was measured does not show how many were wanted as the others went, it is at
    most `medium`, for fewer may have been wanted. A
    fall that only began after the symptom contradicts it: a slow service fails its
    checks too. A symptom that lasted over five minutes more once enough were ready
    costs it 0.5. Competes with `node_pressure` and `deployment_change`; wrong if
    the symptom went on once the replicas were ready again.
  - `deployment_change`: a provider's `deployment` event (Dynatrace, or a
    `kubernetes` source's rollout), or a measured
    Kubernetes rollout, on what the symptom depends on. An event on something
    else is only named in `provider_events_unconnected`. A deployment event is
    a cause of its own, so it no longer adds to another signature as other
    provider events do, and like them it says nothing of what else was
    measured (`insufficient_evidence` stays). Competes with `cold_start`; wrong
    if the previous version shows the same symptom.

  Their presets are `node_condition_pressure` and `node_condition_not_ready`
  (cluster-wide: they leave out the namespace), `pods_evicted`
  (a count, since a share of the pods rises as healthy ones are scaled away),
  `deployment_replicas_desired` with `deployment_replicas_available`, and
  `deployment_rollout_percent` (the part of the pods a Deployment has that are not
  of its newest version; a rollout that ends between two scrapes is not seen, nor
  one of the `Recreate` strategy, which removes every old pod first). A source
  saved with the earlier expression, which divided by the replicas wanted, keeps it
  until the query is replaced: it misses the rollout of a single replica.
- **Phase attribution.** A latency symptom (TTFT and TPOT included) on a
  business transaction also reads that
  transaction's time anatomy from the archive report: where its P95 tail's
  extra time goes against its median, and, with a comparable baseline, where
  its mean grew against the baseline's mean (the baseline comparison wins
  when both apply). It counts only with enough samples: a tail attribution
  the report could state (at least 40 instances, 3 joined above P95 and 10
  at or below P50, 80% joined), or at least 40 decomposed instances on each
  side of the baseline comparison with 80% join coverage; and only with a
  material change: at least 20 ms and a fifth of the reference mean. A phase
  grew when it carries at least 10 ms and a quarter of the change, and
  dominates at half. Growth in one of a signature's phases adds 0.5 to a
  signature its other evidence already supports (some support and a
  positive score after every other weight), so it never turns a
  contradicted signature into a hypothesis, and is cited as `time_anatomy`
  supporting evidence, with the transaction and numbers in the confidence
  reasons: download for `payload_growth`, connect for `network_phase` and `pool_exhaustion` (a client pool,
  SNAT or port exhaustion), `node_pressure` and `replicas_lost`, DNS and TLS for `network_phase`, connect, TLS, server and
  download for `network_loss` (on an open connection a lost segment delays the
  first byte), server for
  `resource_pressure`, `garbage_collection`, `database_wait`, `cold_start`,
  `pool_exhaustion`, `cpu_throttling`, `disk_io_saturation`,
  `thread_exhaustion`, `cache_miss_storm`, `slow_query`, `replication_lag`,
  `node_pressure`, `autoscaling_lag`, `replicas_lost` and `deployment_change`,
  and TLS for `resource_pressure` (handshake CPU) only
  when the baseline comparison shows more full handshakes (reuse down or TLS
  observed on more requests by 10 points or more). A change dominated by a
  phase a signature cannot explain (TLS counts for `resource_pressure` only
  with more handshakes) subtracts 0.5, even when a lesser phase it explains
  also grew, is cited as contradicting evidence and keeps the hypothesis
  from `high`. Error-rate and throughput symptoms do not read the anatomy.
  Attribution alone never
  supports a signature: it has no onset and no graph path. A change
  dominated by download that `payload_growth` does not explain (its responses
  must be connected and account for at least half of it) points at
  bandwidth, or at sizes that were not measured
  (`phase_transfer_unmodeled`), except on a transaction
  that streamed (its own TTFT or TPOT series has a valid point; the run-level interval-summary fallback does not count), whose tokens all
  arrive after the first byte: there download growth is neither a transfer
  problem nor evidence for or against any signature. Nor does it count against
  `payload_growth` when a material part of the download time is under the
  anatomy's folded "Other requests", which do not say whose it was. A run or comparable
  baseline whose report exceeds one of the report's own bounds is noted as
  `phase_attribution_unavailable` (the frozen archive decides it, so the
  assessment is reused). One whose report was not built within the evidence
  read time, or failed with any other error, is noted as
  `phase_attribution_interrupted`; like a wall-time budget cut, that
  assessment does not answer an identical request, which is analyzed
  again. Once three analyses could not build it, it is
  `phase_attribution_unavailable` and the assessment is reused. Either way the analysis goes on; only the caller's own
  cancellation stops it.
- **Kind of failure.** When one kind of failure carries at least half of an
  error symptom's added rate, it adds 0.5 to the signature that explains it,
  under the same rule as a phase (the signature is already supported):
  connection errors to `network_phase`, HTTP 429 (when the 429 responses
  themselves are that half) to `rate_limited`, HTTP 5xx
  to `downstream_errors`. The confidence reasons say so.
- **Load generators.** `load_generator` explains every service symptom by the
  run's own generators running short, and competes with every cause in the
  system. While it is supported, a cause that shows only in how long the generators' own
  requests took (a dependency's time, DNS, connecting, TLS) is `low`: a generator that is
  short of something makes every service look slow. A rise counts from 80% of its validity limit (68% CPU, 72% memory,
  64% of ports, 8% garbage collection, 8% steal, 8% throttling), or at 10
  packets per second dropped or sent again; one below that, or back to normal
  before the symptom began, is a reason against it. What counts is the use
  around the symptom's onset, not over the whole rise: a later saturation
  explains nothing, and a use that climbed for long counts from when it passed
  that level, however early it began to climb. The use must also have risen by a
  tenth of that level: a smaller rise is a reason against it, or `low` when the
  use is over its limit. Between that level and the limit, where validity still
  calls the generator healthy, it is at most `medium`. For an error symptom, refused
  requests are sized by the part they are of the added failures it began with
  (its first minute, or longer until 20 were added): a quarter or more allows
  `high`, less is `low`, and under 5% no cause. Where those
  failures were not told apart, or say only that the transaction failed, the
  refused share of all the run's requests cannot tell, and gives at most
  `medium`. For latency or throughput they are at most `medium`, and less for
  a small share. Confidence is `high` only
  when the run had one generator; with several, the results do not say which of
  them a symptom came through, so it is at most `medium`, as it is for packet
  counts, which are of the whole host and which the network can cause. A
  controller failover alone is `low`. It is falsified when generators without
  pressure show the same symptom. A `closed_model_slowdown` or
  `open_model_shortfall` seen during the symptom, which validity finds only
  while the generators are healthy, subtracts 0.5 and keeps it from `high`. An
  error symptom made mostly of `resource_limit` failures favours it by 0.5.
  When it is all that was judged and it does not hold, the outcome stays
  `insufficient_evidence`: healthy generators do not show what the system did.
  An auto-stop is a consequence of a symptom and the controller's route latency
  probe is not the generators', so neither is a cause.
- **Provider events.** `provider_event` explains every service symptom by a
  problem, alert, change other than a deployment, target down or burst of error logs on something the
  symptom depends on. It says that something happened, not what, so it is
  `medium` at most and never ranks as the cause behind a dependency. An event
  leads only when it started within the lead margin; one that began after the
  symptom is an effect and contradicts. Where a supported signature's connected
  evidence measures the same entity (or the dependency mapped to it), the event
  supports that signature: it adds 0.5 to its score, never to its confidence,
  is cited with it, and makes no competing hypothesis. Events that nothing in
  the graph connects to the symptom support nothing and are named in
  `provider_events_unconnected`. A provider that recorded no event says nothing
  of what else was measured, so it does not turn `insufficient_evidence` into
  `no_supported_hypothesis`.
- **Message queues.** `broker_backlog` explains latency and throughput by a
  queue whose depth grew. Consumer lag, the arrival rate and how long the broker's
  messages waited only add to it: with
  no growing depth they support nothing, though lag alone still supports
  `consumer_lag`. A depth is evidence only when its series names a queue, never
  a disk's or a thread pool's, and one that drained before the symptom began is
  a reason against it. It competes with `consumer_lag`, `rebalance` and
  `dead_letters`, and is falsified when the depth drains or stays flat while the
  symptom holds. A queue's state is shared by all of its clients, so its size
  is not weighed against the symptom's own calls; the clients' acknowledgement
  time and message age are, like any dependency's. Where a queue's maximum depth
  is known (IBM MQ), a hypothesis also says when the queue was at 90% of it or
  more, as a full queue refuses more messages.
- **New connections.** A `network_phase` hypothesis also cites the
  `new_connection_rate` of the dependencies behind it when it rose in the
  symptom's window. It adds no weight and supports nothing alone.
- **Measured confidence.** The confidence words come from rules, and how often
  each is right has not been measured, for no evaluation corpus exists yet. An
  assessment with a `high` or `medium` hypothesis says so
  (`confidence_uncalibrated`); `low` claims nothing that needs it. The engine
  reads an embedded model, `pkg/rca/confidence_model.json`, which is `null` until
  one is fitted to the corpus. With one, `probability` is how likely a leading
  hypothesis of its score is right (a logistic curve, of the score before it is
  halved for following from another). Only the first hypothesis has it, for the
  trials measure no other. `confidence_model` gives the model,
  its trials, and the least probability and held-out precision of each word. The
  panel and every Engineer export then say the first hypothesis's probability and "How
  confidence was measured", with a word fewer than 10 held-out trials had as not
  measured; without a model they show neither. The
  model only lowers a word; the rules and the validity caps stay as ceilings,
  and what comes from what is still decided by the evidence. A model records the
  scoring fingerprint it was fitted to (`rca.Params.ConfidenceFingerprint`: the
  engine version without the model, and the archive adapter's). On any other it is not used, and
  `confidence_model_stale` says so.
  `apexctl rca confidence fit` makes the file from a corpus that meets its
  minimums ([how](qa/rca-eval/README.md#fitting-the-confidence-model)).
- **Hypotheses** carry the symptoms they explain (one cause behind several
  symptoms, or seen both over time and against the baseline, is one
  hypothesis: the same signature on the same evidence series, connected to each
  of them), score, rank,
  chain of onsets, the supporting
  and contradicting evidence, the other supported signatures for the same
  symptoms, the falsification check, limitations naming competitors that
  could not be judged, the graph nodes the supporting evidence measured, and
  the `path` through the graph from a symptom to the strongest connected
  evidence (transaction, action, dependency and whatever lies behind it).
  A cause measured on the symptom's own node has a path of that one node; an
  empty path means nothing connects it, and the reasons say why: no graph
  path, no recorded call, or calls the archive cannot place.
  Confidence is `high` when one supporting series is both connected and
  preceding, and nothing contradicts, which evidence of the symptom's own requests
  never is (**The symptom's own requests**); `medium` when connected; `low` otherwise, with the reasons. Validity caps
  it where the symptom, with its onset's uncertainty, overlaps a stretch that
  was invalid (`low`) or suspect (`medium`), read from every such stretch and
  not only the 200 windows published: a generator busy in minute 2 says nothing
  of a symptom in minute 20. What holds for the whole run (missing generator
  statistics or evidence, exhausted test data, shared data that throttled) caps
  every hypothesis. A generator's own trouble never caps `load_generator`.
  `confidence_cap` gives the reason and the window, and
  `validity_caps_confidence` says that some were capped. They are ranked by
  confidence, then those not in doubt for a generator's trouble first, then the
  confidence their evidence alone earned, then score, then `explains_pct`,
  then whether they explain a breached target, then the number of
  symptoms explained. A supported cause that
  lies behind a slow or failing dependency and explains one of the same
  symptoms then ranks just above that dependency's own hypothesis, because it
  says why the dependency slowed. The two are one fault only when that cause's
  evidence earned no less confidence and it lies behind every dependency the
  other names. The best 100 are kept.
- **What is one cause.** A symptom's connected evidence identifies its cause, so
  two databases that wait behind different transactions are two hypotheses. So are
  two behind one transaction, and two pools or two slow or failing dependencies of
  it, unless the graph relates them (one behind the other): each is judged by
  itself, and the signature's verdict names the surest. When more than four
  changed (`MaxCausesApart`), or one would not be supported alone, they stay one
  hypothesis.
  Evidence connected to one symptom and not to another says nothing certain of
  the other, so the two never share a hypothesis or its confidence. Where a
  connected cause of at least `medium` confidence (other than one that only
  names a slow or failing dependency) explains the other symptom, the
  unconnected evidence is no hypothesis for it: its verdict stays, without a
  `hypothesis_id`. Otherwise it is a `low` hypothesis of its own.
  Hypotheses of one signature that overlap in time and share at least half of
  their series (of all that either has, `ClusterOverlap`) are one: the best
  ranked stays, takes in what the others explain, and lists them as `variants`.
  `confidence_symptom` is the symptom a hypothesis's confidence and reasons are
  for, as the evidence may earn less for its others (a thin percentile, or a
  symptom in a suspect window): the most confident one, then one that validity
  does not cap, then the highest scored. Of the episodes of one symptom that give
  the same confidence it is the first, as that is when the symptom began. The narrative's headline names it,
  and only counts the symptoms of an older analysis that lacks it and has several.
- **What follows from what.** A signature declares those it leads to:
  `database_wait` to `pool_exhaustion` to `retries`, `rebalance` to
  `consumer_lag`, `kv_cache_saturation` and `gpu_compute_saturation` to
  `inference_queueing`, `garbage_collection` to `resource_pressure`, and
  `node_pressure` and `deployment_change` to `replicas_lost`. A
  hypothesis follows from another (`secondary_to`) when its signature is one of
  those, they explain a symptom in common, and before each of its changes began
  a change behind the other (before each of a variant's, too), on the same thing or on one that lies behind or in
  front of it in the graph. Which came first is read from the onsets, or from
  the lag through the run where those do not say. The earlier one must still
  have been under way, or have begun at most 5 minutes before, and its evidence
  must earn no less confidence. Only the graph's direction counts: two things on
  one host are not related by that. A `leads_to` step in the chain shows the two
  changes. The hypothesis keeps its confidence, has its score halved
  (`SecondaryFactor`), and ranks directly after the one it follows from.
  When the order, or how the two are related, is not settled, or the earlier
  one's evidence is the weaker, `possible_upstream` names it and nothing else
  changes. Resources that stayed near a limit have no onset, so they never
  settle an order. A chain has at most 4 links; what lies further is a fault of
  its own (`chain_truncated`).
- **Faults.** `faults` groups the hypotheses: a `root` that follows from none,
  its `members` and the `symptoms` they explain. A slow or failing dependency's
  hypothesis belongs to the fault of the best ranked cause found behind it.
  Several faults that explain one symptom compete, and a hypothesis's
  `competing` leaves out its own fault's members. `unexplained_symptoms` are the
  breached targets and then the anomalies no hypothesis explains, the largest
  first, at most 100 (`unexplained_symptoms_truncated`).
- **Share of the added time.** `explains_pct` is how much of the time added to
  `explains_symptom` ([attribution](#root-cause-onset-detection)) was spent in
  calls to the dependencies the hypothesis is about (`explains_where`), in the
  phases its signature slows (`explains_phases`; absent when it is the
  dependency's whole time). It says where the time went and never that the
  cause is proven, so it raises no confidence. It is stored as measured and can
  pass 100 or fall below 0, shown as "all" and "none". A hypothesis has none
  when its evidence is on no dependency of the symptom, is behind several of
  them, or is connected only loosely.
- **Outcome.** `supported` with any hypothesis; `insufficient_evidence` when
  detection could not run (no steady level, or no budget left) or no
  signature's evidence was measured (`signatures_unmeasured`);
  `no_supported_hypothesis` otherwise, including a run whose detection found
  no symptom (`no_symptoms`).

Capacity is reported beside the hypotheses:

- **Knee.** Each transaction's or action's p95 against the load (`capacity`),
  from the load response below. `last_good_load` and `first_degraded_load` are
  the loads it bends between, `quality` how sure that is, and `knee` the last
  good load. Without a bend `reason` says why.
- **Little's law** applies only at a broker queue (a queue named in the
  series' dimensions, or else the provider entity they name) whose depth, arrival rate
  (a count per time, such as `/s`, `per minute` or `per 15 s`, read as per second) and residence time (a time unit) were all measured, in each
  steady level with at least three points of each and a depth trend that
  moves it by no more than 10% of its mean (or one message). It reports the
  time-average depth against arrival rate × residence time and their ratio.
  The depth of a topic's subscription is used only when it is the topic's one
  depth: that of one among several is not the topic's.
  Any other queue or level is `eligible: false` with the reason.

### Targets

The limits a run was judged by, from the archive's transaction response-time
SLAs, transaction rules, metric SLAs and monitor rules, are matched with the
series that measure them: a transaction or action by its name and the rule's
metric (p50, p95 and p99 with their own series, errors with the error rate,
counts with throughput, and `tps`, which counts only what succeeded, with
throughput and the error rate), a provider's by source, metric, unit
and dimensions when exactly one series has them.

A mean or maximum, an inter-token latency (only its mean per request has a
series), or a p50 or p99 whose own series was not measured, is
matched with the nearest percentile: a change there is reported, but a quiet
one does not say that the target held (`not_judged`). A rule on one phase of a
request, such as connect, has no series and is `not_judged` too.

- **On a change.** An anomaly lists in `targets` the breached ones of its own
  series that a change its way breaches, at most 10 (`anomaly_targets_cut`),
  failures before warnings. A target of one group whose transaction several
  groups ran is `ambiguous`: the series counts them all.
- **Without one.** A breached target no anomaly has is listed in
  `state_symptoms`, at most 100, failures first (`state_symptoms_cut`).
  `no_onset` means its series was judged and never changed for the worse at any
  one steady load: it was in breach throughout, only while the load changed, or
  drifted there too slowly to detect. `load_dependent` means it did not change
  at any one load, but was at least 20% worse at one than at another, so the
  load is what breached it. Throughput is low wherever little load is offered:
  it is `load_dependent` only when it stopped growing in step with the load.
  A bend as the load grew is not the change behind a breach that every load
  before it had too.
  `not_judged` means nothing that measures it was judged over time, or
  detection dropped one of its changes. A change explains none of these; what
  stayed at its limit may (see State evidence under
  [Root-cause hypotheses](#root-cause-hypotheses-and-capacity)). The summary
  says how many the run failed that nothing explains.
- A target that matches nothing the analysis read keeps its name and has no
  node (`sla_target_unmatched`), as do most metric SLAs and monitor rules that
  judge route probes. One that was not evaluated is in neither list and is no
  pass. A warning is labelled, and never counts as a failure.
- **Device SLAs** name their device in `device_label` and are matched with its
  series: crashes, not-responding events, CPU, memory and janky frames with
  their own, and memory growth with the memory. The SLA judges the run so far
  and the series each bucket, so a quiet series does not say that the target
  held (`not_judged`). One on the battery has no series, for nothing is caused
  by it. A breached one of any other metric whose device has no series of it,
  as when it was sampled too rarely, is counted in `device_sla_unjoined`. One of
  the devices that share a label past the cap, or have none, is unmatched.
- **Who set a response-time target.** `threshold_ms` is the time it allows each
  sample. `threshold_source` and `required_met_pct_source` say, from what the
  run stored, whether someone set that time and the required share (`authored`)
  or the product's own value held (`builtin`); neither is given when the run did
  not store it. Only the target of an Appium run's screen transitions has a
  built-in time. It reads "Built-in 2 s target for screen transitions (not set by
  the script)", with the time the run was judged by, and is `transitions_only`:
  steps that did not lead to one new screen are not judged. The share met is the
  one the run report shows.
- **Which devices missed it.** In a mobile run, `devices` lists the at most five
  whose samples missed a response-time target most, of how many judged.
  `missed_elsewhere` counts the misses of any other, or of a device not known.
- Between hypotheses of equal confidence and score, one that explains a
  failed target's change ranks first. A breach never adds to a score.

## Root-cause evaluation

The engine is to be calibrated and judged on a labelled corpus,
described in the [corpus README](qa/rca-eval/README.md). The harness is built, but no
trial has been collected yet: nothing is calibrated, and how accurate the engine is has
not been measured. Each trial names its run,
fault class, fault window and the signature that should rank first, or several
(`expected_signatures`), each a `root` or a `consequence`; healthy
controls name none. A trial's seed fixes its split: 30% calibrate, 70% are
held out, decided by the seed's hash before any tuning (`rca.EvalSplit`).
`apexctl rca eval --corpus DIR` scores a split's assessments. It reports
top-1 and top-3 recovery of the roots (all of `n` within the first `n` + 2,
unless the trial takes `any`; a consequence is neither a hit nor a wrong
conclusion), unsupported high-confidence conclusions, false
attribution on controls, abstention, per-class recall and onset error, each
rate with a Wilson 95% interval. `reliability` is how often a trial's first
hypothesis was right, by confidence word and in five equal-count bins, with a
Brier score and calibration error once hypotheses state a probability. To tell
an error of detection from one of ranking, the scores
(`apexload.rca_eval_scores.v2`) also give the precision of supported outcomes,
false onsets per series-hour judged (in controls and before the fault), the
fault trials in which no labelled target changed in time, how well several faults
were told from what follows from them, and all of it by class, provider and
origin. A measure without anything to take it of is left out and listed in
`gaps`. Detection is scored from the assessment's
`detection.judged_series_seconds`: how long the symptoms and the causes of each
series kind were judged, by scope, in at most 48 slices of the run, provider events
from before its first load level on. That, and the
graph `nodes` of a changed cause, are what engine v14 added; no conclusion
changed. It also checks the release bars (top-1
≥ 80%, top-3 ≥ 90%, no unsupported high-confidence conclusion, false
attribution ≤ 5%) and the corpus minimums (8 fault classes × 20 trials, 100
controls, a place for every expected cause and a symptom it is seen by). `--replay` first re-analyzes each trial's frozen archive with the
controller's current engine (of field trials only with `--field`, and then of them
alone), and fails when a run is gone, its archive no longer
matches its own hashes, or its evidence digest is not the one the trial pins. With or
without it, an assessment that read other evidence than its trial pins is not scored,
and one that lost hypotheses to a size limit leaves the corpus not ready; `--require-bars`, held-out split only, fails
unless the corpus is ready and every bar is met. Without held-out trials it fails
with `no corpus`, as `--gate` does until a corpus that never judged an engine meets its
minimums. Each bar states its count and Wilson 95% interval. Every scoring of held-out trials is
logged in the corpus's `ledger.json`, once for each engine version: a second,
different result is refused, and so is spending it on a corpus short of its minimums,
without `--unfinished`. `--gate` judges the committed assessments without
changing anything, and also fails unless they are logged and of this build's engine;
the weekly workflow `rca-accuracy.yml` runs it. The default split is calibration, so held-out
labels are scored only when asked for. `apexctl rca trial add` records a finished
run as a trial, labelled from a trial plan and the lab's fault journal and never
from an analysis, and `scripts/rca-lab/collect.py` runs a whole plan. A trial with
the origin `field` comes from `apexctl rca trial promote`; without all that its label
rests on, the manifest is not valid. The digest
they pin is the analysis's `inputs.archive`, which `GET
/api/v1/tests/{id}/archive/verify` also states as `evidence_digest`, with what
engines that read less of the archive took it to be
(`earlier_evidence_digests`).

What the engine is tuned by is `rca.Params`: the detection parameters, validity
rules, signature weights, lead margin and knee ratio. `rca.Analyze` takes
`rca.DefaultParams`, and the engine version's fingerprint covers them all.
`rca.AnalyzeWith` takes others, for the opt-in `TestRCACalibration` in `pkg/api`,
which compares candidates over the controlled calibration trials' archives, refuses held-out
trials and their runs as a baseline, chooses nothing while the corpus is below its own
minimums, and only reports. How evidence is pooled into series and load levels before
the analysis always follows the defaults. `TestAssessmentsOfAnEngineVersionStay`
fails when the assessments of fixed inputs change and the engine version does not.
No corpus has been collected yet, so nothing has been calibrated: the detection,
signature and capacity parameters above remain the plan's starting values.

## Root-cause analysis service

v2 root-cause analyses run as revisioned jobs over a run's archive. Each
project turns them on in **Settings › Project › Analysis** (`GET`/`PUT
/api/v1/projects/{id}/analysis-settings`; project administrators change it,
viewers read it, each save is a new revision and an audit event
`project.analysis_settings.update`):

| Setting | Effect | Deployment list that also turns it on |
| --- | --- | --- |
| Compute root-cause analyses (`root_cause.enabled`) | Editors can request analyses; saved ones stay readable when it is off | `APEXLOAD_RCA_V2_PROJECTS` |
| Show root cause (`root_cause.present`) | Summary, Results, the dashboard, Command Center, the run report and exports present v2 (each response carries `presented`) | `APEXLOAD_RCA_V2_PRESENT_PROJECTS` |
| Analyze every archived run (`root_cause.auto_analyze`) | Queues an analysis when a run's archive is finalized; needs `enabled` | `APEXLOAD_RCA_AUTO_ANALYZE_PROJECTS` |
| Capture provider evidence at archive time (`root_cause.auto_enrich`) | Freezes an enriched evidence revision at finalize, and asks the run's providers again after an analysis (see Enrichment below) | `APEXLOAD_RCA_AUTO_ENRICH_PROJECTS` |
| Business-key lookups (`business_keys.enabled`) | See [Business keys](NATIVE_ANALYTICS.md#business-keys) | `APEXLOAD_BUSINESS_KEY_PROJECTS` |

A flag is on when the project sets it **or** the deployment's list names the
project; the lists stay deployment-wide overrides, and the settings response
says which flags they force (`forced_by_env`). Removing a project from a list
leaves its own setting in force. The general project update never changes
these settings.

### One answer per run

Everything that says what a run's root cause is asks one resolver
(`resolveRootCause`, `pkg/api/rca_resolver.go`): the report and its exports, the
run brief, AI explain, the run-summary routes and their MCP tools. The answer is
the newest completed v2 analysis where the project shows root cause. Otherwise
there is none, and the **run summary** stands in. The report's notes say why: no
analysis has completed, it is still running, failed or was cancelled, the analyses
could not be read, or one is saved but the project does not show root cause.

The run summary is what the first root-cause analysis (`apexload.root_cause.v1`)
is now called. Its status is the run's health, and its findings, such as a breached
SLA, are observations: they are never hypotheses and never called causes. Its
routes, schema name and MCP tools are unchanged apart from one added field:

- `GET /archive/root-cause`, `GET /archive/ai-root-cause` and `POST /ai/explain` of
  a report carry `resolved`: the `source` (`v2`, or `v1` for the run summary), the
  `analysis_id`, the `headline`, the `top_hypothesis` and its `confidence` (absent
  from the run summary, which names no cause) and the `reason` for the source.
- Explain leads with the answer. A report given inline is explained from what it
  holds: the run it names is never looked up.
- `/archive/ai-root-cause` names the deterministic provider, which writes the text,
  whichever `provider` the query asks for; the audit event keeps the one asked for.

`observations` on `root_cause_view`, and on an analysis's `view`, are what else the
run showed: the dominant error pattern, protocol diagnostics, Oracle Database,
telemetry health, goal attainment, archive completeness and device sessions that did
not open. Each has a `category`, `severity`, `title`, `text` and `evidence` (fields
of the report). They are read from the report on each request and are not stored, so
they are in no engine version and not in the bundle. The live statistical findings
are among them only when detection did not run, as it judges the same series against
better baselines. At most 20 are listed, and a note counts the rest. The run
summary's view lists its own findings the same way, with no hypothesis.

| Route | Access | Returns |
| --- | --- | --- |
| `POST /api/v1/tests/{id}/archive/root-cause/analyses` | Editor | 202 with the queued analysis; body `{enrich, baseline_test_id, browser_symptoms}`. Identical frozen inputs return the existing analysis with 200 |
| `GET /api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}` | Viewer | State (`queued`, `running`, `completed`, `failed`, `cancelled`), inputs and, once completed, the `apexload.root_cause.v2` assessment |
| `POST /api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/cancel` | Editor | The cancelled analysis; 409 when it already ended |
| `GET /api/v1/tests/{id}/archive/root-cause/v2` | Viewer | The latest completed analysis, or `{"state":"none"}` |
| `GET /api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/bundle` | Viewer | `apexload.rca_bundle.v2`: the assessment (with its coverage and limitations), the evidence excerpts its reference IDs name and the evidence revision's inventory, at most 256 KiB, or `max_bytes`, from 32,768 to 262,144, where a client needs it smaller (`truncated` when something was cut) |
| `GET /api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/charts?hypothesis=` | Viewer | `{analysis_id, charts[]}`: the charts of the leading hypotheses, or of the one named (see Evidence charts), or with `unexplained` that of what no hypothesis explains; no chart when that one has none, 404 when the analysis has no such hypothesis or leaves nothing unexplained, 409 until the analysis completes |
| `GET /api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/handoff?hypothesis=&format=markdown\|json` | Viewer | One hypothesis (the leading one unless named) as a ticket, in Markdown or as `apexload.rca_handoff.v1` JSON (see Tickets below); 404 without such a hypothesis, 409 until the analysis completes |
| `GET /api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/diff?against=` | Viewer | `apexload.rca_revision_diff.v1`: what differs from another analysis of the run, by default the one completed before it (see History below), and `revisions`, the others it can be compared with; 404 for an unknown `against`, 409 until both have completed |
| `GET /api/v1/projects/{id}/scenarios/{scenario_id}/root-cause/history?run=&limit=` | Viewer | `apexload.rca_history.v1`: what the analyses of the scenario's runs found, the newest run first (10 unless `limit` says, at most 50; `truncated` when the scenario has older ones, or analyses not read into the history yet, before which a cause may have been found first), as of `run` when named (see History below) |
| `POST /api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/narration-check` | Viewer | Whether a narrative `{narrative, check_version}` stays within the analysis's bundle (see Agents and critiques) |
| `GET /api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/critiques` | Viewer | The analysis's critiques, oldest first |
| `POST /api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/critiques` | Editor | 201 with the stored critique; 422 with the check when the narrative fails it |
| `GET /api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/verdicts` | Viewer | What analysts said of the analysis, the oldest first, replaced verdicts included (see Analyst verdicts below) |
| `POST /api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/verdicts` | Editor | 201 with the stored verdict; body `{hypothesis_id, verdict, actual_signature, actual_cause, fault_start, fault_end, note}`; 409 until the analysis completes |
| `GET /api/v1/projects/{id}/root-cause/accepted-causes` | Viewer | The causes the project accepts, the first to expire first, expired ones marked (see Accepted causes below) |
| `PUT /api/v1/projects/{id}/root-cause/accepted-causes` | Project admin | Body `{cause_key, reason, expires_at}`, all required, with `test_id` and `analysis_id` for a cause of an analysis not yet indexed; 404 when no analysis of the project found it |
| `DELETE /api/v1/projects/{id}/root-cause/accepted-causes?cause_key=` | Project admin | 204; the cause is raised again |
| `GET /api/v1/projects/{id}/root-cause/trial-candidates` | Viewer | `apexload.rca_trial_candidates.v1`: the verdicts in force as candidates for the evaluation corpus, never trials |
| `GET /api/v1/tests/{id}/archive/root-cause/links?from=&to=` | Viewer | `{links: [{provider, connection_id, url}]}`: the window (RFC 3339, at most 7 days) opened in each of the run's trace providers that has a window template (see [Deep links](OBSERVABILITY_INTEGRATIONS.md#deep-links)) |
| `GET /api/v1/analysis/rca-mapping-candidates?project_id=` | Viewer | The undecided dependency mappings recent analyses offered, with what approving each would do (see [Root-cause graph](#root-cause-graph)) |
| `GET /api/v1/projects/{id}/analysis-settings` | Viewer | The project's analysis settings, the flags its deployment lists force on, and the gates in effect |
| `PUT /api/v1/projects/{id}/analysis-settings` | Project admin | Body `{expected_revision, root_cause, business_keys}`; 409 when the settings changed since that revision |

- **Stored size.** An assessment larger than the 2 MiB stored limit is cut,
  not failed. The least load-bearing parts go first: what the devices logged and showed, how long detection judged
  (then null) and the changed causes' `nodes`, the runs refused as an
  automatic baseline (never the selected one), the coverage rows'
  source lists, validity windows,
  spikes, the state evidence and the changes since the baseline no hypothesis rests on, load responses and capacity results, browser baseline results, the components and then the smallest of the attributions, mapping opportunities
  (smallest gain first), the graph's unused and weakest edges and uncited
  nodes, unexplained symptoms, the smallest step contributions (folded into their anomaly's
  remainder), the kinds of failure that rose least, anomalies no hypothesis cites
  that breached no target (those chance explains first, then recurring bursts), the breached targets beyond the first five without a
  change and the first of each change, the other uncited anomalies, then the
  lowest-ranked hypotheses and their place in the faults, and last what breached targets are left without a
  change. A kept hypothesis's anomalies, state evidence and nodes stay. The cut is
  listed as `assessment_trimmed`, and `hypotheses_cut` says how many hypotheses went.
  The 256 KiB bundle is cut the same way
  before its evidence and SLA details.
- **Frozen inputs.** An analysis's `input_digest` hashes the archive's
  manifest digest, the evidence revision, the baseline archive's digest, the
  receipt of an automatic baseline and the runs of its rolling baseline, the
  digests of the mapping and metric decisions frozen into the evidence revision, the
  policy revision (unused: the pinned `browser_policy` the browser baseline
  applies is covered by the archive manifest digest, and its revision is
  immutable), the signature set and the engine version. The
  engine version (`rca.EngineVersion`) carries the rules', parameters' and
  signatures' versions and a fingerprint of every named value the stages use (a test
  finds those left out; a number written in a formula, like the method itself, is
  covered by the version raised with it, and the golden assessments show a change of
  either): the
  budget, detection parameters, validity rules, hypothesis, graph and
  capacity bounds, the metric table, signature weights and the classifier, and the
  confidence model when there is one, followed by the
  archive adapter's version (how the archive is read into series, levels and
  evidence; `archive.3` keys provider series by measurement identity, gives
  every series an identity, adds joint, imported and browser document series,
  and reads unscored telemetry as unknown rather than healthy; `archive.12`
  adds the device crash series; `archive.13` coarsens long series, rates
  counters read at an instant, counts only action rows in dependency timing
  and says which evidence was skipped or not read; `archive.14` adds the
  dependencies' server time, errors, total time and throughput and reads the
  busiest dependencies rather than the first, and reads the actions of a run
  with authored transactions as detail and counts its steps and the kinds of
  failure, and gives the dependencies' retries, throttling, response sizes,
  fallbacks and new connections, the clients' message measures and the
  brokers' queue state, and makes gaps of windows with too few results for a
  p95 and adds p50 and p99, names databases by host, reads the other
  protocols' and the browser's dependencies, and matches the run's targets;
  `archive.15` reads metrics by their declaration or decision before their
  names, and connects the series of a source bound to a dependency;
  `archive.16` says which metric measures another's limit, chooses the baseline
  of an automatic analysis, compares how the runs were set up and joins each
  transaction instance with its requests; `archive.17` reads what mobile
  devices sampled, which actions each ran, how long launches and screens took
  and the time to reach the devices, which sessions never opened or were
  lost, how the devices and their app differ from the baseline's, and what they
  logged and showed around the symptoms; `archive.18` keeps the series behind
  the leading hypotheses as charts; `archive.19` says which steady time late or
  missing interval summaries kept from being judged). Changing a value makes a new analysis; a change to
  a stage's logic bumps the engine's base version, and a change to how the
  archive is read bumps the adapter's. A POST
  whose digest matches a queued, running or completed analysis returns it;
  a failed or cancelled one can be retried. A run keeps at most 50
  analyses and 50 evidence revisions.
- **Evidence revisions** freeze the archive's evidence sidecars, the run's
  monitor sources with their outcomes, the project's mapping and metric decisions and the
  associated analysis datasets (at most eight, by ID; `imported_datasets_truncated`
  beyond that, or when the project's dataset listing exceeds the 2,000 rows
  scanned; the listing pages by offset, so a dataset can be missed by a
  capture during which another of the project's datasets is deleted, and is
  picked up by the next), each with its revision, mapping SHA-256 and partition-manifest
  digest. An analysis reads a dataset only while all three still match; one
  that changed or lost its association afterwards is
  `imported_dataset_changed` and is not read. A POST captures a revision when
  the run has none, when the archive, the monitor sources (their bindings included), the mapping or metric decisions or the associated
  datasets changed since the latest, or when `enrich` is true.
  A project that captures provider evidence at archive time (`auto_enrich`)
  gets an enriched revision at archive finalize, of the same inventory.
- **Enrichment.** When a project has `auto_enrich` on, or a request sets
  `enrich`, a completed analysis that found changes is followed by one more.
  That one first asks the run's monitor sources what they recorded about the
  times of the five leading changes (each with two minutes around it; recurring
  bursts that are no hypothesis's symptom last), with at
  most 20 requests in 60 seconds, freezes the answers in a new evidence revision
  (`inputs.enrichment` is their digest) and then judges the same archive with
  them. The first analysis is complete before any provider is asked and is never
  changed; a provider that fails leaves the conclusions as they were. An
  enriched analysis is not enriched again, and an identical request is answered
  by it without asking anyone. Its completion is announced only when it changed
  the outcome or the leading cause.
  Only sources the controller queries directly can be asked: Dynatrace answers
  with problems, events and classic topology, within the source's selectors, and
  a Kubernetes source with the events its cluster still holds of its namespaces.
  Every source is asked from fifteen minutes before each time, which tells a routine
  problem or event from a new one. What was recorded only in those minutes is no
  evidence by itself, for nothing says whether it was usual then.
  A collector's source is `enrichment_provider_unavailable`, as is one whose
  connection was changed, disabled or removed since the run, or that refused. One
  that answers only some of what it is asked is `enrichment_partial` and is
  still asked about the other times.
  `enrichment_partial` says that the requests or the time ran out, or that more
  was recorded than the 500 diagnostics, 400 entities and 1 MiB kept. What was
  recorded only in the fifteen minutes before takes at most half of the diagnostics
  and half of the size. A cluster
  that may have forgotten a time (more than an hour ago, and no event as old is
  left) is `enrichment_partial` too; another provider
  whose retention has passed answers with nothing, which is not told from
  nothing having happened. Only the times of the changes are asked about, so
  error logs, which are judged by how many there were at other times too, are
  not. With no source to ask, no second analysis is made.
- **Jobs** run on the execution leader, at most two at a time per controller,
  inside the engine's budgets. A job holds the archive's materialization
  lease while it reads; an analysis whose archive changed after the request
  fails rather than judging different evidence. A claimed job holds a
  five-minute lease, renewed while it runs; if its controller stalls, shuts
  down or loses leadership, another takes it over once the lease expires,
  and the stalled owner's late result is rejected, so each analysis records
  one outcome. A job that panics fails instead of being retried.
  Cancellation stops the running job, on another controller once its next
  renewal finds the analysis cancelled, and discards its result.
- **Automatic analysis.** For projects that analyze every archived run, the
  controller queues an analysis (`origin: automatic`) once the run's archive
  is attached: after the catalog commit, so every sidecar and the final
  manifest are durable. An archive still being refreshed is skipped; the
  refresh attaches it again. A later attach of the same evidence (a note, a
  recovered publication) finds the analysis of identical inputs and queues
  nothing; one that changed the evidence queues a new analysis. Requested
  analyses (`origin: requested`) are claimed before automatic ones, and at
  most one automatic analysis runs at a time, so a request always finds a
  worker slot. An identical request answers with the automatic analysis; one
  still queued becomes a requested analysis, so it is claimed ahead of the
  other automatic ones.
- **Retention.** Analyses, critiques and evidence revisions are deleted with
  their run or their project. Deleting only the run's archive cancels its
  queued and running analyses; completed ones, their critiques and every
  evidence revision stay.
- **Baselines.** `baseline_test_id` names an archived run in the same
  project. Its workload qualification against the run appears as `baseline`
  coverage. Unless it is `unqualified`, onset detection compares each load
  level with the baseline's same level.
- **Automatic baseline.** An automatic analysis chooses its own
  (`pkg/rca/baseline_selection.go`). A baseline named in a request comes first,
  then the browser policy's (`pinned_run`, `latest_compatible`), then this one,
  also when `latest_compatible` chose no run. Both receipts are kept then, and
  the run's browser documents are compared with none.
  - It is the newest completed run of the same project, application and
    scenario that ended before the run began, whose validity is `valid`, whose
    workload is `qualified` or `partial` and recorded, whose recorded CI
    environment is not another than the run's (`environment_changed`; letter case
    aside, and one that either run did not record refuses nothing), and which passed its
    SLA. A run without an SLA is accepted only when no run passed one. Ties go
    by run ID. A run that breached its SLA is never one.
  - Up to 4,096 runs are listed (`baseline_inventory_incomplete`) and 16
    opened, manifests first, within 60 seconds. Up to 256 that ran in another
    environment are passed over besides. The first four more that
    qualify the same way make the rolling baseline; with fewer than three runs
    in all it is not used (`rolling_baseline_insufficient`).
  - `baseline_selection` is the receipt (`baseline_selection.v1`): the runs
    chosen, their digests, and why others were refused. It is frozen with the
    analysis. A later request for the same archive that names no baseline, or
    that one, keeps it. A selection that failed is no choice to keep to: the
    next request goes by the last one that completed, or makes it again. One that
    chose none while an earlier run could not be read just then failed too. One that
    chose a run is kept to even if another could not be read. The baseline's
    description says that it is the newest that was found valid, and
    `earlier_runs_unread` names the runs that could not be read and may have been
    chosen instead (`unread`, up to three by name, with whether they passed an SLA
    where that was read): a newer one, or, when the chosen run had no SLA, one of any
    age that passed its SLA or may have. A request can name one as its baseline once
    it can be read. One whose archive record or manifest is gone or damaged (`gone`)
    is named without that offer. A run whose intervals were never recorded, are gone
    or are too many to read is refused as not known to be valid (`run_not_valid`).
    The same limitation says how many runs that could not be read just then may belong
    to the rolling baseline (`rolling_unread`); later analyses keep to the runs it has.
    Once the run's archive has changed, the next request that names none makes the
    selection again.
    An analysis whose baseline was chosen, here or by a browser policy in mode
    `latest_compatible`, says `baseline_automatic`: leave the baseline out to ask
    it again. A run that a `pinned_run` policy names was not chosen, so naming it
    asks the same.
  - When the chosen run is gone or its evidence changed, another is selected.
    When it only cannot be read just now, a request fails and can be repeated.
  - The chosen run's archive has half of what the run's own leaves of the
    evidence read time. Past that, or when its store did not answer just then, the
    analysis goes on without it and says so
    (`stage_skipped`), and an identical request is analyzed again. Once three
    analyses could not read it, that alone is no reason to analyze the run again. The rolling runs, the run's time
    anatomy, the baseline's and the imported series are counted in the same way, each
    by itself. An analysis
    queued by a request that named its baseline has all of it, and fails past
    it. A request that an analysis already queued, running or completed answers
    changes nothing in that one: naming the baseline it chose does not give it
    more time. Asked again once that analysis has completed without its baseline, it
    is a new analysis, which does. Later requests that name none are answered by it.
  - A run of the rolling baseline that could not be read whole is left out of it
    (`rolling_baseline_cut`); the analysis goes on. When time, memory or its
    archive's store failed instead, `rolling_baseline_interrupted` says so, and
    the same request analyzes the run again rather than get this answer, until
    three analyses could not read them all.
  - With no qualified run, no saved scenario, or a selection that failed or
    ran out of time, the analysis runs without a baseline and says so
    (`no_qualified_baseline`).
- **Investigation.** Where a project presents v2, the run report's
  **Where time goes** area leads with a Root cause panel: the analysis (automatic or
  requested, its revision), the run's validity, the series judged, a
  sentence saying how to read the outcome, and the hypotheses in their ranked order (highest
  confidence first, except that a cause ranks above the dependency it lies
  behind, unless it is less certain and only began after the symptom, and what follows from a cause directly after it), with
  their confidence reasons, evidence chain, contradicting evidence,
  competing hypotheses and the check that would disprove each. With no
  hypothesis open, the panel draws the run's largest changes (the anomalies
  furthest from their own spread, whether or not a hypothesis explains them)
  on its timeline with its suspect and invalid spans and load steps, so "no
  supported hypothesis" still shows what moved; each change can be focused.
  Coverage names each monitor source that left a gap, with links to the
  run's archived monitor evidence and, for project administrators, the
  project's monitor sources. While a newer analysis is queued or running the
  panel says so, and editors can cancel it there. Editors can re-analyze; a comparison baseline open in the
  report is sent and named. Investigating a hypothesis opens one timeline
  (anomaly windows, onset uncertainty bands, the archived load-phase
  events, suspect and invalid spans, throughput and p95 drawn at interval
  starts), below it the cause against the symptom (see Evidence charts), with
  the symptom's transaction population, exemplars with trace
  links, links that open the window in the run's trace providers, the cause
  evidence and the matching error patterns (each links to its row). A run
  whose archived phase events mark no load level (one that held a single
  level archives only its stop) shows load steps inferred from the
  detection levels, marked as inferred, beside any archived pause, resume or
  stop. When the run's archive changed after the analysis read it, as late
  monitoring evidence does, the panel and the report say so. The report URL
  carries `analysis`, `rev`, `hypothesis` and `window` (and `focus` for a
  part of the panel), so a shared link, which the panel copies, reopens the
  same view.
- **Hand-offs.** An editor can record a hypothesis as a finding of the
  current report audience (generated evidence an analyst adopts; the
  generated section is never edited), with the severity and the text of its
  impact (critical becomes `major`, the highest a finding has), and with what the
  analysis does not claim of it: that the cause is only a place, or that what it explains
  was there from the first reading. They can also add it to the run timeline's
  annotations at the onset every surface states, or open a test note drafted
  from it with its link.
- **Where it shows.** Every archive report response, single and batch,
  carries `root_cause_summary`: whether the project presents root cause, the
  state of the run's newest analysis and the verdict of its newest completed
  one. From it the Summary's Run outcome shows a Root cause cell (validity
  beside the leading hypothesis, "no cause supported" or the analysis
  state, with the headline below, kept current while an analysis runs, with an
  action that opens it),
  the Results list and the dashboard's recent runs show validity and the
  leading hypothesis, the dashboard flags invalid and suspect runs and found
  causes for attention and counts invalid and suspect runs in Release
  quality, and the Command Center's banner for an ended run states the root
  cause. The Performance timeline marks the analysis's anomalies, suspect
  and invalid spans and load steps on every lane, and a mark opens its
  hypothesis. Error patterns name the hypotheses they overlap. Baseline
  Comparison and the compare bar analyze the root cause against the chosen
  baseline. Summary validity reasons also appear among the evidence
  limitations to review before acceptance.
- **Narrative.** `pkg/api/rca_narrative.go` tells an assessment once, in Go, and
  every surface shows its words: `root_cause_view.narrative` on the report, and
  the same model as `view` on an analysis's response. It is `RCANarrative`: a
  `version`, a `template`, a `headline` (also `summary`) and ordered `claims`. A
  claim's `kind` is the question it answers (`what`, `when`, `magnitude`,
  `affected`, `certainty`, `ruled_out`, `next_check`, `missing`), with its text,
  the assessment IDs it rests on (`references`, which only `missing` may lack),
  the numbers and moments it states (`values`) and its `hypothesis_id`. The
  templates are `supported`, `no_supported_hypothesis`, `no_symptom` and
  `insufficient_evidence`; an invalid run's narrative leads with that, whichever
  it is. The wording follows the confidence: high is "most likely caused by",
  medium "consistent with", low "coincided with", and none says what the root
  cause is. A hypothesis whose disproof check was met reads "coincided with" at any
  confidence, and the headline says that the cause is unsettled, as the decision and
  the CI answer line do. The headline of a suspect run says so, one where not all was
  judged says that, and one whose hypotheses were cut to fit says a cause was
  supported. A cause of medium or high confidence that is only a place
  (`locates_only`) is said to be one, in the headline, which names it where another
  cause is as well supported, and where it is explained
  (`rca_narrative.v2`). Hypotheses of the same confidence and score that do not
  follow from another are all named, up to three, unless the run's validity
  limits the confidence of only one. Only a change for the worse is a symptom to
  explain. A change against the baseline run that was there when its load level
  was first judged is said to have differed since then, not to have begun.
  Devices are named among what is affected: those that missed a target most, and
  those the cause was measured on. What was trimmed from an assessment is said to
  be missing, never named by its ID. The leading hypothesis is the best ranked one, or,
  when its disproof check was met, an equally supported one whose was not. One place chooses it
  (`rcaLeadingFirst`), and the narrative, every report, the Executive headline, the
  panel, the CI answer and the notifications put it first, with its own rank. `magnitude` gives what the symptom was and
  became, how far past its limits it was, and the impact's severity and why;
  `affected` gives the reach. The narrative is built on each read and is not
  stored, so it is in no engine version and older analyses have it too; the
  dataset bundle does not carry it. Its times are in UTC in the API and the CSV;
  a value's `text` is how the claim writes its moment, which the dashboard, the
  documents and PowerPoint replace with their own zone's. `certainty` says
  whether what would disprove a leading hypothesis was found; when that was not
  checked, `next_check` says what to look for and why it is open, followed by the
  playbook's checks (one for each of several leads) and what would connect the
  evidence or judge a competing cause.
- **Reports.** The report section `rca` renders the generated root cause in
  the dashboard's report preview, HTML, PDF, Word, PowerPoint, CSV, light
  HTML and the analysis ZIP from one model (`root_cause_view` on the report JSON): the latest
  completed v2 assessment where the project presents v2, otherwise the run
  summary, with a note that says why (see [One answer per run](#one-answer-per-run)).
  Observations follow the hypotheses, apart from them; in the CSV they are
  `observation_N` rows, as are the run summary's findings, which were
  `hypothesis_N` rows before. Each
  v2 hypothesis carries its onset, the onset's
  uncertainty and its confidence reasons in every format. The onset is when the
  symptom the confidence is for (`onset_symptom`) first changed. When it came and went,
  `episodes` counts how often, `recovery` says whether it had recovered the last time
  and `ended_at` when it was last seen changed. A change that gave way to a larger one
  goes on. Two changes are separate episodes only where the earlier one had recovered or
  the engine says that the series was judged quiet between them, which it records on the
  later change as `since_previous`: `quiet`, `not_judged` (a ramp, a pause and the time a
  level takes to settle never are, and what other series lacked does not matter) or
  `not_comparable` (without a baseline run each load is compared with its own beginning,
  which may have been changed already). Everywhere else, and in every analysis from
  before that was recorded, it is not known whether the change lasted in between. No
  surface then gives the time from the first onset to the last end as how long it
  lasted: `duration_note` says for how long it was seen changed and that the rest is not
  known, and `episodes` is the fewest there were. One place works these out
  (`pkg/api/rca_course.go`), so the narrative, the chart captions, the CI line, the
  hand-off and every export state the same onset and the same recovery; the CSV and the
  ZIP's hypotheses table hold them, with the end of its window, and new
  columns only follow the ones before them. HTML, PDF, Word and light HTML
  print the same labelled rows (`pkg/api/rca_presentation.go`); PowerPoint and
  the ZIP's `root_cause_details.csv` reuse the CSV's rows. The causes have their
  own `root_cause_causes.csv` in the ZIP, with headers even when empty, and one
  PowerPoint slide, whose speaker notes give every reason.
  `TestRootCauseExportParity` lists every field of the model and the formats
  that leave it out on purpose, and fails on a field nobody decided on. Left
  out of every format: the verdict on each signature for each symptom, the
  individual sources behind a coverage row (its detail counts them) and what
  the server's summaries already state. Analysis and hypothesis IDs are in
  tables only. The Executive profile (`root_cause_detail: decision`) says in every
  format the headline, the decision needed, the run's validity and acceptance, how
  many causes were considered, and the leading hypothesis's title, confidence,
  impact, chart, onset, recovery, first next step and likely owner, and whether it is
  only a place or its disproof check was met; no evidence,
  locator, identifier or z-score is in it, and a chart calls a provider's metric what
  the monitoring measured. The same finding is the first of the report's top risks and
  is in its review summary. Of a run
  summary it says what it is and the first finding's title. The view
  is cut before it is rendered (`pkg/api/rca_audience.go`), so no format has to
  know of it. Light HTML shows at
  most six hypotheses and twelve lines a list, and says how many more there
  are. Device log lines and screens are never exported: they are for editors
  and expire. It
  is separate from the Findings section, which holds analyst-curated or
  derived findings, and never carries run annotations.
  Each hypothesis carries `severity` (its impact's) beside `confidence`, and
  `impact`, the impact in the server's words, which every format, the panel and
  the page's report block print; the CSV and the ZIP have both as columns. The
  disproof check, the next steps and the likely owner are in every format too. The
  agent brief ranks a hypothesis by the same severity, whatever its confidence or
  rank (`rca.top_hypotheses` keeps the rank). The brief and the findings have
  nothing between major and a blocker, so there a critical impact is major, and
  the text says critical. Only a v2 analysis gives the brief root-cause findings;
  the observations of Oracle Database, telemetry, protocols and devices are
  `environment` findings, and the others have kinds of their own. Against a
  baseline run, one of them is new or resolved only when the other run would have
  listed it: its list was not cut, and a run summary looks for no devices.
- **Decision needed.** `decision` on the view says what the run leaves to be
  decided, from its validity, its acceptance and a hypothesis's impact and
  confidence: repeat an invalid run, accept a breach or hold the release (hold
  it, when the impact is critical), look into a large change that broke no
  criterion, or judge a run without criteria. Every format, the panel and the
  page's report block print it. A breach goes by the best ranked hypothesis that a
  failed limit is surely linked to, for fixing another cause would not clear it, and
  it says when there is none or when another breach has none; a pass goes by the
  leading hypothesis. A pass of a run whose validity is suspect or not known asks
  whether to rely on it or repeat the run. The run summary has none.
- **Tickets.** `pkg/api/rca_handoff.go` writes one hypothesis for the people who can
  fix it: what changed, where (transactions, path, components, devices and the app
  build they opened), when, the impact, the evidence, the next steps and links. Any
  viewer can copy it from the panel (**Copy as ticket**). It adds up to five
  exemplar traces of the transaction that changed, or of its actions, from while it
  was changed: errors first, then the slowest. It says why there are none: nothing
  was captured, or the archive is gone while the analysis remains. A ticket leaves
  the run's access control, so the trace IDs and trace links of a group whose
  script redacts run evidence, or is no longer known, are left out, and device logs
  are only counted. Names of the system under test are escaped for Markdown. The
  report link needs `APEXLOAD_PUBLIC_URL`; without it the ticket gives the report's
  path and says so. It is made on each read and not stored.
- **History.** A hypothesis's `cause_key` names its cause in every run of the
  scenario: a digest of its signature and `cause_locus`, where it is. The locus is
  the lasting place of its strongest evidence connected to the symptom: a service,
  else a workload (a pod counts as its workload, so a rollout keeps the key), a kind
  of device (never one serial), a dependency or other infrastructure. Without a place
  it is the series, without its source and labels. A cause that names what changed
  since the baseline is keyed by the changes themselves, each with what it was before
  and after, also where only that it changed is shown: another build is another cause,
  and accepting one accepts no other, also where nothing confirms the build or the
  baseline did not record its own. The generators (how many, their version, pool and
  size), which devices ran and how many, data that was only loaded again and what the
  run itself did not record are left out of the key, unless there is nothing else: beside
  another change, an accepted cause stays accepted when only those differ. An app that
  the run no longer opened counts, also when only the script says which build it was. It
  is left out only where the list of apps may miss some (`device_apps_incomplete`).
  **An app uploaded to a device cloud again can count as another build.** That is so when
  nothing but the upload's reference tells its builds apart: no digest of its file, and no
  build number. Then a cause accepted for one upload is not accepted for the next, though
  the file is the same, and the history shows it as another cause; the limitation
  `app_build_unknown` says so. Record the build number, or let APEX upload the file, whose
  digest then tells.
  These keys are made with each analysis, so an analysis from before the engine told
  such changes apart holds another key for the same cause. That is so of causes that
  name a change since the baseline, and of some that rest on a device or on a
  comparison with a baseline. **After the upgrade such a cause has to be accepted
  again**, for the old acceptance names a key that no new analysis has, and the
  history may show it as `new` once, and the old one as gone.
  `pkg/api/rca_history.go` compares each run, by its latest completed analysis, with
  the newest earlier run whose workload the baseline qualification does not refuse
  and whose recorded CI environment is not another; the last good run is looked for
  among the same runs.
  A cause in both is `recurring`. One in only one of them is `new` or `resolved`
  only when the other analysis could have found it: it could judge the signature for
  every symptom, it has no cause of the signature elsewhere with evidence at that
  place too, it judged every kind of evidence that showed the cause, at that
  place and against the same, its list of hypotheses and its changes were not cut, its
  budget did not run out before the hypotheses, its run was not invalid and the same
  engine version made both. Against the same means that what showed within the run
  was judged within the run, and what showed against a baseline run was compared
  with the same baseline run, unless the other run is itself that baseline. So a
  cause found against a baseline is not `resolved` in a run without one, nor in a run
  whose baseline is the slow run. Otherwise the status is `unknown`, and
  `status_text` says why. Each analysis keeps what it could judge, and what showed
  its causes, as `cause_record`; analyses from before it have no
  record of the places, so they give `recurring` or `unknown` only. The last good
  run is the newest earlier one that was valid and passed its acceptance criteria.
  When the search stopped before it found one, the text says that older runs were not
  looked at and not that there is none.
  Runs without a scenario have no history. The history is read from
  `rca_hypothesis_index` (migration 124), written in the transaction that completes
  or imports an analysis and deleted with the run's other analysis rows; older
  analyses are added when a history is read, 20 at a time, and a note says when more
  remain. Agent briefs match hypotheses by the same key and do not count one as new
  or resolved where the other run could not have found it.
  The revision difference lists the hypotheses added, removed, re-ranked or of
  another confidence (one that is missing from an analysis that does not list all it
  found is said to be not listed), and which inputs differ: evidence, provider answers, mapping
  and metric decisions, baseline, policy, page metrics or engine.
- **Analyst verdicts.** An editor can say of a hypothesis that it was `confirmed`,
  `rejected`, or that the `actual_cause` was another, by signature or in words, with
  when the fault began and ended if known. `rejected` without a hypothesis says that
  none was right. An author's next verdict on the same thing replaces the one before,
  which is kept with `superseded_at`; other authors' verdicts stand beside it. At most
  200 are kept per analysis, 50 of them of one author. A verdict belongs to its revision, is not carried to a
  re-analysis and changes neither the assessment nor any confidence shown. Verdicts
  are stored in `rca_verdicts` (migration 125), go with the run and travel in its
  dataset export, where they keep the author's name and, in place of the account, a
  number that tells the authors apart. An import takes only what the API would, says
  how many verdicts it left out, and marks the author `imported`: nobody of this
  controller, and no reviewer of a trial candidate.
- **Accepted causes.** A project administrator can accept a cause, by `cause_key`, for
  a reason and until a time at most 366 days ahead (`rca_accepted_causes`, at most 500
  per project). Until then it is labelled `accepted` wherever the hypothesis is shown:
  the panel, the reports and exports, tickets, history, agent briefs and the CI
  headline. The dashboard's attention list, the notification and the CI line name the
  hypothesis that leads those not accepted (`attention_hypothesis` of the report's
  summary, `attention_hypothesis_id` of its view), or none.
  `rca_analysis_completed` leaves accepted causes out, counts them in its conditions,
  and is not sent when nothing else needs attention. It is still sent when the run is
  suspect or invalid, breached its acceptance criteria or has a change that no cause
  explains. Acceptance alters no assessment, rank, validity, SLA result or CI outcome,
  and is evaluated on each read, so it lapses by itself. An accepted cause of a kind of
  device holds for every device of that kind.
- **Wording.** Titles and texts are written once, in Go: a signature's title
  in its definition (outside the fingerprint, so rewording one is no new
  signature set), the rest beside `reportRootCauseFromV2`. `cmd/rcacatalog`,
  the fourth `go generate ./pkg/api` step, writes them to
  `dashboard/src/types/generated/rcaCatalog.ts`. A limitation or reason code
  whose words say what the engine did, or are an abbreviation, has a title in
  `rcaCodeTitles` (a test names a new one without); any other reads as its
  words. Series names depend on the
  run, so a completed analysis's response carries `series_titles`, a title for
  each series ID the assessment holds, also for those only its phrases name;
  the dashboard reads no ID for display. The titles are made on each read and
  are not stored, nor in the bundle.
- **Notifications.** `rca_analysis_completed` announces a completed analysis
  of a project that presents root cause, at most once per analysis. None is sent
  when only accepted causes are left to tell of, or when an analysis made after asking
  the providers (see Enrichment) changed neither the outcome nor the leading cause. So
  do not wait for the event to learn that an analysis ended; read its state. It has the outcome as
  the status, the narrative's headline, the leading hypotheses and the
  report link, which is absolute when `APEXLOAD_PUBLIC_URL` is set.
  With that address both events also have `links.root_cause`, which opens the
  root cause: a link in Slack and Grafana, a button in Teams, the property
  `apexload.root_cause_url` in Dynatrace and `data.links.root_cause` in a
  CloudEvent.
  `run_validity` announces a suspect or invalid run once per
  run and verdict, from the archive-attached hook. Grafana annotations tag
  `rca:<outcome>` and `validity:<verdict>`; see
  [Notification events](OBSERVABILITY_INTEGRATIONS.md#load-phase-events-and-grafana-annotations).
- **CI.** A CI run's response carries `root_cause` (state, headline, outcome, leading
  hypothesis, confidence, report URL) for presenting projects; it never
  changes the outcome. Its `text` is the answer in one line, such as "Checkout ·
  p95 latency +420 ms (+68%) from 14:05 UTC: Database wait, medium confidence"
  (`rcaAnswerLine`), `impact` the leading hypothesis's impact lines, its
  devices included, and `hypothesis_url` its address, absent without a public
  URL. The GitHub Check and the job summary add all three, and the action
  outputs `validity`, `root-cause` and `root-cause-url`. An automatic
  analysis usually completes after the Check does. The Check's summary is then
  published again under the conclusion it has, once per analysis
  (`ci_check_summaries.go`); `apexctl ci run --wait-analysis` waits for the
  analysis, for the job's own summary (see
  [Root-cause summary](CICD_INTEGRATION.md#root-cause-summary)).
- **Evidence excerpts.** Each analysis stores, beside its assessment, one
  excerpt per anomaly evidence reference: the judged series' points from
  three intervals before the onset's earliest time to one interval after the
  anomaly's end, at most 24 (spread evenly, marked `sampled`), keyed by the
  reference ID hypotheses cite; analyses made before excerpts existed have
  none until re-analyzed. Excerpts no hypothesis cites are cut first
  when an assessment is trimmed, and an excerpt goes with its anomaly. The
  bundle is cut in this order: what the devices logged and showed, an evidence inventory over 16 KiB, uncited
  excerpts, the assessment as stored assessments are cut, the inventory,
  the remaining excerpts, and last the SLA details. It leaves the charts out.
- **Evidence charts.** Each analysis also stores a chart of each of its five
  leading hypotheses, and one of what no hypothesis explains (its `hypothesis_id` is
  `unexplained`, and it has no cause): at most six series, each with its role (`symptom`,
  `cause` or `contradicting`), its onset and that onset's uncertainty, and the
  steady `load`. All share one window (from before the earliest change to after
  the last, or the whole run when a change has no onset) of at most 120 steps.
  A step holds its results' median, or the value of a wider bucket that covers its
  middle, and is null without either; the step a change
  began in holds the onset's own value, so a change that lasted hours still
  shows where it began. A series that changed in bursts, in its tail or in its
  spread has its steps' `extreme` (`highest` or `lowest`) instead, which a median
  would hide. With `changed_throughout`, the series already differed from the
  baseline run when its load level was first judged, so no onset is drawn. `load_steps` say when the load changed. A series with
  `flat` is an indicator of the same cause that was judged from when the cause
  began until the symptom ended and did not move; it is drawn for contrast and
  does not lower the confidence. The panel, for a hypothesis that is investigated, and
  HTML, light HTML, PDF, Word and PowerPoint draw one panel per series on one time axis, each on its own
  scale, for the hypotheses the report profile shows. A chart whose scale does not
  start at 0 says where it starts. What no hypothesis explains is drawn after
  them in the reports, and in the Executive report when there is no hypothesis. The
  panel lists it in words only. An analysis stored
  before `archive.18` is drawn from its excerpts, marked `sampled`, in steps wide
  enough for each to hold a sample, for a sample says nothing of the time after it. When an
  analysis is too large to store, its charts are cut before its excerpts.
- **Agents and critiques.** An agent narrates an analysis from its bundle.
  What the devices logged and showed is not part of what the check reads: a time
  or an ID found only there fails it, but prose that quotes a log line passes. Do
  not quote one, for every viewer of the run can read a critique and a dataset
  export carries it. The narration check has two versions, and `check_version` in
  its result says which decided. Version 2 decides when the request says
  `"check_version": 2`. A request that names none is decided by version 1 for one
  release, and `advisories` lists what version 2 rejects in it; after that release
  version 2 decides for all. Stored critiques keep the check they passed, and the
  panel marks each that passed only version 1, with how many things version 2 rejects.
  One that version 1 decided with no `advisories` passed both, and has no mark; one
  stored before there were two versions was read by version 1 alone, and has it. A
  controller checks at most four narratives at once; more wait for their turn.
  Version 2 reads the narrative one sentence or list item at a time:
  - A claim with a number, a time, a series' name or a causal word cites the IDs it
    rests on, in the same claim (`missing_citation`).
  - Its numbers, times, directions and names are of what it cites, in the right
    unit, sign and place: `from` is what a series was, `to` what it became, `by`
    how much it changed (`wrong_binding`, `unsupported_number`,
    `unsupported_time`). In a claim about a limit, `by` is how far the limit was
    passed. A claim with a number, time, direction or recovery cites one change, and
    one of the order of two changes cites both. A small number in words is read like
    its digits where it has a unit or counts what an analysis lists or a run has
    (hypotheses, series, devices, hosts and the like); other amounts in words are
    rejected. A list's own numbering is not checked. Times are UTC. A sentence or list
    item is read up to 400 words, where each number, name and punctuation mark counts
    as one; a longer one is refused (`unchecked_wording`), as are
    letters of a form that looks like others.
  - What the analysis decided (that it supports a cause, which hypothesis leads,
    whether the run is valid) is cited and held against it.
  - A cause is stated no more strongly than its hypothesis's confidence: `most
    likely caused by` for high, `consistent with` for medium, `coincided with` for
    low, and never `the root cause is` (`overstated_cause`). The claim names that
    hypothesis's cause (`wrong_signature`) and one of its symptoms. A sentence that
    names a cause and a series is read as saying that the one made the other,
    whatever its verb, unless it says one of the above, denies it plainly, or only
    says that the hypothesis leads or how sure it is. Such a word softens nothing for
    a verb elsewhere in the sentence (`coincided with resource pressure, which crippled
    it`), and a cause in a sentence of its own (`Resource pressure crippled it`) is one.
    Something that is no cause of the analysis's and `slowed` or `raised` a series is
    refused as well. A confidence in other words (`full confidence`) says at least high. A plain denial puts `not`,
    `never`, `cannot` or `unlikely` right before what it denies (`does not explain`,
    `is not the root cause of`, `is unlikely to have caused`) and denies all of it:
    `not the only cause`, `does not explain all of` and `is not unrelated to` are
    none. It may be of any series the claim cites, a symptom of the hypothesis or
    not. It takes back only the cause it denies, of the change the claim is about:
    `a resource pressure problem, not caused by the release` and `resource pressure,
    which did not cause a restart, is the problem` still say that resource pressure
    is the cause. So does a denial in an aside (`resource pressure, which does not
    explain it, is …`). Write the denial of a cause as its own sentence. Words such
    as `much` and `both` limit a denial only where they are of what is denied, not
    in a clause after it, unless that clause is no more than such a limit (`at
    least not by itself`, `except in part`, `at least not all the errors`); an
    amount with a verb of its own (`all of the pods were idle`) is of something
    else. A clause after a denial that speaks of the cause or the change may only
    deny too, tell who says so (`the logs confirm it`), or say when or whether a
    thing was (`it began later`), or end the sentence by saying that the change `has no
    supported cause` or that the denial `is supported by the logs`; any other verb is read as an effect (`it
    prolonged them`), and so is a clause joined by `and` or `but`. The change may be named by its series
    and what was seen of it (`the Login errors`, `the errors on Login`); `the Login
    restart` is another effect. A denial of the change itself (`did not increase`,
    `failed to rise`, `recovered instead of rising`, `nearly rose`) is refused beside
    the change it cites, and so is a change that is only supposed (`if it had risen`,
    `would have risen`). A sentence that begins with what to do is advice, and what it
    is to prevent or bring about is no claim (`Scale the service out to avoid the
    slowdown of …`). The check does not know every wording of a denial, so one that it
    lets pass is not shown to be true. A sentence with a change
    in it may deny only the recovery (`had not recovered`), that somebody stepped in
    (`recovered without intervention`) or a cause; any other denial goes in a sentence
    of its own. Where an analysis with several symptoms
    does not record which one its confidence is for, only `coincided with` is
    allowed.
  - No hypothesis is called proven, confirmed or certain, at any confidence and
    whether or not the sentence names a series (`overstated_cause`); that it is not,
    or is yet to be, may be said. A word of proof is taken to be of the cause unless
    it is of a denial (`it is certain that … did not cause …`; a denial with no verb,
    as in `the logs confirm resource pressure unrelated to the release`, only says
    which cause was proven), its own clause is of
    something seen (`the breach is confirmed, and …`), it leaves the result open
    (`the check that confirms or refutes it`), or the sentence is an order for a
    check (`profile cart-api to get proof of …`; `run data let us get proof of …`
    is none). A first word that is a thing too, as in `test runs`, is an order's verb
    where `the` or the like follows it (`check the metrics collected for proof of
    …`); where none does, any verb after it makes a statement (`test runs contain the
    data for proof of …`). A cause told as what was seen (`the breach is confirmed: resource
    pressure`) is called confirmed too, unless the words right on it say less: that
    it is a hypothesis, how it ranks, or that it is likely (`with resource pressure
    as the leading hypothesis`). Write other sentences of that kind with
    `would` or `could`.
  - A change that was there when its load level was first judged has no known start,
    so no time or order is accepted for when it rose, changed or began. That the
    series itself `was already higher at` a time may be said.
  - A change of a dependency's requests is not said to have begun before one of the
    symptom's results that may be of the same requests (**The symptom's own
    requests**), unless the analysis compared the two as measured apart.
  - A transaction or component named by one everyday word (Login, Search, Order) is
    read as that name in any claim that says how something moved, how much, when or
    why, in lower case too. Only `in order to`, and a claim that measures nothing,
    may use the word as prose, so write `look through the logs` where a transaction
    is called Search.
  - Opinions that hold none of these are not read, so a critique that passes is not
    thereby true.
  - **Known limits.** The check reads wording by rules, and some false causal claims
    pass at any confidence. After a plain denial, a noun or an adjective can give the
    cause its part back: `Resource pressure did not cause the Login errors, it was the
    driver of their growth` passes, and so do `the catalyst for their growth` and
    `instrumental in their growth`. A cause that is
    none of the analysis's passes where it is told by when it happened (`rose by 300 ms
    when the database crashed`), by a verb the check does not know (`the new release
    smothered Checkout`), or in a sentence that names no change (`The database fell
    over`). `TestNarrationClaimsKnownLimits` pins examples, not every such wording. A pass therefore means that the citations, numbers, times and directions
    hold and that no overstated cause was recognized, not that there is none; the
    panel says so above the critiques. The rules refuse some true sentences too. A
    change and a denial in one sentence (`was not slowed by the release`) must be said
    apart, an amount is written in digits with its unit rather than as `a third` or
    `ten times`, and an amount needs a word that says which way it moved. The name of a
    transaction that the bundle does not hold (`Refund`) is not known for one, so a
    claim about it is refused only for what else it says.

  Version 1 rejects a narrative that cites a reference ID
  (`anomaly-…`, `hypothesis-…`, `evidence-…` or the analysis ID) the bundle
  does not hold, a time or date no bundle time matches at the precision
  written, or a number no bundle number rounds to at the precision written.
  Bundle numbers count in their own unit and as nanoseconds in ms, s or min,
  milliseconds in s, and fractions in percent; integers up to ten count
  things and pass; a number joined to a word (`p95`) names something and is
  not checked. A critique is a narrative that passed the check, stored apart
  from the analysis with its author kind (`agent` or `analyst`), model and
  author, at most 100 per analysis; it never changes the assessment and
  goes with its run. The explain provider remains `deterministic-local`.
- **No AI write-ups.** APEX Load has no model write an analysis up. That was to
  follow only once the narration check accepted no false claim of an adversarial
  corpus, and it does accept some (see Known limits above), so the narrative of an
  analysis is always the one told from its data.
- **Clients.** `apexctl rca analyze --id RUN [--enrich] [--baseline-id RUN] [--browser-symptoms]`,
  `apexctl rca status --id RUN --analysis-id ID`, `apexctl rca show --id RUN`
  (`--format table` or `markdown` writes the response's `view` for people, with
  what the devices logged and showed; `json`, the default, is the response)
  and `apexctl rca bundle --id RUN --analysis-id ID`, and `apexctl rca eval`
  and `apexctl rca trial plan|add` for the evaluation corpus, and `apexctl rca
  trial candidates --project ID --out FILE` for the project's verdicts, in a file kept
  outside it (see the [corpus README](qa/rca-eval/README.md#candidates-from-analysts-verdicts)),
  and `apexctl rca trial promote --corpus DIR --candidates FILE --promotion FILE`,
  which records one of them as a field trial and fails when a second reviewer who
  names the same cause at the same place,
  independent evidence of the cause, the fault's window, the archive or the removal
  of customers' names is missing, or when anybody else named another cause
  ([Promoting a candidate](qa/rca-eval/README.md#promoting-a-candidate)); `--wait DURATION` (at most 10m) on `analyze`,
  `status` and `show` polls until the analysis ends (`show`: until an
  automatic analysis completes), and exits 3 (controller or transport
  failure) when a poll fails or answers with something unreadable, rather
  than printing the last state as if it were final;
  `apexctl rca mappings candidates|list|approve|reject|delete --project ID`
  decides mappings (`approve` and `reject` take `--candidate ID` or a pair, and
  `--revision` refuses if the decision changed since it was read);
  `apexctl rca metric-kinds list|set|delete --project ID` decides what metrics
  measure (`set --source ID --metric NAME --kind KIND`, with `--polarity`,
  `--bound`, `--unit` and `--revision`), and `kinds` lists the kinds; MCP tools
  `run_rca_analyze`, `run_rca_status`, `run_rca_assessment`,
  `run_rca_bundle`, `run_rca_check_narration`, `run_rca_critiques` and
  `run_rca_critique_add`, and `rca_mapping_candidates`, `rca_mapping_list`,
  `rca_mapping_get`, `rca_mapping_create`, `rca_mapping_update` and
  `rca_mapping_delete`.

Migration 125 adds `rca_verdicts` and `rca_accepted_causes`. Migration 126
adds `github_check_links.summary_analysis_id`, the analysis a completed
Check's summary was last published with.
The schema holds `rca_evidence_revisions`, `rca_analyses` (with its
`origin` column) and `rca_critiques` (added by pre-baseline releases 40, 42
and 55; the fresh baseline creates them). The project
analysis settings ride the project's settings JSON and need no release.

## Provisional readings of a run in progress

When a steady load level of a run ends, the controller that drives the run reads
that level once: what changed within it, which changed first and what might
explain it. The result is a **provisional reading**. It is a display aid only.
The analysis of the finished run's archive replaces it.

A project gets readings when its root-cause analyses are both computed and shown
(`root_cause.enabled` and `root_cause.present`). There is no separate setting.

**When one appears.** Levels are found with the rule the archive uses: load
within 5% of its mean, with no pause or missed interval, for about 90 seconds or
more (the first 30 are left out). The end of an authored stage at which the load
does not change is no boundary. A run whose
load is steady to its end gets no reading of its last level: an interval without
any VUser ends a level only once another interval follows it. A run that ramps
down first may get one. If a newer level ends while one is waiting, only the newer
one is read. A level the queue (64 runs) has no room for waits for a later
interval.

**What it uses.** The intervals the controller holds in memory (transactions,
load generators, devices and model latencies), read with the archive's own code,
and what the run's monitors have delivered. Every reading lists what it lacks:

- comparison with a baseline run
- comparison with the run's other loads: a level is compared with its own earlier
  intervals and with earlier levels at the same load, so a change that came with
  the load step, or in the level's first intervals, may not be found
- request-level evidence (calls, dependencies, errors and phases)
- approved system mappings
- monitor events, logs and traces, such as restarts, deployments and alerts
- monitor data that arrives later

It also names a monitor source it left out because that source could not be read
or holds more than one reading takes, and a source from which nothing was read for
the level: its collection may have failed, it may be polled too rarely, or its
data may not have arrived yet. A source set up to give no metric, such as
Kubernetes events, is not named there. It says when the run's oldest intervals are no
longer in memory. Changes that chance explains are not listed. A possible
explanation is never more than `low` confidence, whatever the evidence, and has no
probability.

**What it could judge.** A measurement needs 10 intervals to compare with (at
least 5 when they are long) and 3 more for a change to show in. Those with fewer in
a level are named under what is missing. When that is so of every transaction
measurement and nothing else changed, the level is `skipped`, not `nothing_found`:
a level of 90 seconds sampled every 10 seconds is too short, for example. A
measurement without one usable value in what was read of the level is named apart.
It may never have had one, such as the time to a first token of responses that are
not streamed. Its source may have stopped giving values. Or the source works, but
its values are too far apart for a level this short, or had not arrived when the
level was read; a longer level can help then. Earlier levels are not always read,
so the reading does not say which.
`nothing_found` means that no change was found, not that the run is healthy.

**Long levels.** The controller holds at most 3,600 intervals of a run, or 64 MiB.
When a level began before the first of them, the reading keeps the level's true
start and gives `level.read_from`, from when on it was read. If no change is found
there, the level is `skipped`, for an earlier change would be missed. Such a level
is never called valid: the load generators may have fallen short in the part that
was not read.

**What moved first.** Every change has the uncertainty of its start
(`onset_uncertainty_ms`). When more than one may have been first, `order_unclear`
is set, those have `may_be_first`, and the panel names no first one and says why. What is
measured on the run's own requests (see **The symptom's own requests**) and seems to
change before a transaction, an action or a device's launch or screen time does not
order the two, as they may be its own; what changed later is later. `pattern` says
that a change is no step: more variable (`dispersion`), in the slowest results only
(`tail`) or in `bursts`.

**Whether the level carried its load.** A live table counts rejected operations
and lost outcomes over the whole run, so a level is `suspect` only when one of them
is known to have been in it. When it may have been but the time is not known, or
part of what a table did in the level was not recorded (after a failover, for
example), the level is `unknown` and the table is named under what is missing. An
operation still under way counts for nothing.

What share of the results was dropped, and whether every device session
opened and kept its device, is only known from the archive. A level in which
results were dropped, or of a run with mobile devices, is therefore never called
valid: it is `unknown` unless something else is known against it.

**Limits.** A controller reads one level at a time, apart from the publication of
metrics, which never waits for it. A reading may take 5 seconds, and
128 MiB for its evidence, over 300 series of 3,600 points; its monitor reads may take
200 batches, 50,000 points and 2 seconds. The time is checked between database
calls, so one that does not answer can hold up later readings, but not the
dropping of old ones. Out of time or memory it keeps nothing it had found:
the reading is `skipped`, with the reason, and the level is not tried again. A
reading is at most 32 KiB.

**What it never does.** No stop rule, SLA, CI result, Check, notification, report,
critique, bundle, history or export reads one, and none is stored. Tests hold the
code to that (`TestRCAProvisionalIsNamedNowhereElse`,
`TestRCAProvisionalTypesAreUnreachable`).

**Where it is kept.** In the memory of the controller that drives the run: the
latest 5 readings of up to 64 runs. They are dropped when the run is deleted,
started again or moves to another controller, when the project turns the feature
off, once the run's own analysis completes, and 30 minutes after the run ends.
After a restart or a failover the next level to end gives the next reading, of what
the new controller saw of it. While a project's settings cannot be read, nothing is
dropped or shown: the route answers 503 and a level that ends waits.

**Where it is shown.** In Command Center, which is the live view of a run, as a
**Load level reading** panel marked **Provisional**. It shows the level and its
load, whether the load generators could carry it, what moved first, possible
explanations (always "Low confidence") and what is still missing. Earlier levels
are folded below the latest one. There is no panel until a level was read, only a line that says
when one comes, and neither in a project that does not show root-cause analyses.
Readings already on an open page stay there when the controller restarts or another
one takes the run over; a page opened later does not have them. A reading changes no run status and
raises no alert or notification. When the run ends, its report takes over from
Command Center and shows the analysis of the archive. Where run reports are turned
off, Command Center keeps the panel until such an analysis completes, or for 30
minutes, and then shows the analysis in the run's banner. In a project without
automatic analysis someone has to request it. On a page whose
controller does not drive the run, only readings that arrive while the page is open
are shown.

`GET /api/v1/tests/{id}/provisional-analysis` returns them, and each is sent to the
run's viewers as an `rca_provisional` WebSocket message. See the
[API user guide](API_USER_GUIDE.md).

## Baseline comparison

Open **Baseline Comparison** (or **Compare**) on an archived run. Choose up to five independently pinned runs; pins in the same release remain independent. The picker defaults to the same scenario, with an explicit option for other scenarios in the application. Failed and aborted references remain visibly qualified.

Apply the selection to create an immutable assessment. The persistent context shows its load range, matching tolerance and measurement-window settings. Changing controls creates a draft; existing findings and exports continue to describe the saved assessment until you apply again. Permanent links and JSON, CSV, HTML, PDF and Word exports carry the comparison ID. Scenario editors can save shared policies with revision conflict checking.

### Reading evidence

Start with findings, then search the transaction matrix or switch to Resources and Setup differences. Open a row to inspect values, matched windows, coverage, evaluation rules and archived evidence. The load chart shows each selected plateau; the separate elapsed-time chart retains each run's own clock. Resource changes are contemporaneous evidence, not transaction-level attribution.

Transactions match group, protocol and name within one population. Named transactions, requests/actions and legacy populations remain separate. Copied groups need unambiguous identities or explicit one-to-one mappings. Percentiles are calculated from successful events using a mergeable distribution, never by averaging reported percentiles.

Stable observed plateaus exclude recorded pauses, idle/baseline phases and the first 30 seconds; at least 60 seconds must remain. A missed interval ends a plateau; the few milliseconds by which a summary's timestamp can sit off its measured window do not. Matching prefers exact loads, otherwise the closest within the configured tolerance (5% by default), with increasing and decreasing stages separate. Group load aligns transactions; total load aligns resources unless explicitly mapped to a group. Workload mix and setup differences qualify the assessment.

Default changes: latency 10% **and** 10 ms; throughput 10%; errors 1 percentage point; resources 20% in either direction. Mean/P95 require 100 successful samples, P99 1,000; resources require 10 samples and 80% coverage. Zero references have absolute differences with percentage unavailable. Lower resource usage is not automatically an improvement. Rules are advisory and do not alter recorded SLA or acceptance outcomes.

### Workload qualification

Each assessment carries a `workload` block: the current run's offered workload and, per baseline, a status of `qualified`, `partial` or `unqualified` with reasons. The key comes from the run's frozen start configuration: each group's arrival model (closed VUsers, open arrival rate, or goal-oriented target rate), its planned load levels, the planned mix, pacing and think time, disclosure-safe script digests and a digest of the other runtime overrides.

A baseline is unqualified when the arrival model or load unit changes, a group's number of planned levels changes, any level differs by more than 5%, or the planned mix moves by an L1 distance above 0.05 (`arrival_model_changed`, `levels_changed`, `offered_load_changed`, `mix_changed`). It is partial when the load matches but pacing, a script or the runtime configuration changed (`pacing_changed`, `script_changed`, `config_changed`), or when something cannot be confirmed. Runs archived before keys were frozen get a key derived from recorded provenance, which lacks the arrival model and script digests, so they are at best partial. Achieved throughput is reported beside the status as an outcome; it never qualifies a baseline. The block is advisory and does not change matched windows, row qualifications, findings or the verdict.

### Monitoring and historical limitations

Only archived resources and frozen dashboard captures are read. Historical comparisons never query current monitoring. Known source identity, units, metric kind and labels must match, or an operator must explicitly confirm a mapping. Sum/mean/max aggregation uses aligned contributing instances; incomplete intervals reduce coverage. Counters are converted to rates before instance aggregation and reset intervals are excluded. Instance counts are displayed.

New captures include versioned fingerprints of disclosure-safe configuration and optional metric definitions. Existing IDs do not establish content equality. Older archives, absent units, unknown metric semantics, missing windows and insufficient samples remain explicit evidence gaps. Archive and comparison budgets are bounded; exceeded limits fail explicitly rather than silently replacing or dropping selected runs. Large comparisons may need fewer selected runs or narrower measurement windows.

See the generated [OpenAPI contract](swagger.yaml) and [endpoint catalog](api-endpoint-catalog.json) for candidate, snapshot and policy interfaces. Saved assessments are scoped to the current project and application and recheck all referenced runs on access/export.
