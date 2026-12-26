# Root-cause evaluation corpus

Status: harness built; corpus not collected

This directory holds the labelled runs that the root-cause engine is
to be calibrated and judged on. Its accuracy counts as shown once a replay of the
held-out split meets the release bars below. No
trials have been collected yet. They need the reference system under test
and fault injection described in [Collecting trials](#collecting-trials).

## Layout

| Path | Holds |
| --- | --- |
| `manifest.json` | `apexload.rca_eval_manifest.v2`: one entry per trial |
| `assessments/<trial>.json` | The trial's assessment: bare, or an analysis or bundle response |
| `discards.jsonl` | One line for each attempt the collector threw away, and why |
| `ledger.json` | `apexload.rca_eval_ledger.v1`: every time the held-out trials were scored ([Held-out ledger](#held-out-ledger)) |
| `scores/<date>-<split>.json` | `apexload.rca_eval_scores.v2` results worth keeping |

Run archives stay in the data directory of the controller that ran them. The
corpus refers to them by run ID and pins what they hold by digest.

## Trial labels

Each trial records:

- `id` and `seed`. The seed fixes the split; both are unique.
- `class`: the injected fault class, or `healthy` for a control.
- `case`, optional: `misleading_correlation`, `missing_evidence` or
  `generator_bottleneck`.
- `run_id`, `target_entity`, `fault_start` and `fault_end`.
- `baseline_run_id`, optional: the run a replay compares the trial's levels
  with.
- What the right answer is, at least one per fault trial:
  - `expected_signature`: the signature that should rank first. When
    `target_entity` is set, the hypothesis must also be about it, matched
    against the graph nodes its evidence measured, by node ID or by the
    entity ID that ends one. A workload (`workload:shop/orders`) stands for its
    pods too. Without one the place is not judged, which is a corpus gap. It is
    short for one entry with the role `root` in
    `expected_signatures`, and a trial has one or the other.
  - `expected_signatures`: for several faults at once, or a fault with known
    consequences. Each has a `signature`, a `role` (`root` for what was
    injected, `consequence` for what that brings about), and optionally a
    `target_entity` and its own `fault_start`. At least one is a root.
    `expected_match` says whether `all` of the roots must be found (the
    default) or `any`, where several signatures are right.
  - `expected_outcome`: for a missing-evidence trial, usually
    `insufficient_evidence`.
  - `expected_validity`: for a generator bottleneck, `suspect` or `invalid`.

  Controls expect no signature.

  An `apexload.rca_eval_manifest.v1` manifest, which has only
  `expected_signature` and no `targets`, `providers`, `origin`, digests, `faults`
  or `lab`, is still read. Adding a trial to one makes it v2. A run is one trial's
  only.
- `targets`, optional: what the fault is known to change, each with an `entity`
  (matched as `target_entity` is, for instance a transaction's name) and a
  `role`: `symptom` for what the run's users saw of it, `cause` for what the
  fault acted on. What a root is about is a cause target already. Only
  [detection](#detection) is judged by them. A controlled fault trial that expects a
  root and has no `symptom` target is a corpus gap, as calibration needs both.
- `providers`, optional: whose evidence the run has, by their lower-case names
  (`prometheus`, `dynatrace`).
- `origin`, optional: `controlled` (the default) for a fault injected on purpose
  or a control beside one, `field` for a run whose cause was established after
  the fact. Field trials have their own row in `per_origin` and count toward no
  other measure, minimum or bar.
- `field`, for a `field` trial and only one: what its label rests on
  ([Promoting a candidate](#promoting-a-candidate)). The manifest is not valid
  when any of it is missing.
- `evidence_digest`: the digest of the archive evidence the trial's analysis read
  (its `inputs.archive`), and `baseline_evidence_digest` that of its baseline. A
  replay of anything else fails, and so does scoring an assessment that read anything
  else, or a baseline where the trial has none. A controlled trial without them is a
  corpus gap.
- `read_beside`, optional: the digests of what the trial's analysis read beside the
  archives: what the providers answered after the run (`enrichment`) and the project's
  mapping and metric-kind decisions. They cannot be pinned, so the scores count, as
  `other_evidence`, the trials whose assessment read something else.
- `replayed_digests`, written by a replay: what the replaying engine takes a pinned
  digest to be, by the pin, where an earlier engine took it to be something else.
- `faults`, optional: the fault journal's entries the labels were taken from, each
  with its `id`, `kind`, `target`, `parameters`, `applied_at`, `cleared_at`,
  `verified` and `clear_verified`. A control has one too, of the kind `healthy`.
- `lab`, optional: the lab's `run_id` and the plan's `plan_sha256`.
- `assessment`: the trial's assessment file, inside this directory, and no other trial's.
- `split`, optional. When recorded, it must equal the seed's split.

## Split

A trial's split is fixed by its seed before any tuning. The first eight
bytes of the seed's SHA-256, modulo 100, below 30 calibrate (`calibration`);
the rest are `held_out` (`rca.EvalSplit`). Calibration tooling reads only the
calibration split (`EvalManifest.TrialsIn`). The harness scores held-out
trials only when asked to, with `--split held_out` or `--split all`.

## Minimums and release bars

| Measure | Bar |
| --- | --- |
| Fault classes | at least 8, each with at least 20 trials |
| Healthy controls | at least 100 |
| Special cases | at least one fault trial each of misleading correlation, missing evidence and generator bottleneck |
| Labels | a `target_entity` for every root and every consequence, and a `symptom` target, in each fault trial that expects a root |
| Top-1 recovery on held-out controlled faults | ≥ 80% |
| Top-3 recovery on held-out controlled faults | ≥ 90% |
| Unsupported high-confidence conclusions | 0 |
| False attribution on healthy controls | ≤ 5% |

A trial counts for top-1 when its first hypothesis is an expected root, and for
top-3 when one is within the first three. Where all of `n` roots must be found,
top-3 needs every one within the first `n` + 2. A labelled consequence counts
for neither, but at high confidence, in the place its label gives, it is no wrong
conclusion either.

The minimums are judged on the whole corpus, both splits, whichever split
is scored. The scores also report abstention, per-class recall, agreement
with expected outcomes and validity verdicts, how often each special case
got its right answer, and onset error. Onset
error is given as the share of top-1 recoveries whose earliest cause began
within one minute of the fault, plus its median and 90th percentile. Every
share of trials carries a Wilson 95% interval. A wrong conclusion is any high-confidence
hypothesis on a control, or one that a fault trial expects, by signature and place,
neither as a root nor as a consequence. A trial whose label does not say which hypothesis is right
(only a validity verdict, say) is left out. An assessment that lost hypotheses to a size limit
(`hypotheses_cut`) may have lost a wrong one: unless it lists one, its trial is left
out of that rate, the bar is not met and the corpus is not ready. `multi_fault` and
`reliability`'s `listed` leave it out too. Save the whole analysis, not a bundle. False attribution is a control whose outcome is `supported`.

## What the scores say

Top-1 alone does not say whether an error came from detection, ranking or
confidence. These do:

| Measure | Meaning |
| --- | --- |
| `precision` | Of the outcomes that are `supported`, controls and trials that expect no hypothesis included, the share whose first hypothesis is an expected root. Trials whose label does not say what is right are left out |
| `false_onsets`, `missed_onsets` | [Detection](#detection), whatever was made of what it found |
| `multi_fault` | [Several faults](#several-faults) and what follows from them |
| `reliability` | [How far a stated confidence can be believed](#reliability) |
| `per_class`, `per_provider`, `per_origin` | The same measures for the trials of one class (the controls are the class `healthy`), provider or origin, each with its counts. A trial with several providers counts in each of their rows, so the rows do not add up |

A measure with nothing to take it of is left out, never given as 0, and listed in
`gaps` as `not measured: …`. Such a gap does not count against `corpus_ready`,
which is about the minimums above and about one engine version.

### Detection

| Measure | Meaning |
| --- | --- |
| `false_onsets` | Changes found where nothing had been injected, per series-hour judged: at any time in a healthy control, and before the fault in a fault trial. Given for `all`, for the series that are a `symptom` or a possible `cause`, and for `healthy_controls` and `before_fault` |
| `missed_onsets` | The share of fault trials in which no labelled target changed between the fault's start and one minute after it, for `symptom` and `cause` targets apart. One of a trial's targets is enough. An onset's uncertainty is allowed on both sides |

- The judged time is the assessment's `detection.judged_series_seconds`, that of
  provider events from five minutes before the first load level on. Every onset is
  counted against the time it was found in. A series
  judged against the run itself and against a baseline counts twice, as it may be
  wrong twice. A fault that began inside one of its slices takes an even share of
  that slice.
- Changes set aside as chance (`fdr_rejected`) are neither false onsets nor
  detections. What bends with the load (scope `level`) is not tested over time
  and is neither a false onset nor a detection. Detail and context series are not
  counted.
- Changes after the fault's start, its recovery included, are never false.
- Series change together, so no interval is given for `false_onsets`.
- An assessment that was cut to fit a size (`assessment_trimmed`, or a cut
  bundle) or a count (`anomalies_truncated`) may have lost changes, and one of an
  engine before v14 does not say how long it judged. Those trials are left out
  and counted in `detection_unscorable`.

### Several faults

`trials` are those with two roots or more, all of which must be found: one fault with
its consequences has nothing to be told apart from. `secondary_trials` are those that
expect two signatures or more, consequences included.

| Measure | Meaning |
| --- | --- |
| `fault_recall` | The share of the roots found, each within the first `n` + 2 where the trial has `n` |
| `root_precision` | Of the hypotheses that follow from no other (no `secondary_to`), the share that are an expected root |
| `secondary_accuracy` | Over `secondary_trials`: of the hypotheses that name a `secondary_to` or are an expected consequence, the share that are both, and whose `secondary_to` leads back to an expected root |

## Reliability

`reliability` in the scores says how far a stated confidence can be believed.
Only a trial's first hypothesis counts, so one trial is one observation. It is
right when the trial expects it, by signature and place, as a root or a consequence. On a
healthy control, or a trial that expects no supported hypothesis, any is wrong.
Trials that expect only a validity verdict or a `supported` outcome do not say
which hypothesis is right and are counted as `unlabelled`.

| Measure | Meaning |
| --- | --- |
| `words` | For `high`, `medium` and `low`: trials, how many were right, and the precision with its Wilson 95% interval. Below 10 trials the status is `not_measured` and no precision is given |
| `words[].target`, `target_met` | What the precision should be to begin with: 0.90 for `high`, 0.60 for `medium`. No release bar |
| `words[].listed`, `matching`, `matching_share` | Every hypothesis with the word, whatever its rank, and those that match any label. Those of one trial are not independent, so no interval is given |
| `words_ordered` | Whether no word was right more often than a stronger one, of those measured |
| `bins` | The trials in five bins of about equal count, by `basis`: the share right in each. Equal values are never divided, so bins can differ in size or be fewer |
| `brier_score` | Mean squared distance between the stated probability and what was true |
| `calibration_error` | Mean distance between each bin's stated probability and its share right, weighted by its trials |

Until the engine has a confidence model, hypotheses state no probability. The
`basis` is then `score`, which only shows whether higher scores are right more
often, and the last two are absent. They are absent too when only some of the
assessments state one.

### Fitting the confidence model

```bash
apexctl rca confidence fit --corpus docs/qa/rca-eval --model-version confidence.v1 --out pkg/rca/confidence_model.json
```

No model has been fitted, because there is no corpus: `pkg/rca/confidence_model.json`
is `null` and the engine says `confidence_uncalibrated`. The command refuses a corpus
that does not meet the minimums above, an assessment of another engine version than
its own build's, and one whose words another model already lowered.

| Step | How |
| --- | --- |
| Observations | The first hypothesis of each controlled trial, right or wrong as `reliability` counts it. One trial is one observation |
| Curve | `1/(1+e^-(intercept + slope × score))`, fitted to the calibration split. The slope, of scores in standard deviations, has a ridge penalty of 1, so perfectly divided trials do not make it infinite. With no wrong trials, no right ones, one score for all, or a slope that is not positive, there is no model |
| `high` | The lowest probability from 0.90 up, at or above which at least 90% of the calibration trials were right, with a lower end of the Wilson 95% interval of at least 0.75. It takes 12 trials without a wrong one, 36 of 40, or the like |
| `medium` | The same from 0.60 up, with 60% and 0.45 |
| No such probability | The word is never given |
| Precision of each word | From the held-out split, with the words the model leaves them; absent below 10 trials |

It writes the model to `--out` and prints it with what the calibration trials show for
each word and the `reliability` of both splits: Brier score, five bins, calibration
error and precision per word. That of the calibration split flatters the model.
Reading the held-out trials is an evaluation by them, so it is logged in
[`ledger.json`](#held-out-ledger) first. Where a lowered word leaves another
hypothesis with a stronger one, that is taken to rank first; only a replay with the
model built in shows the exact order.

The engine reads the file when it is built, so its version changes. Replay the corpus
with it and score the held-out split. A later change to how the engine scores makes
the model stale: it is set aside, and analyses say `confidence_model_stale` until it
is fitted again.

## Running the harness

Score saved assessments of the calibration split:

```bash
apexctl rca eval --corpus docs/qa/rca-eval --split calibration
```

Replay the held-out split with the controller's current engine, then score
it and fail unless the corpus is ready and every bar is met. `--require-bars`
accepts only the held-out split:

```bash
apexctl rca eval --corpus docs/qa/rca-eval --split held_out --replay --api https://controller.example --require-bars
```

The same manifest and assessments always give byte-identical scores. A
replay re-analyzes each controlled trial's frozen run archive. Its assessments are saved
in the corpus together, once every trial is in and, for held-out trials, the ledger
would take them. Until then the corpus is as it was. The ledger has them once they are
saved, so a replay whose assessments could not be saved spends no evaluation. When they were
saved and the ledger was not, because it could not be written or the command was
stopped in between, run the same command without `--replay`: that logs the result there
is, which another replay would replace. Field trials are left out, as their runs
may be on another controller: `--replay --field` replays them, and scores them alone. A
replay fails when the run or its baseline is gone, when an
archive no longer matches the hashes its manifest records, or when its evidence
digest is not the pinned one. A pin made under an earlier engine still holds: the
controller also states what earlier engines took the digest to be. The project's
mapping and metric-kind decisions and what its providers answered after an analysis
(`enrichment`) are not pinned, and a replay reads today's. It warns when they are not
those of `read_beside`, and the scores count such trials as `other_evidence`.
Scores list each engine version the controlled trials' came from; a mix of versions is a corpus gap,
and held-out assessments of more than one are not scored at all.

Each bar states what was counted (`rate`) with its Wilson 95% interval, and a
failed gate prints it beside the result. Read it: no wrong high-confidence
conclusion in 70 trials still allows a true rate of about 5%.

### Held-out ledger

The held-out trials are a fair test only while nobody tunes by them, so an engine
version is judged by them once. `--split held_out` and `--split all` write the
engine version, time, digests of the controlled held-out labels and of their assessments, and the
bars to `ledger.json` before they show anything. The same result again changes
nothing, and neither does a change of how assessments are scored. Another result of an engine version that is listed is refused, whether the
assessments or the held-out trials changed: it needs a new version, which any change
of the engine or its parameters makes. Collect the whole corpus before the first
evaluation: while it is short of a minimum, both are refused unless `--unfinished` says
that the engine version's one evaluation is to be spent on it. The same goes for
assessments that are not fit to be judged by, such as one that lost hypotheses to a size limit. Field trials are not part
of an evaluation, and may be promoted later. Commit the ledger with the assessments. Calibration trials may be scored
as often as wanted, and added later.

The ledger keeps honest people honest. Nothing stops anyone from deleting an entry,
which the file's history shows.

### Accuracy gate

`.github/workflows/rca-accuracy.yml` runs each Monday and on request:

```bash
apexctl rca eval --corpus docs/qa/rca-eval --gate
```

It scores the committed held-out assessments and changes nothing. It fails when:

- the corpus is still being collected (`no corpus`), which is so today: it is short of a
  minimum above, and no engine was ever judged by it. The weekly run then only warns
  that nothing was judged; one on request fails. From the first evaluation in the
  ledger on, a corpus that lacks anything is a failure like any other;
- there is no `ledger.json`: the committed corpus has had one from the start, and
  without it nothing says that no engine was judged yet;
- the corpus is not ready or a bar is not met;
- the assessments are of another engine version than the build's, archive adapter
  included: replay them on the lab host after each change of the engine;
- an assessment did not read the evidence its trial pins, or lost hypotheses to a size
  limit;
- the evaluation is not in `ledger.json`, or is there with other assessments.

It replays nothing, because the run archives are on the lab host only.

Until then no workflow measures the engine's accuracy. `go test ./pkg/api` runs three
seeds of each [synthetic run](../TEST_PROGRAM.md) in every CI run. These are only run by
hand, by `scripts/run-optin-suites.sh --all` or as the test program says, so a change of
the engine can break them and leave CI green:

- all 50 seeds (`APEXLOAD_RCA_SYNTHETIC`), and with them how many of the 50 each run may
  miss or be misled on;
- the real runs, from capture to assessment (`APEXLOAD_RCA_E2E`).

## Calibrating

`TestRCACalibration` in `pkg/api` compares engine parameters (`rca.Params`) over the
archives of the calibration trials. It runs on the lab host, with the lab's
controller stopped:

```bash
APEXLOAD_RCA_CALIBRATION=docs/qa/rca-eval \
APEXLOAD_RCA_CALIBRATION_DB=/lab/apexload.db \
APEXLOAD_RCA_CALIBRATION_NULL_TABLES=/lab/null-tables \
APEXLOAD_RCA_CALIBRATION_OUT=/lab/calibration.json \
go test ./pkg/api -run '^TestRCACalibration$' -count=1 -timeout 24h -v
```

It uses the controlled calibration trials alone: a field trial's archive may be on
another controller, and nothing is fitted to field trials. It fails with `no corpus`
when the manifest has none, and refuses to
read a held-out one, also as the baseline of a calibration trial or one of the runs of
its rolling baseline. A manifest in which a calibration trial names a held-out trial's
run as its baseline is not valid. It works on a copy of the database and only reads the archives,
which must be whole and hold the evidence the trials pin. Set
`APEXLOAD_RCA_CALIBRATION_WORKDIR` to the directory the controller ran in when its
archive directory was a relative path. All calibration evidence is held in memory.

While the corpus is below its own minimums, or its calibration split holds fewer than
3 controlled trials of a class or 15 controls (half of its share of those minimums), the report says `"usable": false` and names
what is lacking in `gaps`. It then compares every candidate with the defaults and
chooses none, as one trial that falls otherwise by chance could decide a value.

It tries one group of parameters after another, each from what the groups before it
chose:

| Order | Parameters | Tried |
| --- | --- | --- |
| 1 | Alarm threshold (`cusum_h`) | 5, 6, 8 |
| 2 | Effect floors, together | 0.5, 1 and 2 times |
| 3 | Lead margin | 2, 5 and 10 minutes |
| 4 | Validity: the room left below the CPU, memory and port limits, then the time lost to steal, throttling and collection | 0.5, 1 and 2 times each |
| 5 | Knee ratio | 2, 3, 4 |
| 6 | Each signature weight | 0.75, 1 and 1.25 times its default |

The candidate with the fewest false onsets per series-hour is chosen, provided it
misses no more than 2 points more of the symptom onsets, or of the cause onsets, than
the defaults do, and leaves no more trials unscorable. Between equals, fewer wrong
high-confidence conclusions decide, then less false attribution, then better validity
agreement, top-1 and top-3; else nothing changes. Lead margin, validity, knee ratio
and weights do not change what detection finds, so only those later measures tell
their candidates apart. How long before the first load level events are read, and how
long a stretch of habit is, is a constant of its own (`EventLead`, five minutes): a
candidate lead margin of 10 minutes sees no event earlier than that, and neither would
the engine that adopts it. The trials need `symptom` and `cause` targets, or
the test fails: missed onsets could not be judged.

An alarm threshold needs a table of what chance gives at it, or no change is set aside
as chance. `pkg/rca/fdr_null.json` is the default's, and serves every relative floor.
Make those for 5 and 6 first. Each took under five minutes on a laptop with 14 cores:

```bash
for h in 5 6; do
  APEXLOAD_RCA_NULL_TABLE=write APEXLOAD_RCA_NULL_TABLE_H=$h \
  APEXLOAD_RCA_NULL_TABLE_OUT=/lab/null-tables/fdr_null_h$h.json \
  go test ./pkg/rca -run TestNullTable -timeout 60m
done
```

The test names every table that is missing before it compares anything. Make them again after
any change of the detector: a table made for other parameters is refused, but one made by
an older detector with the same parameters is not noticed.

`TestRCACalibrationCompletesOnASmallCorpus` goes through all of this with two generated runs
in seconds. It shows that calibration finishes, and nothing about which values are good.

The result is a report, and no parameter changes. With few trials the best of many
candidates is partly luck, so weigh its interval before adopting it. To adopt
values, change the defaults (`DefaultDetectParams`, `DefaultValidityRules`,
`DefaultWeights`, `LeadMargin`, `KneeSlopeRatio`) and the version that names them
(`DetectParamsVersion`, `ValidityRulesVersion`, `signatures.Version` or
`EngineVersionBase`), and write the null table and
`pkg/rca/testdata/assessments.golden.json` again. Then replay the corpus, and score
the held-out split once.

## Collecting trials

Collecting trials needs a non-production reference system.
[`scripts/rca-lab/collect.py`](../../../scripts/rca-lab/README.md#collecting-trials)
runs the trials of a plan and records each with `apexctl rca trial add`.
Labels come from the plan and the lab's fault journal only: they are fixed before
the run is analyzed, and nothing the engine says is one.
[`scripts/rca-lab`](../../../scripts/rca-lab/README.md) is the system: a gateway, a
service, PostgreSQL and Kafka on a kind cluster, with Prometheus and an
OpenTelemetry Collector, and eleven faults and two controls that a probe independent
of the engine verifies. It writes the fault journal that a trial's labels come from.
It has run live, and its [README](../../../scripts/rca-lab/README.md) says what was seen of
it; no trial of this corpus is from it yet. It has no Dynatrace agent or Elasticsearch
logs. Fault trials and healthy controls are interleaved on the shared
environment. The set also includes misleading-correlation, missing-evidence
and generator-bottleneck cases. For the last, the lab
[limits the CPU of the load generator's container](../../../scripts/rca-lab/README.md#a-saturated-load-generator),
which you name, and leaves the system alone. Every provider the corpus uses needs a
qualification record in [`../qualification`](../qualification).

### Candidates from analysts' verdicts

`apexctl rca trial candidates --project ID --out FILE` writes the verdicts analysts gave
a project's analyses to a new local file (`apexload.rca_trial_candidates.v1`), readable by
its owner only. It adds nothing to this corpus: it refuses a file in a corpus directory
or in any Git repository, because customers' systems, devices and people can be named in
it.

A candidate is not a trial. Its `needs` list what it lacks: a second reviewer who judged
on their own, evidence of the cause that is not from the analysis, the fault's start and
end, the run's archive, and customers' names removed. `disputed` marks one that another
analyst contradicts. Who gives, by its signature, a cause that a person confirmed
contradicts no other confirmed cause: one may be the consequence of the other. A cause in
somebody's own words beside a confirmed one is not marked for that, as only a reader can
tell whether it is the same. Customers' archives never enter the repository.

### Promoting a candidate

```bash
apexctl rca trial promote --corpus docs/qa/rca-eval --candidates FILE --promotion FILE --api https://controller.example
```

It records the candidate's run as a trial with the `origin` `field`, which counts
toward no release bar. The promotion file adds what the candidates lack. It lists the
names that were removed, so it is refused, as the candidates file is, in a corpus or
in any Git repository:

```json
{
  "schema": "apexload.rca_trial_promotion.v1",
  "analysis_id": "rca-1",
  "reviewers": [
    {"name": "Ann Example", "as": "analyst-1", "independent": true},
    {"name": "Bob Example", "as": "analyst-2", "independent": true}
  ],
  "cause_evidence": [{"kind": "incident_record", "reference": "INC-17", "shows": "the pool at its limit"}],
  "removed_names": ["Example & Sons"],
  "trial": {
    "id": "field-pool-001",
    "class": "pool_exhaustion",
    "expected_signatures": [{"signature": "pool_exhaustion", "role": "root"}]
  }
}
```

It fails and records nothing when any of these is missing:

| Needed | How it is judged |
| --- | --- |
| A second reviewer | Two people whose verdicts in the candidates name each root the trial expects (one of them, where `any` is right) at the same place, by its signature or in their own words, both `independent`: they judged without knowing the other's verdict. Verdicts of service accounts and imported ones do not count, and neither does a disputed one. Where the trial expects no signature, all the reviewers have to name one cause. `name` is the candidates' name for the person, `as` the corpus's |
| One place | A confirmed hypothesis puts the cause at the candidate's `target_entity`. A root's `target_entity` has to be there, by whole ID or by the entity ID that ends it, for each reviewer who confirmed one, and at least one reviewer has to have named a place, so or in their own words. Where the recorded run calls the place something else, `places` in the promotion file says so: `{"service:acme-orders": "service:orders"}` |
| Evidence of the cause that is not from the analysis | At least one `incident_record`, `change_log` or `metric`, with a reference that is not the analysis itself |
| A known fault window | `fault_start` and a later `fault_end`, of a listed reviewer's verdict on a root or in their own words, or of `trial`, that overlap the run. A window given with a consequence is not taken, and where the reviewers give different ones, or one gives only a start and it is another, `trial` has to say which is right |
| A retained archive | The controller has the run's archive, it matches its own hashes, and it holds the evidence that the reviewers' analysis read. Its digest is pinned. `run_id` names another run than the candidate's, where a cleaned copy is what is kept; the trial's `field` then has the `reviewed_run_id` and its `reviewed_evidence_digest`. No other trial may have either run |
| Customers' identifiers removed | None of `removed_names`, nor a reviewer's `name` as a whole word, is in the trial or in the assessment, in capitals or not. In a script without spaces between words, such as Chinese, Japanese or Thai, and in Korean, a reviewer's `name` is refused inside a longer word too |

A program cannot tell whether the reviewers were independent, whether the evidence
shows the cause, whether a cause in somebody's own words is the one the trial expects,
whether the run `run_id` names is a copy of the reviewed one, or whether
`removed_names` is complete: whoever promotes the candidate answers for those. Anybody
who named a cause and is not listed as a reviewer stops the promotion, unless they named
one the trial expects, by its signature alone, and put it nowhere else than the reviewers
do. So does a listed reviewer who puts a root elsewhere than another, or who gives as the
actual cause what the trial has as a consequence. A candidates file marked `truncated`
is refused, as a verdict that names another cause may be missing from it: the export has
the project's newest 1000 verdicts, so nothing can be promoted from a project with more. Only the names listed are looked for, and only in what
enters the corpus, not in the archive's other files. Of the analysis, only the
assessment is saved, without device logs. The run may have failed. A replay
(`apexctl rca eval --replay`) saves a new assessment, which can name what the old one
did not, and has no list of names to look for: it warns, and whoever commits the
assessment searches it for them first. The rest of
`trial` is as in [Trial labels](#trial-labels), and the seed is `field/` and the ID.

Verdicts are of the runs somebody chose to judge, usually after reading the analysis.
No share of them is an accuracy rate.
