// Command embedded shows how to use the engine without the bundled web
// app, with the VM console in your terminal.
package main

import (
	"bufio"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/engine"
	"github.com/Soham-Kakkar/vm-runner/storage"
)

func main() {
	if err := run(); err != nil {
		log.Printf("embedded example: %v", err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) != 2 {
		return fmt.Errorf("usage: go run ./examples/embedded /path/to/prepared.qcow2")
	}

	image, err := filepath.Abs(os.Args[1])

	if err != nil {
		return err
	}

	data, err := os.MkdirTemp("", "vmrunner-embedded-*")

	if err != nil {
		return err
	}

	defer os.RemoveAll(data)
	store, err := storage.Open(data)

	if err != nil {
		return err
	}

	defer store.Close()
	challenge := ctf.Challenge{ID: "example-question", CTFID: "example", Title: "Read the flag", QuestionNo: 1,
		Validator: ctf.ChallengeValidatorHMAC, Template: "flag{txt+<hmac>_txt}"}

	if err := store.CreateCTF(ctf.CTF{ID: "example", Visibility: ctf.CTFVisibilityPublic, Status: ctf.CTFStatusPublished,
		VMConfig:   ctf.VMConfig{ImagePath: image, ImageFormat: "qcow2", MemoryMB: 1024, CPUs: 1, Architecture: "x86_64", DisplayType: "terminal"},
		Challenges: []ctf.Challenge{challenge}}); err != nil {
		return err
	}

	manager, err := engine.New(store, engine.Config{Secret: []byte(os.Getenv("VMRUNNER_SECRET")), RuntimeDir: store.RuntimePath()})

	if err != nil {
		return err
	}

	defer manager.Close()
	// In a real application this identity comes from the caller's authentication.
	session, err := manager.StartSession(challenge.ID, "example-user")

	if err != nil {
		return err
	}

	events := make(chan engine.Event, 256)

	if err := manager.RegisterOutput(session.ID, events); err != nil {
		return err
	}

	defer manager.UnregisterOutput(session.ID, events)
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(interrupt)
	lines := make(chan string)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			lines <- scanner.Text() + "\r"
		}
	}()
	fmt.Println("Log in to the guest and read /home/ctf/nope.txt (Alpine) or /var/lib/vmrunner/challenges/nope.txt (systemd). Press Ctrl+C to exit.")

	for {
		select {
		case <-interrupt:
			return nil
		case line, ok := <-lines:
			if !ok {
				return nil
			}
			if err := manager.HandleVMInput(session.ID, line); err != nil {
				return err
			}
		case event := <-events:
			switch event.Type {
			case "vm_output":
				fmt.Print(event.Payload)
			case "flag_found":
				fmt.Println("\nQuestion solved.")
				return nil
			case "error":
				return fmt.Errorf("VM: %v", event.Payload)
			}
		}
	}
}
