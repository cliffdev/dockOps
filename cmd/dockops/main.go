package main

import (
	"log"
	"os"

	"github.com/cliffdev/dockops/internal/config"
	"github.com/cliffdev/dockops/internal/server"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	srv, err := server.New(cfg)
	if err != nil {
		log.Fatalf("server: %v", err)
	}

	if err := srv.Run(); err != nil {
		log.Fatalf("server: %v", err)
	}
	os.Exit(0)
}
