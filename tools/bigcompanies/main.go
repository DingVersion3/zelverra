// Command bigcompanies rebuilds the two employer lists that ship with
// Zelverra, from Wikidata (CC0): internal/rules/bigcompanies.txt, the
// big-company list, and internal/rules/nonprofits.txt, the large-nonprofit
// list. One run writes both, so no name lands on both lists.
//
// The big-company rule: US businesses (see isUS) that are not also a
// government agency, nonprofit or school, and not dissolved. One qualifies by
// a most recent revenue in US dollars of at least US$5 billion or, when
// Wikidata has no US-dollar revenue for it at all, by a most recent employee
// count of at least 20,000. Revenue-qualified companies come first by
// revenue, then employee-qualified ones by employees; the top 500 are kept.
//
// The nonprofit rule: US nonprofit organizations (and hospital networks or
// health systems that are not businesses) that are not also a government
// agency or school, and not dissolved. One qualifies by a most recent
// US-dollar revenue of at least US$5 billion or a most recent employee count
// of at least 20,000, ranked the same way; the top 300 are kept. An item
// that is both a business and a nonprofit is a nonprofit.
//
// On both lists a subsidiary is left out when its parent organization is on
// either list. Each line holds the employer's English label and its English
// aliases, minus aliases that would match unrelated employers (see
// keepAlias). The headers written into the files state the rules too; keep
// them in step.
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
	// listSize is how many companies the big-company list holds.
	listSize = 500
	// nonprofitListSize is how many employers the nonprofit list holds.
	nonprofitListSize = 300
	// minRevenue is the smallest most-recent revenue, in US dollars, that
	// qualifies a company. Wikidata has too few US companies with revenue
	// figures to fill listSize at the scale of the largest companies, so
	// this floor keeps the list to companies of that scale.
	minRevenue = 5e9
	// minEmployees is the smallest most-recent employee count that
	// qualifies a company with no US-dollar revenue in Wikidata at all, or
	// any nonprofit.
	minEmployees = 20000
	// batchSize is how many companies one query about named items covers.
	batchSize = 300
	sep       = "\u001f" // separates values inside GROUP_CONCAT
)

// businessKinds are the classes whose instances (through subclasses) count
// as businesses: business and enterprise.
var businessKinds = []string{"Q4830453", "Q6881511"}

// govKinds and schoolKinds are classes that are neither businesses nor
// nonprofit employers for these lists, even when Wikidata also files them
// under one: government agencies and educational institutions.
var (
	govKinds    = []string{"Q327333"}
	schoolKinds = []string{"Q2385804"}
)

// medicalKinds are hospital, clinic, hospital network and health system. A
// nonprofit of one of these kinds is not left out as a school when
// Wikidata also files it as one, as it does teaching hospitals.
var medicalKinds = []string{"Q16917", "Q1774898", "Q1774587", "Q11000047"}

// nonprofitKinds are the classes whose instances are nonprofits: nonprofit
// organization, which takes in charitable organizations, foundations and
// non-governmental organizations.
var nonprofitKinds = []string{"Q163740"}

// careKinds are hospital network and health system. Their instances count
// as nonprofits unless Wikidata also files them as businesses, so for-profit
// hospital chains stay on the big-company list.
var careKinds = []string{"Q1774587", "Q11000047"}

// extraAliases are other names Wikidata lacks as English aliases that are
// too well known to leave out. Keys are Wikidata item IDs. They are checked
// by hand, so keepAlias does not filter them. Keep this short.
var extraAliases = map[string][]string{
	"Q20800404": {"Google"},            // Alphabet Inc.
	"Q380":      {"Facebook"},          // Meta Platforms
	"Q624375":   {"CVS"},               // CVS Health
	"Q7252430":  {"Providence"},        // Providence Health & Services, now named Providence
	"Q7393031":  {"SSM Health"},        // SSM Health Care, now named SSM Health
	"Q30287856": {"UCHealth"},          // University of Colorado Health
	"Q7751188":  {"Houston Methodist"}, // Houston Methodist Hospital stands for the system
	"Q7896131":  {"UPMC"},              // University of Pittsburgh Medical Center goes by UPMC
	"Q7301358": { // Anywhere Real Estate: its brands
		"Century 21", "Century 21 Real Estate", "Coldwell Banker",
		"Sotheby's International Realty", "Corcoran",
		"Better Homes and Gardens Real Estate",
	},
}

