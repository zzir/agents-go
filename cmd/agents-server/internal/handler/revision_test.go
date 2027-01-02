package handler

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestIMRevisionCounterRange(t *testing.T) {
	id := store.NewID()
	for _, counter := range []uint64{0, 1, math.MaxInt32, math.MaxInt32 + 1, 1<<32 + 1, math.MaxInt64, math.MaxInt64 + 1} {
		raw := id + "." + strconv.FormatUint(counter, 10)
		c := &gin.Context{Request: httptest.NewRequest(http.MethodPost, "/", nil)}
		c.Request.Header.Set("Expected-Revision", raw)
		check := func(source string, got int, err error) {
			t.Helper()
			if counter == 0 || counter > math.MaxInt {
				if err == nil || classify(err).code != "validation" || got != 0 {
					t.Errorf("%s accepted out-of-range %d as %d (%v)", source, counter, got, err)
				}
				return
			}
			if err != nil || strconv.Itoa(got) != strconv.FormatUint(counter, 10) {
				t.Errorf("%s changed %d to %d (%v)", source, counter, got, err)
			}
		}
		got, err := commandVersion(c, id)
		check("command", got, err)
		got, err = definitionCounter(id, raw)
		check("definition", got, err)
	}
}

func TestReviewHeaders(t *testing.T) {
	id, set := store.NewID(), store.NewID()
	for _, tc := range []struct {
		values []string
		set    string
		code   string
	}{
		{[]string{id + ".1"}, "00000000-0000-0000-0000-000000000000", "validation"},
		{nil, set, "validation"}, {[]string{"*"}, set, "validation"}, {[]string{id + ".1", id + ".1"}, set, "validation"},
		{[]string{id + ".1"}, "", "validation"}, {[]string{id + ".1"}, store.NewID(), "revision_conflict"},
		{[]string{id + ".2"}, set, "revision_conflict"}, {[]string{id + ".1"}, set, ""},
	} {
		c := &gin.Context{Request: httptest.NewRequest(http.MethodDelete, "/", nil)}
		for _, v := range tc.values {
			c.Request.Header.Add("Expected-Revision", v)
		}
		c.Request.Header.Set("Expected-Set-Revision", tc.set)
		err := requireReview(c, id, 1, set)
		if err == nil && tc.code != "" || err != nil && classify(err).code != tc.code {
			t.Errorf("got %v, want %s", err, tc.code)
		}
	}
}

func withSnapshot(engine *gin.Engine, req *http.Request) *http.Request {
	path := strings.TrimSuffix(strings.TrimSuffix(req.URL.Path, "/scope"), "/owner")
	for _, suffix := range []string{"/connect", "/test", "/oauth-token", "/sandbox/start", "/sandbox/stop", "/sandbox/rebuild"} {
		path = strings.TrimSuffix(path, suffix)
	}
	read := httptest.NewRequest(http.MethodGet, path, nil)
	read.Header = req.Header.Clone()
	w := serve(engine, read)
	var row struct {
		Revision string `json:"revision"`
		Set      string `json:"set_revision"`
	}
	if w.Code == 200 && json.Unmarshal(w.Body.Bytes(), &row) == nil {
		req.Header.Set("Expected-Revision", row.Revision)
		if (req.Method == http.MethodDelete || strings.HasSuffix(req.URL.Path, "/owner") && strings.Contains(req.URL.Path, "/sessions/")) && row.Set != "" {
			req.Header.Set("Expected-Set-Revision", row.Set)
		}
	}
	return req
}

func reviewedJSON(t *testing.T, engine *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return serve(engine, withSnapshot(engine, req))
}

func TestAgentReviewSurvivesOnlyOneWriter(t *testing.T) {
	engine, _ := newAgentEngine(t)
	const original = `{"skills":[],"name":"a","model":"m"}`
	w := doJSON(t, engine, "POST", "/agents", original)
	var first, second store.AgentConfig
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &first) != nil || first.Revision == "" || first.SetRevision == "" {
		t.Fatal(w.Code, w.Body)
	}
	path := "/agents/" + first.ID
	w = doJSON(t, engine, "PUT", path, original)
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body)
	}
	w = doJSON(t, engine, "PUT", path, original, first.Revision)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &second) != nil || second.Revision == first.Revision || second.SetRevision != first.SetRevision {
		t.Fatal(w.Code, w.Body)
	}
	w = doJSON(t, engine, "PUT", path, original, first.Revision)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "revision_conflict") {
		t.Fatal(w.Code, w.Body)
	}
}

func withSessionSnapshot(t *testing.T, e *gin.Engine, r *http.Request) *http.Request {
	t.Helper()
	w := serve(e, as(adminUser, "GET", "/api/v1/sessions?all=true", ""))
	var list []sessionView
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	for _, row := range list {
		if strings.Contains(r.URL.Path, row.ID) {
			r.Header.Set("Expected-Revision", row.Revision)
			r.Header.Set("Expected-Set-Revision", row.SetRevision)
		}
	}
	return r
}

func TestRejectRevisionQuery(t *testing.T) {
	for _, key := range []string{"version", "revision", "updated_at", "expected_revision", "expected_set_revision", "set_revision"} {
		c := &gin.Context{Request: httptest.NewRequest(http.MethodPost, "/?"+key+"=", nil)}
		if err := rejectCreateReview(c); err == nil {
			t.Errorf("create accepted %s", key)
		}
		c.Request.Header.Set("Expected-Revision", store.NewID()+".1")
		if _, err := parseReview(c, false); err == nil {
			t.Errorf("edit accepted %s", key)
		}
	}
}
