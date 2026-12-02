// Command apexfault-target serves independent traffic counters and service-time
// telemetry for disposable fault and concurrency trials. It is not a
// production load benchmark or an assignment authority.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"syscall"
	"time"
)

type targetConfig struct {
	RunID         string `json:"run_id"`
	LoadToken     string `json:"load_token"`
	ObserverToken string `json:"observer_token"`
}

var runPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)
var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{32,128}$`)
var testIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,252}$`)

const (
	maxTestCounters       = 2000
	maxGenerationsPerTest = 64
	maxSecondsPerTest     = 7200
	maxFaultDelayMS       = 5000
	maxFaultResponseBytes = 16 << 20
)

var staticResponsePayload = bytes.Repeat([]byte("a"), maxFaultResponseBytes)

// serviceTimeEdgesMS defines bounded upper-bound buckets (in milliseconds) for
// accurate sub-millisecond to multi-second percentile estimation.
var serviceTimeEdgesMS = func() []float64 {
	var edges []float64
	for ms := 0.1; ms <= 1.0001; ms += 0.1 {
		edges = append(edges, math.Round(ms*10)/10)
	}
	for ms := 1.5; ms <= 10.0001; ms += 0.5 {
		edges = append(edges, math.Round(ms*10)/10)
	}
	for ms := 11.0; ms <= 50.0001; ms += 1.0 {
		edges = append(edges, ms)
	}
	for ms := 52.0; ms <= 300.0001; ms += 2.0 {
		edges = append(edges, ms)
	}
	for ms := 310.0; ms <= 1000.0001; ms += 10.0 {
		edges = append(edges, ms)
	}
	for ms := 1050.0; ms <= 5000.0001; ms += 50.0 {
		edges = append(edges, ms)
	}
	return edges
}()

type latencyHistogram struct {
	buckets []uint64 // len == len(serviceTimeEdgesMS)+1 (last is +Inf)
	count   uint64
	sumMS   float64
	minMS   float64
	maxMS   float64
}

func newLatencyHistogram() *latencyHistogram {
	return &latencyHistogram{
		buckets: make([]uint64, len(serviceTimeEdgesMS)+1),
	}
}

func (h *latencyHistogram) observe(d time.Duration) {
	ms := float64(d.Nanoseconds()) / 1e6
	if ms < 0 {
		ms = 0
	}
	if h.count == 0 || ms < h.minMS {
		h.minMS = ms
	}
	if h.count == 0 || ms > h.maxMS {
		h.maxMS = ms
	}
	h.count++
	h.sumMS += ms
	idx := sort.SearchFloat64s(serviceTimeEdgesMS, ms)
	h.buckets[idx]++
}

func (h *latencyHistogram) quantile(q float64) float64 {
	if h == nil || h.count == 0 {
		return 0
	}
	if q <= 0 {
		return h.minMS
	}
	if q >= 1 {
		return h.maxMS
	}
	rank := q * float64(h.count)
	var cum uint64
	prevEdge := 0.0
	for i, c := range h.buckets {
		nextCum := cum + c
		if float64(nextCum) >= rank && c > 0 {
			upperEdge := h.maxMS
			if i < len(serviceTimeEdgesMS) {
				upperEdge = serviceTimeEdgesMS[i]
			}
			if upperEdge > h.maxMS {
				upperEdge = h.maxMS
			}
			low := prevEdge
			if low < h.minMS {
				low = h.minMS
			}
			if upperEdge <= low {
				return low
			}
			frac := (rank - float64(cum)) / float64(c)
			return low + frac*(upperEdge-low)
		}
		cum = nextCum
		if i < len(serviceTimeEdgesMS) {
			prevEdge = serviceTimeEdgesMS[i]
		}
	}
	return h.maxMS
}

