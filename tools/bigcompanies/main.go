// Command bigcompanies rebuilds internal/rules/bigcompanies.txt, the
// big-company list that ships with Zelverra, from Wikidata (CC0).
//
// The selection rule: US businesses (see isUS) that are not also a government agency,
// nonprofit or school, and not dissolved. One qualifies by a most recent
// revenue in US dollars of at least US$5 billion or, when Wikidata has no
// US-dollar revenue for it at all, by a most recent employee count of at
// least 20,000. Revenue-qualified companies come first by revenue, then
// employee-qualified ones by employees; the top 500 are kept, leaving out a
// subsidiary when its parent organization is also on the list. Each line
// holds the company's English label and its English aliases, minus aliases
// that would match unrelated employers (see keepAlias). The header written
// into the file states the rule too; keep the two in step.
//
// Run it from the repository root:
//
//	go run ./tools/bigcompanies
//
// It sends a handful of requests to the Wikidata Query Service and retries
// politely. It is a maintenance tool; the app never imports it.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/DingVersion3/zelverra/internal/rules"
)

const (
	endpoint  = "https://query.wikidata.org/sparql"
	userAgent = "ZelverraBigCompanyList/1.0 (https://github.com/DingVersion3/zelverra)"
	// listSize is how many companies the list holds.
	listSize = 500
	// minRevenue is the smallest most-recent revenue, in US dollars, that
	// qualifies a company. Wikidata has too few US companies with revenue
	// figures to fill listSize at the scale of the largest companies, so
	// this floor keeps the list to companies of that scale.
	minRevenue = 5e9
	// minEmployees is the smallest most-recent employee count that
	// qualifies a company with no US-dollar revenue in Wikidata at all.
	minEmployees = 20000
	// batchSize is how many companies one query about named items covers.
	batchSize = 300
	sep       = "\u001f" // separates values inside GROUP_CONCAT
)

// businessKinds are the classes whose instances (through subclasses) count
// as businesses: business and enterprise.
var businessKinds = []string{"Q4830453", "Q6881511"}

// excludedKinds are classes that are not businesses even when Wikidata also
// files them under one: government agencies, nonprofit organizations and
// educational institutions.
var excludedKinds = []string{"Q327333", "Q163740", "Q2385804"}

// extraAliases are other names Wikidata lacks as English aliases that are
// too well known to leave out. Keys are Wikidata item IDs. They are checked
// by hand, so keepAlias does not filter them. Keep this short.
var extraAliases = map[string][]string{
	"Q20800404": {"Google"},   // Alphabet Inc.
	"Q380":      {"Facebook"}, // Meta Platforms
	"Q624375":   {"CVS"},      // CVS Health
	"Q7301358": { // Anywhere Real Estate: its brands
		"Century 21", "Century 21 Real Estate", "Coldwell Banker",
		"Sotheby's International Realty", "Corcoran",
		"Better Homes and Gardens Real Estate",
	},
}

// sameCompany maps an item to the item it duplicates, where Wikidata
// records one company twice. Keep this short.
var sameCompany = map[string]string{
	"Q80978":   "Q21404084", // Hewlett-Packard, before its 2015 split, is HP Inc.
	"Q5376999": "Q5377000",  // Energy Transfer Equity took the name Energy Transfer in 2018
	// Not duplicates, but companies whose names belong on another's line:
	"Q1054480":   "Q7301358",   // Century 21 Real Estate is a brand of Anywhere Real Estate
	"Q107074885": "Q141613344", // Wikidata records Paramount Skydance replacing Warner Bros. Discovery
}

// exclude leaves items out whatever Wikidata says, because a figure that
// qualified them is clearly wrong. A wrong "big" label hides a small
// company's postings, so this matters more than a missing company. Keep
// this short, with a reason for each.
var exclude = map[string]string{
	"Q1759032":  "R. J. Reynolds Tobacco: 400,000 employees, undated",
	"Q1066777":  "Charleys Cheesesteaks: 213,000 employees, undated and unsourced; about 700 shops can't employ that many",
	"Q56324202": "Hemisphere Media Group: 208,064 employees, undated",
	"Q67684488": "Kabad: 58,400 employees, undated",
}

