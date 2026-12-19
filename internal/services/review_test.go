package services

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/extract"
	"github.com/DingVersion3/zelverra/internal/rules"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// reviewEnv is a test env with a board to ingest made-up postings into and
// the review and rules services.
type reviewEnv struct {
	*testEnv
	src    int64
	review *ReviewService
	rules  *RulesService
}

func newReviewEnv(t *testing.T) *reviewEnv {
	t.Helper()
	e := newEnv(t)
	return &reviewEnv{testEnv: e, src: e.addBoard(t).ID,
		review: NewReviewService(e.conn, e.postings.store), rules: NewRulesService(e.conn, e.postings.store)}
}

// post stores one made-up posting and returns its id.
func (e *reviewEnv) post(t *testing.T, p sources.Posting) int64 {
	t.Helper()
	ctx := context.Background()
	if p.URL == "" {
		p.URL = "https://example.com/" + p.Key
	}
	if _, err := e.postings.store.Ingest(ctx, e.src, sources.Result{Postings: []sources.Posting{p}}); err != nil {
		t.Fatal(err)
	}
	page, err := e.postings.ListPostings(ctx, PostingQuery{Search: p.Title, Statuses: []PostingStatus{StatusFound, StatusNeedsYourCall, StatusFilteredOut, StatusShortlisted}})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range page.Postings {
		if s.URL == p.URL {
			return s.ID
		}
	}
	t.Fatalf("posting %s not stored", p.Key)
	return 0
}

