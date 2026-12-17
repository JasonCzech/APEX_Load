# Run Results and report export overhaul

Status: Page track complete on main (PT1 and PT2, 2026-12-06); export track not started

An audit of the Run Results page and the "Export report" pipeline, carried out on the CSI 2611
run (`LOC-RUN-20261128-002`), with a redesign of both. This folder is the working set; it is
untracked.

## What is here

| File | What it is |
|---|---|
| [AUDIT.md](AUDIT.md) | Findings with their sources, dataset facts, a keep / merge / move / drop disposition for every existing card, and an export-against-page matrix. Corrections found during implementation are marked in place. |
| [SPEC-page-track.md](SPEC-page-track.md) | 31 work packages, all delivered. PT1 "Truth and tidy" (15), PT2 "Charts where the questions are" (16). "As built" notes record where the code differs from the design. |
| [SPEC-export-track.md](SPEC-export-track.md) | 31 work packages, none started. EX1 catalog and definition model (5), EX2 compose endpoint (4), EX3 registry and report builder (7), EX4 templates and drafts (4), EX5 single computation (5), EX6 converge and new outputs (6). Updated 2026-12-06 for the page as built. |
| [mockup/run-results-mockup.html](mockup/run-results-mockup.html) | Local copy of the interactive mockup. Published privately at https://claude.ai/artifact/BBpCLhQg5nhk7fjPjJMw3e |
| `screenshots/` | The page and export before the overhaul, as audited. |

## Progress

| Phase | Packages | Where |
|---|---|---|
| PT1 Truth and tidy | 15 of 15 | Merged: #510 (slice 1), #511 (slice 2), #513 (slice 3, after #504) |
| PT2 Charts where the questions are | 16 of 16 | Merged: #514 (`ac876d033`) |
| EX1–EX6 Export track | 0 of 31 | Not started |

All four PRs were merged with an admin override while the GitHub Actions budget was exhausted, so
none of them ran CI. They passed local checks, the repository's pre-push gates, independent review
rounds until only Low findings remained, and a browser check on the CSI 2611 archive.

## Decisions already made

2026-12-05:

1. Mockup and design spec first; no product code until the owner had reacted.
2. Exports are composed from the dashboard. Refined after reading the code: the browser captures
   each card as typed data plus chart images and the server lays the document out, because the
   Word converter cannot take dashboard markup and the server has no HTML sanitiser.
3. Report builder scope: pick, hide and reorder cards; carry view state; saved project templates;
   PowerPoint and generate-on-run-end.
4. Transaction double counting is collapsed in presentation: one row per script transaction with
   its request nested.

Settled during the page track (2026-12-05 to 12-06):

5. Pacing target unit (was open item 2): `config.pacing.tps` is completed iterations per second
   per group, shared across the group's VUsers. PT1.3 scales it by the stage's share of the
   group's VUsers and judges each group and stage. On CSI 2611 the shortfall is real: 18 of 20
   group-stages miss.
6. Default population (was open item 3): "Transactions" (script transactions, automatic
   per-request rows collapsed) is the default. Today's "Named transactions" is "All recorded
   rows". Automatic rows are marked on the server (PT1.4, `origin`).
7. Bundle budgets (was open item 4), set by the owner: aggregate JavaScript 15 MiB raw / 5 MiB
   gzip, CSS 300 KiB gzip; CSS raw total raised to 1,440 KiB to match. The route budgets (Initial
   shell 213, Scripts library 238, Test execution 520 KiB gzip) remain the real guards; after PT2
   they measure 211.7, 221.7 and 481.1.

## The redesign in one paragraph

The page is organised around six questions (Verdict, Performance, Where time goes, Errors,
Infrastructure, Setup & evidence), and each section opens with the chart that answers its
question. Every card is a report block. "Add to report" puts a card, with its current window,
graphs and filters, into a report tray; the preview is the export. Executive, Engineer and Audit
become editable templates. Verdict, SLA rollup, sign-off and audit blocks are always computed by
the server.

The first half of that paragraph now exists. The second half, from "Every card is a report
block", is the export track.

## Order of work

- Page track: done.
- Export: EX1 → EX2 → EX3 → EX4 → EX6, with EX5 any time after EX1 (PR #504 has merged).

### Where the two specs meet

The page track fixed behaviour first; the export track moves the same rule into the shared
catalog or the server. Where both describe one rule, the page-track package is the source.

| Rule | Fixed by | Later moved by |
|---|---|---|
| SLA status labels | PT1.8 | EX5.2 (into the block catalog) |
| One percentile source per metric | PT1.6 | EX5.1 (KPIs as a server field) |
| Time and timezone rule | PT1.7 (page) | EX5.4 (export templates) |
| Metric labels and units | PT1.1 | EX1.1 (catalog carries them) |
| Timeline view state | PT1.13 (in the URL) | EX3.3 (captured into a block) |
| Insights, scalability, targets | PT2.15, PT2.5, PT2.16 (server fields) | EX1.3 (server-rendered blocks, no capture needed) |

## Decisions still open

Recommended defaults are in the specs. The ones that change scope:

1. Which verdict is official when the end-of-run SLA check and the per-transaction results
   disagree. The page as built (PT1.2) shows the per-transaction verdict and says that the
   end-of-run check did not flag a breach. In CSI 2611 the manifest says no SLA was breached and
   the page says Fail. The owner has not confirmed this as the rule; the export track inherits it.
2. Run draft shared per run or per user; templates limited to relative windows; export timezone
   (export spec, items 1–3).
3. Which dashboard-only cards get a server renderer so CI and scheduled reports include them
   (export spec, item 4). PT2 added nine charts, so the list is longer than when it was written.
4. Generate-on-run-end needs a second small migration for its queue, and a choice of where the
   files live (export spec, items 8–9).

## Known gaps after the page track

- Infrastructure lanes draw one series per metric; per-generator series on distributed runs
  (PT2.14 edge case) are not done.
- Script-only throughput in the scalability summary falls back to all rows when a group still in
  warmup and an active group share a script name.
- The archived `interval_distributions.jsonl` can lack windows the report counts (CSI 2611: 56
  lost windows, about 3% of samples). The latency distribution states its coverage instead of
  silently disagreeing with the scoreboard; coverage is shown only once the report is cached.
- A cold report build on CSI 2611 takes about 24 s; PT2 adds under 1 ms of it.

## Not verified

- Nine Engineer and Audit export section ids could not be located on the page (AUDIT.md §5).
- The link between load generator memory growth and the time outside requests is a hypothesis.
  The `generator_memory_growth` insight states the observation only.