func (h *latencyHistogram) summary() *serviceTimeSummary {
	if h == nil || h.count == 0 {
		return nil
	}
	round3 := func(v float64) float64 { return math.Round(v*1000) / 1000 }
	return &serviceTimeSummary{
		Count:  h.count,
		MinMS:  round3(h.minMS),
		MaxMS:  round3(h.maxMS),
		MeanMS: round3(h.sumMS / float64(h.count)),
		P50MS:  round3(h.quantile(0.50)),
		P95MS:  round3(h.quantile(0.95)),
		P99MS:  round3(h.quantile(0.99)),
	}
}

type faultParams struct {
	delayMS       int
	bodyDelayMS   int
	profile       string
	responseBytes int
	statusCode    int
}

func parseLoadFaultParams(r *http.Request) (faultParams, bool) {
	params := faultParams{
		profile:    "fixed",
		statusCode: http.StatusNoContent,
	}
	var query url.Values
	if r.URL.RawQuery != "" {
		parsed, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return params, false
		}
		for key, values := range parsed {
			switch key {
			case "delay_ms", "body_delay_ms", "profile", "resp_bytes", "status":
				if len(values) != 1 {
					return params, false
				}
			default:
				return params, false
			}
		}
		query = parsed
	}
	paramValue := func(headerName, queryKey string) (string, bool, bool) {
		hv := r.Header.Values(headerName)
		if len(hv) > 1 {
			return "", false, false
		}
		if len(hv) == 1 {
			return hv[0], true, true
		}
		if query != nil {
			if qv, exists := query[queryKey]; exists {
				return qv[0], true, true
			}
		}
		return "", false, true
	}

	if rawDelay, present, ok := paramValue("X-Apexload-Fault-Delay-MS", "delay_ms"); !ok {
		return params, false
	} else if present {
		v, err := strconv.Atoi(rawDelay)
		if err != nil || v < 0 || v > maxFaultDelayMS {
			return params, false
		}
		params.delayMS = v
	}

	if rawBodyDelay, present, ok := paramValue("X-Apexload-Fault-Body-Delay-MS", "body_delay_ms"); !ok {
		return params, false
	} else if present {
		v, err := strconv.Atoi(rawBodyDelay)
		if err != nil || v < 0 || v > maxFaultDelayMS {
			return params, false
		}
		params.bodyDelayMS = v
	}

	if rawProfile, present, ok := paramValue("X-Apexload-Fault-Profile", "profile"); !ok {
		return params, false
	} else if present {
		switch rawProfile {
		case "", "fixed":
			params.profile = "fixed"
		case "bimodal_20_200":
			params.profile = "bimodal_20_200"
		default:
			return params, false
		}
	}

	if rawBytes, present, ok := paramValue("X-Apexload-Fault-Response-Bytes", "resp_bytes"); !ok {
		return params, false
	} else if present {
		v, err := strconv.Atoi(rawBytes)
		if err != nil || v < 0 || v > maxFaultResponseBytes {
			return params, false
		}
		params.responseBytes = v
	}

	hasExplicitStatus := false
	if rawStatus, present, ok := paramValue("X-Apexload-Fault-Status", "status"); !ok {
		return params, false
	} else if present {
		v, err := strconv.Atoi(rawStatus)
		if err != nil {
			return params, false
		}
		switch v {
		case http.StatusOK, http.StatusNoContent, http.StatusTooManyRequests,
			http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable:
			params.statusCode = v
			hasExplicitStatus = true
		default:
			return params, false
		}
	}
	if params.responseBytes > 0 {
		if !hasExplicitStatus {
			params.statusCode = http.StatusOK
		} else if params.statusCode == http.StatusNoContent {
			return params, false
		}
	}
	return params, true
}

