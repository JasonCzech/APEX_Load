package prometheus

import (
	"math"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
)

// BaseMetric is the one metric an expression follows: it rises when the
// metric does and falls when it does.
type BaseMetric struct {
	Name string
	// Scale is the constant the metric is multiplied by.
	Scale float64
	// Reshaped says the value is no longer the metric's own on another scale:
	// a rate or an increase, or a sum of several series.
	Reshaped bool

	matchers []*labels.Matcher
}

// Only reports whether the expression selects one value of a label alone.
func (b BaseMetric) Only(label, value string) bool {
	for _, m := range b.matchers {
		if m.Name != label {
			continue
		}
		if m.Type == labels.MatchEqual && m.Value == value {
			return true
		}
		if set := m.SetMatches(); m.Type == labels.MatchRegexp && len(set) == 1 && set[0] == value {
			return true
		}
	}
	return false
}

// ExpressionMetrics reads a frozen query's expression: the metric it follows,
// when it follows one, and every metric it names. A metric is followed through
// sum, avg, min, max, rate, irate, increase and multiplication or division by
// a positive constant; anything else, a ratio or 1 - x above all, can turn it
// around, so no metric is followed through it.
func ExpressionMetrics(q Query) (base BaseMetric, follows bool, names []string) {
	rendered, err := materializeQuery(q)
	if err != nil {
		return BaseMetric{}, false, nil
	}
	parsed, err := parseExpression(rendered.Expression)
	if err != nil {
		return BaseMetric{}, false, nil
	}
	parser.Inspect(parsed, func(n parser.Node, _ []parser.Node) error {
		if v, ok := n.(*parser.VectorSelector); ok {
			if name := selectedMetric(v); name != "" {
				names = append(names, name)
			}
		}
		return nil
	})
	base, follows = followedMetric(parsed)
	return base, follows, names
}

func selectedMetric(v *parser.VectorSelector) string {
	if v.Name != "" {
		return v.Name
	}
	for _, m := range v.LabelMatchers {
		if m.Name == labels.MetricName && m.Type == labels.MatchEqual {
			return m.Value
		}
	}
	return ""
}

func followedMetric(expr parser.Expr) (BaseMetric, bool) {
	switch v := expr.(type) {
	case *parser.ParenExpr:
		return followedMetric(v.Expr)
	case *parser.VectorSelector:
		name := selectedMetric(v)
		return BaseMetric{Name: name, Scale: 1, matchers: v.LabelMatchers}, name != ""
	case *parser.AggregateExpr:
		switch v.Op {
		case parser.SUM, parser.AVG, parser.MIN, parser.MAX:
			base, ok := followedMetric(v.Expr)
			base.Reshaped = base.Reshaped || v.Op == parser.SUM
			return base, ok
		}
	case *parser.Call:
		switch v.Func.Name {
		case "rate", "irate", "increase":
			if matrix, ok := v.Args[0].(*parser.MatrixSelector); ok {
				base, ok := followedMetric(matrix.VectorSelector)
				base.Reshaped = true
				return base, ok
			}
		}
	case *parser.BinaryExpr:
		metric, constant := v.LHS, v.RHS
		factor, ok := positiveConstant(constant)
		if !ok && v.Op == parser.MUL {
			metric, constant = v.RHS, v.LHS
			factor, ok = positiveConstant(constant)
		}
		if !ok || v.Op != parser.MUL && v.Op != parser.DIV {
			return BaseMetric{}, false
		}
		base, follows := followedMetric(metric)
		if v.Op == parser.DIV {
			factor = 1 / factor
		}
		base.Scale *= factor
		return base, follows && base.Scale > 0 && !math.IsInf(base.Scale, 0)
	}
	return BaseMetric{}, false
}

// positiveConstant reads a number, in parentheses or not. A negative one would
// turn the metric around, and zero erase it.
func positiveConstant(expr parser.Expr) (float64, bool) {
	for {
		inner, ok := expr.(*parser.ParenExpr)
		if !ok {
			break
		}
		expr = inner.Expr
	}
	number, ok := expr.(*parser.NumberLiteral)
	if !ok || !(number.Val > 0) || math.IsInf(number.Val, 0) {
		return 0, false
	}
	return number.Val, true
}
