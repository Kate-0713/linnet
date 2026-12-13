// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package release

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseVersion(t *testing.T) {
	for in, want := range map[string]string{
		"v1.2.3": "v1.2.3", "1.2.3": "v1.2.3", "v0.10.0-rc.1": "v0.10.0-rc.1",
		"dev": "", "v1.2": "", "v1.2.3-4-gabc1234": "", "v1.2.3-dirty": "", "v1.2.3-4-gabc1234-dirty": "",
		"v01.2.3": "", "v1.-2.3": "", "abc1234": "",
	} {
		v, ok := ParseVersion(in)
		if got := map[bool]string{true: v.String(), false: ""}[ok]; got != want {
			t.Errorf("ParseVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLess(t *testing.T) {
	order := []string{"v0.9.9", "v1.0.0-rc.1", "v1.0.0-rc.2", "v1.0.0", "v1.0.1", "v1.2.0", "v1.10.0", "v2.0.0"}
	for i := range order {
		for j := range order {
			a, _ := ParseVersion(order[i])
			b, _ := ParseVersion(order[j])
			if a.Less(b) != (i < j) {
				t.Errorf("%s < %s = %v", order[i], order[j], a.Less(b))
			}
		}
	}
}

func TestSignAndVerify(t *testing.T) {
	pub, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	other, _, _ := GenerateKey()
	key, err := PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	sums := []byte("aa  linnet-linux-amd64\n")
	sig := Sign(key, sums)
	if err := Verify([]string{other, pub}, sums, sig); err != nil {
		t.Errorf("good signature: %v", err)
	}
	for name, tc := range map[string]struct {
		keys      []string
		sums, sig []byte
		want      error
	}{
		"no keys":       {nil, sums, sig, ErrNoKeys},
		"wrong key":     {[]string{other}, sums, sig, ErrBadSignature},
		"changed sums":  {[]string{pub}, []byte("bb  linnet-linux-amd64\n"), sig, ErrBadSignature},
		"garbage sig":   {[]string{pub}, sums, []byte("not base64!"), ErrBadSignature},
		"truncated sig": {[]string{pub}, sums, sig[:20], ErrBadSignature},
		"bad key ok":    {[]string{"x", pub}, sums, sig, nil},
	} {
		if err := Verify(tc.keys, tc.sums, tc.sig); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	if _, err := PrivateKey("short"); err == nil {
		t.Error("bad private key accepted")
	}
}

func TestSums(t *testing.T) {
	h := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	got, err := Sums([]byte(h + "  linnet-linux-amd64\n" + h + " *linnet-linux-arm64\n\n"))
	if err != nil || len(got) != 2 || got["linnet-linux-arm64"] == nil {
		t.Fatalf("Sums: %v %v", got, err)
	}
	for _, bad := range []string{"xyz  a", h + "  ../evil", h[:10] + "  a", h} {
		if _, err := Sums([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestChecker(t *testing.T) {
	answer := `{"tag_name":"v1.3.0","html_url":"https://github.com/kate-0713/linnet/releases/tag/v1.3.0","published_at":"2026-12-01T10:00:00Z",
		"assets":[{"name":"SHA256SUMS","browser_download_url":"https://github.com/kate-0713/linnet/releases/download/v1.3.0/SHA256SUMS"}]}`
	status := http.StatusOK
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		if r.URL.Path != "/repos/kate-0713/linnet/releases/latest" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		fmt.Fprint(w, answer)
	}))
	defer srv.Close()
	ctx := context.Background()
	on := func(context.Context) (bool, error) { return true, nil }
	for _, tc := range []struct {
		current string
		want    bool
	}{{"v1.2.9", true}, {"v1.3.0", false}, {"v1.4.0", false}, {"dev", false}, {"v1.2.0-3-gabc", false}} {
		c := NewChecker(tc.current, on, nil)
		c.API = srv.URL
		if err := c.Check(ctx); err != nil {
			t.Fatal(err)
		}
		if got := c.Status().UpdateAvailable(); got != tc.want {
			t.Errorf("%s: update available %v", tc.current, got)
		}
	}
	if ua != "linnet/v1.2.0-3-gabc" {
		t.Errorf("User-Agent %q", ua)
	}

	c := NewChecker("v1.0.0", on, nil)
	c.API = srv.URL
	c.now = func() time.Time { return time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC) }
	_ = c.Check(ctx)
	answer = `{"tag_name":"v2.0.0-rc.1","prerelease":true}`
	if err := c.Check(ctx); err == nil {
		t.Error("pre-release accepted")
	}
	s := c.Status()
	if s.Latest == nil || s.Latest.Version.String() != "v1.3.0" || s.Err == "" || s.CheckedAt.Day() != 13 {
		t.Errorf("a failed check keeps the last good answer: %+v", s)
	}
	status = http.StatusNotFound
	if err := c.Check(ctx); err == nil || err.Error() != "no release has been published yet" {
		t.Errorf("404: %v", err)
	}
	answer, status = `{"tag_name":"v9.0.0","html_url":"https://evil.example/x"}`, http.StatusOK
	_ = c.Check(ctx)
	if u := c.Status().Latest.URL; u != "https://github.com/kate-0713/linnet/releases/tag/v9.0.0" {
		t.Errorf("release page %q", u)
	}
}
