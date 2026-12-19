package services

import (
	"context"
	"fmt"
	"sync"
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

// ReviewService serves the review queue.
//
// Contract stub: it serves made-up questions from memory until the queue is
// built on the database.
type ReviewService struct {
	mu        sync.Mutex
	questions []ReviewQuestion
	nextID    int64
}

func NewReviewService() *ReviewService {
	q := func(key string, field FactField, phrase string, ps ...ReviewPosting) ReviewQuestion {
		return ReviewQuestion{Key: key, Field: field, FieldLabel: FieldLabel(field), Phrase: phrase, Question: FieldQuestion(field), Postings: ps}
	}
	acme := ReviewPosting{ID: 1, Title: "Backend Engineer", Company: "Acme Robotics", URL: "https://example.com/jobs/1"}
	globex := ReviewPosting{ID: 2, Title: "Platform Engineer", Company: "Globex", URL: "https://example.com/jobs/2"}
	return &ReviewService{nextID: 1, questions: []ReviewQuestion{
		q("stub-1", FactWorkModes, "flexible location", acme, globex),
		q("stub-2", FactSalary, "competitive pay", acme),
		q("stub-3", FactYears, "experience in a similar role", globex),
	}}
}

// ListQuestions returns the questions waiting, the newest posting first.
func (s *ReviewService) ListQuestions(ctx context.Context) ([]ReviewQuestion, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ReviewQuestion{}, s.questions...), nil
}

// CountQuestions returns how many questions are waiting.
func (s *ReviewService) CountQuestions(ctx context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.questions), nil
}

// AnswerQuestion answers the question with this key, saves a rule unless
// the answer is skip, and re-runs the rules over every posting before it
// returns. A key that is no longer waiting is an error.
func (s *ReviewService) AnswerQuestion(ctx context.Context, key string, answer ReviewAnswer) (AnswerResult, error) {
	switch answer {
	case AnswerFine, AnswerRulesOut, AnswerSkip:
	default:
		return AnswerResult{}, fmt.Errorf("unknown answer %q", answer)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, q := range s.questions {
		if q.Key != key {
			continue
		}
		s.questions = append(s.questions[:i:i], s.questions[i+1:]...)
		res := AnswerResult{Remaining: len(s.questions)}
		if answer != AnswerSkip {
			res.Saved = &SavedAnswer{
				ID: s.nextID, Field: q.Field, FieldLabel: q.FieldLabel, Phrase: q.Phrase, Answer: answer,
				Summary:   answerSummary(q.Field, q.Phrase, answer),
				CreatedAt: "2026-12-18T12:00:00Z",
			}
			if answer == AnswerRulesOut {
				res.Saved.FilteredOut = len(q.Postings)
			}
			s.nextID++
		}
		return res, nil
	}
	return AnswerResult{}, fmt.Errorf("this question is no longer waiting")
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
