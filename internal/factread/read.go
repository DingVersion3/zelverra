package factread

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DingVersion3/zelverra/internal/ai"
)

// Read sends the documents through d and returns the validated draft.
// Retries and failover are d's job: Validate is passed as the reply check,
// so a reply that fails it counts as an invalid reply there. The returned
// reply is checked again before its draft is used.
func Read(ctx context.Context, d ai.Doer, docs []Doc) (Draft, ai.Reply, error) {
	check := func(raw json.RawMessage) error {
		_, err := Validate(raw, docs)
		return err
	}
	reply, err := d.Do(ctx, Request(docs), check)
	if err != nil {
		return Draft{}, reply, fmt.Errorf("read resume facts: %w", err)
	}
	draft, err := Validate(reply.JSON, docs)
	if err != nil {
		return Draft{}, reply, fmt.Errorf("read resume facts: %w", &ai.OutputError{Err: err})
	}
	return draft, reply, nil
}
