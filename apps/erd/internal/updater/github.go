package updater

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/github"
)

// tagPrefix starts the tag of every release of this app. The repository may hold
// other tools with releases of their own.
const tagPrefix = "erd-v"

// onlyOurs makes Wails' GitHub provider see this app's releases and no others. The
// provider takes the first release in the list and reads its tag as a version, so
// the list is cut down to finished "erd-v" releases and the prefix is taken off.
//
// It is an http.RoundTripper, the one-method interface through which an http.Client
// sends each request: the same idea as wrapping fetch.
type onlyOurs struct{ next http.RoundTripper }

func (t onlyOurs) RoundTrip(request *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(request.URL.Path, "/releases") {
		return t.next.RoundTrip(request) // downloads pass through untouched
	}
	request = request.Clone(request.Context()) // a RoundTripper may not change the one it is given
	request.URL.RawQuery = "per_page=100"      // Wails asks for 10, which other tools' releases could fill
	response, err := t.next.RoundTrip(request)
	if err != nil || response.StatusCode != http.StatusOK {
		return response, err
	}
	defer response.Body.Close()
	var all []map[string]any
	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&all); err != nil {
		return nil, fmt.Errorf("read the list of releases: %w", err)
	}
	ours := []map[string]any{}
	for _, release := range all {
		tag, _ := release["tag_name"].(string)
		if version, ok := strings.CutPrefix(tag, tagPrefix); ok && release["prerelease"] != true && release["draft"] != true {
			release["tag_name"] = "v" + version
			ours = append(ours, release)
		}
	}
	body, err := json.Marshal(ours)
	if err != nil {
		return nil, err
	}
	response.Body = io.NopCloser(bytes.NewReader(body))
	response.ContentLength = int64(len(body))
	response.Header.Del("Content-Length")
	return response, nil
}

// pickAsset finds the file that can replace the running app: the bare program, or the
// zipped .app on macOS. The .deb is for dpkg, so it is never picked.
func pickAsset(req updater.CheckRequest, assets []github.ReleaseAsset) int {
	want := "drizzle-erd-" + req.Platform + "-" + req.Arch
	switch req.Platform {
	case "windows":
		want += ".exe"
	case "darwin":
		want = "drizzle-erd-darwin-universal.zip"
	}
	for i, asset := range assets {
		if asset.Name == want {
			return i
		}
	}
	return -1
}

// signed adds each release's signature, "<asset>.sig", which the GitHub provider does
// not know about. Wails then checks the download against the public key in this app
// and refuses a release without a signature.
type signed struct {
	updater.Provider // Name and Download come from the provider inside
	client           *http.Client
}

func (p signed) Check(ctx context.Context, req updater.CheckRequest) (*updater.Release, error) {
	release, err := p.Provider.Check(ctx, req)
	if err != nil || release == nil {
		return release, err
	}
	url, _ := release.Metadata["github.asset.url"].(string)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url+".sig", nil)
	if err != nil {
		return nil, err
	}
	response, err := p.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("release %s is not signed", release.Version)
	}
	text, err := io.ReadAll(io.LimitReader(response.Body, 1024))
	if err != nil {
		return nil, err
	}
	signature, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(text)))
	if err != nil || len(signature) != 64 {
		return nil, errors.New("the release's signature is malformed")
	}
	// This replaces the SHA-256 from SHA256SUMS: the signature is over a SHA-512 of the
	// same bytes, and Wails keeps one hash per download.
	release.Verification = &updater.Verification{DigestAlgo: "sha512", SignatureAlgo: "ed25519ph", Signature: signature}
	return release, nil
}