// read stores facts for a posting's current text, as extraction would,
// and re-runs the rules on it.
func (e *reviewEnv) read(t *testing.T, id int64, f extract.Facts) {
	t.Helper()
	ctx := context.Background()
	r, err := e.postings.store.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if f.Seniority == "" {
		f.Seniority = "unknown"
	}
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.New(e.conn).SaveFactsDone(ctx, store.SaveFactsDoneParams{
		ContentHash: r.ContentHash, SchemaVersion: extract.SchemaVersion, Facts: string(b), Model: "tiny-model", ExtractedAt: "2026-12-18T12:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.postings.store.Rejudge(ctx, id); err != nil {
		t.Fatal(err)
	}
}

func (e *reviewEnv) summaryOf(t *testing.T, id int64) PostingSummary {
	t.Helper()
	d, err := e.postings.GetPosting(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return d.Summary
}

func (e *reviewEnv) questions(t *testing.T) []ReviewQuestion {
	t.Helper()
	qs, err := e.review.ListQuestions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	n, err := e.review.CountQuestions(context.Background())
	if err != nil || n != len(qs) {
		t.Fatalf("count = %d, %v; listed %d", n, err, len(qs))
	}
	return qs
}

func amb(field, phrase string) extract.Ambiguity {
	return extract.Ambiguity{Field: field, Phrase: phrase, Question: "Model wording?"}
}

func onsite(key, company, title string) sources.Posting {
	return sources.Posting{Key: key, Company: company, Title: title, Description: "Build robots.",
		Locations: []string{"Springfield, IL"}, WorkModes: []sources.WorkMode{sources.WorkModeOnsite}}
}

func TestReviewQueue(t *testing.T) {
	e := newReviewEnv(t)
	ctx := context.Background()
	older := e.post(t, onsite("t:1", "Acme Robotics", "Backend Engineer"))
	newer := e.post(t, onsite("t:2", "Globex", "Platform Engineer"))
	e.read(t, older, extract.Facts{Ambiguities: []extract.Ambiguity{amb("work_modes", "flexible location"), amb("salary", "competitive pay")}})
	e.read(t, newer, extract.Facts{Ambiguities: []extract.Ambiguity{amb("work_modes", " Flexible   Location "), amb("other", strings.Repeat("x", rules.MaxPhrase+1))}})
	if s := e.summaryOf(t, older); s.Status != StatusNeedsYourCall || s.FilterReason != "" {
		t.Fatalf("older = %+v", s)
	}

	qs := e.questions(t)
	if len(qs) != 2 {
		t.Fatalf("questions = %+v", qs)
	}
	flex, pay := qs[0], qs[1]
	if flex.Field != FactWorkModes || flex.Phrase != "Flexible   Location" || flex.FieldLabel != "Work mode" ||
		flex.Question != FieldQuestion(FactWorkModes) || len(flex.Key) != 24 ||
		len(flex.Postings) != 2 || flex.Postings[0].ID != newer || flex.Postings[1].ID != older || flex.Postings[0].Company != "Globex" {
		t.Errorf("work mode question = %+v", flex)
	}
	if pay.Field != FactSalary || pay.Phrase != "competitive pay" || len(pay.Postings) != 1 || pay.Postings[0].ID != older {
		t.Errorf("salary question = %+v", pay)
	}

	if _, err := e.review.AnswerQuestion(ctx, flex.Key, "maybe"); err == nil {
		t.Error("an unknown answer was accepted")
	}
	if _, err := e.review.AnswerQuestion(ctx, "000000000000000000000000", AnswerFine); err == nil {
		t.Error("an unknown key was accepted")
	}

	res, err := e.review.AnswerQuestion(ctx, flex.Key, AnswerFine)
	if err != nil || res.Saved == nil || res.Saved.Answer != AnswerFine || res.Saved.FilteredOut != 0 || res.Remaining != 1 ||
		res.Saved.Summary != `"Flexible   Location" for work mode is fine with you` {
		t.Fatalf("fine = %+v, %v", res, err)
	}
	if s := e.summaryOf(t, newer); s.Status != StatusFound {
		t.Errorf("newer after fine = %s", s.Status)
	}
	if s := e.summaryOf(t, older); s.Status != StatusNeedsYourCall {
		t.Errorf("older after fine = %s, still has the pay question", s.Status)
	}
	if _, err := e.review.AnswerQuestion(ctx, flex.Key, AnswerRulesOut); err == nil {
		t.Error("an answered question was answered again")
	}

	res, err = e.review.AnswerQuestion(ctx, pay.Key, AnswerRulesOut)
	if err != nil || res.Saved == nil || res.Saved.FilteredOut != 1 || res.Remaining != 0 {
		t.Fatalf("rules out = %+v, %v", res, err)
	}
	s := e.summaryOf(t, older)
	if s.Status != StatusFilteredOut || s.FilterSettings != FilterSettingsRules ||
		s.FilterReason != `You said "competitive pay" for salary rules a posting out` {
		t.Errorf("older after rules out = %+v", s)
	}

	v, err := e.rules.GetRules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v.Summary.ByAnswer != 1 || v.Summary.FilteredOut != 1 || len(v.Rules) != 0 || len(v.SavedAnswers) != 2 {
		t.Fatalf("rules view = %+v", v)
	}
	if a := v.SavedAnswers[0]; a.ID != res.Saved.ID || a.Answer != AnswerRulesOut || a.FilteredOut != 1 || a.Field != FactSalary || a.CreatedAt == "" {
		t.Errorf("newest saved answer = %+v", a)
	}
	if _, err := e.rules.AddRule(ctx, RuleInput{Kind: RuleAnswer, Value: "competitive pay"}); err == nil {
		t.Error("an answer rule was added on the Rules screen")
	}
	if _, err := e.rules.UpdateRule(ctx, res.Saved.ID, RuleInput{Kind: RuleAnswer, Value: "great pay"}); err == nil {
		t.Error("an answer rule was edited on the Rules screen")
	}

	// A skill rule is listed; answers never are.
	if v, err = e.rules.AddRule(ctx, RuleInput{Kind: RuleSkill, Value: "Go"}); err != nil || len(v.Rules) != 1 || len(v.SavedAnswers) != 2 {
		t.Fatalf("after skill = %+v, %v", v, err)
	}

	// Deleting the answer brings its question back.
	v, err = e.rules.DeleteRule(ctx, res.Saved.ID)
	if err != nil || v.Summary.ByAnswer != 0 || len(v.SavedAnswers) != 1 {
		t.Fatalf("after delete = %+v, %v", v, err)
	}
	if s := e.summaryOf(t, older); s.Status != StatusNeedsYourCall {
		t.Errorf("older after delete = %s", s.Status)
	}
	if qs := e.questions(t); len(qs) != 1 || qs[0].Key != pay.Key {
		t.Errorf("questions after delete = %+v", qs)
	}
}

func TestReviewSkipHoldsForTheText(t *testing.T) {
	e := newReviewEnv(t)
	ctx := context.Background()
	p := onsite("t:1", "Acme Robotics", "Backend Engineer")
	id := e.post(t, p)
	other := e.post(t, onsite("t:2", "Globex", "Platform Engineer"))
	facts := extract.Facts{Ambiguities: []extract.Ambiguity{amb("years_required", "experience in a similar role")}}
	e.read(t, id, facts)
	e.read(t, other, facts)

	qs := e.questions(t)
	if len(qs) != 1 || len(qs[0].Postings) != 2 {
		t.Fatalf("questions = %+v", qs)
	}
	res, err := e.review.AnswerQuestion(ctx, qs[0].Key, AnswerSkip)
	if err != nil || res.Saved != nil || res.Remaining != 0 {
		t.Fatalf("skip = %+v, %v", res, err)
	}
	if s := e.summaryOf(t, id); s.Status != StatusFound {
		t.Errorf("skipped posting = %s", s.Status)
	}
	if v, _ := e.rules.GetRules(ctx); len(v.SavedAnswers) != 0 {
		t.Errorf("skip saved an answer: %+v", v.SavedAnswers)
	}
	// Any later re-run keeps the skip.
	if _, err := e.postings.store.Refilter(ctx); err != nil {
		t.Fatal(err)
	}
	if qs := e.questions(t); len(qs) != 0 {
		t.Errorf("questions after refilter = %+v", qs)
	}

	// The posting's text changes: the question is asked again for it only.
	p.Description = "Build robots. Some travel."
	e.post(t, p)
	e.read(t, id, facts)
	qs = e.questions(t)
	if len(qs) != 1 || len(qs[0].Postings) != 1 || qs[0].Postings[0].ID != id {
		t.Fatalf("questions after edit = %+v", qs)
	}
	if s := e.summaryOf(t, id); s.Status != StatusNeedsYourCall {
		t.Errorf("edited posting = %s", s.Status)
	}
}

func TestReviewLeavesTrackedPostings(t *testing.T) {
	e := newReviewEnv(t)
	ctx := context.Background()
	tracked := e.post(t, onsite("t:1", "Acme Robotics", "Backend Engineer"))
	open := e.post(t, onsite("t:2", "Globex", "Platform Engineer"))
	if _, err := e.postings.Shortlist(ctx, tracked); err != nil {
		t.Fatal(err)
	}
	facts := extract.Facts{Ambiguities: []extract.Ambiguity{amb("salary", "competitive pay")}}
	e.read(t, tracked, facts)
	e.read(t, open, facts)
	qs := e.questions(t)
	if len(qs) != 1 || len(qs[0].Postings) != 1 || qs[0].Postings[0].ID != open {
		t.Fatalf("questions = %+v", qs)
	}
	if _, err := e.review.AnswerQuestion(ctx, qs[0].Key, AnswerRulesOut); err != nil {
		t.Fatal(err)
	}
	if s := e.summaryOf(t, tracked); s.Status != StatusShortlisted {
		t.Errorf("tracked = %+v", s)
	}
	if s := e.summaryOf(t, open); s.Status != StatusFilteredOut {
		t.Errorf("open = %s", s.Status)
	}
}

// A phrase of non-Latin characters that extraction keeps (its limit
// counts characters) becomes a question even when it is over MaxPhrase
// bytes.
func TestReviewNonLatinPhrase(t *testing.T) {
	e := newReviewEnv(t)
	phrase := strings.Repeat("远程", 60) // 120 characters, 360 bytes
	id := e.post(t, onsite("t:1", "Acme Robotics", "Backend Engineer"))
	e.read(t, id, extract.Facts{Ambiguities: []extract.Ambiguity{amb("work_modes", phrase)}})
	qs := e.questions(t)
	if len(qs) != 1 || qs[0].Phrase != phrase {
		t.Fatalf("questions = %+v", qs)
	}
	if s := e.summaryOf(t, id); s.Status != StatusNeedsYourCall {
		t.Errorf("posting = %s", s.Status)
	}
}

func TestReviewSkipsGhostFlagged(t *testing.T) {
	e := newReviewEnv(t)
	ctx := context.Background()
	shared := amb("salary", "competitive pay")
	ghost := e.post(t, onsite("t:1", "Acme Robotics", "Backend Engineer"))
	e.read(t, ghost, extract.Facts{Ambiguities: []extract.Ambiguity{shared, amb("work_modes", "flexible location")}})
	other := e.post(t, onsite("t:2", "Globex", "Platform Engineer"))
	e.read(t, other, extract.Facts{Ambiguities: []extract.Ambiguity{shared}})
	if qs := e.questions(t); len(qs) != 2 {
		t.Fatalf("before the flag: questions = %+v", qs)
	}
	if _, err := e.conn.ExecContext(ctx, `UPDATE postings SET ghost_score = 70, ghost_flagged_at = '2026-12-19T12:00:00Z' WHERE id = ?`, ghost); err != nil {
		t.Fatal(err)
	}
	// The flagged posting's own question goes; the shared one stays, for
	// the other posting only.
	qs := e.questions(t)
	if len(qs) != 1 || qs[0].Phrase != "competitive pay" || len(qs[0].Postings) != 1 || qs[0].Postings[0].ID != other {
		t.Fatalf("after the flag: questions = %+v", qs)
	}
	// Un-flagging brings its questions back.
	if _, err := e.conn.ExecContext(ctx, `UPDATE postings SET ghost_flagged_at = NULL, ghost_cleared_at = '2026-12-19T12:05:00Z' WHERE id = ?`, ghost); err != nil {
		t.Fatal(err)
	}
	if qs := e.questions(t); len(qs) != 2 {
		t.Fatalf("after un-flagging: questions = %+v", qs)
	}
}

func TestReviewConcurrentAnswers(t *testing.T) {
	e := newReviewEnv(t)
	ctx := context.Background()
	// One question per posting: a rules_out answer hides its posting, which
	// rightly drops any other question that posting alone was asking.
	id := e.post(t, onsite("t:1", "Acme Robotics", "Backend Engineer"))
	e.read(t, id, extract.Facts{Ambiguities: []extract.Ambiguity{amb("salary", "competitive pay")}})
	ruled := e.post(t, onsite("t:2", "Globex", "Platform Engineer"))
	e.read(t, ruled, extract.Facts{Ambiguities: []extract.Ambiguity{amb("work_modes", "flexible location")}})
	skipped := e.post(t, onsite("t:3", "Initech", "Go Developer"))
	e.read(t, skipped, extract.Facts{Ambiguities: []extract.Ambiguity{amb("other", "fast-paced")}})
	qs := e.questions(t)
	if len(qs) != 3 {
		t.Fatalf("questions = %+v", qs)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := map[string]int{}
	answerOf := map[FactField]ReviewAnswer{FactSalary: AnswerFine, FactWorkModes: AnswerRulesOut, FactOther: AnswerSkip}
	for i := 0; i < 4; i++ { // four clicks on each question
		for _, q := range qs {
			wg.Add(1)
			go func(key string, a ReviewAnswer) {
				defer wg.Done()
				if _, err := e.review.AnswerQuestion(ctx, key, a); err == nil {
					mu.Lock()
					ok[key]++
					mu.Unlock()
				} else if err != errNotWaiting {
					t.Error(err)
				}
			}(q.Key, answerOf[q.Field])
		}
	}
	wg.Wait()
	for _, q := range qs {
		if ok[q.Key] != 1 {
			t.Errorf("question %s answered %d times", q.Field, ok[q.Key])
		}
	}
	if v, _ := e.rules.GetRules(ctx); len(v.SavedAnswers) != 2 {
		t.Errorf("saved answers = %+v", v.SavedAnswers)
	}
	if qs := e.questions(t); len(qs) != 0 {
		t.Errorf("questions left = %+v", qs)
	}
	for pid, want := range map[int64]PostingStatus{id: StatusFound, ruled: StatusFilteredOut, skipped: StatusFound} {
		if s := e.summaryOf(t, pid); s.Status != want {
			t.Errorf("posting %d = %s, want %s", pid, s.Status, want)
		}
	}
}

func TestPostingSkills(t *testing.T) {
	e := newReviewEnv(t)
	ctx := context.Background()
	id := e.post(t, onsite("t:1", "Acme Robotics", "Backend Engineer"))
	e.read(t, id, extract.Facts{Stack: []string{"Node.js", "C++", "GO", "Postgres"}})
	d, err := e.postings.GetPosting(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if sk := d.Skills; !sk.NoSkills || sk.Matched == nil || len(sk.Matched) != 0 || len(sk.Missing) != 4 {
		t.Errorf("no skills = %+v", sk)
	}
	for _, v := range []string{"node js", "C", "go"} {
		if _, err := e.rules.AddRule(ctx, RuleInput{Kind: RuleSkill, Value: v}); err != nil {
			t.Fatal(err)
		}
	}
	d, err = e.postings.GetPosting(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if sk := d.Skills; sk.NoSkills || strings.Join(sk.Matched, ",") != "Node.js,GO" || strings.Join(sk.Missing, ",") != "C++,Postgres" {
		t.Errorf("skills = %+v", sk)
	}
}

func TestFactsFillInWhereAndSeniority(t *testing.T) {
	e := newReviewEnv(t)
	ctx := context.Background()
	bare := e.post(t, sources.Posting{Key: "t:1", Company: "Acme Robotics", Title: "Robot Wrangler", Description: "Wrangle robots."})
	given := e.post(t, onsite("t:2", "Globex", "Robot Tamer"))
	if _, err := e.rules.SetRuleSettings(ctx, RuleSettings{WorkModes: []WorkMode{WorkModeRemote}, Levels: []SeniorityLevel{LevelEntry}}); err != nil {
		t.Fatal(err)
	}
	if s := e.summaryOf(t, bare); s.Status != StatusFound {
		t.Fatalf("bare before facts = %+v", s)
	}
	remote := extract.Facts{WorkModes: []string{"remote"}, Seniority: "entry"}
	e.read(t, given, remote) // the source said onsite: facts do not override it
	if s := e.summaryOf(t, given); s.Status != StatusFilteredOut || s.FilterReason != "No work mode and location you accept" {
		t.Errorf("given = %+v", s)
	}
	e.read(t, bare, extract.Facts{WorkModes: []string{"onsite"}, Locations: []string{"Springfield, IL"}})
	if s := e.summaryOf(t, bare); s.Status != StatusFilteredOut || s.FilterReason != "No work mode and location you accept" {
		t.Errorf("bare with onsite facts = %+v", s)
	}
	e.read(t, bare, extract.Facts{WorkModes: []string{"remote"}, Seniority: "senior"})
	if s := e.summaryOf(t, bare); s.Status != StatusFilteredOut || s.FilterReason != "The title says senior" {
		t.Errorf("bare with senior facts = %+v", s)
	}
	e.read(t, bare, remote)
	if s := e.summaryOf(t, bare); s.Status != StatusFound {
		t.Errorf("bare with remote entry facts = %+v", s)
	}
}

// TestPostingDetailShowsAnswers: posting detail marks each unclear phrase
// with the user's answer: saved, skipped, or still waiting.
func TestPostingDetailShowsAnswers(t *testing.T) {
	e := newReviewEnv(t)
	ctx := context.Background()
	id := e.post(t, onsite("t:1", "Acme Robotics", "Backend Engineer"))
	e.read(t, id, extract.Facts{Ambiguities: []extract.Ambiguity{
		amb("salary", "competitive pay"), amb("work_modes", "flexible location"), amb("other", "occasional travel"),
	}})
	answer := func(phrase string, a ReviewAnswer) {
		t.Helper()
		for _, q := range e.questions(t) {
			if q.Phrase == phrase {
				if _, err := e.review.AnswerQuestion(ctx, q.Key, a); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatalf("no question for %q", phrase)
	}
	answer("competitive pay", AnswerFine)
	answer("flexible location", AnswerSkip)
	d, err := e.postings.GetPosting(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ReviewAnswer{}
	for _, a := range d.Facts.Ambiguities {
		got[a.Phrase] = a.Answer
	}
	want := map[string]ReviewAnswer{"competitive pay": AnswerFine, "flexible location": AnswerSkip, "occasional travel": ""}
	if !maps.Equal(got, want) {
		t.Errorf("answers = %v, want %v", got, want)
	}
}

// A rules_out answer hides its posting, so that posting's other questions
// leave the queue the answer returns, a question it shared keeps only the
// other postings, and posting detail shows the hidden posting's phrases as
// not asked rather than waiting.
func TestRulesOutReturnsTheQueueAfter(t *testing.T) {
	e := newReviewEnv(t)
	ctx := context.Background()
	hidden := e.post(t, onsite("t:1", "Acme Robotics", "Backend Engineer"))
	e.read(t, hidden, extract.Facts{Ambiguities: []extract.Ambiguity{
		amb("salary", "competitive pay"), amb("work_modes", "flexible location"), amb("other", "occasional travel"),
	}})
	kept := e.post(t, onsite("t:2", "Globex", "Platform Engineer"))
	e.read(t, kept, extract.Facts{Ambiguities: []extract.Ambiguity{amb("work_modes", "flexible location")}})

	var key string
	for _, q := range e.questions(t) {
		if q.Phrase == "competitive pay" {
			key = q.Key
		}
	}
	res, err := e.review.AnswerQuestion(ctx, key, AnswerRulesOut)
	if err != nil {
		t.Fatal(err)
	}
	if res.Remaining != 1 || len(res.Questions) != 1 {
		t.Fatalf("queue after = %d, %+v", res.Remaining, res.Questions)
	}
	q := res.Questions[0]
	if q.Phrase != "flexible location" || len(q.Postings) != 1 || q.Postings[0].ID != kept {
		t.Errorf("shared question = %+v", q)
	}
	if !slices.EqualFunc(res.Questions, e.questions(t), func(a, b ReviewQuestion) bool { return a.Key == b.Key }) {
		t.Error("the returned queue differs from ListQuestions")
	}
	// The hidden posting's other questions are gone for good.
	for _, q := range e.questions(t) {
		if q.Phrase == "occasional travel" {
			t.Error("a question for the hidden posting is still waiting")
		}
	}

	waiting := func(id int64) map[string]bool {
		t.Helper()
		d, err := e.postings.GetPosting(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, a := range d.Facts.Ambiguities {
			got[a.Phrase] = a.Waiting
		}
		return got
	}
	if got, want := waiting(hidden), map[string]bool{"competitive pay": false, "flexible location": false, "occasional travel": false}; !maps.Equal(got, want) {
		t.Errorf("hidden posting waiting = %v", got)
	}
	if got := waiting(kept); !got["flexible location"] {
		t.Errorf("kept posting waiting = %v", got)
	}

	// Answering the last question empties the queue: [] not null.
	res, err = e.review.AnswerQuestion(ctx, q.Key, AnswerFine)
	if err != nil {
		t.Fatal(err)
	}
	if res.Remaining != 0 || res.Questions == nil || len(res.Questions) != 0 {
		t.Errorf("empty queue = %d, %#v", res.Remaining, res.Questions)
	}
}
