# Root-cause evaluation corpus

Status: harness built; corpus not collected

This directory holds the labelled runs that the root-cause engine is
calibrated and judged on (WP3.9, G26 and G29). Gate D-b opens when an
immutable replay of the held-out split meets the release bars below. No
trials have been collected yet. They need the reference system under test
and fault injection described in [Collecting trials](#collecting-trials).

## Layout

| Path | Holds |
| --- | --- |
| `manifest.json` | `apexload.rca_eval_manifest.v2`: one entry per trial |
| `assessments/<trial>.json` | The trial's assessment: bare, or an analysis or bundle response |
| `scores/<date>-<split>.json` | `apexload.rca_eval_scores.v1` results worth keeping |

Run archives stay in the archive store as frozen evidence revisions; the
corpus refers to them by run ID.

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
    entity ID that ends one. It is short for one entry with the role `root` in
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

  A `apexload.rca_eval_manifest.v1` manifest, which has only
  `expected_signature`, is still read.
- `assessment`: the trial's assessment file, inside this directory.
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
| Special cases | at least one each of misleading correlation, missing evidence and generator bottleneck |
| Top-1 recovery on held-out controlled faults | ≥ 80% |
| Top-3 recovery on held-out controlled faults | ≥ 90% |
| Unsupported high-confidence conclusions | 0 |
| False attribution on healthy controls | ≤ 5% |

A trial counts for top-1 when its first hypothesis is an expected root, and for
top-3 when one is within the first three. Where all of `n` roots must be found,
top-3 needs every one within the first `n` + 2. A labelled consequence counts
for neither, but at high confidence it is no wrong conclusion either.

The minimums are judged on the whole corpus, both splits, whichever split
is scored. The scores also report abstention, per-class recall, agreement
with expected outcomes and validity verdicts, how often each special case
got its right answer, and onset error. Onset
error is given as the share of top-1 recoveries whose earliest cause began
within one minute of the fault, plus its median and 90th percentile. Every
rate carries a Wilson 95% interval. A wrong conclusion is any high-confidence
hypothesis on a control, or one whose signature a fault trial expects neither as a
root nor as a consequence. False attribution is a control whose outcome is `supported`.

## Reliability

`reliability` in the scores says how far a stated confidence can be believed.
Only a trial's first hypothesis counts, so one trial is one observation. It is
right when the trial expects its signature, as a root or a consequence. On a
healthy control, or a trial that expects no supported hypothesis, any is wrong.
Trials that expect only a validity verdict or a `supported` outcome do not say
which hypothesis is right and are counted as `unlabelled`.

| Measure | Meaning |
| --- | --- |
| `words` | For `high`, `medium` and `low`: trials, how many were right, and the precision with its Wilson 95% interval. Below 10 trials the status is `not_measured` and no precision is given |
| `bins` | The trials in five bins of about equal count, by `basis`: the share right in each. Equal values are never divided, so bins can differ in size or be fewer |
| `brier_score` | Mean squared distance between the stated probability and what was true |
| `calibration_error` | Mean distance between each bin's stated probability and its share right, weighted by its trials |

Until the engine has a confidence model, hypotheses state no probability. The
`basis` is then `score`, which only shows whether higher scores are right more
often, and the last two are absent. They are absent too when only some of the
assessments state one.

### What waits for the corpus

- Fitting the model (two parameters, on the calibration split only) and choosing
  the least probability for each word. No fitting code exists yet.
- The precision of each word, from the held-out split.
- Writing both to `pkg/rca/confidence_model.json`, which is `null` until then.
  The loader checks the file. A model of another scoring fingerprint is not
  used, and analyses say `confidence_model_stale` until it is fitted again.

## Running the harness

Score saved assessments:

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
replay re-analyzes each trial's frozen run archive. Scores list each engine
version they came from; a mix of versions is a corpus gap.

## Collecting trials

Collecting trials needs a non-production reference system: a gateway, a
service, a database and Kafka, with Dynatrace or OpenTelemetry agents and
Elasticsearch logs. Faults are injected with network latency and drops, CPU
stress, a capped connection pool, a paused consumer, heap pressure and DNS
delay. Fault trials and healthy controls are interleaved on the shared
environment. The set also includes misleading-correlation, missing-evidence
and generator-bottleneck cases. Every provider the corpus uses needs a
qualification record in [`../qualification`](../qualification).
