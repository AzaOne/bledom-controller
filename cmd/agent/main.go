// Package main is the entry point for the BLEDOM Controller Agent.
package main

import (
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"bledom-controller/internal/agent"
	"bledom-controller/internal/config"
	"bledom-controller/internal/version"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(version.String())
		return
	}
	log.Printf("[Main] Starting BLEDOM Controller (%s)", version.String())

	configPath := "./config.json"
	cfg, err := config.Load(configPath)
	if err != nil {
		log.Fatalf("[Main] FATAL: Failed to load configuration: %v", err)
	}

	log.Printf("[Main] Configuration loaded successfully (Port=%s, WebDir=%s)",
		cfg.Server.Port,
		cfg.Server.WebFilesDir,
	)

	a, err := agent.NewAgent(cfg)
	if err != nil {
		log.Fatalf("[Main] FATAL: Failed to initialize agent: %v", err)
	}

	// Start the agent orchestration in a separate goroutine
	go a.Run()

	// Wait for termination signals for a graceful shutdown
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("[Main] Shutdown signal received, stopping agent...")
	a.Shutdown()
	log.Println("[Main] Graceful shutdown complete.")
}
