# Scale-out scenarios 7 and 8 on kind (2026-12-14)

Evidence for scenarios 7 (controller scale-out) and 8 (drain, Q2 hold and scale-in removal) of
section 12 of the [multi-controller scale-out plan](../../../../plans/multi-controller-scale-out/README.md),
run with the harness in `scripts/ha-lab/kind/`. Each `rep-N` holds `meta.json` (setup, timeline,
lab-only deviations, what is not covered) and `verdicts.json` (each invariant and its result).
All six repetitions pass. Section 6.4 of the
[2026-12-09 review](../../../../plans/multi-controller-scale-out/review-2026-12-09.md) summarises the
results, the discarded attempts and the limits.

`tooling_sha256` in these files (`46a8c66b00d180a9`) names the harness as it ran. Afterwards the
harness gained `load_raw` and the `rejudge` command and three review fixes (K8.4 also requires the
primary Ready when the hold drops; only lease maps are key-converted; raw files keep the runner
error); the committed harness hashes to `056dd55e2eacbc41`. Re-judging the saved samples with it
reproduces every recorded verdict. The raw samples stay outside the repository with the private lab
inputs.
