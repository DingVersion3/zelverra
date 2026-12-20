package extract

import "testing"

func TestStatedSeniority(t *testing.T) {
	tests := []struct {
		level, title, text, want string
	}{
		// Stated in the title.
		{"senior", "Senior Software Engineer", "", "senior"},
		{"senior", "Sr. Data Analyst", "", "senior"},
		{"lead", "Lead Cashier", "", "lead"},
		{"lead", "Shift Leader", "", "lead"},
		{"lead", "Staff Engineer, Payments", "", "lead"},
		{"lead", "Principal Designer", "", "lead"},
		{"director", "Director of Nursing", "", "director"},
		{"director", "Head of Support", "", "director"},
		{"director", "VP, Operations", "", "director"},
		{"entry", "Junior Accountant", "", "entry"},
		{"entry", "Entry-Level Office Clerk", "", "entry"},
		{"intern", "Software Engineering Intern", "", "intern"},
		{"intern", "Summer Internship - Finance", "", "intern"},
		{"mid", "Mid-Level Backend Engineer", "", "mid"},
		// Stated in the text as a level phrase.
		{"entry", "Software Engineer", "This is an entry-level role for new grads.", "entry"},
		{"entry", "Software Engineer", "We welcome new graduates.", "entry"},
		{"senior", "Product Designer", "We are hiring at senior level.", "senior"},
		{"mid", "Product Designer", "A mid-level position.", "mid"},
		{"intern", "Software Engineer", "Our 12-week internship starts in June.", "intern"},
		// Not stated: guessed from duties, experience or training.
		{"entry", "Cashier", "No experience required. We train you.", "unknown"},
		{"entry", "Crew Member", "Great first job for beginners.", "unknown"},
		{"mid", "Registered Nurse", "3+ years of experience.", "unknown"},
		{"lead", "Warehouse Associate", "You will lead by example and take the lead on safety.", "unknown"},
		{"senior", "Home Health Aide", "Care for seniors in a senior living community.", "unknown"},
		{"entry", "Software Engineer", "You will mentor junior engineers.", "unknown"},
		{"director", "Store Manager", "Report to the district director.", "unknown"},
		// The level in the title must be the one given.
		{"entry", "Senior Software Engineer", "", "unknown"},
		// Whole words only.
		{"intern", "Internal Auditor", "International team.", "unknown"},
		{"lead", "Leadership Development Coordinator", "", "unknown"},
		{"senior", "Seniority Analyst", "", "unknown"},
		{"unknown", "Senior Engineer", "", "unknown"},
	}
	for _, tt := range tests {
		got := statedSeniority(tt.level, Input{Title: tt.title, Text: tt.text})
		if got != tt.want {
			t.Errorf("statedSeniority(%q, title %q, text %q) = %q, want %q", tt.level, tt.title, tt.text, got, tt.want)
		}
	}
}

func TestValidateKeepsOnlyAStatedSeniority(t *testing.T) {
	in := Input{Title: "Cashier", Text: "No experience needed; we train you."}
	f, err := Validate(edit("ambiguities", `[]`), in)
	if err != nil {
		t.Fatal(err)
	}
	if f.Seniority != "unknown" {
		t.Errorf("seniority = %q, want unknown for a posting that states no level", f.Seniority)
	}
	in.Title = "Entry-Level Cashier"
	if f, err = Validate(edit("ambiguities", `[]`), in); err != nil || f.Seniority != "entry" {
		t.Errorf("seniority = %q, %v, want entry when the title states it", f.Seniority, err)
	}
}
