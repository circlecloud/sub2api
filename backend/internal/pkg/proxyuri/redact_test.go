package proxyuri

import "testing"

func TestRedactProxyURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "http user password",
			raw:  "http://user:pass@proxy.example.com:8080/path?token=secret&x=1",
			want: "http://user:***@proxy.example.com:8080/path?token=***&x=1",
		},
		{
			name: "socks user password",
			raw:  "socks5h://alice:p%40ss@socks.example.com:1080",
			want: "socks5h://alice:***@socks.example.com:1080",
		},
		{
			name: "ss userinfo",
			raw:  "ss://aes-256-gcm:secret@ss.example.com:8388#name",
			want: "ss://***:***@ss.example.com:8388#name",
		},
		{
			name: "ss base64 userinfo",
			raw:  "ss://YWVzLTI1Ni1nY206c2VjcmV0@ss.example.com:8388#name",
			want: "ss://***:***@ss.example.com:8388#name",
		},
		{
			name: "ss base64 authority",
			raw:  "ss://YWVzLTI1Ni1nY206c2VjcmV0QHNzLmV4YW1wbGUuY29tOjgzODg=#name",
			want: "ss://***:***@ss.example.com:8388#name",
		},
		{
			name: "ss opaque base64",
			raw:  "ss:YWVzLTI1Ni1nY206c2VjcmV0QHNzLmV4YW1wbGUuY29tOjgzODg=#name",
			want: "ss://***:***@ss.example.com:8388#name",
		},
		{
			name: "ss2022 userinfo is still redacted while unsupported",
			raw:  "ss2022://2022-blake3-aes-128-gcm:secret@ss.example.com:8388#name",
			want: "ss2022://***:***@ss.example.com:8388#name",
		},
		{
			name: "trojan password",
			raw:  "trojan://password@host.example:443?sni=example.com",
			want: "trojan://***@host.example:443?sni=example.com",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := RedactProxyURL(tc.raw); got != tc.want {
				t.Fatalf("RedactProxyURL() = %q, want %q", got, tc.want)
			}
		})
	}
}
