package rules

import "strings"

// NormalizeCompany turns a company name into the form names are compared
// in: lower case, punctuation and legal suffixes ("Inc.", "LLC", "GmbH")
// dropped, spaces collapsed. "GitLab Inc." and "gitlab" are the same company.
//
// STUB: lower case and collapsed spaces only, until the companies task lands.
func NormalizeCompany(name string) string {
	return strings.Join(strings.Fields(strings.ToLower(name)), " ")
}

// IsBig reports whether a normalized company name is on the big-company
// list that ships with the app.
//
// STUB: the list is empty until the companies task lands.
func IsBig(norm string) bool { return false }

// BigListSize is how many companies the big-company list holds.
func BigListSize() int { return 0 }
