package engine

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/dslwalk"
	"strings"
)

// ParameterAllocation uses dense logical ordinals, never transport VUser IDs.
// Population and blocks are frozen for a run, including its planned ramp.
type ParameterAllocation struct {
	Population int `json:"population"`
	Offset     int `json:"offset"`
	Iterations int `json:"iterations,omitempty"`
}
type ParameterAllocationPreview struct {
	Name       string `json:"name"`
	Rows       int    `json:"rows"`
	BlockSize  int    `json:"block_size"`
	Population int    `json:"population"`
}

// HasAllocatedParameters reports a script whose VUsers each take dense
// logical ordinals for the run: unique allocated parameters, browser session
// identities (one per observer), or a device list (one device per VUser).
// Such a population is frozen.
func HasAllocatedParameters(s *dsl.Script) bool {
	return hasDeviceList(s) || sharesAllocatedRows(s)
}

// sharesAllocatedRows reports a script whose groups draw from one set of
// unique rows or browser session identities. A device list alone shares
// nothing: each group counts from the start of its own.
func sharesAllocatedRows(s *dsl.Script) bool {
	if s == nil {
		return false
	}
	if len(dsl.BrowserSessionIdentities(s)) > 0 {
		return true
	}
	for _, p := range s.Parameters {
		if dsl.AllocatesUniqueRows(p) {
			return true
		}
	}
	return false
}
func allocationValues(p dsl.Parameter, d *DataProvider) ([]string, bool) {
	if len(p.Values) > 0 {
		return p.Values, true
	}
	if d == nil {
		return nil, false
	}
	ds := d.source(p.DataSource)
	if ds == nil {
		return nil, false
	}
	v, ok := ds.columnValues[strings.TrimSpace(p.Column)]
	return v, ok
}

// EffectiveParameterUpdateLookup returns a lookup resolving the update cadence
// that actually governs each parameter, following SameLineAs chains to the
// root master (matching ParameterRuntime.effectiveUpdate).
func EffectiveParameterUpdateLookup(params []dsl.Parameter) func(dsl.Parameter) string {
	return parameterEffectiveUpdateLookup(params)
}

func parameterEffectiveUpdateLookup(params []dsl.Parameter) func(dsl.Parameter) string {
	byName := make(map[string]dsl.Parameter, len(params))
	canonical := make(map[string]string, len(params))
	for _, p := range params {
		byName[p.Name] = p
		key := strings.ToLower(strings.TrimSpace(p.Name))
		if _, exists := canonical[key]; key != "" && !exists {
			canonical[key] = p.Name
		}
	}
	find := func(name string) (string, dsl.Parameter, bool) {
		name = strings.TrimSpace(name)
		if name == "" {
			return "", dsl.Parameter{}, false
		}
		if p, ok := byName[name]; ok {
			return name, p, true
		}
		canon, ok := canonical[strings.ToLower(name)]
		if !ok {
			return "", dsl.Parameter{}, false
		}
		return canon, byName[canon], true
	}
	return func(p dsl.Parameter) string {
		return effectiveParameterUpdateInSet(p, find)
	}
}

