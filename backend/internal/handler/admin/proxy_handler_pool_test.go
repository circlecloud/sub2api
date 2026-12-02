package admin

import "testing"

func TestValidateCreateProxyRequestPool(t *testing.T) {
	t.Parallel()

	if msg := validateCreateProxyRequest(CreateProxyRequest{Protocol: "pool", PoolLinks: "socks5h://proxy.example.com:1080\n"}); msg != "" {
		t.Fatalf("pool with links validation message = %q, want empty", msg)
	}
	if msg := validateCreateProxyRequest(CreateProxyRequest{Protocol: "pool"}); msg == "" {
		t.Fatal("pool without links should fail validation")
	}
}

func TestValidateUpdateProxyRequestPool(t *testing.T) {
	t.Parallel()

	if msg := validateUpdateProxyRequest(UpdateProxyRequest{Protocol: "pool", PoolLinks: "socks5h://proxy.example.com:1080\n"}); msg != "" {
		t.Fatalf("pool update validation message = %q, want empty", msg)
	}
	if msg := validateUpdateProxyRequest(UpdateProxyRequest{Protocol: "pool"}); msg == "" {
		t.Fatal("pool update without links should fail validation")
	}
}
