package prometheus

import (
	"math"
	"slices"
	"time"

	"github.com/prometheus/common/model"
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
	// Summed says several series were added up, and Averaged, Lowest and Highest
	// that one value stands for several by its avg, min or max.
	Summed, Averaged, Lowest, Highest bool
	// Increased says the value is an increase over a range, not a rate.
	Increased bool
	// Window is the longest range the expression reads at each time, whether or
	// not it follows one metric.
	Window time.Duration

	matchers []*labels.Matcher
	// pooled says a plain sum was read and no ratio of it yet, by which labels.
	pooled   bool
	pooledBy []string
	// averagedBy are the labels an average kept: what each averaged value is of,
	// also where an outer aggregation then picked one of them.
	averagedBy []string
}

// AveragedBy reports whether each average in the expression is of one value of a
// label alone, whether or not the result still carries that label.
func (b BaseMetric) AveragedBy(label string) bool {
	return b.Averaged && slices.Contains(b.averagedBy, label)
}

// average notes an average that kept some labels, of what may be averages already.
func (b *BaseMetric) average(kept []string) {
	if b.Averaged {
		kept = both(b.averagedBy, kept)
	}
	b.Averaged, b.averagedBy = true, kept
}

// keptLabels are the labels an aggregation is known to keep: none for "without".
func keptLabels(v *parser.AggregateExpr) []string {
	if v.Without {
		return nil
	}
	return v.Grouping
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

// Selects reports whether the expression selects one value of a label.
func (b BaseMetric) Selects(label string) bool {
	return slices.ContainsFunc(b.matchers, func(m *labels.Matcher) bool {
		return m.Name == label && (m.Type == labels.MatchEqual && m.Value != "" || m.Type == labels.MatchRegexp && len(m.SetMatches()) == 1)
	})
}

// Never reports whether the expression leaves one value of a label out.
func (b BaseMetric) Never(label, value string) bool {
	return slices.ContainsFunc(b.matchers, func(m *labels.Matcher) bool { return m.Name == label && !m.Matches(value) })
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
	var window time.Duration
	parser.Inspect(parsed, func(n parser.Node, _ []parser.Node) error {
		switch v := n.(type) {
		case *parser.VectorSelector:
			if name := selectedMetric(v); name != "" {
				names = append(names, name)
			}
		case *parser.MatrixSelector:
			window = max(window, v.Range)
		case *parser.SubqueryExpr:
			window = max(window, v.Range)
		}
		return nil
	})
	base, follows = followedMetric(parsed)
	base.Window = window
	return base, follows, names
}

func selectedMetric(v *parser.VectorSelector) string {
	if v.Name != "" {
		return v.Name
	}
	for _, m := range v.LabelMatchers {
		if m.Name == model.MetricNameLabel && m.Type == labels.MatchEqual {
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
			base.Summed = base.Summed || v.Op == parser.SUM
			if v.Op == parser.AVG {
				base.average(keptLabels(v))
			}
			base.Lowest = base.Lowest || v.Op == parser.MIN
			base.Highest = base.Highest || v.Op == parser.MAX
			return base, ok
		}
	case *parser.Call:
		switch v.Func.Name {
		case "rate", "irate", "increase":
			if matrix, ok := v.Args[0].(*parser.MatrixSelector); ok {
				base, ok := followedMetric(matrix.VectorSelector)
				base.Reshaped, base.Increased = true, v.Func.Name == "increase"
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

// LeadingMetric reads which way a query's value moves with the first of the
// wanted metrics it reads: 1 as the metric does, -1 against it, and 0 when the
// expression does not say. The numerator of a ratio leads it, also when the
// metric is part of the denominator. It says nothing of the value's scale, but
// Summed says several ratios were added up, and Averaged, Lowest and Highest
// that the value, not the metric, stands for several: 1 less the least that is
// free is the most in use, and one sum over another is an average.
func LeadingMetric(q Query, wanted []string) (BaseMetric, int) {
	rendered, err := materializeQuery(q)
	if err != nil {
		return BaseMetric{}, 0
	}
	parsed, err := parseExpression(rendered.Expression)
	if err != nil {
		return BaseMetric{}, 0
	}
	lead := leadIn(parsed, wanted)
	lead.base.Summed = lead.base.Summed || lead.base.Name != "" && addsUp(parsed, lead.base.Name)
	return lead.base, lead.sign
}

// leading is how an expression moves with a metric. One that does not read
// the metric at all has none.
type leading struct {
	base BaseMetric
	sign int
	none bool
}

func (l leading) turned() leading {
	l.sign = -l.sign
	l.base.Lowest, l.base.Highest = l.base.Highest, l.base.Lowest
	return l
}

// with joins two terms that move the value the same way: they must agree.
func (l leading) with(other leading) leading {
	switch {
	case l.none:
		return other
	case other.none:
		return l
	case l.sign != other.sign:
		l.sign = 0
	}
	switch {
	case !l.base.Averaged:
		l.base.averagedBy = other.base.averagedBy
	case other.base.Averaged:
		l.base.averagedBy = both(l.base.averagedBy, other.base.averagedBy)
	}
	switch {
	case !l.base.pooled:
		l.base.pooledBy = other.base.pooledBy
	case other.base.pooled:
		l.base.pooledBy = both(l.base.pooledBy, other.base.pooledBy)
	}
	l.base.Averaged = l.base.Averaged || other.base.Averaged
	l.base.Lowest = l.base.Lowest || other.base.Lowest
	l.base.Highest = l.base.Highest || other.base.Highest
	l.base.pooled = l.base.pooled || other.base.pooled
	return l
}

// both are the labels in each of two lists.
func both(a, b []string) []string {
	return slices.DeleteFunc(slices.Clone(a), func(label string) bool { return !slices.Contains(b, label) })
}

func leadIn(expr parser.Expr, wanted []string) leading {
	switch v := expr.(type) {
	case *parser.ParenExpr:
		return leadIn(v.Expr, wanted)
	case *parser.StepInvariantExpr:
		return leadIn(v.Expr, wanted)
	case *parser.UnaryExpr:
		lead := leadIn(v.Expr, wanted)
		if v.Op == parser.SUB {
			return lead.turned()
		}
		return lead
	case *parser.NumberLiteral, *parser.StringLiteral:
		return leading{none: true}
	case *parser.VectorSelector:
		name := selectedMetric(v)
		if !slices.Contains(wanted, name) {
			return leading{none: true}
		}
		return leading{base: BaseMetric{Name: name, matchers: v.LabelMatchers}, sign: 1}
	case *parser.MatrixSelector:
		return leadIn(v.VectorSelector, wanted)
	case *parser.SubqueryExpr:
		return leadIn(v.Expr, wanted)
	case *parser.AggregateExpr:
		lead := leadIn(v.Expr, wanted)
		lead.base.Summed = lead.base.Summed || v.Op == parser.SUM && hasRatio(v.Expr)
		switch {
		case v.Op == parser.SUM && !hasRatio(v.Expr):
			lead.base.pooled, lead.base.pooledBy = true, keptLabels(v)
		case v.Op == parser.AVG || v.Op == parser.QUANTILE:
			lead.base.average(keptLabels(v))
		}
		lead.base.Lowest = lead.base.Lowest || v.Op == parser.MIN
		lead.base.Highest = lead.base.Highest || v.Op == parser.MAX
		switch v.Op {
		case parser.SUM, parser.AVG, parser.MIN, parser.MAX, parser.QUANTILE, parser.TOPK, parser.BOTTOMK:
			return lead
		}
		lead.sign = 0
		return lead
	case *parser.Call:
		var lead leading
		lead.none = true
		for _, arg := range v.Args {
			lead = lead.with(leadIn(arg, wanted))
		}
		switch v.Func.Name {
		case "rate", "irate", "increase", "delta", "idelta", "clamp", "clamp_min", "clamp_max", "round", "ceil", "floor", "sqrt", "ln", "log2", "log10", "exp",
			"avg_over_time", "min_over_time", "max_over_time", "sum_over_time", "last_over_time", "quantile_over_time",
			"histogram_quantile", "histogram_avg", "histogram_sum", "label_replace", "label_join", "sort", "sort_desc", "scalar", "vector":
			return lead
		}
		lead.sign = 0
		return lead
	case *parser.BinaryExpr:
		left, right := leadIn(v.LHS, wanted), leadIn(v.RHS, wanted)
		switch {
		case v.Op == parser.ADD || v.Op == parser.LOR:
			return left.with(right)
		case v.Op == parser.SUB:
			return left.with(right.turned())
		case v.Op == parser.MUL:
			lead := left.with(right)
			if negativeConstant(v.LHS) != negativeConstant(v.RHS) {
				return lead.turned()
			}
			return lead
		case v.Op == parser.DIV:
			lead := left
			if left.none {
				lead = right.turned()
			}
			if lead.base.pooled && !isConstant(v.LHS) && !isConstant(v.RHS) {
				lead.base.average(lead.base.pooledBy)
				lead.base.pooled = false
			}
			if negativeConstant(v.LHS) != negativeConstant(v.RHS) {
				return lead.turned()
			}
			return lead
		case v.Op == parser.LAND || v.Op == parser.LUNLESS || v.Op.IsComparisonOperator() && !v.ReturnBool:
			return left
		}
		lead := left.with(right)
		lead.sign = 0
		return lead
	}
	return leading{}
}

// addsUp reports whether an expression's value is a sum of a metric's series: one
// that is not then divided, as one total is by another.
func addsUp(expr parser.Expr, metric string) bool {
	found := false
	parser.Inspect(expr, func(n parser.Node, path []parser.Node) error {
		v, ok := n.(*parser.VectorSelector)
		if !ok || selectedMetric(v) != metric {
			return nil
		}
		summed := false
		for _, above := range slices.Backward(path) {
			switch above := above.(type) {
			case *parser.AggregateExpr:
				summed = summed || above.Op == parser.SUM
			case *parser.BinaryExpr:
				if above.Op == parser.DIV && !isConstant(above.RHS) {
					summed = false
				}
			}
		}
		found = found || summed
		return nil
	})
	return found
}

// hasRatio reports whether an expression divides by anything but a number.
func hasRatio(expr parser.Expr) bool {
	found := false
	parser.Inspect(expr, func(n parser.Node, _ []parser.Node) error {
		if v, ok := n.(*parser.BinaryExpr); ok && v.Op == parser.DIV && !isConstant(v.RHS) {
			found = true
		}
		return nil
	})
	return found
}

func negativeConstant(expr parser.Expr) bool {
	switch v := expr.(type) {
	case *parser.ParenExpr:
		return negativeConstant(v.Expr)
	case *parser.UnaryExpr:
		return v.Op == parser.SUB && !negativeConstant(v.Expr) && isConstant(v.Expr)
	case *parser.NumberLiteral:
		return v.Val < 0
	}
	return false
}

func isConstant(expr parser.Expr) bool {
	switch v := expr.(type) {
	case *parser.ParenExpr:
		return isConstant(v.Expr)
	case *parser.UnaryExpr:
		return isConstant(v.Expr)
	case *parser.NumberLiteral:
		return true
	}
	return false
}
