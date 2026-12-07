//go:build !windows

package images

import "errors"

func Clipboard() ([]Image, error) {
	return nil, ErrNoImage
}

func ClipboardText() (string, error) {
	return "", errors.New("use the terminal paste shortcut, or attach an image file")
}
