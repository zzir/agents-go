package handler

import (
	"github.com/gin-gonic/gin"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Call after the visibility and edit gates and before any external effects.
// The store repeats this comparison under the write lock.
func requireReview(c *gin.Context, id string, version int64, set string) error {
	h := c.Request.Header
	target, err := store.ParseRevision(h.Values("Expected-Revision"))
	if err != nil {
		return badRequest("Expected-Revision must contain one revision.")
	}
	review := store.Review{Target: target}
	values := h.Values("Expected-Set-Revision")
	if set != "" {
		if len(values) != 1 || !store.IsID(values[0]) {
			return badRequest("Expected-Set-Revision must contain one set revision.")
		}
		review.Set = values[0]
	} else if len(values) > 0 {
		return badRequest("Unexpected set revision.")
	}
	for _, key := range []string{"revision", "version", "updated_at", "expected_revision"} {
		if c.Request.URL.Query().Has(key) {
			return badRequest("Use Expected-Revision.")
		}
	}
	if err := review.Check(id, version, set); err != nil {
		return err
	}
	c.Request = c.Request.WithContext(store.WithReview(c.Request.Context(), review))
	return nil
}
