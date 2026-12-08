package mcp

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"deltafx/internal/winsecret"

	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

type loginData struct {
	Config oauth2.Config
	Token  oauth2.Token
}

func (s scope) tokenFile(e entry) string {
	key := e.Source + "\x00" + e.Name + "\x00" + e.Fingerprint
	if e.Source == "project" {
		key += "\x00" + strings.ToLower(s.workspace)
	}
	return filepath.Join(s.profile, "mcp-logins", fmt.Sprintf("%x.json", sha256.Sum256([]byte(key))))
}
func seal(b []byte, encrypt bool) ([]byte, error) { return winsecret.Seal(b, encrypt) }
func sealed(v loginData) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return seal(b, true)
}
func loadToken(path string) (*loginData, error) {
	var cipher []byte
	if err := readJSON(path, &cipher); err != nil || len(cipher) == 0 {
		return nil, err
	}
	raw, err := seal(cipher, false)
	if err != nil {
		return nil, err
	}
	var data loginData
	if err = json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	return &data, nil
}
func authHeader(s scope, e entry, header http.Header) error {
	if header.Get("Authorization") != "" {
		return nil
	}
	path := s.tokenFile(e)
	data, err := loadToken(path)
	if err != nil || data == nil {
		return err
	}
	if !data.Token.Valid() {
		err = mutate(path, func() (any, error) {
			var err error
			data, err = loadToken(path)
			if err != nil {
				return nil, err
			}
			if data == nil {
				return nil, errors.New("MCP login was removed")
			}
			if !data.Token.Valid() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				t, err := data.Config.TokenSource(ctx, &data.Token).Token()
				if err != nil {
					return nil, errors.New("MCP login expired; sign in again")
				}
				data.Token = *t
			}
			return sealed(*data)
		})
		if err != nil {
			return err
		}
	}
	header.Set("Authorization", data.Token.Type()+" "+data.Token.AccessToken)
	return nil
}
func oauthLogin(ctx context.Context, s scope, e entry, w io.Writer) error {
	if e.Config.URL == "" || e.Status != "configured" {
		return errors.New("choose an approved HTTP server")
	}
	cfg, err := e.modConfig()
	if err != nil {
		return err
	}
	port := uint16(0)
	if o := e.mod.OAuth; o != nil {
		port = o.CallbackPort
		if len(o.Scopes) > 0 || (o.Resource != "" && o.Resource != cfg.URL) || (o.Issuer != "" && o.ClientID == "") {
			return errors.New("this OAuth configuration requires explicit scopes, a resource override or a standalone issuer that the native MCP client cannot enforce")
		}
	}
	if e.Transport == "sse" {
		return errors.New("interactive OAuth requires streamable HTTP; SSE accepts a configured bearer token")
	}
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	callback := "http://" + listener.Addr().String() + "/callback"
	results := make(chan *auth.AuthorizationResult, 1)
	deliver := func(v url.Values) bool {
		if v.Get("code") == "" || v.Get("state") == "" {
			return false
		}
		select {
		case results <- &auth.AuthorizationResult{Code: v.Get("code"), State: v.Get("state"), Iss: v.Get("iss")}:
		default:
		}
		return true
	}
	server := &http.Server{ReadHeaderTimeout: 4 * time.Second, MaxHeaderBytes: 32768, Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/callback" || r.Host != listener.Addr().String() || !deliver(r.URL.Query()) {
			http.Error(rw, "Invalid callback", 400)
			return
		}
		_, _ = fmt.Fprintln(rw, "Return to DeltaFX.")
	})}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	handlerConfig := &auth.AuthorizationCodeHandlerConfig{
		RedirectURL: callback, RequestRefreshToken: true,
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			RedirectURIs: []string{callback}, ClientName: "DeltaFX", TokenEndpointAuthMethod: "none", GrantTypes: []string{"authorization_code", "refresh_token"},
		}},
		AuthorizationCodeFetcher: func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			_, _ = fmt.Fprintln(w, "Open this address in your browser:\n"+args.URL)
			go func() {
				scan := bufio.NewScanner(os.Stdin)
				for scan.Scan() {
					u, err := url.Parse(strings.TrimSpace(scan.Text()))
					if err == nil && u.Scheme+"://"+u.Host+u.Path == callback && deliver(u.Query()) {
						return
					}
				}
			}()
			select {
			case result := <-results:
				return result, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
		NewTokenSource: func(ctx context.Context, cfg *oauth2.Config, token *oauth2.Token) (oauth2.TokenSource, error) {
			path := s.tokenFile(e)
			if err := mutate(path, func() (any, error) { return sealed(loginData{*cfg, *token}) }); err != nil {
				return nil, err
			}
			return cfg.TokenSource(ctx, token), nil
		},
	}
	if o := e.mod.OAuth; o != nil {
		if o.ClientID != "" {
			pre := &oauthex.ClientCredentials{ClientID: o.ClientID, Issuer: o.Issuer}
			if o.SecretEnv != "" {
				secret := os.Getenv(o.SecretEnv)
				if secret == "" {
					return fmt.Errorf("set %s", o.SecretEnv)
				}
				pre.ClientSecretAuth = &oauthex.ClientSecretAuth{ClientSecret: secret}
			}
			handlerConfig.PreregisteredClient = pre
		}
		if o.MetadataURL != "" {
			handlerConfig.ClientIDMetadataDocumentConfig = &auth.ClientIDMetadataDocumentConfig{URL: o.MetadataURL}
		}
	}
	handler, err := auth.NewAuthorizationCodeHandler(handlerConfig)
	if err != nil {
		return err
	}
	headers := http.Header{}
	for k, raw := range cfg.Headers {
		v := raw
		var err error
		if e.modDir == "" {
			v, err = expand(raw)
		}
		if err != nil {
			return err
		}
		headers.Set(k, v)
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "deltafx", Version: "0.7.10"}, nil)
	httpClient := &http.Client{Transport: headersTransport{headers: headers, endpoint: e.Config.URL}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	session, err := client.Connect(ctx, &sdk.StreamableClientTransport{Endpoint: e.Config.URL, OAuthHandler: handler, HTTPClient: httpClient, DisableStandaloneSSE: true}, nil)
	if err != nil {
		return err
	}
	defer session.Close()
	_, _ = fmt.Fprintln(w, "Connected to "+e.Name+".")
	return nil
}
