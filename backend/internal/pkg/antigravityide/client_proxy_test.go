package antigravityide

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"testing"
)

func TestProxyDialerCannotReplaceInjectedNetworkPolicy(t *testing.T) {
	for _, rawProxy := range []string{"socks5://127.0.0.1:1080", "socks5h://127.0.0.1:1080", "ss://aes-256-gcm:fixture-password@127.0.0.1:1080"} {
		for _, hook := range []string{"DialContext", "Dial", "DialTLSContext", "DialTLS"} {
			for _, role := range []string{"inference", "management"} {
				t.Run(rawProxy[:2]+"/"+hook+"/"+role, func(t *testing.T) {
					transport := &http.Transport{Proxy: func(*http.Request) (*url.URL, error) { return url.Parse("http://127.0.0.1:9999") }}
					guard := func(context.Context, string, string) (net.Conn, error) {
						t.Error("guard should not run during construction")
						return nil, errors.New("blocked")
					}
					legacy := func(string, string) (net.Conn, error) {
						t.Error("guard should not run during construction")
						return nil, errors.New("blocked")
					}
					switch hook {
					case "DialContext":
						transport.DialContext = guard
					case "Dial":
						transport.Dial = legacy
					case "DialTLSContext":
						transport.DialTLSContext = guard
					case "DialTLS":
						transport.DialTLS = legacy
					}
					options := ClientOptions{ProxyURL: rawProxy}
					if role == "inference" {
						options.HTTPClient = &http.Client{Transport: transport}
					} else {
						options.ManagementHTTPClient = &http.Client{Transport: transport}
					}
					if _, err := NewClient(options); !errors.Is(err, ErrProxyTransportConflict) {
						t.Fatalf("network policy was replaced: %v", err)
					}
					if transport.Proxy == nil {
						t.Fatal("caller proxy mutated")
					}
				})
			}
		}
	}
}

func TestExplicitDialerProxyClearsInheritedProxy(t *testing.T) {
	for _, rawProxy := range []string{"socks5://127.0.0.1:1080", "socks5h://127.0.0.1:1080", "ss://aes-256-gcm:fixture-password@127.0.0.1:1080"} {
		t.Run(rawProxy[:2], func(t *testing.T) {
			transport := &http.Transport{Proxy: func(*http.Request) (*url.URL, error) { return url.Parse("http://127.0.0.1:9999") }}
			injected := &http.Client{Transport: transport}
			client, err := NewClient(ClientOptions{ProxyURL: rawProxy, HTTPClient: injected, ManagementHTTPClient: injected})
			if err != nil {
				t.Fatal(err)
			}
			defer client.CloseIdleConnections()
			for _, role := range []*http.Client{client.inference, client.management} {
				configured := role.Transport.(*http.Transport)
				if configured.Proxy != nil || configured.DialContext == nil {
					t.Fatal("explicit dialer proxy retained inherited Proxy")
				}
			}
			if transport.Proxy == nil || transport.DialContext != nil {
				t.Fatal("caller transport mutated")
			}
			production, err := NewClient(ClientOptions{ProxyURL: rawProxy})
			if err != nil {
				t.Fatalf("ordinary account proxy rejected: %v", err)
			}
			production.CloseIdleConnections()
		})
	}
}

func TestExplicitHTTPProxyRetainsInjectedNetworkPolicy(t *testing.T) {
	for _, rawProxy := range []string{"http://127.0.0.1:3128", "https://127.0.0.1:3128"} {
		t.Run(rawProxy[:4], func(t *testing.T) {
			blocked := errors.New("injected network guard")
			var dialed string
			transport := &http.Transport{Proxy: func(*http.Request) (*url.URL, error) { return url.Parse("http://127.0.0.1:9999") }, DialContext: func(_ context.Context, _ string, address string) (net.Conn, error) {
				dialed = address
				return nil, blocked
			}}
			client, err := NewClient(ClientOptions{ProxyURL: rawProxy, ManagementHTTPClient: &http.Client{Transport: transport}})
			if err != nil {
				t.Fatal(err)
			}
			defer client.CloseIdleConnections()
			if _, err := client.LoadCodeAssist(context.Background(), "token"); !errors.Is(err, blocked) {
				t.Fatalf("guard not retained: %v", err)
			}
			if dialed != "127.0.0.1:3128" {
				t.Fatalf("wrong explicit proxy route: %s", dialed)
			}
			old, _ := transport.Proxy(&http.Request{})
			if old.Host != "127.0.0.1:9999" {
				t.Fatal("caller proxy changed")
			}
		})
	}
}
