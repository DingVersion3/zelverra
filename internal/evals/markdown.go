package evals

import (
	"fmt"
	"sort"
	"strings"
)

// Markdown is a short summary of the report, worst fields and cases first.
// A redacted report's summary holds the aggregate scores only, so it can go
// in a public CI run summary; otherwise it lists every case and the values
// of the fields each one missed.
func (r Report) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Extraction evals\n\n")
	if r.Model != "" {
		fmt.Fprintf(&b, "Model: `%s`  \n", mdCode(r.Model))
	}
	fmt.Fprintf(&b, "Overall: **%.3f** over %d cases, %d failed (%.0f%%), in %s.\n\n",
		r.Overall, r.Cases, r.Errors, 100*r.ErrorRate(), fmtMS(r.DurationMS))
	fmt.Fprintf(&b, "Ambiguities raised: %d (labels hold %d).\n\n", r.Ambiguities.Got, r.Ambiguities.Want)

	fields := append([]string{}, Fields...)
	sort.SliceStable(fields, func(i, j int) bool { return r.Fields.Get(fields[i]) < r.Fields.Get(fields[j]) })
	b.WriteString("| Field | Score |\n|---|---|\n")
	for _, f := range fields {
		fmt.Fprintf(&b, "| %s | %.3f |\n", f, r.Fields.Get(f))
	}

	occ := append([]GroupScore{}, r.Occupations...)
	sort.SliceStable(occ, func(i, j int) bool { return occ[i].Overall < occ[j].Overall })
	b.WriteString("\n| Occupation | Cases | Failed | Score |\n|---|---|---|---|\n")
	for _, g := range occ {
		fmt.Fprintf(&b, "| %s | %d | %d | %.3f |\n", mdCell(g.Occupation), g.Cases, g.Errors, g.Overall)
	}
	if r.Redacted {
		return b.String()
	}

	res := append([]CaseResult{}, r.Results...)
	sort.SliceStable(res, func(i, j int) bool { return res[i].Overall < res[j].Overall })
	b.WriteString("\n### Cases, worst first\n\n")
	for _, c := range res {
		fmt.Fprintf(&b, "- **%s** (%s): %.3f", mdCell(c.ID), mdCell(c.Occupation), c.Overall)
		if c.ErrorKind != "" {
			fmt.Fprintf(&b, ", failed (%s): `%s`\n", c.ErrorKind, mdCode(c.Error))
			continue
		}
		b.WriteString("\n")
		for _, d := range c.Diffs {
			fmt.Fprintf(&b, "  - %s %.2f: got `%s`, want `%s`\n", d.Field, d.Score, mdCode(string(d.Got)), mdCode(string(d.Want)))
		}
	}
	return b.String()
}

func fmtMS(ms int64) string {
	return fmt.Sprintf("%.1fs", float64(ms)/1000)
}

// mdCell keeps a value on one line and out of the table's syntax.
func mdCell(s string) string {
	s = strings.NewReplacer("|", `\|`, "\n", " ", "\r", " ", "`", "'").Replace(s)
	return s
}

// mdCode keeps a value inside a one-line code span.
func mdCode(s string) string {
	return strings.NewReplacer("`", "'", "\n", " ", "\r", " ").Replace(s)
}
