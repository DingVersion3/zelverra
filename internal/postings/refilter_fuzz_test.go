package postings

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/rules"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// FuzzRefilter stores one made-up posting under random rules and company
// choices and checks that the verdict stored at ingest is what Evaluate
// says, and that Refilter, which reads the posting back from the database,
// agrees with it. Run it with:
//
//	go test -run='^$' -fuzz='^FuzzRefilter$' -fuzztime=60s ./internal/postings/
func FuzzRefilter(f *testing.F) {
	ctx := context.Background()
	conn, err := db.Open(ctx, ":memory:") // in memory: fuzzing does many small writes
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { conn.Close() })
	s := New(conn)
	s.now = func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }

	f.Add("Acme Robotics", "Senior Backend Engineer", "Go and Postgres.", "Springfield, IL", "senior", "go", byte(0x10), byte(3), byte(1), false)
	f.Add("Walmart Inc.", "Night Stocker", "Stock shelves.", "Remote - US", "remote", "Springfield", byte(0x54), byte(1), byte(4), true)
	f.Add(" The Acme Co. ", " Cashier ", "Run the till.", "", "", "", byte(0), byte(0x0e), byte(0), false)
	f.Add("Bolt\x00Grocers", "Clerk\x00Night", "a\x00b", "Austin\x00TX", "clerk", "\x00", byte(0x01), byte(0x07), byte(2), false)
	f.Add("Acme", "Data Analyst", "SQL", "Berlin \xff", "\xff", "berlin \xff", byte(0x45), byte(3), byte(1), false)
	f.Add("Acme", "Data Analyst", "SQL", "Montréal", "montréal", "Montréal", byte(0x44), byte(3), byte(1), false)
	f.Fuzz(func(t *testing.T, company, title, desc, loc, w1, w2 string, kinds, flags, modes byte, userStatus bool) {
		for _, stmt := range []string{"DELETE FROM postings", "DELETE FROM rules", "DELETE FROM companies"} {
			if _, err := conn.ExecContext(ctx, stmt); err != nil {
				t.Fatal(err)
			}
		}
		for i, w := range []string{w1, w2} {
			k := rules.UserKinds[int(kinds>>(4*i)&0xf)%len(rules.UserKinds)]
			_, err := s.q.CreateRule(ctx, store.CreateRuleParams{Kind: string(k), Value: w, NormValue: rules.NormValue(w)})
			if err != nil && !strings.Contains(err.Error(), "UNIQUE") {
				t.Fatalf("create rule %q: %v", w, err)
			}
		}
		if n := rules.NormalizeCompany(company); n != "" && flags&4 != 0 {
			list := "tier1"
			if flags&8 != 0 {
				list = "blocked"
			}
			if _, err := s.q.CreateCompany(ctx, store.CreateCompanyParams{Name: company, NormName: n, List: list}); err != nil {
				t.Fatal(err)
			}
		}
		if err := rules.SaveSwitches(ctx, s.q, flags&1 != 0, true, flags&2 != 0); err != nil {
			t.Fatal(err)
		}
		if err := rules.SaveSettings(ctx, s.q, rules.Settings{Levels: fuzzLevels(flags >> 4), WorkModes: fuzzModes(modes >> 4)}); err != nil {
			t.Fatal(err)
		}
		set, err := rules.Load(ctx, s.q)
		if err != nil {
			t.Fatal(err)
		}

		p := sources.Posting{Key: "fuzz:1", Company: company, Title: title, Description: desc,
			Locations: []string{loc}, WorkModes: fuzzModes(modes), URL: "https://example.com/1"}
		if _, err := s.Ingest(ctx, 0, sources.Result{Postings: []sources.Posting{p}}); err != nil {
			t.Fatalf("ingest: %v", err)
		}
		want := rules.Evaluate(rules.Posting{Company: capField(company, maxCompany), Title: capField(title, maxTitle),
			Description: capText(desc), Locations: capLocations(p.Locations), WorkModes: p.WorkModes}, set)
		row := onlyRow(t, s)
		if got := verdictOf(row); got != want || row.Status != statusAfter(statusFound, want) {
			t.Fatalf("ingest stored %+v (status %q), Evaluate says %+v", got, row.Status, want)
		}

		// A status the user set survives the rules.
		if userStatus {
			if err := s.SetStatus(ctx, row.ID, "shortlisted"); err != nil {
				t.Fatal(err)
			}
		}
		c, err := s.Refilter(ctx)
		if err != nil {
			t.Fatalf("refilter: %v", err)
		}
		after := onlyRow(t, s)
		if got := verdictOf(after); got != want {
			t.Fatalf("refilter changed the verdict of an unchanged posting: ingest %+v, refilter %+v (company %q, title %q, location %q)",
				want, got, company, title, loc)
		}
		wantStatus := statusAfter(statusFound, want)
		if userStatus {
			wantStatus = "shortlisted"
		}
		if after.Status != wantStatus {
			t.Fatalf("status after refilter = %q, want %q", after.Status, wantStatus)
		}
		if c.Shown+c.FilteredOut != 1 || (c.FilteredOut == 1) != (wantStatus == statusFilteredOut) {
			t.Fatalf("counts %+v for one posting with status %q", c, wantStatus)
		}
	})
}

func onlyRow(t *testing.T, s *Store) store.ListPostingsToFilterRow {
	t.Helper()
	rows, err := s.q.ListPostingsToFilter(context.Background(), store.ListPostingsToFilterParams{MaxRows: 10})
	if err != nil || len(rows) != 1 {
		t.Fatalf("stored rows = %d, err %v", len(rows), err)
	}
	return rows[0]
}

func verdictOf(r store.ListPostingsToFilterRow) rules.Verdict {
	return rules.Verdict{Tier: rules.Tier(r.Tier), Code: rules.Code(r.FilterCode), RuleID: r.FilterRuleID.Int64, Detail: r.FilterDetail}
}

func fuzzModes(mask byte) []sources.WorkMode {
	var ms []sources.WorkMode
	for i, m := range []sources.WorkMode{sources.WorkModeOnsite, sources.WorkModeHybrid, sources.WorkModeRemote} {
		if mask&(1<<i) != 0 {
			ms = append(ms, m)
		}
	}
	return ms
}

func fuzzLevels(mask byte) []rules.Level {
	var ls []rules.Level
	for i, l := range rules.Levels {
		if mask&(1<<i) != 0 {
			ls = append(ls, l)
		}
	}
	return ls
}
