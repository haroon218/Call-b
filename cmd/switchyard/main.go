// Command switchyard runs the server: "serve" (default), "migrate", "seed" (demo data) and "super" (add a platform admin).
package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/haroon218/call-b/internal/api"
	"github.com/haroon218/call-b/internal/config"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hub"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/haroon218/call-b/internal/provision"
	"github.com/haroon218/call-b/internal/secure"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	if cmd == "migrate" {
		if err = db.Migrate(ctx, cfg.OwnerDB, cfg.AppDB, cfg.SysDB, cfg.AstDB); err == nil {
			err = provision.Static(ctx, cfg.OwnerDB, cfg)
		}
	} else {
		err = withDB(ctx, cfg, cmd)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func withDB(ctx context.Context, cfg *config.Config, cmd string) error {
	d, err := db.Open(ctx, cfg.AppDB, cfg.SysDB)
	if err != nil {
		return err
	}
	box, err := secure.NewBox(cfg.SecretKey)
	if err != nil {
		return err
	}
	switch cmd {
	case "seed":
		pw := os.Getenv("SEED_PASSWORD")
		if pw == "" {
			return errors.New("set SEED_PASSWORD: the demo accounts get this password")
		}
		return api.Seed(ctx, cfg, d, box, pw)
	case "super":
		if len(os.Args) != 4 {
			return errors.New("usage: ADMIN_PASSWORD=... switchyard super <name> <email>")
		}
		return api.CreateSuper(ctx, d, os.Args[2], os.Args[3], os.Getenv("ADMIN_PASSWORD"))
	case "unlock":
		return api.Unlock(ctx, d, os.Args[2:])
	case "serve":
	default:
		return fmt.Errorf("unknown command %q: use serve, migrate, seed, super or unlock", cmd)
	}
	h := hub.New()
	srv := api.New(cfg, d, box, h)
	eng := pbx.New(cfg, d, h, box)
	srv.PBX = eng
	eng.SetGreeting = srv.SetGreeting
	eng.OnDesk = func(c int64) { h.ToPerm(c, "", "changed", map[string]any{"res": "desk_phones"}) }
	eng.Emit, eng.SendTemplate, eng.HTTP, eng.OrderNote, eng.OnOrder = srv.Emit, srv.SendTemplate, srv.Out.Do, srv.OrderNote, func(o int64, by string) { srv.OrderDecided(o, by) }
	h.OnNotice, eng.Reach, eng.Ring = srv.OnNotice, srv.Reach, srv.Ring
	h.OnUser, eng.WAArrived, eng.WAEnded = eng.OnlineChanged, srv.WAArrived, srv.WAEnded
	eng.VideoEnded, eng.VideoHeard = srv.VideoEnded, srv.VideoHeard
	eng.FaxCame, eng.FaxSent = srv.FaxCame, srv.FaxSent
	eng.WebArrived, eng.WebEnded = srv.WebArrived, srv.WebEnded
	eng.Office = srv
	eng.AIReady, eng.AIRoom, eng.AI = srv.AIReady, srv.AIRoom, srv.AICall
	if err = eng.Start(ctx); err != nil {
		return err
	}
	srv.Start(ctx)
	hs := &http.Server{Addr: cfg.Addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		defer safe.Catch()
		<-ctx.Done()
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		hs.Shutdown(c)
	}()
	slog.Info("Switchyard is running", "addr", cfg.Addr)
	if err = hs.ListenAndServe(); errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
