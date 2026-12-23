package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/collectoragent"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/kubeops"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/storage"
)

// The azure-log-analytics source: counts and statistics of log rows per bucket.
// docs/OBSERVABILITY_INTEGRATIONS.md has its design.

const (
	logAnalyticsEndpoint         = "https://api.loganalytics.io"
	logAnalyticsMaxResponseBytes = 1 << 20
	logAnalyticsCoveragePrefix   = "query:"
)

// logAnalyticsResume is where reading resumes: the run's start, or the overlap
// before the time every query has been read to.
func logAnalyticsResume(job storage.RunMonitorJob) time.Time {
	sel := job.Source.LogAnalytics.Defaults()
	from := job.StartedAt.UTC()
	if job.QueryWatermark.IsZero() {
		return from
	}
	return maxTime(from, job.QueryWatermark.UTC().Add(-time.Duration(sel.OverlapSeconds)*time.Second).Truncate(time.Duration(sel.BucketSeconds)*time.Second))
}

// logAnalyticsWindow is the next poll's window. A query that keeps failing
// holds back where reading resumes; once that is further back than one poll
// reads, it goes on from the last window tried, so that the other queries keep
// up. What the failing one missed by then stays missing.
func logAnalyticsWindow(job storage.RunMonitorJob, now time.Time) (time.Time, time.Time) {
	if !job.QueryUntilUTC.IsZero() {
		return job.QueryFromUTC, job.QueryUntilUTC
	}
	sel := job.Source.LogAnalytics.Defaults()
	bucket, overlap := time.Duration(sel.BucketSeconds)*time.Second, time.Duration(sel.OverlapSeconds)*time.Second
	from, to := logAnalyticsResume(job), now.UTC().Truncate(bucket)
	if job.LoadEndedAt != nil {
		// No bucket after the load's end is read, so there is none to wait for.
		to = job.LoadEndedAt.UTC()
	}
	most := storage.LogAnalyticsMaxBucketsPerPoll * bucket
	if to.Sub(from.Truncate(bucket)) > most {
		for key, tried := range job.Coverage {
			if strings.HasPrefix(key, logAnalyticsCoveragePrefix) {
				from = maxTime(from, tried.To.Add(-overlap).Truncate(bucket))
			}
		}
	}
	if limit := from.Truncate(bucket).Add(most); to.After(limit) {
		to = limit
	}
	return from, to
}

// wholeBuckets is the part of a window that is whole buckets: a bucket the
// run's start or end cuts would read as a fall.
func wholeBuckets(from, to time.Time, bucket time.Duration) (time.Time, time.Time) {
	if start := from.Truncate(bucket); start.Before(from) {
		from = start.Add(bucket)
	}
	return from, to.Truncate(bucket)
}

func logAnalyticsSecret(ctx context.Context, resolver engine.SecretResolver, source storage.MonitorSource) (string, error) {
	if source.LogAnalytics == nil {
		return "", errors.New("Log Analytics source has no selection")
	}
	secret, found := engine.ResolveSecret(ctx, resolver, source.LogAnalytics.ClientSecretName)
	if !found || strings.TrimSpace(secret) == "" || len(secret) > 4096 {
		return "", errors.New("the Log Analytics client secret's project secret is unavailable")
	}
	return secret, nil
}

// logAnalyticsClient reaches public addresses only and follows no redirect, so
// neither the client secret nor the token goes anywhere but the two fixed hosts.
func (s *Server) logAnalyticsClient() *http.Client {
	client := s.azureLogsHTTPClient
	if client == nil {
		client = newHostAllowlistedHTTPClient(nil, 15*time.Second)
	}
	bounded := *client
	bounded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &bounded
}

