package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestGithub(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := func(n, sum string) string {
			return fmt.Sprintf(`{"name":%q,"size":3,"digest":%q,"browser_download_url":"%s/dl/%s"}`, n, sum, ts.URL, n)
		}
		good := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("jar")))
		switch r.URL.Path {
		case "/repos/ana/mod/releases":
			fmt.Fprintf(w, `[{"tag_name":"v3","prerelease":true,"assets":[%s]},{"tag_name":"v2","assets":[%s,%s,%s,%s,%s]}]`, a("m-3.jar", good),
				a("m-2.jar", good), a("m-2-sources.jar", good), a("m.zip", good), a("malo.jar", "sha256:"+fmt.Sprintf("%064d", 0)), a("viejo.jar", ""))
		case "/repos/ana/nada/releases":
			fmt.Fprint(w, `[]`)
		default:
			fmt.Fprint(w, "jar")
		}
	}))
	defer ts.Close()
	oldAPI, oldLink := githubAPI, githubLink
	githubAPI, githubLink = ts.URL+"/repos/", ts.URL
	defer func() { githubAPI, githubLink = oldAPI, oldLink }()
	ctx, d, c := context.Background(), t.TempDir(), Config{Kind: "fabric", Version: "1.21.11"}
	for _, l := range []string{"ana/mod", "https://github.com/ana/mod/releases/tag/v2", "https://github.com/ana/mod.git"} {
		if repo, r, err := githubJars(ctx, l); err != nil || repo != "ana/mod" || r.Tag != "v2" || len(r.Assets) != 3 {
			t.Errorf("%s: %s %+v %v", l, repo, r, err)
		}
	}
	for _, l := range []string{"", "ana", "https://example.com/ana/mod", "ana/..", "ana/nada"} {
		if _, _, err := githubJars(ctx, l); err == nil {
			t.Errorf("aceptó %q", l)
		}
	}
	for name, ok := range map[string]bool{"m-2.jar": true, "malo.jar": false, "viejo.jar": false, "../m-2.jar": false} {
		if _, err := installGithub(ctx, d, c, "ana/mod", name, func(int64, int64) {}); (err == nil) != ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(d, "mods", "m-2.jar")); string(b) != "jar" || len(listMods(d, c)) != 1 {
		t.Errorf("%q %v", b, listMods(d, c))
	}
}
