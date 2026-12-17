package git

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
)

func TestCanonicalServePath(t *testing.T) {
	sp, name, err := CanonicalServePath("https://github.com/org/my-repo")
	if err != nil || sp != "/git/github.com/org/my-repo.git" || name != "github.com/org/my-repo" {
		t.Fatalf("CanonicalServePath = (%q, %q, %v)", sp, name, err)
	}
	if _, _, err := CanonicalServePath("not a url"); err == nil {
		t.Fatal("expected error for invalid url")
	}
}

func TestPullAndServeGitRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available on PATH")
	}

	// Create a local upstream git repo with one commit.
	srcRepo := t.TempDir()
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}
	runGit(srcRepo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(srcRepo, "README.md"), []byte("# demo module\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(srcRepo, "add", ".")
	runGit(srcRepo, "commit", "-m", "initial")

	// Serve srcRepo over file:// URL (CanonicalServePath needs host, so use file://localhost/...)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	art, err := PullRepo(context.Background(), st, PullOptions{
		URL:  "file://localhost" + srcRepo,
		Refs: []string{"main"},
	})
	if err != nil || art.Ecosystem != EcosystemName {
		t.Fatalf("PullRepo failed: %+v %v", art, err)
	}

	// Serve via HTTP adapter and clone from gobag over plain Dumb HTTP!
	srv := server.New(st, server.Options{}, NewAdapter())
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Verify /info/refs and /HEAD endpoints
	for _, leaf := range []string{"/info/refs", "/HEAD"} {
		resp, err := http.Get(ts.URL + art.ServePath + leaf)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: %v %v", art.ServePath+leaf, resp, err)
		}
		_ = resp.Body.Close()
	}

	// Clone using real `git clone` against gobag's pure-Go Dumb HTTP server!
	cloneDst := filepath.Join(t.TempDir(), "cloned")
	runGit(t.TempDir(), "clone", ts.URL+art.ServePath, cloneDst)
	if _, err := os.Stat(filepath.Join(cloneDst, "README.md")); err != nil {
		t.Fatalf("expected README.md in cloned repo: %v", err)
	}

	// Miss & 405 checks
	missResp, _ := http.Get(ts.URL + "/git/github.com/nope/missing.git/HEAD")
	if missResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", missResp.StatusCode)
	}
	_ = missResp.Body.Close()

	postResp, _ := http.Post(ts.URL+art.ServePath+"/git-receive-pack", "text/plain", nil)
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", postResp.StatusCode)
	}
	_ = postResp.Body.Close()

	// Cached PullRepo hit, missing .git/ path, non-existent file inside repo, invalid URL
	if _, err := PullRepo(context.Background(), st, PullOptions{URL: "file://localhost" + srcRepo}); err != nil {
		t.Fatalf("cached PullRepo failed: %v", err)
	}
	if _, err := PullRepo(context.Background(), st, PullOptions{URL: "bad-url"}); err == nil {
		t.Fatal("expected error for invalid git url")
	}
	for _, p := range []string{"/git/no-dot-git", art.ServePath + "/does-not-exist"} {
		r, _ := http.Get(ts.URL + p)
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404 for %s, got %d", p, r.StatusCode)
		}
		_ = r.Body.Close()
	}

	// Live pull-through git clone (Online: true) then strictly offline replay (Online: false)
	bareSrc := filepath.Join(t.TempDir(), "demo.git")
	runGit(t.TempDir(), "clone", "--bare", srcRepo, bareSrc)

	stPT, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stPT.Close() }()

	ptAd := NewAdapter()
	ptAd.UpstreamScheme = "file"
	tsPT := httptest.NewServer(server.New(stPT, server.Options{Online: true}, ptAd).Handler())
	defer tsPT.Close()

	ptResp, err := http.Get(tsPT.URL + "/git/localhost" + bareSrc + "/HEAD")
	if err != nil || ptResp.StatusCode != http.StatusOK || ptResp.Header.Get("X-Gobag-Cached") != "true" {
		t.Fatalf("git live pull-through failed: resp=%v err=%v", ptResp, err)
	}
	_ = ptResp.Body.Close()

	// Replay offline!
	tsOff := httptest.NewServer(server.New(stPT, server.Options{Online: false}, NewAdapter()).Handler())
	defer tsOff.Close()
	offResp, err := http.Get(tsOff.URL + "/git/localhost" + bareSrc + "/info/refs")
	if err != nil || offResp.StatusCode != http.StatusOK || offResp.Header.Get("X-Gobag-Hit") != "true" {
		t.Fatalf("git offline replay failed: resp=%v err=%v", offResp, err)
	}
	_ = offResp.Body.Close()

	// Online pull-through failure for nonexistent repo returns 502
	badGit, err := http.Get(tsPT.URL + "/git/localhost/no/such/repo.git/HEAD")
	if err != nil || badGit.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 for failed git pull-through, got %v %v", badGit, err)
	}
	_ = badGit.Body.Close()
}
