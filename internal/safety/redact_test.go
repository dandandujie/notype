package safety

import (
	"strings"
	"testing"
)

func TestRedactScrubsSecretsAndURLs(t *testing.T) {
	in := "HTTP 401 Authorization: Bearer sk-or-v1-supersecret123456 proxy=http://alice:p@ss@127.0.0.1:8080 ?api_key=mysecret999 custom=my_real_secret_token"
	out := Redact(in, "my_real_secret_token")

	for _, leaked := range []string{"sk-or-v1-supersecret123456", "alice:p@ss", "mysecret999", "my_real_secret_token"} {
		if strings.Contains(out, leaked) {
			t.Fatalf("secret %q leaked in redacted output: %s", leaked, out)
		}
	}
	if !strings.Contains(out, "HTTP 401") || !strings.Contains(out, "[redacted]") {
		t.Fatalf("expected status preserved and redacted marker present: %s", out)
	}
}
