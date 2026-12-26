package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// rcaEnumSource is where the values of a published list are declared: every string
// constant of the package whose name matches, and names in except are of another list
// or are no value. Where the names have no prefix of their own, names starts with
// "beside " and one of them, for every string constant of the same const block.
type rcaEnumSource struct {
	dir, names string
	except     []string
}

var (
	rcaConfidenceSource = rcaEnumSource{"../rca", `^Confidence[A-Z]`, []string{"ConfidenceExplicit", "ConfidenceProvider", "ConfidenceInferred"}}
	rcaValiditySource   = rcaEnumSource{"../rca", `^Validity[A-Z]`, []string{"ValidityRulesVersion"}}
	rcaOutcomeSource    = rcaEnumSource{"../rca", `^Outcome[A-Z]`, nil}
	rcaDirectionSource  = rcaEnumSource{"../rca", `^Direction[A-Z]`, nil}
	rcaPatternSource    = rcaEnumSource{"../rca", `^Pattern[A-Z]`, nil}
	rcaDisproofSource   = rcaEnumSource{"../rca/signatures", `^Falsification[A-Z]`, nil}
	rcaOriginSource     = rcaEnumSource{"../storage", `^RCAOrigin[A-Z]`, nil}
	rcaVerdictSource    = rcaEnumSource{"../storage", `^RCAVerdict[A-Z]`, nil}
	// A cause's status in an analysis and that in a scenario's history share a prefix.
	rcaCauseHistory  = []string{"rcaCauseNew", "rcaCauseRecurring", "rcaCauseResolved", "rcaCauseUnknown"}
	rcaCauseAnalysis = []string{"rcaCauseSupported", "rcaCauseRuledOut", "rcaCauseNotSupported", "rcaCauseNotMeasured", "rcaCauseNotApplicable"}
	// A cause that does not apply is counted and not listed.
	rcaCauseSource = rcaEnumSource{".", `^rcaCause[A-Z]`, append([]string{"rcaCauseNotApplicable"}, rcaCauseHistory...)}
	// What has no analysis is "none", and a project without the feature "not_enabled".
	rcaStateSource   = rcaEnumSource{"../storage", `^RCAState[A-Z]`, nil}
	rcaChartExtremes = []string{"rcaChartHighest", "rcaChartLowest"}
	rcaChartRoles    = []string{"rcaChartSymptom", "rcaChartCause", "rcaChartContradicting", "rcaChartLoad"}
)

