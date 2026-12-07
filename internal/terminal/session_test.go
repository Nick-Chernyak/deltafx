package terminal

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPersistentPipeAndConsole(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	var group Set
	t.Cleanup(group.Close)
	pipe, err := group.Run(ctx, t.TempDir(), "Start-Sleep -Milliseconds 250; Write-Output 'job-result'", false, false, 0, 10*time.Second)
	if err != nil || pipe.Done {
		t.Fatalf("start: %+v %v", pipe, err)
	}
	out, err := group.Interact(ctx, pipe.ID, "", 5*time.Second)
	if err != nil || !out.Done || !strings.Contains(out.Output, "job-result") {
		t.Fatalf("poll: %+v %v", out, err)
	}
	console, err := group.Run(ctx, t.TempDir(), "", true, false, 100*time.Millisecond, 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// The marker is computed by PowerShell, so input echo cannot satisfy the test.
	_, err = group.Interact(ctx, console.ID, "$dfxValue=407\n", 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	r, err := group.Interact(ctx, console.ID, "Write-Output ('retained-' + ($dfxValue+23))\n", 350*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	text := r.Output
	for !strings.Contains(text, "retained-430") && ctx.Err() == nil && !r.Done {
		r, err = group.Interact(ctx, console.ID, "", 100*time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		text += r.Output
	}
	if !strings.Contains(text, "retained-430") {
		t.Fatalf("no persistent shell response: %q", text)
	}
	r, err = group.Stop(ctx, console.ID)
	if err != nil || !r.Done {
		t.Fatalf("stop: %+v %v", r, err)
	}
	if len(group.List()) != 0 {
		t.Fatal("shell remained registered after exit")
	}
}
