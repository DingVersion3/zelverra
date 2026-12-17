package factread

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/DingVersion3/zelverra/internal/ai"
)

// scriptDoer returns its replies in turn, checking each with the
// validator as the router does.
type scriptDoer struct {
	replies []string
	lax     bool // skip the validator
	req     ai.Request
	tries   int
}

func (d *scriptDoer) Do(_ context.Context, req ai.Request, validate ai.Validator) (ai.Reply, error) {
	d.req = req
	var last error
	for _, r := range d.replies {
		d.tries++
		if d.lax {
			return ai.Reply{JSON: json.RawMessage(r), Model: "m"}, nil
		}
		if last = validate(json.RawMessage(r)); last == nil {
			return ai.Reply{JSON: json.RawMessage(r), SlotID: 2, Model: "m"}, nil
		}
	}
	return ai.Reply{}, &ai.OutputError{Err: last}
}

func TestRead(t *testing.T) {
	ctx := context.Background()
	d := &scriptDoer{replies: []string{`{"oops": true}`, validReply}}
	draft, reply, err := Read(ctx, d, sampleDocs)
	if err != nil || d.tries != 2 || reply.SlotID != 2 || draft.Contact.FullName == "" {
		t.Fatalf("draft %+v, reply %+v, err %v, tries %d", draft, reply, err, d.tries)
	}
	if !d.req.Personal {
		t.Error("the request sent was not marked personal")
	}

	var out *ai.OutputError
	if _, _, err := Read(ctx, &scriptDoer{replies: []string{"{}", "nope"}}, sampleDocs); !errors.As(err, &out) {
		t.Errorf("every reply invalid: err = %v", err)
	}
	// A Doer that skips the validator still never gets a bad draft through.
	if _, _, err := Read(ctx, &scriptDoer{replies: []string{"nope"}, lax: true}, sampleDocs); !errors.As(err, &out) {
		t.Errorf("lax doer: err = %v", err)
	}
	// Router errors pass through.
	if _, _, err := Read(ctx, errDoer{ai.ErrNoSlot}, sampleDocs); !errors.Is(err, ai.ErrNoSlot) {
		t.Errorf("no slot: err = %v", err)
	}
}

type errDoer struct{ err error }

func (e errDoer) Do(context.Context, ai.Request, ai.Validator) (ai.Reply, error) {
	return ai.Reply{}, e.err
}
