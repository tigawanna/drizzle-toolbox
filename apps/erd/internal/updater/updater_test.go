package updater

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/github"
)

const linuxAsset = "drizzle-erd-linux-amd64"

// serve stands in for GitHub: a list of releases and the files on them.
func serve(t *testing.T, releases string, files map[string]string) *github.Provider {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/releases") {
			fmt.Fprint(w, strings.ReplaceAll(releases, "HOST", "http://"+r.Host))
		} else if text, ok := files[r.URL.Path]; ok {
			fmt.Fprint(w, text)
		} else {
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	p, err := github.New(github.Config{
		Repository: repository, BaseURL: server.URL, ChecksumAsset: "SHA256SUMS", AssetMatcher: pickAsset,
		Prerelease: true, HTTPClient: &http.Client{Transport: onlyOurs{http.DefaultTransport}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func release(tag, extra string) string {
	return fmt.Sprintf(`{"tag_name":%q%s,"assets":[
		{"name":"drizzle-erd_9_amd64.deb","browser_download_url":"HOST/deb","url":"HOST/deb"},
		{"name":%q,"browser_download_url":"HOST/app","url":"HOST/app"},
		{"name":"SHA256SUMS","browser_download_url":"HOST/sums","url":"HOST/sums"}]}`, tag, extra, linuxAsset)
}

func check(t *testing.T, p updater.Provider, current string) (*updater.Release, error) {
	t.Helper()
	return p.Check(context.Background(), updater.CheckRequest{CurrentVersion: current, Platform: "linux", Arch: "amd64"})
}

func TestOnlyThisAppsFinishedReleasesCount(t *testing.T) {
	sums := map[string]string{"/sums": strings.Repeat("ab", 32) + "  " + linuxAsset + "\n"}
	list := "[" + strings.Join([]string{
		release("other-tool-v9.0.0", ""), release("v8.0.0", ""),
		release("erd-v0.4.0-rc.1", `,"prerelease":true`), release("erd-v0.5.0", `,"draft":true`),
		release("erd-v0.3.0", ""), release("erd-v0.2.0", ""),
	}, ",") + "]"
	p := verified{serve(t, list, sums)}
	got, err := check(t, p, "0.2.0")
	if err != nil || got == nil || got.Version != "0.3.0" || got.Artifact.Filename != linuxAsset {
		t.Fatalf("got %+v, %v; want 0.3.0 with %s", got, err, linuxAsset)
	}
	if len(got.Verification.Digest) != 32 {
		t.Errorf("no checksum: %+v", got.Verification)
	}
	if got, err := check(t, p, "0.3.0"); got != nil || err != nil {
		t.Errorf("the newest release found %+v, %v", got, err)
	}
	if got, err := check(t, serve(t, "["+release("other-tool-v9.0.0", "")+"]", nil), "0.1.0"); got != nil || err != nil {
		t.Errorf("another tool's release found %+v, %v", got, err)
	}
}

func TestAReleaseWithoutAChecksumIsRefused(t *testing.T) {
	p := verified{serve(t, "["+release("erd-v0.3.0", "")+"]", map[string]string{"/sums": "00  something-else\n"})}
	if got, err := check(t, p, "0.2.0"); err == nil {
		t.Fatalf("accepted %+v", got)
	}
}

func TestSignatures(t *testing.T) {
	sums := strings.Repeat("ab", 32) + "  " + linuxAsset + "\n"
	for name, c := range map[string]struct {
		file string
		ok   bool
	}{
		"signed":    {base64.StdEncoding.EncodeToString(make([]byte, 64)) + "\n", true},
		"unsigned":  {"", false},
		"malformed": {"not a signature", false},
	} {
		files := map[string]string{"/sums": sums}
		if c.file != "" {
			files["/app.sig"] = c.file
		}
		got, err := check(t, signed{serve(t, "["+release("erd-v0.3.0", "")+"]", files), http.DefaultClient}, "0.2.0")
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
		if c.ok && (got.Verification.SignatureAlgo != "ed25519ph" || len(got.Verification.Digest) != 0) {
			t.Errorf("%s: %+v", name, got.Verification)
		}
	}
}

func TestPickAsset(t *testing.T) {
	names := []string{"SHA256SUMS", "drizzle-erd_1.0.0_amd64.deb", "drizzle-erd-linux-amd64.sig", linuxAsset,
		"drizzle-erd-windows-amd64.exe", "drizzle-erd-darwin-universal.zip"}
	var assets []github.ReleaseAsset
	for _, name := range names {
		assets = append(assets, github.ReleaseAsset{Name: name})
	}
	for system, want := range map[string]string{
		"linux/amd64": linuxAsset, "windows/amd64": "drizzle-erd-windows-amd64.exe",
		"darwin/arm64": "drizzle-erd-darwin-universal.zip", "linux/arm64": "",
	} {
		platform, arch, _ := strings.Cut(system, "/")
		got := ""
		if i := pickAsset(updater.CheckRequest{Platform: platform, Arch: arch}, assets); i >= 0 {
			got = names[i]
		}
		if got != want {
			t.Errorf("%s: got %q, want %q", system, got, want)
		}
	}
}

func TestPublicKeyFileIsUsable(t *testing.T) {
	if _, err := publicKey(); err != nil {
		t.Fatal(err)
	}
}
