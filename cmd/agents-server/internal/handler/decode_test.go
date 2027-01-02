package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestClosedObject(t *testing.T) {
	for _, raw := range []string{
		`null`,
		`[]`,
		`{,
	} {}`, `{"name":"one","name":"two"}`, `{"name":"one","Name":"two"}`, `{"name":"n","steps":[{"prompt":"x","Prompt":"y"}]}`, `{"name":"n","description":null}`, `{"name":null}`, `{"name":"n","id":"server"}`, `{"name":"n","steps":[{"id":"a","\u0069d":"b"}]}`, `{"name":"n","steps":[{"unexpected":0}]}`} {
		c := &gin.Context{Request: httptest.NewRequest(http.MethodPost, "/", strings.NewReader(raw))}
		if err := decodeObject(c, &WorkflowInput{}, "name"); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestOptionalObject(t *testing.T) {
	for _, raw := range []string{"", `{}`, `{"pinned":false}`, `null`, `{"pinned":false,"Pinned":true}`, `{"pinned":null}`, `{"revision":"old"}`, `{} {}`} {
		c := &gin.Context{Request: httptest.NewRequest(http.MethodPost, "/", strings.NewReader(raw))}
		var body sessionPatchReq
		ok := raw == "" || raw == "{}" || raw == `{"pinned":false}`
		if err := bindOptional(c, &body); (err == nil) != ok {
			t.Errorf("body %q: %v", raw, err)
		}
	}
}