// rcaEnumSources says, for each published list, which constants it must hold. more
// are values from another place.
var rcaEnumSources = map[string]struct {
	rcaEnumSource
	more []string
}{
	"rca.Assessment.outcome":           {rcaOutcomeSource, nil},
	"rca.Anomaly.scope":                {rcaEnumSource{"../rca", `^Scope[A-Z]`, nil}, nil},
	"rca.Anomaly.direction":            {rcaDirectionSource, nil},
	"rca.Anomaly.pattern":              {rcaPatternSource, nil},
	"rca.Hypothesis.confidence":        {rcaConfidenceSource, nil},
	"rca.GraphEdge.confidence":         {rcaEnumSource{"../rca", `^Confidence[A-Z]`, []string{"ConfidenceHigh", "ConfidenceMedium", "ConfidenceLow"}}, nil},
	"rca.HypothesisVariant.confidence": {rcaConfidenceSource, nil},
	"rca.FalsificationResult.status":   {rcaDisproofSource, nil},
	"rca.MappingImpact.before":         {rcaConfidenceSource, nil},
	"rca.MappingImpact.after":          {rcaConfidenceSource, nil},
	"rca.ConfidenceTier.word":          {rcaConfidenceSource, nil},
	"rca.Coverage.status":              {rcaEnumSource{"../rca", `^Coverage[A-Z]`, nil}, nil},
	"rca.CoverageSuggestion.action":    {rcaEnumSource{"../rca", `^Suggest[A-Z]`, nil}, nil},
	"rca.Validity.verdict":             {rcaValiditySource, nil},
	"rca.ValidityWindow.verdict":       {rcaValiditySource, nil},
	"rca.Detection.status":             {rcaEnumSource{"../rca", `^Detection[A-Z]`, nil}, nil},

	"RCAAnalysisResponse.state":                 {rcaStateSource, []string{rcaSummaryNone}},
	"RCAAnalysisResponse.origin":                {rcaOriginSource, nil},
	"ReportRootCauseSummary.state":              {rcaStateSource, []string{rcaSummaryNone, rcaSummaryNotEnabled}},
	"ReportRootCauseSummary.origin":             {rcaOriginSource, nil},
	"ReportRootCauseSummary.outcome":            {rcaOutcomeSource, nil},
	"ReportRootCauseSummary.validity":           {rcaValiditySource, nil},
	"ReportRootCauseLatest.state":               {rcaStateSource, []string{rcaSummaryNone}},
	"ReportRootCauseLatest.origin":              {rcaOriginSource, nil},
	"ReportRootCause.source":                    {rcaEnumSource{".", `^reportRootCauseV[0-9]`, nil}, nil},
	"ReportRootCauseHypothesis.disproof_status": {rcaDisproofSource, nil},
	"ReportRootCauseCause.status":               {rcaCauseSource, nil},
	"ReportConsideredCause.status":              {rcaCauseSource, nil},
	"ReportNextStep.kind":                       {rcaEnumSource{".", `^rcaStep[A-Z]`, nil}, nil},
	"RCANarrative.template":                     {rcaEnumSource{".", `^rcaNarrative[A-Z]`, []string{"rcaNarrativeVersion"}}, nil},
	"RCANarrativeClaim.kind":                    {rcaEnumSource{".", `^rcaClaim[A-Z]`, nil}, nil},
	"RCACritique.author_kind":                   {rcaEnumSource{".", `^rcaCritiqueBy[A-Z]`, nil}, nil},
	"RCAChartSeries.role":                       {rcaEnumSource{".", `^rcaChart[A-Z]`, append([]string{"rcaChartFlatTitle"}, rcaChartExtremes...)}, nil},
	"RCAChartSeries.extreme":                    {rcaEnumSource{".", `^rcaChart[A-Z]`, append([]string{"rcaChartFlatTitle"}, rcaChartRoles...)}, nil},
	"RCAHistoryFinding.confidence":              {rcaConfidenceSource, nil},
	"RCAHistoryFinding.status":                  {rcaEnumSource{".", `^rcaCause[A-Z]`, rcaCauseAnalysis}, nil},
	"RCADiffHypothesis.change":                  {rcaEnumSource{".", `^rcaDiff[A-Z]`, []string{"rcaDiffSchema"}}, nil},
	"RCADiffHypothesis.confidence_before":       {rcaConfidenceSource, nil},
	"RCADiffHypothesis.confidence_after":        {rcaConfidenceSource, nil},
	"RCADiffRevision.outcome":                   {rcaOutcomeSource, nil},
	"RCAHandoff.confidence":                     {rcaConfidenceSource, nil},
	"RCAHandoff.disproof_status":                {rcaDisproofSource, nil},
	"RCAVerdict.verdict":                        {rcaVerdictSource, nil},
	"rcaVerdictRequest.verdict":                 {rcaVerdictSource, nil},
	"rcaMappingDefinition.decision":             {rcaEnumSource{"../rca", `beside MappingApproved`, nil}, nil},
	"rcaMetricKindDefinition.polarity":          {rcaEnumSource{"../rca/signatures", `beside HigherIsWorse`, nil}, nil},
	"RunLinkProblem.setting":                    {rcaEnumSource{".", `^linkSetting[A-Z]`, nil}, nil},
	"RCAProvisionalResponse.reason":             {rcaEnumSource{".", `beside rcaProvisionalDisabled`, nil}, nil},
	"RCAProvisionalReading.state":               {rcaEnumSource{".", `beside rcaProvisionalReadingState`, nil}, nil},
	"RCAProvisionalValidity.verdict":            {rcaValiditySource, nil},
	"RCAProvisionalChange.direction":            {rcaDirectionSource, nil},
	"RCAProvisionalChange.pattern":              {rcaPatternSource, nil},
	"RCAProvisionalExplanation.confidence":      {rcaConfidenceSource, nil},
}

// goPackageFiles are the parsed files of a package, without its tests.
func goPackageFiles(t *testing.T, dir string) []*ast.File {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(names) == 0 {
		t.Fatalf("%s: %d files, %v", dir, len(names), err)
	}
	var out []*ast.File
	set := token.NewFileSet()
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(set, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, file)
	}
	return out
}