func CompileParameterAllocation(params []dsl.Parameter, d *DataProvider, a ParameterAllocation) ([]dsl.Parameter, []ParameterAllocationPreview, error) {
	out := append([]dsl.Parameter(nil), params...)
	effectiveUpdateOf := parameterEffectiveUpdateLookup(out)
	var preview []ParameterAllocationPreview
	for i, p := range out {
		effectiveUpdate := effectiveUpdateOf(p)
		if dsl.CanonicalParameterType(p.Type) == "counter" && p.Selection == "unique" {
			if a.Population <= 0 || a.Offset < 0 || a.Offset >= a.Population {
				return nil, nil, fmt.Errorf("parameter %q requires a valid logical VUser allocation", p.Name)
			}
			if _, err := uniqueCounterBlockStart(p, a.Population-1); err != nil {
				return nil, nil, err
			}
			if effectiveOnExhaustion(p) == "error" && a.Iterations > p.BlockSize && effectiveUpdate == "each_iteration" {
				return nil, nil, fmt.Errorf("parameter %q has a number block smaller than the planned iteration requirement", p.Name)
			}
			preview = append(preview, ParameterAllocationPreview{Name: p.Name, BlockSize: p.BlockSize, Population: a.Population})
			continue
		}
		if !dsl.AllocatesUniqueRows(p) {
			continue
		}
		if a.Population <= 0 || a.Offset < 0 || a.Offset >= a.Population {
			return nil, nil, fmt.Errorf("parameter %q requires a valid logical VUser allocation", p.Name)
		}
		values, ok := allocationValues(p, d)
		if !ok {
			return nil, nil, fmt.Errorf("parameter %q data is unavailable", p.Name)
		}
		rows := len(values) - max(0, p.StartRow-1)
		if rows < 0 {
			rows = 0
		}
		size := p.BlockSize
		if dsl.AutoAllocatesUniqueRows(p) && size == 0 {
			switch {
			case effectiveUpdate == "once":
				size = 1
			case effectiveUpdate == "each_occurrence":
				return nil, nil, fmt.Errorf("parameter %q requires an explicit block size for each-occurrence allocation", p.Name)
			case a.Iterations > 0:
				size = a.Iterations
			default:
				size = rows / a.Population
			}
		}
		if size <= 0 || (a.Population-1) >= (rows+size-1)/size {
			return nil, nil, fmt.Errorf("parameter %q has insufficient unique rows for %d VUsers", p.Name, a.Population)
		}
		if effectiveOnExhaustion(p) == "error" && a.Iterations > size && effectiveUpdate == "each_iteration" {
			return nil, nil, fmt.Errorf("parameter %q has a block smaller than the planned iteration requirement", p.Name)
		}
		if effectiveOnExhaustion(p) == "error" && a.Iterations > 0 && effectiveUpdate != "once" && rows-(a.Population-1)*size < min(size, a.Iterations) {
			return nil, nil, fmt.Errorf("parameter %q would exhaust its final VUser block before the planned iterations complete", p.Name)
		}
		out[i].BlockSize = size
		preview = append(preview, ParameterAllocationPreview{Name: p.Name, Rows: rows, BlockSize: size, Population: a.Population})
	}
	return out, preview, nil
}
func newAllocatedParameterRuntime(params []dsl.Parameter, d *DataProvider, id int, a ParameterAllocation) (*ParameterRuntime, error) {
	compiled, _, err := CompileParameterAllocation(params, d, a)
	if err != nil {
		return nil, err
	}
	pr := NewParameterRuntime(compiled, d, id)
	if pr != nil {
		pr.allocation = &a
	}
	return pr, nil
}

func (pr *ParameterRuntime) inheritAllocatedParameterState(parent *ParameterRuntime) {
	_ = pr.inheritAllocatedParameterStateMask(parent)
}

func (pr *ParameterRuntime) inheritAllocatedParameterStateMask(parent *ParameterRuntime) map[string]bool {
	if pr == nil || parent == nil || parent.allocation == nil {
		return nil
	}
	allocation := *parent.allocation
	pr.allocation = &allocation
	var directOrLinked func(name string, param dsl.Parameter, seen map[string]bool) bool
	directOrLinked = func(name string, param dsl.Parameter, seen map[string]bool) bool {
		if dsl.AllocatesUniqueRows(param) || param.ValueForEachVUser || param.BlockSize > 0 || dsl.CanonicalParameterType(param.Type) == "vuser_id" {
			return true
		}
		if !hasSameLineReference(param) {
			return false
		}
		if seen == nil {
			seen = make(map[string]bool)
		}
		if seen[name] {
			return false
		}
		seen[name] = true
		masterName, master, _, ok := parent.findParameter(param.SameLineAs)
		if !ok {
			return false
		}
		return directOrLinked(masterName, master, seen)
	}
	var inherited map[string]bool
	for name, param := range parent.params {
		if !directOrLinked(name, param, nil) {
			continue
		}
		pr.params[name] = param
		if inherited == nil {
			inherited = make(map[string]bool, len(parent.params))
		}
		inherited[name] = true
		if state := parent.states[name]; state != nil {
			pr.states[name] = cloneParameterStateWithOwnRNG(state, pr.states[name])
		}
	}
	return inherited
}