// add puts companies on the list by hand: large US employers Wikidata
// misses because it has no revenue or employee figure for them, or files
// them as nonprofits. They skip the revenue and employee bar and the
// business-kind and nonprofit test, but their names still come from
// Wikidata, and a dissolved one is still refused. They go after the
// ranked companies. Keep this short, with a reason for each.
var add = map[string]string{
	"Q1721601":   "a nonprofit, but one of the largest US employers",                         // Kaiser Permanente
	"Q2304693":   "Wikidata has no revenue or employee figure for it",                        // Southern Company
	"Q1815011":   "Wikidata has no recent revenue or employee figure",                        // PG&E
	"Q6896175":   "Wikidata has no revenue or employee figure for it",                        // Molina Healthcare
	"Q2059537":   "Wikidata has no revenue or employee figure for it",                        // Arrow Electronics
	"Q2171646":   "Wikidata has no revenue or employee figure for it",                        // Jabil
	"Q109539474": "Wikidata has no revenue or employee figure for it",                        // TD Synnex
	"Q1668265":   "Wikidata has no revenue or employee figure for it",                        // US Foods
	"Q2070689":   "Wikidata has no revenue or employee figure for it",                        // Performance Food Group
	"Q742196":    "Wikidata has no revenue or employee figure for it",                        // Darden Restaurants
	"Q118957699": "Wikidata has no revenue or employee figure for it",                        // GE Vernova
	"Q141613344": "owner of Warner Bros. Discovery; no figures in Wikidata",                  // Paramount Skydance
	"Q7301358":   "parent of Century 21 and Coldwell Banker; Wikidata has no revenue for it", // Anywhere Real Estate
}

// include counts items as US companies when isUS drops them for a second
// headquarters abroad. Every other rule, including the revenue or
// employee floor, still applies. Keep this short, with a reason for each.
var include = map[string]string{
	"Q1023876": "CME Group: based in Chicago; Wikidata adds a London headquarters",
}

// knownShort are short all-capital names that are how people name the
// company, not just stock tickers. Any other alias of five capital letters
// or fewer is treated as a ticker and dropped.
var knownShort = map[string]bool{}

func init() {
	for _, s := range strings.Fields(`ABB ADM ADP AECOM AEP AIG AMD AT&T AWS
		BD BMS BNSF BNY CBRE CDW CSX CVS EMCOR FIS GE GM HCA HCSC HPE IBM IQVIA
		ITW J&J JLL KBR KFC MSD P&G PG&E PNC PPG PSEG RTX SAIC SLB UNFI UPS USAA
		WM XPO`) {
		knownShort[s] = true
	}
}

// commonWords are English words that are not, on their own, a name that
// picks out one company. A single-word alias that normalizes to one of them
// is dropped; a company's main label is kept even so ("Target").
var commonWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`
		access active advance advanced alliance allied american americas apex
		apple applied arrow atlas bank best blue bridge capital cardinal care
		central century champion charter choice citizens city classic coast
		commerce community connect consolidated constellation continental core
		corporate
		dollar dominion eagle eastern edge element emerson energy enterprise
		equity essential evergreen express federal fidelity financial first
		focus food foods freedom frontier fusion general global gold golden
		great group guardian harbor health heritage holding home horizon
		ideal imperial independent industries insurance integrity international
		keystone kingston liberty life lincoln magnolia main market mcdonald
		media meridian metro
		midwest mobile mutual national nationwide network new north northern
		northwest oak ocean omni pacific parker partners peak penn pinnacle pioneer
		power premier prime principal progressive prospect providence prudential
		public quest regal regency rejoice reliance republic resources royal
		security select service services shell sierra signature sirius socal
		solutions southern southwest sovereign spectrum standard star state
		sterling suffolk summit sun superior supply systems target
		technologies technology travelers trust union united unity universal
		valley vanguard vertex victory vision warner western williams world`) {
		commonWords[w] = true
	}
}