// A value added to the constants of a published list, or taken from them, must be
// added to the list, or taken from it.
func TestRCAContractListsHoldEveryConstant(t *testing.T) {
	constants, blocks := map[string]map[string]string{}, map[string]token.Pos{}
	of := func(source rcaEnumSource) []string {
		if constants[source.dir] == nil {
			found := map[string]string{}
			for _, file := range goPackageFiles(t, source.dir) {
				for _, decl := range file.Decls {
					block, ok := decl.(*ast.GenDecl)
					if !ok || block.Tok != token.CONST {
						continue
					}
					for _, spec := range block.Specs {
						spec := spec.(*ast.ValueSpec)
						for i, name := range spec.Names {
							if i < len(spec.Values) {
								if literal, ok := spec.Values[i].(*ast.BasicLit); ok && literal.Kind == token.STRING {
									found[name.Name], _ = strconv.Unquote(literal.Value)
									blocks[source.dir+"."+name.Name] = block.Pos()
								}
							}
						}
					}
				}
			}
			constants[source.dir] = found
		}
		var out []string
		named := regexp.MustCompile(source.names).MatchString
		if one, ok := strings.CutPrefix(source.names, "beside "); ok {
			named = func(name string) bool { return blocks[source.dir+"."+name] == blocks[source.dir+"."+one] }
		}
		for name, value := range constants[source.dir] {
			if named(name) && !slices.Contains(source.except, name) {
				out = append(out, value)
			}
		}
		return out
	}
	listed := map[string]bool{}
	for name, fields := range rcaContractEnums() {
		for field, values := range fields {
			key := name + "." + field
			listed[key] = true
			source, ok := rcaEnumSources[key]
			if !ok {
				if key != "rcaMetricKindDefinition.kind" { // It is read from its source.
					t.Errorf("%s has no source: say which constants it must hold", key)
				}
				continue
			}
			want, got := append(of(source.rcaEnumSource), source.more...), slices.Clone(values)
			slices.Sort(want)
			slices.Sort(got)
			if !slices.Equal(want, got) {
				t.Errorf("%s lists %q, and its constants are %q", key, got, want)
			}
		}
	}
	for key := range rcaEnumSources {
		if !listed[key] {
			t.Errorf("%s has a source and no list", key)
		}
	}
}

// Every list is of a text field of a record, and is in the published contract. A
// field that was renamed would lose its list without a word.
func TestRCAContractListsAreAllPublished(t *testing.T) {
	fields, records := map[string]bool{}, map[string][]string{}
	for dir, prefix := range map[string]string{".": "", "../rca": "rca."} {
		for _, file := range goPackageFiles(t, dir) {
			ast.Inspect(file, func(node ast.Node) bool {
				spec, ok := node.(*ast.TypeSpec)
				if !ok {
					return true
				}
				record, ok := spec.Type.(*ast.StructType)
				if !ok {
					return true
				}
				for _, field := range record.Fields.List {
					if field.Tag != nil {
						tag, _ := strconv.Unquote(field.Tag.Value)
						if name, _, _ := strings.Cut(reflect.StructTag(tag).Get("json"), ","); name != "" && name != "-" {
							records[prefix+spec.Name.Name] = append(records[prefix+spec.Name.Name], name)
						}
					}
					if kind, ok := field.Type.(*ast.Ident); ok && kind.Name == "string" && field.Tag != nil {
						tag, _ := strconv.Unquote(field.Tag.Value)
						name, _, _ := strings.Cut(reflect.StructTag(tag).Get("json"), ",")
						fields[prefix+spec.Name.Name+"."+name] = true
					}
				}
				return true
			})
		}
	}
	data, err := os.ReadFile(swaggerOutputPath)
	if err != nil {
		t.Fatal(err)
	}
	var spec any
	if err := yaml.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	var objects []map[string]any
	var walk func(any)
	walk = func(node any) {
		switch node := node.(type) {
		case map[string]any:
			if properties, ok := node["properties"].(map[string]any); ok {
				objects = append(objects, properties)
			}
			for _, inner := range node {
				walk(inner)
			}
		case []any:
			for _, inner := range node {
				walk(inner)
			}
		}
	}
	walk(spec)
	for name, lists := range rcaContractEnums() {
		// The contract writes a record out wherever it is used, without its name: it is
		// an object with the record's fields and no others.
		var places []map[string]any
		for _, properties := range objects {
			if len(properties) == len(records[name]) && !slices.ContainsFunc(records[name], func(field string) bool { return properties[field] == nil }) {
				places = append(places, properties)
			}
		}
		for field, values := range lists {
			if !fields[name+"."+field] {
				t.Errorf("%s has no text field %s", name, field)
				continue
			}
			if len(places) == 0 {
				t.Errorf("%s is not in the contract", name)
			}
			for _, properties := range places {
				property, _ := properties[field].(map[string]any)
				listed, _ := property["enum"].([]any)
				if !slices.EqualFunc(listed, values, func(got any, want string) bool { return got == want }) {
					t.Errorf("the contract lists %v for %s.%s", listed, name, field)
					break
				}
			}
		}
	}
}
