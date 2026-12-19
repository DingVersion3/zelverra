package services

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/extract"
	"github.com/DingVersion3/zelverra/internal/postings"
	"github.com/DingVersion3/zelverra/internal/rules"
)

// Review queue: every unclear phrase AI extraction found in a posting that
// passed the user's rules becomes a question. The app writes the question
// from the fact and the phrase; the model's own wording is never shown, so
// a posting cannot put words in front of the user through it.

// ReviewAnswer is the user's answer to a review question.
type ReviewAnswer string

const (
	// AnswerFine saves a rule: postings using this phrase for this fact
	// pass on it, and the question is not asked again.
	AnswerFine ReviewAnswer = "fine"
	// AnswerRulesOut saves a rule: postings using this phrase for this fact
	// are hidden, with the rule named as the reason.
	AnswerRulesOut ReviewAnswer = "rules_out"
	// AnswerSkip saves no rule. The question is dropped for the postings
	// it lists, which are judged as if the phrase were fine; the same
	// phrase in another posting, or in one of these after its text
	// changes, is asked again.
	AnswerSkip ReviewAnswer = "skip"
)

// ReviewPosting is one posting a review question is about.
type ReviewPosting struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Company string `json:"company"`
	URL     string `json:"url"`
}

// ReviewQuestion is one unclear phrase, asked once for every posting that
// uses it for the same fact.
type ReviewQuestion struct {
	// Key names the question in AnswerQuestion. It stays the same while
	// the field and phrase do.
	Key   string    `json:"key"`
	Field FactField `json:"field"`
	// FieldLabel is the fact in words, such as "Work mode".
	FieldLabel string `json:"fieldLabel"`
	// Phrase is the exact words from the posting.
	Phrase string `json:"phrase"`
	// Question is written by the app from the field, such as "Is this work
	// mode fine for you?". Show it beside the quoted phrase.
	Question string `json:"question"`
	// Postings are the postings that use the phrase, newest first; never
	// empty.
	Postings []ReviewPosting `json:"postings"`
}

// SavedAnswer is a rule saved from a review queue answer. The Rules screen
// lists them; RulesService.DeleteRule removes one, and its question comes
// back for postings that still use the phrase.
type SavedAnswer struct {
	ID         int64        `json:"id"`
	Field      FactField    `json:"field"`
	FieldLabel string       `json:"fieldLabel"`
	Phrase     string       `json:"phrase"`
	Answer     ReviewAnswer `json:"answer"` // fine or rules_out, never skip
	// Summary is the rule in words, such as `"flexible location" on work
	// mode is fine with you`.
	Summary string `json:"summary"`
	// FilteredOut is how many open postings this answer hides; 0 for fine.
	FilteredOut int    `json:"filteredOut"`
	CreatedAt   string `json:"createdAt"`
}

// AnswerResult is what answering a question did.
type AnswerResult struct {
	// Saved is the rule the answer created; null for skip.
	Saved *SavedAnswer `json:"saved"`
	// Remaining is how many questions are still waiting.
	Remaining int `json:"remaining"`
	// Questions is the queue as it stands after the answer. A rules_out
	// answer hides its postings, which drops their other questions and
	// shrinks questions they shared, so the screen shows this list rather
	// than only removing the question it answered.
	Questions []ReviewQuestion `json:"questions"`
}

// fieldLabels are the facts in words.
var fieldLabels = map[FactField]string{
	FactSeniority: "Seniority",
	FactYears:     "Years of experience",
	FactStack:     "Skills",
	FactWorkModes: "Work mode",
	FactLocations: "Location",
	FactSalary:    "Salary",
	FactOther:     "Other",
}

// fieldQuestions are the app's questions, one per fact.
var fieldQuestions = map[FactField]string{
	FactSeniority: "Is this level fine for you?",
	FactYears:     "Do you meet this experience requirement?",
	FactStack:     "Are these skills fine for you?",
	FactWorkModes: "Is this work mode fine for you?",
	FactLocations: "Is this location fine for you?",
	FactSalary:    "Is this pay fine for you?",
	FactOther:     "Is this fine for you?",
}

