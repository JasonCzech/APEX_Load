# Resource pressure: Checkout · p95 latency

- **Run:** Nightly \*soak\* \(handoff-run\)
- **Likely cause:** ranked 1, high confidence, critical impact
- **Began:** Oct 4, 2026, 12:02:00 PM UTC ± 10 s \(Checkout · p95 latency\)
- **Recovery:** Recovered by Oct 4, 2026, 12:04:00 PM UTC
- **Run validity:** Valid run
- **Acceptance criteria:** Breached
- **Report:** <https://load.example.test/#/report/handoff-run?section=diagnostics&analysis=ANALYSIS&hypothesis=h1>

## What

- Checkout · p95 latency

## Where

- **Changed:** Checkout
- **Path:** Checkout → GET /cart → cart\]\(https\://evil.example\) \<b\>\|\*svc\*
- **Components:** cart\]\(https\://evil.example\) \<b\>\|\*svc\*
- **Devices:** Pixel 8, Pixel 9
- **App build:** 4.2.0 \(120\)
- **In the report, for editors:** Pixel 9: 4 device log lines, a crash or not-responding report among them

## Impact

- Critical impact: an SLA was breached, and the transactions affected made up 62% of all completed meanwhile.
- Checkout · p95 latency rose from 600 ms to 900 ms \(+50%\) against the baseline run.
- SLA breached: Checkout: p95 duration ≤ 500 ms, observed 900 ms, 400 ms \(80%\) past it.
- Affected 1 of 5 transactions \(Checkout\), which made up 62% of all completed meanwhile. Not affected: Browse, Search. Not judged: Refund. Also changed or in breach, without being explained by it: Login.
- Devices: Pixel 8.
- It had recovered 2 min after it began.

## Evidence

- cpu.time · Dynatrace \(+60 pts, changed at Oct 4, 2026, 12:01:00 PM UTC\) began before Checkout · p95 latency
- **Contradicting evidence:** none found
- **Would disprove it:** CPU stays below saturation

## Next steps

- On Pixel 9 and cart\]\(https\://evil.example\) \<b\>\|\*svc\*, compare CPU and memory with their limits and requests, before and during the symptom.
- On Pixel 9 and cart\]\(https\://evil.example\) \<b\>\|\*svc\*, find the process or container that uses the most and whether its work per request grew.
- To judge database wait too: connect the database's monitoring.
- Likely fix: give it more CPU or memory, or add replicas.
- Likely fix: reduce the work each request does there.
- **Likely owner:** Service owner

## Exemplar traces

No exemplar traces were captured for this run. They need trace context on its requests.
