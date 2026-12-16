// Package factread reads the user's own resume and cover letters into fact
// bank fields with an AI model. The result is a draft for the user to
// review and correct; nothing in it is used until they save it.
//
// Every request is marked personal, so the router keeps it on local models
// unless the user opted in to cloud processing. Nothing here logs, and no
// error quotes the documents or the model's reply.
package factread

import (
	_ "embed"
	"encoding/json"
)

// Document kinds.
const (
	KindResume      = "resume"
	KindCoverLetter = "cover_letter"
)

// Doc is one imported file's plain text.
type Doc struct {
	Kind string // KindResume or KindCoverLetter
	Text string
}

// SchemaName names the reply schema for providers' structured output.
const SchemaName = "resume_facts"

// Schema is the JSON Schema every reply must match.
//
//go:embed schema.json
var Schema json.RawMessage

// Draft is what the model read, for the user to review and correct. Lists
// are never nil. Email, phone, full name and every URL are found in the
// documents; anything the model wrote that is not there is left out.
type Draft struct {
	Contact    Contact      `json:"contact"`
	Experience []Experience `json:"experience"`
	Education  []Education  `json:"education"`
	Projects   []Project    `json:"projects"`
	// Skills: hard skills, tools, technologies, licenses and
	// certifications, as short names, each once.
	Skills []string `json:"skills"`
}

// Contact is the person's own details.
type Contact struct {
	FullName string `json:"full_name"`
	Email    string `json:"email"`
	Phone    string `json:"phone"`
	Location string `json:"location"`
	Links    []Link `json:"links"`
}

// Link is one of the person's web links. URL is always http or https.
type Link struct {
	Label string `json:"label"` // such as "GitHub" or "Portfolio"; may be empty
	URL   string `json:"url"`
}

// Experience is one job. Start and End are as the document writes them
// ("Mar 2021", "2019", "Present"); empty when absent.
type Experience struct {
	Title    string `json:"title"`
	Company  string `json:"company"`
	Location string `json:"location"`
	Start    string `json:"start"`
	End      string `json:"end"`
	Summary  string `json:"summary"` // one or two sentences, the document's words
}

// Education is one school.
type Education struct {
	School string `json:"school"`
	Degree string `json:"degree"`
	Field  string `json:"field"`
	Start  string `json:"start"`
	End    string `json:"end"`
}

// Project is one project the documents list.
type Project struct {
	Name    string   `json:"name"`
	URL     string   `json:"url"` // http or https, or empty
	Summary string   `json:"summary"`
	Stack   []string `json:"stack"`
}
