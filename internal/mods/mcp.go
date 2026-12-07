package mods

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

type OAuth struct {
	Resource     string   `json:"resource"`
	Issuer       string   `json:"issuer"`
	ClientID     string   `json:"client_id"`
	SecretEnv    string   `json:"client_secret_env"`
	MetadataURL  string   `json:"client_metadata_url"`
	Scopes       []string `json:"scopes"`
	CallbackPort uint16   `json:"callback_port"`
}
type Server struct {
	Type        string            `json:"type"`
	Command     json.RawMessage   `json:"command"`
	Args        []string          `json:"args"`
	URL         string            `json:"url"`
	Env         map[string]string `json:"env"`
	Environment map[string]string `json:"environment"`
	Headers     map[string]string `json:"headers"`
	HeaderEnv   map[string]string `json:"header_env"`
	Bearer      string            `json:"bearer_token_env"`
	Enabled     *bool             `json:"enabled"`
	Shared      *bool             `json:"shared"`
	Required    bool              `json:"required"`
	Startup     *uint32           `json:"startup_timeout_ms"`
	Timeout     *uint32           `json:"operation_timeout_ms"`
	Restart     *uint8            `json:"restart_limit"`
	OAuth       *OAuth            `json:"oauth"`
	Program     string            `json:"-"`
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]*$`)

func DecodeServer(raw json.RawMessage) (Server, error) {
	var s Server
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, err
	}
	if s.Environment != nil {
		s.Env = s.Environment
	}
	if s.Startup != nil && *s.Startup == 0 || s.Timeout != nil && *s.Timeout == 0 {
		return s, errors.New("timeout must be positive")
	}
	if o := s.OAuth; o != nil {
		if o.SecretEnv != "" && (o.ClientID == "" || !envName.MatchString(o.SecretEnv)) {
			return s, errors.New("OAuth client_secret_env needs a client_id and a valid environment name")
		}
	}
	switch s.Type {
	case "", "local", "stdio":
		s.Type = "stdio"
		if s.URL != "" {
			return s, errors.New("set type to http or sse for a remote MCP server")
		}
		var cmd string
		if err := json.Unmarshal(s.Command, &cmd); err != nil {
			var argv []string
			if err = json.Unmarshal(s.Command, &argv); err != nil || len(argv) == 0 {
				return s, errors.New("expected a command or argv list")
			}
			cmd = argv[0]
			s.Args = argv[1:]
		}
		if strings.TrimSpace(cmd) == "" || unsafeText(cmd) {
			return s, errors.New("invalid MCP program")
		}
		s.Program = cmd
	case "http", "sse", "streamable-http":
		if s.Type == "streamable-http" {
			s.Type = "http"
		}
		u, err := url.ParseRequestURI(s.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return s, errors.New("invalid remote MCP URL")
		}
		for k := range s.Headers {
			if strings.EqualFold(k, "authorization") {
				return s, errors.New("use bearer_token_env instead of embedding Authorization")
			}
		}
		for k, v := range s.HeaderEnv {
			if strings.EqualFold(k, "authorization") || !envName.MatchString(v) {
				return s, errors.New("invalid header_env entry")
			}
		}
		if s.Bearer != "" && !envName.MatchString(s.Bearer) {
			return s, errors.New("invalid bearer_token_env")
		}
	default:
		return s, fmt.Errorf("unknown MCP transport %q", s.Type)
	}
	return s, nil
}
