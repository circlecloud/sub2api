package proxyuri

import "testing"

func TestParsePoolLinks(t *testing.T) {
	t.Parallel()

	input := `
# comment
http://user:pass@proxy.example.com:8080#HTTP One
socks5h://socks.example.com:1080#Socks
ss://YWVzLTI1Ni1nY206cGFzc0Bzcy5leGFtcGxlLmNvbTo4Mzg4#Shadow
http://user:pass@proxy.example.com:8080#duplicate
`
	members, result := ParsePoolLinks(input, ParseOptions{})
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %+v", result.Errors)
	}
	if len(members) != 3 {
		t.Fatalf("member count = %d, want 3", len(members))
	}
	if result.DuplicateCount != 1 {
		t.Fatalf("duplicate count = %d, want 1", result.DuplicateCount)
	}
	if members[0].Name != "HTTP One" || members[0].Scheme != "http" {
		t.Fatalf("unexpected first member: %+v", members[0])
	}
	if members[2].Scheme != "ss" || members[2].NormalizedURL != "ss://aes-256-gcm:pass@ss.example.com:8388" || members[2].Name != "Shadow" {
		t.Fatalf("unexpected ss member: %+v", members[2])
	}
}

func TestParsePoolLinksLineErrorsAndDirectGate(t *testing.T) {
	t.Parallel()

	members, result := ParsePoolLinks("direct://\nnot a url\n", ParseOptions{})
	if len(members) != 0 {
		t.Fatalf("members = %d, want 0", len(members))
	}
	if len(result.Errors) != 2 {
		t.Fatalf("errors = %d, want 2: %+v", len(result.Errors), result.Errors)
	}
	if result.Errors[0].Line != 1 || result.Errors[1].Line != 2 {
		t.Fatalf("unexpected line errors: %+v", result.Errors)
	}

	members, result = ParsePoolLinks("direct://\n", ParseOptions{})
	if len(members) != 0 {
		t.Fatalf("direct members = %d, want 0", len(members))
	}
	if len(result.Errors) != 1 || result.Errors[0].Line != 1 || result.Errors[0].Message != "direct proxy is not allowed in proxy pool" {
		t.Fatalf("direct error mismatch members=%+v result=%+v", members, result)
	}
}

func TestParsePoolLinksSSPluginRejected(t *testing.T) {
	t.Parallel()

	_, result := ParsePoolLinks("ss://aes-256-gcm:pass@host.example:8388?plugin=v2ray-plugin#bad\n", ParseOptions{})
	if len(result.Errors) != 1 {
		t.Fatalf("errors = %d, want 1", len(result.Errors))
	}
	if result.Errors[0].Line != 1 || result.Errors[0].Message == "" {
		t.Fatalf("unexpected error: %+v", result.Errors[0])
	}
}

func TestParsePoolLinksSS2022Rejected(t *testing.T) {
	t.Parallel()

	members, result := ParsePoolLinks("ss2022://2022-blake3-aes-128-gcm:pass@ss.example.com:8388#Shadow2022\n", ParseOptions{})
	if len(members) != 0 {
		t.Fatalf("ss2022 members = %d, want 0", len(members))
	}
	if len(result.Errors) != 1 || result.Errors[0].Message != `unsupported proxy scheme "ss2022"` {
		t.Fatalf("unexpected ss2022 result: %+v", result)
	}
}