// sameCompany maps an item to the item it duplicates, where Wikidata
// records one employer more than once. Its names go on the other's line.
var sameCompany = map[string]string{
	"Q80978":   "Q21404084", // Hewlett-Packard, before its 2015 split, is HP Inc.
	"Q5376999": "Q5377000",  // Energy Transfer Equity took the name Energy Transfer in 2018
	// Not duplicates, but companies whose names belong on another's line:
	"Q1054480":   "Q7301358",   // Century 21 Real Estate is a brand of Anywhere Real Estate
	"Q107074885": "Q141613344", // Wikidata records Paramount Skydance replacing Warner Bros. Discovery
	// Nonprofits Wikidata records more than once: a health system and the
	// items for its tax filers, or a system and the one it merged into.
	"Q130894920": "Q1721601",  // Kaiser Foundation Health Plan is Kaiser Permanente
	"Q130894821": "Q1721601",  // Kaiser Foundation Hospitals is Kaiser Permanente
	"Q130894899": "Q1721601",  // Kaiser Foundation Health Plan of the Mid-Atlantic States
	"Q131346206": "Q1721601",  // Kaiser Foundation Health Plan of the Northwest
	"Q5276334":   "Q85753582", // Dignity Health has been part of CommonSpirit Health since 2019
	"Q85794811":  "Q7252430",  // Providence St. Joseph Health is Providence's former name
	"Q131345514": "Q7252430",  // Providence Health & Services Oregon is part of Providence
	"Q120908545": "Q4117596",  // Cleveland Clinic Foundation is Cleveland Clinic
	"Q141192642": "Q4117596",  // The Cleveland Clinic Foundation is Cleveland Clinic
	// Health systems whose own item has no qualifying figure, folded onto the
	// item for their tax filing, so their usual name is on the list.
	"Q7140719":   "Q130896297", // Mass General Brigham
	"Q130530819": "Q130894811", // Stanford Health Care
	"Q7080724":   "Q131345911", // OhioHealth
	"Q6047563":   "Q130894838", // Intermountain Health files as IHC Health Services
	"Q4835761":   "Q130894873", // BJC HealthCare
	"Q4732681":   "Q131345653", // Allina Health
	"Q5038835":   "Q130894911", // CareSource
	// Systems made of several filers or merged systems, folded onto the
	// system's own item.
	"Q130894875": "Q97292145", // Advocate Health And Hospitals Corporation is Advocate Health
	"Q130894890": "Q97292145", // Aurora Health Care is part of Advocate Health
	"Q5044932":   "Q97292145", // Atrium Health is part of Advocate Health
	"Q131345493": "Q7650154",  // Sutter Bay Hospitals is part of Sutter Health
	"Q131345731": "Q7650154",  // Sutter Valley Hospitals is part of Sutter Health
	"Q131346494": "Q20011297", // Yale New Haven Health Services Corporation is Yale New Haven Health
	"Q140420653": "Q7751188",  // Houston Methodist, the system, has no country in Wikidata
}

