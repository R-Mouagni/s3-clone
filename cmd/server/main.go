package main

import (
	"log/slog"
	"os"

	"github.com/s3clone/s3clone/internal/config"
	"github.com/s3clone/s3clone/internal/server"
	"github.com/s3clone/s3clone/internal/storage"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	cfg := config.Load()
	store := storage.NewLocal(cfg.DataDir)
	srv := server.New(cfg, store, log)

	log.Info("starting",
		slog.String("addr", cfg.Listen),
		slog.String("region", cfg.Region),
		slog.Bool("auth", cfg.AuthEnabled),
	)

	if err := srv.ListenAndServe(); err != nil {
		log.Error("server error", slog.Any("err", err))
		os.Exit(1)
	}
}
