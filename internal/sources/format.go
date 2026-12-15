package sources

import (
	"math"
	"strconv"
	"strings"
)

// maxAmount is the largest salary amount worth showing: 100 billion, well
// past the biggest pay package anywhere. Anything larger is a broken or
// hostile value, not pay.
const maxAmount = 100e9

// usableAmount reports whether v can be a salary amount: positive, finite and
// at most maxAmount. Zero, negative, NaN, infinite and huge amounts are missing.
func usableAmount(v float64) bool {
	return v > 0 && v <= maxAmount
}

// formatRange renders a salary range as display text, for example
// "$120,000 – $150,000 a year". currency is an ISO code ("" for none) and
// interval is whatever the source uses ("per-year-salary", "PA", "Per Hour").
// An amount that is not usable (see usableAmount) counts as missing, and with
// both missing there is no salary text: the result is "".
func formatRange(currency string, lo, hi float64, interval string) string {
	if !usableAmount(lo) {
		lo = 0
	}
	if !usableAmount(hi) {
		hi = 0
	}
	if lo == 0 && hi == 0 {
		return ""
	}
	sym := map[string]string{"USD": "$", "CAD": "CA$", "AUD": "A$", "GBP": "£", "EUR": "€", "": ""}
	prefix, ok := sym[strings.ToUpper(currency)]
	if !ok {
		prefix = strings.ToUpper(currency) + " "
	}
	amount := func(v float64) string { return prefix + groupThousands(v) }
	var out string
	switch {
	case lo > 0 && hi > 0 && lo != hi:
		out = amount(lo) + " – " + amount(hi)
	case hi > 0:
		out = amount(hi)
	default:
		out = amount(lo)
	}
	return out + intervalSuffix(interval)
}

func intervalSuffix(interval string) string {
	i := strings.ToLower(strings.TrimSpace(interval))
	switch {
	case strings.Contains(i, "year") || strings.Contains(i, "annual") || i == "pa":
		return " a year"
	case strings.Contains(i, "month") || i == "pm":
		return " a month"
	case strings.Contains(i, "week") || i == "pw":
		return " a week"
	case strings.Contains(i, "day") || i == "pd":
		return " a day"
	case strings.Contains(i, "hour") || i == "ph":
		return " an hour"
	}
	return ""
}

// groupThousands formats 120000 as "120,000", -1922 as "-1,922" and 18.5 as
// "18.50". NaN, infinities and amounts larger in size than maxAmount give "".
func groupThousands(v float64) string {
	if math.IsNaN(v) || math.Abs(v) > maxAmount {
		return ""
	}
	if v != math.Trunc(v) {
		return strconv.FormatFloat(v, 'f', 2, 64)
	}
	sign := ""
	if v < 0 {
		sign, v = "-", -v
	}
	s := strconv.FormatInt(int64(v), 10)
	var b strings.Builder
	b.WriteString(sign)
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// parseAmount reads a salary amount sent as text. Text that is not a number,
// or is out of float64 range ("1e400"), is a missing amount: 0.
func parseAmount(s string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0
	}
	return v
}

// firstNonEmpty returns the first value that is not blank.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// nonEmpty drops blank strings.
func nonEmpty(values []string) []string {
	var out []string
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	return out
}
