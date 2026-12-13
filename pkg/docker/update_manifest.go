package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const manifestAccept = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"

// CompareImageConfig is a fallback for locally imported images with no RepoDigests.
// A Docker image ID is the digest of the image configuration, not the manifest.
// The result is meaningful only when err is nil.
func CompareImageConfig(ctx context.Context, image, id, os, arch, variant string) (bool, error) {
	token, address, err := tokenAndURL(image)
	if err != nil {
		return false, err
	}
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return compareImageConfig(ctx, client, address, token, id, os, arch, variant)
}

type updateManifest struct {
	SchemaVersion int    `json:"schemaVersion"`
	MediaType     string `json:"mediaType"`
	Config        struct {
		Digest string `json:"digest"`
	} `json:"config"`
	Manifests []struct {
		Digest   string `json:"digest"`
		Platform *struct {
			OS           string `json:"os"`
			Architecture string `json:"architecture"`
			Variant      string `json:"variant"`
		} `json:"platform"`
	} `json:"manifests"`
}

func validConfigDigest(s string) bool {
	if !strings.HasPrefix(s, "sha256:") || len(s) != 71 {
		return false
	}
	_, err := hex.DecodeString(s[7:])
	return err == nil && s == strings.ToLower(s)
}

func compareImageConfig(ctx context.Context, client *http.Client, address, token, id, os, arch, variant string) (bool, error) {
	if !validConfigDigest(id) || os == "" || arch == "" {
		return false, fmt.Errorf("missing or invalid local image identity")
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return false, fmt.Errorf("invalid registry manifest URL")
	}
	m, err := fetchUpdateManifest(ctx, client, u, token, "")
	if err != nil {
		return false, err
	}
	if len(m.Manifests) > 0 {
		var candidates []string
		for _, d := range m.Manifests {
			if d.Platform != nil && d.Platform.OS == os && d.Platform.Architecture == arch && d.Platform.Variant == variant {
				candidates = append(candidates, d.Digest)
			}
		}
		if len(candidates) != 1 || !validConfigDigest(candidates[0]) {
			return false, fmt.Errorf("no unambiguous platform manifest for %s/%s/%s", os, arch, variant)
		}
		pos := strings.LastIndex(u.Path, "/manifests/")
		if pos < 0 {
			return false, fmt.Errorf("invalid manifest path")
		}
		u.Path = u.Path[:pos] + "/manifests/" + candidates[0]
		u.RawPath = ""
		m, err = fetchUpdateManifest(ctx, client, u, token, candidates[0])
		if err != nil {
			return false, err
		}
	}
	if len(m.Manifests) != 0 || !validConfigDigest(m.Config.Digest) {
		return false, fmt.Errorf("missing or invalid remote config digest")
	}
	return id == m.Config.Digest, nil
}

func fetchUpdateManifest(ctx context.Context, client *http.Client, u *url.URL, token, expected string) (updateManifest, error) {
	var m updateManifest
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return m, err
	}
	req.Header.Set("Accept", manifestAccept)
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	res, err := client.Do(req)
	if err != nil {
		return m, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return m, fmt.Errorf("manifest request failed: HTTP %d", res.StatusCode)
	}
	const limit = 4 << 20
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return m, err
	}
	if len(body) > limit {
		return m, fmt.Errorf("manifest exceeds size limit")
	}
	actual := fmt.Sprintf("sha256:%x", sha256.Sum256(body))
	if expected != "" && actual != expected {
		return m, fmt.Errorf("platform manifest digest mismatch")
	}
	if header := res.Header.Get("Docker-Content-Digest"); header != "" && header != actual {
		return m, fmt.Errorf("registry manifest digest mismatch")
	}
	if err = json.Unmarshal(body, &m); err != nil {
		return m, err
	}
	if m.SchemaVersion != 2 {
		return m, fmt.Errorf("unsupported manifest schema")
	}
	return m, nil
}