// exclude leaves items out whatever Wikidata says, because a figure that
// qualified them is clearly wrong or they are not the kind of employer the
// list is for. A wrong "big" label hides a small company's postings, so
// this matters more than a missing company. Keep this short, with a reason
// for each.
var exclude = map[string]string{
	"Q1759032":  "R. J. Reynolds Tobacco: 400,000 employees, undated",
	"Q1066777":  "Charleys Cheesesteaks: 213,000 employees, undated and unsourced; about 700 shops can't employ that many",
	"Q56324202": "Hemisphere Media Group: 208,064 employees, undated",
	"Q67684488": "Kabad: 58,400 employees, undated",
	// Nonprofits that are not large US nonprofit employers.
	"Q2594001":   "World Vision International: an international body; its US member, World Vision United States, is listed",
	"Q112861606": "Steel Manufacturers Association: a trade association; 40,000 is its members' workforce",
	"Q6974898":   "National Philanthropic Trust: a donor-advised fund; its revenue is gifts passed on, not a large staff",
	"Q130894747": "Donor Advised Charitable Giving: a donor-advised fund",
	"Q130482773": "Vanguard Charitable: a donor-advised fund",
	"Q130894751": "Goldman Sachs Philanthropy Fund: a donor-advised fund",
	"Q98542283":  "Gates Foundation Trust: the Gates Foundation's endowment, with no staff of its own",
	"Q6548359":   "Lilly Endowment: a private foundation with a small staff",
	"Q131346269": "Central States Southeast & Southwest Areas Health & Welfare Fund: a union benefit fund; its revenue is contributions",
	"Q774437":    "Abdul Latif Jameel Poverty Action Lab: a research center at MIT; US$6.7 billion is not its revenue",
	"Q7241254":   "President and Fellows of Harvard College: the governing body of Harvard University, a university",
	"Q106696880": "Trustees of Columbia University: the governing body of Columbia University, a university",
	"Q117227244": "Board of Trustees of the Leland Stanford Junior University: the governing body of Stanford University, a university",
	"Q130894776": "Mayo Clinic Group Return: Mayo Clinic's tax filing; Mayo Clinic itself is listed",
}

// forProfit counts items as businesses, not nonprofits, when Wikidata files
// them as both but the employer is a business. Keep this short, with a
// reason for each.
var forProfit = map[string]string{
	"Q21708200": "OpenAI: a for-profit public benefit corporation since 2025, controlled by the nonprofit OpenAI Foundation",
}

