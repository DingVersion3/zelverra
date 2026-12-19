// Package e2e holds the local model's end-to-end test: on this computer it
// installs Zelverra's private Ollama from the real pinned release, pulls a
// small model, reads one made-up posting through the app's extraction code,
// then deletes the model and removes Ollama, checking that nothing is left
// running or written outside the data folder.
//
// The test downloads about 3 GB, so it runs only with the localmodel_e2e
// build tag:
//
//	go test -tags localmodel_e2e -run TestLocalModel -v -timeout 40m ./internal/localmodel/e2e
//
// Environment (all optional):
//
//	ZELVERRA_E2E_DIR             parent folder for the test's temporary folders
//	ZELVERRA_E2E_DOWNLOAD_CACHE  keeps the verified Ollama download between runs
//	ZELVERRA_E2E_MODEL_CACHE     keeps the pulled model between runs
//	ZELVERRA_E2E_MODEL           the model to pull (default qwen3.5:0.8b)
//	ZELVERRA_E2E_EXTRACT_RUNS    how many times to read the posting (default 1)
//
// CI runs it on Linux, Windows and macOS: .github/workflows/localmodel.yml.
package e2e
