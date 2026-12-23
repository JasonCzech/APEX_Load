var e=`# Report Builder Guide

The report builder turns a finished run's Run Results page into a report you
choose block by block: the cards you looked at, with the views you set, beside
the server's own sections, with your commentary, previewed before you export it
as HTML, PDF, Word or PowerPoint. The same report shapes, saved as project
templates, also drive \`apexctl report export\` and the reports a project
generates when a run ends. For the page itself and the standard audience
reports, see [Reading results and reports](APPLICATION_USER_GUIDE.md#reading-results-and-reports).

## Blocks

A report is an ordered list of blocks (at most 40). A block is one of two kinds:

- **Server sections** (\`section.<id>\`): the sections of the standard Executive,
  Engineer and Audit reports (verdict, SLA detail, graphs, time anatomy and
  the rest). They always render on the server from the run's archive.
- **Cards** (\`card.<id>\`): the cards on the Run Results page (KPI scorecard,
  synchronized timeline, SLA scoreboard, SLA margin, scalability curve, latency
  distribution, time anatomy, error patterns and so on). A card renders from
  what the browser captured of it when the builder sends a capture, and
  otherwise from the server section it falls back to (see
  [What CLI and scheduled reports include](#what-cli-and-scheduled-reports-include)).

The block catalog is defined once, in the controller
(\`pkg/api/report_block_catalog.go\`), and generated into the dashboard
(\`dashboard/src/types/generated/reportBlockCatalog.ts\`) by \`go run ./cmd/reportcatalog\`,
so the page and the server agree on every block, its fallback, the view keys it
keeps (time window, transactions, graphs, sort, filter, mode) and what it may
capture.

### Captured and server-rendered blocks

When you preview or download from the builder, it draws each card off screen
and captures it as data, never as page markup:

- **Facts**: labelled values with a tone (neutral, good, warn, bad).
- **Tables**: captioned tables of text cells.
- **Figures**: the card's charts as PNG images, each with alt text. The server
  decodes and re-encodes every PNG and places it as an image; it never prints
  client SVG or HTML.

Captures are sent with the report request and never stored. The builder's
outline labels each card **Card · captured from the page** or **Card · from its
server section**; a card whose capture failed is flagged, and the report uses
its server section instead.

Some blocks are always computed by the server and take no capture at all; a
capture addressed to one is refused (400). These are the outcome and sign-off
sections (verdict, official outcome, SLA rollup, sign-off, recommendations),
the cross-run sections (baseline comparison, release trend), the evidence
sections (telemetry acceptance, completeness, schema compatibility, change
attribution, controller failover), every remaining Audit section (audit
identity, authorization, governance, provenance, evidence tiers, artifact
integrity, report authorship) and the server-computed insights, scalability,
targets and goal attainment. They print the archive as recorded, so they take no custom title or
note either. Other server sections take no capture but do take a title and a
note.

A report whose base audience is **Audit** accepts no captures: every card in
it is drawn from its server section, and the page offers no **Add to report**
while the draft is on the Audit base.

### The provenance line

Every captured block prints a provenance line under its heading, for example
"Dashboard view captured by Dana Lee at Dec 7, 2026, 2:15:04 PM America/Chicago;
Transactions · Steady state". The name comes from the signed-in identity of the
request, the time is when the server received the capture (not the browser's
clock) in the zone the report states times in, and the part after the semicolon
is the card's scope line: its population, time window and transaction scope as
the page showed them. A server section carries no such line: it is the archive.

## Building a report

**Add to report** sits on every card that has data in the run, except the
Device experience card, which the Device area does not frame (it draws the
device lanes): add it with **+ Add block**, or with **Exactly what I see**
while on the Device area. Clicking **Add to report**
freezes the card's current view (time window, selected transactions, graphs,
sort, filter, mode) and opens the **Add to report** dialog so you can see and
configure the destination before saving:

- **Destination report**: confirms that the block goes into this run's working
  report draft, shows how many blocks it already holds, and lets you set the
  **Report draft name** and **Audience base** (**Executive** or **Engineer**).
- **Captured artifact view**: lists a read-only summary of the exact view state
  being saved with the card.
- **Block title and analyst note**: sets an optional custom heading (up to 512
  bytes) and analyst annotation (up to 4 KiB, printed under the block in HTML,
  PDF and Word, and in the block's speaker notes in PowerPoint).
- **Placement in report**: when the draft already holds blocks, lets you append
  to the end, insert at the top, or replace an existing block of the same card.
- **Curated report finding**: project editors can optionally check **Also record
  as a curated report finding** (with **Major**, **Minor** or **Info** severity)
  to append the note and captured view context to the selected audience's
  findings at the same time. Curated findings replace the generated findings
  list for that audience once saved.

Cards already in the draft display **In draft**, and saving confirms the target
draft in place with an **Open report builder** action (or **Add & open builder**
from the dialog). A draft holds at most 40 blocks.

On **Performance**, the Synchronized timeline and the Load impact heatmap share
one tabbed card, below the SLA scoreboard and Latency distribution; each tab has
its own **Add to report** control (the heatmap's adds the **Load impact** card).
A box selected on the heatmap narrows the on-screen Latency distribution to the
box's VUser range (shown as a **Heatmap selection** chip with **Clear heatmap
selection**). That selection is not part of a captured view: a Latency
distribution block added to a report uses the Filters rail's scope. **Choose
graphs** on each tab lists only the graphs relevant to that tab.

Open the builder directly from **Report draft** on the Run Results toolbar (which
shows the current block count, for example **Report draft (3)**), from **Export
report** › **Build a report**, or, as someone
who may edit the run's commentary, from the review drawer (**Review & sign-off**)
› **Edit {Audience} commentary & findings** (for example **Edit Executive commentary &
findings**). The left
side is the report outline (the tray): name the working draft, customize the report
header label (replacing the default "Performance Engineering" text in the
masthead), add any dashboard card or server section from the block catalog
(**+ Add block**), drag a block to reorder it, show or hide
it, give a card a title and a note (printed under the block, up to 4 KiB), or
remove it. The **KPI scorecard** block can also be switched between overall,
by-group, and by-transaction breakdown views. The right side is the preview.

**Start from** replaces the outline with:

- **Exactly what I see**: the cards with data in the section of the page you
  were on, with their current views.
- **Built-in**: **Executive**, **Engineer** or **Audit**, the standard
  audience reports as server sections (\`builtin:executive\`, \`builtin:engineer\`,
  \`builtin:audit\`).
- **This project's templates**: the project's saved templates.

A template block whose card has no data in this run is marked "No data in this
run" in the outline: the report uses its server section, or names it as not
captured.

### The run's draft

Each run has one shared working draft, not one per user. The builder and the
**Add to report** controls save it automatically shortly after each change, and
the outline shows its state: **Saving…**, **Saved** (with who saved it last),
or **Changed elsewhere — reload** when another editor saved first. On a
conflict, **Reload draft** takes the saved copy and **Overwrite with mine**
saves yours over it. The draft keeps a card's exact view, including a zoomed
(absolute) time window, because it belongs to one run. It goes with the run when
the run is deleted, it is not part of the run dataset export, and it never
holds captures. A stored draft is limited to 256 KiB.

Viewers can build, preview and download, but their outline is not saved: the
builder says "Draft not saved: only editors of this project save the run's
draft."

### Templates

**Save as template** stores the outline as a project template;
**Update template** replaces the selected template (it fails if someone changed
it since you loaded it); **Delete template** removes it. Templates are
project-scoped: a project keeps at most 50, names are unique within the
project, and a template id from another project is not found. A template keeps
relative windows only (the full run or steady state), because another run's
times differ: when you save, a zoomed window becomes the full run and the
builder says so, and the API refuses an absolute window (400). The built-in
definitions are read-only.

### Commentary

The commentary of an audience (title, prepared by, executive narrative,
per-section comments, the analyst assessment with its explanation, and the
curated findings) is edited in the builder. **Commentary for** chooses the
audience. Opened from **Export report** it starts at the report's base; opened
from the review drawer's edit button it starts at the audience the page shows.
The report title and prepared by are
report-level fields at the top of the commentary. The rest is edited beside the
block that prints it: the narrative beside the executive or technical overview,
the assessment beside the verdict and sign-off, findings beside the risk
summary or root cause, and each section comment beside the section that holds
it. When **Commentary for** names another audience than the report's base, its
fields are listed together, since this report does not print them; **Build this
report for** that audience switches the base and keeps the blocks.
Signing off (changing the assessment), editing the commentary and adding
timeline annotations all need the same permission: Editor or Project admin in
the run's own project (System admin anywhere). The controller checks it on every
save. Readers without it see the assessment read-only, in the builder and in the
review drawer (**Commentary & notes**).
Commentary that no block in the outline prints is listed under **Commentary no
shown block prints**; it is still saved with the audience's commentary and
printed by the standard export of that audience. Commentary is saved through
the run's annotations, one document per audience, the same commentary the
standard exports print; the preview and downloads save unsaved commentary
first. Only project editors change it; for everyone else it prints as saved.
A save that changes only the assessment, from the builder or the review
drawer, sends the verdict alone (\`verdict_only\` on
\`PUT /api/v1/tests/{id}/report/annotations\`): the audience's commentary is
left as stored, so the save never conflicts with another editor's commentary
and does not wait for the run's archive.

A read of the commentary (\`GET /api/v1/tests/{id}/report/annotations\`)
returns a \`generated_basis\` beside it: for each field that has generated text
(the narrative, with the population it was generated for; the title; each
section comment), whether the read shows that text or the analyst's saved
text, a SHA-256 digest of the generated text, bound to the run, the audience
and the field. A commentary save sends back the basis of the form it loaded
(the builder and **Add to report** from root-cause analysis do): a field whose
new text, trimmed, matches its digest is generated text (sent back unedited,
or restored after an edit) and is stored empty, so it keeps regenerating for
whichever population a page later asks for; anything else is the analyst's.
Such a save never builds the archive report, so it is never refused because
the archive cannot be read. An edited narrative sent with a basis but no
\`narrative_population\` keeps the population of the saved narrative it
replaces, or else takes the one its basis entry names. The save's response
carries the basis for the next save, with the request's entries kept for the
fields the analyst edited. A basis is only a
hint from the editor's own page: a forged one can only make that editor's own
text be treated as generated; a malformed one is refused with 400.

A commentary save without a basis (an older client, or an API client) is
compared against the run's archived report instead, and answers 503
(\`report_archive_unavailable\`, nothing saved, with \`Retry-After\`) while the
run's archive cannot be read for a moment; try it again shortly. When the
archive itself fails (an object-store answer about the archive's own objects
such as a server error or throttling, an object's body cut off after its first
byte arrived or failing its checksum, or a read of its own local files), the
refusal is bounded: once five such
saves in a row have failed that way over at least ten minutes, the controller
treats the run as having no archive and the save goes through, as for a run
without one. The refusal says how many more refused attempts and minutes that
takes. A successful read of the archive (a save's, or a page's loading the
commentary) starts the count over, and so does a day without a counted
failure; until then saves add up however far apart they are. Page views that
fail are not counted. A failure of the controller rather than the archive is
refused for as long as it lasts and never counts: a metadata store read, a
wait for its turn to read the archive, the reader budget, opening the bucket,
the store refusing the configured credentials (an expired or rotated key, a
revoked service account, a clock skew), a network, DNS, proxy (including a
refused \`CONNECT\`) or TLS failure (including a handshake timeout) reaching the
store before any byte of an object's body arrived, writing the local staging
copy, or the controller running out of open files or memory. The count is kept
in memory per controller. An S3 \`AccessDenied\` on an archive object counts as
the controller's too, even though S3 also answers it for an object that no
longer exists (deleted by retention, say) when the credentials lack
\`s3:ListBucket\`: saves without a basis are refused for as long as it lasts.
Grant \`s3:ListBucket\` so a missing object reads as missing, or save with a
basis.

## Exports

**Preview** composes the report and shows it as it will be exported; toggle between
**Document (printable HTML)** and **Interactive dashboard (light HTML)**
(\`format=light_html&preview=1\`) inside the preview pane, or remove sections directly from
the preview via the **Sections in preview** strip or in-preview **Remove section** controls.
**Print** prints the preview (or saves it as a PDF from the browser).
**Download HTML**, **Download Interactive HTML** (\`format=light_html\`, a self-contained
offline tabbed Run Results view carrying Top 25 prioritized transactions with a rollup row, a
downsampled \`<= 360\`-point interactive timeline with per-chart summary tables, Top 20 error
signatures, and a persistent link back to the full Run Results page), **Download Word**,
**Download PowerPoint** and **Download PDF** send the same request in the chosen format, so
the preview and every file agree. The builder captures the cards, then posts the outline and
the captures to \`POST /api/v1/tests/{id}/report/compose?format=html|light_html|pdf|docx|pptx\`.

- **HTML** is a static document: no script, no network, images only as \`data:\`
  URIs.
- **PDF** is printed from the same HTML by Chromium. Without Chromium on the
  controller it falls back to the built-in text renderer, which embeds the
  captured figures as images and says so on its first page.
- **Word** is converted from the same HTML.
- **PowerPoint** is a blue cover slide (report title, run, verdict, prepared
  by, generation time with its zone, and the block titles), then each block in
  order, then, when some blocks were not captured, appendix slides naming them
  (14 a slide), and a closing slide indexing the deck by slide number. Each
  slide has a footer with the report, run, generation time and slide number;
  long titles and text shrink and are then cut with an ellipsis. A block gets
  one slide per figure, then its tables at 12 rows a slide, otherwise its facts
  as stat cards. A captured block's facts shown beside a figure or table, and
  its notes, are a KEY POINTS card on its first slide (any that do not fit are
  in the speaker notes). A
  table shows at most 8 slides of rows and its first 12 columns: the table's
  first slide says how many columns are not shown, and its last slide how many
  rows are not shown, for a server section adding that the rest are in the CSV
  export (a captured table's rest is in no export). A server section is laid
  out from its server charts (two a slide) and its rows, under an eyebrow
  naming its family (Verdict, Performance, Reliability, Setup & evidence): the
  timeline, load-impact and latency-distribution sections use the same
  labelled table as the other formats. Any other section's CSV rows are
  arranged rather than listed: its headline measures (status, count, error %,
  P95, peak TPS, peak VUsers, completeness) are stat cards coloured by tone and
  its other single values KEY POINTS; rows for several items are one table row
  per item with a column per measure (a measure the same for every row is a
  KEY POINT, and status columns are coloured); items with a title and a
  severity are finding cards; long automatic transaction names are shortened,
  with the full names in the speaker notes. Values use readable measure names
  and at most two decimals, and times are in the report's zone. Consecutive
  near-empty sections share an "At a glance" slide, each keeping its title.
  Everything a slide leaves out is in the speaker notes or the CSV export. A
  server section's notes (its caveats, such as a
  transaction selection it cannot apply or a series that could not be read)
  join its KEY POINTS card when they fit, and otherwise follow its figures and
  tables on a slide of their own. The block's note
  becomes the speaker notes of its first slide.

A block that has no server rendering and was not captured, or whose section
has nothing for this run, is named in the document's **Not captured for this
run** line.

### Time zones

The page and composed exports state times in your browser's time zone and name
it (the builder sends the IANA zone with the request). Everything rendered on
the server alone (the GET report routes, \`apexctl report export\` and the
reports generated at run end) states UTC.

## What CLI and scheduled reports include

Without a browser there are no captures. A report rendered from a definition by
\`GET /api/v1/tests/{id}/report?definition=<id>\` (HTML),
\`GET /api/v1/tests/{id}/archive/report?format=pdf&definition=<id>\` (also \`docx\`,
\`pptx\`, \`csv\`), \`apexctl report export\` or a run-end template contains:

- every server section in the definition;
- every card that has a server fallback, rendered from that fallback (two cards
  mapping to the same section render it once, with the first card's view: its
  time window and transactions, or the whole run when it has none);
- a **Not captured for this run** line naming the cards with no server rendering
  and the blocks whose section has nothing for this run (for example SOAP
  breakdown on a run with no SOAP traffic). Every format names the same list;
  the CSV still writes each such section's rows (a note at least), so it stays
  a complete data export.

| Card | Server rendering without a capture |
| --- | --- |
| KPI scorecard | \`technical_overview\` (\`executive_overview\` on the Executive base) |
| Synchronized timeline, Run shape, Errors over time | \`graphs\` |
| SLA scoreboard, SLA margin | \`sla_detail\` |
| Group breakdown | \`actions\` in groups mode; not captured in stages mode |
| Time anatomy, Stacked time anatomy | \`time_anatomy\` |
| Network phases, Connections | \`network_phases\` |
| Network phases over time | \`phases_timeline\` |
| Infrastructure over time | \`infrastructure_timeline\` |
| Load impact | \`load_impact\` |
| Latency distribution | \`latency_distribution\` |
| Scalability curve | \`scalability\` |
| Target vs. achieved throughput | \`goal_attainment\` (only for a run with a TPS target) |
| Resource peaks | \`resources\` |
| Error patterns, Errors | \`errors\` |
| Findings | \`insights\` then \`root_cause\` (\`insights\` then \`risk_summary\` on the Executive base) |
| Root-cause analysis | \`rca\` |
| SOAP breakdown, Payload | \`soap\` |
| LLM inference performance | \`llm_performance\` |
| Device experience | \`device_experience\` |
| Browser metrics, Browser findings, Interaction patterns, Journey risk | the server section of the same name |
| Imported dashboards | \`dashboard_panels\` |
| System under test | \`dashboard_panels\`, or a sentence saying the system under test was not observed |
| Planned and observed load, Test setup | \`test_setup\` |
| Targets | \`targets\` |
| Trace exemplars, Exemplar scatter, Iteration replay | not captured |

The timeline, load-impact and latency-distribution sections (\`phases_timeline\`,
\`infrastructure_timeline\`, \`load_impact\`, \`latency_distribution\`) read the
run's archived series and honour the block's time window and, where the card
keeps them, its transactions (the latency distribution merges every selected
transaction, as the card does). Their caveats are printed under the window line
and written to the CSV as \`note\` rows. A series the controller could not read
is stated in its section ("could not be read"), not listed as not captured. An
absolute window that touches a single recorded interval shows that moment; one
that falls between recorded intervals is kept and says it holds none.

The goal attainment section (\`goal_attainment\`, also in the Engineer report)
renders only for a goal or traffic-profile run with a TPS target. It states the
achieved average against the target average (and the attempted average, failed
transactions included, when the run recorded failures), the windows on target
within the tolerance, over and under it, the peak overshoot and worst shortfall,
a table per group that carried its own target, and a chart of the target (a step
line inside its tolerance band), the achieved TPS and, when some interval
attempted more than it passed, the attempted TPS. The chart honours the block's
time window and draws the run's total TPS; the summary and group figures cover
the whole run (or the report's interval scope) and leave groups without a target
out.

Responses rendered from a definition carry an \`X-Report-Not-Captured\` header:
the not-captured block names, comma-separated, each percent-encoded as a URL
path segment (a space is \`%20\`, a comma \`%2C\`; \`decodeURIComponent\` reads each
name). The value is at most 4 KiB; a cut list ends with \`+N%20more\`. An empty
value means every block rendered; a request without a definition sends no
header.

### apexctl report

\`\`\`bash
# List the definitions a project can export with (built-ins and templates)
apexctl report definitions --project <project-id> [--format text|json]

# Export a run's report from a definition or a built-in profile
apexctl report export <run> --definition builtin:executive --format pdf -o report.pdf
apexctl report export <run> --definition "Weekly capacity" --format pptx
apexctl report export <run> --profile audit --format docx
\`\`\`

\`definitions\` lists the built-ins and the project's templates, each marked
\`built-in\` or \`template\`. \`export\` renders on the controller (no browser).
\`--definition\` takes a built-in id (\`builtin:executive\`, \`builtin:engineer\` or
\`builtin:audit\`, checked before the controller is asked), a template id, or a
template name matched within the run's project ignoring case, which must name
exactly one definition; \`--profile\` takes
\`executive\`, \`engineer\` (the default) or \`audit\` and cannot be combined with
\`--definition\`. \`--format\` is required: \`html\`, \`pdf\`, \`docx\`, \`pptx\` or \`csv\`.
Without \`-o\` the file takes the controller's file name; \`-o -\` writes to
standard output, and refuses a \`pdf\`, \`docx\` or \`pptx\` report when standard
output is a terminal. Each not-captured block is printed to standard error as a
warning and the export still succeeds. Exit codes: 0 written; 2 usage
(including an unknown built-in or profile, an unknown or ambiguous template
name, a template name when the controller does not say which project the run
belongs to, and a binary report to a terminal);
3 controller or transport error (including a template id the controller
refuses) or a report that could not be written locally.
The controller address and credentials come from \`--api\`, \`--api-key\` and
\`--bearer-token\`, or \`APEXLOAD_API\`, \`APEXLOAD_API_KEY\` and
\`APEXLOAD_BEARER_TOKEN\`.

## Generate at run end

A project template can generate its report automatically when a run's archive
is committed. The template definition's \`auto\` object sets it:

\`\`\`json
"auto": { "on_run_end": true, "formats": ["pdf", "pptx"], "confluence": false }
\`\`\`

- \`formats\` is any of \`html\`, \`pdf\`, \`docx\` and \`pptx\`; \`on_run_end\` needs at
  least one format or \`confluence\`.
- \`confluence\` publishes a page whose body follows the template's blocks to
  every Confluence connection of the run's project that is enabled and set to
  auto-publish. The page title carries the first 8 characters of the template
  id, so each template keeps its own page. With no such connection the row is
  abandoned with the reason.

The builder does not edit \`auto\` yet: set it in the template body sent to
\`POST /api/v1/reports/definitions\` or \`PUT /api/v1/reports/definitions/{id}\`.
An update that leaves \`auto\` out keeps the stored setting (so saving from the
builder keeps it); \`"auto": null\` or \`{}\` clears it. Only project templates
generate; built-ins never do.

When the run's archive is first committed, the same transaction queues one row
per generating template and format in \`report_auto_outputs\` (schema migration
116); a template saved after that does not generate for that run. The execution
leader drains the queue, on its primary execution slot only, like Confluence
auto-publish. Each row gets three attempts, at least a minute apart; the last
error is recorded on the row. Rendering a file or publishing a page is limited
to five minutes, and storing the rendered files in the archive (a new archive
version) has its own, longer limit. A controller keeps its claim on a row while
it works; if it stops mid-attempt, another controller takes the row over after
15 minutes, and a last attempt whose file already reached the archive (or whose
Confluence page is found under the title the row kept on every destination)
completes instead of failing. A page found on only some destinations fails
with \`published on X of N destinations\` and keeps the links it found. When
that cannot be checked (the manifest or the page lookup fails), the row stays
generating and is checked again 15 minutes later; only once it was queued
more than 24 hours ago does it fail with the reason. A controller that loses
the execution lease mid-drain ends nothing: a file it rendered but had not
stored yet is queued again without using an attempt. A run whose reports
cannot be processed at all (for example, its archive manifest cannot be read)
does not hold up other runs and uses no attempt: its rows stay queued, with
the error \`waiting to retry: <reason>\` (followed by \`; last failure: ...\`
when the row had failed before), and are tried again after a minute, then
after as long as they have been queued, at most an hour apart. While a row
waits like this, its \`updated_at\` is the time it may next run, which can be
in the future, not the time it last changed. Rows queued more than 24 hours
ago that were already waiting and still cannot be processed fail with the
reason (\`gave up: ...\`) and are not retried; a run's first such error never
ends it, however long the queue went undrained. A row is abandoned,
with the reason recorded, when its template was deleted or belongs to another
project, can no longer be read, or no longer generates that format (or
Confluence) at run end, or when retention has removed the run's archive.
Generation never changes the run's recorded outcome.

The reports are rendered server-only, in UTC, as \`apexctl report export\` would
render them. Each file becomes a declared artifact of the run's archive, named
\`report-<definition id>.<format>\`, published as a new archive version, kept and
removed with the archive by retention, and downloadable from
\`GET /api/v1/tests/{id}/archive/files/{name}\`. Each file may be up to 64 MiB
and a run keeps at most 32 report files; a file over either limit, or refused
for disk space, fails on its own row and the others are still published. Their
state (queued, generating,
complete, failed or abandoned), attempts, last error and download link are
listed by \`GET /api/v1/tests/{id}/report/auto-outputs\`.

## Limits

A compose request is checked before anything renders:

| Limit | Value |
| --- | --- |
| Request body | 8 MiB |
| Blocks per definition, captures per request | 40 |
| Figures | 24 per request, 6 per block |
| PNG figure | 1 MiB, at most 2000 × 2000 px; 16,000,000 decoded pixels per request |
| Client SVG | ignored; at most 512 KiB accepted |
| Tables | 6 per block, each 200 rows × 24 columns, cells up to 512 bytes; 20,000 cells per request |
| Facts | 24 per block; label 128 bytes, value 256 bytes |
| Header label, figure link (\`figure_id\`) | 128 bytes |
| Capture notes | 8 per block, 1 KiB each; scope line 512 bytes |
| Capture text | 1 MiB per request, every string summed |
| Block title, block note | 512 bytes, 4 KiB |
| Stored draft or template | 256 KiB |
| Rendered HTML before conversion | 48 MiB |
| Output document | 64 MiB |

The dashboard captures within the same limits (\`REPORT_LIMITS\` in
\`dashboard/src/components/runReport/blocks/types.ts\`): text is cut to fit, and a
chart too large to capture is refused with a message saying how to narrow it.

Each controller composes at most two reports at once, and each user one at a
time; the GET report routes take the same slots for a PowerPoint and for a
document rendered from a definition that places a card reading the archived
series (network phases, infrastructure over time, load impact or the latency
distribution; HTML, PDF, Word or CSV), and a run-end PowerPoint takes them too.
A built-in definition renders as its profile, so it takes a slot only as a
PowerPoint. A request beyond that is refused with 429 and \`Retry-After: 5\`, and
the builder offers **Try again** once the wait is over. \`apexctl report export\`
waits out a 429 and retries (honouring \`Retry-After\`, at least 2 and at most 30
seconds per wait) while its five-minute limit leaves the wait plus 30 seconds
for the render; after that it exits with code 3. Chromium gets 60 seconds
to print a PDF (loading has its own 30 seconds); after that the print is
abandoned.

## Permissions

| Action | Who |
| --- | --- |
| Build, preview and download a report (\`POST /api/v1/tests/{id}/report/compose\`), export with a definition, list definitions (\`GET /api/v1/reports/definitions?project_id=\`), read the draft (\`GET /api/v1/tests/{id}/report/draft\`), list run-end reports | Any project viewer |
| Save the run's draft (\`PUT /api/v1/tests/{id}/report/draft\`) | Project editors and project admins |
| Edit commentary (\`PUT /api/v1/tests/{id}/report/annotations\`) | Project editors and project admins |
| Create, update or delete a template (\`POST /api/v1/reports/definitions\`, \`PUT /api/v1/reports/definitions/{id}\`, \`DELETE /api/v1/reports/definitions/{id}\`) | Project editors and project admins |

The global editor, project admin and system admin roles carry the same rights
in every project. Template writes are scoped by \`?project_id=\`; an update or
delete needs the revision you loaded (\`expected_revision\` in the body, or
\`?revision=\` on delete) and answers 409 when the template changed. A draft
write answers 409 when the draft changed since its \`expected_revision\`.
Template creates, updates and deletes are recorded in the audit log.
`;export{e as default};