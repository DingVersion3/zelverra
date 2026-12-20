// Command fakeollama stands in for `ollama serve` in tests. It serves
// /api/version on OLLAMA_HOST. FAKE_MODE changes how it behaves:
//
//	ignore-term  ignores SIGTERM, so only a kill stops it
//	exit         quits at once with an error
//	slow         waits FAKE_DELAY before listening
//	no-listen    runs without ever listening (another program answers)
//
// FAKE_VERSION sets the version it reports (default 0.40.24), and
// FAKE_ENV_OUT names a file to write its environment and arguments to.
package main

import (
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	if out := os.Getenv("FAKE_ENV_OUT"); out != "" {
		wd, _ := os.Getwd()
		lines := append([]string{"ARGS=" + strings.Join(os.Args[1:], " "), "CWD=" + wd}, os.Environ()...)
		_ = os.WriteFile(out, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	}
	switch os.Getenv("FAKE_MODE") {
	case "ignore-term":
		signal.Ignore(syscall.SIGTERM)
	case "exit":
		fmt.Fprintln(os.Stderr, "Error: listen tcp: address already in use")
		os.Exit(1)
	case "slow":
		d, _ := time.ParseDuration(os.Getenv("FAKE_DELAY"))
		time.Sleep(d)
	case "no-listen":
		select {}
	}
	version := os.Getenv("FAKE_VERSION")
	if version == "" {
		version = "0.40.24"
	}
	http.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"version":%q}`, version)
	})
	fmt.Fprintln(os.Stderr, "Listening on", os.Getenv("OLLAMA_HOST"))
	if err := http.ListenAndServe(os.Getenv("OLLAMA_HOST"), nil); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
