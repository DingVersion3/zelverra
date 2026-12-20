package main

import (
	"context"
	"embed"
	"log"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/desktop"
	"github.com/DingVersion3/zelverra/internal/evals"
	"github.com/DingVersion3/zelverra/internal/extract"
	"github.com/DingVersion3/zelverra/internal/paths"
	"github.com/DingVersion3/zelverra/internal/poller"
	"github.com/DingVersion3/zelverra/internal/postings"
	"github.com/DingVersion3/zelverra/internal/secrets"
	"github.com/DingVersion3/zelverra/internal/services"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// The built frontend is embedded into the binary.
//
//go:embed all:frontend/dist
var assets embed.FS

// Events the backend sends the frontend. Registering them here gives the
// frontend typed event data in the generated bindings.
func init() {
	application.RegisterEvent[services.SourceHealthEvent](services.EventSourceHealth)
	application.RegisterEvent[services.NewPostingsEvent](services.EventNewPostings)
	application.RegisterEvent[services.SourceCheckedEvent](services.EventSourceChecked)
	application.RegisterEvent[services.SlotChangedEvent](services.EventSlotChanged)
	application.RegisterEvent[services.FactsReadyEvent](services.EventFactsReady)
	application.RegisterEvent[services.ImportReadingEvent](services.EventImportReading)
	application.RegisterEvent[services.LocalModelView](services.EventLocalModel)
	application.RegisterEvent[services.AlertsView](services.EventAlerts)
}

// emit sends an event to the frontend once the app is running.
func emit(name string, data any) {
	if app := application.Get(); app != nil {
		app.Event.Emit(name, data)
	}
}

func main() {
	// ctx ends when the app quits, which cancels the background loops and
	// every request they have in flight.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dataDir, err := paths.DataDir()
	if err != nil {
		log.Fatal(err)
	}
	conn, err := db.Open(ctx, paths.DatabaseFile(dataDir))
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	queries := store.New(conn)

	secretStore, err := secrets.Open(queries, paths.FallbackKeyFile(dataDir))
	if err != nil {
		log.Fatal(err)
	}
	if secretStore.Backend() == secrets.BackendDatabase {
		log.Print("no OS credential store found; secrets will be kept encrypted in the database")
	}

	registry := sources.NewRegistry(sources.NewClient())
	// A "Remove all my data" that emptied the database but could not
	// delete every saved key (or was cut short) finishes now, before
	// anything reads the keys.
	if err := services.FinishRemoveAllData(ctx, conn, secretStore, registry); err != nil {
		log.Print(err)
	}
	postingStore := postings.New(conn)
	checker := poller.New(conn, registry, postingStore, secretStore)

	// AI extraction reads the facts of postings the rules let through. It
	// wakes whenever postings are stored (by the poller or a pasted link)
	// or the rules re-run, and every few minutes.
	// The AI router picks the first slot, in the user's order, that has
	// passed the check set and is not cooling down.
	aiHTTP := ai.NewHTTPClient()
	aiRouter := ai.NewRouter(conn, secretStore, func(c ai.SlotConfig) (ai.Provider, error) {
		return ai.NewProvider(c, aiHTTP)
	})
	extractor := extract.NewWorker(conn, aiRouter, postingStore.Rejudge)
	// Ghost scoring runs after the same changes, at start, and hourly.
	scorer := services.NewGhostScorer(conn)
	// Email alerts look for postings to send once their facts are read
	// (the instant alert needs the skills) and after postings or rules
	// change, and send the daily digest. Ghost scores are brought up to
	// date before an instant alert goes out.
	alerts := services.NewAlertService(conn, secretStore, emit)
	alerts.Rescore = scorer.Recompute
	extractor.OnFacts = func(n int) {
		emit(services.EventFactsReady, services.FactsReadyEvent{Count: n})
		services.WakeAlerts(alerts)
	}
	postingStore.OnChange = func() { extractor.Wake(); scorer.Wake(); services.WakeAlerts(alerts) }
	// Private feed tokens saved in plain text by an older version move
	// into the credential store before anything reads the settings.
	if n, err := checker.MovePrivateParts(ctx); err != nil {
		log.Printf("move private feed tokens to the credential store: %v", err)
	} else if n > 0 {
		log.Printf("moved the private part of %d feed addresses to the credential store", n)
	}

	// A slot is used only once it passes the built-in check set.
	routerService := services.NewRouterService(conn, secretStore, emit, aiRouter, evals.CheckSetChecker{})
	routerService.Waiting = extractor.Waiting
	routerService.SlotReady = extractor.Wake

	// The local model: the user's own Ollama when it runs, otherwise, with
	// approval, Zelverra's private copy in the data folder, run only while
	// Zelverra runs. It fills one managed slot, first in the router.
	localModel, err := services.NewLocalModelService(ctx, conn, routerService, emit, dataDir)
	if err != nil {
		log.Fatal(err)
	}
	// Its slot is a port on 127.0.0.1 that any program here could listen
	// on while Zelverra's Ollama isn't: the router (and the resume reader,
	// through AppPersonalDeps) uses the slot only while the local model's
	// Ollama is confirmed running at its address. Set before anything
	// starts: until ResumeLocalModel confirms it, the slot is not used.
	aiRouter.SetManagedLive(services.LocalModelLive(localModel))

	// Personal data is sealed with a key kept in the credential store; if
	// the key is missing or different, the data opens locked rather than
	// stopping the app. It goes to an AI model only when the user has a
	// resume read: a local model, or a cloud model they opted in to.
	var app *application.App
	pickFiles := func(context.Context) ([]string, error) {
		return app.Dialog.OpenFile().
			SetTitle("Import a resume or cover letter").
			CanChooseFiles(true).
			AddFilter("Resumes and cover letters", "*.pdf;*.docx;*.txt;*.md;*.markdown").
			PromptForMultipleSelection()
	}
	personal, err := services.OpenPersonalStore(ctx, conn, secretStore, services.AppPersonalDeps(aiRouter, pickFiles), emit)
	if err != nil {
		log.Fatal(err)
	}
	aiRouter.SetCloudConsent(personal.ConsentFor)
	factBank, importer, consent, copyPanel := services.NewPersonalServicesWith(personal)
	review := services.NewReviewService(conn, postingStore)

	// Check sources in the background until the app quits. First re-run the
	// rules over every stored posting: an update may have changed the rules
	// code or the big-company list, and postings stored by an older version
	// would otherwise keep their old verdicts until a rule changes.
	// "Remove all my data" stops these loops and starts them again.
	var refiltered atomic.Bool
	background := services.NewBackground(ctx, func(ctx context.Context) {
		if !refiltered.Swap(true) {
			if _, err := postingStore.Refilter(ctx); err != nil && ctx.Err() == nil {
				log.Printf("re-run rules at start: %v", err)
			}
		}
		var wg sync.WaitGroup
		wg.Go(func() { extractor.Run(ctx) })
		wg.Go(func() { scorer.Run(ctx) })
		wg.Go(func() { services.RunAlerts(ctx, alerts) })
		checker.Run(ctx)
		wg.Wait()
	})

	sourceService := services.NewSourceService(conn, registry, checker, secretStore, emit)
	firstRun := services.NewFirstRunService(conn)

	// "Remove all my data" holds these in this order (and releases them in
	// reverse): the loops first, since extraction can start a check-set
	// run and a resume reading can too, so both must end before the router
	// is held. Source edits only wake the poller, so they can be held
	// anywhere; the router's own hook waits for slot edits.
	settings := services.NewSettingsService(conn, secretStore, registry,
		background.EraseHook(),
		// Before the router: an install may be saving its slot.
		services.LocalModelEraseHook(localModel),
		services.PollerEraseHook(checker),
		services.SourceEraseHook(sourceService),
		services.PersonalEraseHook(personal),
		services.RouterEraseHook(routerService, aiRouter),
		services.ExtractionEraseHook(extractor),
		// After the loops: waits for a test email being sent.
		services.AlertsEraseHook(alerts),
		// Last: its Reset saves a fresh first-run start once the data is
		// gone.
		services.FirstRunEraseHook(firstRun),
	)

	settings.Rescore = scorer.Wake
	tracker := services.NewTrackerService(conn, postingStore)
	tracker.Rescore = scorer.Wake

	// Quitting (closing the window, or a signal) stops the app's work and
	// waits for it only so long: nothing may keep Zelverra running once
	// its window is gone. Wails runs this on the UI thread as the quit
	// starts, before it shuts the services down; main runs it again once
	// Run returns, in case Run ended without it.
	var quitOnce sync.Once
	stopWork := func() {
		quitOnce.Do(func() {
			desktop.Watchdog(desktop.ExitTimeout, nil)
			cancel()
			desktop.Stop(desktop.QuitTimeout,
				desktop.Step{Name: "background work (source checks, AI reading of postings, email alerts)", Stop: func() { background.Stop() }},
				// Holding the poller stops "Check now" polls too, and is
				// never released: no poll starts while the app quits.
				desktop.Step{Name: "source checks", Stop: func() { checker.Hold() }},
				desktop.Step{Name: "resume reading", Stop: personal.StopReading},
				// Wails calls this again as it shuts the services down;
				// here it also runs if Run ended without that.
				desktop.Step{Name: "local model", Stop: func() { _ = localModel.ServiceShutdown() }},
			)
		})
	}

	app = application.New(application.Options{
		Name:        "Zelverra",
		Description: "Finds jobs that match your rules and gets you ready to apply",
		Services: []application.Service{
			application.NewService(settings),
			application.NewService(sourceService),
			application.NewService(services.NewPostingService(conn, postingStore, registry, extractor)),
			application.NewService(routerService),
			application.NewService(services.NewRulesService(conn, postingStore)),
			application.NewService(services.NewCompanyService(conn, postingStore)),
			application.NewService(services.NewSystemService()),
			application.NewService(review),
			application.NewService(tracker),
			application.NewService(services.NewHomeService(conn, review.CountQuestions, aiRouter.Now)),
			application.NewService(services.NewGhostService(conn, postingStore, scorer)),
			application.NewService(factBank),
			application.NewService(importer),
			application.NewService(consent),
			application.NewService(copyPanel),
			application.NewService(localModel),
			application.NewService(alerts),
			application.NewService(firstRun),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		// Info, never Debug: at Debug, Wails logs every bound call's
		// arguments, API keys included.
		LogLevel:   slog.LevelInfo,
		OnShutdown: stopWork,
		// Closing the last window quits the app on every platform, tray
		// icon or not. (Linux and Windows quit on the last window closing
		// unless told not to.)
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})

	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:     "Zelverra",
		Width:     1280,
		Height:    800,
		MinWidth:  1024,
		MinHeight: 700,
		URL:       "/",
		// The webview's own menu offers "Open link in new window", which
		// would load untrusted job pages inside the app.
		DefaultContextMenuDisabled: true,
		// Minimise, maximise and close, as in any desktop app. These are
		// the defaults, spelled out; on Linux, GTK draws the buttons, and
		// showWindowButtons asks it for all three.
		MinimiseButtonState: application.ButtonEnabled,
		MaximiseButtonState: application.ButtonEnabled,
		CloseButtonState:    application.ButtonEnabled,
	})
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		application.InvokeSync(showWindowButtons)
	})

	startTray(ctx, app, window, sourceService)
	background.Start()
	services.ResumeLocalModel(localModel)

	err = app.Run()
	stopWork()
	if err != nil {
		log.Fatal(err)
	}
}
