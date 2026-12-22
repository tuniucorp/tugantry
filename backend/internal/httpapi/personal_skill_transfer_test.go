package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http/httptest"
	"tugantry/backend/internal/personalskillpolicy"
	"tugantry/backend/internal/runtime"
	"os"
	"strings"
	"testing"
	"time"
)

func decodeSkillZIP(data []byte) ([]runtime.SkillPackageFile, error) {
	return decodeSkillZIPWithPolicy(data, personalskillpolicy.Latest())
}

func skillZIP(t *testing.T, names []string, link bool) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, n := range names {
		h := &zip.FileHeader{Name: n, Method: zip.Deflate}
		if link && n != "demo/SKILL.md" {
			h.SetMode(os.ModeSymlink | 0777)
		}
		w, e := z.CreateHeader(h)
		if e != nil {
			t.Fatal(e)
		}
		w.Write([]byte("---\nname: demo\ndescription: Demo\n---\n"))
	}
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func TestSkillZIPValidation(t *testing.T) {
	for _, names := range [][]string{{"demo/SKILL.md", "demo/assets/info.txt"}, {"SKILL.md"}} {
		f, e := decodeSkillZIP(skillZIP(t, names, false))
		if e != nil || f[0].Path != "SKILL.md" {
			t.Fatalf("roundtrip: %v", e)
		}
	}
	for _, names := range [][]string{{"demo/SKILL.md", "../escape"}, {"demo/SKILL.md", "demo/../escape"}, {"demo/SKILL.md", "demo/SKILL.md"}, {"demo/SKILL.md", "other/data"}, {"/SKILL.md"}, {"demo/SKILL.md", "demo/a\\b"}} {
		if _, e := decodeSkillZIP(skillZIP(t, names, false)); e == nil {
			t.Fatalf("unsafe archive: %v", names)
		}
	}
	if _, e := decodeSkillZIP(skillZIP(t, []string{"demo/SKILL.md", "demo/link"}, true)); e == nil {
		t.Fatal("symlink accepted")
	}
}

type skillTransferAgent struct {
	fakeAgent
	modifiedAt string
	calls      int
	owner      string
	input      runtime.SkillPackage
}

func (a *skillTransferAgent) TransferPersonalSkill(_ context.Context, owner string, in runtime.SkillPackage) (runtime.SkillPackage, error) {
	a.calls++
	a.owner = owner
	a.input = in
	return runtime.SkillPackage{Name: "demo", Files: []runtime.SkillPackageFile{{ModifiedAt: a.modifiedAt, Path: "SKILL.md", Data: []byte("---\nname: demo\ndescription: Demo\n---\n")}}}, nil
}
func TestSkillTransferRequiresSessionAndOrigin(t *testing.T) {
	a := &skillTransferAgent{}
	s := devServer(a)
	cookie := loginCookie(t, s)
	request := func(method, url, origin string, auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://tugantry.test"+url, strings.NewReader("---\nname: demo\ndescription: Demo\n---\n"))
		req.Header.Set("Content-Type", "text/markdown")
		req.Header.Set("Origin", origin)
		if auth {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		s.Handler().ServeHTTP(res, req)
		return res
	}
	if r := request("POST", "/api/v1/skills/import", "http://tugantry.test", false); r.Code == 200 {
		t.Fatal("unauthenticated import")
	}
	if r := request("POST", "/api/v1/skills/import", "https://evil.test", true); r.Code != 403 {
		t.Fatalf("CSRF: %d", r.Code)
	}
	if r := request("DELETE", "/api/v1/skills/personal/demo", "http://tugantry.test", false); r.Code == 200 {
		t.Fatal("unauthenticated delete")
	}
	if r := request("DELETE", "/api/v1/skills/personal/demo", "https://evil.test", true); r.Code != 403 {
		t.Fatalf("delete CSRF: %d", r.Code)
	}
	if a.calls != 0 {
		t.Fatal("unauthorized Runtime call")
	}
	if r := request("POST", "/api/v1/skills/import", "http://tugantry.test", true); r.Code != 200 {
		t.Fatalf("import: %d %s", r.Code, r.Body.String())
	}
	if a.owner == "" || a.input.Action != "import" || a.input.Files[0].Path != "SKILL.md" {
		t.Fatal("principal/package missing")
	}
	owner := a.owner
	if r := request("DELETE", "/api/v1/skills/personal/demo", "http://tugantry.test", true); r.Code != 200 {
		t.Fatalf("delete: %d %s", r.Code, r.Body.String())
	}
	if a.owner != owner || a.input.Action != "delete" || a.input.Name != "demo" {
		t.Fatal("delete did not retain authenticated owner and package name")
	}
	if r := request("GET", "/api/v1/skills/export/demo", "", true); r.Code != 200 || r.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("export: %d %s", r.Code, r.Body.String())
	} else if _, e := decodeSkillZIP(r.Body.Bytes()); e != nil {
		t.Fatal(e)
	}
}

func TestSkillExportZIPModificationTime(t *testing.T) {
	for _, stamp := range []string{"2026-09-01T03:04:05Z", "", "invalid", "1979-11-30T00:00:00Z", "2200-01-01T00:00:00Z"} {
		t.Run(stamp, func(t *testing.T) {
			a := &skillTransferAgent{modifiedAt: stamp}
			s := devServer(a)
			req := httptest.NewRequest("GET", "http://tugantry.test/api/v1/skills/export/demo", nil)
			req.AddCookie(loginCookie(t, s))
			res := httptest.NewRecorder()
			before := time.Now().UTC().Truncate(time.Second)
			s.Handler().ServeHTTP(res, req)
			if res.Code != 200 {
				t.Fatalf("export: %d %s", res.Code, res.Body.String())
			}
			archive, err := zip.NewReader(bytes.NewReader(res.Body.Bytes()), int64(res.Body.Len()))
			if err != nil {
				t.Fatal(err)
			}
			got := archive.File[0].Modified
			if stamp == "2026-09-01T03:04:05Z" {
				want, _ := time.Parse(time.RFC3339, stamp)
				if !got.Equal(want) {
					t.Fatalf("modified = %v, want %v", got, want)
				}
			} else if got.Before(before) || got.After(time.Now()) {
				t.Fatalf("invalid fallback time: %v", got)
			}
			// ZIP readers without extended timestamp support still need a valid DOS date.
			if archive.File[0].ModifiedDate == 0 {
				t.Fatal("missing DOS date")
			}
		})
	}
}
