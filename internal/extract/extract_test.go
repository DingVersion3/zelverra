package extract

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DingVersion3/zelverra/internal/ai"
)

// scriptDoer returns its replies in order, retrying while the validator
// refuses them, as the router does; or skips validation when lax.
type scriptDoer struct {
	replies []string
	lax     bool
	err     error
	tries   int
	req     ai.Request
}

func (d *scriptDoer) Do(_ context.Context, req ai.Request, validate ai.Validator) (ai.Reply, error) {
	d.req = req
	if d.err != nil {
		return ai.Reply{}, d.err
	}
	var last error
	for _, r := range d.replies {
		d.tries++
		if d.lax {
			return ai.Reply{JSON: json.RawMessage(r), Model: "m"}, nil
		}
		if last = validate(json.RawMessage(r)); last == nil {
			return ai.Reply{JSON: json.RawMessage(r), SlotID: 3, Model: "m"}, nil
		}
	}
	return ai.Reply{}, &ai.OutputError{Err: last}
}

func TestExtract(t *testing.T) {
	ctx := context.Background()
	bad := string(edit("ambiguities", `[{"field": "salary", "phrase": "a made-up phrase", "question": "?"}]`))
	d := &scriptDoer{replies: []string{`{"oops": true}`, bad, validReply}}
	f, reply, err := Extract(ctx, d, sampleInput)
	if err != nil || d.tries != 3 || f.Title != "Cashier" || reply.SlotID != 3 {
		t.Fatalf("facts %+v, reply %+v, err %v, tries %d", f, reply, err, d.tries)
	}
	if d.req.SchemaName != SchemaName || !strings.Contains(d.req.Prompt, "Bolt Grocers") {
		t.Errorf("request = %+v", d.req)
	}

	_, _, err = Extract(ctx, &scriptDoer{replies: []string{bad, bad}}, sampleInput)
	var out *ai.OutputError
	if !errors.As(err, &out) {
		t.Errorf("every reply invalid: err = %v", err)
	}
	// A Doer that skips the validator still never gets bad facts through.
	_, _, err = Extract(ctx, &scriptDoer{replies: []string{bad}, lax: true}, sampleInput)
	if !errors.As(err, &out) {
		t.Errorf("unchecked bad reply: err = %v", err)
	}
	_, _, err = Extract(ctx, &scriptDoer{err: ai.ErrNoSlot}, sampleInput)
	if !errors.Is(err, ai.ErrNoSlot) {
		t.Errorf("err = %v", err)
	}
}
