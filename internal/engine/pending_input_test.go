package engine

import (
	"os"
	"os/exec"
	"reflect"
	"testing"

	"deltafx/internal/conversation"
)

func TestPendingInputCrashFixture(t *testing.T) {
	dir := os.Getenv("DFX_INPUT_CRASH_DIR")
	if dir == "" {
		t.Skip("subprocess fixture")
	}
	c, err := Open(t.Context(), "codex", dir, os.Getenv("DFX_INPUT_SESSION"), nil)
	if err != nil {
		t.Fatal(err)
	}
	// Stop precisely between committing the first message and removing its
	// pending file. The second input should survive with its picture and name.
	a, err := c.AcceptInput("committed", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.add(conversation.Message{Role: "user", InputID: a.ID, Text: a.Text}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AcceptInput("queued", []Image{{Name: "snap.png", MIME: "image/png", Data: "YQ=="}}); err != nil {
		t.Fatal(err)
	}
	b, err := c.AcceptInput("withdrawn", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ForgetInput(c.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	os.Exit(23)
}

func TestCrashRecoveryReturnsOnlyUnconsumedInput(t *testing.T) {
	dir := testWorkspace(t)
	c, err := Open(t.Context(), "codex", dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	id := c.ID
	c.Close()
	child := exec.Command(os.Args[0], "-test.run=^TestPendingInputCrashFixture$")
	child.Env = append(os.Environ(), "DFX_INPUT_CRASH_DIR="+dir, "DFX_INPUT_SESSION="+id)
	if out, err := child.CombinedOutput(); err == nil || child.ProcessState.ExitCode() != 23 {
		t.Fatalf("fixture %v: %s", err, out)
	}
	c, err = Open(t.Context(), "codex", dir, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	got, err := c.RecoverInputs()
	if err != nil || len(got) != 1 || got[0].Text != "queued" || !reflect.DeepEqual(got[0].Images, []Image{{Name: "snap.png", MIME: "image/png", Data: "YQ=="}}) {
		t.Fatalf("recovered %+v: %v", got, err)
	}
	if err := ForgetInput(id, got[0].ID); err != nil {
		t.Fatal(err)
	}
	if again, err := c.RecoverInputs(); err != nil || len(again) != 0 {
		t.Fatal(again, err)
	}
}
