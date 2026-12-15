package main

import (
	"context"
	"embed"
	"log"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/db/store"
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

func main() {
	ctx := context.Background()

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
	postingStore := postings.New(conn)
	checker := poller.New(conn, registry, postingStore, secretStore)

	app := application.New(application.Options{
		Name:        "Zelverra",
		Description: "Finds jobs that match your rules and gets you ready to apply",
		Services: []application.Service{
			application.NewService(services.NewSettingsService(queries)),
			application.NewService(services.NewSourceService(conn, registry, checker, secretStore)),
			application.NewService(services.NewPostingService(conn, postingStore, registry)),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})

	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:     "Zelverra",
		Width:     1280,
		Height:    800,
		MinWidth:  1024,
		MinHeight: 700,
		URL:       "/",
	})

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
