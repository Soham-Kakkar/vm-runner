// Tests that the guest helper and the server agree on flags, and that flags
// and commands are picked out of console traffic.

package anticheat

import (
	"testing"

	"github.com/Soham-Kakkar/vm-runner/ctf"
)

func TestGuestAndServerFlagProtocol(t *testing.T) {
	seed := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	challenge := ctf.Challenge{Validator: ctf.ChallengeValidatorHMAC, QuestionNo: 1, Template: "flag{txt+<hmac>_txt}"}
	flag := RenderFlag(seed, "1", challenge.Template)
	// Known output from the pre-extraction guest helper.
	if flag != "flag{txt+8c181_txt}" {
		t.Fatalf("guest flag protocol changed: %s", flag)
	}
	if ok, err := ValidateAnswer(seed, challenge, flag); !ok || err != nil {
		t.Fatalf("server rejected guest flag: %v", err)
	}
	if ok, _ := ValidateAnswer(DeriveSeed([]byte("secret"), "other-session"), challenge, flag); ok {
		t.Fatal("accepted a flag from a different session")
	}
}

func TestFlagScannerAcrossChunks(t *testing.T) {
	var scanner FlagScanner
	if scanner.Observe("flag{abc}", "noise flag{") || !scanner.Observe("flag{abc}", "abc}\r\n") {
		t.Fatal("failed to recognize a flag split across chunks")
	}
	scanner.Observe("flag{abc}", "flag{")
	scanner.Reset()
	if scanner.Observe("flag{abc}", "abc}") {
		t.Fatal("scanner retained previous challenge output after reset")
	}
}

func TestCommandTelemetryPrefersObservedInput(t *testing.T) {
	var tracker CommandTracker
	tracker.TrackInput("\x1b[24;14R")
	tracker.TrackInput("od -An -tx1 /home/ctf/nope.txt\r")
	tracker.SetFallbackCommand("[24;14Rod -An -tx1 /home/ctf/nope.txt")
	if got := tracker.LastCommand(); got != "od -An -tx1 /home/ctf/nope.txt" {
		t.Fatalf("incorrect telemetry: %q", got)
	}
}
