package main

import (
	"bufio"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	handler "vm-runner/internal/handlers"
	"vm-runner/internal/service"
	"vm-runner/internal/storage"
)

func main() {
	loadDotEnv(".env")

	dataDir := os.Getenv("VMRUNNER_DATA_DIR")
	if dataDir == "" {
		dataDir = "./data"
	}
	_ = os.MkdirAll(filepath.Join(dataDir, "runtime"), 0o755)
	challengeStore := storage.NewFileStore(dataDir)

	flagFoundChan := make(chan service.FlagFoundEvent, 10)
	sessionManager := service.NewSessionManager(challengeStore, flagFoundChan)
	auth := handler.NewAuth(challengeStore)
	httpHandler := handler.NewHTTPHandler(challengeStore, sessionManager, auth)
	wsHandler := handler.NewWebSocketHandler(sessionManager, auth)

	go func() {
		for event := range flagFoundChan {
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
	log.Println("Starting server on :8080")
	if err := http.ListenAndServe(":8080", handler.NewRequestLimiter().Middleware(mux)); err != nil {
		log.Fatal(err)
	}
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