// queryLogAnalytics runs one query and returns its buckets.
func queryLogAnalytics(ctx context.Context, client *http.Client, token string, sel storage.LogAnalyticsSelection, q storage.LogAnalyticsQuery, from, to time.Time) (map[time.Time]float64, error) {
	payload, err := json.Marshal(map[string]string{"query": q.KQL(from, to, sel.BucketSeconds), "timespan": from.UTC().Format(time.RFC3339) + "/" + to.UTC().Format(time.RFC3339)})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, logAnalyticsEndpoint+"/v1/workspaces/"+sel.WorkspaceID+"/query", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("the Log Analytics request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// The body can quote the query or name resources.
		return nil, fmt.Errorf("Log Analytics returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, logAnalyticsMaxResponseBytes+1))
	if err != nil || len(body) > logAnalyticsMaxResponseBytes {
		return nil, errors.New("the Log Analytics response is unreadable or too large")
	}
	return decodeLogAnalytics(body, from, to, time.Duration(sel.BucketSeconds)*time.Second)
}

func decodeLogAnalytics(body []byte, from, to time.Time, bucket time.Duration) (map[time.Time]float64, error) {
	var response struct {
		Tables []struct {
			Name    string `json:"name"`
			Columns []struct {
				Name string `json:"name"`
			} `json:"columns"`
			Rows [][]json.RawMessage `json:"rows"`
		} `json:"tables"`
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &response) != nil {
		return nil, errors.New("the Log Analytics response is invalid")
	}
	if len(response.Error) > 0 && string(response.Error) != "null" {
		return nil, errors.New("Log Analytics answered with only part of the result")
	}
	if len(response.Tables) != 1 || len(response.Tables[0].Columns) != 2 || response.Tables[0].Columns[0].Name != "bucket" || response.Tables[0].Columns[1].Name != "value" {
		return nil, errors.New("the Log Analytics result is not the buckets asked for")
	}
	out := map[time.Time]float64{}
	for _, row := range response.Tables[0].Rows {
		var at time.Time
		var value *float64
		if len(row) != 2 || json.Unmarshal(row[0], &at) != nil {
			return nil, errors.New("the Log Analytics result is not the buckets asked for")
		}
		// A statistic of no finite value is null, or "NaN" as text.
		if json.Unmarshal(row[1], &value) != nil || value == nil || math.IsInf(*value, 0) {
			continue
		}
		at = at.UTC()
		if _, repeated := out[at]; repeated || at.Truncate(bucket) != at || at.Before(from) || !at.Before(to) {
			return nil, errors.New("the Log Analytics result has buckets outside those asked for")
		}
		out[at] = *value
	}
	return out, nil
}

// readLogAnalytics reads every query over the whole buckets of a window. One
// that fails is unavailable by itself.
func (s *Server) readLogAnalytics(ctx context.Context, job storage.RunMonitorJob, from, to, now time.Time) ([]analysis.MetricPoint, map[string]monitorprovider.Coverage) {
	sel := job.Source.LogAnalytics.Defaults()
	bucket := time.Duration(sel.BucketSeconds) * time.Second
	client := s.logAnalyticsClient()
	token, tokenErr := "", error(nil)
	secret, err := logAnalyticsSecret(ctx, s.runner.secretResolverForProject(job.ProjectID), job.Source)
	if err != nil {
		tokenErr = err
	} else if source, e := kubeops.NewAzureServicePrincipalTokenSource(kubeops.AzureServicePrincipalConfig{TenantID: sel.TenantID, ClientID: sel.ClientID, ClientSecret: secret, Scope: logAnalyticsEndpoint + "/.default", HTTPClient: client}); e != nil {
		tokenErr = errors.New("the Log Analytics application is not configured")
	} else if token, e = source.Token(ctx); e != nil {
		tokenErr = errors.New("Entra ID did not issue a token to the Log Analytics application")
	}
	first, last := wholeBuckets(from, to, bucket)
	overlap := time.Duration(sel.OverlapSeconds) * time.Second
	var points []analysis.MetricPoint
	coverage := map[string]monitorprovider.Coverage{}
	for _, q := range sel.Queries {
		row := monitorprovider.Coverage{Status: "complete", From: from, To: to, QueryID: q.Name}
		if from.After(logAnalyticsResume(job)) {
			row.Warnings = []string{"a query failed for longer than one poll reads; buckets it missed before this window are not read again"}
		}
		var values map[time.Time]float64
		err := tokenErr
		if err == nil && last.After(first) {
			values, err = queryLogAnalytics(ctx, client, token, sel, q, first, last)
		}
		if err != nil {
			row.Status, row.Message = "unavailable", scrubTextBounded(err.Error(), 256)
			coverage[logAnalyticsCoveragePrefix+q.Name] = row
			continue
		}
		unit, scale := "count", 1.0
		if q.Statistic != storage.LogAnalyticsCount {
			unit, scale, _ = analysis.NormalizeUnit(q.Unit)
		}
		for at := first; at.Before(last); at = at.Add(bucket) {
			value, has := values[at]
			if !has && q.Statistic != storage.LogAnalyticsCount {
				// No row had a value: nothing was measured. A count of no
				// rows is 0.
				continue
			}
			value *= scale
			settled := !at.Add(bucket).Add(overlap).After(now) || job.LoadEndedAt != nil && !now.Before(job.LoadEndedAt.Add(overlap))
			points = append(points, analysis.MetricPoint{
				SchemaVersion: analysis.SchemaVersion, ProjectID: job.ProjectID, RunID: job.RunID, ScenarioID: job.ScenarioID, Source: job.Source.ID,
				TimestampUTC: at, MetricName: q.Name, Kind: analysis.KindGauge, Value: &value, Unit: unit, Quality: analysis.QualityValid,
				Provider: &analysis.ProviderMeasurement{
					Name: monitorprovider.ProviderLogAnalytics, MetricID: q.Name, QueryID: q.Name, Mode: "interval_bucket", BucketStart: at, BucketEnd: at.Add(bucket),
					ResolutionSeconds: sel.BucketSeconds, Statistic: q.Statistic, Settled: settled, AggregationEligible: q.Statistic != "p95",
				},
			})
			row.Points++
		}
		coverage[logAnalyticsCoveragePrefix+q.Name] = row
	}
	return points, coverage
}

func (s *Server) collectDirectLogAnalytics(parent context.Context, job storage.RunMonitorJob) {
	term, err := s.runner.captureExecutionLeaseTerm()
	if err != nil || job.Source.LogAnalytics == nil {
		return
	}
	ctx, cancel := s.runner.executionOperationContext(parent)
	defer cancel()
	ctx, stop := context.WithTimeout(ctx, 45*time.Second)
	defer stop()
	now := time.Now().UTC()
	from, to := logAnalyticsWindow(job, now)
	if !to.After(from) {
		return
	}
	points, coverage := s.readLogAnalytics(ctx, job, from, to, now)
	if !s.runner.executionLeaseTermCurrent(term) {
		return
	}
	ingestCtx, ingestCancel := s.runner.executionOperationContext(parent)
	defer ingestCancel()
	result := providerCollectionResult{Points: points, Coverage: coverage, Progress: monitorprovider.QueryProgress{TotalQueries: 1, NextQuery: 1, Complete: true}}
	for sequence := job.NextSequence; ; sequence++ {
		payload, n, _, err := boundedProviderMonitorBatch(result, job, from, to)
		if err != nil || s.ingestLogAnalyticsBatch(ingestCtx, job, sequence, payload, term) != nil {
			return
		}
		if result.Points = result.Points[n:]; len(result.Points) == 0 {
			return
		}
	}
}

// ingestLogAnalyticsBatch accepts only buckets of the queries the frozen
// selection has.
func (s *Server) ingestLogAnalyticsBatch(ctx context.Context, job storage.RunMonitorJob, sequence int64, batch storage.ProviderMonitorBatch, term executionLeaseTerm) error {
	if job.Source.LogAnalytics == nil || job.Source.ExecutorMode != "direct" || sequence < 0 || len(batch.Points) > 256 || len(batch.Evidence) != 0 || len(batch.Topology) != 0 || len(batch.Coverage) > storage.LogAnalyticsMaxQueries {
		return errors.New("invalid Log Analytics provider batch")
	}
	sel := job.Source.LogAnalytics.Defaults()
	now := time.Now().UTC()
	from, to := batch.QueryFromUTC, batch.QueryUntilUTC
	if from.IsZero() || !to.After(from) || from.Before(job.StartedAt) || to.After(now.Add(time.Minute)) || job.LoadEndedAt != nil && to.After(*job.LoadEndedAt) {
		return errors.New("invalid Log Analytics query window")
	}
	statistics := map[string]string{}
	for _, q := range sel.Queries {
		statistics[q.Name] = q.Statistic
	}
	first, last := wholeBuckets(from, to, time.Duration(sel.BucketSeconds)*time.Second)
	for i, p := range batch.Points {
		m := p.Provider
		if p.Validate() != nil || m == nil || m.Name != monitorprovider.ProviderLogAnalytics || p.ProjectID != job.ProjectID || p.RunID != job.RunID || p.Source != job.Source.ID || len(p.Dimensions) != 0 || len(m.EntityIDs) != 0 ||
			statistics[p.MetricName] == "" || m.MetricID != p.MetricName || m.Statistic != statistics[p.MetricName] || m.ResolutionSeconds != sel.BucketSeconds || m.BucketStart.Before(first) || !m.BucketStart.Before(last) {
			return errors.New("point differs from the approved Log Analytics selection")
		}
		if providerSettledClaimPremature(m.Settled, m.BucketEnd, sel.OverlapSeconds, now) && (job.LoadEndedAt == nil || now.Before(job.LoadEndedAt.Add(time.Duration(sel.OverlapSeconds)*time.Second))) {
			return errors.New("bucket claims to be settled inside the late-data overlap")
		}
		normalized, err := analysis.NormalizeRunClock(p, job.StartedAt)
		if err != nil {
			return err
		}
		normalized.Service = job.Source.Service
		batch.Points[i] = normalized
	}
	for key := range batch.Coverage {
		if statistics[strings.TrimPrefix(key, logAnalyticsCoveragePrefix)] == "" {
			return errors.New("invalid Log Analytics coverage")
		}
	}
	batch.Provider = monitorprovider.ProviderLogAnalytics
	return s.persistProviderBatch(ctx, job, sequence, batch, term, now)
}

func populateLogAnalyticsGrant(*Server, context.Context, *collectoragent.RunJob, storage.RunMonitorJob) error {
	return errors.New("Log Analytics sources run in the controller")
}

func validateLogAnalyticsSubmission(collectoragent.RunJob, storage.RunMonitorJob, string, collectoragent.RunSampleBatch) (int, string) {
	return 403, "Log Analytics sources run in the controller"
}
