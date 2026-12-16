package extract

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DingVersion3/zelverra/internal/ai"
)

// Extract sends one posting through d and returns validated facts. Retries
// and failover are d's job: Validate is passed as the reply check, so a
// reply that fails it counts as an invalid reply there. The returned reply
// is checked again before its facts are used.
func Extract(ctx context.Context, d ai.Doer, in Input) (Facts, ai.Reply, error) {
	check := func(raw json.RawMessage) error {
		_, err := Validate(raw, in)
		return err
	}
	reply, err := d.Do(ctx, Request(in), check)
	if err != nil {
		return Facts{}, reply, fmt.Errorf("read posting facts: %w", err)
	}
	f, err := Validate(reply.JSON, in)
	if err != nil {
		return Facts{}, reply, fmt.Errorf("read posting facts: %w", &ai.OutputError{Err: err})
	}
	return f, reply, nil
}
