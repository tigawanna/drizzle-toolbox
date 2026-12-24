// Package updater keeps an installed copy current from GitHub Releases. It uses the
// updater built into Wails, but not its window, which is a web page: this app has no
// web view, so the update shows in the status bar instead.
package updater

import (
	"context"
	_ "embed" // switches on the go:embed line below
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/github"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/buildinfo"
)

const repository = "tigawanna/drizzle-toolbox"

// apiURL is where releases are listed. Empty means GitHub. It is a var so that a test
// build can point it at a stand-in with -ldflags -X.
var apiURL = ""

const checkEvery = 6 * time.Hour

// publicKeyText is the key that releases are signed with. While the file is empty, a
// download is only checked against the release's SHA256SUMS.
//
//go:embed updater-public-key.txt
var publicKeyText string

func publicKey() ([]byte, error) {
	text := strings.TrimSpace(publicKeyText)
	if text == "" {
		return nil, nil
	}
	key, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(key) != 32 {
		return nil, errors.New("updater-public-key.txt is not a base64 Ed25519 key")
	}
	return key, nil
}

// Stage is how far an update has got.
type Stage int

const (
	None        Stage = iota // nothing to do, and nothing to show
	Available                // a newer release can be installed
	Manual                   // a newer release is out, but this copy cannot replace itself
	Downloading              // Percent says how much
	Ready                    // installed on the next restart
	Failed                   // Error says why, and Download tries again
)

// Status is what there is to show.
type Status struct {
	Stage   Stage
	Version string
	Percent int
	Error   error
}

// Updater looks for releases and installs one when asked. Nothing is downloaded until
// then.
type Updater struct {
	wails *application.App

	mu         sync.Mutex
	status     Status
	onChange   func(Status)
	restarting bool
}

// New sets the updater up. A dev build gets one that never finds anything.
func New(app *application.App) (*Updater, error) {
	u := &Updater{wails: app}
	if buildinfo.Dev() {
		return u, nil
	}
	key, err := publicKey()
	if err != nil {
		return u, err
	}
	releases, err := github.New(github.Config{
		Repository: repository, BaseURL: apiURL, ChecksumAsset: "SHA256SUMS", AssetMatcher: pickAsset,
		Prerelease: true, // asks for the list and not for "latest", which may be another tool's
		HTTPClient: &http.Client{Transport: onlyOurs{http.DefaultTransport}},
	})
	if err != nil {
		return u, err
	}
	var source updater.Provider = verified{releases}
	if key != nil {
		source = signed{releases, &http.Client{Timeout: 30 * time.Second}}
	}
	app.OnShutdown(u.discard)
	return u, app.Updater.Init(updater.Config{
		CurrentVersion: buildinfo.Version, Providers: []updater.Provider{source}, PublicKey: key, Window: updater.WindowNone,
	})
}

// verified refuses a release that has no checksum. Wails would install it unchecked.
type verified struct{ updater.Provider }

func (p verified) Check(ctx context.Context, req updater.CheckRequest) (*updater.Release, error) {
	release, err := p.Provider.Check(ctx, req)
	if err == nil && release != nil && release.Verification == nil {
		return nil, fmt.Errorf("release %s has no checksum for %s", release.Version, release.Artifact.Filename)
	}
	return release, err
}

// Watch looks for a release now and every few hours, until the app quits. onChange
// runs on whichever goroutine noticed the change.
func (u *Updater) Watch(onChange func(Status)) {
	if buildinfo.Dev() {
		return
	}
	u.mu.Lock()
	u.onChange = onChange
	u.mu.Unlock()
	u.wails.Event.On(updater.EventDownloadProgress, func(e *application.CustomEvent) {
		if p, ok := e.Data.(updater.Progress); ok && p.Total > 0 {
			u.set(func(s *Status) { s.Percent = int(p.Written * 100 / p.Total) })
		}
	})
	for {
		u.look()
		time.Sleep(checkEvery)
	}
}

// look checks once. Having no network is normal, so a failed check stays quiet.
func (u *Updater) look() {
	if stage := u.Status().Stage; stage == Downloading || stage == Ready {
		return
	}
	release, err := u.wails.Updater.Check(context.Background())
	if err != nil || release == nil {
		return
	}
	stage := Available
	if !replaceable() {
		stage = Manual
	}
	u.set(func(s *Status) { *s = Status{Stage: stage, Version: release.Version} })
}

// Status is where things stand.
func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.status
}

func (u *Updater) set(change func(*Status)) {
	u.mu.Lock()
	before := u.status
	change(&u.status)
	now, tell := u.status, u.onChange
	u.mu.Unlock() // before telling anyone: the listener may ask for the status
	if now != before && tell != nil {
		tell(now)
	}
}

// Download fetches the release and checks it. It takes a while, so call it off the UI
// thread.
func (u *Updater) Download() error {
	if u.Status().Stage == Downloading {
		return nil // a second click
	}
	u.set(func(s *Status) { s.Stage, s.Percent, s.Error = Downloading, 0, nil })
	err := u.wails.Updater.DownloadAndInstall(context.Background())
	u.set(func(s *Status) {
		s.Stage = Ready
		if err != nil {
			s.Stage, s.Error = Failed, err
		}
	})
	return err
}

// Restart quits, swaps the program and starts the new one, which opens project.
func (u *Updater) Restart(project string) error {
	// The new process inherits this environment, but gets no arguments.
	if err := os.Setenv(reopenVariable, project); err != nil {
		return err
	}
	u.keep(true)
	err := u.wails.Updater.Restart(context.Background())
	if err != nil {
		u.keep(false)
	}
	return err
}

func (u *Updater) keep(download bool) {
	u.mu.Lock()
	u.restarting = download
	u.mu.Unlock()
}

// discard removes a download that was never installed. It sits beside the program, and
// Wails leaves it there when the app quits without restarting into it.
func (u *Updater) discard() {
	u.mu.Lock()
	defer u.mu.Unlock()
	path := u.wails.Updater.DownloadedPath()
	if folder := filepath.Dir(path); !u.restarting && strings.HasPrefix(filepath.Base(folder), "wails-update-") {
		_ = os.RemoveAll(folder)
	}
}

const reopenVariable = "DRIZZLE_ERD_REOPEN"

// Reopen is the project that was open before an update restarted the app, if any.
func Reopen() string {
	project := os.Getenv(reopenVariable)
	_ = os.Unsetenv(reopenVariable) // so that nothing this app starts sees it
	return project
}

// ReleasePage is where to get a version by hand.
func ReleasePage(version string) string {
	return "https://github.com/" + repository + "/releases/tag/" + tagPrefix + version
}

// replaceable reports whether this copy can be swapped for another. One installed from
// a .deb is owned by root, and the package manager has to update it.
func replaceable() bool {
	program, err := os.Executable()
	if err != nil {
		return false
	}
	if bundle, _, ok := strings.Cut(program, ".app/"); ok {
		program = bundle + ".app"
	}
	probe, err := os.CreateTemp(filepath.Dir(program), ".drizzle-erd-*")
	if err != nil {
		return false
	}
	_ = probe.Close()
	return os.Remove(probe.Name()) == nil
}
