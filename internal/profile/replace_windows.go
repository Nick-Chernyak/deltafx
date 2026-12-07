package profile

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// Replace commits a completed temporary file in the same directory. On
// Windows, a scanner or another process may briefly hold the old name without
// delete sharing. Retrying the rename preserves the existing file throughout.
func Replace(staged, destination string) error {
	deadline := time.Now().Add(time.Second)
	delay := 10 * time.Millisecond
	for {
		err := os.Rename(staged, destination)
		if err == nil || (!errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED)) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(delay)
		delay = min(2*delay, 100*time.Millisecond)
	}
}
