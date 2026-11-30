package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/alcorops/alcorops/internal/server/api"
	"github.com/alcorops/alcorops/internal/server/hub"
	"github.com/alcorops/alcorops/internal/server/service"
	"github.com/alcorops/alcorops/internal/server/store"
	"github.com/alcorops/alcorops/internal/shared/version"
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	listenAddr := flag.String("listen", envOr("ALCOROPS_LISTEN_ADDR", ":8080"), "HTTP listen address")
	dbPath := flag.String("db", envOr("ALCOROPS_DB_PATH", "./data/alcorops.db"), "SQLite database file path")
	jwtSecret := flag.String("jwt-secret", envOr("ALCOROPS_JWT_SECRET", ""), "JWT HS256 signing secret")
	adminUser := flag.String("admin-user", envOr("ALCOROPS_ADMIN_USER", "admin"), "Initial admin username")
	adminPass := flag.String("admin-pass", envOr("ALCOROPS_ADMIN_PASS", ""), "Initial admin password")
	agentBinary := flag.String("agent-binary", envOr("ALCOROPS_AGENT_BINARY", "/usr/local/share/alcorops/alcorops-agent"), "Path or prefix for offline alcorops-agent binaries (-linux-amd64 / -linux-arm64 auto-resolved during SSH+SFTP bootstrap)")
	sshKeyFile := flag.String("ssh-key-file", envOr("ALCOROPS_SSH_KEY_FILE", ""), "Read-only private key file for the control plane to log in to nodes")
	jumpSSHKeyFile := flag.String("jump-ssh-key-file", envOr("ALCOROPS_JUMP_SSH_KEY_FILE", ""), "Read-only private key file for a separate SSH jump host login")
	secretKey := flag.String("secret-key", envOr("ALCOROPS_SECRET_KEY", ""), "Key for encrypting saved node SSH passwords (defaults to <db dir>/secret.key)")
	flag.Parse()

	if *jwtSecret == "" {
		tok, err := store.GenerateToken()
		if err != nil {
			log.Fatalf("generate jwt secret: %v", err)
		}
		*jwtSecret = tok
		log.Println("WARN: ALCOROPS_JWT_SECRET not set; using ephemeral random secret (tokens reset on restart)")
	}

	st, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("open sqlite store %s: %v", *dbPath, err)
	}
	defer st.Close()
	_ = st.FailStaleTasks()
	_ = st.FailStaleBenchRuns()

	initPass := *adminPass
	generatedPass := false
	if initPass == "" {
		tok, err := store.GenerateToken()
		if err != nil {
			log.Fatalf("generate admin password: %v", err)
		}
		initPass = tok[:16]
		generatedPass = true
	}
	var passFile *initialPasswordFile
	if generatedPass {
		passFile, err = stageInitialPassword(filepath.Dir(*dbPath), initPass)
		if err != nil {
			log.Fatalf("stage initial admin password: %v", err)
		}
	}
	created, err := st.EnsureAdminUser(*adminUser, initPass)
	if err != nil {
		passFile.discard()
		log.Fatalf("bootstrap admin user: %v", err)
	}
	if !created {
		passFile.discard()
	} else if generatedPass {
		if err := passFile.commit(); err != nil {
			log.Fatalf("save initial admin password: %v", err)
		}
		log.Printf("Bootstrapped initial admin user %q; generated password saved to %s (owner-only; change it after first login, then delete the file)", *adminUser, passFile.path)
	} else {
		log.Printf("Bootstrapped initial admin user %q from ALCOROPS_ADMIN_PASS", *adminUser)
	}

	h := hub.New()
	svc := service.New(st, h)
	svc.AgentBinaryPath = *agentBinary
	svc.SSHKeyFile = *sshKeyFile
	svc.JumpSSHKeyFile = *jumpSSHKeyFile
	if err := svc.InitCredentials(filepath.Dir(*dbPath), *secretKey); err != nil {
		log.Fatalf("init node credentials: %v", err)
	}
	auth := api.NewAuthManager(*jwtSecret, 24*time.Hour, st)
	router := api.NewRouter(svc, auth)

	srv := &http.Server{
		Addr:              *listenAddr,
		Handler:           router,
		ReadHeaderTimeout: 15 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("alcorops-server %s listening on %s (db=%s)", version.Version, *listenAddr, *dbPath)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("alcorops-server shutting down...")
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutCtx)
}
