package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"tugantry/backend/internal/personalskillpolicy"
	"tugantry/backend/internal/runtime"
)

func zipSkillFiles(t *testing.T, files []runtime.SkillPackageFile) []byte {
	t.Helper()
	var output bytes.Buffer
	z := zip.NewWriter(&output)
	for _, f := range files {
		entry, err := z.Create(f.Path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = entry.Write(f.Data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}
func TestPersonalSkillZIPPolicyBoundaries(t *testing.T) {
	policy := personalskillpolicy.Latest()
	doc := []byte("---\nname: demo\ndescription: Demo\n---\n")
	for _, extra := range []int{0, 1} {
		files := []runtime.SkillPackageFile{{Path: "wrapper/SKILL.md", Data: doc}, {Path: "wrapper/assets/font", Data: bytes.Repeat([]byte{1}, policy.ContentBytes-len(doc)+extra)}}
		decoded, err := decodeSkillZIPWithPolicy(zipSkillFiles(t, files), policy)
		if extra == 0 {
			if err != nil || len(decoded) != 2 {
				t.Fatalf("exact content limit: %v", err)
			}
		} else {
			var f *personalskillpolicy.Failure
			if !errors.As(err, &f) || f.Reason != "content_too_large" {
				t.Fatalf("over limit: %v", err)
			}
		}
	}
	wrapped := []runtime.SkillPackageFile{{Path: "wrapper/SKILL.md", Data: doc}, {Path: "wrapper/a/b/c/d/" + strings.Repeat("字", 77), Data: nil}}
	if _, err := decodeSkillZIPWithPolicy(zipSkillFiles(t, wrapped), policy); err != nil {
		t.Fatal("normalized depth/UTF-8 path rejected", err)
	}
	wrapped[1].Path += "字"
	if _, err := decodeSkillZIPWithPolicy(zipSkillFiles(t, wrapped), policy); err == nil {
		t.Fatal("over UTF-8 limit accepted")
	}
}

func TestPersonalSkillZIPBodyAndEntryLimits(t *testing.T) {
	policy := personalskillpolicy.Latest()
	doc := []byte("---\nname: demo\ndescription: Demo\n---\n")
	raw := zipSkillFiles(t, []runtime.SkillPackageFile{{Path: "SKILL.md", Data: doc}})
	// ZIP permits an executable/padding prefix. Use it to exercise the exact
	// upload-body limit without changing the effective file-content budget.
	exact := append(make([]byte, policy.ZIPBytes-len(raw)), raw...)
	if _, err := decodeSkillZIPWithPolicy(exact, policy); err != nil {
		t.Fatal("exact ZIP body limit rejected", err)
	}
	if _, err := decodeSkillZIPWithPolicy(append([]byte{0}, exact...), policy); err == nil {
		t.Fatal("ZIP body over limit accepted")
	} else if f, ok := err.(*personalskillpolicy.Failure); !ok || f.Reason != "zip_too_large" {
		t.Fatal("incorrect body failure", err)
	}
	files := []runtime.SkillPackageFile{{Path: "SKILL.md", Data: doc}}
	for i := 1; i <= policy.ArchiveEntries; i++ {
		files = append(files, runtime.SkillPackageFile{Path: fmt.Sprintf("empty-%d/", i)})
	}
	decoded, err := decodeSkillZIPWithPolicy(zipSkillFiles(t, files[:policy.ArchiveEntries]), policy)
	if err != nil || len(decoded) != 1 {
		t.Fatalf("safe empty directories consumed package nodes: %v", err)
	}
	if _, err := decodeSkillZIPWithPolicy(zipSkillFiles(t, files), policy); err == nil {
		t.Fatal("ZIP entries over limit accepted")
	} else if f, ok := err.(*personalskillpolicy.Failure); !ok || f.Reason != "too_many_entries" {
		t.Fatal("incorrect entry failure", err)
	}
}

type policyTransferAgent struct {
	skillTransferAgent
	policy      personalskillpolicy.Policy
	policyError error
	files       []runtime.SkillPackageFile
}

func (a *policyTransferAgent) PersonalSkillTransferPolicy(context.Context, string) (personalskillpolicy.Policy, error) {
	return a.policy, a.policyError
}
func (a *policyTransferAgent) TransferPersonalSkill(ctx context.Context, owner string, input runtime.SkillPackage) (runtime.SkillPackage, error) {
	result, err := a.skillTransferAgent.TransferPersonalSkill(ctx, owner, input)
	result.PolicyVersion = input.PolicyVersion
	if a.files != nil {
		result.Files = a.files
	}
	if input.Action == "import" {
		result.FileCount = len(input.Files)
		for _, f := range input.Files {
			result.ContentBytes += len(f.Data)
		}
	}
	return result, err
}

func TestPersonalSkillExportWorstCaseRoundtrip(t *testing.T) {
	policy := personalskillpolicy.Latest()
	doc := []byte("---\nname: demo\ndescription: Demo\n---\n")
	files := []runtime.SkillPackageFile{{Path: "SKILL.md", Data: doc}}
	for i := 0; i < 127; i++ {
		files = append(files, runtime.SkillPackageFile{Path: fmt.Sprintf("d%03d/%s", i, strings.Repeat("字", 78)), Data: nil})
	}
	resource := make([]byte, policy.ContentBytes-len(doc))
	if _, err := rand.Read(resource); err != nil {
		t.Fatal(err)
	}
	files[1].Data = resource
	a := &policyTransferAgent{policy: policy, files: files}
	s := devServer(a)
	req := httptest.NewRequest("GET", "http://tugantry.test/api/v1/skills/export/demo", nil)
	req.AddCookie(loginCookie(t, s))
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, req)
	if res.Code != 200 || res.Body.Len() > policy.ZIPBytes {
		t.Fatalf("export: %d %s", res.Code, res.Body.String()[:min(100, res.Body.Len())])
	}
	decoded, err := decodeSkillZIPWithPolicy(res.Body.Bytes(), policy)
	if err != nil || len(decoded) != 128 {
		t.Fatalf("roundtrip: %v", err)
	}
	for i, f := range decoded {
		if f.Path != files[i].Path || !bytes.Equal(f.Data, files[i].Data) {
			t.Fatal("roundtrip changed file", i)
		}
	}
}

type unreadSkillBody struct{}

func (unreadSkillBody) Read([]byte) (int, error) { panic("admission rejection read the body") }
func (unreadSkillBody) Close() error             { return nil }
func TestPersonalSkillTransferAdmissionBeforeBody(t *testing.T) {
	a := &policyTransferAgent{policy: personalskillpolicy.Latest()}
	s := devServer(a)
	cookie := loginCookie(t, s)
	s.skillTransferSlots <- struct{}{}
	s.skillTransferSlots <- struct{}{}
	req := httptest.NewRequest("POST", "http://tugantry.test/api/v1/skills/import", nil)
	req.Body = unreadSkillBody{}
	req.Header.Set("Origin", "http://tugantry.test")
	req.AddCookie(cookie)
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, req)
	if res.Code != 429 || a.calls != 0 {
		t.Fatalf("admission: %d calls=%d", res.Code, a.calls)
	}
}

func TestPersonalSkillEffectivePolicyAndErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		policy  personalskillpolicy.Policy
		failure error
		status  int
		version int
	}{
		{"new", personalskillpolicy.Latest(), nil, 200, 2},
		{"old Runtime", personalskillpolicy.Legacy(), nil, 413, 1},
		{"capability failure", personalskillpolicy.Policy{}, errors.New("unavailable"), 503, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &policyTransferAgent{policy: tc.policy, policyError: tc.failure}
			s := devServer(a)
			cookie := loginCookie(t, s)
			raw := zipSkillFiles(t, []runtime.SkillPackageFile{{Path: "SKILL.md", Data: []byte("---\nname: demo\ndescription: Demo\n---\n")}, {Path: "font", Data: make([]byte, 2<<20)}})
			req := httptest.NewRequest("POST", "http://tugantry.test/api/v1/skills/import", bytes.NewReader(raw))
			req.Header.Set("Origin", "http://tugantry.test")
			req.AddCookie(cookie)
			res := httptest.NewRecorder()
			s.Handler().ServeHTTP(res, req)
			if res.Code != tc.status {
				t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
			}
			if tc.status == 200 && a.input.PolicyVersion != tc.version {
				t.Fatal("policy not propagated")
			}
			if tc.status == 413 {
				var f personalskillpolicy.Failure
				if err := json.Unmarshal(res.Body.Bytes(), &f); err != nil || f.Reason != "content_too_large" || f.Details.Limit != 1<<20 {
					t.Fatalf("failure=%+v", f)
				}
			}
			if tc.status != 200 && a.calls != 0 {
				t.Fatal("invalid package reached Runtime")
			}
		})
	}
}

func TestPersonalSkillCatalogRetainsListWhenPolicyUnavailable(t *testing.T) {
	for _, unavailable := range []bool{false, true} {
		a := &policyTransferAgent{policy: personalskillpolicy.Latest()}
		if unavailable {
			a.policyError = errors.New("policy unavailable")
		}
		s := devServer(a)
		req := httptest.NewRequest("GET", "http://tugantry.test/api/v1/skills", nil)
		req.AddCookie(loginCookie(t, s))
		res := httptest.NewRecorder()
		s.Handler().ServeHTTP(res, req)
		var body struct {
			Skills []runtime.Skill   `json:"skills"`
			Policy skillImportPolicy `json:"personalSkillImportPolicy"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || res.Code != 200 || len(body.Skills) == 0 {
			t.Fatalf("list lost: %d %s", res.Code, res.Body.String())
		}
		if body.Policy.Available == unavailable {
			t.Fatalf("capability mismatch: %+v", body.Policy)
		}
		if !unavailable && (body.Policy.Version != 2 || body.Policy.Limits.ContentBytes != 5<<20) {
			t.Fatal("effective policy missing")
		}
	}
}
