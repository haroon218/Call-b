package main

import (
	"context"
	"log"
	"os"

	"github.com/haroon218/call-b/internal/config"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/provision"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "migrate":
		if err = db.Migrate(ctx, cfg.OwnerDB, cfg.AppDB, cfg.SysDB, cfg.AstDB); err == nil {
			err = provision.Static(ctx, cfg.OwnerDB, cfg)
		}
	}
	if err != nil {
		log.Fatal(err)
	}
}
