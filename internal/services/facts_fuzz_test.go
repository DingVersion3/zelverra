package services

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/extract"
)

// Fuzz tests for the text the posting screen shows from model output. The
// facts are what extract.Validate lets through: years from 0 to 50 in
// hundredths, pay above 0 and at most 100,000,000. Run one with:
//
//	go test -run='^$' -fuzz='^FuzzYearsText$' -fuzztime=2m ./internal/services/

// FuzzYearsText: any years Validate accepts read as a plain phrase: "No
// experience required", 1 to 12 months, or a number of years that reads
// back as the same number, never in exponent form.
func FuzzYearsText(f *testing.F) {
	for _, y := range []float64{0, 0.01, 0.04, 0.5, 0.99, 0.999, 1, 1.5, 2.25, 49.99, 50} {
		f.Add(y)
	}
	f.Fuzz(func(t *testing.T, y float64) {
		if math.IsNaN(y) || y < 0 || y > 50 {
			return // Validate refuses these
		}
		y = math.Round(y*100) / 100 // as Validate stores it
		got := yearsText(&y)
		switch {
		case y == 0:
			if got != "No experience required" {
				t.Fatalf("yearsText(0) = %q", got)
			}
		case y < 1:
			m := regexp.MustCompile(`^(\d+) months?$`).FindStringSubmatch(got)
			if m == nil {
				t.Fatalf("yearsText(%v) = %q", y, got)
			}
			if n, _ := strconv.Atoi(m[1]); n < 1 || n > 12 || (n == 1) != (got == "1 month") {
				t.Fatalf("yearsText(%v) = %q", y, got)
			}
		default:
			num, unit, ok := strings.Cut(got, " ")
			if !ok || (unit != "years" && unit != "year") || (unit == "year") != (y == 1) || strings.ContainsAny(num, "eE") {
				t.Fatalf("yearsText(%v) = %q", y, got)
			}
			if back, err := strconv.ParseFloat(num, 64); err != nil || back != y {
				t.Fatalf("yearsText(%v) = %q reads back as %v", y, got, back)
			}
		}
	})
	if got := yearsText(nil); got != "Not stated" {
		f.Fatalf("yearsText(nil) = %q", got)
	}
}

// amountRe is a formatted amount: thousands separated by commas, and either
// no cents or exactly two digits of them.
var amountRe = regexp.MustCompile(`^[1-9]\d{0,2}(,\d{3})*(\.\d\d)?$|^0\.\d\d$`)

// FuzzFormatAmount: any pay Validate accepts is written with correct
// thousands separators and reads back within half a cent.
func FuzzFormatAmount(f *testing.F) {
	for _, v := range []float64{0.001, 0.005, 0.01, 1, 15.5, 16.655, 999.995, 1000, 85000, 99999.999, 1e8, 99999999.995} {
		f.Add(v)
	}
	f.Fuzz(func(t *testing.T, v float64) {
		if math.IsNaN(v) || v <= 0 || v > 100_000_000 {
			return // Validate refuses these
		}
		got := formatAmount(v)
		if got == "0" {
			// Under half a cent rounds to nothing.
			if v >= 0.005 {
				t.Fatalf("formatAmount(%v) = 0", v)
			}
			return
		}
		if !amountRe.MatchString(got) {
			t.Fatalf("formatAmount(%v) = %q", v, got)
		}
		back, err := strconv.ParseFloat(strings.ReplaceAll(got, ",", ""), 64)
		if err != nil || math.Abs(back-v) > 0.005+1e-9*v {
			t.Fatalf("formatAmount(%v) = %q reads back as %v", v, got, back)
		}
	})
}

// FuzzDoneFacts: whatever reply Validate accepts, once stored, maps to the
// screen's facts without error, with every list non-nil and the salary
// text set when there is a salary.
func FuzzDoneFacts(f *testing.F) {
	f.Add(`{"title":"Cashier","seniority":"entry","years_required":0.5,"stack":["POS"],"work_modes":["onsite"],"locations":["Springfield, IL"],"salary":{"min":16,"max":null,"currency":"chf","period":"hour"},"ambiguities":[]}`)
	f.Add(`{"title":"x","seniority":"unknown","years_required":null,"stack":[],"work_modes":[],"locations":[],"salary":null,"ambiguities":[]}`)
	f.Fuzz(func(t *testing.T, raw string) {
		x, err := extract.Validate(json.RawMessage(raw), extract.Input{Title: "Cashier", Text: "Made-up posting text."})
		if err != nil {
			return
		}
		b, err := json.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		pf, err := doneFacts(store.PostingFact{Facts: string(b), State: extract.StateDone})
		if err != nil {
			t.Fatalf("doneFacts: %v", err)
		}
		if pf.Stack == nil || pf.WorkModes == nil || pf.Locations == nil || pf.Ambiguities == nil {
			t.Fatalf("a nil list: %+v", pf)
		}
		if pf.YearsText == "" || (x.Salary != nil && (pf.Salary == nil || pf.Salary.Text == "")) {
			t.Fatalf("missing text: %+v", pf)
		}
		if pf.Salary != nil && strings.Contains(pf.Salary.Text, "NaN") {
			t.Fatalf("salary text %q", pf.Salary.Text)
		}
	})
}
