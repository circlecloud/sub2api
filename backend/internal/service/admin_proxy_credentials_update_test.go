//go:build unit

package service

import (
	"context"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

type adminSSCreateRepo struct {
	*proxyRepoStub
	creates int
}

func (r *adminSSCreateRepo) Create(_ context.Context, proxy *Proxy) error {
	r.creates++
	proxy.ID = 9
	return nil
}

func TestAdminProxySSCreateValidation(t *testing.T) {
	for _, tc := range []struct {
		name, method, password string
		valid                  bool
	}{
		{"aead", "aes-128-gcm", "p@ss:/?#%word", true},
		{"stream", "RC4-MD5", "password", true},
		{"unknown", "unknown-secret", "secret", false},
		{"ss2022", "2022-blake3-aes-128-gcm", "secret", false},
		{"empty method", "", "secret", false},
		{"empty password", "aes-128-gcm", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &adminSSCreateRepo{proxyRepoStub: &proxyRepoStub{}}
			svc := &adminServiceImpl{proxyRepo: repo}
			// An unresolvable reserved host also ensures validation does not need a network connection.
			proxy, err := svc.CreateProxy(context.Background(), &CreateProxyInput{Name: "SS", Protocol: "ss", Host: "config.invalid", Port: 8388, Username: tc.method, Password: tc.password})
			if !tc.valid {
				require.Error(t, err)
				require.Zero(t, repo.creates)
				require.NotContains(t, err.Error(), "secret")
				return
			}
			require.NoError(t, err)
			require.Equal(t, 1, repo.creates)
			u, err := url.Parse(proxy.URL())
			require.NoError(t, err)
			pass, _ := u.User.Password()
			require.Equal(t, tc.password, pass)
		})
	}
}

func TestAdminProxySSUpdateFinalConfiguration(t *testing.T) {
	empty, validMethod, newPassword := "", "aes-256-gcm", "new@:/?#password"
	for _, tc := range []struct {
		name, protocol, method string
		input                  UpdateProxyInput
		valid                  bool
	}{
		{"name only", "ss", "aes-128-gcm", UpdateProxyInput{Name: "renamed"}, true},
		{"replace password", "ss", "aes-128-gcm", UpdateProxyInput{Password: &newPassword}, true},
		{"clear password", "ss", "aes-128-gcm", UpdateProxyInput{Password: &empty}, false},
		{"clear method", "ss", "aes-128-gcm", UpdateProxyInput{Username: &empty}, false},
		{"http to ss invalid", "http", "ordinary-user", UpdateProxyInput{Protocol: "ss"}, false},
		{"http to ss valid", "http", "ordinary-user", UpdateProxyInput{Protocol: "ss", Username: &validMethod}, true},
		{"ss to http", "ss", "aes-128-gcm", UpdateProxyInput{Protocol: "http", Password: &empty}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &updatingProxyRepoStub{proxyRepoStub: &proxyRepoStub{}, proxy: &Proxy{ID: 9, Protocol: tc.protocol, Host: "config.invalid", Port: 8388, Username: tc.method, Password: "old-password"}}
			svc := &adminServiceImpl{proxyRepo: repo}
			proxy, err := svc.UpdateProxy(context.Background(), 9, &tc.input)
			if !tc.valid {
				require.Error(t, err)
				require.Zero(t, repo.updateCalls)
				require.Equal(t, "old-password", repo.proxy.Password)
				return
			}
			require.NoError(t, err)
			require.Equal(t, 1, repo.updateCalls)
			if tc.input.Password == nil {
				require.Equal(t, "old-password", proxy.Password)
			} else {
				require.Equal(t, *tc.input.Password, proxy.Password)
			}
		})
	}
}

func TestAdminProxySSRejectsInvalidAddress(t *testing.T) {
	for _, tc := range []struct {
		host string
		port int
	}{{"", 8388}, {"host", -1}, {"host", 65536}, {"host/path", 8388}} {
		repo := &adminSSCreateRepo{proxyRepoStub: &proxyRepoStub{}}
		svc := &adminServiceImpl{proxyRepo: repo}
		_, err := svc.CreateProxy(context.Background(), &CreateProxyInput{Protocol: "ss", Host: tc.host, Port: tc.port, Username: "aes-128-gcm", Password: "secret"})
		require.Error(t, err)
		require.Zero(t, repo.creates)
	}
}

func TestAdminProxySSAlternateServiceValidation(t *testing.T) {
	repo := &adminSSCreateRepo{proxyRepoStub: &proxyRepoStub{}}
	_, err := NewProxyService(repo).Create(context.Background(), CreateProxyRequest{Protocol: "ss", Host: "config.invalid", Port: 8388, Username: "unknown", Password: "secret"})
	require.Error(t, err)
	require.Zero(t, repo.creates)
	updating := &updatingProxyRepoStub{proxyRepoStub: &proxyRepoStub{}, proxy: &Proxy{ID: 9, Protocol: "ss", Host: "config.invalid", Port: 8388, Username: "aes-128-gcm", Password: "secret"}}
	empty := ""
	_, err = NewProxyService(updating).Update(context.Background(), 9, UpdateProxyRequest{Password: &empty})
	require.Error(t, err)
	require.Zero(t, updating.updateCalls)
}

func TestAdminProxyUpdateCredentials(t *testing.T) {
	check := func(name string, input UpdateProxyInput, username, password string) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			repo := &updatingProxyRepoStub{proxyRepoStub: &proxyRepoStub{}, proxy: &Proxy{
				ID: 9, Username: "old-user", Password: "old-pass", FallbackMode: FallbackModeNone,
			}}
			svc := &adminServiceImpl{proxyRepo: repo}
			got, err := svc.UpdateProxy(context.Background(), 9, &input)
			require.NoError(t, err)
			require.Equal(t, username, got.Username)
			require.Equal(t, password, got.Password)
			require.Equal(t, 1, repo.updateCalls)
		})
	}
	empty, username, password := "", "new-user", "new-pass"
	check("omitted", UpdateProxyInput{Status: "inactive"}, "old-user", "old-pass")
	check("clear both", UpdateProxyInput{Username: &empty, Password: &empty}, "", "")
	check("clear username only", UpdateProxyInput{Username: &empty}, "", "old-pass")
	check("clear password only", UpdateProxyInput{Password: &empty}, "old-user", "")
	check("replace both", UpdateProxyInput{Username: &username, Password: &password}, username, password)
}