func readConfig(path string) (targetConfig, error) {
	var c targetConfig
	if !filepath.IsAbs(path) {
		return c, errors.New("config must be an absolute file path")
	}
	f, err := os.Open(path)
	if err != nil {
		return c, errors.New("cannot open target config")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16384 {
		return c, errors.New("config must be a regular file no larger than 16 KiB")
	}
	decoder := json.NewDecoder(io.LimitReader(f, 16385))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&c); err != nil {
		return targetConfig{}, errors.New("invalid target config")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return targetConfig{}, errors.New("invalid target config")
	}
	if !runPattern.MatchString(c.RunID) || !tokenPattern.MatchString(c.LoadToken) || !tokenPattern.MatchString(c.ObserverToken) || c.LoadToken == c.ObserverToken {
		return targetConfig{}, errors.New("config requires a fault run ID and distinct 32–128 character URL-safe tokens")
	}
	return c, nil
}

type target struct {
	config           targetConfig
	instance         string
	started          float64
	mu               sync.Mutex
	counts           map[string]uint64
	aborted          map[string]uint64
	seq              map[string]uint64
	firstRequest     map[string]float64
	lastRequest      map[string]float64
	perSecond        map[string]map[int64]uint64
	serviceHist      map[string]*latencyHistogram
	perGeneration    map[string]map[uint64]uint64
	highestGen       map[string]uint64
	duplicateOverlap map[string]uint64
}

func unixNow() float64 { return float64(time.Now().UnixNano()) / 1e9 }

func newTarget(c targetConfig) (*target, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, errors.New("cannot generate target instance identity")
	}
	return &target{
		config:           c,
		instance:         hex.EncodeToString(id[:]),
		started:          unixNow(),
		counts:           make(map[string]uint64),
		aborted:          make(map[string]uint64),
		seq:              make(map[string]uint64),
		firstRequest:     make(map[string]float64),
		lastRequest:      make(map[string]float64),
		perSecond:        make(map[string]map[int64]uint64),
		serviceHist:      make(map[string]*latencyHistogram),
		perGeneration:    make(map[string]map[uint64]uint64),
		highestGen:       make(map[string]uint64),
		duplicateOverlap: make(map[string]uint64),
	}, nil
}

func requestedTestID(r *http.Request) (string, bool) {
	values := r.Header.Values("X-Apexload-Fault-Test")
	if len(values) != 1 || !testIDPattern.MatchString(values[0]) {
		return "", false
	}
	return values[0], true
}

func requestedGeneration(r *http.Request) (uint64, bool, bool) {
	values := r.Header.Values("X-Apexload-Fault-Generation")
	if len(values) == 0 {
		return 0, false, true
	}
	if len(values) != 1 {
		return 0, false, false
	}
	gen, err := strconv.ParseUint(values[0], 10, 64)
	if err != nil || gen == 0 {
		return 0, false, false
	}
	return gen, true, true
}

func authorized(r *http.Request, token string) bool {
	values := r.Header.Values("Authorization")
	return len(values) == 1 && subtle.ConstantTimeCompare([]byte(values[0]), []byte("Bearer "+token)) == 1
}

