package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestReviewHeaders(t *testing.T) {
	id, set := store.NewID(), store.NewID()
	for _, tc := range []struct {
		values []string
		set    string
		code   string
	}{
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