// Isolated parallel branches do not share a mutable each-occurrence cursor.
// Reject this combination rather than allocating the same row twice.
func ValidateParameterAllocationTopology(s *dsl.Script) error {
	if !HasAllocatedParameters(s) {
		return nil
	}
	effectiveUpdateOf := parameterEffectiveUpdateLookup(s.Parameters)
	var eachOccurrence bool
	for _, p := range s.Parameters {
		if dsl.AllocatesUniqueRows(p) && effectiveUpdateOf(p) == "each_occurrence" {
			eachOccurrence = true
		}
	}
	deviceList := hasDeviceList(s)
	if !eachOccurrence && !deviceList {
		return nil
	}
	return dslwalk.Walk(s, func(ref dslwalk.SurfaceRef) error {
		if ref.Action != nil && ref.Action.Type == "control_parallel" {
			if deviceList {
				return fmt.Errorf("a device list requires sequential actions: a parallel branch would open a second session on its VUser's device")
			}
			return fmt.Errorf("unique each-occurrence parameters require sequential actions; parallel branch cursor sharing is unsupported")
		}
		return nil
	})
}

// PlanScenarioParameterAllocations reserves disjoint ordinals for every group
// executing the same script, before any group or planned ramp starts. Groups
// that draw from shared rows must have the same parameters and data sources,
// and the population counts only their VUsers. A group that is here for its
// device list alone takes none of those rows: its ordinals start at 0, for
// its devices and its parameters alike, and its list and parameters are its
// own. Only the iteration requirement holds for all.
func PlanScenarioParameterAllocations(scripts []*dsl.Script, users []int) ([]ParameterAllocation, error) {
	if len(scripts) != len(users) {
		return nil, fmt.Errorf("invalid scenario allocation input")
	}
	out := make([]ParameterAllocation, len(scripts))
	type cohort struct {
		population, next, iterations int
		// contract is that of the groups that share rows; nil before one.
		contract *[32]byte
	}
	cohorts := map[string]*cohort{}
	keys := make([]string, len(scripts))
	for i, s := range scripts {
		if !HasAllocatedParameters(s) {
			continue
		}
		if users[i] < 0 || users[i] > MaxEngineVUsers {
			return nil, fmt.Errorf("invalid allocation population")
		}
		data, err := json.Marshal(struct {
			Parameters []dsl.Parameter
			Sources    []dsl.DataSource
			Identities []dsl.BrowserIdentity `json:",omitempty"`
		}{s.Parameters, s.DataSources, dsl.BrowserSessionIdentities(s)})
		if err != nil {
			return nil, fmt.Errorf("cannot inspect allocation contract")
		}
		hash := sha256.Sum256(data)
		key := s.ID
		if key == "" {
			key = fmt.Sprintf("anonymous:%x", hash)
		}
		c := cohorts[key]
		if c == nil {
			c = &cohort{iterations: s.Config.RunLogic.Iterations}
			cohorts[key] = c
		}
		sharesRows := sharesAllocatedRows(s)
		if sharesRows && c.contract == nil {
			c.contract = &hash
		}
		if (sharesRows && *c.contract != hash) || c.iterations != s.Config.RunLogic.Iterations {
			return nil, fmt.Errorf("groups sharing a script with unique parameters, browser session identities or a device list require identical parameter contracts and effective iteration requirements")
		}
		if !sharesRows {
			out[i] = ParameterAllocation{Population: users[i], Iterations: c.iterations}
			continue
		}
		keys[i] = key
		if c.population > MaxEngineVUsers-users[i] {
			return nil, fmt.Errorf("allocation population exceeds supported bounds")
		}
		c.population += users[i]
	}
	for i, key := range keys {
		if key == "" {
			continue
		}
		c := cohorts[key]
		if err := checkBrowserSessionPopulation(scripts[i], c.population); err != nil {
			return nil, err
		}
		out[i] = ParameterAllocation{Population: c.population, Offset: c.next, Iterations: c.iterations}
		c.next += users[i]
	}
	return out, nil
}