// FieldLabel returns a fact in words; an unknown fact reads as Other.
func FieldLabel(f FactField) string {
	if l, ok := fieldLabels[f]; ok {
		return l
	}
	return fieldLabels[FactOther]
}

// FieldQuestion returns the app's question for a fact; an unknown fact
// gets the question for Other.
func FieldQuestion(f FactField) string {
	if q, ok := fieldQuestions[f]; ok {
		return q
	}
	return fieldQuestions[FactOther]
}

// ReviewService serves the review queue. A question is one unclear phrase
// for one fact, asked once across every open posting waiting for the
// user's call (status needs_your_call) that uses it and has no answer or
// skip for it. Answers are saved as rules of kind answer; the rules then
// run again over every posting.
type ReviewService struct {
	db    *sql.DB
	q     *store.Queries
	store *postings.Store
	// mu makes answers one at a time, so two answers to one question (a
	// double click) save one rule and the second is told it is gone.
	mu sync.Mutex
}

// NewReviewService returns the service.
func NewReviewService(db *sql.DB, ps *postings.Store) *ReviewService {
	return &ReviewService{db: db, q: store.New(db), store: ps}
}

// waiting is a question with what answering it needs.
type waiting struct {
	ReviewQuestion
	normPhrase string
	hashes     []string // each posting's current content hash, as Postings
}

// questionKey names the question for an answer key ("<field>:<normalized
// phrase>") without carrying the phrase itself.
func questionKey(answerKey string) string {
	sum := sha256.Sum256([]byte(answerKey))
	return hex.EncodeToString(sum[:12])
}

