package mcp

import (
	"errors"
	"net/url"

	"golang.org/x/sys/windows"
)

// OpenBrowser handles only HTTP(S) addresses reported during MCP OAuth.
func OpenBrowser(address string) error {
	u, err := url.ParseRequestURI(address)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("the server has not supplied a browser address")
	}
	target, err := windows.UTF16PtrFromString(u.String())
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, nil, target, nil, nil, windows.SW_SHOWNORMAL)
}