// badAliases are normalized aliases Wikidata gives that are everyday
// phrases, or the name of a different company. Keep this short.
var badAliases = map[string]bool{
	"big red":            true, // Caterpillar
	"first service":      true, // Fiserv
	"keep looking ahead": true, // KLA
	"nineteen hundred":   true, // Whirlpool
	"palo alto software": true, // a different company from Palo Alto Networks
	"sound of music":     true, // Best Buy's first name
}

var (
	tickerLike = regexp.MustCompile(`^[A-Z]{1,5}$`)
	webAddress = regexp.MustCompile(`^[a-z0-9.-]+\.[a-z]{2,}$`)
)

func main() {
	out := flag.String("o", "internal/rules/bigcompanies.txt", "file to write")
	flag.Parse()
	log.SetFlags(0)
	if err := run(*out); err != nil {
		log.Fatal(err)
	}
}

// figure is the most recent value of one quantity, such as revenue.
type figure struct {
	ok     bool    // Wikidata states the quantity at all
	amount float64 // the most recent value
	year   string  // its year, or ""
}

func (f figure) when() string {
	if f.year == "" {
		return ""
	}
	return " (" + f.year + ")"
}

// company is one candidate and what Wikidata says about it.
type company struct {
	id        string
	revenue   figure // most recent US-dollar revenue
	employees figure // most recent number of employees
	label     string
	aliases   []string
	business  bool
	excluded  bool // also a government agency, nonprofit or school
	us        bool // a US company, by isUS
	dissolved bool
	parents   []string
	added     string // why it was added by hand, if it was
}

