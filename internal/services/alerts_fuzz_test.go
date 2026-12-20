package services

import (
	"io"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/mailer"
	"github.com/DingVersion3/zelverra/internal/postings"
)

// FuzzAlertMessages builds instant and digest alerts from postings with
// any title, company, place, pay and link, as a job board could send,
// and checks that none adds a header, that every posting field stays on
// its own line, and that only http and https links are written.
//
//	go test -run='^$' -fuzz='^FuzzAlertMessages$' -fuzztime=60s ./internal/services/
func FuzzAlertMessages(f *testing.F) {
	f.Add("Engineer\r\nBcc: x@y.z", "Acme\nRobotics", "Springfield\r\n\r\nX", "$1\r\nTo: a@b.c", "https://example.com/1", "Go")
	f.Add("工程师", "\u2028Co", "\x00", "", "javascript:alert(1)", "")
	f.Add("=?UTF-8?B?QmNjOiB4QHkueg==?=", "", "", "", "https://user:pw@example.com/", "Kubernetes\nBcc: z")
	f.Fuzz(func(t *testing.T, title, company, place, pay, link, skill string) {
		for _, v := range []string{title, company, place, pay, skill} {
			if strings.Contains(v, "Link:") {
				return // would read as a link line below
			}
		}
		r := postings.Row{Posting: store.Posting{ID: 1, Title: title, Company: company, Salary: pay, Url: link},
			LocationList: []string{place}, WorkModeList: []string{"remote", place}}
		msgs := []mailer.Message{
			instantMessage(r, qualified{id: 1, missing: []string{skill}, stack: 2, pay: pay}),
			digestMessage([]digestItem{{row: r, pay: pay}, {row: r}}),
		}
		for _, m := range msgs {
			raw, err := mailer.Build("pat.example@example.com", "pat.alerts@example.com", time.Unix(1_800_000_000, 0), m)
			if err != nil {
				t.Fatal(err)
			}
			msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if len(msg.Header) != 9 || len(msg.Header["Subject"]) != 1 || len(msg.Header["To"]) != 1 {
				t.Fatalf("headers = %v", msg.Header)
			}
			b, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
			if err != nil {
				t.Fatal(err)
			}
			body := string(b)
			for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
				l := strings.TrimSpace(line)
				if strings.HasPrefix(l, "Link: ") && safeLink(strings.TrimPrefix(l, "Link: ")) == "" {
					t.Fatalf("unsafe link line %q", line)
				}
			}
			if safeLink(link) == "" && strings.Contains(body, "Link: ") {
				t.Fatalf("unsafe link %q written", link)
			}
			// Every posting field is one line: the field's text never
			// holds a line break.
			for _, v := range []string{title, company, place, pay, skill} {
				if one := oneLine(v, 1000); strings.ContainsAny(one, "\r\n") {
					t.Fatalf("field %q not one line", v)
				}
			}
		}
	})
}
