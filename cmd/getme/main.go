// Command getme runs the getme list server.
//
//	getme                            serve (the default)
//	getme users                      list accounts
//	getme reset-password <username>  give an account a new temporary password
//	getme healthcheck                exit 0 if the local server is healthy (for Docker)
//	getme version                    print the version
//
// Configuration is optional: GETME_ADDR (default :8080) and GETME_DATA_DIR
// (default ./data; /data in the Docker image). Started as root, getme runs as
// the data directory's owner, or as PUID/PGID when set. Everything else is
// set in the browser.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/tylxr59/getme/internal/server"
	"github.com/tylxr59/getme/internal/store"
)

var version = "dev"

const receiptLifetime = 30 * 24 * time.Hour

func main() {
	log.SetFlags(log.LstdFlags)
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "serve", "users", "reset-password":
		if err := dropPrivileges(env("GETME_DATA_DIR", "data")); err != nil {
			fmt.Fprintln(os.Stderr, "getme:", err)
			os.Exit(1)
		}
	}
	switch cmd {
	case "serve":
		err = serve()
	case "users":
		err = listUsers()
	case "reset-password":
		err = resetPassword(os.Args[2:])
	case "healthcheck":
		err = healthcheck()
	case "version", "--version", "-v":
		fmt.Println("getme", version)
	case "help", "--help", "-h":
		fmt.Println("Usage: getme [serve | users | reset-password <username> | healthcheck | version]")
	default:
		err = fmt.Errorf("unknown command %q (try: serve, users, reset-password, healthcheck, version)", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "getme:", err)
		os.Exit(1)
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func dbPath() string { return filepath.Join(env("GETME_DATA_DIR", "data"), "getme.db") }

func serve() error {
	addr := env("GETME_ADDR", ":8080")
	st, err := store.Open(dbPath())
	if err != nil {
		return fmt.Errorf("open database %s as user %d:%d: %w\n"+
			"Make the data folder writable by that user, or set PUID and PGID to its owner", dbPath(), os.Getuid(), os.Getgid(), err)
	}
	defer st.Close()
	srv, err := server.New(st, version)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go prune(ctx, st)

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	log.Printf("getme %s listening on %s, data in %s", version, listener.Addr(), dbPath())
	if done, _ := st.Setting(ctx, store.SettingSetupComplete); done == "" {
		log.Printf("Not set up yet: open getme in a browser to finish setting it up.")
	}

	errs := make(chan error, 1)
	go func() { errs <- httpServer.Serve(listener) }()
	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
	}
	log.Printf("shutting down")
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func prune(ctx context.Context, st *store.Store) {
	for {
		if err := st.Prune(ctx, receiptLifetime); err != nil && ctx.Err() == nil {
			log.Printf("prune: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(24 * time.Hour):
		}
	}
}

func listUsers() error {
	st, err := store.Open(dbPath())
	if err != nil {
		return err
	}
	defer st.Close()
	users, err := st.Users(context.Background())
	if err != nil {
		return err
	}
	if len(users) == 0 {
		fmt.Println("No accounts: sign-in is off and anyone with the link can use the list.")
		return nil
	}
	for _, u := range users {
		role := ""
		if u.Admin {
			role = " (admin)"
		}
		fmt.Printf("%s%s\n", u.Username, role)
	}
	return nil
}

func resetPassword(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: getme reset-password <username> (see `getme users`)")
	}
	st, err := store.Open(dbPath())
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	user, err := st.UserByName(ctx, args[0])
	if err != nil {
		return fmt.Errorf("no account named %q (see `getme users`)", args[0])
	}
	password := store.TemporaryPassword()
	if err := st.SetPassword(ctx, user.ID, password); err != nil {
		return err
	}
	fmt.Printf("Temporary password for %s: %s\n", user.Username, password)
	fmt.Println("They've been signed out everywhere. Sign in with it, then change it in Settings.")
	return nil
}

func healthcheck() error {
	_, port, err := net.SplitHostPort(env("GETME_ADDR", ":8080"))
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}
