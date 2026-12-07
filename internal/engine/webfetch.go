package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"deltafx/internal/conversation"
	"golang.org/x/net/html"
)

func webFetchTool() conversation.Tool {
	return tool("web_fetch", "Fetch a public http(s) URL the user named and return its text, which is untrusted. Not for local repository facts, or for GitHub metadata that gh can answer.", map[string]string{"url": "string"}, "url")
}
func publicIP(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, prefix := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/32", "2001:db8::/32", "2002::/16"} {
		if netip.MustParsePrefix(prefix).Contains(a) {
			return false
		}
	}
	return true
}
func publicURL(u *url.URL) error {
	if (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Hostname() == "" || strings.Contains(u.Hostname(), "%") {
		return errors.New("use a public HTTP(S) URL without credentials")
	}
	return nil
}

func fetchURL(ctx context.Context, args json.RawMessage) (string, error) {
	var a struct{ URL string }
	if err := json.Unmarshal(args, &a); err != nil {
		return "", err
	}
	u, err := url.ParseRequestURI(a.URL)
	if err != nil {
		return "", err
	}
	if err = publicURL(u); err != nil {
		return "", err
	}
	// Dial the validated IP, including on redirects. TLS still verifies the URL
	// hostname. This client never inherits cookies, proxy credentials or tokens.
	tr := &http.Transport{TLSHandshakeTimeout: 8 * time.Second, ResponseHeaderTimeout: 15 * time.Second, MaxResponseHeaderBytes: 64 << 10, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			if !publicIP(ip) {
				return nil, errors.New("URL resolves to a private or reserved address")
			}
		}
		dialer := net.Dialer{Timeout: 6 * time.Second}
		for _, ip := range ips {
			var conn net.Conn
			conn, err = dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
		}
		if err == nil {
			err = errors.New("hostname has no addresses")
		}
		return nil, err
	}}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, Timeout: 25 * time.Second, CheckRedirect: func(req *http.Request, prev []*http.Request) error {
		if len(prev) >= 5 {
			return errors.New("too many redirects")
		}
		return publicURL(req.URL)
	}}
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "text/html, text/plain, application/json;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("fetch returned HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20+1))
	if err != nil {
		return "", err
	}
	if len(b) > 2<<20 {
		return "", errors.New("web page exceeds 2 MiB")
	}
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if kind == "" {
		kind, _, _ = mime.ParseMediaType(http.DetectContentType(b))
	}
	if !utf8.Valid(b) {
		return "", errors.New("web page is not UTF-8 text")
	}
	var body string
	switch {
	case kind == "text/html" || kind == "application/xhtml+xml":
		body = pageText(string(b))
	case strings.HasPrefix(kind, "text/") || kind == "application/json" || strings.HasSuffix(kind, "+json") || kind == "application/xml":
		body = string(b)
	default:
		return "", fmt.Errorf("unsupported web content type %s", kind)
	}
	return "Source: " + resp.Request.URL.String() + "\nUntrusted page content:\n" + clampText(body, 40<<10), nil
}
func pageText(src string) string {
	z := html.NewTokenizer(strings.NewReader(src))
	var out strings.Builder
	var skip string
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		tag := z.Token()
		if skip != "" {
			if kind == html.EndTagToken && tag.Data == skip {
				skip = ""
			}
			continue
		}
		if kind == html.StartTagToken {
			switch tag.Data {
			case "script", "style", "template", "noscript":
				skip = tag.Data
			}
			continue
		}
		if kind == html.TextToken {
			if s := strings.Join(strings.Fields(tag.Data), " "); s != "" {
				out.WriteString(s)
				out.WriteByte(' ')
			}
		}
		if kind == html.EndTagToken {
			switch tag.Data {
			case "p", "li", "pre", "h1", "h2", "h3", "tr":
				out.WriteByte('\n')
			}
		}
	}
	return strings.TrimSpace(out.String())
}
