// Command server runs the VM Runner web app: it opens the data directory,
// starts the session manager and serves the API, consoles and web UI.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Soham-Kakkar/vm-runner/engine"
	handler "github.com/Soham-Kakkar/vm-runner/internal/handlers"
	"github.com/Soham-Kakkar/vm-runner/internal/service"
	"github.com/Soham-Kakkar/vm-runner/storage"
	"github.com/Soham-Kakkar/vm-runner/vm"
)

func main() {
	loadDotEnv(".env")

	if err := vm.CheckKVM(); err != nil {
		log.Fatalf("KVM is required: %v", err)
	}

	dataDir := os.Getenv("VMRUNNER_DATA_DIR")

	if dataDir == "" {
		dataDir = "./data"
	}

	store, err := storage.Open(dataDir)

	if err != nil {
		log.Fatalf("unable to open data directory %s: %v", dataDir, err)
	}

	defer store.Close()

	solveEvents := make(chan engine.FlagFoundEvent, 10)
	sessionManager, err := service.NewSessionManager(store, solveEvents)

	if err != nil {
		log.Printf("unable to initialize session manager: %v", err)
		return
	}

	auth := handler.NewAuth(store)
	httpHandler := handler.NewHTTPHandler(store, sessionManager, auth)
	wsHandler := handler.NewWebSocketHandler(sessionManager, auth)

	go func() {
		for event := range solveEvents {
			log.Printf("submission event received: session=%s challenge=%s", event.SessionID, event.QuestionID)
		}
	}()

	mux := http.NewServeMux()
	httpHandler.RegisterRoutes(mux)
	mux.HandleFunc("/ws/", wsHandler.ServeWS)
	mux.HandleFunc("/ws/session/", wsHandler.ServeWS)
	mux.HandleFunc("/vnc/", wsHandler.ServeVNC)
	mux.HandleFunc("/vnc/session/", wsHandler.ServeVNC)

	fs := http.FileServer(http.Dir("./web"))
	mux.Handle("/", fs)
	server := handler.NewHTTPServer(":8080", handler.NewRequestLimiter().Middleware(mux))
	signals, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	shutdownDone := make(chan struct{})
	go func() {
		<-signals.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			log.Printf("HTTP shutdown: %v", err)
		}
		sessionManager.Close()
		close(shutdownDone)
	}()
	log.Println("Starting server on :8080")

	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("HTTP server stopped: %v", err)
		sessionManager.Close()
		return
	}

	<-shutdownDone
}

func loadDotEnv(path string) {
	file, err := os.Open(path)

	if err != nil {
		return
	}

	defer file.Close()

	scanner := bufio.NewScanner(file)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if key == "" {
			continue
		}
		if len(value) >= 2 {
			if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
				value = value[1 : len(value)-1]
			}
		}
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, value)
		}
	}

	if err := scanner.Err(); err != nil {
		fmt.Printf("warning: failed to read %s: %v\n", path, err)
	}
}
