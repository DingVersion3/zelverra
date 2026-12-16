// Package extract reads structured facts from a job posting's public text
// with an AI model. The model only reads and flags what is unclear; the
// user's rules decide whether a job fits.
package extract

import (
	_ "embed"
	"encoding/json"
)

// SchemaVersion changes whenever the prompt (systemPrompt and prompt in
// prompt.go), Validate's rules or Schema change. Facts are cached by the
// posting text's content hash and this version, so a bump is what makes
// every posting be read again with the new instructions; without one, old
// facts stay in use.
const SchemaVersion = 2

// Cache states, in posting_facts.state.
const (
	StateDone   = "done"   // facts holds validated JSON
	StateFailed = "failed" // error says why; attempts counts tries
)

// MaxAttempts is how many times a text is tried before it is left alone
// until the user asks for it to be read again.
const MaxAttempts = 3

// Schema is the JSON Schema every extraction reply must match.
//
//go:embed schema.json
var Schema json.RawMessage

// Facts is one posting's extracted facts, as the model returns them and as
// the eval and check sets label them.
type Facts struct {
	// Title is the job title as the posting gives it, without location or
	// pay noise ("Cashier - Store 123 - $15/hr" -> "Cashier").
	Title string `json:"title"`
	// Seniority: intern, entry, mid, senior, lead, director, or "unknown"
	// when the posting doesn't say.
	Seniority string `json:"seniority"`
	// YearsRequired is the fewest years of experience asked for, in years
	// (months as fractions: 6 months is 0.5). 0 means the posting says no
	// experience is required; nil means it says nothing about experience.
	// "Preferred" years count only when no required figure is given.
	YearsRequired *float64 `json:"years_required"`
	// Stack: tools, technologies, skills, licenses and certifications the
	// posting asks for, as short names ("Python", "CNA license",
	// "Forklift certification").
	Stack []string `json:"stack"`
	// WorkModes: remote, hybrid, onsite. Empty when the posting doesn't say.
	WorkModes []string `json:"work_modes"`
	// Locations: places the job is in or open to, as "City, ST",
	// "City, Country", a state, a country, or a region ("US").
	Locations []string `json:"locations"`
	// Salary is the stated pay, or nil when none is stated.
	Salary *Salary `json:"salary"`
	// Ambiguities: anything unclear, quoted exactly instead of guessed.
	Ambiguities []Ambiguity `json:"ambiguities"`
}

// Salary is stated pay. Min and Max are equal for a single figure.
type Salary struct {
	Min      *float64 `json:"min"`
	Max      *float64 `json:"max"`
	Currency string   `json:"currency"` // ISO 4217
	Period   string   `json:"period"`   // hour, day, week, month, year
}

// Ambiguity is something the model found unclear.
type Ambiguity struct {
	// Field: seniority, years_required, stack, work_modes, locations,
	// salary or other.
	Field string `json:"field"`
	// Phrase is copied exactly from the posting.
	Phrase string `json:"phrase"`
	// Question asks the user what it means for them.
	Question string `json:"question"`
}

// Allowed values.
var (
	Seniorities     = []string{"intern", "entry", "mid", "senior", "lead", "director", "unknown"}
	WorkModes       = []string{"remote", "hybrid", "onsite"}
	SalaryPeriods   = []string{"hour", "day", "week", "month", "year"}
	AmbiguityFields = []string{"seniority", "years_required", "stack", "work_modes", "locations", "salary", "other"}
)