func (t *target) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path != "/load" && r.URL.RawQuery != "" {
		http.Error(w, "query parameters are not supported", http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	switch r.URL.Path {
	case "/healthz":
		w.WriteHeader(http.StatusNoContent)
	case "/load":
		handlerStart := time.Now()
		if !authorized(r, t.config.LoadToken) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		ids := r.Header.Values("X-Apexload-Fault-Run")
		if len(ids) != 1 || ids[0] != t.config.RunID {
			http.Error(w, "run mismatch", http.StatusConflict)
			return
		}
		testID, ok := requestedTestID(r)
		if !ok {
			http.Error(w, "invalid test identity", http.StatusBadRequest)
			return
		}
		gen, hasGen, ok := requestedGeneration(r)
		if !ok {
			http.Error(w, "invalid generation identity", http.StatusBadRequest)
			return
		}
		params, ok := parseLoadFaultParams(r)
		if !ok {
			http.Error(w, "invalid fault parameters", http.StatusBadRequest)
			return
		}

		// Reserve/validate test and generation slots before sleeping without holding t.mu across delay.
		t.mu.Lock()
		count, exists := t.counts[testID]
		if (!exists && len(t.counts) >= maxTestCounters) || count == ^uint64(0) {
			t.mu.Unlock()
			http.Error(w, "counter unavailable", http.StatusServiceUnavailable)
			return
		}
		if hasGen {
			genMap := t.perGeneration[testID]
			genCount, genExists := uint64(0), false
			if genMap != nil {
				genCount, genExists = genMap[gen]
			}
			if (!genExists && len(genMap) >= maxGenerationsPerTest) || genCount == ^uint64(0) {
				t.mu.Unlock()
				http.Error(w, "counter unavailable", http.StatusServiceUnavailable)
				return
			}
			if gen < t.highestGen[testID] && t.duplicateOverlap[testID] == ^uint64(0) {
				t.mu.Unlock()
				http.Error(w, "counter unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		seq := t.seq[testID] + 1
		t.seq[testID] = seq
		t.mu.Unlock()

		delay := time.Duration(params.delayMS) * time.Millisecond
		if params.profile == "bimodal_20_200" {
			if seq%10 == 0 {
				delay = 200 * time.Millisecond
			} else {
				delay = 20 * time.Millisecond
			}
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-r.Context().Done():
				timer.Stop()
				t.mu.Lock()
				if t.aborted[testID] < ^uint64(0) {
					t.aborted[testID]++
				}
				t.mu.Unlock()
				return
			}
		}

		if params.responseBytes > 0 {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", strconv.Itoa(params.responseBytes))
			w.WriteHeader(params.statusCode)
			if params.bodyDelayMS > 0 && params.responseBytes > 1 {
				if _, err := w.Write(staticResponsePayload[:1]); err != nil {
					t.mu.Lock()
					if t.aborted[testID] < ^uint64(0) {
						t.aborted[testID]++
					}
					t.mu.Unlock()
					return
				}
				if flusher, ok := w.(http.Flusher); ok {
					flusher.Flush()
				}
				timer := time.NewTimer(time.Duration(params.bodyDelayMS) * time.Millisecond)
				select {
				case <-timer.C:
				case <-r.Context().Done():
					timer.Stop()
					t.mu.Lock()
					if t.aborted[testID] < ^uint64(0) {
						t.aborted[testID]++
					}
					t.mu.Unlock()
					return
				}
				if _, err := w.Write(staticResponsePayload[1:params.responseBytes]); err != nil {
					t.mu.Lock()
					if t.aborted[testID] < ^uint64(0) {
						t.aborted[testID]++
					}
					t.mu.Unlock()
					return
				}
			} else if _, err := w.Write(staticResponsePayload[:params.responseBytes]); err != nil {
				t.mu.Lock()
				if t.aborted[testID] < ^uint64(0) {
					t.aborted[testID]++
				}
				t.mu.Unlock()
				return
			}
		} else {
			w.WriteHeader(params.statusCode)
		}

		completedAt := time.Now()
		serviceDur := completedAt.Sub(handlerStart)
		completedUnix := float64(completedAt.UnixNano()) / 1e9
		completedSec := completedAt.Unix()

		t.mu.Lock()
		count, exists = t.counts[testID]
		if (!exists && len(t.counts) >= maxTestCounters) || count == ^uint64(0) {
			t.mu.Unlock()
			return
		}
		if hasGen {
			genMap := t.perGeneration[testID]
			if genMap == nil {
				genMap = make(map[uint64]uint64)
				t.perGeneration[testID] = genMap
			}
			genCount, genExists := genMap[gen]
			if (!genExists && len(genMap) >= maxGenerationsPerTest) || genCount == ^uint64(0) {
				t.mu.Unlock()
				return
			}
			highest := t.highestGen[testID]
			if gen < highest && t.duplicateOverlap[testID] == ^uint64(0) {
				t.mu.Unlock()
				return
			}
			genMap[gen] = genCount + 1
			if gen > highest {
				t.highestGen[testID] = gen
			} else if gen < highest {
				t.duplicateOverlap[testID]++
			}
		}
		t.counts[testID] = count + 1
		if first, ok := t.firstRequest[testID]; !ok || completedUnix < first {
			t.firstRequest[testID] = completedUnix
		}
		if last, ok := t.lastRequest[testID]; !ok || completedUnix > last {
			t.lastRequest[testID] = completedUnix
		}
		secMap := t.perSecond[testID]
		if secMap == nil {
			secMap = make(map[int64]uint64)
			t.perSecond[testID] = secMap
		}
		if _, secExists := secMap[completedSec]; secExists || len(secMap) < maxSecondsPerTest {
			if secMap[completedSec] < ^uint64(0) {
				secMap[completedSec]++
			}
		}
		hist := t.serviceHist[testID]
		if hist == nil {
			hist = newLatencyHistogram()
			t.serviceHist[testID] = hist
		}
		hist.observe(serviceDur)
		t.mu.Unlock()
	case "/snapshot":
		if !authorized(r, t.config.ObserverToken) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		testID, ok := requestedTestID(r)
		if !ok {
			http.Error(w, "invalid test identity", http.StatusBadRequest)
			return
		}
		t.mu.Lock()
		var perGen map[string]uint64
		if genMap := t.perGeneration[testID]; len(genMap) > 0 {
			perGen = make(map[string]uint64, len(genMap))
			for g, n := range genMap {
				perGen[strconv.FormatUint(g, 10)] = n
			}
		}
		var perSec map[string]uint64
		if secMap := t.perSecond[testID]; len(secMap) > 0 {
			perSec = make(map[string]uint64, len(secMap))
			for sec, n := range secMap {
				perSec[strconv.FormatInt(sec, 10)] = n
			}
		}
		snapshot := targetSnapshot{
			SchemaVersion:              2,
			RunID:                      t.config.RunID,
			TestID:                     testID,
			TargetInstanceID:           t.instance,
			StartedAt:                  t.started,
			ObservedAt:                 unixNow(),
			TargetRequests:             t.counts[testID],
			FirstRequestAt:             t.firstRequest[testID],
			LastRequestAt:              t.lastRequest[testID],
			AbortedRequests:            t.aborted[testID],
			PerSecondRequests:          perSec,
			ServiceTime:                t.serviceHist[testID].summary(),
			PerGenerationRequests:      perGen,
			HighestGeneration:          t.highestGen[testID],
			DuplicateGenerationOverlap: t.duplicateOverlap[testID],
		}
		t.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(snapshot)
	default:
		http.NotFound(w, r)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] == "observe" {
		return observeCommand(ctx, args[1:], os.Stdout)
	}
	flags := flag.NewFlagSet("apexfault-target", flag.ContinueOnError)
	configPath := flags.String("config", "", "absolute private target.json path")
	listen := flags.String("listen", "127.0.0.1:8090", "listen address; use an explicit interface for a disposable cluster")
	cert := flags.String("tls-cert", "", "optional TLS certificate file (requires tls-key)")
	key := flags.String("tls-key", "", "optional TLS key file (requires tls-cert)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || (*cert == "") != (*key == "") {
		return errors.New("unexpected arguments or incomplete TLS configuration")
	}
	c, err := readConfig(*configPath)
	if err != nil {
		return err
	}
	handler, err := newTarget(c)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr:              *listen,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8192,
	}
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		return errors.New("target listener failed")
	}
	return serveTarget(ctx, server, listener, *cert, *key)
}

func serveTarget(ctx context.Context, server *http.Server, listener net.Listener, cert, key string) error {
	defer listener.Close()
	result := make(chan error, 1)
	go func() {
		if cert != "" {
			result <- server.ServeTLS(listener, cert, key)
		} else {
			result <- server.Serve(listener)
		}
	}()
	select {
	case err := <-result:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return errors.New("target listener failed")
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if server.Shutdown(shutdown) != nil {
			_ = server.Close()
		}
		<-result
		return nil
	}
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "apexfault-target:", err)
		os.Exit(1)
	}
}