// add puts companies on the big-company list by hand: large US employers
// Wikidata misses because it has no revenue or employee figure for them.
// They skip the revenue and employee bar and the business-kind test, but
// their names still come from Wikidata, and a dissolved or foreign one is
// still refused. They go after the ranked companies. Keep this short, with
// a reason for each.
var add = map[string]string{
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

// addNonprofit puts employers on the nonprofit list by hand, as add does
// for the big-company list: large US nonprofit employers the rule misses.
// Keep this short, with a reason for each.
var addNonprofit = map[string]string{
	"Q1721601":  "Wikidata has no figure for it, only for its member organizations, whose names are on this line", // Kaiser Permanente
	"Q96372437": "Wikidata has no revenue or employee figure for it",                                              // Ascension
	"Q85753582": "Wikidata's revenue for it is its parent's tax filing alone, under US$5 billion",                 // CommonSpirit Health
	"Q5053104":  "Wikidata files it only as an organization, not as a nonprofit",                                  // Catholic Charities USA
	"Q2593851":  "the US member of World Vision; Wikidata has revenue under US$5 billion and no employee figure",  // World Vision United States
	// Large health systems Wikidata has no qualifying figure for: none at
	// all, or only a parent company's tax filing under US$5 billion.
	"Q7842827":   "a health system of over 100,000 staff; Wikidata has no figure for it",                                              // Trinity Health
	"Q7056650":   "New York's largest private employer; Wikidata's revenue is one tax filing, under US$5 billion",                     // Northwell Health
	"Q3509447":   "a nonprofit health system Wikidata files only as a business, with no figure",                                       // AdventHealth
	"Q5165549":   "a hospital network of over 40,000 staff; Wikidata has no figure for it",                                            // Mount Sinai Health System
	"Q97292145":  "formed from Advocate Aurora Health and Atrium Health, whose names are on this line; Wikidata has no figure for it", // Advocate Health
	"Q7650154":   "its hospitals' tax filers are on this line; Wikidata has no figure for the system",                                 // Sutter Health
	"Q7393031":   "a health system of about 40,000 staff; Wikidata has no figure for it",                                              // SSM Health
	"Q5011309":   "a health system of about 45,000 staff; Wikidata has no figure for it",                                              // CHRISTUS Health
	"Q19896177":  "a health system of about 50,000 staff; Wikidata has no figure for it",                                              // Mercy
	"Q6804943":   "a health system of over 30,000 staff; Wikidata has no figure for it",                                               // MedStar Health
	"Q7707724":   "a health system of over 25,000 staff; Wikidata files it only as a business, with no figure",                        // Texas Health Resources
	"Q7751188":   "a health system of over 30,000 staff; Wikidata has no figure for it, and the system's own item no country",         // Houston Methodist Hospital
	"Q20011297":  "a health system of over 30,000 staff; Wikidata has no figure for it",                                               // Yale New Haven Health
	"Q30287856":  "a health system of over 30,000 staff; Wikidata has no figure for it",                                               // UCHealth
	"Q5530225":   "a health system of over 30,000 staff; Wikidata has no figure for it",                                               // Geisinger
	"Q7128363":   "a health system of over 30,000 staff; Wikidata has no figure for it",                                               // Prisma Health
	"Q50363516":  "a health system of over 40,000 staff; Wikidata has no figure for it",                                               // Johns Hopkins Medicine
	"Q110282557": "a health system of over 40,000 staff; Wikidata has no figure for it",                                               // Hartford HealthCare
	"Q17078774":  "a health system of about 30,000 staff; Wikidata has no figure for it",                                              // UnityPoint Health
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
	out := flag.String("o", "internal/rules/bigcompanies.txt", "big-company list to write")
	npOut := flag.String("nonprofits", "internal/rules/nonprofits.txt", "nonprofit list to write")
	flag.Parse()
	log.SetFlags(0)
	if err := run(*out, *npOut); err != nil {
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
	gov       bool // also a government agency
	govParent bool // has a government agency among its parent organizations
	school    bool // also an educational institution
	medical   bool // also a hospital, clinic or health system
	nonprofit bool // a nonprofit organization
	care      bool // a hospital network or health system
	us        bool // a US company, by isUS
	dissolved bool
	parents   []string
	byRevenue bool   // its revenue qualified it, not its employees
	added     string // why it was added by hand, if it was
}

// isNonprofit reports whether Wikidata files c as a nonprofit: a nonprofit
// organization, or a hospital network or health system that is not a
// business.
func (c *company) isNonprofit() bool {
	if forProfit[c.id] != "" {
		return false
	}
	return c.nonprofit || (c.care && !c.business)
}

// isPublic reports whether c is a government agency or school, which
// neither list holds. For the nonprofit list, np, a unit of a government
// agency counts too, and a hospital or health system Wikidata also files as
// a school does not.
func (c *company) isPublic(np bool) bool {
	if np {
		return c.gov || c.govParent || (c.school && !c.medical)
	}
	return c.gov || c.school
}

// list is one list's employers before selection: those the rule ranks and
// those added by hand.
type list struct {
	ranked, added []*company
}

func run(bigPath, npPath string) error {
	cands, err := fetchCandidates()
	if err != nil {
		return err
	}
	// Hand-added employers, and employers whose names fold into another's,
	// may not be candidates; fetch them too.
	for _, table := range []map[string]string{add, addNonprofit, sameCompany} {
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
	if err := markGovParents(cands); err != nil {
		return err
	}
	for id := range add {
		if addNonprofit[id] != "" {
			return fmt.Errorf("%s is hand-added to both lists", id)
		}
	}

	var big, nonprofits list
	var left []string
	for _, id := range ids {
		c := cands[id]
		// A nonprofit goes on the nonprofit list, never the big one, even
		// when Wikidata also files it as a business.
		np := addNonprofit[c.id] != "" || (add[c.id] == "" && c.isNonprofit() && !c.isPublic(true))
		l, hand := &big, add[c.id]
		if np {
			l, hand = &nonprofits, addNonprofit[c.id]
		}
		why := qualify(c, np)
		if why == "" {
			if hand != "" {
				log.Printf("note: hand-added %s (%s) qualifies by the rule; its table entry can go", c.label, c.id)
			}
			l.ranked = append(l.ranked, c)
			continue
		}
		if hand != "" {
			// A hand-added employer still has to be a live, named US one.
			if exclude[c.id] != "" || c.dissolved || c.label == "" || (!c.us && include[c.id] == "") {
				return fmt.Errorf("hand-added %s (%s) refused: %s", c.label, c.id, why)
			}
			c.added = hand
			l.added = append(l.added, c)
			continue
		}
		left = append(left, fmt.Sprintf("left out %s (%s): %s", c.label, c.id, why))
	}
	sort.Strings(left)
	for _, l := range left {
		log.Print(l)
	}
	for _, l := range []*list{&big, &nonprofits} {
		sort.Slice(l.added, func(i, j int) bool { return l.added[i].label < l.added[j].label })
		// Revenue-qualified employers first, by revenue; then the rest, by
		// employees.
		sort.Slice(l.ranked, func(i, j int) bool {
			a, b := l.ranked[i], l.ranked[j]
			if a.byRevenue != b.byRevenue {
				return a.byRevenue
			}
			if a.byRevenue && a.revenue.amount != b.revenue.amount {
				return a.revenue.amount > b.revenue.amount
			}
			if a.employees.amount != b.employees.amount {
				return a.employees.amount > b.employees.amount
			}
			return a.id < b.id
		})
	}

	mergeDuplicates(cands, &nonprofits, &big)
	bigSel, npSel, subsidiaries, err := selectBoth(big, nonprofits)
	if err != nil {
		return err
	}
	for _, s := range subsidiaries {
		log.Printf("left out %s (%s): subsidiary of a listed employer", s.label, s.id)
	}

	lines := buildLines(append(npSel, nonprofits.added...), append(bigSel, big.added...))
	for _, f := range []struct {
		path, what, head string
		sel              []*company
		added            int
		lines            []string
	}{
		{npPath, "nonprofits", nonprofitHeader(len(lines[0])), npSel, len(nonprofits.added), lines[0]},
		{bigPath, "companies", header(len(lines[1])), bigSel, len(big.added), lines[1]},
	} {
		byRevenue := 0
		for _, c := range f.sel {
			if c.byRevenue {
				byRevenue++
			}
		}
		log.Printf("%s: %d by revenue, %d by employees, %d added by hand", f.what, byRevenue, len(f.sel)-byRevenue, f.added)
		text := f.head + strings.Join(f.lines, "\n") + "\n"
		if err := os.WriteFile(f.path, []byte(text), 0o644); err != nil {
			return fmt.Errorf("write %s: %w", f.path, err)
		}
		log.Printf("wrote %d %s to %s", len(f.lines), f.what, f.path)
	}
	return nil
}

// qualify returns why c misses the big-company rule, or the nonprofit rule
// when np is set, or "" when it qualifies. It records whether revenue
// qualified it.
func qualify(c *company, np bool) string {
	c.byRevenue = c.revenue.ok && c.revenue.amount >= minRevenue
	switch {
	case np && !c.byRevenue && c.employees.amount < minEmployees:
		rev := "no US-dollar revenue"
		if c.revenue.ok {
			rev = fmt.Sprintf("latest revenue US$%.1f billion%s", c.revenue.amount/1e9, c.revenue.when())
		}
		return fmt.Sprintf("nonprofit with %s and %s employees%s", rev, thousands(c.employees.amount), c.employees.when())
	case !np && c.revenue.ok && !c.byRevenue:
		return fmt.Sprintf("latest revenue US$%.1f billion%s", c.revenue.amount/1e9, c.revenue.when())
	case !np && !c.revenue.ok && c.employees.amount < minEmployees:
		return fmt.Sprintf("no US-dollar revenue; %s employees%s", thousands(c.employees.amount), c.employees.when())
	case exclude[c.id] != "":
		return "excluded by hand: " + exclude[c.id]
	case !c.us && include[c.id] == "":
		return "not a US company"
	case c.isPublic(np) || c.isNonprofit() && c.isPublic(true):
		return "government agency or school"
	case np && !c.isNonprofit():
		return "not a nonprofit"
	case !np && c.isNonprofit():
		return "nonprofit"
	case !np && !c.business:
		return "not a business"
	case c.dissolved:
		return "dissolved"
	case c.label == "":
		return "no English label"
	}
	return ""
}

// mergeDuplicates folds each employer listed in sameCompany into the one it
// names, when that one is on a list: the first's names become the second's
// aliases, and the first leaves its list if it was on one.
func mergeDuplicates(cands map[string]*company, lists ...*list) {
	listed := map[string]*company{}
	for _, l := range lists {
		for _, c := range append(l.ranked, l.added...) {
			listed[c.id] = c
		}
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
	for _, l := range lists {
		l.ranked, l.added = drop(l.ranked), drop(l.added)
	}
}

// selectBoth picks each list's ranked employers with selectTop, leaving out
// a subsidiary whose parent is on either list. Each list's choice depends
// on the other's, so it repeats until neither changes. It returns the
// selections and the subsidiaries left out.
func selectBoth(big, nonprofits list) (bigSel, npSel, subsidiaries []*company, err error) {
	ids := func(groups ...[]*company) map[string]bool {
		m := map[string]bool{}
		for _, g := range groups {
			for _, c := range g {
				m[c.id] = true
			}
		}
		return m
	}
	bigSel, _ = selectTop(big.ranked, listSize, ids(big.added))
	for range 10 {
		var npLeft, bigLeft []*company
		npSel, npLeft = selectTop(nonprofits.ranked, nonprofitListSize, ids(nonprofits.added, bigSel, big.added))
		next, bigLeft := selectTop(big.ranked, listSize, ids(big.added, npSel, nonprofits.added))
		if len(ids(next, bigSel)) == len(next) && len(next) == len(bigSel) {
			return next, npSel, append(npLeft, bigLeft...), nil
		}
		bigSel = next
	}
	return nil, nil, nil, errors.New("selecting the two lists does not settle")
}

// selectTop takes the first size employers, leaving out any whose parent
// organization is also selected or in outside, and fills the gaps from
// further down. It returns the selection and the subsidiaries it left out.
func selectTop(eligible []*company, size int, outside map[string]bool) (selected, left []*company) {
	excluded := map[string]bool{}
	for {
		selected = selected[:0]
		in := map[string]bool{}
		for _, c := range eligible {
			if len(selected) == size {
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
				if p != c.id && (outside[p] || in[p] && !excluded[p]) {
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

// buildLines turns each list's employers into list lines, in order. Labels
// are reserved before any alias, and earlier lists before later ones, so an
// alias never takes another employer's name and no name is on two lists.
func buildLines(lists ...[]*company) [][]string {
	used := map[string]string{} // normalized name -> label of its line
	keep := make([][]*company, len(lists))
	for i, l := range lists {
		for _, c := range l {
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
			keep[i] = append(keep[i], c)
		}
	}
	out := make([][]string, len(lists))
	for i, l := range keep {
		for _, c := range l {
			names := []string{plainName(c.label)}
			labelHasDigit := strings.ContainsAny(c.label, "0123456789")
			labelASCII := isASCII(c.label)
			extra := len(c.aliases) // aliases from here on are hand-checked
			for j, a := range append(c.aliases, extraAliases[c.id]...) {
				n := rules.NormalizeCompany(a)
				if _, dup := used[n]; dup || n == "" || (j < extra && !keepAlias(a, n, labelHasDigit, labelASCII)) {
					continue
				}
				used[n] = c.label
				names = append(names, plainName(a))
			}
			line := strings.Join(dropNumbered(names), " | ")
			comment := fmt.Sprintf("  # %s, US$%.1f billion%s", c.id, c.revenue.amount/1e9, c.revenue.when())
			switch {
			case c.added != "":
				comment = fmt.Sprintf("  # %s, added by hand: %s", c.id, c.added)
			case !c.byRevenue:
				comment = fmt.Sprintf("  # %s, %s employees%s", c.id, thousands(c.employees.amount), c.employees.when())
			}
			out[i] = append(out[i], line+comment)
		}
	}
	return out
}

// legalTail matches an "Inc."-style legal form at the end of a name.
var legalTail = regexp.MustCompile(`(?i)^(.*[^\s,])[\s,]+(inc\.?|incorporated|llc|l\.l\.c\.)$`)

// plainName drops an "Inc."-style legal form from the end of a name, as
// "Novant Health Inc" or "Caterpillar Inc." shows it; the name normalizes
// the same either way, so this changes only how the list reads.
func plainName(name string) string {
	m := legalTail.FindStringSubmatch(name)
	if m == nil || rules.NormalizeCompany(m[1]) != rules.NormalizeCompany(name) {
		return name
	}
	return m[1]
}

// dropNumbered leaves out names that are another name on the same line with
// a number after it, as items for tax filers are named ("Stanford Health
// Care 227" beside "Stanford Health Care"). Nobody calls an employer that.
func dropNumbered(names []string) []string {
	norm := map[string]bool{}
	for _, a := range names {
		norm[rules.NormalizeCompany(a)] = true
	}
	out := names[:0:0]
	for _, a := range names {
		words := strings.Fields(rules.NormalizeCompany(a))
		if last := len(words) - 1; last > 0 && strings.Trim(words[last], "0123456789") == "" &&
			norm[strings.Join(words[:last], " ")] {
			continue
		}
		out = append(out, a)
	}
	return out
}

// keepAlias reports whether an alias, normalized as n, is specific enough
// to match on: not too short, not a description, not a code or a bare
// ticker, not a common word.
func keepAlias(alias, n string, labelHasDigit, labelASCII bool) bool {
	if len([]rune(n)) < 3 {
		return false
	}
	// "(Atlanta, GA)", "(United States)" or "US Headquarters" describes,
	// it does not name.
	if strings.ContainsAny(alias, "()") || strings.Contains(n, "headquarters") {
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
# institution; and that have no dissolution date. Nonprofits, even those
# Wikidata also files as businesses, are on the separate large-nonprofit
# list (nonprofits.txt) instead. A company qualifies if its most recent
# revenue stated in US dollars is at least US$%.0f billion.
# A company with no US-dollar revenue in Wikidata at all qualifies instead
# if its most recent number of employees is at least %s. Companies that
# qualify by revenue come first, largest revenue first, then those that
# qualify by employees, most employees first; the top %d are kept. A
# subsidiary is left out when a company above it in its chain of parent
# organizations is on this list or the nonprofit list. Wikidata's coverage
# is uneven: a large company with neither figure there is missing. A short
# table in the script overrides a few items by hand: it drops companies
# whose Wikidata figures are clearly wrong, keeps US companies the
# headquarters test misses, and counts as businesses a few companies
# Wikidata also files as nonprofits. Another adds, at the end, large US
# employers that Wikidata has no revenue or employee figure for; their
# names still come from Wikidata.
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
# A closing "Inc." or "LLC" is left off, and a name that is another on its
# line with a number after it (a tax filer's name) is left out.

`, n, minRevenue/1e9, thousands(minEmployees), listSize, time.Now().UTC().Format("2006-01-02"))
}

func nonprofitHeader(n int) string {
	return fmt.Sprintf(`# Zelverra large-nonprofit list
#
# The largest nonprofit employers in the United States: %d employers,
# built from Wikidata (data from Wikidata, CC0). It is not taken from any
# published ranking. It is kept apart from the big-company list so the user
# can switch large nonprofits on or off on their own; no name is on both.
#
# Selection rule: Wikidata items headquartered in the United States (by
# country when no headquarters are given) and nowhere else, or else also
# founded there; that are an instance of a kind of nonprofit organization
# (charities, foundations and non-governmental organizations among them),
# or of a hospital network or health system that is not also filed as a
# business; that are not also a government agency, part of one, or an
# educational institution (a hospital or health system Wikidata also files
# as a school still counts); and that have no dissolution date. An item
# that is both a nonprofit and a business is a nonprofit, and is on this
# list only. An employer qualifies if its most recent revenue stated in US
# dollars is at least US$%.0f billion, or if its most recent number of
# employees is at least %s. Those that qualify by revenue come first,
# largest revenue first, then those that qualify by employees, most
# employees first; the top %d are kept. A subsidiary is left out when an organization above it
# in its chain of parent organizations is on this list or the big-company
# list. Wikidata's coverage is uneven: a large nonprofit with neither
# figure there is missing. Short tables in the script drop items that are
# not US nonprofit employers (donor-advised funds, endowments, trade
# associations, universities' governing bodies), put the names of an
# employer Wikidata records more than once (a health system and its tax
# filers) on one line, and add, at the end, large US nonprofit employers
# the rule misses; their names still come from Wikidata.
#
# Queried from the Wikidata Query Service on %s.
# Refresh from the repository root with: go run ./tools/bigcompanies
# Do not edit by hand; change tools/bigcompanies/main.go and rerun it.
#
# Format: one employer per line, biggest first. Other names for the same
# employer go on the same line, separated by " | "; the comment after a
# line gives its Wikidata item and the figure that qualified it. Names are
# compared after NormalizeCompany, so "Mayo Clinic" and "MAYO CLINIC" match.
# Matching is exact, never by substring. Aliases that are tickers, codes,
# web addresses, descriptions, names in another language, shorter than
# three characters, or common words or phrases are left out. A closing
# "Inc." or "LLC" is left off, and a name that is another on its line with
# a number after it (a tax filer's name) is left out.

`, n, minRevenue/1e9, thousands(minEmployees), nonprofitListSize, time.Now().UTC().Format("2006-01-02"))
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

// markGovParents sets govParent on each company with a government agency
// among its parent organizations.
func markGovParents(cands map[string]*company) error {
	seen := map[string]bool{}
	var parents []string
	for _, c := range cands {
		for _, p := range c.parents {
			if !seen[p] {
				seen[p] = true
				parents = append(parents, p)
			}
		}
	}
	sort.Strings(parents)
	gov := map[string]bool{}
	for i := 0; i < len(parents); i += batchSize {
		batch := parents[i:min(i+batchSize, len(parents))]
		rows, err := query(`SELECT DISTINCT ?p WHERE {
  VALUES ?p { ` + values(batch) + ` }
  VALUES ?kind { ` + values(govKinds) + ` }
  ?p wdt:P31/wdt:P279* ?kind .
}`)
		if err != nil {
			return fmt.Errorf("government parents: %w", err)
		}
		for _, r := range rows {
			gov[entityID(r["p"])] = true
		}
	}
	for _, c := range cands {
		for _, p := range c.parents {
			if gov[p] {
				c.govParent = true
			}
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

// fetchDetails fills in labels, aliases, kinds, dissolution and parents
// for a batch of items. Names come in English, or failing that in "mul",
// the label Wikidata uses for a name that is the same in every language.
func fetchDetails(ids []string, cands map[string]*company) error {
	q := `SELECT ?c (SAMPLE(?en) AS ?enLabel) (SAMPLE(?mul) AS ?mulLabel)
  (GROUP_CONCAT(DISTINCT ?a; separator="\u001F") AS ?aliases)
  (GROUP_CONCAT(DISTINCT STR(?p); separator=" ") AS ?parents)
  (GROUP_CONCAT(DISTINCT STR(?hq); separator=" ") AS ?hqCountries)
  (GROUP_CONCAT(DISTINCT STR(?cc); separator=" ") AS ?countries)
  (GROUP_CONCAT(DISTINCT STR(?fc); separator=" ") AS ?foundedIn)
  (SAMPLE(?d) AS ?dissolved) (SAMPLE(?b) AS ?business) (SAMPLE(?g) AS ?gov)
  (SAMPLE(?s) AS ?school) (SAMPLE(?m) AS ?medical)
  (SAMPLE(?n) AS ?nonprofit) (SAMPLE(?h) AS ?care) WHERE {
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
  BIND(EXISTS { VALUES ?kind { ` + values(govKinds) + ` } ?c wdt:P31/wdt:P279* ?kind } AS ?g)
  BIND(EXISTS { VALUES ?kind { ` + values(schoolKinds) + ` } ?c wdt:P31/wdt:P279* ?kind } AS ?s)
  BIND(EXISTS { VALUES ?kind { ` + values(medicalKinds) + ` } ?c wdt:P31/wdt:P279* ?kind } AS ?m)
  BIND(EXISTS { VALUES ?kind { ` + values(nonprofitKinds) + ` } ?c wdt:P31/wdt:P279* ?kind } AS ?n)
  BIND(EXISTS { VALUES ?kind { ` + values(careKinds) + ` } ?c wdt:P31/wdt:P279* ?kind } AS ?h)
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
		c.gov = r["gov"] == "true"
		c.school = r["school"] == "true"
		c.medical = r["medical"] == "true"
		c.nonprofit = r["nonprofit"] == "true"
		c.care = r["care"] == "true"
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
