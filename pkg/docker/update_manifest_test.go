package docker

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompareImageConfig(t *testing.T) {
	current := "sha256:" + strings.Repeat("a", 64)
	older := "sha256:" + strings.Repeat("b", 64)
	manifest := fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":%q}}`, current)
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(manifest)))
	idx := fmt.Sprintf(`{"schemaVersion":2,"manifests":[{"digest":%q,"platform":{"os":"linux","architecture":"amd64"}},{"digest":%q,"platform":{"os":"linux","architecture":"arm64"}}]}`, digest, older)
	for _, tc := range []struct {
		name, top, child, id, arch string
		code                       int
		match, wantErr             bool
	}{
		{"same single", manifest, "", current, "amd64", 200, true, false},
		{"different single", manifest, "", older, "amd64", 200, false, false},
		{"same index", idx, manifest, current, "amd64", 200, true, false},
		{"different index", idx, manifest, older, "amd64", 200, false, false},
		{"unknown platform", idx, manifest, current, "s390x", 200, false, true},
		{"bad child digest", idx, manifest + " ", current, "amd64", 200, false, true},
		{"missing config", `{"schemaVersion":2}`, "", current, "amd64", 200, false, true},
		{"bad local ID", manifest, "", "unknown", "amd64", 200, false, true},
		{"registry unavailable", manifest, "", current, "amd64", 503, false, true},
		{"ambiguous platform", fmt.Sprintf(`{"schemaVersion":2,"manifests":[{"digest":%q,"platform":{"os":"linux","architecture":"amd64"}},{"digest":%q,"platform":{"os":"linux","architecture":"amd64"}}]}`, digest, older), manifest, current, "amd64", 200, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := manifestTestServer(t, tc.top, tc.child, digest, tc.code)
			defer srv.Close()
			match, err := compareImageConfig(context.Background(), srv.Client(), srv.URL+"/v2/test/manifests/latest", "", ImageIdentity{ID: tc.id, OS: "linux", Architecture: tc.arch})
			if match != tc.match || (err != nil) != tc.wantErr {
				t.Fatalf("match=%v err=%v", match, err)
			}
		})
	}
}

func manifestTestServer(t *testing.T, top, child, digest string, code int) *httptest.Server {
	t.Helper()
	return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("unexpected method")
		}
		if strings.HasSuffix(r.URL.Path, "/latest") {
			w.WriteHeader(code)
			fmt.Fprint(w, top)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/"+digest) {
			fmt.Fprint(w, child)
			return
		}
		http.NotFound(w, r)
	}))
}
