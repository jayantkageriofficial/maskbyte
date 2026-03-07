package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"go_clok/internal/config"
	"go_clok/internal/proxy"
	"go_clok/internal/store"
)

func main() {
	configPath := flag.String("config", "config.yaml", "path to config file")
	flag.Parse()

	log.SetOutput(os.Stdout)
	log.SetFlags(log.Ldate | log.Ltime | log.Lmsgprefix)

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("failed to load config %q: %v", *configPath, err)
	}

	redisStore, err := store.NewRedisClient(cfg.Redis)
	if err != nil {
		log.Fatalf("failed to connect to Redis (%s): %v", cfg.Redis.Addr, err)
	}
	defer redisStore.Close()

	log.Printf("Redis connected: %s", cfg.Redis.Addr)

	srv, err := proxy.NewServer(cfg, redisStore)
	if err != nil {
		log.Fatalf("failed to create firewall server: %v", err)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	log.Printf("Go-Clok Firewall starting — %d listener(s) configured", len(cfg.Listeners))

	if err := srv.Start(ctx); err != nil {
		log.Fatalf("firewall error: %v", err)
	}

	log.Println("Firewall stopped.")
}