// questions reads the questions waiting, ordered by their newest posting.
func questions(ctx context.Context, q *store.Queries) ([]waiting, error) {
	answers, err := answerRules(ctx, q)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListReviewPostings(ctx, extract.SchemaVersion)
	if err != nil {
		return nil, fmt.Errorf("read postings waiting for review: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	skips, err := postings.CurrentSkips(ctx, q, 0, math.MaxInt64)
	if err != nil {
		return nil, err
	}
	var out []waiting
	byKey := map[string]int{}
	for _, r := range rows { // newest first
		p, err := postings.PostingFacts(r.Facts, skips[r.ID])
		if err != nil {
			return nil, fmt.Errorf("posting %d: %w", r.ID, err)
		}
		for _, a := range rules.OpenAmbiguities(p, answers) {
			k, _ := rules.AnswerKey(a.Field, a.Phrase)
			i, ok := byKey[k]
			if !ok {
				field := FactField(a.Field)
				i = len(out)
				byKey[k] = i
				out = append(out, waiting{
					ReviewQuestion: ReviewQuestion{
						Key: questionKey(k), Field: field, FieldLabel: FieldLabel(field),
						Phrase: strings.TrimSpace(a.Phrase), Question: FieldQuestion(field),
					},
					normPhrase: strings.TrimPrefix(k, a.Field+":"),
				})
			}
			out[i].Postings = append(out[i].Postings, ReviewPosting{ID: r.ID, Title: r.Title, Company: r.Company, URL: r.Url})
			out[i].hashes = append(out[i].hashes, r.ContentHash)
		}
	}
	return out, nil
}

// answerRules reads the saved answers as rules.
func answerRules(ctx context.Context, q *store.Queries) ([]rules.Rule, error) {
	rows, err := q.ListAnswerRules(ctx)
	if err != nil {
		return nil, fmt.Errorf("read saved answers: %w", err)
	}
	out := make([]rules.Rule, len(rows))
	for i, r := range rows {
		out[i] = rules.Rule{ID: r.ID, Kind: rules.KindAnswer, Value: r.Value, Field: r.Field, Answer: rules.Answer(r.Answer)}
	}
	return out, nil
}

// ListQuestions returns the questions waiting, the newest posting first.
func (s *ReviewService) ListQuestions(ctx context.Context) ([]ReviewQuestion, error) {
	ws, err := questions(ctx, s.q)
	if err != nil {
		return nil, err
	}
	out := make([]ReviewQuestion, len(ws)) // never null: an empty queue is []
	for i, w := range ws {
		out[i] = w.ReviewQuestion
	}
	return out, nil
}

// CountQuestions returns how many questions are waiting.
func (s *ReviewService) CountQuestions(ctx context.Context) (int, error) {
	ws, err := questions(ctx, s.q)
	return len(ws), err
}

// errNotWaiting is answering a question that is not waiting (any more).
var errNotWaiting = errors.New("this question is no longer waiting")

// AnswerQuestion answers the question with this key, saves a rule unless
// the answer is skip, and re-runs the rules over every posting before it
// returns. A key that is no longer waiting is an error.
func (s *ReviewService) AnswerQuestion(ctx context.Context, key string, answer ReviewAnswer) (AnswerResult, error) {
	switch answer {
	case AnswerFine, AnswerRulesOut, AnswerSkip:
	default:
		return AnswerResult{}, errors.New("unknown answer")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var saved *store.Rule
	err := s.inTx(ctx, func(q *store.Queries) error {
		ws, err := questions(ctx, q)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(ws, func(w waiting) bool { return w.Key == key })
		if i < 0 {
			return errNotWaiting
		}
		w := ws[i]
		if answer == AnswerSkip {
			for j, p := range w.Postings {
				if err := q.SaveReviewSkip(ctx, store.SaveReviewSkipParams{
					PostingID: p.ID, Field: string(w.Field), NormPhrase: w.normPhrase, ContentHash: w.hashes[j],
				}); err != nil {
					return fmt.Errorf("skip question for posting %d: %w", p.ID, err)
				}
			}
			return nil
		}
		r, err := q.SaveAnswerRule(ctx, store.SaveAnswerRuleParams{
			Field: string(w.Field), Value: w.Phrase, NormValue: string(w.Field) + ":" + w.normPhrase, Answer: string(answer),
		})
		if err != nil {
			return fmt.Errorf("save answer: %w", err)
		}
		saved = &r
		return nil
	})
	if err != nil {
		return AnswerResult{}, err
	}
	counts, err := s.store.Refilter(ctx)
	if err != nil {
		return AnswerResult{}, err
	}
	qs, err := s.ListQuestions(ctx)
	if err != nil {
		return AnswerResult{}, err
	}
	res := AnswerResult{Remaining: len(qs), Questions: qs}
	if saved != nil {
		a := savedAnswer(*saved, counts)
		res.Saved = &a
	}
	return res, nil
}

func (s *ReviewService) inTx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	if err := fn(s.q.WithTx(tx)); err != nil {
		tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// savedAnswer maps an answer rule to the screen's shape.
func savedAnswer(r store.Rule, c postings.FilterCounts) SavedAnswer {
	field, answer := FactField(r.Field), ReviewAnswer(r.Answer)
	return SavedAnswer{
		ID: r.ID, Field: field, FieldLabel: FieldLabel(field), Phrase: r.Value, Answer: answer,
		Summary: answerSummary(field, r.Value, answer), FilteredOut: c.ByRule[r.ID], CreatedAt: rfc3339(r.CreatedAt),
	}
}

// answerSummary is a saved answer in words.
func answerSummary(field FactField, phrase string, answer ReviewAnswer) string {
	verdict := "is fine with you"
	if answer == AnswerRulesOut {
		verdict = "rules a posting out"
	}
	return fmt.Sprintf("%q for %s %s", phrase, lowerFirst(FieldLabel(field)), verdict)
}

func lowerFirst(s string) string {
	if s == "" || s == "Other" {
		return "anything else"
	}
	b := []byte(s)
	if b[0] >= 'A' && b[0] <= 'Z' {
		b[0] += 'a' - 'A'
	}
	return string(b)
}
