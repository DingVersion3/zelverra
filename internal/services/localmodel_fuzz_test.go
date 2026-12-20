package services

// Fuzz tests for the Local model service: the name of the model's
// 8192-token copy, and the saved setting read back at start-up. Run one at
// a time, for example:
//
//	go test -run='^$' -fuzz='^FuzzLocalModelName$' -fuzztime=3m -parallel=4 ./internal/services/

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/localmodel/ollama"
)

// validModel reports whether ollama accepts name as a model name. Delete
// checks the name before it looks at the address, so nothing is sent.
func validModel(name string) bool {
	return !errors.Is(ollama.Delete(context.Background(), "not-an-address", name), ollama.ErrBadModelName)
}

// FuzzLocalModelName: the copy of any valid model name is itself a valid
// name in Zelverra's namespace, with one tag, and the same base always
// gives the same copy.
func FuzzLocalModelName(f *testing.F) {
	for _, s := range []string{"qwen3.5:9b", "qwen3.5", "library/llama3:8b", "someone/model:q4", "localhost:5000/x/y:tag1",
		"a:", "a/", "a:b:c", "hf.co/u/m:Q4_K_M", "zelverra/qwen3.5:9b", strings.Repeat("a", 200), strings.Repeat("a", 192) + ":x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, base string) {
		if !validModel(base) {
			return
		}
		got, err := localModelName(base)
		if again, _ := localModelName(base); got != again {
			t.Fatal("not deterministic")
		}
		if err != nil {
			// Only a copy name past the length limit fails: the copy's
			// name is at most the prefix, base and ":latest" long.
			if len(localModelPrefix)+len(base)+len(":latest") <= 200 {
				t.Fatalf("localModelName(%q): %v", base, err)
			}
			return
		}
		if !validModel(got) {
			t.Fatalf("localModelName(%q) = %q, which ollama refuses as a model name", base, got)
		}
		rest, ok := strings.CutPrefix(got, localModelPrefix)
		if !ok || strings.Contains(rest, "/") {
			t.Fatalf("localModelName(%q) = %q is not one name in %s", base, got, localModelPrefix)
		}
		name, tag, ok := strings.Cut(rest, ":")
		if !ok || name == "" || tag == "" || strings.Contains(tag, ":") {
			t.Fatalf("localModelName(%q) = %q has no single non-empty name and tag", base, got)
		}
	})
}

// noSlots is a router that is never reached: loading the setting does not
// touch the slot.
type noSlots struct{}

func (noSlots) putManagedSlot(context.Context, string, string) (int64, error) {
	return 0, errors.New("not used")
}
func (noSlots) removeManagedSlot(context.Context) error { return errors.New("not used") }
func (noSlots) managedLiveChanged()                     {}

// FuzzLoadLocalRecord: whatever the saved setting holds, the service
// starts, and comes up ready only with a record it can act on: a source it
// knows and a model name Ollama accepts.
func FuzzLoadLocalRecord(f *testing.F) {
	ctx := context.Background()
	conn, err := db.Open(ctx, ":memory:")
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { conn.Close() })
	q := store.New(conn)
	for _, s := range []string{
		`{"enabled":true,"source":"private","model":"qwen3.5:9b","slotId":3,"port":40000}`,
		`{"enabled":true,"source":"existing","model":"qwen3.5:9b","keepModel":true}`,
		`{"enabled":true,"source":"private","model":"../../../etc/passwd"}`,
		`{"enabled":true,"source":"private","model":"a b\n"}`,
		`{"enabled":true,"source":"other","model":"x"}`,
		`{"enabled":true,"source":"private","model":"x","port":-1,"slotId":-9}`,
		`{"enabled":"yes"}`, `null`, `[]`, `{`, ``, `{"enabled":true,"model":"x","source":"private","Enabled":false}`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, value string) {
		if err := q.UpsertSetting(ctx, store.UpsertSettingParams{Key: localRecordKey, Value: value}); err != nil {
			t.Fatal(err)
		}
		mgr := &fakeMgr{}
		s, err := newLocalModelService(ctx, conn, noSlots{}, func(string, any) {}, t.TempDir(), mgr, localDeps{})
		if err != nil {
			t.Fatalf("service did not start from setting %q: %v", value, err)
		}
		defer s.stop()
		rec := s.rec
		if !rec.Enabled {
			if rec != (localRecord{}) || s.state != LocalModelOff {
				t.Fatalf("off but record %+v, state %s", rec, s.state)
			}
			return
		}
		if s.state != LocalModelReady {
			t.Fatalf("enabled but state %s", s.state)
		}
		if rec.Source != OllamaSourceExisting && rec.Source != OllamaSourcePrivate {
			t.Fatalf("enabled with source %q", rec.Source)
		}
		if !validModel(rec.Model) {
			t.Fatalf("setting %q comes up ready with model %q, which ollama refuses", value, rec.Model)
		}
	})
}
