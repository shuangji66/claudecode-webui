package gateway

import (
	"strings"
	"testing"
)

func TestMaskAndMergeURLSecretsUserinfoAndCamelCase(t *testing.T) {
	raw := "https://user:superpass@example.com/mcp?accessToken=tok123&transport=sse"
	masked := maskURLSecrets(raw)
	if strings.Contains(masked, "superpass") || strings.Contains(masked, "tok123") {
		t.Fatalf("secrets leaked in mask: %s", masked)
	}
	if !strings.Contains(masked, "transport=sse") {
		t.Fatalf("non-secret query param lost or reordered: %s", masked)
	}
	restored := mergeURLSecrets(masked, raw)
	u := restored
	if !strings.Contains(u, "superpass") || !strings.Contains(u, "tok123") || strings.Contains(u, mcpSecretMask) {
		t.Fatalf("roundtrip did not restore secrets: %s", u)
	}
}