func run(outPath string) error {
	cands, err := fetchCandidates()
	if err != nil {
		return err
	}
	// Hand-added companies, and companies whose names fold into another's,
	// may not be candidates; fetch them too.
	for _, table := range []map[string]string{add, sameCompany} {
		for id := range table {
			if cands[id] == nil {
				cands[id] = &company{id: id}
			}
		}
	}
	ids := make([]string, 0, len(cands))
	for id := range cands {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for i := 0; i < len(ids); i += batchSize {
		batch := ids[i:min(i+batchSize, len(ids))]
		if err := fetchFigures(batch, cands); err != nil {
			return err
		}
		if err := fetchDetails(batch, cands); err != nil {
			return err
		}
	}

	var eligible, added []*company
	var left []string
	for _, c := range cands {
		why := ""
		switch {
		case c.revenue.ok && c.revenue.amount < minRevenue:
			why = fmt.Sprintf("latest revenue US$%.1f billion%s", c.revenue.amount/1e9, c.revenue.when())
		case !c.revenue.ok && c.employees.amount < minEmployees:
			why = fmt.Sprintf("no US-dollar revenue; %s employees%s", thousands(c.employees.amount), c.employees.when())
		case exclude[c.id] != "":
			why = "excluded by hand: " + exclude[c.id]
		case !c.us && include[c.id] == "":
			why = "not a US company"
		case !c.business:
			why = "not a business"
		case c.excluded:
			why = "government agency, nonprofit or school"
		case c.dissolved:
			why = "dissolved"
		case c.label == "":
			why = "no English label"
		default:
			eligible = append(eligible, c)
			continue
		}
		if add[c.id] != "" {
			// A hand-added company still has to be a live, named US one.
			if exclude[c.id] != "" || c.dissolved || c.label == "" || (!c.us && include[c.id] == "") {
				return fmt.Errorf("hand-added %s (%s) refused: %s", c.label, c.id, why)
			}
			c.added = add[c.id]
			added = append(added, c)
			continue
		}
		left = append(left, fmt.Sprintf("left out %s (%s): %s", c.label, c.id, why))
	}
	sort.Slice(added, func(i, j int) bool { return added[i].label < added[j].label })
	sort.Strings(left)
	for _, l := range left {
		log.Print(l)
	}
	// Revenue-qualified companies first, by revenue; then the rest, by
	// employees.
	sort.Slice(eligible, func(i, j int) bool {
		a, b := eligible[i], eligible[j]
		if a.revenue.ok != b.revenue.ok {
			return a.revenue.ok
		}
		if a.revenue.amount != b.revenue.amount {
			return a.revenue.amount > b.revenue.amount
		}
		if a.employees.amount != b.employees.amount {
			return a.employees.amount > b.employees.amount
		}
		return a.id < b.id
	})

	eligible, added = mergeDuplicates(eligible, added, cands)
	selected, subsidiaries := selectTop(eligible)
	for _, s := range subsidiaries {
		log.Printf("left out %s (%s): subsidiary of a listed company", s.label, s.id)
	}

	byRevenue := 0
	for _, c := range selected {
		if c.revenue.ok {
			byRevenue++
		}
	}
	log.Printf("%d companies by revenue, %d by employees, %d added by hand", byRevenue, len(selected)-byRevenue, len(added))
	lines := buildLines(append(selected, added...))
	text := header(len(lines)) + strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(outPath, []byte(text), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", outPath, err)
	}
	log.Printf("wrote %d companies to %s", len(lines), outPath)
	return nil
}

// mergeDuplicates folds each company listed in sameCompany into the one it
// names, when that one is on the list: the first's names become the
// second's aliases, and the first leaves the list if it was on it.
func mergeDuplicates(eligible, added []*company, cands map[string]*company) ([]*company, []*company) {
	listed := map[string]*company{}
	for _, c := range eligible {
		listed[c.id] = c
	}
	for _, c := range added {
		listed[c.id] = c
	}
	from := make([]string, 0, len(sameCompany))
	for id := range sameCompany {
		from = append(from, id)
	}
	sort.Strings(from)
	folded := map[string]bool{}
	for _, id := range from {
		c, into := cands[id], listed[sameCompany[id]]
		if c == nil || into == nil || c.label == "" {
			continue
		}
		log.Printf("merged %s (%s) into %s (%s)", c.label, c.id, into.label, into.id)
		into.aliases = append(append(into.aliases, c.label), c.aliases...)
		folded[id] = true
	}
	drop := func(list []*company) []*company {
		out := list[:0]
		for _, c := range list {
			if !folded[c.id] {
				out = append(out, c)
			}
		}
		return out
	}
	return drop(eligible), drop(added)
}

// selectTop takes the first listSize companies, leaving out any whose parent
// organization is also selected, and fills the gaps from further down. It
// returns the selection and the subsidiaries it left out.
func selectTop(eligible []*company) (selected, left []*company) {
	excluded := map[string]bool{}
	for {
		selected = selected[:0]
		in := map[string]bool{}
		for _, c := range eligible {
			if len(selected) == listSize {
				break
			}
			if !excluded[c.id] {
				selected = append(selected, c)
				in[c.id] = true
			}
		}
		changed := false
		for _, c := range selected { // biggest first
			for _, p := range c.parents {
				if p != c.id && in[p] && !excluded[p] {
					excluded[c.id] = true
					changed = true
					break
				}
			}
		}
		if !changed {
			break
		}
	}
	for _, c := range eligible {
		if excluded[c.id] {
			left = append(left, c)
		}
	}
	return selected, left
}

// buildLines turns the selection into list lines, biggest first. Labels are
// reserved before any alias, so an alias never takes another company's name.
func buildLines(selected []*company) []string {
	used := map[string]string{} // normalized name -> label of its line
	var keep []*company
	for _, c := range selected {
		n := rules.NormalizeCompany(c.label)
		if n == "" {
			log.Printf("dropped %s (%s): label normalizes to nothing", c.label, c.id)
			continue
		}
		if prev, dup := used[n]; dup {
			log.Printf("dropped %s (%s): same name as %s", c.label, c.id, prev)
			continue
		}
		used[n] = c.label
		keep = append(keep, c)
	}
	lines := make([]string, 0, len(keep))
	for _, c := range keep {
		names := []string{c.label}
		labelHasDigit := strings.ContainsAny(c.label, "0123456789")
		labelASCII := isASCII(c.label)
		extra := len(c.aliases) // aliases from here on are hand-checked
		for i, a := range append(c.aliases, extraAliases[c.id]...) {
			n := rules.NormalizeCompany(a)
			if _, dup := used[n]; dup || n == "" || (i < extra && !keepAlias(a, n, labelHasDigit, labelASCII)) {
				continue
			}
			used[n] = c.label
			names = append(names, a)
		}
		line := strings.Join(names, " | ")
		comment := fmt.Sprintf("  # %s, US$%.1f billion%s", c.id, c.revenue.amount/1e9, c.revenue.when())
		switch {
		case c.added != "":
			comment = fmt.Sprintf("  # %s, added by hand: %s", c.id, c.added)
		case !c.revenue.ok:
			comment = fmt.Sprintf("  # %s, %s employees%s", c.id, thousands(c.employees.amount), c.employees.when())
		}
		lines = append(lines, line+comment)
	}
	return lines
}

// keepAlias reports whether an alias, normalized as n, is specific enough
// to match on: not too short, not a description, not a code or a bare
// ticker, not a common word.
func keepAlias(alias, n string, labelHasDigit, labelASCII bool) bool {
	if len([]rune(n)) < 3 {
		return false
	}
	// "(Atlanta, GA)" or "(United States)" describes, it does not name.
	if strings.ContainsAny(alias, "()") {
		return false
	}
	// "microsoft.com" is a web address; "Amazon.com" is a name.
	if webAddress.MatchString(alias) {
		return false
	}
	// The label's language is English; an alias in another script or with
	// accents the label lacks is a name in another language.
	if labelASCII && !isASCII(alias) {
		return false
	}
	// digits in an alias of a name without any are codes, not names.
	if !labelHasDigit && strings.ContainsAny(alias, "0123456789") {
		return false
	}
	if knownShort[alias] {
		return true
	}
	if tickerLike.MatchString(strings.NewReplacer(".", "", "&", "").Replace(alias)) {
		return false
	}
	return !commonWords[n] && !badAliases[n]
}

// thousands formats a count with commas: 61000 is "61,000".
func thousands(n float64) string {
	s := strconv.FormatFloat(n, 'f', 0, 64)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// clean makes a name safe for the list format, where "|" separates names
// and "#" starts a comment.
func clean(s string) string {
	s = strings.NewReplacer("|", " ", "#", " ", "\n", " ", "\r", " ", "\t", " ").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

func header(n int) string {
	return fmt.Sprintf(`# Zelverra big-company list
#
# The largest businesses in the United States: %d companies, built from
# Wikidata (data from Wikidata, CC0). It is not taken from any published
# ranking.
#
# Selection rule: Wikidata items headquartered in the United States (by
# country when no headquarters are given) and nowhere else, or else also
# founded there; that are an instance of a kind of business or enterprise,
# and not of a government agency, nonprofit organization or educational
# institution; and that have no dissolution date. A company qualifies if
# its most recent revenue stated in US dollars is at least US$%.0f billion.
# A company with no US-dollar revenue in Wikidata at all qualifies instead
# if its most recent number of employees is at least %s. Companies that
# qualify by revenue come first, largest revenue first, then those that
# qualify by employees, most employees first; the top %d are kept. A
# subsidiary is left out when a company above it in its chain of parent
# organizations is also on the list. Wikidata's coverage is uneven: a large
# company with neither figure there is missing. A short table in the
# script overrides a few items by hand: it drops companies whose Wikidata
# figures are clearly wrong and keeps US companies the headquarters test
# misses. Another adds, at the end, large US employers that Wikidata has no
# revenue or employee figure for, or files as nonprofits; their names
# still come from Wikidata.
#
# Queried from the Wikidata Query Service on %s.
# Refresh from the repository root with: go run ./tools/bigcompanies
# Do not edit by hand; change tools/bigcompanies/main.go and rerun it.
#
# Format: one company per line, biggest first. Other names for the same
# company go on the same line, separated by " | "; the comment after a line
# gives its Wikidata item and the figure that qualified it. Names are
# compared after NormalizeCompany, so "Walmart Inc." and "WALMART" both
# match "Walmart". Matching is exact, never by substring. Aliases that are
# tickers, codes, web addresses, descriptions, names in another language,
# shorter than three characters, or common words or phrases are left out.

`, n, minRevenue/1e9, thousands(minEmployees), listSize, time.Now().UTC().Format("2006-01-02"))
}

// usFilter matches items in the United States, by country or by the
// country of their headquarters, to find candidates. isUS then decides.
const usFilter = `{ ?c wdt:P17 wd:Q30 } UNION { ?c wdt:P159/wdt:P17 wd:Q30 }`

// fetchCandidates returns every US item that could qualify: those with a
// US-dollar revenue statement of at least minRevenue, and those with an
// employee count of at least minEmployees. Any company whose latest figure
// reaches a floor is among them; fetchFigures then decides.
func fetchCandidates() (map[string]*company, error) {
	byRevenue := `SELECT DISTINCT ?c WHERE {
  ` + usFilter + `
  ?c p:P2139/psv:P2139 [ wikibase:quantityAmount ?a ; wikibase:quantityUnit wd:Q4917 ] .
  FILTER(?a >= ` + strconv.FormatFloat(minRevenue, 'f', 0, 64) + `)
}`
	byEmployees := `SELECT DISTINCT ?c WHERE {
  ?c p:P1128/ps:P1128 ?e .
  FILTER(?e >= ` + strconv.Itoa(minEmployees) + `)
  ` + usFilter + `
}`
	out := map[string]*company{}
	for _, q := range []struct{ name, query string }{
		{"by revenue", byRevenue}, {"by employees", byEmployees},
	} {
		rows, err := query(q.query)
		if err != nil {
			return nil, fmt.Errorf("candidates %s: %w", q.name, err)
		}
		log.Printf("%d US candidates %s", len(rows), q.name)
		for _, r := range rows {
			id := entityID(r["c"])
			out[id] = &company{id: id}
		}
	}
	return out, nil
}

// fetchFigures sets each company in a batch to its most recent US-dollar
// revenue and employee count. The latest point in time wins, so an old,
// larger figure never stands in for a newer one.
func fetchFigures(ids []string, cands map[string]*company) error {
	q := `SELECT ?c ?prop ?amt ?unit ?time ?rank WHERE {
  VALUES ?c { ` + values(ids) + ` }
  {
    ?c p:P2139 ?st .
    ?st wikibase:rank ?rank ; psv:P2139 [ wikibase:quantityAmount ?amt ; wikibase:quantityUnit ?unit ] .
    OPTIONAL { ?st pq:P585 ?time }
    BIND("revenue" AS ?prop)
  } UNION {
    ?c p:P1128 ?st .
    ?st wikibase:rank ?rank ; psv:P1128 [ wikibase:quantityAmount ?amt ; wikibase:quantityUnit ?unit ] .
    OPTIONAL { ?st pq:P585 ?time }
    BIND("employees" AS ?prop)
  }
}`
	rows, err := query(q)
	if err != nil {
		return fmt.Errorf("figures: %w", err)
	}
	type best struct {
		time      string
		preferred bool
		amt       float64
	}
	bests := map[[2]string]best{}
	for _, r := range rows {
		if strings.HasSuffix(r["rank"], "DeprecatedRank") {
			continue
		}
		if r["prop"] == "revenue" && entityID(r["unit"]) != "Q4917" {
			continue // not in US dollars
		}
		id := entityID(r["c"])
		amt, err := strconv.ParseFloat(r["amt"], 64)
		if err != nil {
			return fmt.Errorf("%s of %s: %w", r["prop"], id, err)
		}
		k := [2]string{id, r["prop"]}
		b := best{time: r["time"], preferred: strings.HasSuffix(r["rank"], "PreferredRank"), amt: amt}
		cur, ok := bests[k]
		if !ok || later(b.time, b.preferred, b.amt, cur.time, cur.preferred, cur.amt) {
			bests[k] = b
		}
	}
	for k, b := range bests {
		c := cands[k[0]]
		if c == nil {
			continue
		}
		f := figure{ok: true, amount: b.amt}
		if t := strings.TrimPrefix(b.time, "+"); len(t) >= 4 {
			f.year = t[:4]
		}
		if k[1] == "revenue" {
			c.revenue = f
		} else {
			c.employees = f
		}
	}
	return nil
}

func values(ids []string) string { return "wd:" + strings.Join(ids, " wd:") }

// later reports whether statement a should win over b: the more
// recent point in time first (a statement with none is the oldest), then
// preferred rank, then the larger amount.
func later(at string, ap bool, aa float64, bt string, bp bool, ba float64) bool {
	if at != bt {
		return at > bt // ISO 8601 times compare as strings; "" sorts first
	}
	if ap != bp {
		return ap
	}
	return aa > ba
}

// fetchDetails fills in labels, aliases, kind, dissolution and parents
// for a batch of items. Names come in English, or failing that in "mul",
// the label Wikidata uses for a name that is the same in every language.
func fetchDetails(ids []string, cands map[string]*company) error {
	q := `SELECT ?c (SAMPLE(?en) AS ?enLabel) (SAMPLE(?mul) AS ?mulLabel)
  (GROUP_CONCAT(DISTINCT ?a; separator="\u001F") AS ?aliases)
  (GROUP_CONCAT(DISTINCT STR(?p); separator=" ") AS ?parents)
  (GROUP_CONCAT(DISTINCT STR(?hq); separator=" ") AS ?hqCountries)
  (GROUP_CONCAT(DISTINCT STR(?cc); separator=" ") AS ?countries)
  (GROUP_CONCAT(DISTINCT STR(?fc); separator=" ") AS ?foundedIn)
  (SAMPLE(?d) AS ?dissolved) (SAMPLE(?b) AS ?business) (SAMPLE(?x) AS ?excluded) WHERE {
  VALUES ?c { ` + values(ids) + ` }
  OPTIONAL { ?c rdfs:label ?en FILTER(LANG(?en) = "en") }
  OPTIONAL { ?c rdfs:label ?mul FILTER(LANG(?mul) = "mul") }
  OPTIONAL {
    { ?c skos:altLabel ?a } UNION { ?c wdt:P1813 ?a }
    FILTER(LANG(?a) = "en" || LANG(?a) = "mul")
  }
  OPTIONAL {
    ?c p:P749 ?ps . ?ps ps:P749 ?p0 ; wikibase:rank ?pr .
    FILTER(?pr != wikibase:DeprecatedRank)
    FILTER NOT EXISTS { ?ps pq:P582 [] } # a past parent has an end time
    ?p0 wdt:P749* ?p # the parent's own parents count too
  }
  OPTIONAL { ?c wdt:P159/wdt:P17 ?hq }
  OPTIONAL { ?c wdt:P17 ?cc }
  OPTIONAL { ?c wdt:P740/wdt:P17 ?fc }
  OPTIONAL { ?c wdt:P576 ?d }
  BIND(EXISTS { VALUES ?kind { ` + values(businessKinds) + ` } ?c wdt:P31/wdt:P279* ?kind } AS ?b)
  BIND(EXISTS { VALUES ?kind { ` + values(excludedKinds) + ` } ?c wdt:P31/wdt:P279* ?kind } AS ?x)
} GROUP BY ?c`
	rows, err := query(q)
	if err != nil {
		return fmt.Errorf("details: %w", err)
	}
	for _, r := range rows {
		c := cands[entityID(r["c"])]
		if c == nil {
			continue
		}
		c.label = clean(r["enLabel"])
		if c.label == "" {
			c.label = clean(r["mulLabel"])
		}
		for _, a := range strings.Split(r["aliases"], sep) {
			if a = clean(a); a != "" {
				c.aliases = append(c.aliases, a)
			}
		}
		sort.Strings(c.aliases) // GROUP_CONCAT order is not stable
		for _, p := range strings.Fields(r["parents"]) {
			c.parents = append(c.parents, entityID(p))
		}
		c.us = isUS(r["countries"], r["hqCountries"], r["foundedIn"])
		c.dissolved = r["dissolved"] != ""
		c.business = r["business"] == "true"
		c.excluded = r["excluded"] == "true"
	}
	return nil
}

// isUS decides from lists of country URIs whether a company is a US one.
// Headquarters decide, or the company's country when no headquarters are
// given (Wikidata often lists every country a company works in as its
// country). They must include the US, and either be the US alone or the
// company was founded in the US: a foreign firm with a US head office as
// well was founded elsewhere.
func isUS(countries, hq, founded string) bool {
	where := hq
	if strings.TrimSpace(where) == "" {
		where = countries
	}
	if !hasUS(where) {
		return false
	}
	for _, c := range strings.Fields(where) {
		if entityID(c) != "Q30" {
			return hasUS(founded)
		}
	}
	return true
}

func hasUS(countries string) bool {
	for _, c := range strings.Fields(countries) {
		if entityID(c) == "Q30" {
			return true
		}
	}
	return false
}

func entityID(uri string) string { return uri[strings.LastIndexByte(uri, '/')+1:] }

// query runs a SPARQL query and returns each result row as variable ->
// value. It tries up to three times, backing off between tries.
func query(q string) ([]map[string]string, error) {
	var lastErr error
	for try := 0; try < 3; try++ {
		if try > 0 {
			wait := time.Duration(10*try*try) * time.Second
			if re, ok := lastErr.(retryAfter); ok && re.wait > wait {
				wait = re.wait
			}
			log.Printf("retrying in %s after: %v", wait, lastErr)
			time.Sleep(wait)
		}
		rows, err := queryOnce(q)
		if err == nil {
			return rows, nil
		}
		lastErr = err
		var perm permanent
		if errors.As(err, &perm) {
			break
		}
	}
	return nil, lastErr
}

type permanent struct{ error }

type retryAfter struct {
	error
	wait time.Duration
}

var client = &http.Client{Timeout: 90 * time.Second}

func queryOnce(q string) ([]map[string]string, error) {
	form := url.Values{"query": {q}, "format": {"json"}}
	req, err := http.NewRequest(http.MethodGet, endpoint+"?"+form.Encode(), nil)
	if err != nil {
		return nil, permanent{fmt.Errorf("build request: %w", err)}
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/sparql-results+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		msg := strings.Join(strings.Fields(string(body)), " ")
		if i := strings.Index(msg, "Exception"); i >= 0 {
			msg = msg[max(0, i-60):] // the service echoes the query first
		}
		if len(msg) > 200 {
			msg = msg[:200]
		}
		err := fmt.Errorf("query: HTTP %d: %s", resp.StatusCode, msg)
		switch {
		case resp.StatusCode == http.StatusTooManyRequests:
			secs, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
			secs = min(max(secs, 0), 300) // never wait on the server's word for long
			return nil, retryAfter{err, time.Duration(secs) * time.Second}
		case resp.StatusCode >= 500:
			return nil, err
		default:
			return nil, permanent{err}
		}
	}
	var res struct {
		Results struct {
			Bindings []map[string]struct {
				Value string `json:"value"`
			} `json:"bindings"`
		} `json:"results"`
	}
	// A full answer is a few megabytes; refuse anything far bigger.
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<20)).Decode(&res); err != nil {
		return nil, fmt.Errorf("decode results: %w", err)
	}
	rows := make([]map[string]string, len(res.Results.Bindings))
	for i, b := range res.Results.Bindings {
		rows[i] = make(map[string]string, len(b))
		for k, v := range b {
			rows[i][k] = v.Value
		}
	}
	return rows, nil
}
